package sidecar

import (
	"bytes"
	"context"
	"io"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"

	"atoom.id/common/refusal"
	"atoom.id/transport/gen/atoom/transport/v1alpha1/transportv1alpha1connect"

	transportv1alpha1 "atoom.id/transport/gen/atoom/transport/v1alpha1"

	emitpb "github.com/truvity/audit/emitter/gen/audit/emitter/v1alpha1"

	"github.com/truvity/quota"
	pb "github.com/truvity/quota/gen/quota/v1alpha1"
)

// gate is a stderr that takes what is written until it is shut, and then holds every writer until it is opened.
type gate struct {
	mu      sync.Mutex
	out     bytes.Buffer
	shut    atomic.Bool
	opened  chan struct{}
	blocked atomic.Int64
}

func (g *gate) Write(p []byte) (int, error) {
	if g.shut.Load() {
		g.blocked.Add(1)
		<-g.opened
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.out.Write(p)
}

// TestLogThatCannotBeWritten: with a stderr that blocks, every Admit still answers, those whose line is due included.
func TestLogThatCannotBeWritten(t *testing.T) {
	noOTel(t)
	// Forty meters that admit nothing: each refusal has a line of its own that is due, more than the queue of lines holds.
	var lines []string
	for i := range 40 {
		lines = append(lines, `{"meter":"demo.m`+string(rune('a'+i%26))+string(rune('a'+i/26))+`","period":"month","ceiling":0,"scope":"customer","fail":"closed"}`)
	}
	lines = append(lines, `{"meter":"demo.things","period":"month","ceiling":1000,"scope":"customer","fail":"closed"}`)
	plan := writePlan(t, `{"kind":"QuotaPlan","product":"demo","lines":[`+strings.Join(lines, ",")+`]}`)

	path, stderr := sock(t), &gate{opened: make(chan struct{})}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan int, 1)
	go func() {
		done <- Run(ctx, "test", []string{"serve", "--socket", path, "--services", "quota", "--plan", plan}, io.Discard, stderr,
			&Deps{Counter: quota.NewMemory()})
	}()
	open := sync.OnceFunc(func() { close(stderr.opened) })
	t.Cleanup(func() {
		open()
		cancel()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Error("serve did not stop")
		}
	})
	for deadline := time.Now().Add(5 * time.Second); Probe(ctx, path, time.Second) != nil; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the sidecar never answered its probe")
		}
	}
	stderr.shut.Store(true)

	c := client(path)
	call := func(meter string) {
		t.Helper()
		callCtx, stop := context.WithTimeout(ctx, 2*time.Second)
		defer stop()
		if _, err := c.Admit(callCtx, connect.NewRequest(&pb.AdmitRequest{
			Product: "demo", Scope: pb.Scope_SCOPE_CUSTOMER, ScopeId: "cust-1", Meter: meter, Amount: 1, Id: newID(t),
		})); err != nil {
			t.Fatalf("Admit of %s with a blocked stderr: %v", meter, err)
		}
	}
	began := time.Now()
	for i := range 40 {
		call("demo.m" + string(rune('a'+i%26)) + string(rune('a'+i/26))) // a line is due
		call("demo.things")                                              // none is
	}
	if took := time.Since(began); took > 10*time.Second {
		t.Errorf("80 calls of Admit took %s", took)
	}
	if stderr.blocked.Load() == 0 {
		t.Fatal("no line was written, so the test proves nothing")
	}
}

// refusing is a transport that does not take a message.
type refusing struct {
	transportv1alpha1connect.TransportServiceClient
	err error
}

func (r refusing) Emit(context.Context, *connect.Request[transportv1alpha1.EmitRequest]) (*connect.Response[transportv1alpha1.EmitResponse], error) {
	return nil, r.err
}

