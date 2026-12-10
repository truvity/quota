package quotablock

import (
	"context"
	"errors"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/truvity/atoom/common/refusal"

	"github.com/truvity/quota"
	quotav1alpha1 "github.com/truvity/quota/gen/quota/v1alpha1"
)

// The reasons of the block's own refusals, beside the reasons of quota.InvalidError (quota.ReasonProduct and the others): a closed list
// (docs/quota-block.md, "Refusals").
const (
	ReasonTimestamp = "timestamp" // valid_from or at is not a valid timestamp
	ReasonRule      = "rule"      // the host's rules refused the call
	ReasonStore     = "store"     // the store did not answer a limit call or Usage
	ReasonCanceled  = "canceled"  // the caller went away
	ReasonDeadline  = "deadline"  // the caller's deadline passed
	ReasonInternal  = "internal"  // a fault of the block or of its store adapter
)

// Admit implements the contract's Admit: quota.Quota.Admit, and the decision as a message. A refusal at the ceiling and a store that
// does not answer are decisions; the error is for a call that cannot be decided.
func (b *Block) Admit(ctx context.Context, req *connect.Request[quotav1alpha1.AdmitRequest]) (*connect.Response[quotav1alpha1.AdmitResponse], error) {
	m := req.Msg
	scope, err := scopeOf(m.GetScope())
	if err != nil {
		return nil, err
	}
	if err := b.decide(ctx, Request{Op: OpAdmit, Product: m.GetProduct(), Scope: scope, ScopeID: m.GetScopeId(), Meter: m.GetMeter(), Authorization: m.GetAuthorization()}); err != nil {
		return nil, err
	}
	d, err := b.q.Admit(ctx, quota.AdmitRequest{Product: m.GetProduct(), Scope: scope, ScopeID: m.GetScopeId(), Meter: m.GetMeter(), Amount: m.GetAmount(), ID: m.GetId()})
	if err != nil {
		return nil, fail(err, false)
	}
	return connect.NewResponse(&quotav1alpha1.AdmitResponse{
		Outcome: outcomeOf(d.Outcome), Flagged: d.Flagged, Replayed: d.Replayed,
		Key: d.Key, Period: d.Period, ResetsAt: timestamppb.New(d.ResetsAt),
		Ceiling: d.Ceiling, LimitSource: sourceOf(d.LimitSource), Total: d.Total, Remaining: d.Remaining,
		HttpStatus: int32(d.HTTPStatus()), //nolint:gosec // 200, 402 or 503
	}), nil
}

// SetLimit implements the contract's SetLimit: quota.Quota.SetLimit.
func (b *Block) SetLimit(ctx context.Context, req *connect.Request[quotav1alpha1.SetLimitRequest]) (*connect.Response[quotav1alpha1.SetLimitResponse], error) {
	m := req.Msg
	scope, err := scopeOf(m.GetScope())
	if err != nil {
		return nil, err
	}
	validFrom, err := timeOf(m.GetValidFrom(), "valid_from")
	if err != nil {
		return nil, err
	}
	if err := b.decide(ctx, Request{Op: OpSetLimit, Product: m.GetProduct(), Scope: scope, ScopeID: m.GetScopeId(), Meter: m.GetMeter(), Authorization: m.GetAuthorization()}); err != nil {
		return nil, err
	}
	err = b.q.SetLimit(ctx, quota.SetLimitRequest{Product: m.GetProduct(), Scope: scope, ScopeID: m.GetScopeId(), Meter: m.GetMeter(), Ceiling: m.GetCeiling(), ValidFrom: validFrom})
	if err != nil {
		return nil, fail(err, true)
	}
	return connect.NewResponse(&quotav1alpha1.SetLimitResponse{}), nil
}

// GetLimit implements the contract's GetLimit: quota.Quota.GetLimit.
func (b *Block) GetLimit(ctx context.Context, req *connect.Request[quotav1alpha1.GetLimitRequest]) (*connect.Response[quotav1alpha1.GetLimitResponse], error) {
	m := req.Msg
	scope, err := scopeOf(m.GetScope())
	if err != nil {
		return nil, err
	}
	if err := b.decide(ctx, Request{Op: OpGetLimit, Product: m.GetProduct(), Scope: scope, ScopeID: m.GetScopeId(), Meter: m.GetMeter(), Authorization: m.GetAuthorization()}); err != nil {
		return nil, err
	}
	l, found, err := b.q.GetLimit(ctx, quota.LimitRequest{Product: m.GetProduct(), Scope: scope, ScopeID: m.GetScopeId(), Meter: m.GetMeter()})
	if err != nil {
		return nil, fail(err, true)
	}
	if !found {
		return connect.NewResponse(&quotav1alpha1.GetLimitResponse{}), nil
	}
	res := &quotav1alpha1.GetLimitResponse{Found: true, Ceiling: l.Ceiling, UpdatedAt: timestamppb.New(l.UpdatedAt)}
	if !l.ValidFrom.IsZero() {
		res.ValidFrom = timestamppb.New(l.ValidFrom)
	}
	return connect.NewResponse(res), nil
}

