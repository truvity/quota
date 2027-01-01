package service_test

import (
	"context"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/truvity/quota"
	pb "github.com/truvity/quota/gen/quota/v1alpha1"
	"github.com/truvity/quota/internal/service"
)

// logged is the log of an instance after it has stopped.
func logged(in *instance) string {
	in.stop()
	<-in.done
	return in.log.String()
}

// late is quota.Memory that applies an add and then does not answer it.
type late struct {
	*quota.Memory
	first chan struct{} // closed once: the first add is not answered, the others are
}

func (l late) Add(ctx context.Context, key string, delta, ceiling int64, expiresAt time.Time, idem string) (quota.AddResult, error) {
	res, err := l.Memory.Add(ctx, key, delta, ceiling, expiresAt, idem)
	select {
	case <-l.first:
		return res, err
	default:
		close(l.first)
		<-ctx.Done()
		return quota.AddResult{}, ctx.Err()
	}
}

// An add that was counted and answered unavailable is counted once when it is repeated with the same id.
func TestARepeatAfterACountedUnavailableCountsOnce(t *testing.T) {
	e := newEnv(t)
	in := e.ready(t, over(late{Memory: quota.NewMemory(), first: make(chan struct{})}), "--store-timeout", "100ms")
	c := e.client(t, in, e.good(t, "spender"))
	id := newID()
	res, err := c.Admit(context.Background(), admitRequest(product, meterClosed, "c1", id))
	if err != nil || res.Msg.GetOutcome() != pb.Outcome_OUTCOME_UNAVAILABLE {
		t.Fatal(res, err)
	}
	res, err = c.Admit(context.Background(), admitRequest(product, meterClosed, "c1", id))
	if err != nil || res.Msg.GetOutcome() != pb.Outcome_OUTCOME_ADMITTED || !res.Msg.GetReplayed() {
		t.Fatal("the repeat:", res, err)
	}
	if got := used(t, c, meterClosed, "c1"); got != 1 {
		t.Fatalf("used %d, want 1", got)
	}
}

func TestTheMarkerOfAnotherProduct(t *testing.T) {
	e := newEnv(t)
	limits := quota.NewMemory()
	if err := limits.PutItem(context.Background(), service.MarkerKey, []byte(service.MarkerValue("other"))); err != nil {
		t.Fatal(err)
	}
	in := e.ready(t, service.Deps{Counter: quota.NewMemory(), LimitItems: limits})
	neverLetIn(t, e.client(t, in, e.good(t, "both")))
	if log := logged(in); !strings.Contains(log, "holds the marker of another product") {
		t.Fatal(log)
	}
}

