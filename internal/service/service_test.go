package service_test

import (
	"context"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"

	"atoom.id/socket/sockettest"

	"github.com/truvity/quota"
	pb "github.com/truvity/quota/gen/quota/v1alpha1"
	"github.com/truvity/quota/gen/quota/v1alpha1/quotav1alpha1connect"
	"github.com/truvity/quota/internal/service"
)

func TestRefusedOnEveryCall(t *testing.T) {
	e := newEnv(t)
	in := e.ready(t, memory())
	now := time.Now()

	wrongAudience := e.claims("both", now, 10*time.Minute)
	wrongAudience["aud"] = []string{"quota-service.other"}
	otherNamespace := e.issuer.Claims(audience, "other", "both", now)
	otherNamespace["exp"] = now.Add(10 * time.Minute).Unix()

	for _, tc := range []struct {
		name, token string
		code        connect.Code
		reason      string
	}{
		{"no token", "", connect.CodeUnauthenticated, "token"},
		{"wrong audience", e.token(t, wrongAudience), connect.CodeUnauthenticated, "token"},
		{"expired", e.token(t, e.claims("both", now.Add(-20*time.Minute), 10*time.Minute)), connect.CodeUnauthenticated, "token"},
		{"too long a life", e.token(t, e.claims("both", now, 10*time.Minute+time.Second)), connect.CodeUnauthenticated, "token"},
		{"not listed", e.good(t, "stranger"), connect.CodePermissionDenied, "caller"},
		{"the default account", e.good(t, "default"), connect.CodePermissionDenied, "caller"},
		{"a listed name in another namespace", e.token(t, otherNamespace), connect.CodePermissionDenied, "caller"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := e.client(t, in, tc.token)
			for _, call := range fiveCalls {
				t.Run(call.name, func(t *testing.T) { wantRefused(t, call.do(context.Background(), c, product), tc.code, tc.reason) })
			}
		})
	}
}

func TestRightsByProcedure(t *testing.T) {
	e := newEnv(t)
	in := e.ready(t, memory())
	allowed := map[string]map[string]bool{
		"spender": {"Admit": true, "GetLimit": true, "Usage": true},
		"billing": {"SetLimit": true, "GetLimit": true, "DeleteLimit": true, "Usage": true},
		"both":    {"Admit": true, "SetLimit": true, "GetLimit": true, "DeleteLimit": true, "Usage": true},
	}
	for who, may := range allowed {
		c := e.client(t, in, e.good(t, who))
		for _, call := range fiveCalls {
			t.Run(who+"/"+call.name, func(t *testing.T) {
				err := call.do(context.Background(), c, product)
				if may[call.name] {
					if err != nil {
						t.Fatal(err)
					}
					return
				}
				wantRefused(t, err, connect.CodePermissionDenied, "right")
			})
		}
	}
}

func TestLimitSetByOneCallerBindsAnother(t *testing.T) {
	e := newEnv(t)
	in := e.ready(t, memory())
	billing, spender := e.client(t, in, e.good(t, "billing")), e.client(t, in, e.good(t, "spender"))
	ctx := context.Background()
	if _, err := billing.SetLimit(ctx, connect.NewRequest(&pb.SetLimitRequest{Product: product, Scope: pb.Scope_SCOPE_CUSTOMER, ScopeId: "c1", Meter: meterClosed, Ceiling: 1})); err != nil {
		t.Fatal(err)
	}
	for i, want := range []pb.Outcome{pb.Outcome_OUTCOME_ADMITTED, pb.Outcome_OUTCOME_EXHAUSTED} {
		res, err := spender.Admit(ctx, admitRequest(product, meterClosed, "c1", newID()))
		if err != nil || res.Msg.GetOutcome() != want {
			t.Fatalf("admit %d: %v %v, want %v", i+1, res, err, want)
		}
	}
}

func TestProductNotInThePlans(t *testing.T) {
	e := newEnv(t)
	in := e.ready(t, memory())
	c := e.client(t, in, e.good(t, "both"))
	for _, call := range fiveCalls {
		t.Run(call.name, func(t *testing.T) {
			wantRefused(t, call.do(context.Background(), c, "unknown"), connect.CodeInvalidArgument, quota.ReasonProduct)
		})
	}
}

