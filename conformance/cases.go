package conformance

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	"atoom.id/common/refusal"

	"github.com/truvity/quota"
	pb "github.com/truvity/quota/gen/quota/v1alpha1"
	"github.com/truvity/quota/quotablock"
)

// Cases are the kit's cases, in the order they run (docs/quota-block.md, "The kit").
func Cases() []Case {
	return []Case{
		{Name: "admit_under_at_and_over_the_ceiling", Run: ceilingCase},
		{Name: "a_replay_answers_the_first_total", Run: replayCase},
		{Name: "a_burst_admits_exactly_the_ceiling", Run: burstCase},
		{Name: "the_scope_of_the_line_decides", Run: scopeCase},
		{Name: "admit_refusals_have_their_reasons", Run: admitRefusals},
		{Name: "a_customers_limit_replaces_the_default", Run: limitsCase},
		{Name: "a_limit_can_wait_and_can_go", Run: limitLifeCase},
		{Name: "usage_is_the_standing_of_each_meter", Run: usageCase},
		{Name: "limit_and_usage_refusals_have_their_reasons", Run: limitRefusals},
		{Name: "the_hosts_rules_decide", Run: rulesCase},
		{Name: "the_authorization_reaches_the_rules", Run: authorizationCase},
		{Name: "a_store_down_fails_closed", NeedsOutage: true, Run: failClosedCase},
		{Name: "a_store_down_fails_open_and_flags", NeedsOutage: true, Run: failOpenCase},
		{Name: "a_store_down_is_unavailable_to_the_limit_calls", NeedsOutage: true, Run: limitCallsDownCase},
	}
}

// check joins the failures among errs.
func check(errs ...error) error { return errors.Join(errs...) }

// eq reports a field that is not what the case wants.
func eq[T comparable](what string, got, want T) error {
	if got != want {
		return fmt.Errorf("%s = %v, want %v", what, got, want)
	}
	return nil
}

// refused checks that err is the refusal with code, reason and field path.
func refused(what string, err error, code connect.Code, reason, field string) error {
	if err == nil {
		return fmt.Errorf("%s: no refusal, want %s/%s", what, code, reason)
	}
	r, ok := refusal.Reason(err)
	path, _ := refusal.FieldPath(err)
	if connect.CodeOf(err) != code || !ok || r != reason || path != field {
		return fmt.Errorf("%s: %v (reason %q, field %q), want %s/%s (field %q)", what, connect.CodeOf(err), r, path, code, reason, field)
	}
	return nil
}

func scopeOfMeter(meter string) pb.Scope {
	if meter == MeterOrg {
		return pb.Scope_SCOPE_ORGANIZATION
	}
	return pb.Scope_SCOPE_CUSTOMER
}

// admitReq is a valid request of the kit's Plan with a new id.
func admitReq(scopeID, meter string, amount int64) *pb.AdmitRequest {
	return &pb.AdmitRequest{Product: Product, Scope: scopeOfMeter(meter), ScopeId: scopeID, Meter: meter, Amount: amount, Id: newID(time.Now())}
}

func (k *Kit) call(ctx context.Context, m *pb.AdmitRequest) (*pb.AdmitResponse, error) {
	res, err := k.Client.Admit(ctx, connect.NewRequest(m))
	if err != nil {
		return nil, err
	}
	return res.Msg, nil
}

// admit makes one new attempt of amount units and fails the case on an error.
func (k *Kit) admit(ctx context.Context, scopeID, meter string, amount int64) (*pb.AdmitResponse, error) {
	r, err := k.call(ctx, admitReq(scopeID, meter, amount))
	if err != nil {
		return nil, fmt.Errorf("admit %s of %d: %w", meter, amount, err)
	}
	return r, nil
}

func (k *Kit) usage(ctx context.Context, scopeID string, scope pb.Scope, at *timestamppb.Timestamp) ([]*pb.MeterUsage, error) {
	res, err := k.Client.Usage(ctx, connect.NewRequest(&pb.UsageRequest{Product: Product, Scope: scope, ScopeId: scopeID, At: at}))
	if err != nil {
		return nil, fmt.Errorf("usage: %w", err)
	}
	return res.Msg.GetMeters(), nil
}

// used is the counter of one meter, from Usage.
func (k *Kit) used(ctx context.Context, scopeID, meter string) (*pb.MeterUsage, error) {
	rows, err := k.usage(ctx, scopeID, scopeOfMeter(meter), nil)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		if r.GetMeter() == meter {
			return r, nil
		}
	}
	return nil, fmt.Errorf("usage has no row for %s", meter)
}

func (k *Kit) setLimit(ctx context.Context, scopeID, meter string, ceiling int64, validFrom *timestamppb.Timestamp) error {
	_, err := k.Client.SetLimit(ctx, connect.NewRequest(&pb.SetLimitRequest{Product: Product, Scope: scopeOfMeter(meter), ScopeId: scopeID, Meter: meter, Ceiling: ceiling, ValidFrom: validFrom}))
	if err != nil {
		return fmt.Errorf("set limit: %w", err)
	}
	return nil
}

func (k *Kit) getLimit(ctx context.Context, scopeID, meter string) (*pb.GetLimitResponse, error) {
	res, err := k.Client.GetLimit(ctx, connect.NewRequest(&pb.GetLimitRequest{Product: Product, Scope: scopeOfMeter(meter), ScopeId: scopeID, Meter: meter}))
	if err != nil {
		return nil, fmt.Errorf("get limit: %w", err)
	}
	return res.Msg, nil
}

func (k *Kit) deleteLimit(ctx context.Context, scopeID, meter string) error {
	_, err := k.Client.DeleteLimit(ctx, connect.NewRequest(&pb.DeleteLimitRequest{Product: Product, Scope: scopeOfMeter(meter), ScopeId: scopeID, Meter: meter}))
	if err != nil {
		return fmt.Errorf("delete limit: %w", err)
	}
	return nil
}

