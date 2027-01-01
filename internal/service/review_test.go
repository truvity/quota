package service_test

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"

	"atoom.id/common/refusal"

	"github.com/truvity/quota"
	pb "github.com/truvity/quota/gen/quota/v1alpha1"
	"github.com/truvity/quota/gen/quota/v1alpha1/quotav1alpha1connect"
	"github.com/truvity/quota/internal/service"
)

// slowOnce is quota.Memory whose next read of an item is late, and does not heed its context.
type slowOnce struct {
	*quota.Memory
	next atomic.Bool
}

func (s *slowOnce) GetItem(_ context.Context, key string) ([]byte, bool, error) {
	if s.next.CompareAndSwap(true, false) {
		time.Sleep(400 * time.Millisecond)
	}
	return s.Memory.GetItem(context.Background(), key)
}

func setLimit(ctx context.Context, c quotav1alpha1connect.QuotaServiceClient, ceiling int64) error {
	_, err := c.SetLimit(ctx, connect.NewRequest(&pb.SetLimitRequest{
		Product: product, Scope: pb.Scope_SCOPE_CUSTOMER, ScopeId: "c1", Meter: meterClosed, Ceiling: ceiling,
	}))
	return err
}

// A write that the caller has given up does not land after a later one, and so never brings an old ceiling back.
func TestAnAbandonedWriteStartsNothing(t *testing.T) {
	for name, abandon := range map[string]func(context.Context, quotav1alpha1connect.QuotaServiceClient) error{
		"SetLimit": func(ctx context.Context, c quotav1alpha1connect.QuotaServiceClient) error {
			return setLimit(ctx, c, 100)
		},
		"DeleteLimit": func(ctx context.Context, c quotav1alpha1connect.QuotaServiceClient) error {
			return fiveCalls[3].do(ctx, c, product)
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			limits := &slowOnce{Memory: quota.NewMemory()}
			withMarker(limits.Memory)
			in := e.ready(t, service.Deps{Counter: quota.NewMemory(), LimitItems: limits})
			c := e.client(t, in, e.good(t, "both"))
			limits.next.Store(true)
			ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
			defer cancel()
			if err := abandon(ctx, c); connect.CodeOf(err) != connect.CodeDeadlineExceeded {
				t.Fatalf("the abandoned write: %v", err)
			}
			if err := setLimit(context.Background(), c, 0); err != nil {
				t.Fatal(err)
			}
			time.Sleep(600 * time.Millisecond)
			req := quota.LimitRequest{Product: product, Scope: quota.ScopeCustomer, ScopeID: "c1", Meter: meterClosed}
			l, found, err := quota.ItemLimits(limits.Memory).GetLimit(context.Background(), req)
			if err != nil || !found || l.Ceiling != 0 {
				t.Fatalf("the limit: %+v %v %v, want the ceiling 0", l, found, err)
			}
		})
	}
}

// mostCalls is the service's bound on the calls in it.
const mostCalls = 256

// held is quota.Memory whose adds wait for the end of their budget, and counts those that began.
type held struct {
	*quota.Memory
	began atomic.Int32
}

func (h *held) Add(ctx context.Context, _ string, _, _ int64, _ time.Time, _ string) (quota.AddResult, error) {
	h.began.Add(1)
	<-ctx.Done()
	return quota.AddResult{}, ctx.Err()
}

// fill takes every place of in with an add whose caller leaves, so that only the store calls are left.
func fill(t *testing.T, e *env, in *instance, counters *held) {
	t.Helper()
	leave, cancel := context.WithCancel(context.Background())
	defer cancel()
	var wg sync.WaitGroup
	var c quotav1alpha1connect.QuotaServiceClient
	for i := range mostCalls {
		if i%64 == 0 {
			c = e.client(t, in, e.good(t, "spender"))
		}
		wg.Add(1)
		go func(c quotav1alpha1connect.QuotaServiceClient) {
			defer wg.Done()
			_, _ = c.Admit(leave, admitRequest(product, meterOpen, "c1", newID()))
		}(c)
	}
	for deadline := time.Now().Add(2 * time.Second); counters.began.Load() < mostCalls; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%d adds began", counters.began.Load())
		}
	}
	cancel()
	wg.Wait()
	time.Sleep(100 * time.Millisecond)
}

