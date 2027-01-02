package service_test

import (
	"context"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"atoom.id/socket/sockettest"

	"github.com/truvity/quota/client"
	pb "github.com/truvity/quota/client/gen/quotaclient/v1alpha1"
)

// The thin client against the service. A test here checks a promise, which has to hold on any machine, and only logs speed.
//
// asInstalled and the client's default times are what a product meets. With them a slow machine may leave a question without a
// verdict (its store is limited to 150 ms, a try of the client to 200 ms), so a test that needs every question to have one uses
// patient for the service and roomy for the client, and says so.
func asInstalled(s *stack) { s.storeTimeout = 0 }

// patient gives the store time that no loaded disk takes. The service's longest deadline is 4 s.
func patient(s *stack) { s.storeTimeout, s.deadline = 3*time.Second, 3500*time.Millisecond }

var roomy = client.Times{Total: 10 * time.Second, FirstTry: 5 * time.Second}

// safety is how long a question of a client with default times may take at the most. The client's promise is 0.5 s; the rest is
// room for a loaded machine, and the slowest one of a run is in its log.
const safety = 5 * time.Second

// front is what a Kubernetes Service is to a client: one address, and a new connection goes to a ready copy. A connection that is
// open stays on its copy.
type front struct {
	addr     string
	accepted atomic.Int64

	mu    sync.Mutex
	ready []string
	next  int
	open  []net.Conn
	last  string // the copy that the newest connection was sent to
}

// lastCopy is the address of the copy that the newest connection was sent to.
func (f *front) lastCopy() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.last
}

func newFront(t *testing.T, copies ...*copyOf) *front {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &front{addr: ln.Addr().String()}
	for _, c := range copies {
		f.add(c)
	}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			in, err := ln.Accept()
			if err != nil {
				return
			}
			f.accepted.Add(1)
			wg.Add(1)
			go func() {
				defer wg.Done()
				f.forward(in)
			}()
		}
	}()
	t.Cleanup(func() {
		_ = ln.Close()
		f.mu.Lock()
		for _, c := range f.open {
			_ = c.Close()
		}
		f.mu.Unlock()
		wg.Wait()
	})
	return f
}

// forward joins a connection to a ready copy until either end closes it. Without a ready copy it is closed at once.
func (f *front) forward(in net.Conn) {
	defer func() { _ = in.Close() }()
	to, ok := f.pick()
	if !ok {
		return
	}
	out, err := net.Dial("tcp", to)
	if err != nil {
		return
	}
	defer func() { _ = out.Close() }()
	f.mu.Lock()
	f.open = append(f.open, in, out)
	f.last = to
	f.mu.Unlock()
	done := make(chan struct{}, 2)
	pipe := func(dst, src net.Conn) {
		_, _ = io.Copy(dst, src)
		done <- struct{}{}
	}
	go pipe(out, in)
	go pipe(in, out)
	<-done
	_ = in.Close()
	_ = out.Close()
	<-done
}

func (f *front) add(c *copyOf) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ready = append(f.ready, c.addr)
}

func (f *front) remove(c *copyOf) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ready = slices.DeleteFunc(f.ready, func(a string) bool { return a == c.addr })
}

func (f *front) pick() (string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.ready) == 0 {
		return "", false
	}
	f.next++
	return f.ready[f.next%len(f.ready)], true
}

// asked is a client and every decision that its hook was told of.
type asked struct {
	*client.Client

	mu     sync.Mutex
	events []client.Event
}

func (a *asked) seen() []client.Event {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.events)
}

// token is a token of the caller for the audience that ends at exp.
func (s *stack) token(t *testing.T, aud, caller string, exp time.Time) string {
	t.Helper()
	issued := time.Now()
	if exp.Before(issued) {
		issued = exp.Add(-5 * time.Minute)
	}
	claims := s.issuer.Claims(aud, "app", caller, issued)
	claims["exp"] = exp.Unix()
	return s.issuer.Mint(t, sockettest.Token{Claims: claims})
}

