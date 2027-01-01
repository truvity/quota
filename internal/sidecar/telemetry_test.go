package sidecar

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"atoom.id/common/observe"
	"atoom.id/common/refusal"
	"atoom.id/socket"
	"atoom.id/transport/gen/atoom/transport/v1alpha1/transportv1alpha1connect"

	emitkit "github.com/truvity/audit/emitter/conformance"
	emitpb "github.com/truvity/audit/emitter/gen/audit/emitter/v1alpha1"

	"github.com/truvity/quota"
	"github.com/truvity/quota/conformance"
	pb "github.com/truvity/quota/gen/quota/v1alpha1"
)

// noOTel empties every OTEL_ variable of the environment for the test.
func noOTel(t *testing.T) {
	t.Helper()
	for _, kv := range os.Environ() {
		if name, _, _ := strings.Cut(kv, "="); strings.HasPrefix(name, "OTEL_") {
			t.Setenv(name, "")
		}
	}
}

// listening is the number of TCP sockets that this process listens on (Linux).
func listening(t *testing.T) int {
	t.Helper()
	own := map[string]bool{}
	fds, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Fatal(err)
	}
	for _, fd := range fds {
		link, err := os.Readlink("/proc/self/fd/" + fd.Name())
		if inode, ok := strings.CutPrefix(link, "socket:["); err == nil && ok {
			own[strings.TrimSuffix(inode, "]")] = true
		}
	}
	n := 0
	for _, table := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		b, err := os.ReadFile(table) //nolint:gosec // a fixed path
		if err != nil {
			continue
		}
		for _, l := range strings.Split(string(b), "\n") {
			if f := strings.Fields(l); len(f) > 9 && f[3] == "0A" && own[f[9]] {
				n++
			}
		}
	}
	return n
}

func TestNoTelemetryByDefault(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("reads /proc")
	}
	noOTel(t)
	ports, logger := listening(t), slog.Default()
	path := sock(t)
	start(t, path, &Deps{Counter: quota.NewMemory()}, "--services", "quota", "--plan", writePlan(t, planJSON))
	admit(t, client(path), "cust-1", newID(t))
	if got := listening(t); got != ports {
		t.Errorf("the sidecar opened %d TCP ports", got-ports)
	}
	if slog.Default() != logger {
		t.Error("the default logger was replaced, so lines would be sent")
	}
	if _, done := observe.Start(context.Background(), observe.Op{Side: observe.Server, Procedure: "a.B/C"}); done != nil {
		t.Error("the calls are observed")
	}
}

// scrape reads the metrics of the listener on the UNIX socket at path.
func scrape(t *testing.T, path string) string {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://metrics/metrics", http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	// The listener of the metrics speaks HTTP/1.1, which atoom's socket.Client does not.
	hc := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", path)
	}}}
	defer hc.CloseIdleConnections()
	res, err := hc.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	b, err := io.ReadAll(res.Body)
	if err != nil || res.StatusCode != http.StatusOK {
		t.Fatalf("scrape: %d %v", res.StatusCode, err)
	}
	return string(b)
}

// sum adds the values of the series of name on page that have all of the labels.
func sum(t *testing.T, page, name string, labels ...string) float64 {
	t.Helper()
	total := 0.0
lines:
	for _, l := range strings.Split(page, "\n") {
		if !strings.HasPrefix(l, name+"{") {
			continue
		}
		for _, label := range labels {
			if !strings.Contains(l, label) {
				continue lines
			}
		}
		v, err := strconv.ParseFloat(l[strings.LastIndexByte(l, ' ')+1:], 64)
		if err != nil {
			t.Fatal(err)
		}
		total += v
	}
	return total
}