// DeleteLimit implements the contract's DeleteLimit: quota.Quota.DeleteLimit.
func (b *Block) DeleteLimit(ctx context.Context, req *connect.Request[quotav1alpha1.DeleteLimitRequest]) (*connect.Response[quotav1alpha1.DeleteLimitResponse], error) {
	m := req.Msg
	scope, err := scopeOf(m.GetScope())
	if err != nil {
		return nil, err
	}
	if err := b.decide(ctx, Request{Op: OpDeleteLimit, Product: m.GetProduct(), Scope: scope, ScopeID: m.GetScopeId(), Meter: m.GetMeter(), Authorization: m.GetAuthorization()}); err != nil {
		return nil, err
	}
	if err := b.q.DeleteLimit(ctx, quota.LimitRequest{Product: m.GetProduct(), Scope: scope, ScopeID: m.GetScopeId(), Meter: m.GetMeter()}); err != nil {
		return nil, fail(err, true)
	}
	return connect.NewResponse(&quotav1alpha1.DeleteLimitResponse{}), nil
}

// Usage implements the contract's Usage: quota.Quota.Usage.
func (b *Block) Usage(ctx context.Context, req *connect.Request[quotav1alpha1.UsageRequest]) (*connect.Response[quotav1alpha1.UsageResponse], error) {
	m := req.Msg
	scope, err := scopeOf(m.GetScope())
	if err != nil {
		return nil, err
	}
	at, err := timeOf(m.GetAt(), "at")
	if err != nil {
		return nil, err
	}
	if err := b.decide(ctx, Request{Op: OpUsage, Product: m.GetProduct(), Scope: scope, ScopeID: m.GetScopeId(), Authorization: m.GetAuthorization()}); err != nil {
		return nil, err
	}
	rows, err := b.q.Usage(ctx, quota.UsageRequest{Product: m.GetProduct(), Scope: scope, ScopeID: m.GetScopeId(), At: at})
	if err != nil {
		return nil, fail(err, true)
	}
	res := &quotav1alpha1.UsageResponse{Meters: make([]*quotav1alpha1.MeterUsage, 0, len(rows))}
	for _, r := range rows {
		res.Meters = append(res.Meters, &quotav1alpha1.MeterUsage{
			Meter: r.Meter, Period: r.Period, Used: r.Used, Ceiling: r.Ceiling, LimitSource: sourceOf(r.LimitSource),
			ResetsAt: timestamppb.New(r.ResetsAt), Approximate: r.Approximate,
		})
	}
	return connect.NewResponse(res), nil
}

// decide asks the host's rules. An error of the rules that is a Connect error goes to the caller as it is; any other is rule.
func (b *Block) decide(ctx context.Context, r Request) error {
	err := b.rules.Decide(ctx, r)
	if err == nil {
		return nil
	}
	var cerr *connect.Error
	if errors.As(err, &cerr) {
		return cerr
	}
	return refusal.New(connect.CodePermissionDenied, ReasonRule, "")
}

// scopeOf maps the contract's scope to quota's; a scope that is unset or unknown is refused, reason scope.
func scopeOf(s quotav1alpha1.Scope) (quota.Scope, error) {
	switch s {
	case quotav1alpha1.Scope_SCOPE_CUSTOMER:
		return quota.ScopeCustomer, nil
	case quotav1alpha1.Scope_SCOPE_ORGANIZATION:
		return quota.ScopeOrganization, nil
	}
	return "", refusal.New(connect.CodeInvalidArgument, quota.ReasonScope, "scope")
}

// timeOf maps an optional timestamp: unset is the zero time. One that is not a valid timestamp is refused, reason timestamp.
func timeOf(ts *timestamppb.Timestamp, field string) (time.Time, error) {
	if ts == nil {
		return time.Time{}, nil
	}
	if err := ts.CheckValid(); err != nil {
		return time.Time{}, refusal.New(connect.CodeInvalidArgument, ReasonTimestamp, field)
	}
	return ts.AsTime(), nil
}

func outcomeOf(o quota.Outcome) quotav1alpha1.Outcome {
	switch o {
	case quota.OutcomeAdmitted:
		return quotav1alpha1.Outcome_OUTCOME_ADMITTED
	case quota.OutcomeExhausted:
		return quotav1alpha1.Outcome_OUTCOME_EXHAUSTED
	case quota.OutcomeUnavailable:
		return quotav1alpha1.Outcome_OUTCOME_UNAVAILABLE
	}
	return quotav1alpha1.Outcome_OUTCOME_UNSPECIFIED
}

func sourceOf(s quota.LimitSource) quotav1alpha1.LimitSource {
	switch s {
	case quota.LimitCustomer:
		return quotav1alpha1.LimitSource_LIMIT_SOURCE_CUSTOMER
	case quota.LimitDefault:
		return quotav1alpha1.LimitSource_LIMIT_SOURCE_DEFAULT
	}
	return quotav1alpha1.LimitSource_LIMIT_SOURCE_UNSPECIFIED
}

// fail turns an error of package quota into the refusal the contract names. A fault of the request (quota.InvalidError) is
// invalid_argument with its reason and field. A cancelled or expired context is the caller's. For the limit calls and Usage, which have
// no fail mode, any other error is the store not answering: unavailable, reason store. Anything else, and an ErrInvalid that is not an
// InvalidError (a contract break of the Counter), is internal.
func fail(err error, storeCall bool) error {
	switch {
	case errors.Is(err, context.Canceled):
		return refusal.New(connect.CodeCanceled, ReasonCanceled, "")
	case errors.Is(err, context.DeadlineExceeded):
		return refusal.New(connect.CodeDeadlineExceeded, ReasonDeadline, "")
	}
	if reason, field, ok := quota.InvalidReason(err); ok {
		return refusal.New(connect.CodeInvalidArgument, reason, field)
	}
	if storeCall && !errors.Is(err, quota.ErrInvalid) {
		return refusal.New(connect.CodeUnavailable, ReasonStore, "")
	}
	return refusal.New(connect.CodeInternal, ReasonInternal, "")
}
