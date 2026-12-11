package quota_test

import (
	"context"
	"errors"
	"testing"

	"github.com/truvity/quota"
)

// TestInvalidRequestsCarryTheirReason: every refusal of a request is an ErrInvalid with the reason and the field the Connect contract
// turns into its Refusal detail.
func TestInvalidRequestsCarryTheirReason(t *testing.T) {
	q, err := quota.New(quota.NewMemory(), quota.NewMemoryLimits(), []*quota.Plan{{Product: "p", Lines: []quota.Line{
		{Meter: "m", Period: quota.PeriodMonth, Ceiling: 5, Scope: quota.ScopeCustomer, Fail: quota.FailClosed},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	id := "01900000-0000-7000-8000-000000000000"
	cases := []struct {
		name          string
		err           error
		reason, field string
	}{
		{"product", func() error {
			_, e := q.Admit(ctx, quota.AdmitRequest{Product: "x", Scope: quota.ScopeCustomer, ScopeID: "c", Meter: "m", Amount: 1, ID: id})
			return e
		}(), quota.ReasonProduct, "product"},
		{"meter", func() error {
			_, e := q.Admit(ctx, quota.AdmitRequest{Product: "p", Scope: quota.ScopeCustomer, ScopeID: "c", Meter: "x", Amount: 1, ID: id})
			return e
		}(), quota.ReasonMeter, "meter"},
		{"scope", func() error {
			_, e := q.Admit(ctx, quota.AdmitRequest{Product: "p", Scope: quota.ScopeOrganization, ScopeID: "c", Meter: "m", Amount: 1, ID: id})
			return e
		}(), quota.ReasonScope, "scope"},
		{"scope id", func() error {
			_, e := q.Admit(ctx, quota.AdmitRequest{Product: "p", Scope: quota.ScopeCustomer, ScopeID: "", Meter: "m", Amount: 1, ID: id})
			return e
		}(), quota.ReasonScopeID, "scope_id"},
		{"amount", func() error {
			_, e := q.Admit(ctx, quota.AdmitRequest{Product: "p", Scope: quota.ScopeCustomer, ScopeID: "c", Meter: "m", Amount: 0, ID: id})
			return e
		}(), quota.ReasonAmount, "amount"},
		{"id", func() error {
			_, e := q.Admit(ctx, quota.AdmitRequest{Product: "p", Scope: quota.ScopeCustomer, ScopeID: "c", Meter: "m", Amount: 1, ID: "x"})
			return e
		}(), quota.ReasonID, "id"},
		{"id time", func() error {
			_, e := q.Admit(ctx, quota.AdmitRequest{Product: "p", Scope: quota.ScopeCustomer, ScopeID: "c", Meter: "m", Amount: 1, ID: id})
			return e
		}(), quota.ReasonIDTime, "id"},
		{"ceiling", q.SetLimit(ctx, quota.SetLimitRequest{Product: "p", Scope: quota.ScopeCustomer, ScopeID: "c", Meter: "m", Ceiling: -1}), quota.ReasonCeiling, "ceiling"},
		{"usage scope", func() error {
			_, e := q.Usage(ctx, quota.UsageRequest{Product: "p", Scope: "x", ScopeID: "c"})
			return e
		}(), quota.ReasonScope, "scope"},
	}
	for _, c := range cases {
		reason, field, ok := quota.InvalidReason(c.err)
		if !errors.Is(c.err, quota.ErrInvalid) || !ok || reason != c.reason || field != c.field {
			t.Errorf("%s: %v: reason %q, field %q, ok %v; want %s, %s", c.name, c.err, reason, field, ok, c.reason, c.field)
		}
	}
	if _, _, ok := quota.InvalidReason(errors.New("store down")); ok {
		t.Error("a plain error has no reason")
	}
	if _, _, ok := quota.InvalidReason(quota.ErrInvalid); ok {
		t.Error("the bare ErrInvalid has no reason")
	}
}