// TestCounters reads the metrics of a sidecar with both services, with --metrics alone.
func TestCounters(t *testing.T) {
	noOTel(t)
	path, page := sock(t), sock(t)

	// A transport that answers unimplemented, on a socket, so that the sidecar's own client calls it.
	transport := sock(t)
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	mux := http.NewServeMux()
	mux.Handle(transportv1alpha1connect.NewTransportServiceHandler(transportv1alpha1connect.UnimplementedTransportServiceHandler{}))
	go func() {
		served <- socket.Serve(ctx, socket.Config{Socket: transport, Allow: socket.AllowSameUID()}, "/", mux)
	}()
	t.Cleanup(func() {
		cancel()
		if err := <-served; err != nil {
			t.Errorf("the transport: %v", err)
		}
	})

	store := conformance.NewOutage(quota.NewMemory())
	args := append([]string{"--metrics", "unix:" + page, "--services", "quota,emit", "--plan", writePlan(t, planJSON)}, emitArgs(writeTable(t, tableJSON))...)
	args = append(args, "--audit-socket", transport)
	start(t, path, &Deps{Counter: store, Limits: store.Limits(quota.NewMemoryLimits())}, args...)
	c := client(path)

	for range 3 { // the ceiling of the Plan is 2
		admit(t, c, "secret-customer", newID(t))
	}
	_, err := c.Admit(ctx, connect.NewRequest(&pb.AdmitRequest{
		Product: "demo", Scope: pb.Scope_SCOPE_CUSTOMER, ScopeId: "secret-customer", Meter: "secret.meter", Amount: 1, Id: newID(t),
	}))
	if connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("a meter that is not in the Plan: %v", err)
	}
	store.Set(true)
	admit(t, c, "secret-customer", newID(t))
	if _, err := c.Usage(ctx, connect.NewRequest(&pb.UsageRequest{Product: "demo", Scope: pb.Scope_SCOPE_CUSTOMER, ScopeId: "secret-customer"})); err == nil {
		t.Fatal("Usage passed with the store away")
	}
	if _, err := emitClient(path).EmitRequired(ctx, connect.NewRequest(&emitpb.EmitRequiredRequest{Event: callEvent("demo.call")})); err == nil {
		t.Fatal("EmitRequired passed with a transport that does not serve it")
	}

	got := scrape(t, page)
	for _, w := range []struct {
		want   float64
		name   string
		labels []string
	}{
		{2, "quota_decisions_total", []string{`product="demo"`, `meter="demo.things"`, `outcome="admitted"`}},
		{1, "quota_decisions_total", []string{`outcome="exhausted"`}},
		{1, "quota_decisions_total", []string{`outcome="unavailable"`}},
		{4, "quota_decisions_total", nil},
		{1, "quota_store_failures_total", []string{`call="admit"`}},
		{1, "quota_store_failures_total", []string{`call="usage"`}},
		{2, "quota_store_failures_total", nil},
		{1, "quota_emit_failures_total", nil},
		// One call is counted once, on each side.
		{1, "rpc_server_call_duration_seconds_count", []string{`rpc_method="audit.emitter.v1alpha1.EmitterService/EmitRequired"`}},
		{1, "rpc_client_call_duration_seconds_count", []string{`rpc_method="atoom.transport.v1alpha1.TransportService/Emit"`}},
		{5, "rpc_server_call_duration_seconds_count", []string{`rpc_method="quota.v1alpha1.QuotaService/Admit"`}},
	} {
		if v := sum(t, got, w.name, w.labels...); v != w.want {
			t.Errorf("%s%v = %v, want %v", w.name, w.labels, v, w.want)
		}
	}
	for _, no := range []string{"secret-customer", "secret.meter", "the store is down"} {
		if strings.Contains(got, no) {
			t.Errorf("the metrics hold %q", no)
		}
	}
	if t.Failed() {
		t.Log(got)
	}
}