func monthStart(t time.Time) time.Time {
	t = t.UTC()
	return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC)
}

// ceilingCase: the ceiling is reached, not passed; a refusal moves nothing; an attempt that does not fit is refused whole.
func ceilingCase(ctx context.Context, k *Kit) error {
	sid := k.ScopeID("ceiling")
	now := time.Now().UTC()
	r, err := k.admit(ctx, sid, MeterClosed, 2)
	if err != nil {
		return err
	}
	if err := check(
		eq("outcome", r.GetOutcome(), pb.Outcome_OUTCOME_ADMITTED), eq("flagged", r.GetFlagged(), false), eq("replayed", r.GetReplayed(), false),
		eq("total", r.GetTotal(), int64(2)), eq("remaining", r.GetRemaining(), int64(3)), eq("ceiling", r.GetCeiling(), int64(CeilingClosed)),
		eq("limit_source", r.GetLimitSource(), pb.LimitSource_LIMIT_SOURCE_DEFAULT), eq("http_status", r.GetHttpStatus(), int32(200)),
		eq("period", r.GetPeriod(), now.Format("2006-01")), eq("key", r.GetKey(), Product+"/"+sid+"/"+MeterClosed+"/"+now.Format("2006-01")),
	); err != nil {
		return fmt.Errorf("under the ceiling: %w", err)
	}
	if got, want := r.GetResetsAt().AsTime(), monthStart(now).AddDate(0, 1, 0); !got.Equal(want) {
		return fmt.Errorf("resets_at = %s, want %s", got, want)
	}
	if r, err = k.admit(ctx, sid, MeterClosed, 3); err != nil {
		return err
	}
	if err := check(eq("outcome", r.GetOutcome(), pb.Outcome_OUTCOME_ADMITTED), eq("total", r.GetTotal(), int64(5)), eq("remaining", r.GetRemaining(), int64(0))); err != nil {
		return fmt.Errorf("at the ceiling: %w", err)
	}
	if r, err = k.admit(ctx, sid, MeterClosed, 1); err != nil {
		return err
	}
	if err := check(
		eq("outcome", r.GetOutcome(), pb.Outcome_OUTCOME_EXHAUSTED), eq("http_status", r.GetHttpStatus(), int32(402)), eq("flagged", r.GetFlagged(), false),
		eq("replayed", r.GetReplayed(), false), eq("total", r.GetTotal(), int64(0)), eq("remaining", r.GetRemaining(), int64(0)),
		eq("ceiling", r.GetCeiling(), int64(CeilingClosed)), eq("limit_source", r.GetLimitSource(), pb.LimitSource_LIMIT_SOURCE_DEFAULT),
	); err != nil {
		return fmt.Errorf("over the ceiling: %w", err)
	}
	row, err := k.used(ctx, sid, MeterClosed)
	if err != nil {
		return err
	}
	if err := eq("used after a refusal", row.GetUsed(), int64(5)); err != nil {
		return fmt.Errorf("a refusal is not metered: %w", err)
	}

	// An attempt that does not fit is refused whole; a smaller one that fits is admitted.
	sid2 := k.ScopeID("ceiling-whole")
	if _, err = k.admit(ctx, sid2, MeterClosed, 2); err != nil {
		return err
	}
	if r, err = k.admit(ctx, sid2, MeterClosed, 4); err != nil {
		return err
	}
	if err := eq("outcome of 2+4 over 5", r.GetOutcome(), pb.Outcome_OUTCOME_EXHAUSTED); err != nil {
		return err
	}
	if r, err = k.admit(ctx, sid2, MeterClosed, 3); err != nil {
		return err
	}
	if err := check(eq("outcome of 2+3", r.GetOutcome(), pb.Outcome_OUTCOME_ADMITTED), eq("total", r.GetTotal(), int64(5))); err != nil {
		return fmt.Errorf("a refused attempt took nothing: %w", err)
	}
	sid3 := k.ScopeID("ceiling-huge")
	if r, err = k.admit(ctx, sid3, MeterClosed, CeilingClosed+1); err != nil {
		return err
	}
	return eq("outcome of 6 over 5", r.GetOutcome(), pb.Outcome_OUTCOME_EXHAUSTED)
}

// replayCase: the same id counts once and answers the total of its first answer, also at the ceiling.
func replayCase(ctx context.Context, k *Kit) error {
	sid := k.ScopeID("replay")
	first := admitReq(sid, MeterClosed, 2)
	r, err := k.call(ctx, first)
	if err != nil {
		return err
	}
	if err := eq("first total", r.GetTotal(), int64(2)); err != nil {
		return err
	}
	if r, err = k.admit(ctx, sid, MeterClosed, 1); err != nil {
		return err
	}
	if err := eq("total after another operation", r.GetTotal(), int64(3)); err != nil {
		return err
	}
	if r, err = k.call(ctx, first); err != nil {
		return err
	}
	if err := check(eq("outcome of the replay", r.GetOutcome(), pb.Outcome_OUTCOME_ADMITTED), eq("replayed", r.GetReplayed(), true),
		eq("total of the replay", r.GetTotal(), int64(2)), eq("http_status", r.GetHttpStatus(), int32(200))); err != nil {
		return fmt.Errorf("a replay answers the total of the first answer, not the counter now: %w", err)
	}
	if r, err = k.admit(ctx, sid, MeterClosed, 2); err != nil { // to the ceiling
		return err
	}
	if err := eq("total at the ceiling", r.GetTotal(), int64(5)); err != nil {
		return err
	}
	if r, err = k.call(ctx, first); err != nil {
		return err
	}
	if err := check(eq("outcome of the replay at the ceiling", r.GetOutcome(), pb.Outcome_OUTCOME_ADMITTED), eq("replayed", r.GetReplayed(), true), eq("total", r.GetTotal(), int64(2))); err != nil {
		return fmt.Errorf("a replay at the ceiling: %w", err)
	}
	row, err := k.used(ctx, sid, MeterClosed)
	if err != nil {
		return err
	}
	return eq("used after two replays", row.GetUsed(), int64(5))
}

