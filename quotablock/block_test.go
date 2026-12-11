package quotablock_test

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"connectrpc.com/connect"

	"github.com/truvity/atoom/common/refusal"

	"github.com/truvity/quota"
	"github.com/truvity/quota/conformance"
	pb "github.com/truvity/quota/gen/quota/v1alpha1"
	"github.com/truvity/quota/quotablock"
)

// TestKitOverMemory runs the kit through the block's Connect handler in-process over quota.Memory. Every case must run: a skip is not
// a pass.
func TestKitOverMemory(t *testing.T) {
	counter := conformance.NewOutage(quota.NewMemory())
	b, err := quotablock.New(quotablock.Options{Counter: counter, Limits: counter.Limits(quota.NewMemoryLimits()), Plans: conformance.Plans(), Rules: conformance.Rules()})
	if err != nil {
		t.Fatal(err)
	}
	client, stop := b.InProcess()
	defer stop()
	var out bytes.Buffer
	res, err := conformance.Run(context.Background(), conformance.Target{Client: client, Outage: counter.Set}, &out)
	t.Log("\n" + out.String())
	if err != nil {
		t.Fatal(err)
	}
	if res.Skipped != 0 || res.OK != res.Cases {
		t.Fatalf("the kit ran %d cases, %d ok, %d skipped: every case must run", res.Cases, res.OK, res.Skipped)
	}
}

// TestKitRunsAgain: a second run against the same store starts clean, because each run writes under scope ids of its own.
func TestKitRunsAgain(t *testing.T) {
	b, err := quotablock.New(quotablock.Options{Counter: quota.NewMemory(), Limits: quota.NewMemoryLimits(), Plans: conformance.Plans(), Rules: conformance.Rules()})
	if err != nil {
		t.Fatal(err)
	}
	client, stop := b.InProcess()
	defer stop()
	for i := range 2 {
		var out bytes.Buffer
		res, err := conformance.Run(context.Background(), conformance.Target{Client: client}, &out)
		if err != nil {
			t.Fatalf("run %d: %v\n%s", i+1, err, out.String())
		}
		if res.Skipped == 0 {
			t.Fatalf("run %d: without an Outage the outage cases must be reported as skipped, got none", i+1)
		}
	}
}

func TestNewRefusesWhatIsMissing(t *testing.T) {
	plans := conformance.Plans()
	mem := quota.NewMemory()
	limits := quota.NewMemoryLimits()
	q, err := quota.New(mem, limits, plans)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		opts quotablock.Options
		want string
	}{
		{"no rules", quotablock.Options{Counter: mem, Limits: limits, Plans: plans}, "Rules"},
		{"no counter", quotablock.Options{Limits: limits, Plans: plans, Rules: quotablock.AllowAll()}, "Counter"},
		{"no limits", quotablock.Options{Counter: mem, Plans: plans, Rules: quotablock.AllowAll()}, "Limits"},
		{"no plans", quotablock.Options{Counter: mem, Limits: limits, Rules: quotablock.AllowAll()}, "Plans"},
		{"a quota and a counter", quotablock.Options{Quota: q, Counter: mem, Rules: quotablock.AllowAll()}, "Quota"},
		{"a quota and limits", quotablock.Options{Quota: q, Limits: limits, Rules: quotablock.AllowAll()}, "Quota"},
		{"nothing", quotablock.Options{}, "Rules"},
	}
	for _, c := range cases {
		if _, err := quotablock.New(c.opts); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want a problem naming %s", c.name, err, c.want)
		}
	}
	bad := []*quota.Plan{{Product: "Bad Name"}}
	if _, err := quotablock.New(quotablock.Options{Counter: mem, Limits: limits, Plans: bad, Rules: quotablock.AllowAll()}); !errors.Is(err, quota.ErrInvalid) {
		t.Errorf("an invalid plan: err = %v, want quota.ErrInvalid", err)
	}
}

// TestDenyAllRefusesEverything: no default allows a call; DenyAll refuses all five, with the reason rule.
func TestDenyAllRefusesEverything(t *testing.T) {
	b, err := quotablock.New(quotablock.Options{Counter: quota.NewMemory(), Limits: quota.NewMemoryLimits(), Plans: conformance.Plans(), Rules: quotablock.DenyAll()})
	if err != nil {
		t.Fatal(err)
	}
	client, stop := b.InProcess()
	defer stop()
	ctx := context.Background()
	id := "01900000-0000-7000-8000-000000000000"
	calls := map[string]error{}
	_, calls["admit"] = client.Admit(ctx, connect.NewRequest(&pb.AdmitRequest{Product: conformance.Product, Scope: pb.Scope_SCOPE_CUSTOMER, ScopeId: "c", Meter: conformance.MeterClosed, Amount: 1, Id: id}))
	_, calls["set"] = client.SetLimit(ctx, connect.NewRequest(&pb.SetLimitRequest{Product: conformance.Product, Scope: pb.Scope_SCOPE_CUSTOMER, ScopeId: "c", Meter: conformance.MeterClosed}))
	_, calls["get"] = client.GetLimit(ctx, connect.NewRequest(&pb.GetLimitRequest{Product: conformance.Product, Scope: pb.Scope_SCOPE_CUSTOMER, ScopeId: "c", Meter: conformance.MeterClosed}))
	_, calls["delete"] = client.DeleteLimit(ctx, connect.NewRequest(&pb.DeleteLimitRequest{Product: conformance.Product, Scope: pb.Scope_SCOPE_CUSTOMER, ScopeId: "c", Meter: conformance.MeterClosed}))
	_, calls["usage"] = client.Usage(ctx, connect.NewRequest(&pb.UsageRequest{Product: conformance.Product, Scope: pb.Scope_SCOPE_CUSTOMER, ScopeId: "c"}))
	for name, err := range calls {
		if r, ok := refusal.Reason(err); connect.CodeOf(err) != connect.CodePermissionDenied || !ok || r != quotablock.ReasonRule {
			t.Errorf("%s: %v, want permission_denied/rule", name, err)
		}
	}
}

