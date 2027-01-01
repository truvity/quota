package service_test

import (
	"context"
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
}

func TestStoreOfLimitsWithoutTheMarker(t *testing.T) {
	e := newEnv(t)
	limits := quota.NewMemory()
	block(t, limits)
	in := e.ready(t, service.Deps{Counter: quota.NewMemory(), LimitItems: limits})
	c := e.client(t, in, e.good(t, "both"))
	neverLetIn(t, c)

	// init-limits while the service runs: the watch finds the marker.
	withMarker(limits)
	deadline := time.Now().Add(3 * time.Second)
	for admitBlocked(t, c) != pb.Outcome_OUTCOME_EXHAUSTED {
		if time.Now().After(deadline) {
			t.Fatal("the marker was not noticed")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestStoreOfLimitsEmptiedWhileRunning(t *testing.T) {
	e := newEnv(t)
	limits := quota.NewMemory()
	withMarker(limits)
	block(t, limits)
	in := e.ready(t, service.Deps{Counter: quota.NewMemory(), LimitItems: limits})
	c := e.client(t, in, e.good(t, "both"))
	if got := admitBlocked(t, c); got != pb.Outcome_OUTCOME_EXHAUSTED {
		t.Fatalf("%v, want exhausted", got)
	}

	ctx := context.Background()
	for _, key := range []string{service.MarkerKey, quota.LimitKey(blocked.Product, blocked.Scope, blocked.ScopeID, blocked.Meter)} {
		if err := limits.DeleteItem(ctx, key); err != nil {
			t.Fatal(err)
		}
	}
	// A write notices it at once.
	wantRefused(t, fiveCalls[1].do(ctx, c, product), connect.CodeUnavailable, "store")

	// The gap for a question: one interval of the watch and one read. After it nothing is let in.
	time.Sleep(1500 * time.Millisecond)
	neverLetIn(t, c)
}