// burstCase: concurrent attempts admit exactly the ceiling.
func burstCase(ctx context.Context, k *Kit) error {
	const callers = 20
	sid := k.ScopeID("burst")
	var (
		wg       sync.WaitGroup
		mu       sync.Mutex
		admitted int
		refusals int
		errs     []error
	)
	for range callers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, err := k.call(ctx, admitReq(sid, MeterClosed, 1))
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err != nil:
				errs = append(errs, err)
			case r.GetOutcome() == pb.Outcome_OUTCOME_ADMITTED:
				admitted++
			case r.GetOutcome() == pb.Outcome_OUTCOME_EXHAUSTED:
				refusals++
			default:
				errs = append(errs, fmt.Errorf("outcome %v", r.GetOutcome()))
			}
		}()
	}
	wg.Wait()
	if len(errs) > 0 {
		return errors.Join(errs...)
	}
	if admitted != CeilingClosed || refusals != callers-CeilingClosed {
		return fmt.Errorf("%d callers at a ceiling of %d: %d admitted and %d refused, want exactly %d and %d", callers, CeilingClosed, admitted, refusals, CeilingClosed, callers-CeilingClosed)
	}
	row, err := k.used(ctx, sid, MeterClosed)
	if err != nil {
		return err
	}
	return eq("used", row.GetUsed(), int64(CeilingClosed))
}

// scopeCase: a meter counts by the scope of its line, and an organization's counter is not a customer's.
func scopeCase(ctx context.Context, k *Kit) error {
	sid := k.ScopeID("scope")
	now := time.Now().UTC()
	r, err := k.admit(ctx, sid, MeterOrg, 3)
	if err != nil {
		return err
	}
	if err := check(eq("outcome", r.GetOutcome(), pb.Outcome_OUTCOME_ADMITTED), eq("total", r.GetTotal(), int64(3)), eq("ceiling", r.GetCeiling(), int64(CeilingOrg)),
		eq("period", r.GetPeriod(), now.Format("2006-01-02"))); err != nil {
		return fmt.Errorf("organization meter: %w", err)
	}
	if got, want := r.GetResetsAt().AsTime(), time.Date(now.Year(), now.Month(), now.Day()+1, 0, 0, 0, 0, time.UTC); !got.Equal(want) {
		return fmt.Errorf("resets_at of a day = %s, want %s", got, want)
	}
	if r, err = k.admit(ctx, sid, MeterOrg, 1); err != nil {
		return err
	}
	if err := eq("outcome over an organization's ceiling", r.GetOutcome(), pb.Outcome_OUTCOME_EXHAUSTED); err != nil {
		return err
	}
	if r, err = k.admit(ctx, sid, MeterClosed, 1); err != nil { // the same id string, a customer meter: another counter
		return err
	}
	if err := check(eq("outcome", r.GetOutcome(), pb.Outcome_OUTCOME_ADMITTED), eq("total", r.GetTotal(), int64(1))); err != nil {
		return fmt.Errorf("a customer's counter is not the organization's: %w", err)
	}
	m := admitReq(sid, MeterOrg, 1)
	m.Scope = pb.Scope_SCOPE_CUSTOMER
	_, err = k.call(ctx, m)
	if err := refused("an organization meter by customer", err, connect.CodeInvalidArgument, quota.ReasonScope, "scope"); err != nil {
		return err
	}
	m = admitReq(sid, MeterClosed, 1)
	m.Scope = pb.Scope_SCOPE_ORGANIZATION
	_, err = k.call(ctx, m)
	return refused("a customer meter by organization", err, connect.CodeInvalidArgument, quota.ReasonScope, "scope")
}