// client is the thin client as its README sets it up, with token in the file it reads. The meter tokens is refused without an answer
// and the meter pages lets pass, as their fail modes in the Plan.
func (s *stack) client(t *testing.T, addr, token string, times ...client.Times) *asked {
	t.Helper()
	f, err := os.CreateTemp(s.dir, "token")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(token); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	a := &asked{}
	var transports []*http.Transport
	var mu sync.Mutex
	var set client.Times // the defaults
	if len(times) > 0 {
		set = times[0]
	}
	a.Client, err = client.New(client.Config{
		Times:   set,
		BaseURL: "https://" + addr,
		NewTransport: func() http.RoundTripper {
			tr := &http.Transport{
				TLSClientConfig:     &tls.Config{RootCAs: s.roots, MinVersion: tls.VersionTLS13},
				ForceAttemptHTTP2:   true,
				TLSHandshakeTimeout: 5 * time.Second,
				IdleConnTimeout:     time.Minute,
			}
			mu.Lock()
			defer mu.Unlock()
			transports = append(transports, tr)
			return tr
		},
		Tokens:   client.FileToken(f.Name()),
		NoAnswer: map[string]client.Rule{meterClosed: client.Refuse, meterOpen: client.LetPass},
		Hooks: client.Hooks{Decided: func(_ context.Context, e client.Event) {
			a.mu.Lock()
			defer a.mu.Unlock()
			a.events = append(a.events, e)
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		mu.Lock()
		defer mu.Unlock()
		for _, tr := range transports {
			tr.CloseIdleConnections()
		}
	})
	return a
}

func (s *stack) good(t *testing.T, addr string, times ...client.Times) *asked {
	t.Helper()
	return s.client(t, addr, s.token(t, audience, "both", time.Now().Add(10*time.Minute)), times...)
}

func question(meter, customer, id string) *pb.AdmitRequest {
	return &pb.AdmitRequest{Product: product, Scope: pb.Scope_SCOPE_CUSTOMER, ScopeId: customer, Meter: meter, Amount: 1, Id: id}
}

func (a *asked) ask(t *testing.T, meter, customer string) client.Decision {
	t.Helper()
	d, err := a.Admit(context.Background(), question(meter, customer, newID()))
	if err != nil {
		t.Errorf("Admit: %v", err)
	}
	return d
}

// atOnce asks n questions together.
func (a *asked) atOnce(t *testing.T, n int, meter, customer string) []client.Decision {
	t.Helper()
	out := make([]client.Decision, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out[i] = a.ask(t, meter, customer)
		}()
	}
	wg.Wait()
	return out
}

// A plain call is repeated here when the store is slow: what these tests check is not that a single one succeeds.
const plainTries = 20

func (a *asked) limit(t *testing.T, meter, customer string, ceiling int64) {
	t.Helper()
	var err error
	for range plainTries {
		if _, err = a.SetLimit(context.Background(), &pb.SetLimitRequest{
			Product: product, Scope: pb.Scope_SCOPE_CUSTOMER, ScopeId: customer, Meter: meter, Ceiling: ceiling,
		}); err == nil {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("SetLimit: %v", err)
}

func (a *asked) count(t *testing.T, meter, customer string) int64 {
	t.Helper()
	var err error
	var res *pb.UsageResponse
	for range plainTries {
		if res, err = a.Usage(context.Background(), &pb.UsageRequest{Product: product, Scope: pb.Scope_SCOPE_CUSTOMER, ScopeId: customer}); err == nil {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("Usage: %v", err)
	}
	for _, m := range res.GetMeters() {
		if m.GetMeter() == meter {
			return m.GetUsed()
		}
	}
	t.Fatalf("Usage has no meter %s", meter)
	return 0
}

// warm asks until a question is admitted, so that the client has its connection and both copies are awake.
func (a *asked) warm(t *testing.T, meter, customer string) {
	t.Helper()
	var d client.Decision
	for range plainTries {
		if d = a.ask(t, meter, customer); d.Reason == client.ReasonAdmitted {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("no question was admitted: %+v", d)
}

// heard is what the hook was told: decisions by reason, and the questions that took two tries.
type heard struct {
	reasons              map[client.Reason]int
	all, repeats, alerts int
	slowest              time.Duration
}

func hear(events []client.Event) heard {
	out := heard{reasons: map[client.Reason]int{}, all: len(events)}
	for _, e := range events {
		out.reasons[e.Reason]++
		if e.Tries > 1 {
			out.repeats++
		}
		if e.Alert {
			out.alerts++
		}
		out.slowest = max(out.slowest, e.Elapsed)
	}
	return out
}

func TestClientFiveCalls(t *testing.T) {
	// patient and roomy: every call here has to have its answer.
	s := newStack(t, patient)
	c := s.good(t, newFront(t, s.a, s.b).addr, roomy)
	ctx := context.Background()
	c.limit(t, meterClosed, "c1", 2)
	got, err := c.GetLimit(ctx, &pb.GetLimitRequest{Product: product, Scope: pb.Scope_SCOPE_CUSTOMER, ScopeId: "c1", Meter: meterClosed})
	if err != nil || got.GetCeiling() != 2 {
		t.Fatalf("GetLimit: %v %v", got, err)
	}
	for i, want := range []client.Reason{client.ReasonAdmitted, client.ReasonAdmitted, client.ReasonExhausted} {
		if d := c.ask(t, meterClosed, "c1"); d.Reason != want || d.Work != (want == client.ReasonAdmitted) || d.Alert {
			t.Fatalf("question %d: %+v", i, d)
		}
	}
	if n := c.count(t, meterClosed, "c1"); n != 2 {
		t.Fatalf("used %d", n)
	}
	if _, err := c.DeleteLimit(ctx, &pb.DeleteLimitRequest{Product: product, Scope: pb.Scope_SCOPE_CUSTOMER, ScopeId: "c1", Meter: meterClosed}); err != nil {
		t.Fatalf("DeleteLimit: %v", err)
	}
	if d := c.ask(t, meterClosed, "c1"); d.Reason != client.ReasonAdmitted {
		t.Fatalf("after DeleteLimit: %+v", d)
	}
}

// The promise at a ceiling, as a product meets it: a question may go without a verdict on a slow machine, and still nothing is
// admitted or counted above the ceiling, and no id is counted twice.
func TestClientSixtyFourAtACeilingOfForty(t *testing.T) {
	s := newStack(t, asInstalled)
	f := newFront(t, s.a, s.b)
	c, probe := s.good(t, f.addr), s.good(t, f.addr)
	probe.limit(t, meterClosed, "c1", 40)

	var ids [64]string
	var first [64]client.Reason
	var wg sync.WaitGroup
	for i := range ids {
		ids[i] = newID()
		wg.Add(1)
		go func() {
			defer wg.Done()
			d, err := c.Admit(context.Background(), question(meterClosed, "c1", ids[i]))
			if err != nil {
				t.Errorf("Admit: %v", err)
			}
			first[i] = d.Reason
		}()
	}
	wg.Wait()

	var admitted, refused int
	var without []int
	for i, reason := range first {
		switch reason {
		case client.ReasonAdmitted:
			admitted++
		case client.ReasonExhausted:
			refused++
		case client.ReasonNoAnswer, client.ReasonUnavailable:
			without = append(without, i) // it may have been counted
		default:
			t.Errorf("question %d: %s", i, reason)
		}
	}
	used := probe.count(t, meterClosed, "c1")
	t.Logf("at once: admitted %d, refused at the ceiling %d, without a verdict %d, used %d", admitted, refused, len(without), used)
	if admitted > 40 || used > 40 || used < int64(admitted) {
		t.Fatalf("admitted %d, used %d, ceiling 40", admitted, used)
	}
	// Nothing is given back, so a refusal is real only if the counter is full now.
	if refused > 0 && used != 40 {
		t.Fatalf("%d refused at the ceiling with %d of 40 used", refused, used)
	}

	// Each question without a verdict is asked again with its own id, one at a time, until it has one.
	again := 0
	for _, i := range without {
		var d client.Decision
		for range plainTries {
			var err error
			if d, err = c.Admit(context.Background(), question(meterClosed, "c1", ids[i])); err != nil {
				t.Fatalf("Admit: %v", err)
			}
			again++
			if d.Reason == client.ReasonAdmitted || d.Reason == client.ReasonExhausted {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		switch d.Reason {
		case client.ReasonAdmitted:
			admitted++
			first[i] = d.Reason
		case client.ReasonExhausted:
		default:
			t.Fatalf("question %d has no verdict after %d tries: %+v", i, plainTries, d)
		}
	}
	used = probe.count(t, meterClosed, "c1")
	t.Logf("asked again %d times: admitted %d ids, used %d", again, admitted, used)
	// 40 ids admitted and 40 counted: none twice, none lost.
	if admitted != 40 || used != 40 {
		t.Fatalf("admitted %d ids, used %d; want 40 and 40", admitted, used)
	}
	// An id that was admitted stays admitted at a full counter, and is not counted again.
	for i, reason := range first {
		if reason != client.ReasonAdmitted {
			continue
		}
		var d client.Decision
		for range plainTries {
			d, _ = c.Admit(context.Background(), question(meterClosed, "c1", ids[i]))
			if d.Reason == client.ReasonAdmitted || d.Reason == client.ReasonExhausted {
				break
			}
		}
		if d.Reason != client.ReasonAdmitted {
			t.Fatalf("an admitted id, asked again: %+v", d)
		}
		break
	}
	if used = probe.count(t, meterClosed, "c1"); used != 40 {
		t.Fatalf("used %d after an id was asked again", used)
	}
}

// With time enough for every question to have its verdict, the split is exact.
func TestClientSixtyFourAtACeilingOfFortyAllAnswered(t *testing.T) {
	s := newStack(t, patient)
	f := newFront(t, s.a, s.b)
	c := s.good(t, f.addr, roomy)
	c.limit(t, meterClosed, "c1", 40)
	reasons := map[client.Reason]int{}
	for _, d := range c.atOnce(t, 64, meterClosed, "c1") {
		reasons[d.Reason]++
	}
	used := c.count(t, meterClosed, "c1")
	t.Logf("%v, used %d, slowest %s", reasons, used, hear(c.seen()).slowest)
	if reasons[client.ReasonAdmitted] != 40 || reasons[client.ReasonExhausted] != 24 || used != 40 {
		t.Fatalf("%v, used %d; want 40 admitted and 24 exhausted", reasons, used)
	}
}

// under runs each of n workers, asking one question after the other, until the function it returns is called.
func under(n int, ask func(worker int)) (stop func()) {
	quit := make(chan struct{})
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-quit:
					return
				case <-time.After(5 * time.Millisecond):
				}
				ask(i)
			}
		}()
	}
	return sync.OnceFunc(func() {
		close(quit)
		wg.Wait()
	})
}

func TestClientOneCopyKilledUnderLoad(t *testing.T) {
	s := newStack(t, asInstalled)
	f := newFront(t, s.a, s.b)
	c, probe := s.good(t, f.addr), s.good(t, f.addr)
	c.warm(t, meterClosed, "warm")
	// The copy that holds the client's connection is the one to kill.
	victim := s.a
	if f.lastCopy() == s.b.addr {
		victim = s.b
	}
	// One customer whose ceiling the load passes, and one whose ceiling it does not, whose count shows every id counted once.
	customers := []string{"small", "big"}
	probe.limit(t, meterClosed, "small", 200)
	probe.limit(t, meterClosed, "big", 1_000_000)
	var mu sync.Mutex
	admitted, without := map[string]int64{}, map[string]int64{}
	stop := under(20, func(worker int) {
		customer := customers[worker%2]
		d := c.ask(t, meterClosed, customer)
		mu.Lock()
		defer mu.Unlock()
		switch d.Reason {
		case client.ReasonAdmitted:
			admitted[customer]++
		case client.ReasonNoAnswer, client.ReasonUnavailable:
			without[customer]++
		}
	})
	defer stop()
	time.Sleep(500 * time.Millisecond)
	victim.kill()
	// A Service takes a moment to learn that a copy is gone: until then a new connection can be sent to it.
	time.Sleep(time.Second)
	f.remove(victim)
	time.Sleep(time.Second)
	stop()
	got := hear(c.seen())
	t.Logf("%d questions: %v, repeats %d, alerts %d, slowest %s, connections %d", got.all, got.reasons, got.repeats, got.alerts,
		got.slowest, f.accepted.Load())
	// The meter is refused without an answer, so a flag cannot come; "unavailable" is a slow store, and is counted below.
	if got.reasons[client.ReasonFault]+got.reasons[client.ReasonFlagged]+got.reasons[client.ReasonCancelled]+got.alerts != 0 {
		t.Errorf("a fault, a flag or an alert: %v, alerts %d", got.reasons, got.alerts)
	}
	if got.slowest > safety {
		t.Errorf("a question took %s", got.slowest)
	}
	if got.repeats+got.reasons[client.ReasonNoAnswer] == 0 {
		t.Error("the kill touched no question: the test showed nothing")
	}
	for _, customer := range customers {
		used := probe.count(t, meterClosed, customer)
		t.Logf("%s: admitted %d, without a verdict %d, used %d", customer, admitted[customer], without[customer], used)
		if used < admitted[customer] || used > admitted[customer]+without[customer] {
			t.Errorf("%s: used %d with %d admitted and %d without a verdict: an id counted twice, or an admission lost",
				customer, used, admitted[customer], without[customer])
		}
	}
	if used := probe.count(t, meterClosed, "small"); used > 200 || admitted["small"] > 200 {
		t.Errorf("over the ceiling of 200: used %d, admitted %d", used, admitted["small"])
	}
}

// preStop is the chart's shutdown.preStopSeconds.
const preStop = 10 * time.Second

// Each copy in turn: out of the Service, the chart's pause, SIGTERM, and then its successor. This is the order of a drain, in which
// one copy serves alone for a while; a rolling update of the chart starts the successor first.
//
// patient and roomy: a slow store answers "unavailable" with or without a restart, and that is not what a restart is asked about.
// With them every question has to be admitted, so a connection that a stopping copy breaks shows as a repeat in the log, a
// question that it loses as a refusal.
func TestClientRollingRestart(t *testing.T) {
	s := newStack(t, patient)
	f := newFront(t, s.a, s.b)
	c, probe := s.good(t, f.addr, roomy), s.good(t, f.addr, roomy)
	meters := []string{meterClosed, meterOpen}
	for _, meter := range meters {
		probe.limit(t, meter, "c1", 1_000_000)
	}
	stop := under(10, func(worker int) { c.ask(t, meters[worker%2], "c1") })
	defer stop()
	for i, old := range []*copyOf{s.a, s.b} {
		time.Sleep(300 * time.Millisecond)
		f.remove(old)
		time.Sleep(preStop)
		old.stop()
		if code := old.cmd.ProcessState.ExitCode(); code != 0 {
			t.Errorf("copy %d ended with %d", i, code)
		}
		f.add(s.startService("successor " + []string{"a", "b"}[i]))
	}
	time.Sleep(500 * time.Millisecond)
	stop()
	got := hear(c.seen())
	used := probe.count(t, meterClosed, "c1") + probe.count(t, meterOpen, "c1")
	t.Logf("%d questions: %v, repeats %d, used %d, slowest %s, connections %d", got.all, got.reasons, got.repeats, used,
		got.slowest, f.accepted.Load())
	if got.reasons[client.ReasonAdmitted] != got.all || got.alerts != 0 {
		t.Errorf("a question was refused or let pass: %v, alerts %d", got.reasons, got.alerts)
	}
	if used != int64(got.all) {
		t.Errorf("%d questions, %d counted", got.all, used)
	}
	if got.slowest > safety {
		t.Errorf("a question took %s", got.slowest)
	}
}

func TestClientBothCopiesDown(t *testing.T) {
	s := newStack(t, asInstalled)
	f := newFront(t, s.a, s.b)
	c := s.good(t, f.addr)
	c.warm(t, meterClosed, "c1")
	s.a.kill()
	s.b.kill()
	f.remove(s.a)
	f.remove(s.b)
	for _, tc := range []struct {
		meter string
		work  bool
	}{{meterClosed, false}, {meterOpen, true}} {
		before := len(c.seen())
		d := c.ask(t, tc.meter, "c1")
		events := c.seen()
		if d.Reason != client.ReasonNoAnswer || d.Work != tc.work || len(events) != before+1 || events[before].Work != tc.work ||
			events[before].Reason != client.ReasonNoAnswer || events[before].Elapsed > safety {
			t.Errorf("%s: %+v, hook %+v", tc.meter, d, events[before:])
		}
	}
}

// A driver that is stopped by SIGSTOP keeps its socket and says nothing: a silent store. The service keeps its 150 ms, and the
// client is roomy: what is checked is the service's answer, which a slow machine must not turn into "no answer".
func TestClientSilentStore(t *testing.T) {
	for _, which := range []string{"counters", "limits"} {
		t.Run(which, func(t *testing.T) {
			s := newStack(t, asInstalled)
			c := s.good(t, newFront(t, s.a, s.b).addr, roomy)
			for _, meter := range []string{meterClosed, meterOpen} {
				c.warm(t, meter, "c1")
			}
			tb := s.counters
			if which == "limits" {
				tb = s.limits
			}
			if err := tb.driver.cmd.Process.Signal(syscall.SIGSTOP); err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tb.driver.cmd.Process.Signal(syscall.SIGCONT) }()
			for i := range 6 {
				meter, reason := meterClosed, client.ReasonUnavailable
				if i%2 == 1 {
					meter, reason = meterOpen, client.ReasonFlagged
				}
				began := time.Now()
				d := c.ask(t, meter, "c1")
				took := time.Since(began)
				if d.Reason != reason || d.Work != (reason == client.ReasonFlagged) || d.Alert != (reason == client.ReasonFlagged) ||
					took > safety {
					t.Errorf("%s after %s: %+v", meter, took, d)
				}
				t.Logf("%s: %s after %s", meter, d.Reason, took)
			}
		})
	}
}

// A caller that the service refuses never does the work, whatever the meter's rule, and somebody is told. The client is roomy: a
// handshake that is too slow for the default times would be "no answer", which the meter's rule decides.
//
// The handshakes are logged and not bounded: with 40 questions at once on a client that has no connection, Go's transport dials
// for each one that waits, and a refused client loses its connection after every burst.
func TestClientRefusedCallers(t *testing.T) {
	s := newStack(t, asInstalled)
	for _, tc := range []struct {
		name, audience, caller string
		life                   time.Duration
	}{
		{"a caller that is not listed", audience, "nobody", 10 * time.Minute},
		{"a wrong audience", "quota-service.other", "both", 10 * time.Minute},
		{"an expired token", audience, "both", -5 * time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			token := s.token(t, tc.audience, tc.caller, time.Now().Add(tc.life))
			for _, meter := range []string{meterClosed, meterOpen} {
				f := newFront(t, s.a, s.b)
				c := s.client(t, f.addr, token, roomy)
				for round := range 2 {
					for i, d := range c.atOnce(t, 40, meter, "c1") {
						if d.Work || d.Reason != client.ReasonFault || !d.Alert {
							t.Errorf("%s, round %d, question %d: %+v", meter, round, i, d)
							break
						}
					}
				}
				n := f.accepted.Load()
				got := hear(c.seen())
				t.Logf("%s, twice 40 at once: %v, repeats %d, connections %d", meter, got.reasons, got.repeats, n)
			}
		})
	}
}