// TestFailureCountersStartAtZero reads the metrics right after the start: the failure counters of the services served are there with 0,
// those of the other service are not, and quota.decisions is not set up in advance.
func TestFailureCountersStartAtZero(t *testing.T) {
	store := []string{`call="admit"`, `call="set_limit"`, `call="get_limit"`, `call="delete_limit"`, `call="usage"`}
	emit := []string{`reason="rule"`, `reason="upstream"`, `reason="canceled"`, `reason="deadline"`, `reason="internal"`, `reason="none"`}
	for _, tc := range []struct {
		services    string
		store, emit []string
	}{
		{"quota", store, nil},
		{"emit", nil, emit},
		{"quota,emit", store, emit},
	} {
		t.Run(tc.services, func(t *testing.T) {
			noOTel(t)
			path, page := sock(t), sock(t)
			args := []string{"--metrics", "unix:" + page, "--services", tc.services}
			deps := &Deps{}
			if tc.store != nil {
				args = append(args, "--plan", writePlan(t, planJSON))
				deps.Counter = quota.NewMemory()
			}
			if tc.emit != nil {
				args = append(args, emitArgs(writeTable(t, tableJSON))...)
				deps.Transport = &emitkit.Sink{}
			}
			start(t, path, deps, args...)
			got := scrape(t, page)
			for name, labels := range map[string][]string{"quota_store_failures_total": tc.store, "quota_emit_failures_total": tc.emit} {
				series := 0
				for _, l := range strings.Split(got, "\n") {
					if !strings.HasPrefix(l, name+"{") {
						continue
					}
					series++
					if !strings.HasSuffix(l, " 0") {
						t.Errorf("not zero: %s", l)
					}
				}
				if series != len(labels) {
					t.Errorf("%s has %d series, want %d", name, series, len(labels))
				}
				for _, label := range labels {
					if !slices.ContainsFunc(strings.Split(got, "\n"), func(l string) bool {
						return strings.HasPrefix(l, name+"{") && strings.Contains(l, label)
					}) {
						t.Errorf("%s has no series with %s", name, label)
					}
				}
			}
			if strings.Contains(got, "quota_decisions_total{") {
				t.Error("quota.decisions has a series before any decision")
			}
			if t.Failed() {
				t.Log(got)
			}
		})
	}
}

// counted is a reporter with counters that a test reads.
func counted(t *testing.T) (*logged, func() map[string]int64) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	plan, err := quota.ParsePlan([]byte(planJSON))
	if err != nil {
		t.Fatal(err)
	}
	l := newLogged()
	if l.count, err = newCounters(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)), []*quota.Plan{plan}); err != nil {
		t.Fatal(err)
	}
	return l, func() map[string]int64 {
		var data metricdata.ResourceMetrics
		if err := reader.Collect(context.Background(), &data); err != nil {
			t.Fatal(err)
		}
		out := map[string]int64{}
		for _, scope := range data.ScopeMetrics {
			for _, m := range scope.Metrics {
				for _, p := range m.Data.(metricdata.Sum[int64]).DataPoints {
					out[m.Name+" "+p.Attributes.Encoded(attribute.DefaultEncoder())] = p.Value
				}
			}
		}
		return out
	}
}

func wantCounts(t *testing.T, got, want map[string]int64) {
	t.Helper()
	var lines []string
	for k, v := range got {
		if want[k] != v {
			lines = append(lines, k+" = "+strconv.FormatInt(v, 10))
		}
	}
	slices.Sort(lines)
	if len(lines) != 0 || len(got) != len(want) {
		t.Errorf("counted %v, want %v (not as wanted: %v)", got, want, lines)
	}
}

// TestEventsAreCounted: every event is counted, also one whose log line is held back. An event with an outcome and an error is one
// decision and one store failure, and a malformed call is no store failure. A meter or product outside the Plans is "other".
func TestEventsAreCounted(t *testing.T) {
	l, collect := counted(t)
	ctx := context.Background()
	both := quota.Event{Call: quota.CallAdmit, Product: "demo", Meter: "demo.things", Outcome: quota.OutcomeAdmitted, Flagged: true, Err: errors.New("secret text")}
	for range 5 {
		l.quotaEvent(ctx, both)
	}
	l.want(t, "held back", []string{"count=1"})
	l.quotaEvent(ctx, quota.Event{Call: quota.CallAdmit, Product: "demo", Meter: "demo.things", Err: quota.ErrInvalid})
	l.quotaEvent(ctx, quota.Event{Call: quota.CallSetLimit, Product: "demo", Meter: "demo.things", Err: context.DeadlineExceeded})
	l.quotaEvent(ctx, quota.Event{Call: quota.CallAdmit, Product: "demo", Meter: "cust-1", Outcome: quota.OutcomeAdmitted})
	l.quotaEvent(ctx, quota.Event{Call: quota.CallAdmit, Product: "cust-1", Meter: "demo.things", Outcome: quota.OutcomeExhausted})
	wantCounts(t, collect(), map[string]int64{
		"quota.decisions meter=demo.things,outcome=admitted,product=demo": 5,
		"quota.decisions meter=other,outcome=admitted,product=demo":       1,
		"quota.decisions meter=other,outcome=exhausted,product=other":     1,
		"quota.store.failures call=admit":                                 5,
		"quota.store.failures call=set_limit":                             1,
	})
}