// admitRefusals: a request that cannot be decided is a refusal with its code, reason and field, not a decision.
func admitRefusals(ctx context.Context, k *Kit) error {
	sid := k.ScopeID("refusals")
	now := time.Now()
	valid := newID(now)
	cases := []struct {
		name          string
		mutate        func(m *pb.AdmitRequest)
		reason, field string
	}{
		{"unknown product", func(m *pb.AdmitRequest) { m.Product = "nope" }, quota.ReasonProduct, "product"},
		{"unknown meter", func(m *pb.AdmitRequest) { m.Meter = "nope" }, quota.ReasonMeter, "meter"},
		{"scope unset", func(m *pb.AdmitRequest) { m.Scope = pb.Scope_SCOPE_UNSPECIFIED }, quota.ReasonScope, "scope"},
		{"scope not the line's", func(m *pb.AdmitRequest) { m.Scope = pb.Scope_SCOPE_ORGANIZATION }, quota.ReasonScope, "scope"},
		{"scope unknown to this contract", func(m *pb.AdmitRequest) { m.Scope = pb.Scope(99) }, quota.ReasonScope, "scope"},
		{"empty scope id", func(m *pb.AdmitRequest) { m.ScopeId = "" }, quota.ReasonScopeID, "scope_id"},
		{"scope id with a slash", func(m *pb.AdmitRequest) { m.ScopeId = "a/b" }, quota.ReasonScopeID, "scope_id"},
		{"scope id with a space", func(m *pb.AdmitRequest) { m.ScopeId = "a b" }, quota.ReasonScopeID, "scope_id"},
		{"scope id of 129 octets", func(m *pb.AdmitRequest) { m.ScopeId = strings.Repeat("x", 129) }, quota.ReasonScopeID, "scope_id"},
		{"scope id with another sign", func(m *pb.AdmitRequest) { m.ScopeId = "a#b" }, quota.ReasonScopeID, "scope_id"},
		{"scope id that is an address", func(m *pb.AdmitRequest) { m.ScopeId = "name@example.com" }, quota.ReasonScopeID, "scope_id"},
		{"scope id not ASCII", func(m *pb.AdmitRequest) { m.ScopeId = "café" }, quota.ReasonScopeID, "scope_id"},
		{"amount 0", func(m *pb.AdmitRequest) { m.Amount = 0 }, quota.ReasonAmount, "amount"},
		{"amount below 0", func(m *pb.AdmitRequest) { m.Amount = -1 }, quota.ReasonAmount, "amount"},
		{"amount above 2^53-1", func(m *pb.AdmitRequest) { m.Amount = quota.MaxCeiling + 1 }, quota.ReasonAmount, "amount"},
		{"id not a UUID", func(m *pb.AdmitRequest) { m.Id = "not-a-uuid" }, quota.ReasonID, "id"},
		{"id empty", func(m *pb.AdmitRequest) { m.Id = "" }, quota.ReasonID, "id"},
		{"id in upper case", func(m *pb.AdmitRequest) { m.Id = strings.ToUpper(valid) }, quota.ReasonID, "id"},
		{"id of version 4", func(m *pb.AdmitRequest) { m.Id = valid[:14] + "4" + valid[15:] }, quota.ReasonID, "id"},
		{"id 10 minutes ahead of the clock", func(m *pb.AdmitRequest) { m.Id = newID(now.Add(10 * time.Minute)) }, quota.ReasonIDTime, "id"},
		{"id 3 hours behind the clock", func(m *pb.AdmitRequest) { m.Id = newID(now.Add(-3 * time.Hour)) }, quota.ReasonIDTime, "id"},
	}
	for _, c := range cases {
		m := admitReq(sid, MeterClosed, 1)
		c.mutate(m)
		_, err := k.call(ctx, m)
		if err := refused(c.name, err, connect.CodeInvalidArgument, c.reason, c.field); err != nil {
			return err
		}
	}
	row, err := k.used(ctx, sid, MeterClosed)
	if err != nil {
		return err
	}
	return eq("used after the refused requests", row.GetUsed(), int64(0))
}

// limitsCase: a customer's limit replaces the default ceiling, whole, and a default of 0 admits nothing without one.
func limitsCase(ctx context.Context, k *Kit) error {
	sid := k.ScopeID("limits")
	r, err := k.admit(ctx, sid, MeterZero, 1)
	if err != nil {
		return err
	}
	if err := check(eq("outcome", r.GetOutcome(), pb.Outcome_OUTCOME_EXHAUSTED), eq("ceiling", r.GetCeiling(), int64(0)), eq("limit_source", r.GetLimitSource(), pb.LimitSource_LIMIT_SOURCE_DEFAULT)); err != nil {
		return fmt.Errorf("a default of 0 admits nothing: %w", err)
	}
	before := time.Now().Add(-time.Minute)
	if err := k.setLimit(ctx, sid, MeterZero, 3, nil); err != nil {
		return err
	}
	for i := int64(1); i <= 3; i++ {
		if r, err = k.admit(ctx, sid, MeterZero, 1); err != nil {
			return err
		}
		if err := check(eq("outcome", r.GetOutcome(), pb.Outcome_OUTCOME_ADMITTED), eq("total", r.GetTotal(), i), eq("remaining", r.GetRemaining(), 3-i),
			eq("ceiling", r.GetCeiling(), int64(3)), eq("limit_source", r.GetLimitSource(), pb.LimitSource_LIMIT_SOURCE_CUSTOMER)); err != nil {
			return fmt.Errorf("admit %d under the customer's limit: %w", i, err)
		}
	}
	if r, err = k.admit(ctx, sid, MeterZero, 1); err != nil {
		return err
	}
	if err := check(eq("outcome", r.GetOutcome(), pb.Outcome_OUTCOME_EXHAUSTED), eq("limit_source", r.GetLimitSource(), pb.LimitSource_LIMIT_SOURCE_CUSTOMER)); err != nil {
		return fmt.Errorf("over the customer's limit: %w", err)
	}
	l, err := k.getLimit(ctx, sid, MeterZero)
	if err != nil {
		return err
	}
	if err := check(eq("found", l.GetFound(), true), eq("ceiling", l.GetCeiling(), int64(3)), eq("valid_from set", l.GetValidFrom() != nil, false)); err != nil {
		return fmt.Errorf("get limit: %w", err)
	}
	if at := l.GetUpdatedAt().AsTime(); l.GetUpdatedAt() == nil || at.Before(before) || at.After(time.Now().Add(time.Minute)) {
		return fmt.Errorf("updated_at = %v, want about now", l.GetUpdatedAt())
	}
	row, err := k.used(ctx, sid, MeterZero)
	if err != nil {
		return err
	}
	if err := check(eq("used", row.GetUsed(), int64(3)), eq("ceiling", row.GetCeiling(), int64(3)), eq("limit_source", row.GetLimitSource(), pb.LimitSource_LIMIT_SOURCE_CUSTOMER)); err != nil {
		return fmt.Errorf("usage with a limit: %w", err)
	}

	// A limit below the default lowers it; a limit does not move a counter, so one set below what is used refuses until the period ends.
	sid2 := k.ScopeID("limits-lower")
	if err := k.setLimit(ctx, sid2, MeterClosed, 2, nil); err != nil {
		return err
	}
	if r, err = k.admit(ctx, sid2, MeterClosed, 2); err != nil {
		return err
	}
	if err := check(eq("outcome", r.GetOutcome(), pb.Outcome_OUTCOME_ADMITTED), eq("ceiling", r.GetCeiling(), int64(2))); err != nil {
		return fmt.Errorf("a limit below the default: %w", err)
	}
	if r, err = k.admit(ctx, sid2, MeterClosed, 1); err != nil {
		return err
	}
	if err := eq("outcome over the lowered ceiling", r.GetOutcome(), pb.Outcome_OUTCOME_EXHAUSTED); err != nil {
		return err
	}
	if err := k.setLimit(ctx, sid2, MeterClosed, 10, nil); err != nil { // replaced whole: last write wins
		return err
	}
	if r, err = k.admit(ctx, sid2, MeterClosed, 3); err != nil {
		return err
	}
	if err := check(eq("outcome", r.GetOutcome(), pb.Outcome_OUTCOME_ADMITTED), eq("total", r.GetTotal(), int64(5)), eq("remaining", r.GetRemaining(), int64(5)), eq("ceiling", r.GetCeiling(), int64(10))); err != nil {
		return fmt.Errorf("a raised limit: %w", err)
	}
	if err := k.setLimit(ctx, sid2, MeterClosed, 1, nil); err != nil {
		return err
	}
	if r, err = k.admit(ctx, sid2, MeterClosed, 1); err != nil {
		return err
	}
	if err := eq("outcome under a ceiling set below the counter", r.GetOutcome(), pb.Outcome_OUTCOME_EXHAUSTED); err != nil {
		return err
	}
	if row, err = k.used(ctx, sid2, MeterClosed); err != nil {
		return err
	}
	return check(eq("used", row.GetUsed(), int64(5)), eq("ceiling", row.GetCeiling(), int64(1)))
}

