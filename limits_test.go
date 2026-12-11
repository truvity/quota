package quota

import (
	"context"
	"errors"
	"testing"
	"time"
)

// errLimits is a Limits whose store does not answer.
type errLimits struct{ err error }

func (e errLimits) GetLimit(context.Context, LimitRequest) (Limit, bool, error) {
	return Limit{}, false, e.err
}
func (e errLimits) PutLimit(context.Context, LimitRequest, Limit) error { return e.err }
func (e errLimits) DeleteLimit(context.Context, LimitRequest) error     { return e.err }

// The limits are a store of their own: with a Limits apart from the Counter, a limit never reaches the counter's store.
func TestLimitsApartFromTheCounter(t *testing.T) {
	ctx := context.Background()
	mem := NewMemory().WithClock(func() time.Time { return testNow })
	limits := NewMemoryLimits()
	q := newTestQuotaWith(t, mem, limits)

	if err := q.SetLimit(ctx, setLimit(3)); err != nil {
		t.Fatal(err)
	}
	if l, found, err := limits.GetLimit(ctx, limitReq); err != nil || !found || l.Ceiling != 3 || !l.UpdatedAt.Equal(testNow) {
		t.Fatalf("the limit in the product's store: %+v, %v, %v", l, found, err)
	}
	if _, found, err := mem.GetItem(ctx, LimitKey("url-shortener", ScopeCustomer, "cust-1", "links.created")); err != nil || found {
		t.Fatalf("the limit reached the counter's store: found %v, %v", found, err)
	}
	if n, last := admitN(t, q, 1, 5); n != 3 || last.LimitSource != LimitCustomer || last.Ceiling != 3 {
		t.Fatalf("admitted %d, last %+v; want 3 under the stored limit", n, last)
	}
	us, err := q.Usage(ctx, UsageRequest{Product: "url-shortener", Scope: ScopeCustomer, ScopeID: "cust-1"})
	if err != nil || len(us) != 1 || us[0].Used != 3 || us[0].Ceiling != 3 || us[0].LimitSource != LimitCustomer {
		t.Fatalf("usage: %+v, %v", us, err)
	}
	if err := q.DeleteLimit(ctx, limitReq); err != nil {
		t.Fatal(err)
	}
	if _, found, _ := limits.GetLimit(ctx, limitReq); found {
		t.Fatal("DeleteLimit left the limit in the product's store")
	}
	if d, err := q.Admit(ctx, create("after")); err != nil || d.LimitSource != LimitDefault {
		t.Fatalf("after the delete: %+v, %v", d, err)
	}
}

