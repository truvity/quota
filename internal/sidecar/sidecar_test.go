package sidecar

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	"atoom.id/common/call"
	"atoom.id/socket"

	"github.com/truvity/quota"
	"github.com/truvity/quota/conformance"
	pb "github.com/truvity/quota/gen/quota/v1alpha1"
	"github.com/truvity/quota/gen/quota/v1alpha1/quotav1alpha1connect"
)

const planJSON = `{"kind":"QuotaPlan","product":"demo","lines":[{"meter":"demo.things","period":"month","ceiling":2,"scope":"customer","fail":"closed"}]}`

// sock is a short socket path: the path of a UNIX socket is limited to about a hundred bytes, and a test's temporary directory may be longer.
func sock(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "qs")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return filepath.Join(dir, "q.sock")
}

func writePlan(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "plan.json")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// start runs `serve` with args on a temporary socket, waits until the probe answers, and stops it when the test ends. The function it returns
// reads what the sidecar has written on stderr.
func start(t *testing.T, path string, deps *Deps, args ...string) (stderrSoFar func() string) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	var stderr bytes.Buffer
	var mu sync.Mutex
	done := make(chan int, 1)
	go func() {
		var out bytes.Buffer
		done <- Run(ctx, "test", append([]string{"serve", "--socket", path}, args...), &out, lockedWriter{&mu, &stderr}, deps)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case code := <-done:
			if code != 0 {
				mu.Lock()
				defer mu.Unlock()
				t.Errorf("serve exited %d: %s", code, stderr.String())
			}
		case <-time.After(10 * time.Second):
			t.Error("serve did not stop")
		}
	})
	deadline := time.Now().Add(5 * time.Second)
	for {
		select {
		case code := <-done:
			mu.Lock()
			defer mu.Unlock()
			t.Fatalf("serve exited %d before it listened: %s", code, stderr.String())
		default:
		}
		if err := Probe(ctx, path, time.Second); err == nil {
			return func() string {
				mu.Lock()
				defer mu.Unlock()
				return stderr.String()
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("the sidecar never answered its probe")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

type lockedWriter struct {
	mu *sync.Mutex
	w  *bytes.Buffer
}

func (l lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

func client(path string) quotav1alpha1connect.QuotaServiceClient {
	return quotav1alpha1connect.NewQuotaServiceClient(socket.Client(path), "http://sidecar", call.ClientOptions()...)
}

// admit asks for one unit of demo.things for the customer, with a new id.
func admit(t *testing.T, c quotav1alpha1connect.QuotaServiceClient, customer, id string) *pb.AdmitResponse {
	t.Helper()
	res, err := c.Admit(context.Background(), connect.NewRequest(&pb.AdmitRequest{
		Product: "demo", Scope: pb.Scope_SCOPE_CUSTOMER, ScopeId: customer, Meter: "demo.things", Amount: 1, Id: id,
	}))
	if err != nil {
		t.Fatalf("Admit: %v", err)
	}
	return res.Msg
}

// newID is a UUIDv7 made now, as a product makes its operation id.
func newID(t *testing.T) string {
	t.Helper()
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		t.Fatal(err)
	}
	binary.BigEndian.PutUint64(b[:8], uint64(time.Now().UnixMilli())<<16)
	b[6] = 0x70 | b[6]&0x0f
	b[8] = 0x80 | b[8]&0x3f
	h := hex.EncodeToString(b[:])
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32]
}

// TestQuotaOverTheSocket calls the quota services through a generated client over the UNIX socket, over the in-memory store.
func TestQuotaOverTheSocket(t *testing.T) {
	path := sock(t)
	start(t, path, &Deps{Counter: quota.NewMemory()}, "--services", "quota", "--plan", writePlan(t, planJSON))
	c := client(path)
	ctx := context.Background()

	first, second := newID(t), newID(t)
	if r := admit(t, c, "cust-1", first); r.GetOutcome() != pb.Outcome_OUTCOME_ADMITTED || r.GetTotal() != 1 || r.GetHttpStatus() != 200 {
		t.Fatalf("first: %v", r)
	}
	if r := admit(t, c, "cust-1", second); r.GetOutcome() != pb.Outcome_OUTCOME_ADMITTED || r.GetTotal() != 2 {
		t.Fatalf("second: %v", r)
	}
	if r := admit(t, c, "cust-1", first); !r.GetReplayed() || r.GetTotal() != 1 {
		t.Fatalf("a replay must answer the first total: %v", r)
	}
	if r := admit(t, c, "cust-1", newID(t)); r.GetOutcome() != pb.Outcome_OUTCOME_EXHAUSTED || r.GetHttpStatus() != 402 {
		t.Fatalf("over the ceiling: %v", r)
	}
	if r := admit(t, c, "cust-2", newID(t)); r.GetOutcome() != pb.Outcome_OUTCOME_ADMITTED {
		t.Fatalf("another customer has a counter of its own: %v", r)
	}

	// The limit calls and Usage are served too, with the limits kept beside the counters (the default of the sidecar).
	if _, err := c.SetLimit(ctx, connect.NewRequest(&pb.SetLimitRequest{Product: "demo", Scope: pb.Scope_SCOPE_CUSTOMER, ScopeId: "cust-1", Meter: "demo.things", Ceiling: 5})); err != nil {
		t.Fatalf("SetLimit: %v", err)
	}
	got, err := c.GetLimit(ctx, connect.NewRequest(&pb.GetLimitRequest{Product: "demo", Scope: pb.Scope_SCOPE_CUSTOMER, ScopeId: "cust-1", Meter: "demo.things"}))
	if err != nil || !got.Msg.GetFound() || got.Msg.GetCeiling() != 5 {
		t.Fatalf("GetLimit: %v, %v", got, err)
	}
	if r := admit(t, c, "cust-1", newID(t)); r.GetOutcome() != pb.Outcome_OUTCOME_ADMITTED || r.GetCeiling() != 5 {
		t.Fatalf("a raised limit admits again: %v", r)
	}
	use, err := c.Usage(ctx, connect.NewRequest(&pb.UsageRequest{Product: "demo", Scope: pb.Scope_SCOPE_CUSTOMER, ScopeId: "cust-1"}))
	if err != nil || len(use.Msg.GetMeters()) != 1 {
		t.Fatalf("Usage: %v, %v", use, err)
	}
	if _, err := c.DeleteLimit(ctx, connect.NewRequest(&pb.DeleteLimitRequest{Product: "demo", Scope: pb.Scope_SCOPE_CUSTOMER, ScopeId: "cust-1", Meter: "demo.things"})); err != nil {
		t.Fatalf("DeleteLimit: %v", err)
	}
}

// TestPlanRefusals: the block refuses what its Plan does not hold, over the socket.
func TestPlanRefusals(t *testing.T) {
	path := sock(t)
	start(t, path, &Deps{Counter: quota.NewMemory()}, "--services", "quota", "--plan", writePlan(t, planJSON))
	c := client(path)
	for name, req := range map[string]*pb.AdmitRequest{
		"a product with no Plan":          {Product: "other", Scope: pb.Scope_SCOPE_CUSTOMER, ScopeId: "c", Meter: "demo.things", Amount: 1, Id: newID(t)},
		"a meter that is not in the Plan": {Product: "demo", Scope: pb.Scope_SCOPE_CUSTOMER, ScopeId: "c", Meter: "demo.other", Amount: 1, Id: newID(t)},
		"an id that is not a UUIDv7":      {Product: "demo", Scope: pb.Scope_SCOPE_CUSTOMER, ScopeId: "c", Meter: "demo.things", Amount: 1, Id: "not-an-id"},
	} {
		_, err := c.Admit(context.Background(), connect.NewRequest(req))
		if connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Errorf("%s: want invalid_argument, got %v", name, err)
		}
	}
}

// TestRequestSizeBound: the sidecar reads at most ReadMaxBytes of a request message. A request with a large authorization that fits is
// served, and one over the limit is answered resource_exhausted before the block sees it, so that a peer cannot make the process hold a
// message of any size.
func TestRequestSizeBound(t *testing.T) {
	path := sock(t)
	start(t, path, &Deps{Counter: quota.NewMemory()}, "--services", "quota", "--plan", writePlan(t, planJSON))
	c := client(path)
	req := func(authorization int) *connect.Request[pb.AdmitRequest] {
		return connect.NewRequest(&pb.AdmitRequest{
			Product: "demo", Scope: pb.Scope_SCOPE_CUSTOMER, ScopeId: "cust-1", Meter: "demo.things", Amount: 1, Id: newID(t),
			Authorization: make([]byte, authorization),
		})
	}
	if res, err := c.Admit(context.Background(), req(ReadMaxBytes/2)); err != nil || res.Msg.GetOutcome() != pb.Outcome_OUTCOME_ADMITTED {
		t.Fatalf("a request of half the limit: %v, %v", res, err)
	}
	if _, err := c.Admit(context.Background(), req(ReadMaxBytes+1)); connect.CodeOf(err) != connect.CodeResourceExhausted {
		t.Fatalf("a request over the limit: want resource_exhausted, got %v", err)
	}
	if r := admit(t, c, "cust-2", newID(t)); r.GetOutcome() != pb.Outcome_OUTCOME_ADMITTED {
		t.Fatalf("the sidecar must serve after a refused request: %v", r)
	}
}

// TestProbe: the probe is the sidecar's own plain GET, as a function and as the subcommand the container runs.
func TestProbe(t *testing.T) {
	path := sock(t)
	start(t, path, &Deps{Counter: quota.NewMemory()}, "--services", "quota", "--plan", writePlan(t, planJSON))
	if err := Probe(context.Background(), path, time.Second); err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	if code := Run(context.Background(), "", []string{"probe", "--socket", path}, &out, &errb, nil); code != 0 {
		t.Fatalf("probe exited %d: %s", code, errb.String())
	}
	missing := filepath.Join(filepath.Dir(path), "none.sock")
	if code := Run(context.Background(), "", []string{"probe", "--socket", missing, "--timeout", "200ms"}, &out, &errb, nil); code != 1 {
		t.Fatalf("probe of a socket that is not there exited %d, want 1", code)
	}
	if code := Run(context.Background(), "", []string{"probe"}, &out, &errb, nil); code != 2 {
		t.Fatalf("probe with no socket exited %d, want 2", code)
	}
}

// TestProbeSeesNoStore: the probe answers while the store is down, because it asks the store nothing.
func TestProbeSeesNoStore(t *testing.T) {
	path := sock(t)
	down := conformance.NewOutage(quota.NewMemory())
	down.Set(true)
	start(t, path, &Deps{Counter: down, Limits: down.Limits(quota.NewMemoryLimits())}, "--services", "quota", "--plan", writePlan(t, planJSON))
	if err := Probe(context.Background(), path, time.Second); err != nil {
		t.Fatalf("a store that does not answer must not fail the probe: %v", err)
	}
	// The same store is down for Admit: a decision, UNAVAILABLE (the line fails closed), not an error.
	if r := admit(t, client(path), "c", newID(t)); r.GetOutcome() != pb.Outcome_OUTCOME_UNAVAILABLE || r.GetHttpStatus() != 503 {
		t.Fatalf("a store down: %v", r)
	}
}

// TestGuard: the socket is private by default, and a list of uids admits the sidecar's own uid too, so that its probe is not refused.
func TestGuard(t *testing.T) {
	path := sock(t)
	// A list that names another uid only: the probe, which runs as this process's uid, must still pass.
	start(t, path, &Deps{Counter: quota.NewMemory()}, "--services", "quota", "--plan", writePlan(t, planJSON), "--allow-uid", "4242")
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode()&os.ModeSocket == 0 || fi.Mode().Perm() != 0o600 {
		t.Fatalf("the socket is %v, want a socket of mode 0600", fi.Mode())
	}
	if err := Probe(context.Background(), path, time.Second); err != nil {
		t.Fatalf("the probe was refused: %v", err)
	}
}

// TestWithOwnUID is the matrix of the guard: who is admitted for each way of naming the callers.
func TestWithOwnUID(t *testing.T) {
	const own = uint32(1000)
	for _, c := range []struct {
		name  string
		allow socket.Allow
		uid   uint32
		want  bool
	}{
		{"default, own", socket.AllowSameUID(), own, true},
		{"default, other", socket.AllowSameUID(), 4242, false},
		{"any, other", socket.AllowAnyUID(), 4242, true},
		{"list, the listed", socket.AllowUIDs(4242), 4242, true},
		{"list, own is added", socket.AllowUIDs(4242), own, true},
		{"list, another is refused", socket.AllowUIDs(4242), 4243, false},
		{"list, root is refused", socket.AllowUIDs(4242), 0, false},
	} {
		got := withOwnUID(c.allow, own).Admits(c.uid, own)
		if got != c.want {
			t.Errorf("%s: admitted %v, want %v", c.name, got, c.want)
		}
	}
}

// TestGuardRefusesOnTheSocket: a refusal of the guard reaches a caller over the socket as permission_denied, reason caller. The server is
// started with socket.Serve and a list that admits nobody, to show that the mux the sidecar builds sits behind the guard.
func TestGuardRefusesOnTheSocket(t *testing.T) {
	path := sock(t)
	mux, err := mount(Config{Services: []string{"quota"}, Plans: []*quota.Plan{conformance.Plans()[0]}}, Deps{Counter: quota.NewMemory()})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- socket.Serve(ctx, socket.Config{Socket: path, Allow: socket.AllowUIDs()}, "/", mux) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("serve: %v", err)
		}
	})
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(path); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no socket")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := Probe(ctx, path, time.Second); err == nil {
		t.Fatal("the probe passed a guard that admits nobody")
	}
	_, err = client(path).Admit(ctx, connect.NewRequest(&pb.AdmitRequest{Product: conformance.Product}))
	if connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("want permission_denied, got %v", err)
	}
}

