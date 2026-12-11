package quotablock_test

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/truvity/atoom/common/refusal"

	"github.com/truvity/quota"
	"github.com/truvity/quota/conformance"
	pb "github.com/truvity/quota/gen/quota/v1alpha1"
	"github.com/truvity/quota/gen/quota/v1alpha1/quotav1alpha1connect"
	"github.com/truvity/quota/quotablock"
)

type callerKey struct{}

func withCaller(ctx context.Context, c string) context.Context {
	return context.WithValue(ctx, callerKey{}, c)
}

func whoFromContext(ctx context.Context) (string, bool) {
	c, ok := ctx.Value(callerKey{}).(string)
	return c, ok
}

// recorder is a Rules that counts how often it was asked.
type recorder struct {
	asked int
	err   error
}

func (r *recorder) Decide(context.Context, quotablock.Request) error { r.asked++; return r.err }

func TestBindProductsDecides(t *testing.T) {
	cases := []struct {
		name    string
		ctx     context.Context
		product string
		wantErr bool
	}{
		{"a bound product", withCaller(context.Background(), "a"), "p1", false},
		{"the other bound product", withCaller(context.Background(), "a"), "p2", false},
		{"a product bound to another caller", withCaller(context.Background(), "a"), "p3", true},
		{"a product nobody has", withCaller(context.Background(), "a"), "nope", true},
		{"an empty product", withCaller(context.Background(), "a"), "", true},
		{"an unknown caller", withCaller(context.Background(), "x"), "p1", true},
		{"no caller in the context", context.Background(), "p1", true},
		{"a caller with no products", withCaller(context.Background(), "empty"), "p1", true},
		{"a product is matched whole, not by prefix", withCaller(context.Background(), "a"), "p", true},
	}
	for _, c := range cases {
		next := &recorder{}
		rules := quotablock.BindProducts(whoFromContext, map[string][]string{"a": {"p1", "p2"}, "b": {"p3"}, "empty": nil}, next)
		err := rules.Decide(c.ctx, quotablock.Request{Op: quotablock.OpAdmit, Product: c.product})
		if (err != nil) != c.wantErr {
			t.Errorf("%s: err = %v, want error %v", c.name, err, c.wantErr)
		}
		if wantAsked := map[bool]int{true: 0, false: 1}[c.wantErr]; next.asked != wantAsked {
			t.Errorf("%s: next was asked %d times, want %d (next is never asked for a denied call)", c.name, next.asked, wantAsked)
		}
	}
}

// TestBindProductsDefersToNext: a call that passes the binding gets next's answer, error and all.
func TestBindProductsDefersToNext(t *testing.T) {
	want := errors.New("next says no")
	rules := quotablock.BindProducts(whoFromContext, map[string][]string{"a": {"p1"}}, &recorder{err: want})
	if err := rules.Decide(withCaller(context.Background(), "a"), quotablock.Request{Product: "p1"}); !errors.Is(err, want) {
		t.Fatalf("err = %v, want next's error", err)
	}
}

// TestBindProductsFailsClosedWithoutParts: a nil who or a nil next denies everything.
func TestBindProductsFailsClosedWithoutParts(t *testing.T) {
	bound := map[string][]string{"a": {"p1"}}
	ctx := withCaller(context.Background(), "a")
	for name, rules := range map[string]quotablock.Rules{
		"nil who":  quotablock.BindProducts(nil, bound, quotablock.AllowAll()),
		"nil next": quotablock.BindProducts(whoFromContext, bound, nil),
	} {
		if err := rules.Decide(ctx, quotablock.Request{Product: "p1"}); err == nil {
			t.Errorf("%s: allowed a call", name)
		}
	}
}