// A procedure that is in no right is refused for everybody, also for a caller that holds both.
func TestProcedureInNoRight(t *testing.T) {
	e := newEnv(t)
	in := e.ready(t, memory())
	res, err := e.httpClient(t, e.good(t, "both")).Post("https://"+in.addr+"/quota.v1alpha1.QuotaService/Reset", "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	body, _ := io.ReadAll(res.Body)
	if res.StatusCode != http.StatusForbidden || !strings.Contains(string(body), "permission_denied") {
		t.Fatalf("got %d %s", res.StatusCode, body)
	}
}

func TestShorterLifeByFlag(t *testing.T) {
	e := newEnv(t)
	in := e.ready(t, memory(), "--token-max-lifetime", "5m")
	long := e.client(t, in, e.token(t, e.claims("spender", time.Now(), 6*time.Minute)))
	wantRefused(t, fiveCalls[0].do(context.Background(), long, product), connect.CodeUnauthenticated, "token")
	short := e.client(t, in, e.token(t, e.claims("spender", time.Now(), 5*time.Minute)))
	if err := fiveCalls[0].do(context.Background(), short, product); err != nil {
		t.Fatal(err)
	}
}

func TestTLS12IsRefused(t *testing.T) {
	e := newEnv(t)
	in := e.ready(t, memory())
	conn, err := tls.Dial("tcp", in.addr, &tls.Config{RootCAs: e.pool, MaxVersion: tls.VersionTLS12}) //nolint:gosec // the test asks for the old version
	if err == nil {
		_ = conn.Close()
		t.Fatal("a TLS 1.2 handshake was accepted")
	}
}

// Two instances over one counter admit no more than one could.
func TestBurstThroughTwoInstances(t *testing.T) {
	e := newEnv(t)
	shared := quota.NewMemory()
	a, b := e.ready(t, over(shared)), e.ready(t, over(shared))
	token := e.good(t, "spender")
	clients := []quotav1alpha1connect.QuotaServiceClient{e.client(t, a, token), e.client(t, b, token)}

	var admitted, exhausted atomic.Int64
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range 64 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			res, err := clients[i%2].Admit(context.Background(), admitRequest(product, meterClosed, "c1", newID()))
			switch {
			case err != nil:
				t.Error(err)
			case res.Msg.GetOutcome() == pb.Outcome_OUTCOME_ADMITTED:
				admitted.Add(1)
			case res.Msg.GetOutcome() == pb.Outcome_OUTCOME_EXHAUSTED:
				exhausted.Add(1)
			}
		}()
	}
	close(start)
	wg.Wait()
	if admitted.Load() != 40 || exhausted.Load() != 24 {
		t.Fatalf("admitted %d, exhausted %d, want 40 and 24", admitted.Load(), exhausted.Load())
	}
	if got := used(t, clients[0], meterClosed, "c1"); got != 40 {
		t.Fatalf("used %d, want 40", got)
	}
}

func TestRepeatAtTheOtherInstanceCountsOnce(t *testing.T) {
	e := newEnv(t)
	shared := quota.NewMemory()
	a, b := e.ready(t, over(shared)), e.ready(t, over(shared))
	token, id := e.good(t, "spender"), newID()
	first, err := e.client(t, a, token).Admit(context.Background(), admitRequest(product, meterClosed, "c1", id))
	if err != nil || first.Msg.GetReplayed() {
		t.Fatal(first, err)
	}
	second, err := e.client(t, b, token).Admit(context.Background(), admitRequest(product, meterClosed, "c1", id))
	if err != nil || !second.Msg.GetReplayed() || second.Msg.GetOutcome() != pb.Outcome_OUTCOME_ADMITTED {
		t.Fatal(second, err)
	}
	if got := used(t, e.client(t, a, token), meterClosed, "c1"); got != 1 {
		t.Fatalf("used %d, want 1", got)
	}
}

