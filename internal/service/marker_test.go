package service_test

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/truvity/quota"
	pb "github.com/truvity/quota/gen/quota/v1alpha1"
	"github.com/truvity/quota/gen/quota/v1alpha1/quotav1alpha1connect"
	"github.com/truvity/quota/internal/service"
)

// blocked is the limit of a customer with ceiling 0, and its request.
var blocked = quota.LimitRequest{Product: product, Scope: quota.ScopeCustomer, ScopeID: "c-blocked", Meter: meterClosed}

func block(t *testing.T, items quota.Items) {
	t.Helper()
	if err := quota.ItemLimits(items).PutLimit(context.Background(), blocked, quota.Limit{UpdatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
}

func admitBlocked(t *testing.T, c quotav1alpha1connect.QuotaServiceClient) pb.Outcome {
	t.Helper()
	res, err := c.Admit(context.Background(), admitRequest(product, meterClosed, blocked.ScopeID, newID()))
	if err != nil {
		t.Fatal(err)
	}
	return res.Msg.GetOutcome()
}

// neverLetIn fails unless the blocked customer is refused as the store not answering, and no call on the limits answers.
func neverLetIn(t *testing.T, c quotav1alpha1connect.QuotaServiceClient) {
	t.Helper()
	for range 5 {
		if got := admitBlocked(t, c); got != pb.Outcome_OUTCOME_UNAVAILABLE {
			t.Fatalf("a customer with ceiling 0: %v, want unavailable", got)
		}
	}
	for _, call := range fiveCalls[1:] {
		wantRefused(t, call.do(context.Background(), c, product), connect.CodeUnavailable, "store")
	}
}

func TestEmptyStoreOfLimits(t *testing.T) {
	e := newEnv(t)
	limits := quota.NewMemory()
	in := e.ready(t, service.Deps{Counter: quota.NewMemory(), LimitItems: limits})
	neverLetIn(t, e.client(t, in, e.good(t, "both")))
	if _, found, _ := limits.GetItem(context.Background(), quota.LimitKey(product, quota.ScopeCustomer, "c1", meterClosed)); found {
		t.Fatal("a limit was written into a store without the marker")
	}
	in.stop()
	<-in.done
	if !strings.Contains(in.log.String(), "the limits store has no marker") {
		t.Fatal("no line about the marker")
	}
}

// A limit that is there is used; "no limit" is not believed until the marker is there, and then at once.
func TestStoreOfLimitsWithoutTheMarker(t *testing.T) {
	e := newEnv(t)
	limits := quota.NewMemory()
	block(t, limits)
	in := e.ready(t, service.Deps{Counter: quota.NewMemory(), LimitItems: limits})
	c := e.client(t, in, e.good(t, "both"))
	if got := admitBlocked(t, c); got != pb.Outcome_OUTCOME_EXHAUSTED {
		t.Fatalf("a limit of 0 that is there: %v", got)
	}
	admit := func() pb.Outcome {
		res, err := c.Admit(context.Background(), admitRequest(product, meterClosed, "c-free", newID()))
		if err != nil {
			t.Fatal(err)
		}
		return res.Msg.GetOutcome()
	}
	if got := admit(); got != pb.Outcome_OUTCOME_UNAVAILABLE {
		t.Fatalf("no limit and no marker: %v", got)
	}
	withMarker(limits)
	if got := admit(); got != pb.Outcome_OUTCOME_ADMITTED {
		t.Fatalf("after init-limits: %v", got)
	}
}

// wiping is a store of limits that loses its table, the marker with it, just before its read number at.
type wiping struct {
	*quota.Memory
	mu        sync.Mutex
	reads, at int
	keys      []string
}

func (w *wiping) GetItem(ctx context.Context, key string) ([]byte, bool, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.reads++
	if w.reads == w.at {
		for _, k := range w.keys {
			if err := w.DeleteItem(ctx, k); err != nil {
				return nil, false, err
			}
		}
	}
	return w.Memory.GetItem(ctx, key)
}

// The table is emptied between any two calls of the store: a customer with ceiling 0 is never admitted on a closed line, and on an open
// one never without flagged; no Usage shows another ceiling than 0.
func TestStoreOfLimitsEmptiedBetweenAnyTwoCalls(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	for at := 1; at <= 16; at++ {
		w := &wiping{Memory: quota.NewMemory(), at: at, keys: []string{service.MarkerKey}}
		withMarker(w.Memory)
		for _, meter := range []string{meterClosed, meterOpen} {
			r := blocked
			r.Meter = meter
			if err := quota.ItemLimits(w.Memory).PutLimit(ctx, r, quota.Limit{UpdatedAt: time.Now()}); err != nil {
				t.Fatal(err)
			}
			w.keys = append(w.keys, quota.LimitKey(r.Product, r.Scope, r.ScopeID, r.Meter))
		}
		in := e.ready(t, service.Deps{Counter: quota.NewMemory(), LimitItems: w})
		c := e.client(t, in, e.good(t, "both"))
		for range 3 {
			for _, meter := range []string{meterClosed, meterOpen} {
				res, err := c.Admit(ctx, admitRequest(product, meter, blocked.ScopeID, newID()))
				if err != nil {
					t.Fatal(err)
				}
				if res.Msg.GetOutcome() == pb.Outcome_OUTCOME_ADMITTED && (meter == meterClosed || !res.Msg.GetFlagged()) {
					t.Fatalf("emptied before read %d: %s admitted, flagged %v", at, meter, res.Msg.GetFlagged())
				}
			}
			res, err := c.Usage(ctx, connect.NewRequest(&pb.UsageRequest{Product: product, Scope: pb.Scope_SCOPE_CUSTOMER, ScopeId: blocked.ScopeID}))
			if err != nil {
				wantRefused(t, err, connect.CodeUnavailable, "store")
				continue
			}
			for _, m := range res.Msg.GetMeters() {
				if m.GetCeiling() != 0 {
					t.Fatalf("emptied before read %d: usage shows a ceiling of %d", at, m.GetCeiling())
				}
			}
		}
		in.stop()
		<-in.done
	}
}

// A limit that is there costs one read; none costs the marker's too; Usage reads the marker once for all its meters.
func TestReadsOfTheStoreOfLimits(t *testing.T) {
	e := newEnv(t)
	w := &wiping{Memory: quota.NewMemory()}
	withMarker(w.Memory)
	block(t, w.Memory)
	in := e.ready(t, service.Deps{Counter: quota.NewMemory(), LimitItems: w})
	c := e.client(t, in, e.good(t, "both"))
	reads := func(f func()) int {
		w.mu.Lock()
		before := w.reads
		w.mu.Unlock()
		f()
		w.mu.Lock()
		defer w.mu.Unlock()
		return w.reads - before
	}
	usage := func(customer string) func() {
		return func() { used(t, c, meterClosed, customer) }
	}
	for name, tc := range map[string]struct {
		got  int
		want int
	}{
		"Admit with a limit":      {reads(func() { admitBlocked(t, c) }), 1},
		"Admit without a limit":   {reads(func() { _ = fiveCalls[0].do(context.Background(), c, product) }), 2},
		"Usage with one limit":    {reads(usage(blocked.ScopeID)), 3},
		"Usage without any limit": {reads(usage("c-free")), 3},
	} {
		if tc.got != tc.want {
			t.Errorf("%s: %d reads, want %d", name, tc.got, tc.want)
		}
	}
}
