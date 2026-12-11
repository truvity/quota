package quota

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// countingCounter counts the calls that reach the store, by kind, and can fail the reads of items.
type countingCounter struct {
	*Memory
	getItems, adds, gets atomic.Int64
	itemErr              error
}

func (c *countingCounter) GetItem(ctx context.Context, key string) ([]byte, bool, error) {
	c.getItems.Add(1)
	if c.itemErr != nil {
		return nil, false, c.itemErr
	}
	return c.Memory.GetItem(ctx, key)
}

func (c *countingCounter) Add(ctx context.Context, key string, delta, ceiling int64, expiresAt time.Time, idemKey string) (AddResult, error) {
	c.adds.Add(1)
	return c.Memory.Add(ctx, key, delta, ceiling, expiresAt, idemKey)
}

func (c *countingCounter) Get(ctx context.Context, key string) (int64, bool, error) {
	c.gets.Add(1)
	return c.Memory.Get(ctx, key)
}

func setLimit(ceiling int64) SetLimitRequest {
	return SetLimitRequest{Product: "url-shortener", Scope: ScopeCustomer, ScopeID: "cust-1", Meter: "links.created", Ceiling: ceiling}
}

var limitReq = LimitRequest{Product: "url-shortener", Scope: ScopeCustomer, ScopeID: "cust-1", Meter: "links.created"}

func admitN(t *testing.T, q *Quota, from, n int) (admitted int, last Decision) {
	t.Helper()
	for i := from; i < from+n; i++ {
		d, err := q.Admit(context.Background(), create("op-"+itoa(i)))
		if err != nil {
			t.Fatal(err)
		}
		if d.Allowed() {
			admitted++
		}
		last = d
	}
	return admitted, last
}

func TestLimitKey(t *testing.T) {
	if got, want := LimitKey("url-shortener", ScopeCustomer, "cust-1", "links.created"), "limit/url-shortener/customer/cust-1/links.created"; got != want {
		t.Fatalf("LimitKey = %q, want %q", got, want)
	}
	// A limit key has five parts and a counter key four, so one is never the other.
	if n := len(splitKey(LimitKey("p", ScopeCustomer, "c", "m"))); n != 5 {
		t.Fatalf("a limit key has %d parts", n)
	}
	if n := len(splitKey(Key("p", "c", "m", "2026-12"))); n != 4 {
		t.Fatalf("a counter key has %d parts", n)
	}
}

func splitKey(k string) []string {
	var parts []string
	start := 0
	for i := 0; i <= len(k); i++ {
		if i == len(k) || k[i] == '/' {
			parts = append(parts, k[start:i])
			start = i + 1
		}
	}
	return parts
}

func TestSetLimitAdmitUsesIt(t *testing.T) {
	ctx := context.Background()
	q := newTestQuota(t, NewMemory().WithClock(func() time.Time { return testNow }))
	if err := q.SetLimit(ctx, setLimit(3)); err != nil {
		t.Fatal(err)
	}
	n, last := admitN(t, q, 1, 5)
	if n != 3 || last.Outcome != OutcomeExhausted || last.Ceiling != 3 || last.LimitSource != LimitCustomer {
		t.Fatalf("admitted %d of 5 with a limit of 3; last %+v", n, last)
	}
	// A limit above the default raises the ceiling too.
	if err := q.SetLimit(ctx, setLimit(150)); err != nil {
		t.Fatal(err)
	}
	d, err := q.Admit(ctx, create("op-big"))
	if err != nil || !d.Allowed() || d.Ceiling != 150 || d.Remaining != 146 || d.LimitSource != LimitCustomer {
		t.Fatalf("after raising to 150: %+v, %v", d, err)
	}
}

func TestNoLimitUsesTheDefault(t *testing.T) {
	q := newTestQuota(t, NewMemory().WithClock(func() time.Time { return testNow }))
	n, last := admitN(t, q, 1, 101)
	if n != 100 || last.Outcome != OutcomeExhausted || last.Ceiling != 100 || last.LimitSource != LimitDefault {
		t.Fatalf("admitted %d of 101 with the default; last %+v", n, last)
	}
}