// Store calls whose callers have left keep their places, and a call past them is refused without a decision.
func TestStoreCallsAreBounded(t *testing.T) {
	e := newEnv(t)
	counters := &held{Memory: quota.NewMemory()}
	in := e.ready(t, over(counters), "--store-timeout", "3s", "--default-deadline", "4s")
	fill(t, e, in, counters)
	other := e.client(t, in, e.good(t, "spender"))
	// An open meter: a decision by the fail mode would admit it.
	_, err := other.Admit(context.Background(), admitRequest(product, meterOpen, "c1", newID()))
	wantRefused(t, err, connect.CodeUnavailable, "busy")
	if got := counters.began.Load(); got != mostCalls {
		t.Fatalf("%d adds began", got)
	}
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		err := fiveCalls[2].do(context.Background(), other, product)
		if err == nil {
			break
		} else if time.Now().After(deadline) {
			t.Fatal("the places were not given back:", err)
		}
	}
	if log := logged(in); !strings.Contains(log, "too many calls at once") {
		t.Fatal(log)
	}
}

// panics is quota.Memory whose adds and writes of items panic, and its reads of items when reads says so.
type panics struct {
	*quota.Memory
	reads *atomic.Bool
}

func (panics) Add(context.Context, string, int64, int64, time.Time, string) (quota.AddResult, error) {
	panic("the key of c-secret")
}

func (panics) PutItem(context.Context, string, []byte) error { panic("the key of c-secret") }

func (p panics) GetItem(ctx context.Context, key string) ([]byte, bool, error) {
	if p.reads.Load() {
		panic("the key of c-secret")
	}
	return p.Memory.GetItem(ctx, key)
}

// A panic is no silent store: no fail mode decides it, so a request that always panics is never let pass.
func TestAPanicInAStoreCallIsInternal(t *testing.T) {
	e := newEnv(t)
	limits := quota.NewMemory()
	withMarker(limits)
	reads := &atomic.Bool{}
	in := e.ready(t, service.Deps{Counter: panics{quota.NewMemory(), &atomic.Bool{}}, LimitItems: panics{limits, reads}})
	c := e.client(t, in, e.good(t, "both"))
	admit := func(meter string) {
		t.Helper()
		res, err := c.Admit(context.Background(), admitRequest(product, meter, "c1", newID()))
		if err == nil {
			t.Fatalf("%s: answered %v, flagged %v", meter, res.Msg.GetOutcome(), res.Msg.GetFlagged())
		}
		wantRefused(t, err, connect.CodeInternal, "internal")
	}
	for _, meter := range []string{meterOpen, meterClosed} { // the add panics
		admit(meter)
	}
	wantRefused(t, setLimit(context.Background(), c, 1), connect.CodeInternal, "internal")
	reads.Store(true) // the read of the limit panics
	admit(meterOpen)
	for _, call := range fiveCalls[2:] {
		wantRefused(t, call.do(context.Background(), c, product), connect.CodeInternal, "internal")
	}
	if s := in.probe(t, "/livez"); s != http.StatusOK {
		t.Fatal(s)
	}
	log := logged(in)
	// Many panics, one line a minute.
	if strings.Count(log, "a store call panicked") != 1 || strings.Contains(log, "c-secret") {
		t.Fatal(log)
	}
	for _, line := range []string{"admitted without the store's answer", "the store gives no answer", "refused a call as malformed"} {
		if strings.Contains(log, line) {
			t.Errorf("the service logged %q", line)
		}
	}
}

// onWire changes a request as it leaves: a deadline that the client itself does not keep, and a message that does not end.
type onWire struct {
	next      http.RoundTripper
	timeoutMS string
	stall     bool
	endAfter  time.Duration // the whole message is sent at once, and its end this much later
}