// limitLifeCase: a limit that is not in force yet counts as absent; a limit that is deleted is gone; deleting nothing is fine.
func limitLifeCase(ctx context.Context, k *Kit) error {
	sid := k.ScopeID("limit-life")
	from := timestamppb.New(time.Now().Add(time.Hour).Truncate(time.Millisecond))
	if err := k.setLimit(ctx, sid, MeterClosed, 1, from); err != nil {
		return err
	}
	r, err := k.admit(ctx, sid, MeterClosed, 2)
	if err != nil {
		return err
	}
	if err := check(eq("outcome", r.GetOutcome(), pb.Outcome_OUTCOME_ADMITTED), eq("ceiling", r.GetCeiling(), int64(CeilingClosed)), eq("limit_source", r.GetLimitSource(), pb.LimitSource_LIMIT_SOURCE_DEFAULT)); err != nil {
		return fmt.Errorf("a limit that is not in force yet: %w", err)
	}
	l, err := k.getLimit(ctx, sid, MeterClosed)
	if err != nil {
		return err
	}
	if err := check(eq("found", l.GetFound(), true), eq("ceiling", l.GetCeiling(), int64(1)), eq("valid_from", l.GetValidFrom().AsTime().UnixMilli(), from.AsTime().UnixMilli())); err != nil {
		return fmt.Errorf("get limit returns it whether or not it is in force: %w", err)
	}
	if err := k.deleteLimit(ctx, sid, MeterClosed); err != nil {
		return err
	}
	if l, err = k.getLimit(ctx, sid, MeterClosed); err != nil {
		return err
	}
	if err := check(eq("found", l.GetFound(), false), eq("ceiling", l.GetCeiling(), int64(0))); err != nil {
		return fmt.Errorf("after delete: %w", err)
	}
	if err := k.deleteLimit(ctx, sid, MeterClosed); err != nil {
		return fmt.Errorf("deleting a limit that is not there: %w", err)
	}
	if err := k.deleteLimit(ctx, k.ScopeID("limit-never"), MeterOpen); err != nil {
		return fmt.Errorf("deleting a limit never set: %w", err)
	}
	if err := k.setLimit(ctx, sid, MeterClosed, 1, nil); err != nil {
		return err
	}
	if err := k.deleteLimit(ctx, sid, MeterClosed); err != nil {
		return err
	}
	if r, err = k.admit(ctx, sid, MeterClosed, 3); err != nil {
		return err
	}
	return check(eq("outcome", r.GetOutcome(), pb.Outcome_OUTCOME_ADMITTED), eq("ceiling", r.GetCeiling(), int64(CeilingClosed)), eq("limit_source", r.GetLimitSource(), pb.LimitSource_LIMIT_SOURCE_DEFAULT),
		eq("total", r.GetTotal(), int64(5)))
}