func TestLimitIsPerCustomerAndPerMeter(t *testing.T) {
	ctx := context.Background()
	q := newTestQuota(t, NewMemory().WithClock(func() time.Time { return testNow }))
	if err := q.SetLimit(ctx, setLimit(1)); err != nil {
		t.Fatal(err)
	}
	other := create("other")
	other.ScopeID = "cust-2"
	for i := range 3 {
		other.ID = opID("other-" + itoa(i))
		if d, err := q.Admit(ctx, other); err != nil || !d.Allowed() || d.LimitSource != LimitDefault {
			t.Fatalf("another customer: %+v, %v", d, err)
		}
	}
}

func TestDeleteLimitGoesBackToTheDefault(t *testing.T) {
	ctx := context.Background()
	q := newTestQuota(t, NewMemory().WithClock(func() time.Time { return testNow }))
	if err := q.SetLimit(ctx, setLimit(1)); err != nil {
		t.Fatal(err)
	}
	if n, _ := admitN(t, q, 1, 3); n != 1 {
		t.Fatalf("with a limit of 1: admitted %d", n)
	}
	if err := q.DeleteLimit(ctx, limitReq); err != nil {
		t.Fatal(err)
	}
	if _, found, err := q.GetLimit(ctx, limitReq); err != nil || found {
		t.Fatalf("after delete: %v, %v", found, err)
	}
	d, err := q.Admit(ctx, create("op-after"))
	if err != nil || !d.Allowed() || d.Ceiling != 100 || d.LimitSource != LimitDefault || d.Total != 2 {
		t.Fatalf("after DeleteLimit: %+v, %v", d, err)
	}
	if err := q.DeleteLimit(ctx, limitReq); err != nil {
		t.Fatalf("deleting a limit that is not there: %v", err)
	}
}