// TestRegistrationPoint: a registered service is mounted at its path when --services names it, and is not otherwise; a path no service
// holds is a 404, which a Connect client reads as Unimplemented.
func TestRegistrationPoint(t *testing.T) {
	register("fake", func(Config, Deps) (Service, error) {
		return Service{Path: "/fake.v1.Fake/", Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) })}, nil
	})
	t.Cleanup(func() { unregister("fake") })

	get := func(path, p string) int {
		t.Helper()
		req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://sidecar"+p, http.NoBody)
		res, err := socket.Client(path).Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		return res.StatusCode
	}

	with := sock(t)
	start(t, with, &Deps{Counter: quota.NewMemory()}, "--services", "quota,fake", "--plan", writePlan(t, planJSON))
	if got := get(with, "/fake.v1.Fake/Call"); got != http.StatusTeapot {
		t.Fatalf("a registered service named in --services: %d", got)
	}

	without := sock(t)
	start(t, without, &Deps{Counter: quota.NewMemory()}, "--services", "quota", "--plan", writePlan(t, planJSON))
	if got := get(without, "/fake.v1.Fake/Call"); got != http.StatusNotFound {
		t.Fatalf("a service not named in --services must not be mounted: %d", got)
	}
	_, err := quotav1alpha1connect.NewQuotaServiceClient(socket.Client(without), "http://sidecar/other").Admit(context.Background(), connect.NewRequest(&pb.AdmitRequest{}))
	if connect.CodeOf(err) != connect.CodeUnimplemented {
		t.Fatalf("a call to a path no service holds: want unimplemented, got %v", err)
	}
}