// usageCase: the meters of the scope, by name, with the live counters and the ceilings in force; nothing is written.
func usageCase(ctx context.Context, k *Kit) error {
	sid := k.ScopeID("usage")
	now := time.Now().UTC()
	if _, err := k.admit(ctx, sid, MeterClosed, 2); err != nil {
		return err
	}
	if _, err := k.admit(ctx, sid, MeterOpen, 1); err != nil {
		return err
	}
	rows, err := k.usage(ctx, sid, pb.Scope_SCOPE_CUSTOMER, nil)
	if err != nil {
		return err
	}
	want := []struct {
		meter         string
		used, ceiling int64
	}{{MeterClosed, 2, CeilingClosed}, {MeterOpen, 1, CeilingOpen}, {MeterZero, 0, 0}}
	if len(rows) != len(want) {
		return fmt.Errorf("usage of a customer has %d meters, want %d", len(rows), len(want))
	}
	for i, w := range want {
		r := rows[i]
		if err := check(eq("meter", r.GetMeter(), w.meter), eq("used", r.GetUsed(), w.used), eq("ceiling", r.GetCeiling(), w.ceiling), eq("limit_source", r.GetLimitSource(), pb.LimitSource_LIMIT_SOURCE_DEFAULT),
			eq("period", r.GetPeriod(), now.Format("2006-01")), eq("approximate", r.GetApproximate(), true)); err != nil {
			return fmt.Errorf("usage row %d (%s): %w", i, w.meter, err)
		}
		if got, wantAt := r.GetResetsAt().AsTime(), monthStart(now).AddDate(0, 1, 0); !got.Equal(wantAt) {
			return fmt.Errorf("usage row %s: resets_at = %s, want %s", w.meter, got, wantAt)
		}
	}
	rows, err = k.usage(ctx, k.ScopeID("usage-org"), pb.Scope_SCOPE_ORGANIZATION, nil)
	if err != nil {
		return err
	}
	if len(rows) != 1 || rows[0].GetMeter() != MeterOrg || rows[0].GetUsed() != 0 || rows[0].GetPeriod() != now.Format("2006-01-02") {
		return fmt.Errorf("usage of an organization = %v, want the one meter %s with 0 used", rows, MeterOrg)
	}
	// A past period reads as what it was, or 0 when its counters are gone; its key is that period's.
	past := now.AddDate(0, -2, 0)
	rows, err = k.usage(ctx, sid, pb.Scope_SCOPE_CUSTOMER, timestamppb.New(past))
	if err != nil {
		return err
	}
	if len(rows) != len(want) || rows[0].GetPeriod() != past.Format("2006-01") || rows[0].GetUsed() != 0 {
		return fmt.Errorf("usage at %s = %v, want the period %s with 0 used", past.Format("2006-01-02"), rows, past.Format("2006-01"))
	}
	row, err := k.used(ctx, sid, MeterClosed) // reading wrote nothing
	if err != nil {
		return err
	}
	return eq("used after the reads", row.GetUsed(), int64(2))
}

// limitRefusals: the limit calls and Usage refuse what cannot be decided, with the same reasons as Admit.
func limitRefusals(ctx context.Context, k *Kit) error {
	sid := k.ScopeID("limit-refusals")
	type call func() error
	set := func(mutate func(m *pb.SetLimitRequest)) call {
		return func() error {
			m := &pb.SetLimitRequest{Product: Product, Scope: pb.Scope_SCOPE_CUSTOMER, ScopeId: sid, Meter: MeterClosed, Ceiling: 3}
			mutate(m)
			_, err := k.Client.SetLimit(ctx, connect.NewRequest(m))
			return err
		}
	}
	get := func(mutate func(m *pb.GetLimitRequest)) call {
		return func() error {
			m := &pb.GetLimitRequest{Product: Product, Scope: pb.Scope_SCOPE_CUSTOMER, ScopeId: sid, Meter: MeterClosed}
			mutate(m)
			_, err := k.Client.GetLimit(ctx, connect.NewRequest(m))
			return err
		}
	}
	del := func(mutate func(m *pb.DeleteLimitRequest)) call {
		return func() error {
			m := &pb.DeleteLimitRequest{Product: Product, Scope: pb.Scope_SCOPE_CUSTOMER, ScopeId: sid, Meter: MeterClosed}
			mutate(m)
			_, err := k.Client.DeleteLimit(ctx, connect.NewRequest(m))
			return err
		}
	}
	use := func(mutate func(m *pb.UsageRequest)) call {
		return func() error {
			m := &pb.UsageRequest{Product: Product, Scope: pb.Scope_SCOPE_CUSTOMER, ScopeId: sid}
			mutate(m)
			_, err := k.Client.Usage(ctx, connect.NewRequest(m))
			return err
		}
	}
	badTime := &timestamppb.Timestamp{Seconds: 1 << 40} // beyond year 9999
	cases := []struct {
		name          string
		do            call
		reason, field string
	}{
		{"set: ceiling below 0", set(func(m *pb.SetLimitRequest) { m.Ceiling = -1 }), quota.ReasonCeiling, "ceiling"},
		{"set: ceiling above 2^53-1", set(func(m *pb.SetLimitRequest) { m.Ceiling = quota.MaxCeiling + 1 }), quota.ReasonCeiling, "ceiling"},
		{"set: unknown product", set(func(m *pb.SetLimitRequest) { m.Product = "nope" }), quota.ReasonProduct, "product"},
		{"set: unknown meter", set(func(m *pb.SetLimitRequest) { m.Meter = "nope" }), quota.ReasonMeter, "meter"},
		{"set: scope unset", set(func(m *pb.SetLimitRequest) { m.Scope = pb.Scope_SCOPE_UNSPECIFIED }), quota.ReasonScope, "scope"},
		{"set: scope not the line's", set(func(m *pb.SetLimitRequest) { m.Scope = pb.Scope_SCOPE_ORGANIZATION }), quota.ReasonScope, "scope"},
		{"set: bad scope id", set(func(m *pb.SetLimitRequest) { m.ScopeId = "a/b" }), quota.ReasonScopeID, "scope_id"},
		{"set: valid_from not a timestamp", set(func(m *pb.SetLimitRequest) { m.ValidFrom = badTime }), quotablock.ReasonTimestamp, "valid_from"},
		{"get: unknown meter", get(func(m *pb.GetLimitRequest) { m.Meter = "nope" }), quota.ReasonMeter, "meter"},
		{"get: scope unset", get(func(m *pb.GetLimitRequest) { m.Scope = pb.Scope_SCOPE_UNSPECIFIED }), quota.ReasonScope, "scope"},
		{"get: bad scope id", get(func(m *pb.GetLimitRequest) { m.ScopeId = "" }), quota.ReasonScopeID, "scope_id"},
		{"delete: unknown product", del(func(m *pb.DeleteLimitRequest) { m.Product = "nope" }), quota.ReasonProduct, "product"},
		{"delete: scope not the line's", del(func(m *pb.DeleteLimitRequest) { m.Scope = pb.Scope_SCOPE_ORGANIZATION }), quota.ReasonScope, "scope"},
		{"delete: bad scope id", del(func(m *pb.DeleteLimitRequest) { m.ScopeId = "a b" }), quota.ReasonScopeID, "scope_id"},
		{"usage: unknown product", use(func(m *pb.UsageRequest) { m.Product = "nope" }), quota.ReasonProduct, "product"},
		{"usage: scope unset", use(func(m *pb.UsageRequest) { m.Scope = pb.Scope_SCOPE_UNSPECIFIED }), quota.ReasonScope, "scope"},
		{"usage: bad scope id", use(func(m *pb.UsageRequest) { m.ScopeId = "" }), quota.ReasonScopeID, "scope_id"},
		{"usage: at not a timestamp", use(func(m *pb.UsageRequest) { m.At = badTime }), quotablock.ReasonTimestamp, "at"},
	}
	for _, c := range cases {
		if err := refused(c.name, c.do(), connect.CodeInvalidArgument, c.reason, c.field); err != nil {
			return err
		}
	}
	l, err := k.getLimit(ctx, sid, MeterClosed)
	if err != nil {
		return err
	}
	return eq("limit found after the refused sets", l.GetFound(), false)
}

