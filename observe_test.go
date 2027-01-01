package quota

import (
	"context"
	"errors"
	"testing"
	"time"
)

// watched is an observer that keeps what it was told.
func watched(events *[]Event) Option {
	return WithObserver(func(_ context.Context, e Event) { *events = append(*events, e) })
}

// take returns the only event since the last take, and fails when there is not exactly one.
func take(t *testing.T, events *[]Event) Event {
	t.Helper()
	if len(*events) != 1 {
		t.Fatalf("the observer was told %+v, want one event", *events)
	}
	e := (*events)[0]
	*events = nil
	return e
}

func TestObserverIsToldOfEveryDecision(t *testing.T) {
	ctx := context.Background()
	var events []Event
	q := newTestQuota(t, NewMemory().WithClock(func() time.Time { return testNow }), watched(&events))
	want := Event{Call: CallAdmit, Product: "url-shortener", Meter: "links.created", Outcome: OutcomeAdmitted}

	if _, err := q.Admit(ctx, create("a")); err != nil {
		t.Fatal(err)
	}
	if e := take(t, &events); e != want {
		t.Fatalf("admitted: %+v", e)
	}
	if _, err := q.Admit(ctx, create("a")); err != nil {
		t.Fatal(err)
	}
	want.Replayed = true
	if e := take(t, &events); e != want {
		t.Fatalf("replayed: %+v", e)
	}
	if err := q.SetLimit(ctx, SetLimitRequest{Product: "url-shortener", Scope: ScopeCustomer, ScopeID: "cust-1", Meter: "links.created", Ceiling: 1}); err != nil {
		t.Fatal(err)
	}
	if len(events) != 0 {
		t.Fatalf("a limit call that worked was told: %+v", events)
	}
	if _, err := q.Admit(ctx, create("b")); err != nil {
		t.Fatal(err)
	}
	want.Replayed, want.Outcome = false, OutcomeExhausted
	if e := take(t, &events); e != want {
		t.Fatalf("exhausted: %+v", e)
	}
	bad := create("c")
	bad.Amount = 0
	if _, err := q.Admit(ctx, bad); err == nil || len(events) != 0 {
		t.Fatalf("a malformed request: err %v, told %+v", err, events)
	}
}

func TestObserverIsToldWhyAStoreGaveNoAnswer(t *testing.T) {
	ctx := context.Background()
	down := errors.New("the store is down")
	var events []Event
	q := newTestQuota(t, errCounter{down}, watched(&events))
	lr := LimitRequest{Product: "url-shortener", Scope: ScopeCustomer, ScopeID: "cust-1", Meter: "links.created"}
	for _, c := range []struct {
		call Call
		do   func()
	}{
		{CallAdmit, func() { _, _ = q.Admit(ctx, create("a")) }},
		{CallSetLimit, func() {
			_ = q.SetLimit(ctx, SetLimitRequest{Product: lr.Product, Scope: lr.Scope, ScopeID: lr.ScopeID, Meter: lr.Meter, Ceiling: 1})
		}},
		{CallGetLimit, func() { _, _, _ = q.GetLimit(ctx, lr) }},
		{CallDeleteLimit, func() { _ = q.DeleteLimit(ctx, lr) }},
		{CallUsage, func() {
			_, _ = q.Usage(ctx, UsageRequest{Product: lr.Product, Scope: lr.Scope, ScopeID: lr.ScopeID})
		}},
	} {
		c.do()
		e := take(t, &events)
		if e.Call != c.call || e.Product != lr.Product || e.Meter == "" || !errors.Is(e.Err, down) {
			t.Errorf("%s: %+v", c.call, e)
		}
		if decided := e.Outcome != ""; decided != (c.call == CallAdmit) {
			t.Errorf("%s: outcome %q", c.call, e.Outcome)
		}
	}
}

// slowCounter answers when the context of the call has ended, as a store that hangs does.
type slowCounter struct{ errCounter }

func (slowCounter) GetItem(ctx context.Context, _ string) ([]byte, bool, error) {
	<-ctx.Done()
	return nil, false, errors.New("interrupted")
}

func TestObserverAndTheContextOfTheCaller(t *testing.T) {
	var events []Event
	q := newTestQuota(t, slowCounter{}, watched(&events))

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if _, err := q.Admit(ctx, create("a")); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	if e := take(t, &events); e.Outcome != "" || !errors.Is(e.Err, context.DeadlineExceeded) {
		t.Fatalf("a store that hangs: %+v", e)
	}

	gone, leave := context.WithCancel(context.Background())
	time.AfterFunc(10*time.Millisecond, leave)
	if _, err := q.Admit(gone, create("b")); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if len(events) != 0 {
		t.Fatalf("a caller that has gone was told as an outage: %+v", events)
	}
}

func TestObserverIsToldOfABrokenContract(t *testing.T) {
	var events []Event
	q := newTestQuota(t, errCounter{ErrInvalid}, watched(&events))
	if _, err := q.Admit(context.Background(), create("a")); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if e := take(t, &events); e.Outcome != "" || !errors.Is(e.Err, ErrInvalid) {
		t.Fatalf("%+v", e)
	}
}