// TestBindProductsCopiesTheTable: a change of the host's map after the call changes nothing.
func TestBindProductsCopiesTheTable(t *testing.T) {
	bound := map[string][]string{"a": {"p1"}}
	rules := quotablock.BindProducts(whoFromContext, bound, quotablock.AllowAll())
	bound["a"][0] = "p2"
	bound["b"] = []string{"p1"}
	ctx := withCaller(context.Background(), "a")
	if err := rules.Decide(ctx, quotablock.Request{Product: "p1"}); err != nil {
		t.Errorf("p1 after the map changed: %v, want allowed", err)
	}
	if err := rules.Decide(ctx, quotablock.Request{Product: "p2"}); err == nil {
		t.Error("p2 after the map changed: allowed, want denied")
	}
	if err := rules.Decide(withCaller(context.Background(), "b"), quotablock.Request{Product: "p1"}); err == nil {
		t.Error("a caller added to the map after the call: allowed, want denied")
	}
}

// bindingBlock is a block of two products, kit (the kit's Plan) and kit-b (the same lines), with two callers: a bound to kit, b bound
// to kit-b. The caller is the x-caller header that a handler interceptor puts into the context, as a host's own interceptor would.
func bindingBlock(t *testing.T, next quotablock.Rules) quotav1alpha1connect.QuotaServiceClient {
	t.Helper()
	plans := conformance.Plans()
	other := *plans[0]
	other.Product = "kit-b"
	plans = append(plans, &other)
	rules := quotablock.BindProducts(whoFromContext, map[string][]string{"a": {conformance.Product}, "b": {"kit-b"}}, next)
	b, err := quotablock.New(quotablock.Options{Counter: quota.NewMemory(), Limits: quota.NewMemoryLimits(), Plans: plans, Rules: rules, QuotaOptions: []quota.Option{quota.WithClock(func() time.Time { return time.UnixMilli(opIDMillis) })}})
	if err != nil {
		t.Fatal(err)
	}
	server := connect.WithInterceptors(connect.UnaryInterceptorFunc(func(f connect.UnaryFunc) connect.UnaryFunc {
		return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
			if c := req.Header().Get("X-Caller"); c != "" {
				ctx = withCaller(ctx, c)
			}
			return f(ctx, req)
		}
	}))
	client, stop := b.InProcessWith([]connect.HandlerOption{server})
	t.Cleanup(stop)
	return client
}

func as[T any](caller string, m *T) *connect.Request[T] {
	r := connect.NewRequest(m)
	if caller != "" {
		r.Header().Set("X-Caller", caller)
	}
	return r
}

// opID is a UUIDv7 whose time is opIDMillis; the binding block runs on a clock fixed there, so that the id is within the bounds.
const (
	opID       = "01900000-0000-7000-8000-000000000000"
	opIDMillis = 0x019000000000
)

func admitFor(c quotav1alpha1connect.QuotaServiceClient, caller, product, meter string) (*connect.Response[pb.AdmitResponse], error) {
	return c.Admit(context.Background(), as(caller, &pb.AdmitRequest{Product: product, Scope: pb.Scope_SCOPE_CUSTOMER, ScopeId: "c1", Meter: meter, Amount: 1, Id: opID}))
}