func (o onWire) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	if o.timeoutMS != "" {
		r.Header.Set("Connect-Timeout-Ms", o.timeoutMS)
	}
	if o.endAfter > 0 {
		message, err := io.ReadAll(r.Body)
		if err != nil {
			return nil, err
		}
		body, send := io.Pipe()
		go func() {
			_, _ = send.Write(message)
			time.Sleep(o.endAfter)
			_ = send.Close()
		}()
		r.Body, r.GetBody, r.ContentLength = body, nil, -1
	}
	if o.stall {
		body, send := io.Pipe()
		go func() {
			_, _ = send.Write([]byte{0x0a})
			time.Sleep(6 * time.Second)
			_ = send.Close()
		}()
		r.Body, r.GetBody, r.ContentLength = body, nil, -1
	}
	return o.next.RoundTrip(r)
}

// wire is a client whose requests are changed by o.
func (e *env) wire(t *testing.T, in *instance, o onWire) quotav1alpha1connect.QuotaServiceClient {
	t.Helper()
	hc := e.httpClient(t, e.good(t, "both"))
	o.next = hc.Transport
	return quotav1alpha1connect.NewQuotaServiceClient(&http.Client{Transport: o}, "https://"+in.addr)
}

// Every unavailable and deadline_exceeded of the service carries a reason of the closed list in doc.go, whichever way it came to be.
func TestEveryNoAnswerHasAReason(t *testing.T) {
	seen := map[string]bool{}
	var mu sync.Mutex
	check := func(t *testing.T, way string, err error, code connect.Code, reason string) {
		t.Helper()
		got, ok := refusal.Reason(err)
		if connect.CodeOf(err) != code || !ok || got != reason {
			t.Errorf("%s: %v, reason %q, want %s %q", way, err, got, code, reason)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		seen[got] = true
	}
	ctx := context.Background()

	e := newEnv(t)
	counters, limits := newFaulty(0), newFaulty(0)
	withMarker(limits.Memory)
	in := e.ready(t, service.Deps{Counter: counters, LimitItems: limits}, "--store-timeout", "600ms")

	// The store fails: Admit answers with an outcome, the others with an error.
	limits.failing.Store(true)
	counters.failing.Store(true)
	c := e.client(t, in, e.good(t, "both"))
	for _, call := range fiveCalls[1:] {
		check(t, "failing store, "+call.name, call.do(ctx, c, product), connect.CodeUnavailable, "store")
	}
	limits.failing.Store(false)
	counters.failing.Store(false)

	// The table of limits loses its marker.
	if err := limits.Memory.DeleteItem(ctx, service.MarkerKey); err != nil {
		t.Fatal(err)
	}
	for _, call := range fiveCalls[1:] {
		check(t, "no marker, "+call.name, call.do(ctx, c, product), connect.CodeUnavailable, "store")
	}
	withMarker(limits.Memory)

	// The call's time passes, as the service sees it: while the store is silent, before anything began, and while the message
	// is read.
	limits.hangItems.Store(true)
	counters.hangAdd.Store(true)
	for _, call := range fiveCalls {
		check(t, "deadline in the store, "+call.name, call.do(ctx, e.wire(t, in, onWire{timeoutMS: "100"}), product),
			connect.CodeDeadlineExceeded, "deadline")
		short := e.wire(t, in, onWire{timeoutMS: "1"})
		for range 20 {
			check(t, "a deadline of 1 ms, "+call.name, call.do(ctx, short, product), connect.CodeDeadlineExceeded, "deadline")
		}
		check(t, "a slow message, "+call.name, call.do(ctx, e.wire(t, in, onWire{timeoutMS: "200", stall: true}), product),
			connect.CodeDeadlineExceeded, "deadline")
	}
	// The time passes after the last byte of the message and before its end: the reading succeeds, and the handler is not run.
	for _, call := range fiveCalls {
		late := e.wire(t, in, onWire{timeoutMS: "200", endAfter: 250 * time.Millisecond})
		check(t, "a message that ends late, "+call.name, call.do(ctx, late, product), connect.CodeDeadlineExceeded, "deadline")
	}
	check(t, "a slow message, no deadline of the caller's", fiveCalls[0].do(ctx, e.wire(t, in, onWire{stall: true}), product),
		connect.CodeDeadlineExceeded, "deadline")
	check(t, "a slow message, a deadline past the cut", fiveCalls[0].do(ctx, e.wire(t, in, onWire{timeoutMS: "3600000", stall: true}), product),
		connect.CodeDeadlineExceeded, "deadline")

	// The service's own default deadline.
	late := &deaf{Memory: quota.NewMemory(), wait: 300 * time.Millisecond}
	withMarker(late.Memory)
	other := e.ready(t, service.Deps{Counter: quota.NewMemory(), LimitItems: late}, "--default-deadline", "200ms")
	check(t, "the default deadline", fiveCalls[0].do(ctx, e.client(t, other, e.good(t, "spender")), product),
		connect.CodeDeadlineExceeded, "deadline")

	// Full.
	adds := &held{Memory: quota.NewMemory()}
	full := e.ready(t, over(adds), "--store-timeout", "3s", "--default-deadline", "4s")
	fill(t, e, full, adds)
	c = e.client(t, full, e.good(t, "both"))
	for _, call := range fiveCalls {
		check(t, "full, "+call.name, call.do(ctx, c, product), connect.CodeUnavailable, "busy")
	}

	// No keys for the tokens.
	e.issuer.SetFailing(true)
	unkeyed := e.start(t, memory())
	c = e.client(t, unkeyed, e.good(t, "both"))
	for _, call := range fiveCalls {
		check(t, "no keys, "+call.name, call.do(ctx, c, product), connect.CodeUnavailable, "keys")
	}

	for _, reason := range []string{"store", "busy", "keys", "deadline"} {
		if !seen[reason] {
			t.Errorf("the reason %q was never seen", reason)
		}
	}
}

// onlyHTTP1 makes hc speak HTTP/1.1.
func onlyHTTP1(t *testing.T, hc *http.Client) {
	t.Helper()
	tr := hc.Transport.(bearer).next.(*http.Transport)
	tr.ForceAttemptHTTP2, tr.Protocols = false, new(http.Protocols)
	tr.Protocols.SetHTTP1(true)
}

// A message that comes slowly is held to the longest deadline, and the other calls of its connection are not hurt.
func TestASlowBodyIsCut(t *testing.T) {
	for name, http2 := range map[string]bool{"HTTP/2": true, "HTTP/1.1": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			in := e.ready(t, memory())
			hc := e.httpClient(t, e.good(t, "spender"))
			if !http2 {
				onlyHTTP1(t, hc)
			}
			body, send := io.Pipe()
			defer func() { _ = send.Close() }()
			go func() { _, _ = send.Write([]byte{0x0a}) }()
			req, err := http.NewRequest(http.MethodPost, "https://"+in.addr+quotav1alpha1connect.QuotaServiceAdmitProcedure, body)
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Content-Type", "application/proto")
			req.Header.Set("Connect-Protocol-Version", "1")
			// A deadline of an hour: atom's listener holds the reading to the caller's, so only the service's own cut is left.
			req.Header.Set("Connect-Timeout-Ms", "3600000")
			done := make(chan string, 1)
			began := time.Now()
			var took time.Duration
			go func() {
				res, err := hc.Do(req)
				took = time.Since(began)
				if err != nil {
					done <- err.Error()
					return
				}
				defer func() { _ = res.Body.Close() }()
				b, _ := io.ReadAll(res.Body)
				done <- res.Proto + " " + res.Status + " " + string(b)
			}()
			c := quotav1alpha1connect.NewQuotaServiceClient(hc, "https://"+in.addr)
			// Beside the slow one, and after the time it is cut at.
			for time.Since(began) < 5*time.Second {
				if _, err := c.Admit(context.Background(), admitRequest(product, meterOpen, "c1", newID())); err != nil {
					t.Fatalf("another call after %s: %v", time.Since(began), err)
				}
				time.Sleep(200 * time.Millisecond)
			}
			select {
			case got := <-done:
				want := "HTTP/1.1 504"
				if http2 {
					want = "HTTP/2.0 504"
				}
				if !strings.HasPrefix(got, want) || !strings.Contains(got, "deadline_exceeded") || took < 3*time.Second {
					t.Fatalf("after %s: %s", took, got)
				}
			case <-time.After(time.Second):
				t.Fatal("the slow call is still open")
			}
		})
	}
}