func TestInitLimitsAndItsWayBack(t *testing.T) {
	e := newEnv(t)
	mem := quota.NewMemory()
	path := serveDriver(t, mem)
	other := filepath.Join(t.TempDir(), "other.json")
	if err := os.WriteFile(other, []byte(`{"kind":"QuotaPlan","product":"other","lines":[{"meter":"tokens","period":"month","ceiling":1,"scope":"customer","fail":"closed"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	// The one table is reached as the limits' to write, and as the counters' to remove: the mistake that --remove is the way back from.
	run := func(plan string, extra ...string) (int, string) {
		socket := "--limits-store-socket"
		if len(extra) > 0 && extra[0] == "--remove" {
			socket = "--store-socket"
		}
		return command(t, append([]string{"init-limits", socket, path, "--plan", plan}, extra...)...)
	}
	marker := func() string {
		v, _, _ := mem.GetItem(context.Background(), service.MarkerKey)
		return string(v)
	}
	if s, out := command(t, "init-limits", "--limits-store-socket", path); s != 2 {
		t.Fatalf("without --plan: %d %s", s, out)
	}
	if s, out := run(e.planFile); s != 0 || marker() != service.MarkerValue(product) {
		t.Fatalf("%d %s %s", s, out, marker())
	}
	for _, extra := range [][]string{nil, {"--remove"}} {
		if s, out := run(other, extra...); s != 1 || marker() != service.MarkerValue(product) {
			t.Fatalf("another product's %v: %d %s", extra, s, out)
		}
	}
	for _, args := range [][]string{
		{"--remove", "--limits-store-socket", path},
		{"--remove", "--store-socket", path, "--limits-store-socket", path},
		{"--store-socket", path},
	} {
		s, out := command(t, append([]string{"init-limits", "--plan", e.planFile}, args...)...)
		if s != 2 || marker() != service.MarkerValue(product) {
			t.Fatalf("%v: %d %s", args, s, out)
		}
	}
	if s, out := run(e.planFile, "--remove"); s != 0 || marker() != "" {
		t.Fatalf("--remove: %d %s", s, out)
	}
	if s, out := run(e.planFile, "--remove"); s != 1 {
		t.Fatalf("--remove of nothing: %d %s", s, out)
	}
	if _, out := run(e.planFile, "-h"); !strings.Contains(out, "counters' table") || !strings.Contains(out, "quota-service/limits-marker") {
		t.Fatal(out)
	}
}

func TestCopyLimitsRefusesWhatIsNoCopy(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	from, to := quota.NewMemory(), quota.NewMemory()
	withMarker(to)
	source, target := serveDriver(t, from), serveDriver(t, to)
	list := filepath.Join(t.TempDir(), "list")
	write := func(s string) {
		if err := os.WriteFile(list, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	run := func(from, to string, extra ...string) (int, string) {
		return command(t, append([]string{"copy-limits", "--from", from, "--to", to, "--plan", e.planFile, "--list", list}, extra...)...)
	}

	write("# nobody\n")
	if s, out := run(source, target); s != 1 || !strings.Contains(out, "names no customer") {
		t.Fatalf("an empty list: %d %s", s, out)
	}
	write("example customer c-blocked tokens\nexample customer c-free tokens\n")
	if s, out := run(source, target); s != 1 || !strings.Contains(out, "no listed customer has a limit") || strings.Contains(out, "c-free") {
		t.Fatalf("nothing in the source: %d %s", s, out)
	}
	if _, out := run(source, target, "--show-ids"); !strings.Contains(out, "no limit in the source (customer c-free)") {
		t.Fatal(out)
	}
	if s, out := run(serveDriver(t, to), target); s != 1 || !strings.Contains(out, "one table") {
		t.Fatalf("one table under two sockets: %d %s", s, out)
	}
	if _, found, _ := to.GetItem(ctx, "quota-service/copy-probe"); found {
		t.Fatal("the probe was left")
	}

	limits := func(m *quota.Memory) quota.Limits { return quota.ItemLimits(m) }
	put := func(m *quota.Memory, ceiling int64, at time.Time) {
		if err := limits(m).PutLimit(ctx, blocked, quota.Limit{Ceiling: ceiling, UpdatedAt: at}); err != nil {
			t.Fatal(err)
		}
	}
	has := func() int64 {
		l, _, err := limits(to).GetLimit(ctx, blocked)
		if err != nil {
			t.Fatal(err)
		}
		return l.Ceiling
	}
	now := time.Now()
	put(from, 3, now.Add(-time.Hour))
	put(to, 3, now) // the same limit, written at another time
	if s, out := run(source, target); s != 0 || !strings.Contains(out, "there already 1") || !strings.Contains(out, "1 of the 2 listed have no limit") {
		t.Fatalf("the same limit: %d %s", s, out)
	}
	put(to, 5, now) // newer in the target
	if s, out := run(source, target, "--overwrite"); s != 1 || !strings.Contains(out, "newer than the source's") || has() != 5 {
		t.Fatalf("a newer limit of the target: %d %s", s, out)
	}
	put(to, 5, now.Add(-2*time.Hour)) // older in the target
	if s, out := run(source, target, "--overwrite"); s != 0 || has() != 3 {
		t.Fatalf("an older limit of the target: %d %s", s, out)
	}
}

func TestTheHealthPortIsHeldSmall(t *testing.T) {
	e := newEnv(t)
	in := e.ready(t, memory())
	req, err := http.NewRequest(http.MethodGet, "http://"+in.health+"/livez", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Filler", strings.Repeat("a", 12<<10))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	if res.StatusCode != http.StatusRequestHeaderFieldsTooLarge {
		t.Fatalf("a large header: %d", res.StatusCode)
	}

	// Connections that say nothing do not keep a probe from its answer.
	var idle []net.Conn
	defer func() {
		for _, c := range idle {
			_ = c.Close()
		}
	}()
	for range 900 {
		c, err := net.Dial("tcp", in.health)
		if err != nil {
			t.Fatal(err)
		}
		idle = append(idle, c)
	}
	began := time.Now()
	if status := in.probe(t, "/livez"); status != http.StatusOK || time.Since(began) > time.Second {
		t.Fatalf("status %d after %s", status, time.Since(began))
	}
}

func TestFailedHandshakesAreOneLine(t *testing.T) {
	e := newEnv(t)
	in := e.ready(t, memory())
	for range 5 {
		c, err := net.Dial("tcp", in.addr)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = c.Write([]byte("GET / HTTP/1.1\r\n\r\n"))
		_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
		for buf := make([]byte, 512); ; {
			if _, err := c.Read(buf); err != nil {
				break
			}
		}
		_ = c.Close()
	}
	time.Sleep(100 * time.Millisecond)
	log := logged(in)
	if n := strings.Count(log, "a TLS handshake failed"); n != 1 {
		t.Fatalf("%d lines about handshakes:\n%s", n, log)
	}
}

func TestLargestMessage(t *testing.T) {
	e := newEnv(t)
	in := e.ready(t, memory())
	c := e.client(t, in, e.good(t, "spender"))
	admit := func(n int) error {
		req := admitRequest(product, meterClosed, strings.Repeat("c", 128), newID())
		req.Msg.Authorization = make([]byte, n)
		_, err := c.Admit(context.Background(), req)
		return err
	}
	if err := admit(40 << 10); err != nil {
		t.Fatal(err)
	}
	if err := admit(70 << 10); connect.CodeOf(err) != connect.CodeResourceExhausted {
		t.Fatalf("70 KiB: %v", err)
	}
}

// A caller that leaves Usage or Admit says nothing about a store that answers inside the budget, and a store that does not is counted
// and logged when the budget ends, the caller gone or not.
func TestACallerWhoLeftAndTheStore(t *testing.T) {
	for name, silent := range map[string]bool{"the store answers late for the caller": false, "the store is silent": true} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			limits := newFaulty(200 * time.Millisecond)
			withMarker(limits.Memory)
			in := e.ready(t, service.Deps{Counter: quota.NewMemory(), LimitItems: limits}, "--store-timeout", "800ms")
			limits.hangItems.Store(silent)
			c := e.client(t, in, e.good(t, "spender"))
			for _, call := range []calls{fiveCalls[0], fiveCalls[4]} {
				ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
				err := call.do(ctx, c, product)
				cancel()
				if connect.CodeOf(err) != connect.CodeDeadlineExceeded {
					t.Fatalf("%s: %v", call.name, err)
				}
			}
			time.Sleep(1200 * time.Millisecond)
			if log := logged(in); strings.Contains(log, "the store gives no answer") != silent {
				t.Fatal(log)
			}
		})
	}
}

func TestSetLimitHasMoreTimeThanAQuestion(t *testing.T) {
	e := newEnv(t)
	limits := newFaulty(200 * time.Millisecond)
	withMarker(limits.Memory)
	in := e.ready(t, service.Deps{Counter: quota.NewMemory(), LimitItems: limits})
	c := e.client(t, in, e.good(t, "both"))
	// SetLimit reads the marker and writes: 400 ms of a 1 s budget. GetLimit's read and marker pass the question's 150 ms.
	for _, call := range []calls{fiveCalls[1], fiveCalls[3]} {
		if err := call.do(context.Background(), c, product); err != nil {
			t.Fatalf("%s: %v", call.name, err)
		}
	}
	wantRefused(t, fiveCalls[2].do(context.Background(), c, product), connect.CodeUnavailable, "store")
}

// A counter driver that takes the connection and says nothing does not hang the start.
func TestASilentCounterDriverEndsTheStart(t *testing.T) {
	e := newEnv(t)
	dir, err := os.MkdirTemp("", "q")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	ln, err := net.Listen("unix", filepath.Join(dir, "s"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	began := time.Now()
	s, out := command(t, append(e.args(), "--store-socket", filepath.Join(dir, "s"), "--limits-store-socket", serveDriver(t, quota.NewMemory()))...)
	if took := time.Since(began); s != 1 || took > 8*time.Second {
		t.Fatalf("exit %d after %s: %s", s, took, out)
	}
}

func TestSettingsPastTheirBounds(t *testing.T) {
	e := newEnv(t)
	good := []string{"check", "--token-audience", audience, "--plan", e.planFile, "--caller", "sa:app/spender=spend"}
	for name, extra := range map[string][]string{
		"a deadline past the stop":     {"--default-deadline", "5s"},
		"a store limit past it":        {"--store-timeout", "4500ms", "--default-deadline", "4s"},
		"a write limit past the stop":  {"--store-write-timeout", "5s"},
		"no write limit":               {"--store-write-timeout", "0s"},
		"a project that is no name":    {"--token-audience", "quota-service.a/b"},
		"a project with a dot":         {"--token-audience", "quota-service.a.b"},
		"a project in capital letters": {"--token-audience", "quota-service.Example"},
	} {
		if s, out := command(t, append(good, extra...)...); s != 2 {
			t.Errorf("%s: %d %s", name, s, out)
		}
	}
}