// TestRulesSeeTheCallAndItsOwnErrorsPass: the rules get the operation and the names; a Connect error of the rules reaches the caller as
// it is, and any other becomes rule, with nothing of its text.
func TestRulesSeeTheCallAndItsOwnErrorsPass(t *testing.T) {
	var seen []quotablock.Request
	own := refusal.New(connect.CodeResourceExhausted, "host-reason", "x")
	rules := quotablock.RulesFunc(func(_ context.Context, r quotablock.Request) error {
		seen = append(seen, r)
		switch r.Op {
		case quotablock.OpSetLimit:
			return own
		case quotablock.OpDeleteLimit:
			return errors.New("secret detail of the host")
		}
		return nil
	})
	b, err := quotablock.New(quotablock.Options{Counter: quota.NewMemory(), Limits: quota.NewMemoryLimits(), Plans: conformance.Plans(), Rules: rules})
	if err != nil {
		t.Fatal(err)
	}
	client, stop := b.InProcess()
	defer stop()
	ctx := context.Background()
	_, _ = client.Usage(ctx, connect.NewRequest(&pb.UsageRequest{Product: conformance.Product, Scope: pb.Scope_SCOPE_ORGANIZATION, ScopeId: "org-1", Authorization: []byte("a")}))
	_, err = client.SetLimit(ctx, connect.NewRequest(&pb.SetLimitRequest{Product: conformance.Product, Scope: pb.Scope_SCOPE_CUSTOMER, ScopeId: "c", Meter: conformance.MeterClosed}))
	if r, _ := refusal.Reason(err); connect.CodeOf(err) != connect.CodeResourceExhausted || r != "host-reason" {
		t.Errorf("the rules' own refusal: %v, want it as it was", err)
	}
	_, err = client.DeleteLimit(ctx, connect.NewRequest(&pb.DeleteLimitRequest{Product: conformance.Product, Scope: pb.Scope_SCOPE_CUSTOMER, ScopeId: "c", Meter: conformance.MeterClosed}))
	if r, _ := refusal.Reason(err); connect.CodeOf(err) != connect.CodePermissionDenied || r != quotablock.ReasonRule || strings.Contains(err.Error(), "secret") {
		t.Errorf("another error of the rules: %v, want permission_denied/rule with no text of it", err)
	}
	if len(seen) != 3 {
		t.Fatalf("the rules were asked %d times, want 3", len(seen))
	}
	u := seen[0]
	if u.Op != quotablock.OpUsage || u.Product != conformance.Product || u.Scope != quota.ScopeOrganization || u.ScopeID != "org-1" || u.Meter != "" || string(u.Authorization) != "a" {
		t.Errorf("the rules saw %+v for Usage", u)
	}
}

// TestSharedQuota: a block over a quota.Quota that the host also calls directly sees the same counters and limits.
func TestSharedQuota(t *testing.T) {
	q, err := quota.New(quota.NewMemory(), quota.NewMemoryLimits(), conformance.Plans())
	if err != nil {
		t.Fatal(err)
	}
	b, err := quotablock.New(quotablock.Options{Quota: q, Rules: quotablock.AllowAll()})
	if err != nil {
		t.Fatal(err)
	}
	client, stop := b.InProcess()
	defer stop()
	ctx := context.Background()
	if err := q.SetLimit(ctx, quota.SetLimitRequest{Product: conformance.Product, Scope: quota.ScopeCustomer, ScopeID: "c", Meter: conformance.MeterZero, Ceiling: 7}); err != nil {
		t.Fatal(err)
	}
	res, err := client.GetLimit(ctx, connect.NewRequest(&pb.GetLimitRequest{Product: conformance.Product, Scope: pb.Scope_SCOPE_CUSTOMER, ScopeId: "c", Meter: conformance.MeterZero}))
	if err != nil || !res.Msg.GetFound() || res.Msg.GetCeiling() != 7 {
		t.Fatalf("GetLimit through the block = %v, %v, want the limit set through the Go API", res, err)
	}
}

// TestKitHoldsAHostToItsRules: a host that allows every call fails the kit's rules cases, so the kit is more than a smoke test.
func TestKitHoldsAHostToItsRules(t *testing.T) {
	b, err := quotablock.New(quotablock.Options{Counter: quota.NewMemory(), Limits: quota.NewMemoryLimits(), Plans: conformance.Plans(), Rules: quotablock.AllowAll()})
	if err != nil {
		t.Fatal(err)
	}
	client, stop := b.InProcess()
	defer stop()
	var out bytes.Buffer
	res, err := conformance.Run(context.Background(), conformance.Target{Client: client}, &out)
	if err == nil || res.Failed != 2 || !strings.Contains(out.String(), "FAIL the_hosts_rules_decide") || !strings.Contains(out.String(), "FAIL the_authorization_reaches_the_rules") {
		t.Fatalf("a host that allows everything: err = %v, %d failed, want the two rules cases to fail:\n%s", err, res.Failed, out.String())
	}
}