func TestEmitFailuresAreCounted(t *testing.T) {
	l, collect := counted(t)
	ctx := context.Background()
	for _, reason := range []string{"upstream", "upstream", "busy", "cust-1", ""} {
		l.emitFailed(ctx, "/a.B/C", refusal.New(connect.CodeUnavailable, reason, ""))
	}
	l.emitFailed(ctx, "/a.B/C", refusal.New(connect.CodeInvalidArgument, "schema", "")) // the caller's
	wantCounts(t, collect(), map[string]int64{
		"quota.emit.failures reason=upstream": 2,
		"quota.emit.failures reason=busy":     1,
		"quota.emit.failures reason=none":     2,
	})
}

// TestCollectorThatNeverAnswers: Admit does not wait for the collector, the process stops in time, and stderr keeps its lines.
func TestCollectorThatNeverAnswers(t *testing.T) {
	noOTel(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	accepted := make(chan struct{}, 1)
	var mu sync.Mutex
	var held []net.Conn
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			held = append(held, c)
			mu.Unlock()
			select {
			case accepted <- struct{}{}:
			default:
			}
		}
	}()
	t.Cleanup(func() {
		_ = ln.Close()
		mu.Lock()
		defer mu.Unlock()
		for _, c := range held {
			_ = c.Close()
		}
	})
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "http://"+ln.Addr().String())
	t.Setenv("OTEL_METRIC_EXPORT_INTERVAL", "100")
	t.Setenv("OTEL_BLRP_SCHEDULE_DELAY", "100")

	path := sock(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var stderr bytes.Buffer
	var outMu sync.Mutex
	done := make(chan int, 1)
	go func() {
		done <- Run(ctx, "test", []string{"serve", "--socket", path, "--services", "quota", "--plan", writePlan(t, planJSON)},
			io.Discard, lockedWriter{&outMu, &stderr}, &Deps{Counter: quota.NewMemory()})
	}()
	for deadline := time.Now().Add(5 * time.Second); Probe(ctx, path, time.Second) != nil; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the sidecar never answered its probe")
		}
	}
	select {
	case <-accepted:
	case <-time.After(5 * time.Second):
		t.Fatal("nothing was sent to the collector")
	}
	c := client(path)
	began := time.Now()
	for range 10 {
		admit(t, c, "cust-1", newID(t))
	}
	if took := time.Since(began); took > 3*time.Second {
		t.Errorf("10 calls of Admit took %s", took)
	}

	began = time.Now()
	cancel()
	select {
	case code := <-done:
		if code != 0 {
			t.Errorf("exit %d", code)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("serve did not stop")
	}
	took := time.Since(began)
	t.Logf("stopped in %s", took)
	if took > 8*time.Second {
		t.Errorf("serve took %s to stop", took)
	}
	outMu.Lock()
	defer outMu.Unlock()
	for _, want := range []string{
		`level=INFO msg="quota-sidecar starting" version=test services=quota` + "\n",
		`level=INFO msg="refused at the ceiling" call=admit product=demo meter=demo.things count=1` + "\n",
		`level=INFO msg="quota-sidecar stopped"` + "\n",
	} {
		if !strings.Contains(stderr.String(), want) {
			t.Errorf("stderr has no line %q\n%s", want, stderr.String())
		}
	}
}