// rulesCase: the host's rules are asked first, for every call, and a refusal does nothing.
func rulesCase(ctx context.Context, k *Kit) error {
	denied := func(what string, err error) error {
		return refused(what, err, connect.CodePermissionDenied, quotablock.ReasonRule, "")
	}
	rid := k.scopeIDWith(RefusedPrefix, "all")
	_, err := k.call(ctx, admitReq(rid, MeterClosed, 1))
	if err := denied("admit in a refused scope", err); err != nil {
		return err
	}
	_, err = k.Client.SetLimit(ctx, connect.NewRequest(&pb.SetLimitRequest{Product: Product, Scope: pb.Scope_SCOPE_CUSTOMER, ScopeId: rid, Meter: MeterClosed, Ceiling: 1}))
	if err := denied("set limit in a refused scope", err); err != nil {
		return err
	}
	_, err = k.Client.GetLimit(ctx, connect.NewRequest(&pb.GetLimitRequest{Product: Product, Scope: pb.Scope_SCOPE_CUSTOMER, ScopeId: rid, Meter: MeterClosed}))
	if err := denied("get limit in a refused scope", err); err != nil {
		return err
	}
	_, err = k.Client.DeleteLimit(ctx, connect.NewRequest(&pb.DeleteLimitRequest{Product: Product, Scope: pb.Scope_SCOPE_CUSTOMER, ScopeId: rid, Meter: MeterClosed}))
	if err := denied("delete limit in a refused scope", err); err != nil {
		return err
	}
	_, err = k.usage(ctx, rid, pb.Scope_SCOPE_CUSTOMER, nil)
	if err := denied("usage in a refused scope", err); err != nil {
		return err
	}
	// The rules come before the Plan: a caller that may not ask learns nothing of the Plans.
	m := admitReq(rid, MeterClosed, 1)
	m.Product = "nope"
	_, err = k.call(ctx, m)
	if err := denied("admit of an unknown product in a refused scope", err); err != nil {
		return err
	}

	// The product's request path and its admin path are told apart by the operation.
	ro := k.scopeIDWith(ReadOnlyPrefix, "split")
	r, err := k.admit(ctx, ro, MeterClosed, 1)
	if err != nil {
		return fmt.Errorf("admit where the rules allow it: %w", err)
	}
	if err := eq("outcome", r.GetOutcome(), pb.Outcome_OUTCOME_ADMITTED); err != nil {
		return err
	}
	_, err = k.Client.SetLimit(ctx, connect.NewRequest(&pb.SetLimitRequest{Product: Product, Scope: pb.Scope_SCOPE_CUSTOMER, ScopeId: ro, Meter: MeterClosed, Ceiling: 1}))
	if err := denied("set limit where only the request path is allowed", err); err != nil {
		return err
	}
	_, err = k.Client.DeleteLimit(ctx, connect.NewRequest(&pb.DeleteLimitRequest{Product: Product, Scope: pb.Scope_SCOPE_CUSTOMER, ScopeId: ro, Meter: MeterClosed}))
	if err := denied("delete limit where only the request path is allowed", err); err != nil {
		return err
	}
	l, err := k.getLimit(ctx, ro, MeterClosed)
	if err != nil {
		return fmt.Errorf("get limit where the rules allow it: %w", err)
	}
	if err := eq("limit found after a refused set", l.GetFound(), false); err != nil {
		return err
	}
	row, err := k.used(ctx, ro, MeterClosed)
	if err != nil {
		return fmt.Errorf("usage where the rules allow it: %w", err)
	}
	return eq("used", row.GetUsed(), int64(1))
}

