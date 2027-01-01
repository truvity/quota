package quota

import (
	"context"
	"fmt"
	"sort"
	"time"
)

// UsageRequest asks for the current quotas of one customer or organization, for a product's admin panel.
type UsageRequest struct {
	Product string
	// Scope selects the meters: those of the Plan whose line has this scope.
	Scope   Scope
	ScopeID string
	// At picks the period of each meter: the one the time falls in. The zero time means now, by the clock. A period older than the
	// counters' margin reads as 0 used, because its counters have expired.
	At time.Time
}

// MeterUsage is the standing of one meter for one customer in one period.
type MeterUsage struct {
	Meter string
	// Period is the period key, as in the counter's key: "2026-12" or "2026-12-10".
	Period string
	// Used is the counter's value, 0 if the customer has no counter in the period. It may be above Ceiling: a ceiling that was lowered
	// below what was used stays below it until the period ends.
	Used int64
	// Ceiling is the customer's stored limit if one is in force, else the default ceiling of the Plan's line.
	Ceiling int64
	// LimitSource says which: LimitCustomer or LimitDefault.
	LimitSource LimitSource
	// ResetsAt is the instant the period ends, and the counter starts again from 0.
	ResetsAt time.Time
	// Approximate is always true. A counter is approximate and for admission only: a unit wasted by a failed action is in it, and a unit
	// admitted while the store was down on a fail-open line is not. What was used, and so what is billed, is audit's usage log
	// (docs/decisions/0002, 0006).
	Approximate bool
}

// Usage returns the standing of every meter of the product's Plan that has the request's scope, ordered by meter name: the counter's
// value, the ceiling in force and where it came from, and when the period ends. It is for a product's admin panel.
//
// It makes point reads only: one read of the counter and one of the limit for each meter, never a scan or a query, because the role
// of a product over its counters is point reads and writes (docs/decisions/0004), and its Limits is asked for one limit. It reads the
// stores, not the limit cache, so that the panel shows what they hold. A customer with no counters has Used 0 for each meter; a Plan with no meter of
// the scope gives an empty list. Nothing is written.
//
// An error is a malformed request, or the store's own failure, with no fail mode: a panel shows an error and does not guess.
func (q *Quota) Usage(ctx context.Context, r UsageRequest) ([]MeterUsage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	plan, ok := q.plans[r.Product]
	if !ok {
		return nil, invalid(ReasonProduct, "product", "no plan for product %q", r.Product)
	}
	if r.Scope != ScopeCustomer && r.Scope != ScopeOrganization {
		return nil, invalid(ReasonScope, "scope", "scope %q must be customer or organization", string(r.Scope))
	}
	if !validPart(r.ScopeID) {
		return nil, invalid(ReasonScopeID, "scope_id", "scope id is empty, too long or has a space, a slash or a non-ASCII byte")
	}
	at := r.At
	if at.IsZero() {
		at = q.now()
	}

	var out []MeterUsage
	for _, line := range plan.Lines {
		if line.Scope != r.Scope {
			continue
		}
		period := line.Period.Key(at)
		ckey := Key(r.Product, r.ScopeID, line.Meter, period)
		lkey := LimitKey(r.Product, r.Scope, r.ScopeID, line.Meter)
		if len(ckey) > maxKeyBytes || len(lkey) > maxKeyBytes {
			return nil, invalid(ReasonKey, "scope_id", "the key of meter %q is longer than %d bytes", line.Meter, maxKeyBytes)
		}
		ceiling, src, err := q.ceilingFor(ctx, line, LimitRequest{Product: r.Product, Scope: r.Scope, ScopeID: r.ScopeID, Meter: line.Meter}, lkey, false)
		if err != nil {
			return nil, q.usageErr(ctx, r.Product, line.Meter, err)
		}
		used, _, err := q.counter.Get(ctx, ckey)
		if err != nil {
			return nil, q.usageErr(ctx, r.Product, line.Meter, err)
		}
		out = append(out, MeterUsage{
			Meter: line.Meter, Period: period, Used: used, Ceiling: ceiling, LimitSource: src,
			ResetsAt: line.Period.End(at), Approximate: true,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Meter < out[j].Meter })
	return out, nil
}

func (q *Quota) usageErr(ctx context.Context, product, meter string, err error) error {
	q.observeFailure(ctx, CallUsage, product, meter, err)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return fmt.Errorf("quota: usage of meter %q: %w", meter, err)
}