// A dead counter store does not stop the limit calls, and a dead limits store does not stop the counter: the two fail apart.
func TestLimitsAndCounterFailApart(t *testing.T) {
	ctx := context.Background()
	down := errors.New("down")

	// Counter down, Limits up: the limit calls work, an Admit follows the fail mode.
	q := newTestQuotaWith(t, errCounter{down}, NewMemoryLimits())
	if err := q.SetLimit(ctx, setLimit(5)); err != nil {
		t.Fatalf("SetLimit with the counter store down: %v", err)
	}
	if l, found, err := q.GetLimit(ctx, limitReq); err != nil || !found || l.Ceiling != 5 {
		t.Fatalf("GetLimit with the counter store down: %+v, %v, %v", l, found, err)
	}
	if d, err := q.Admit(ctx, create("a")); err != nil || d.Outcome != OutcomeUnavailable || d.LimitSource != LimitCustomer {
		t.Fatalf("Admit with the counter store down: %+v, %v", d, err)
	}
	if err := q.DeleteLimit(ctx, limitReq); err != nil {
		t.Fatalf("DeleteLimit with the counter store down: %v", err)
	}

	// Limits down, Counter up: the read of the limit is a store that does not answer, so the fail mode decides, and nothing is counted.
	mem := NewMemory().WithClock(func() time.Time { return testNow })
	q = newTestQuotaWith(t, mem, errLimits{down})
	if d, err := q.Admit(ctx, create("b")); err != nil || d.Outcome != OutcomeUnavailable {
		t.Fatalf("Admit with the limits store down, closed line: %+v, %v", d, err)
	}
	open := AdmitRequest{Product: "url-shortener", Scope: ScopeOrganization, ScopeID: "org-9", Meter: "api.calls", Amount: 1, ID: opID("c")}
	if d, err := q.Admit(ctx, open); err != nil || d.Outcome != OutcomeAdmitted || !d.Flagged {
		t.Fatalf("Admit with the limits store down, open line: %+v, %v", d, err)
	}
	if n, found := peek(mem, "url-shortener/cust-1/links.created/2026-12"); found || n != 0 {
		t.Fatalf("a counter was written without a ceiling: %d, %v", n, found)
	}
	// The limit calls and Usage have no fail mode: the error is the caller's, and it is not ErrInvalid.
	if err := q.SetLimit(ctx, setLimit(5)); err == nil || errors.Is(err, ErrInvalid) {
		t.Fatalf("SetLimit over a dead limits store: %v", err)
	}
	if _, _, err := q.GetLimit(ctx, limitReq); err == nil || errors.Is(err, ErrInvalid) {
		t.Fatalf("GetLimit over a dead limits store: %v", err)
	}
	if err := q.DeleteLimit(ctx, limitReq); err == nil || errors.Is(err, ErrInvalid) {
		t.Fatalf("DeleteLimit over a dead limits store: %v", err)
	}
	if _, err := q.Usage(ctx, UsageRequest{Product: "url-shortener", Scope: ScopeCustomer, ScopeID: "cust-1"}); err == nil || errors.Is(err, ErrInvalid) {
		t.Fatalf("Usage over a dead limits store: %v", err)
	}
}

// An ErrInvalid from the product's Limits is a break of its contract, not an outage: no fail mode hides it.
func TestAnInvalidFromLimitsIsNotAnOutage(t *testing.T) {
	q := newTestQuotaWith(t, NewMemory(), errLimits{ErrInvalid})
	if _, err := q.Admit(context.Background(), create("a")); !errors.Is(err, ErrInvalid) {
		t.Fatalf("got %v; an ErrInvalid from the limits store is a bug, not an outage", err)
	}
}

// ItemLimits keeps a limit exactly as release v0.1 did: the same key and the same JSON, so a limit written then is read now.
func TestItemLimitsKeepTheV01Item(t *testing.T) {
	ctx := context.Background()
	mem := NewMemory().WithClock(func() time.Time { return testNow })
	q := newTestQuota(t, mem) // mem holds Items, so the limits are ItemLimits(mem)
	r := setLimit(9)
	r.ValidFrom = testNow.Add(time.Hour)
	if err := q.SetLimit(ctx, r); err != nil {
		t.Fatal(err)
	}
	b, found, err := mem.GetItem(ctx, "limit/url-shortener/customer/cust-1/links.created")
	if err != nil || !found {
		t.Fatalf("no item under the v0.1 key: %v, %v", found, err)
	}
	want := `{"ceiling":9,"updated_at":"2026-12-10T09:30:00Z","valid_from":"2026-12-10T10:30:00Z"}`
	if string(b) != want {
		t.Fatalf("item = %s, want %s", b, want)
	}
	// A limit written by v0.1 is read by the adapter.
	old := `{"ceiling":4,"updated_at":"2026-12-09T00:00:00Z"}`
	if err := mem.PutItem(ctx, LimitKey("url-shortener", ScopeCustomer, "cust-2", "links.created"), []byte(old)); err != nil {
		t.Fatal(err)
	}
	l, found, err := q.GetLimit(ctx, LimitRequest{Product: "url-shortener", Scope: ScopeCustomer, ScopeID: "cust-2", Meter: "links.created"})
	if err != nil || !found || l.Ceiling != 4 || !l.ValidFrom.IsZero() {
		t.Fatalf("a v0.1 limit: %+v, %v, %v", l, found, err)
	}
}