// authorizationCase: the authorization is opaque to the block and reaches the rules.
func authorizationCase(ctx context.Context, k *Kit) error {
	sid := k.scopeIDWith(NeedAuthPrefix, "auth")
	for _, bad := range [][]byte{nil, []byte("wrong")} {
		m := admitReq(sid, MeterClosed, 1)
		m.Authorization = bad
		_, err := k.call(ctx, m)
		if err := refused(fmt.Sprintf("admit with authorization %q", bad), err, connect.CodePermissionDenied, quotablock.ReasonRule, ""); err != nil {
			return err
		}
	}
	m := admitReq(sid, MeterClosed, 1)
	m.Authorization = []byte(Token)
	r, err := k.call(ctx, m)
	if err != nil {
		return fmt.Errorf("admit with the token: %w", err)
	}
	if err := check(eq("outcome", r.GetOutcome(), pb.Outcome_OUTCOME_ADMITTED), eq("total", r.GetTotal(), int64(1))); err != nil {
		return err
	}
	_, err = k.Client.SetLimit(ctx, connect.NewRequest(&pb.SetLimitRequest{Product: Product, Scope: pb.Scope_SCOPE_CUSTOMER, ScopeId: sid, Meter: MeterClosed, Ceiling: 9, Authorization: []byte(Token)}))
	if err != nil {
		return fmt.Errorf("set limit with the token: %w", err)
	}
	_, err = k.Client.GetLimit(ctx, connect.NewRequest(&pb.GetLimitRequest{Product: Product, Scope: pb.Scope_SCOPE_CUSTOMER, ScopeId: sid, Meter: MeterClosed}))
	if err := refused("get limit without the token", err, connect.CodePermissionDenied, quotablock.ReasonRule, ""); err != nil {
		return err
	}
	_, err = k.Client.Usage(ctx, connect.NewRequest(&pb.UsageRequest{Product: Product, Scope: pb.Scope_SCOPE_CUSTOMER, ScopeId: sid, Authorization: []byte(Token)}))
	if err != nil {
		return fmt.Errorf("usage with the token: %w", err)
	}
	return nil
}

// failClosedCase: a store that does not answer is unavailable (503) on a closed line, never exhausted, and counts nothing.
func failClosedCase(ctx context.Context, k *Kit) error {
	sid := k.ScopeID("closed")
	k.Outage(true)
	r, err := k.admit(ctx, sid, MeterClosed, 1)
	if err != nil {
		return err
	}
	if err := check(
		eq("outcome", r.GetOutcome(), pb.Outcome_OUTCOME_UNAVAILABLE), eq("http_status", r.GetHttpStatus(), int32(503)), eq("flagged", r.GetFlagged(), false),
		eq("replayed", r.GetReplayed(), false), eq("total", r.GetTotal(), int64(0)), eq("remaining", r.GetRemaining(), int64(0)),
		eq("period set", r.GetPeriod() != "" && r.GetKey() != "" && r.GetResetsAt() != nil, true),
	); err != nil {
		return fmt.Errorf("a closed line with the store down: %w", err)
	}
	k.Outage(false)
	if r, err = k.admit(ctx, sid, MeterClosed, 1); err != nil {
		return err
	}
	return check(eq("outcome", r.GetOutcome(), pb.Outcome_OUTCOME_ADMITTED), eq("total", r.GetTotal(), int64(1)))
}

// failOpenCase: a store that does not answer admits and flags on an open line, and the unit is not counted, now or later.
func failOpenCase(ctx context.Context, k *Kit) error {
	sid := k.ScopeID("open")
	k.Outage(true)
	r, err := k.admit(ctx, sid, MeterOpen, 1)
	if err != nil {
		return err
	}
	if err := check(
		eq("outcome", r.GetOutcome(), pb.Outcome_OUTCOME_ADMITTED), eq("flagged", r.GetFlagged(), true), eq("replayed", r.GetReplayed(), false),
		eq("http_status", r.GetHttpStatus(), int32(200)), eq("total", r.GetTotal(), int64(0)), eq("remaining", r.GetRemaining(), int64(0)),
	); err != nil {
		return fmt.Errorf("an open line with the store down: %w", err)
	}
	k.Outage(false)
	row, err := k.used(ctx, sid, MeterOpen)
	if err != nil {
		return err
	}
	if err := eq("used after a flagged admit", row.GetUsed(), int64(0)); err != nil {
		return fmt.Errorf("a flagged unit is not counted later: %w", err)
	}
	if r, err = k.admit(ctx, sid, MeterOpen, 1); err != nil {
		return err
	}
	return check(eq("outcome", r.GetOutcome(), pb.Outcome_OUTCOME_ADMITTED), eq("flagged", r.GetFlagged(), false), eq("total", r.GetTotal(), int64(1)))
}

// limitCallsDownCase: the limit calls and Usage have no fail mode: a store that does not answer is unavailable to the caller.
func limitCallsDownCase(ctx context.Context, k *Kit) error {
	sid := k.ScopeID("calls-down")
	k.Outage(true)
	unavailable := func(what string, err error) error {
		return refused(what, err, connect.CodeUnavailable, quotablock.ReasonStore, "")
	}
	_, err := k.Client.SetLimit(ctx, connect.NewRequest(&pb.SetLimitRequest{Product: Product, Scope: pb.Scope_SCOPE_CUSTOMER, ScopeId: sid, Meter: MeterClosed, Ceiling: 1}))
	if err := unavailable("set limit with the store down", err); err != nil {
		return err
	}
	_, err = k.Client.GetLimit(ctx, connect.NewRequest(&pb.GetLimitRequest{Product: Product, Scope: pb.Scope_SCOPE_CUSTOMER, ScopeId: sid, Meter: MeterClosed}))
	if err := unavailable("get limit with the store down", err); err != nil {
		return err
	}
	_, err = k.Client.DeleteLimit(ctx, connect.NewRequest(&pb.DeleteLimitRequest{Product: Product, Scope: pb.Scope_SCOPE_CUSTOMER, ScopeId: sid, Meter: MeterClosed}))
	if err := unavailable("delete limit with the store down", err); err != nil {
		return err
	}
	_, err = k.Client.Usage(ctx, connect.NewRequest(&pb.UsageRequest{Product: Product, Scope: pb.Scope_SCOPE_CUSTOMER, ScopeId: sid}))
	if err := unavailable("usage with the store down", err); err != nil {
		return err
	}
	k.Outage(false)
	l, err := k.getLimit(ctx, sid, MeterClosed)
	if err != nil {
		return err
	}
	return eq("limit found after a set that failed", l.GetFound(), false)
}