// TestBoundCallerIsRefusedForAnotherProduct: through the block, a caller bound to one product is refused for another with
// permission_denied/rule on every call, and the refusal for a product that exists is the same as for one that does not, so that the
// binding leaks nothing of which products there are.
func TestBoundCallerIsRefusedForAnotherProduct(t *testing.T) {
	c := bindingBlock(t, quotablock.AllowAll())
	ctx := context.Background()

	if res, err := admitFor(c, "a", conformance.Product, conformance.MeterClosed); err != nil || res.Msg.GetOutcome() != pb.Outcome_OUTCOME_ADMITTED {
		t.Fatalf("a on its own product: %v, %v, want admitted", res, err)
	}
	if res, err := admitFor(c, "b", "kit-b", conformance.MeterClosed); err != nil || res.Msg.GetOutcome() != pb.Outcome_OUTCOME_ADMITTED {
		t.Fatalf("b on its own product: %v, %v, want admitted", res, err)
	}

	isRule := func(what string, err error) {
		t.Helper()
		if r, ok := refusal.Reason(err); connect.CodeOf(err) != connect.CodePermissionDenied || !ok || r != quotablock.ReasonRule {
			t.Errorf("%s: %v, want permission_denied/rule", what, err)
		}
	}
	_, other := admitFor(c, "a", "kit-b", conformance.MeterClosed)
	isRule("a admits on b's product", other)
	_, none := admitFor(c, "a", "no-such-product", conformance.MeterClosed)
	isRule("a admits on a product nobody has", none)
	_, unknownCaller := admitFor(c, "z", conformance.Product, conformance.MeterClosed)
	isRule("an unknown caller", unknownCaller)
	_, anonymous := admitFor(c, "", conformance.Product, conformance.MeterClosed)
	isRule("no caller", anonymous)

	// The refusal for a product that exists but is not the caller's, one that does not exist, an unknown caller and no caller is the same
	// error: same code, same detail, same text.
	for what, err := range map[string]error{"nobody has it": none, "unknown caller": unknownCaller, "no caller": anonymous} {
		if connect.CodeOf(err) != connect.CodeOf(other) || err.Error() != other.Error() || !reflect.DeepEqual(refusalOf(other), refusalOf(err)) {
			t.Errorf("the refusal for %s differs from the one for a product that exists: %v vs %v", what, err, other)
		}
	}

	// The same holds for the other four calls.
	_, e1 := c.SetLimit(ctx, as("a", &pb.SetLimitRequest{Product: "kit-b", Scope: pb.Scope_SCOPE_CUSTOMER, ScopeId: "c1", Meter: conformance.MeterClosed, Ceiling: 9}))
	isRule("SetLimit", e1)
	_, e2 := c.GetLimit(ctx, as("a", &pb.GetLimitRequest{Product: "kit-b", Scope: pb.Scope_SCOPE_CUSTOMER, ScopeId: "c1", Meter: conformance.MeterClosed}))
	isRule("GetLimit", e2)
	_, e3 := c.DeleteLimit(ctx, as("a", &pb.DeleteLimitRequest{Product: "kit-b", Scope: pb.Scope_SCOPE_CUSTOMER, ScopeId: "c1", Meter: conformance.MeterClosed}))
	isRule("DeleteLimit", e3)
	_, e4 := c.Usage(ctx, as("a", &pb.UsageRequest{Product: "kit-b", Scope: pb.Scope_SCOPE_CUSTOMER, ScopeId: "c1"}))
	isRule("Usage", e4)

	// A refused SetLimit wrote nothing: b still sees the Plan's ceiling.
	res, err := c.GetLimit(ctx, as("b", &pb.GetLimitRequest{Product: "kit-b", Scope: pb.Scope_SCOPE_CUSTOMER, ScopeId: "c1", Meter: conformance.MeterClosed}))
	if err != nil || res.Msg.GetFound() {
		t.Errorf("b reads the limit after a's refused SetLimit: %v, %v, want none", res, err)
	}
}

// TestBindingDefersToNextRules: a bound caller's call still goes through next, so the binding and the kit's own rules compose.
func TestBindingDefersToNextRules(t *testing.T) {
	c := bindingBlock(t, conformance.Rules())
	_, err := c.GetLimit(context.Background(), as("a", &pb.GetLimitRequest{Product: conformance.Product, Scope: pb.Scope_SCOPE_CUSTOMER, ScopeId: conformance.RefusedPrefix + "x", Meter: conformance.MeterClosed}))
	if r, _ := refusal.Reason(err); connect.CodeOf(err) != connect.CodePermissionDenied || r != quotablock.ReasonRule {
		t.Errorf("a refused scope id of the bound product: %v, want next's refusal", err)
	}
	if _, err := admitFor(c, "a", conformance.Product, conformance.MeterClosed); err != nil {
		t.Errorf("a on its product with another scope id: %v, want allowed", err)
	}
}

// refusalOf is the code, reason and field of a refusal, for comparing two.
func refusalOf(err error) [3]string {
	var ce *connect.Error
	if !errors.As(err, &ce) {
		return [3]string{"not a connect error"}
	}
	r, _ := refusal.Reason(err)
	f, _ := refusal.FieldPath(err)
	return [3]string{ce.Code().String(), r, f}
}
