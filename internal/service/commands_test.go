package service_test

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	"atoom.id/common/refusal"
	"atoom.id/socket"
	storev1alpha1 "atoom.id/store/gen/atoom/store/v1alpha1"
	"atoom.id/store/gen/atoom/store/v1alpha1/storev1alpha1connect"

	"github.com/truvity/quota"
	pb "github.com/truvity/quota/gen/quota/v1alpha1"
	"github.com/truvity/quota/internal/service"
)

// driver is a TEST ONLY atoom item-port driver over quota.Memory, with what atoomstore calls.
type driver struct {
	storev1alpha1connect.UnimplementedItemServiceHandler
	mem  *quota.Memory
	slow time.Duration // of each Get and Add; a call whose deadline passes in it is given up, as a driver does
}

func (d driver) wait(ctx context.Context) error {
	select {
	case <-time.After(d.slow):
		return nil
	case <-ctx.Done():
		return connect.NewError(connect.CodeDeadlineExceeded, ctx.Err())
	}
}

func (d driver) Capabilities(context.Context, *connect.Request[storev1alpha1.CapabilitiesRequest]) (*connect.Response[storev1alpha1.CapabilitiesResponse], error) {
	return connect.NewResponse(&storev1alpha1.CapabilitiesResponse{
		Store: "test", Durability: storev1alpha1.Durability_DURABILITY_LOSSY, Counter: true, CounterIdempotent: true, CounterIdempotentKeys: 16,
	}), nil
}

func (d driver) Get(ctx context.Context, req *connect.Request[storev1alpha1.ItemGetRequest]) (*connect.Response[storev1alpha1.ItemGetResponse], error) {
	if err := d.wait(ctx); err != nil {
		return nil, err
	}
	key := string(req.Msg.GetKey())
	item := &storev1alpha1.DriverItem{Key: req.Msg.GetKey(), Version: 1}
	if v, found, err := d.mem.GetItem(ctx, key); err != nil {
		return nil, err
	} else if found {
		item.Value = v
	} else if n, found, err := d.mem.Get(ctx, key); err != nil {
		return nil, err
	} else if found {
		item.Counter = n
	} else {
		return nil, refusal.New(connect.CodeNotFound, "absent", "")
	}
	return connect.NewResponse(&storev1alpha1.ItemGetResponse{Item: item}), nil
}

func (d driver) Add(ctx context.Context, req *connect.Request[storev1alpha1.AddRequest]) (*connect.Response[storev1alpha1.AddResponse], error) {
	if err := d.wait(ctx); err != nil {
		return nil, err
	}
	m := req.Msg
	res, err := d.mem.Add(ctx, string(m.GetKey()), m.GetDelta(), m.GetCeiling(), m.GetExpiresAt().AsTime(), m.GetIdempotencyKey())
	if errors.Is(err, quota.ErrCeiling) {
		return nil, refusal.New(connect.CodeResourceExhausted, "ceiling", "ceiling")
	}
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&storev1alpha1.AddResponse{Counter: res.Total, Version: 1, Replayed: res.Replayed}), nil
}

func (d driver) Transact(ctx context.Context, req *connect.Request[storev1alpha1.TransactRequest]) (*connect.Response[storev1alpha1.TransactResponse], error) {
	res := &storev1alpha1.TransactResponse{}
	for _, del := range req.Msg.GetDeletes() {
		if err := d.mem.DeleteItem(ctx, string(del.GetKey())); err != nil {
			return nil, err
		}
	}
	for _, p := range req.Msg.GetPuts() {
		if err := d.mem.PutItem(ctx, string(p.GetKey()), p.GetValue()); err != nil {
			return nil, err
		}
		res.Items = append(res.Items, &storev1alpha1.DriverItem{Key: p.GetKey(), Value: p.GetValue(), Version: 1})
	}
	return connect.NewResponse(res), nil
}

// serveDriver serves a driver over mem on a socket and returns its path.
func serveDriver(t *testing.T, mem *quota.Memory) string {
	t.Helper()
	return serveSlowDriver(t, mem, 0)
}