func TestDefaultCeilingOfZeroNeedsALimit(t *testing.T) {
	ctx := context.Background()
	p, err := ParsePlan([]byte(`{"kind":"QuotaPlan","product":"url-shortener","lines":[{"meter":"links.created","period":"month","ceiling":0,"scope":"customer","fail":"closed"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	q, err := New(NewMemory(), NewMemoryLimits(), []*Plan{p}, WithClock(func() time.Time { return testNow }))
	if err != nil {
		t.Fatal(err)
	}
	if d, err := q.Admit(ctx, create("a")); err != nil || d.Outcome != OutcomeExhausted || d.HTTPStatus() != 402 {
		t.Fatalf("no limit, default 0: %+v, %v", d, err)
	}
	if err := q.SetLimit(ctx, setLimit(2)); err != nil {
		t.Fatal(err)
	}
	if n, _ := admitN(t, q, 1, 3); n != 2 {
		t.Fatalf("with a limit of 2 over a default of 0: admitted %d", n)
	}
}

func TestLimitOfZeroBlocksACustomer(t *testing.T) {
	ctx := context.Background()
	q := newTestQuota(t, NewMemory().WithClock(func() time.Time { return testNow }))
	if err := q.SetLimit(ctx, setLimit(0)); err != nil {
		t.Fatal(err)
	}
	if d, err := q.Admit(ctx, create("a")); err != nil || d.Outcome != OutcomeExhausted || d.Ceiling != 0 || d.LimitSource != LimitCustomer {
		t.Fatalf("a limit of 0: %+v, %v", d, err)
	}
}

func TestLoweredBelowUsedRefusesAndUsageShowsIt(t *testing.T) {
	ctx := context.Background()
	q := newTestQuota(t, NewMemory().WithClock(func() time.Time { return testNow }))
	if n, _ := admitN(t, q, 1, 10); n != 10 {
		t.Fatalf("admitted %d", n)
	}
	if err := q.SetLimit(ctx, setLimit(4)); err != nil {
		t.Fatal(err)
	}
	d, err := q.Admit(ctx, create("op-next"))
	if err != nil || d.Outcome != OutcomeExhausted {
		t.Fatalf("next Admit with 10 used under a limit of 4: %+v, %v", d, err)
	}
	// A retry of an operation that was admitted before the change still replays.
	if r, err := q.Admit(ctx, create("op-3")); err != nil || !r.Allowed() || !r.Replayed {
		t.Fatalf("a retry of an earlier operation: %+v, %v", r, err)
	}
	us, err := q.Usage(ctx, UsageRequest{Product: "url-shortener", Scope: ScopeCustomer, ScopeID: "cust-1"})
	if err != nil || len(us) != 1 {
		t.Fatalf("usage: %+v, %v", us, err)
	}
	if u := us[0]; u.Used != 10 || u.Ceiling != 4 || u.LimitSource != LimitCustomer {
		t.Fatalf("usage row: %+v", u)
	}
}

func TestUsageForACustomerWithNoCounters(t *testing.T) {
	ctx := context.Background()
	q := newTestQuota(t, NewMemory().WithClock(func() time.Time { return testNow }))
	us, err := q.Usage(ctx, UsageRequest{Product: "url-shortener", Scope: ScopeCustomer, ScopeID: "nobody"})
	if err != nil {
		t.Fatal(err)
	}
	want := []MeterUsage{{
		Meter: "links.created", Period: "2026-12", Used: 0, Ceiling: 100, LimitSource: LimitDefault,
		ResetsAt: time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC), Approximate: true,
	}}
	if len(us) != 1 || us[0] != want[0] {
		t.Fatalf("usage = %+v, want %+v", us, want)
	}
	// The organization scope has its own meter.
	us, err = q.Usage(ctx, UsageRequest{Product: "url-shortener", Scope: ScopeOrganization, ScopeID: "org-1", At: testNow})
	if err != nil || len(us) != 1 || us[0].Meter != "api.calls" || us[0].Period != "2026-12-10" || us[0].Used != 0 || us[0].Ceiling != 5000 ||
		!us[0].Approximate || !us[0].ResetsAt.Equal(time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("organization usage: %+v, %v", us, err)
	}
}

func TestUsageReadsLiveCountersAndThePeriodOfAt(t *testing.T) {
	ctx := context.Background()
	q := newTestQuota(t, NewMemory().WithClock(func() time.Time { return testNow }))
	if n, _ := admitN(t, q, 1, 7); n != 7 {
		t.Fatal(n)
	}
	us, err := q.Usage(ctx, UsageRequest{Product: "url-shortener", Scope: ScopeCustomer, ScopeID: "cust-1"})
	if err != nil || us[0].Used != 7 || us[0].Ceiling != 100 || us[0].LimitSource != LimitDefault {
		t.Fatalf("usage: %+v, %v", us, err)
	}
	us, err = q.Usage(ctx, UsageRequest{Product: "url-shortener", Scope: ScopeCustomer, ScopeID: "cust-1", At: testNow.AddDate(0, 1, 0)})
	if err != nil || us[0].Used != 0 || us[0].Period != "2027-01" {
		t.Fatalf("usage of next month: %+v, %v", us, err)
	}
}

func TestUsageIsPointReadsOnly(t *testing.T) {
	ctx := context.Background()
	cc := &countingCounter{Memory: NewMemory()}
	q := newTestQuota(t, onlyPointReads{cc})
	if _, err := q.Usage(ctx, UsageRequest{Product: "url-shortener", Scope: ScopeCustomer, ScopeID: "cust-1"}); err != nil {
		t.Fatal(err)
	}
	// One counter read and one limit read for the one meter of the scope; nothing written.
	if cc.gets.Load() != 1 || cc.getItems.Load() != 1 || cc.adds.Load() != 0 {
		t.Fatalf("calls: %d counter reads, %d limit reads, %d adds", cc.gets.Load(), cc.getItems.Load(), cc.adds.Load())
	}
}

// onlyPointReads exposes the Counter and Items interfaces and nothing more: a Usage that needed a scan would not compile against it.
type onlyPointReads struct{ c *countingCounter }

func (o onlyPointReads) Add(ctx context.Context, key string, delta, ceiling int64, expiresAt time.Time, idemKey string) (AddResult, error) {
	return o.c.Add(ctx, key, delta, ceiling, expiresAt, idemKey)
}
func (o onlyPointReads) Get(ctx context.Context, key string) (int64, bool, error) {
	return o.c.Get(ctx, key)
}
func (o onlyPointReads) PutItem(ctx context.Context, key string, v []byte) error {
	return o.c.PutItem(ctx, key, v)
}
func (o onlyPointReads) GetItem(ctx context.Context, key string) ([]byte, bool, error) {
	return o.c.GetItem(ctx, key)
}
func (o onlyPointReads) DeleteItem(ctx context.Context, key string) error {
	return o.c.DeleteItem(ctx, key)
}

func TestUsageStoreErrorIsAnError(t *testing.T) {
	q := newTestQuota(t, errCounter{errors.New("down")})
	if _, err := q.Usage(context.Background(), UsageRequest{Product: "url-shortener", Scope: ScopeCustomer, ScopeID: "cust-1"}); err == nil || errors.Is(err, ErrInvalid) {
		t.Fatalf("usage over a dead store: %v", err)
	}
}

func TestUsageRefusesWhatItCannotAnswer(t *testing.T) {
	q := newTestQuota(t, NewMemory())
	for name, r := range map[string]UsageRequest{
		"unknown product": {Product: "other", Scope: ScopeCustomer, ScopeID: "c"},
		"bad scope":       {Product: "url-shortener", Scope: "tenant", ScopeID: "c"},
		"bad scope id":    {Product: "url-shortener", Scope: ScopeCustomer, ScopeID: "a/b"},
		"empty scope id":  {Product: "url-shortener", Scope: ScopeCustomer},
	} {
		if _, err := q.Usage(context.Background(), r); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestLimitValidation(t *testing.T) {
	ctx := context.Background()
	q := newTestQuota(t, NewMemory())
	tests := []struct {
		name string
		mut  func(*SetLimitRequest)
	}{
		{"unknown product", func(r *SetLimitRequest) { r.Product = "other" }},
		{"unknown meter", func(r *SetLimitRequest) { r.Meter = "links.deleted" }},
		{"scope is not the line's", func(r *SetLimitRequest) { r.Scope = ScopeOrganization }},
		{"empty scope", func(r *SetLimitRequest) { r.Scope = "" }},
		{"empty scope id", func(r *SetLimitRequest) { r.ScopeID = "" }},
		{"slash in scope id", func(r *SetLimitRequest) { r.ScopeID = "a/b" }},
		{"space in scope id", func(r *SetLimitRequest) { r.ScopeID = "a b" }},
		{"negative ceiling", func(r *SetLimitRequest) { r.Ceiling = -1 }},
		{"ceiling past the bound", func(r *SetLimitRequest) { r.Ceiling = MaxCeiling + 1 }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := setLimit(5)
			tc.mut(&r)
			if err := q.SetLimit(ctx, r); !errors.Is(err, ErrInvalid) {
				t.Errorf("SetLimit: %v", err)
			}
			g := LimitRequest{Product: r.Product, Scope: r.Scope, ScopeID: r.ScopeID, Meter: r.Meter}
			if tc.name != "negative ceiling" && tc.name != "ceiling past the bound" {
				if _, _, err := q.GetLimit(ctx, g); !errors.Is(err, ErrInvalid) {
					t.Errorf("GetLimit: %v", err)
				}
				if err := q.DeleteLimit(ctx, g); !errors.Is(err, ErrInvalid) {
					t.Errorf("DeleteLimit: %v", err)
				}
			}
		})
	}
	if err := q.SetLimit(ctx, setLimit(MaxCeiling)); err != nil {
		t.Errorf("the largest ceiling: %v", err)
	}
	if err := q.SetLimit(cancelled(), setLimit(1)); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: %v", err)
	}
}

func cancelled() context.Context {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	return ctx
}

func TestGetLimitReturnsWhatWasSet(t *testing.T) {
	ctx := context.Background()
	q := newTestQuota(t, NewMemory())
	if _, found, err := q.GetLimit(ctx, limitReq); err != nil || found {
		t.Fatalf("before: %v, %v", found, err)
	}
	from := testNow.Add(48 * time.Hour)
	r := setLimit(42)
	r.ValidFrom = from
	if err := q.SetLimit(ctx, r); err != nil {
		t.Fatal(err)
	}
	l, found, err := q.GetLimit(ctx, limitReq)
	if err != nil || !found || l.Ceiling != 42 || !l.UpdatedAt.Equal(testNow) || !l.ValidFrom.Equal(from) {
		t.Fatalf("after: %+v, %v, %v", l, found, err)
	}
	if err := q.SetLimit(ctx, setLimit(7)); err != nil { // replaces whole, valid-from included
		t.Fatal(err)
	}
	if l, _, _ := q.GetLimit(ctx, limitReq); l.Ceiling != 7 || !l.ValidFrom.IsZero() {
		t.Fatalf("replaced: %+v", l)
	}
}

func TestLimitValidFrom(t *testing.T) {
	ctx := context.Background()
	clock := &fakeClock{t: testNow}
	mem := NewMemory().WithClock(clock.Now)
	q, err := New(mem, ItemLimits(mem), []*Plan{testPlan(t)}, WithClock(clock.Now))
	if err != nil {
		t.Fatal(err)
	}
	r := setLimit(2)
	r.ValidFrom = testNow.Add(time.Hour)
	if err := q.SetLimit(ctx, r); err != nil {
		t.Fatal(err)
	}
	d, err := q.Admit(ctx, create("a"))
	if err != nil || d.LimitSource != LimitDefault || d.Ceiling != 100 {
		t.Fatalf("before valid-from: %+v, %v", d, err)
	}
	clock.Advance(time.Hour)
	d, err = q.Admit(ctx, createAt(clock.Now(), "b"))
	if err != nil || d.LimitSource != LimitCustomer || d.Ceiling != 2 {
		t.Fatalf("from valid-from: %+v, %v", d, err)
	}
	us, _ := q.Usage(ctx, UsageRequest{Product: "url-shortener", Scope: ScopeCustomer, ScopeID: "cust-1"})
	if us[0].LimitSource != LimitCustomer || us[0].Ceiling != 2 {
		t.Fatalf("usage from valid-from: %+v", us[0])
	}
}

func TestLimitReadFailureFollowsTheFailMode(t *testing.T) {
	ctx := context.Background()
	down := errors.New("connection refused")
	tests := []struct {
		name        string
		req         AdmitRequest
		wantOutcome Outcome
		wantFlagged bool
	}{
		{"closed line", create("a"), OutcomeUnavailable, false},
		{"open line", AdmitRequest{Product: "url-shortener", Scope: ScopeOrganization, ScopeID: "org-9", Meter: "api.calls", Amount: 1, ID: opID("a")}, OutcomeAdmitted, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			mem := NewMemory().WithClock(func() time.Time { return testNow })
			cc := &countingCounter{Memory: mem, itemErr: down} // the counter works, only the limit read fails
			q := newTestQuota(t, cc)
			d, err := q.Admit(ctx, tc.req)
			if err != nil {
				t.Fatal(err)
			}
			if d.Outcome != tc.wantOutcome || d.Flagged != tc.wantFlagged {
				t.Fatalf("got %+v", d)
			}
			if cc.adds.Load() != 0 {
				t.Fatal("an Add was made without a ceiling")
			}
		})
	}
}

func TestACorruptStoredLimitFollowsTheFailMode(t *testing.T) {
	ctx := context.Background()
	mem := NewMemory().WithClock(func() time.Time { return testNow })
	if err := mem.PutItem(ctx, LimitKey("url-shortener", ScopeCustomer, "cust-1", "links.created"), []byte("{not json")); err != nil {
		t.Fatal(err)
	}
	q := newTestQuota(t, mem)
	if d, err := q.Admit(ctx, create("a")); err != nil || d.Outcome != OutcomeUnavailable {
		t.Fatalf("corrupt limit on a closed line: %+v, %v", d, err)
	}
	if _, _, err := q.GetLimit(ctx, limitReq); err == nil {
		t.Fatal("GetLimit of a corrupt limit: no error")
	}
	if err := mem.PutItem(ctx, LimitKey("url-shortener", ScopeCustomer, "cust-1", "links.created"), []byte(`{"ceiling":-5}`)); err != nil {
		t.Fatal(err)
	}
	if d, err := q.Admit(ctx, create("b")); err != nil || d.Outcome != OutcomeUnavailable {
		t.Fatalf("out-of-bounds limit: %+v, %v", d, err)
	}
}

func TestLimitReadCancelledContextIsNotAFailMode(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	q := newTestQuota(t, &cancelOnItem{Memory: NewMemory(), cancel: cancel})
	if d, err := q.Admit(ctx, create("a")); !errors.Is(err, context.Canceled) {
		t.Fatalf("%+v, %v; want context.Canceled", d, err)
	}
}

type cancelOnItem struct {
	*Memory
	cancel func()
}

func (c *cancelOnItem) GetItem(context.Context, string) ([]byte, bool, error) {
	c.cancel()
	return nil, false, errors.New("interrupted")
}

func TestLimitWriteFailureIsReported(t *testing.T) {
	q := newTestQuota(t, errCounter{errors.New("down")})
	if err := q.SetLimit(context.Background(), setLimit(5)); err == nil || errors.Is(err, ErrInvalid) {
		t.Fatalf("SetLimit over a dead store: %v", err)
	}
	if err := q.DeleteLimit(context.Background(), limitReq); err == nil || errors.Is(err, ErrInvalid) {
		t.Fatalf("DeleteLimit over a dead store: %v", err)
	}
	if _, _, err := q.GetLimit(context.Background(), limitReq); err == nil || errors.Is(err, ErrInvalid) {
		t.Fatalf("GetLimit over a dead store: %v", err)
	}
}

// With a stored limit, a burst still admits exactly the ceiling, and a repeated operation still counts once.
func TestConcurrencyWithAStoredLimit(t *testing.T) {
	ctx := context.Background()
	for round := range 100 {
		mem := NewMemory().WithClock(func() time.Time { return testNow })
		q := newTestQuota(t, mem)
		if err := q.SetLimit(ctx, setLimit(40)); err != nil {
			t.Fatal(err)
		}
		var c tally
		burst(200, func(i int) { c.record(q.Admit(ctx, create("op-"+itoa(i)))) })
		if c.admitted.Load() != 40 || c.refused.Load() != 160 || c.other.Load() != 0 {
			t.Fatalf("round %d: admitted %d, refused %d, other %d; want 40, 160, 0", round, c.admitted.Load(), c.refused.Load(), c.other.Load())
		}
		if n, _ := peek(mem, "url-shortener/cust-1/links.created/2026-12"); n != 40 {
			t.Fatalf("counter = %d, want 40", n)
		}
	}

	mem := NewMemory().WithClock(func() time.Time { return testNow })
	q := newTestQuota(t, mem, WithLimitCache(time.Minute))
	if err := q.SetLimit(ctx, setLimit(5)); err != nil {
		t.Fatal(err)
	}
	var c tally
	burst(50, func(int) { c.record(q.Admit(ctx, create("same"))) })
	if c.admitted.Load() != 1 || c.replayed.Load() != 49 || c.other.Load() != 0 {
		t.Fatalf("one operation 50 times: admitted %d, replayed %d, other %d", c.admitted.Load(), c.replayed.Load(), c.other.Load())
	}
}

// A limit changed while Admit runs is read whole: a burst against SetLimit never sees a torn value or an error.
func TestSetLimitDuringAdmitIsSafe(t *testing.T) {
	ctx := context.Background()
	mem := NewMemory().WithClock(func() time.Time { return testNow })
	q := newTestQuota(t, mem, WithLimitCache(time.Millisecond))
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := range 200 {
			if err := q.SetLimit(ctx, setLimit(int64(1+i%50))); err != nil {
				t.Error(err)
			}
		}
	}()
	var c tally
	burst(200, func(i int) { c.record(q.Admit(ctx, create("op-"+itoa(i)))) })
	wg.Wait()
	if c.other.Load() != 0 {
		t.Fatalf("%d unexpected outcomes", c.other.Load())
	}
}

func TestLimitCacheTTL(t *testing.T) {
	ctx := context.Background()
	clock := &fakeClock{t: testNow}
	cc := &countingCounter{Memory: NewMemory().WithClock(clock.Now)}
	q, err := New(cc, ItemLimits(cc), []*Plan{testPlan(t)}, WithClock(clock.Now), WithLimitCache(10*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	admit := func(name string) Decision {
		t.Helper()
		d, err := q.Admit(ctx, createAt(clock.Now(), name))
		if err != nil {
			t.Fatal(err)
		}
		return d
	}

	// An absent limit is cached too: ten Admits, one read.
	for i := range 10 {
		admit("a" + itoa(i))
	}
	if n := cc.getItems.Load(); n != 1 {
		t.Fatalf("10 Admits with the cache read the limit %d times, want 1", n)
	}
	clock.Advance(9 * time.Second)
	admit("b")
	if n := cc.getItems.Load(); n != 1 {
		t.Fatalf("inside the ttl: %d reads", n)
	}
	clock.Advance(time.Second) // 10 s after the read: expired
	admit("c")
	if n := cc.getItems.Load(); n != 2 {
		t.Fatalf("at the ttl: %d reads, want 2", n)
	}

	// Another process lowers the limit behind this one's back: this one enforces it within the ttl.
	other, err := New(cc.Memory, ItemLimits(cc.Memory), []*Plan{testPlan(t)}, WithClock(clock.Now))
	if err != nil {
		t.Fatal(err)
	}
	if err := other.SetLimit(ctx, setLimit(1)); err != nil {
		t.Fatal(err)
	}
	if d := admit("d"); d.LimitSource != LimitDefault {
		t.Fatalf("stale inside the ttl is allowed, got %+v", d)
	}
	clock.Advance(10 * time.Second)
	if d := admit("e"); d.LimitSource != LimitCustomer || d.Outcome != OutcomeExhausted {
		t.Fatalf("after the ttl the new limit holds: %+v", d)
	}

	// This process's own SetLimit and DeleteLimit are seen at once.
	if err := q.SetLimit(ctx, setLimit(1000)); err != nil {
		t.Fatal(err)
	}
	if d := admit("f"); d.Ceiling != 1000 {
		t.Fatalf("after its own SetLimit: %+v", d)
	}
	if err := q.DeleteLimit(ctx, limitReq); err != nil {
		t.Fatal(err)
	}
	if d := admit("g"); d.LimitSource != LimitDefault {
		t.Fatalf("after its own DeleteLimit: %+v", d)
	}
}

func TestLimitCacheOffByDefaultReadsEveryTime(t *testing.T) {
	cc := &countingCounter{Memory: NewMemory().WithClock(func() time.Time { return testNow })}
	q := newTestQuota(t, cc)
	admitN(t, q, 1, 5)
	if n := cc.getItems.Load(); n != 5 {
		t.Fatalf("5 Admits without a cache: %d limit reads, want 5", n)
	}
	if n := cc.adds.Load(); n != 5 {
		t.Fatalf("%d adds, want 5", n)
	}
}

func TestLimitCacheDoesNotCacheFailures(t *testing.T) {
	ctx := context.Background()
	cc := &countingCounter{Memory: NewMemory().WithClock(func() time.Time { return testNow }), itemErr: errors.New("down")}
	q := newTestQuota(t, cc, WithLimitCache(time.Minute))
	if d, _ := q.Admit(ctx, create("a")); d.Outcome != OutcomeUnavailable {
		t.Fatalf("%+v", d)
	}
	cc.itemErr = nil
	if d, err := q.Admit(ctx, create("a")); err != nil || !d.Allowed() {
		t.Fatalf("after the store came back: %+v, %v", d, err)
	}
}

func TestLimitCacheIsBounded(t *testing.T) {
	c := &limitCache{m: map[string]limitEntry{}}
	now := testNow
	for i := range maxLimitCacheEntries + 50 {
		c.put("k"+itoa(i), limitEntry{until: now.Add(time.Minute)}, now)
	}
	if len(c.m) != maxLimitCacheEntries {
		t.Fatalf("cache holds %d entries, want %d", len(c.m), maxLimitCacheEntries)
	}
	// Expired entries make room.
	c.put("fresh", limitEntry{until: now.Add(5 * time.Minute)}, now.Add(2*time.Minute))
	if _, ok := c.get("fresh", now.Add(2*time.Minute)); !ok {
		t.Fatal("a new entry did not replace expired ones")
	}
}

func TestNewRefusesANegativeLimitCacheTTL(t *testing.T) {
	if _, err := New(NewMemory(), NewMemoryLimits(), []*Plan{testPlan(t)}, WithLimitCache(-time.Second)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("got %v", err)
	}
	if _, err := New(NewMemory(), NewMemoryLimits(), []*Plan{testPlan(t)}, WithLimitCache(0)); err != nil {
		t.Fatalf("a ttl of 0 is off: %v", err)
	}
}