// TestTransportRefusalIsTold: a transport whose guard does not admit the sidecar answers permission_denied, which is not the caller's
// fault: the message is logged and counted, once. An event that the emitter refuses is neither.
func TestTransportRefusalIsTold(t *testing.T) {
	noOTel(t)
	path, page := sock(t), sock(t)
	stderr := start(t, path, &Deps{Transport: refusing{err: refusal.New(connect.CodePermissionDenied, "caller", "")}},
		append([]string{"--metrics", "unix:" + page, "--services", "emit"}, emitArgs(writeTable(t, tableJSON))...)...)
	c, ctx := emitClient(path), context.Background()

	_, err := c.EmitRequired(ctx, connect.NewRequest(&emitpb.EmitRequiredRequest{Event: callEvent("demo.unknown")}))
	if connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("a bad event: %v", err)
	}
	if got := sum(t, scrape(t, page), "quota_emit_failures_total"); got != 0 || strings.Contains(stderr(), "not handed on") {
		t.Errorf("a bad event of the caller is counted %v times: %s", got, stderr())
	}
	_, err = c.EmitRequired(ctx, connect.NewRequest(&emitpb.EmitRequiredRequest{Event: callEvent("demo.call")}))
	if connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("a refusal of the transport: %v", err)
	}
	got := scrape(t, page)
	if all, caller := sum(t, got, "quota_emit_failures_total"), sum(t, got, "quota_emit_failures_total", `reason="caller"`); all != 1 || caller != 1 {
		t.Errorf("counted %v, of which %v with the reason caller, want 1 and 1", all, caller)
	}
	want := `level=WARN msg="an audit message was not handed on" procedure=/audit.emitter.v1alpha1.EmitterService/EmitRequired code=permission_denied reason=caller count=1`
	if n := strings.Count(stderr(), want); n != 1 {
		t.Errorf("the line is there %d times: %s", n, stderr())
	}
}

// TestReasonIsAClosedWord: the reason that a transport sends is not printed as it is.
func TestReasonIsAClosedWord(t *testing.T) {
	noOTel(t)
	path := sock(t)
	stderr := start(t, path, &Deps{Transport: refusing{err: refusal.New(connect.CodeUnavailable, "cust-1", "")}},
		append([]string{"--services", "emit"}, emitArgs(writeTable(t, tableJSON))...)...)
	if _, err := emitClient(path).EmitRequired(context.Background(),
		connect.NewRequest(&emitpb.EmitRequiredRequest{Event: callEvent("demo.call")})); err == nil {
		t.Fatal("EmitRequired passed")
	}
	if got := stderr(); strings.Contains(got, "cust-1") || !strings.Contains(got, "code=unavailable reason=none count=1") {
		t.Errorf("stderr: %s", got)
	}
}

// TestCheckJudgesTelemetry: check refuses the OTEL_ settings that would stop serve, with the same status, and connects to nothing.
func TestCheckJudgesTelemetry(t *testing.T) {
	noOTel(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	var accepted atomic.Int64
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			accepted.Add(1)
			_ = c.Close()
		}
	}()
	args := []string{"check", "--services", "quota", "--plan", writePlan(t, planJSON)}
	run := func(extra ...string) (int, string) {
		var out, errb bytes.Buffer
		code := Run(context.Background(), "test", append(append([]string(nil), args...), extra...), &out, &errb, nil)
		return code, errb.String()
	}
	for _, tc := range []struct{ name, value, says string }{
		{"OTEL_EXPORTER_OTLP_PROTOCOL", "grpc", "OTEL_EXPORTER_OTLP_PROTOCOL"},
		{"OTEL_METRICS_EXPORTER", "prometheus", "OTEL_METRICS_EXPORTER"},
		{"OTEL_LOGS_EXPORTER", "console", "OTEL_LOGS_EXPORTER"},
		{"OTEL_EXPORTER_OTLP_ENDPOINT", "http://collector.example:4318", "OTEL_EXPORTER_OTLP_ENDPOINT"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(tc.name, tc.value)
			if code, said := run(); code != 2 || !strings.Contains(said, tc.says) {
				t.Errorf("check with %s=%s: exit %d: %s", tc.name, tc.value, code, said)
			}
			t.Setenv("OTEL_SDK_DISABLED", "true")
			if code, said := run(); code != 0 {
				t.Errorf("check with all switched off: exit %d: %s", code, said)
			}
		})
	}
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "http://collector.example:4318")
	if code, said := run("--otel-allow-plain-http"); code != 0 {
		t.Errorf("check with plain http allowed: exit %d: %s", code, said)
	}
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "http://"+ln.Addr().String())
	if code, said := run(); code != 0 || said != "" {
		t.Errorf("check with an address: exit %d: %s", code, said)
	}
	time.Sleep(500 * time.Millisecond)
	if n := accepted.Load(); n != 0 {
		t.Errorf("check connected to the collector %d times", n)
	}
}