func TestHangingStoreIsDecidedByTheFailMode(t *testing.T) {
	e := newEnv(t)
	for _, name := range []string{"the add hangs", "the read of the limit hangs"} {
		t.Run(name, func(t *testing.T) {
			counters, limits := newFaulty(0), newFaulty(0)
			withMarker(limits.Memory)
			in := e.ready(t, service.Deps{Counter: counters, LimitItems: limits}, "--store-timeout", "100ms")
			if name == "the add hangs" {
				counters.hangAdd.Store(true)
			} else {
				limits.hangItems.Store(true)
			}
			c := e.client(t, in, e.good(t, "spender"))
			for _, tc := range []struct {
				meter   string
				outcome pb.Outcome
				flagged bool
			}{
				{meterClosed, pb.Outcome_OUTCOME_UNAVAILABLE, false},
				{meterOpen, pb.Outcome_OUTCOME_ADMITTED, true},
			} {
				// With a deadline of the caller's, and with none: the service's own default then holds.
				for _, deadline := range []time.Duration{800 * time.Millisecond, 0} {
					ctx, cancel := context.Background(), context.CancelFunc(func() {})
					if deadline > 0 {
						ctx, cancel = context.WithTimeout(ctx, deadline)
					}
					began := time.Now()
					res, err := c.Admit(ctx, admitRequest(product, tc.meter, "c1", newID()))
					took := time.Since(began)
					cancel()
					if err != nil || res.Msg.GetOutcome() != tc.outcome || res.Msg.GetFlagged() != tc.flagged {
						t.Fatalf("%s, deadline %s: %v %v", tc.meter, deadline, res, err)
					}
					if took >= 800*time.Millisecond {
						t.Fatalf("%s: took %s", tc.meter, took)
					}
				}
			}
			if s := in.probe(t, "/readyz"); s != http.StatusOK {
				t.Fatalf("/readyz %d", s)
			}
		})
	}
}

// The calls that have no fail mode answer unavailable for a store that hangs, not that the caller's time is over.
func TestHangingStoreOnTheOtherCalls(t *testing.T) {
	e := newEnv(t)
	limits := newFaulty(0)
	withMarker(limits.Memory)
	in := e.ready(t, service.Deps{Counter: quota.NewMemory(), LimitItems: limits}, "--store-timeout", "100ms")
	limits.hangItems.Store(true)
	c := e.client(t, in, e.good(t, "both"))
	for _, call := range fiveCalls[1:] {
		t.Run(call.name, func(t *testing.T) {
			wantRefused(t, call.do(context.Background(), c, product), connect.CodeUnavailable, "store")
		})
	}
}

// A call without a deadline gets one from the service. The store here answers the read of the limit after that deadline, whatever the
// context says: the add then finds the call's own time over, and not only the store's budget.
func TestDefaultDeadline(t *testing.T) {
	e := newEnv(t)
	limits := &deaf{Memory: quota.NewMemory(), wait: 300 * time.Millisecond}
	withMarker(limits.Memory)
	in := e.ready(t, service.Deps{Counter: quota.NewMemory(), LimitItems: limits}, "--store-timeout", "150ms", "--default-deadline", "200ms")
	c := e.client(t, in, e.good(t, "spender"))
	err := fiveCalls[0].do(context.Background(), c, product)
	if connect.CodeOf(err) != connect.CodeDeadlineExceeded {
		t.Fatalf("got %v, want deadline_exceeded", err)
	}
}