// TestCommandLine: what serve and check refuse, with the exit status.
func TestCommandLine(t *testing.T) {
	good := writePlan(t, planJSON)
	bad := writePlan(t, `{"kind":"QuotaPlan","product":"demo","lines":[],"price":3}`)
	for _, c := range []struct {
		name string
		args []string
		want int
		msg  string
	}{
		{"no services", []string{"serve", "--socket", "/nonexistent/q.sock", "--plan", good}, 2, "--services is required"},
		{"emit without its flags", []string{"serve", "--socket", "/nonexistent/q.sock", "--services", "emit"}, 2, "--audit-table is required with the emit service"},
		{"quota without a Plan", []string{"check", "--services", "quota"}, 2, "--plan is required with the quota service"},
		{"an unknown service", []string{"serve", "--socket", "/nonexistent/q.sock", "--services", "quota,nothing"}, 2, `"nothing" is not a service`},
		{"a service named twice", []string{"serve", "--socket", "/nonexistent/q.sock", "--services", "quota,quota", "--plan", good}, 2, "named twice"},
		{"no socket", []string{"serve", "--services", "quota", "--plan", good}, 2, "--socket is required"},
		{"no store with the quota service", []string{"serve", "--socket", "/nonexistent/q.sock", "--services", "quota", "--plan", good}, 2, "--store-socket is required"},
		{"two guards", []string{"serve", "--socket", "/nonexistent/q.sock", "--services", "quota", "--allow-any-uid", "--allow-uid", "5", "--plan", good}, 2, "exclude each other"},
		{"a stray argument", []string{"serve", "--socket", "/nonexistent/q.sock", "--services", "quota", "x"}, 2, "unexpected argument"},
		{"a Plan that does not validate", []string{"check", "--services", "quota", "--plan", bad}, 1, "--plan"},
		{"a Plan that is not there", []string{"check", "--services", "quota", "--plan", "/nonexistent/plan.json"}, 1, "cannot be read"},
		{"check passes", []string{"check", "--services", "quota", "--plan", good}, 0, ""},
		{"an unknown command", []string{"frobnicate"}, 2, "unknown command"},
		{"no command", nil, 2, "usage"},
	} {
		var out, errb bytes.Buffer
		if got := Run(context.Background(), "", c.args, &out, &errb, nil); got != c.want {
			t.Errorf("%s: exit %d, want %d (%s)", c.name, got, c.want, errb.String())
			continue
		}
		if !strings.Contains(errb.String(), c.msg) {
			t.Errorf("%s: stderr %q does not say %q", c.name, errb.String(), c.msg)
		}
	}
}

// TestServeNeedsAPlan: the quota service has no default Plan, and a sidecar that cannot start leaves no socket.
func TestServeNeedsAPlan(t *testing.T) {
	path := sock(t)
	var out, errb bytes.Buffer
	code := Run(context.Background(), "", []string{"serve", "--socket", path, "--services", "quota"}, &out, &errb, &Deps{Counter: quota.NewMemory()})
	if code != 2 || !strings.Contains(errb.String(), "--plan is required") {
		t.Fatalf("exit %d: %s", code, errb.String())
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a sidecar that failed to start left a socket: %v", err)
	}
}

func TestVersion(t *testing.T) {
	var out, errb bytes.Buffer
	if code := Run(context.Background(), "v9.9.9", []string{"--version"}, &out, &errb, nil); code != 0 || strings.TrimSpace(out.String()) != "v9.9.9" {
		t.Fatalf("exit %d, %q", code, out.String())
	}
}