func serveSlowDriver(t *testing.T, mem *quota.Memory, slow time.Duration) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "q") // short: a socket's path has a small limit
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "s")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	p, h := storev1alpha1connect.NewItemServiceHandler(driver{mem: mem, slow: slow})
	go func() { done <- socket.Serve(ctx, socket.Config{Socket: path}, p, h) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
		_ = os.RemoveAll(dir)
	})
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(path); err == nil {
			return path
		}
		if time.Now().After(deadline) {
			t.Fatal("the driver did not start")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// command runs a subcommand that ends by itself.
func command(t *testing.T, args ...string) (int, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var out syncBuffer
	s := service.Run(ctx, "v1.2.3", args, &out, &out, nil)
	return s, out.String()
}

// The whole path over sockets: init-limits, copy-limits, and serve over two drivers.
func TestOverDrivers(t *testing.T) {
	e := newEnv(t)
	oldMem, limitsMem := quota.NewMemory(), quota.NewMemory()
	oldSocket, limitsSocket, counters := serveDriver(t, oldMem), serveDriver(t, limitsMem), serveDriver(t, quota.NewMemory())
	block(t, oldMem)
	list := filepath.Join(t.TempDir(), "list")
	if err := os.WriteFile(list, []byte("# customers\nexample customer c-blocked tokens\nexample customer c-free tokens\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	copyArgs := []string{"copy-limits", "--from", oldSocket, "--to", limitsSocket, "--plan", e.planFile, "--list", list}

	if s, out := command(t, copyArgs...); s != 1 || !strings.Contains(out, "no marker") {
		t.Fatalf("copy into a store without the marker: %d %s", s, out)
	}
	if s, out := command(t, "init-limits", "--limits-store-socket", limitsSocket, "--plan", e.planFile); s != 0 {
		t.Fatalf("init-limits: %d %s", s, out)
	}
	if s, out := command(t, copyArgs...); s != 0 || !strings.Contains(out, "listed 2, copied 1, there already 0, without a limit in the source 1, different 0, failed 0") {
		t.Fatalf("copy-limits: %d %s", s, out)
	}

	if s, out := command(t, copyArgs...); s != 0 || !strings.Contains(out, "copied 0, there already 1") {
		t.Fatalf("a second copy-limits: %d %s", s, out)
	}
	if s, out := command(t, "init-limits", "--limits-store-socket", limitsSocket, "--plan", e.planFile); s != 1 || !strings.Contains(out, "there already") {
		t.Fatalf("a second init-limits: %d %s", s, out)
	}
	if _, out := command(t, "init-limits", "-h"); !strings.Contains(out, "only for a new, empty table") && !strings.Contains(out, "Only for a new, empty table") {
		t.Fatalf("the help of init-limits: %s", out)
	}

	if _, out := command(t, "copy-limits", "-h"); !strings.Contains(out, "Nobody may write limits") {
		t.Fatalf("the help of copy-limits: %s", out)
	}

	// A limit of the target that differs stays, unless --overwrite says otherwise.
	blockedCeiling := func() int64 {
		l, _, err := quota.ItemLimits(limitsMem).GetLimit(context.Background(), blocked)
		if err != nil {
			t.Fatal(err)
		}
		return l.Ceiling
	}
	if err := quota.ItemLimits(limitsMem).PutLimit(context.Background(), blocked, quota.Limit{Ceiling: 5, UpdatedAt: time.Now().Add(-24 * time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if s, out := command(t, copyArgs...); s != 1 || !strings.Contains(out, "not overwritten") || !strings.Contains(out, "different 1") || blockedCeiling() != 5 {
		t.Fatalf("a different limit: %d %s", s, out)
	}
	if s, out := command(t, append(copyArgs, "--overwrite")...); s != 0 || blockedCeiling() != 0 {
		t.Fatalf("--overwrite: %d %s", s, out)
	}

	// A limit that only the target has is a difference, and stays.
	extra := quota.LimitRequest{Product: product, Scope: quota.ScopeCustomer, ScopeID: "c-free", Meter: meterClosed}
	if err := quota.ItemLimits(limitsMem).PutLimit(context.Background(), extra, quota.Limit{Ceiling: 7, UpdatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	s, out := command(t, copyArgs...)
	if s != 1 || !strings.Contains(out, "line 3: product example, meter tokens: the target has a limit that the source has not") || strings.Contains(out, "c-free") {
		t.Fatalf("a difference: %d %s", s, out)
	}
	if _, out := command(t, append(copyArgs, "--show-ids")...); !strings.Contains(out, "(customer c-free)") {
		t.Fatalf("--show-ids: %s", out)
	}
	if _, found, _ := quota.ItemLimits(limitsMem).GetLimit(context.Background(), extra); !found {
		t.Fatal("the target's limit was removed")
	}

	// serve over the two drivers, as the command line does.
	ctx, cancel := context.WithCancel(context.Background())
	var log syncBuffer
	done := make(chan int, 1)
	args := append(e.args(), "--store-socket", counters, "--limits-store-socket", limitsSocket)
	addr := freeAddress(t)
	args = append(args, "--listen", addr)
	go func() { done <- service.Run(ctx, "test", args, &log, &log, nil) }()
	defer func() {
		cancel()
		if s := <-done; s != 0 {
			t.Errorf("serve: %d %s", s, log.String())
		}
	}()
	c := e.client(t, &instance{addr: addr}, e.good(t, "spender"))
	deadline := time.Now().Add(10 * time.Second)
	for {
		res, err := c.Admit(context.Background(), admitRequest(product, meterClosed, "c-blocked", newID()))
		if err == nil {
			if res.Msg.GetOutcome() != pb.Outcome_OUTCOME_EXHAUSTED {
				t.Fatalf("the copied ceiling of 0: %v", res.Msg.GetOutcome())
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal(err, log.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestOneTableUnderTwoSockets(t *testing.T) {
	e := newEnv(t)
	shared := quota.NewMemory()
	withMarker(shared)
	one, two := serveDriver(t, shared), serveDriver(t, shared)
	if s, out := command(t, append(e.args(), "--store-socket", one, "--limits-store-socket", two)...); s != 2 || !strings.Contains(out, "one table") {
		t.Fatalf("serve: %d %s", s, out)
	}
	good := []string{"check", "--token-audience", audience, "--plan", e.planFile, "--caller", "sa:app/spender=spend"}
	if s, out := command(t, append(good, "--store-socket", one)...); s != 2 || !strings.Contains(out, "one table") {
		t.Fatalf("check: %d %s", s, out)
	}
	if s, out := command(t, append(good, "--store-socket", serveDriver(t, quota.NewMemory()))...); s != 0 || out != "" {
		t.Fatalf("check of a counter store without the marker: %d %s", s, out)
	}
	if s, out := command(t, append(good, "--store-socket", one+"-nobody")...); s != 0 || !strings.Contains(out, "was not checked") {
		t.Fatalf("check with no counter store: %d %s", s, out)
	}
}

// A counter store that does not answer at the start keeps nothing from starting, and is said.
func TestCounterStoreSilentAtTheStart(t *testing.T) {
	e := newEnv(t)
	counters := newFaulty(0)
	counters.hangItems.Store(true)
	in := e.ready(t, over(counters))
	in.stop()
	<-in.done
	if !strings.Contains(in.log.String(), "was not checked") {
		t.Fatal(in.log.String())
	}
}

func TestSameSocketForBothStores(t *testing.T) {
	e := newEnv(t)
	path := serveDriver(t, quota.NewMemory())
	link := path + "-link"
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	for _, other := range []string{path, filepath.Dir(path) + "/./s", link} {
		if s, out := command(t, append(e.args(), "--store-socket", path, "--limits-store-socket", other)...); s != 2 || !strings.Contains(out, "--limits-store-socket") {
			t.Fatalf("%s: %d %s", other, s, out)
		}
	}
	if s, out := command(t, append(e.args(), "--store-socket", path)...); s != 2 || !strings.Contains(out, "--limits-store-socket") {
		t.Fatalf("without the limits' store: %d %s", s, out)
	}
	list := filepath.Join(t.TempDir(), "list")
	if s, out := command(t, "copy-limits", "--from", path, "--to", link, "--plan", e.planFile, "--list", list); s != 2 {
		t.Fatalf("copy-limits: %d %s", s, out)
	}
}

func TestListIsHeldToThePlanBeforeAnyWrite(t *testing.T) {
	e := newEnv(t)
	path, other := serveDriver(t, quota.NewMemory()), serveDriver(t, quota.NewMemory())
	list := filepath.Join(t.TempDir(), "list")
	for name, line := range map[string]string{
		"an unknown meter": "example customer c-secret nothing",
		"another product":  "other customer c-secret tokens",
		"an address":       "example customer c-secret@example.com tokens",
		"three words":      "example customer c-secret",
	} {
		if err := os.WriteFile(list, []byte(line+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		s, out := command(t, "copy-limits", "--from", path, "--to", other, "--plan", e.planFile, "--list", list)
		if s != 1 || !strings.Contains(out, "line 1") || strings.Contains(out, "c-secret") {
			t.Errorf("%s: %d %s", name, s, out)
		}
	}
}

func TestCheckAndVersion(t *testing.T) {
	e := newEnv(t)
	if s, out := command(t, "version"); s != 0 || strings.TrimSpace(out) != "v1.2.3" {
		t.Fatalf("version: %d %q", s, out)
	}
	good := []string{"check", "--token-audience", audience, "--plan", e.planFile, "--caller", "sa:app/spender=spend"}
	if s, out := command(t, good...); s != 0 {
		t.Fatalf("check: %d %s", s, out)
	}
	stores := []string{"--store-socket", "/nonexistent/counters", "--limits-store-socket", "/nonexistent/limits"}
	if s, out := command(t, append(append([]string{"check"}, e.args()[1:]...), stores...)...); s != 0 {
		t.Fatalf("check with the flags of serve: %d %s", s, out)
	}
	for name, extra := range map[string][]string{
		"a bad caller":     {"--caller", "sa:app/default=spend"},
		"another audience": {"--token-audience", "audit"},
		"one socket twice": {"--store-socket", "/run/s", "--limits-store-socket", "/run/s"},
		"an unknown flag":  {"--services", "quota"},
	} {
		if s, out := command(t, append(good, extra...)...); s != 2 {
			t.Errorf("%s: %d %s", name, s, out)
		}
	}
}

func TestMetricsAndLog(t *testing.T) {
	for _, name := range []string{"OTEL_EXPORTER_OTLP_ENDPOINT", "OTEL_EXPORTER_OTLP_METRICS_ENDPOINT", "OTEL_EXPORTER_OTLP_LOGS_ENDPOINT", "OTEL_EXPORTER_OTLP_TRACES_ENDPOINT"} {
		t.Setenv(name, "")
	}
	e := newEnv(t)
	dir, err := os.MkdirTemp("", "m")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	metrics := filepath.Join(dir, "m")
	counters := newFaulty(0)
	in := e.ready(t, over(counters), "--metrics", "unix:"+metrics)
	spender := e.client(t, in, e.good(t, "spender"))
	admit := func(meter string) {
		t.Helper()
		if _, err := spender.Admit(context.Background(), admitRequest(product, meter, "c-secret", newID())); err != nil {
			t.Fatal(err)
		}
	}

	stranger := e.good(t, "stranger")
	for range 3 {
		wantRefused(t, fiveCalls[0].do(context.Background(), e.client(t, in, stranger), product), connect.CodePermissionDenied, "caller")
	}
	wantRefused(t, fiveCalls[0].do(context.Background(), e.client(t, in, "not-a-token"), product), connect.CodeUnauthenticated, "token")
	counters.failing.Store(true)
	for range 3 {
		admit(meterOpen)
		admit(meterClosed)
	}
	counters.failing.Store(false)
	admit(meterClosed)

	// The metrics speak HTTP/1.1, so atom's socket client (HTTP/2) does not do.
	scraper := &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", metrics)
		},
	}}
	res, err := scraper.Get("http://metrics/metrics")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	page := readAll(t, res)
	for _, want := range []string{
		`quota_decisions_total{`, `outcome="unavailable"`, `quota_store_failures_total{`,
		`quota_refusals_total{`, `reason="caller"`, `reason="token"`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("no %s in the metrics", want)
		}
	}
	if strings.Contains(page, "c-secret") {
		t.Error("a customer in the metrics")
	}

	in.stop()
	if s := <-in.done; s != 0 {
		t.Fatalf("exit status %d", s)
	}
	log := in.log.String()
	for msg, want := range map[string]int{
		`msg="the store gives no answer"`:           1,
		`msg="the store answers again"`:             1,
		`msg="admitted without the store's answer"`: 1,
		`msg="refused a caller" reason=caller`:      1,
		`msg="refused a caller" reason=token`:       1,
		`msg="call refused"`:                        0,
		"c-secret":                                  0,
		"not-a-token":                               0,
		stranger:                                    0,
		`caller=sa:app/stranger`:                    1,
		`msg="quota-service serves"`:                1,
		`msg="quota-service stopped"`:               1,
	} {
		if got := strings.Count(log, msg); got != want {
			t.Errorf("%d lines with %q, want %d", got, msg, want)
		}
	}
	if t.Failed() {
		t.Log(strings.ReplaceAll(log, stranger, "<token>"))
	}
}

// freeAddress is a loopback address with a port that was free a moment ago.
func freeAddress(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	return ln.Addr().String()
}

func readAll(t *testing.T, res *http.Response) string {
	t.Helper()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