// A slow read of the limit followed by an add that hangs share one budget.
func TestSlowReadThenHangSharesOneBudget(t *testing.T) {
	e := newEnv(t)
	counters, limits := newFaulty(0), newFaulty(250*time.Millisecond)
	counters.hangAdd.Store(true)
	withMarker(limits.Memory)
	// A customer with limits: one slow read each, and then the add that hangs.
	for _, meter := range []string{meterClosed, meterOpen} {
		r := quota.LimitRequest{Product: product, Scope: quota.ScopeCustomer, ScopeID: "c1", Meter: meter}
		if err := quota.ItemLimits(limits.Memory).PutLimit(context.Background(), r, quota.Limit{Ceiling: 40, UpdatedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	in := e.ready(t, service.Deps{Counter: counters, LimitItems: limits}, "--store-timeout", "400ms")
	c := e.client(t, in, e.good(t, "spender"))
	for _, tc := range []struct {
		meter   string
		outcome pb.Outcome
		flagged bool
	}{
		{meterClosed, pb.Outcome_OUTCOME_UNAVAILABLE, false},
		{meterOpen, pb.Outcome_OUTCOME_ADMITTED, true},
	} {
		began := time.Now()
		res, err := c.Admit(context.Background(), admitRequest(product, tc.meter, "c1", newID()))
		took := time.Since(began)
		if err != nil || res.Msg.GetOutcome() != tc.outcome || res.Msg.GetFlagged() != tc.flagged {
			t.Fatalf("%s: %v %v", tc.meter, res, err)
		}
		// Two limits of their own would take 650 ms.
		if took < 400*time.Millisecond || took >= 600*time.Millisecond {
			t.Fatalf("%s: took %s, want the budget of 400 ms", tc.meter, took)
		}
	}
}

// A caller's short deadline does not move the budget: it gets deadline_exceeded, never a flagged admission.
func TestShortDeadlineForcesNothing(t *testing.T) {
	e := newEnv(t)
	counters := newFaulty(0)
	counters.hangAdd.Store(true)
	in := e.ready(t, over(counters), "--store-timeout", "400ms")
	c := e.client(t, in, e.good(t, "spender"))
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	res, err := c.Admit(ctx, admitRequest(product, meterOpen, "c1", newID()))
	if connect.CodeOf(err) != connect.CodeDeadlineExceeded {
		t.Fatalf("got %v %v, want deadline_exceeded", res, err)
	}
}

func TestPlansOfTwoProducts(t *testing.T) {
	e := newEnv(t)
	second := t.TempDir() + "/other.json"
	sockettest.WriteFile(t, second, []byte(`{"kind":"QuotaPlan","product":"other","lines":[{"meter":"tokens","period":"month","ceiling":1,"scope":"customer","fail":"closed"}]}`))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var out syncBuffer
	if s := service.Run(ctx, "test", append(e.args(), "--plan", second), &out, &out, &service.Deps{Counter: quota.NewMemory()}); s != 2 || !strings.Contains(out.String(), "two products") {
		t.Fatalf("exit status %d: %s", s, out.String())
	}
}

func TestStoreErrorKeepsReady(t *testing.T) {
	e := newEnv(t)
	counters := newFaulty(0)
	counters.failing.Store(true)
	in := e.ready(t, over(counters))
	c := e.client(t, in, e.good(t, "spender"))
	res, err := c.Admit(context.Background(), admitRequest(product, meterClosed, "c1", newID()))
	if err != nil || res.Msg.GetOutcome() != pb.Outcome_OUTCOME_UNAVAILABLE {
		t.Fatal(res, err)
	}
	if s := in.probe(t, "/readyz"); s != http.StatusOK {
		t.Fatalf("/readyz %d", s)
	}
}

func TestNotReadyWithoutTheKeys(t *testing.T) {
	e := newEnv(t)
	e.issuer.SetFailing(true)
	in := e.start(t, memory())
	if live, ready := in.probe(t, "/livez"), in.probe(t, "/readyz"); live != http.StatusOK || ready != http.StatusServiceUnavailable {
		t.Fatalf("/livez %d, /readyz %d", live, ready)
	}
	wantRefused(t, fiveCalls[0].do(context.Background(), e.client(t, in, e.good(t, "spender")), product), connect.CodeUnavailable, "keys")
}

func TestStopLetsARunningCallFinish(t *testing.T) {
	e := newEnv(t)
	store := newFaulty(0)
	store.entered, store.release = make(chan struct{}, 1), make(chan struct{})
	in := e.ready(t, over(store), "--store-timeout", "3s", "--default-deadline", "10s")
	c := e.client(t, in, e.good(t, "spender"))

	type answer struct {
		outcome pb.Outcome
		err     error
	}
	answered := make(chan answer, 1)
	go func() {
		res, err := c.Admit(context.Background(), admitRequest(product, meterClosed, "c1", newID()))
		if err != nil {
			answered <- answer{err: err}
			return
		}
		answered <- answer{outcome: res.Msg.GetOutcome()}
	}()
	<-store.entered
	in.stop()

	// The listener closes; the health port stays, and says that the service is not ready.
	deadline := time.Now().Add(2 * time.Second)
	for {
		conn, err := net.DialTimeout("tcp", in.addr, time.Second)
		if err != nil {
			break
		}
		_ = conn.Close()
		if time.Now().After(deadline) {
			t.Fatal("the listener still accepts connections")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if live, ready := in.probe(t, "/livez"), in.probe(t, "/readyz"); live != http.StatusOK || ready != http.StatusServiceUnavailable {
		t.Fatalf("while stopping: /livez %d, /readyz %d", live, ready)
	}
	select {
	case s := <-in.done:
		t.Fatalf("the service ended (%d) with a call running", s)
	default:
	}

	close(store.release)
	if a := <-answered; a.err != nil || a.outcome != pb.Outcome_OUTCOME_ADMITTED {
		t.Fatal(a.outcome, a.err)
	}
	if s := <-in.done; s != 0 {
		t.Fatalf("exit status %d", s)
	}
}

func TestDoesNotStartWithout(t *testing.T) {
	e := newEnv(t)
	without := func(flag string) []string {
		var out []string
		args := e.args()
		for i := 0; i < len(args); i++ {
			if args[i] == flag {
				i++
				continue
			}
			out = append(out, args[i])
		}
		return out
	}
	with := func(extra ...string) []string { return append(e.args(), extra...) }
	for name, args := range map[string][]string{
		"no address":              without("--listen"),
		"no certificate":          without("--tls-cert"),
		"no key":                  without("--tls-key"),
		"no issuer":               without("--token-issuer"),
		"no audience":             without("--token-audience"),
		"another audience":        with("--token-audience", "audit-seal.example"),
		"an audience of nothing":  with("--token-audience", "quota-service."),
		"no caller":               without("--caller"),
		"no plan":                 without("--plan"),
		"no health port":          without("--health-listen"),
		"a life above 10 minutes": with("--token-max-lifetime", "11m"),
		"a life of 0":             with("--token-max-lifetime", "0"),
		"spiffe":                  with("--spiffe-trust-domain", "example.org"),
		"a wildcard":              with("--caller", "sa:app/*=spend"),
		"a caller twice":          with("--caller", "sa:app/spender=limits"),
		"the default account":     with("--caller", "sa:app/default=spend"),
		"a store limit too long":  with("--store-timeout", "1s"),
		"an argument":             with("extra"),
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			var out syncBuffer
			if s := service.Run(ctx, "test", args, &out, &out, &service.Deps{Counter: quota.NewMemory()}); s != 2 {
				t.Fatalf("exit status %d, want 2: %s", s, out.String())
			}
		})
	}
	t.Run("no store", func(t *testing.T) {
		var out syncBuffer
		if s := service.Run(context.Background(), "test", e.args(), &out, &out, nil); s != 2 || !strings.Contains(out.String(), "--store-socket") {
			t.Fatalf("exit status %d: %s", s, out.String())
		}
	})
}

// BenchmarkAdmit compares the library in the product's process with the service over TLS on the loopback, one call after another on a
// kept connection, both over the in-memory counter.
func BenchmarkAdmit(b *testing.B) {
	p, err := quota.ParsePlan([]byte(plan))
	if err != nil {
		b.Fatal(err)
	}
	b.Run("library", func(b *testing.B) {
		mem := quota.NewMemory()
		q, err := quota.New(mem, quota.ItemLimits(mem), []*quota.Plan{p})
		if err != nil {
			b.Fatal(err)
		}
		b.ReportAllocs()
		for b.Loop() {
			d, err := q.Admit(context.Background(), quota.AdmitRequest{Product: product, Scope: quota.ScopeOrganization, ScopeID: "o1", Meter: "bench", Amount: 1, ID: newID()})
			if err != nil || !d.Allowed() {
				b.Fatal(d, err)
			}
		}
	})
	b.Run("tls", func(b *testing.B) {
		e := newEnv(b)
		in := e.ready(b, memory())
		tokenFile := b.TempDir() + "/token"
		sockettest.WriteFile(b, tokenFile, []byte(e.good(b, "spender")))
		c := dialled(b, e, in, tokenFile)
		b.ReportAllocs()
		for b.Loop() {
			req := admitRequest(product, "bench", "o1", newID())
			req.Msg.Scope = pb.Scope_SCOPE_ORGANIZATION
			res, err := c.Admit(context.Background(), req)
			if err != nil || res.Msg.GetOutcome() != pb.Outcome_OUTCOME_ADMITTED {
				b.Fatal(res, err)
			}
		}
	})
}
