package quota

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// DefaultMargin is how long past the end of its period a counter lives: the time a late retry of the period's last operations may
// arrive, and a reader may look at the counter after the period. The store's time to live removes the counter after that.
const DefaultMargin = 7 * 24 * time.Hour

// DefaultIDMaxAge is how far behind the clock the time of an operation id may be by default, and so how long after its first attempt
// a retry may still replay: the counter keeps only its last few idempotency keys (atoom's store port: 16 on DynamoDB, 128 in memory),
// so an old retry would find its key evicted and count again. An hour is a queue worker's retry; on a busy counter a retry later than
// the last N requests on it may count twice, which is accepted (docs/decisions/0004). WithIDMaxAge changes it, up to the margin.
const DefaultIDMaxAge = time.Hour

const (
	maxKeyBytes = 512 // the longest key of atoom's store port
	maxIDBytes  = 128 // of a scope id
)

// validPart is true for an identifier that may be a part of a store key: opaque, printable ASCII, no space and no slash.
func validPart(s string) bool {
	if s == "" || len(s) > maxIDBytes {
		return false
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; c <= ' ' || c >= 0x7f || c == '/' {
			return false
		}
	}
	return true
}

// AdmitRequest is one attempt of one operation.
type AdmitRequest struct {
	// Product is the product whose Plan holds the meter.
	Product string
	// Scope is the scope of the meter's line; Admit refuses a request whose scope is not the line's, so a caller cannot count one
	// meter once by customer and once by organization.
	Scope Scope
	// ScopeID is the customer id or the organization id, as audit's usage events carry it: opaque, never personal data.
	ScopeID string
	// Meter is a meter of the Plan.
	Meter string
	// Amount is the units of this attempt, at least 1.
	Amount int64
	// ID names the operation, and is the idempotency key: the id of the operation's usage message, a canonical lower-case UUIDv7 that
	// the caller makes once, when the operation first arrives, and keeps for every retry. A retry of the same operation carries the
	// same ID and is counted once, in the period of the time the ID holds, wherever the clock is then. Admit refuses an ID that is not
	// a canonical lower-case UUIDv7, one whose time is more than IDSkew ahead of the clock, and one whose time is more than the maximum age
	// (WithIDMaxAge) behind it. A retry inside the maximum age gets the original decision back while its ID is still among the counter's last keys (docs/decisions/0002).
	ID string
}

// Outcome is what Admit decided.
type Outcome string

const (
	// OutcomeAdmitted means the action may run. Its amount is counted, or it was counted by an earlier attempt of the same ID (Replayed),
	// or the store did not answer and the line fails open (Flagged).
	OutcomeAdmitted Outcome = "admitted"
	// OutcomeExhausted means the ceiling would be passed. Nothing was counted and nothing is to be metered.
	OutcomeExhausted Outcome = "exhausted"
	// OutcomeUnavailable means the store did not answer and the line fails closed. It is not a statement about the ceiling.
	OutcomeUnavailable Outcome = "unavailable"
)

// Decision is the answer of Admit.
type Decision struct {
	Outcome Outcome
	// Flagged is true when the action was admitted without the store's answer, because the line fails open and the store was
	// unavailable. The caller records the flag (a log line, a metric, a field of the usage message). The amount is not added to the
	// counter, now or later: counters are approximate and for admission only, and what was used is in audit's usage log.
	Flagged bool
	// Replayed is true when an earlier attempt with the same ID had been admitted, so that this one counted nothing.
	Replayed bool
	// Key, Period and ResetsAt name the counter and when its period ends.
	Key      string
	Period   string
	ResetsAt time.Time
	// Ceiling is the ceiling in force: the customer's stored limit if one is in force, else the line's default ceiling, and
	// LimitSource says which. Both are zero when the limit could not be read (an unavailable or flagged decision for that reason).
	// Total is the counter after this attempt and Remaining the units left under the ceiling. Both are 0
	// when the counter did not answer with a number: for an unavailable or flagged decision, and for an exhausted one, because the
	// store's refusal does not carry the counter.
	Ceiling     int64
	LimitSource LimitSource
	Total       int64
	Remaining   int64
}

// Allowed reports whether the action may run.
func (d Decision) Allowed() bool { return d.Outcome == OutcomeAdmitted }

// HTTPStatus is the status a product answers with: 200 for an admitted action, 402 for a refusal because the ceiling is reached, and
// 503 for a refusal because the counter store did not answer. An exhausted answer is never given for an outage.
func (d Decision) HTTPStatus() int {
	switch d.Outcome {
	case OutcomeAdmitted:
		return http.StatusOK
	case OutcomeExhausted:
		return http.StatusPaymentRequired
	default:
		return http.StatusServiceUnavailable
	}
}

// Quota admits actions against the Plans it holds, with the counters of one Counter and the customers' limits of one Limits.
type Quota struct {
	counter Counter
	limits  Limits
	plans   map[string]*Plan
	now     func() time.Time
	margin  time.Duration
	skew    time.Duration
	maxAge  time.Duration // 0 until New: the margin

	cacheTTL time.Duration // 0: no limit cache
	cache    *limitCache

	observer func(context.Context, Event) // nil: none (WithObserver)
}

// Option changes a Quota at New.
type Option func(*Quota)

// WithClock sets the clock that Admit holds the time of an operation id against (IDSkew). The default is time.Now. The clock does not
// pick the period: the time inside the id does.
func WithClock(now func() time.Time) Option { return func(q *Quota) { q.now = now } }

// WithIDSkew sets how far ahead of the clock the time of an operation id may be (IDSkew). It must be above zero.
func WithIDSkew(d time.Duration) Option { return func(q *Quota) { q.skew = d } }

// WithIDMaxAge sets how far behind the clock the time of an operation id may be, and so how long after its first attempt a retry still
// gets the original decision back. It must be above zero and at most the margin (WithMargin), because the counter that remembers the
// id lives until the end of the id's period plus the margin. The default is DefaultIDMaxAge (1 hour), or the margin if that is lower.
// A retry replays only while its id is also among the counter's last keys (atoom keeps 16 by default on DynamoDB, 128 in memory): a
// retry whose key has been evicted counts again, which is accepted because counters are approximate (docs/decisions/0002).
func WithIDMaxAge(d time.Duration) Option { return func(q *Quota) { q.maxAge = d } }

// WithMargin sets how long past its period a counter lives (DefaultMargin).
func WithMargin(d time.Duration) Option { return func(q *Quota) { q.margin = d } }

// WithLimitCache keeps the limits Admit reads in process memory for ttl, absent ones too, so that a hot meter costs one store read
// fewer. The default is off, which reads the limit on every Admit. A limit set or deleted through this Quota is forgotten at once; one
// changed by another process reaches this one within ttl, so a ceiling lowered elsewhere is enforced here ttl late at most. Usage and
// GetLimit never read the cache. ttl is a short span, seconds; zero means off, and a negative ttl is refused by New.
func WithLimitCache(ttl time.Duration) Option { return func(q *Quota) { q.cacheTTL = ttl } }

// New returns a Quota over counter and limits for plans, one for each product. It validates every plan. The counters and the customers'
// limits are two stores, and both are given: limits is the product's own data (docs/decisions/0006, amended 2026-12-11), and there is no
// default that would put it into the counter store unasked. A product that wants both in one store passes ItemLimits(store).
func New(counter Counter, limits Limits, plans []*Plan, opts ...Option) (*Quota, error) {
	if counter == nil {
		return nil, fmt.Errorf("%w: no counter", ErrInvalid)
	}
	if limits == nil {
		return nil, fmt.Errorf("%w: no limits", ErrInvalid)
	}
	q := &Quota{counter: counter, limits: limits, plans: map[string]*Plan{}, now: time.Now, margin: DefaultMargin, skew: IDSkew}
	for _, p := range plans {
		if p == nil {
			return nil, fmt.Errorf("%w: nil plan", ErrInvalid)
		}
		if err := p.Validate(); err != nil {
			return nil, err
		}
		if _, dup := q.plans[p.Product]; dup {
			return nil, fmt.Errorf("%w: two plans for product %q", ErrInvalid, p.Product)
		}
		q.plans[p.Product] = p
	}
	for _, o := range opts {
		o(q)
	}
	if q.margin < 0 {
		return nil, fmt.Errorf("%w: negative margin", ErrInvalid)
	}
	if q.skew <= 0 {
		return nil, fmt.Errorf("%w: the id skew must be above zero", ErrInvalid)
	}
	if q.cacheTTL < 0 {
		return nil, fmt.Errorf("%w: negative limit cache ttl", ErrInvalid)
	}
	if q.cacheTTL > 0 {
		q.cache = &limitCache{m: map[string]limitEntry{}}
	}
	if q.maxAge == 0 {
		q.maxAge = min(DefaultIDMaxAge, q.margin)
	}
	if q.maxAge <= 0 || q.maxAge > q.margin {
		return nil, fmt.Errorf("%w: the id max age %s must be above zero and at most the margin %s: the counter that remembers an id lives only until the end of its period plus the margin, so a retry older than that could not be replayed", ErrInvalid, q.maxAge, q.margin)
	}
	return q, nil
}

// Key is the counter key of a meter in a period: product/scope-id/meter/period (docs/decisions/0004).
func Key(product, scopeID, meter, period string) string {
	return strings.Join([]string{product, scopeID, meter, period}, "/")
}

// Admit consumes on attempt: it adds r.Amount to the counter of r in one atomic write that refuses at the ceiling, with r.ID as the
// idempotency key. There is no reservation and no refund (docs/decisions/0002).
//
// The ceiling is the customer's stored limit for the meter if there is one in force (SetLimit), else the line's default ceiling; a
// default of 0 with no limit admits nothing (docs/decisions/0006). It costs one point read of the limit from Limits, through the
// cache of WithLimitCache if there is one, and then the add on the Counter.
//
// The period of the counter is the one the time inside r.ID falls in, and not the one of the clock, so that a retry just after the
// end of a period counts once, in the period of its first attempt.
//
// A refusal is a Decision, and the error is nil. The error is for a call that cannot be decided: a request that is malformed, names a
// product or meter the Plans do not hold or a scope other than the line's, carries an ID that is not a canonical lower-case UUIDv7
// or whose time is more than the skew ahead of the clock or more than the maximum age behind it, or a cancelled context. None of them is a store failure, and no fail mode
// applies.
//
// When the store does not answer, on the read of the limit or on the add, the line's fail mode decides: closed gives
// OutcomeUnavailable, open gives OutcomeAdmitted with Flagged set. A stored limit that cannot be read is the same as a store that does
// not answer.
func (q *Quota) Admit(ctx context.Context, r AdmitRequest) (Decision, error) {
	if err := ctx.Err(); err != nil {
		return Decision{}, err
	}
	line, err := q.line(r.Product, r.Scope, r.ScopeID, r.Meter)
	if err != nil {
		return Decision{}, err
	}
	if r.Amount < 1 || r.Amount > MaxCeiling {
		return Decision{}, invalid(ReasonAmount, "amount", "amount %d must be between 1 and %d", r.Amount, int64(MaxCeiling))
	}

	at, ok := idTime(r.ID)
	if !ok {
		return Decision{}, invalid(ReasonID, "id", "id is not a canonical lower-case UUIDv7")
	}
	switch now := q.now(); {
	case at.Sub(now) > q.skew:
		return Decision{}, invalid(ReasonIDTime, "id", "the time of the id is %s ahead of the clock, the most is %s", at.Sub(now).Round(time.Second), q.skew)
	case now.Sub(at) > q.maxAge:
		return Decision{}, invalid(ReasonIDTime, "id", "the time of the id is %s behind the clock, the most is %s", now.Sub(at).Round(time.Second), q.maxAge)
	}

	period := line.Period.Key(at)
	key := Key(r.Product, r.ScopeID, r.Meter, period)
	if len(key) > maxKeyBytes {
		return Decision{}, invalid(ReasonKey, "scope_id", "counter key is %d bytes, the most is %d", len(key), maxKeyBytes)
	}
	end := line.Period.End(at)
	d := Decision{Key: key, Period: period, ResetsAt: end}

	// One read of the customer's limit (through the cache, if there is one), then the atomic add. A store that does not answer the
	// read is a store that does not answer: the line's fail mode decides, as for the add.
	lkey := LimitKey(r.Product, r.Scope, r.ScopeID, r.Meter)
	if len(lkey) > maxKeyBytes {
		return Decision{}, invalid(ReasonKey, "scope_id", "limit key is %d bytes, the most is %d", len(lkey), maxKeyBytes)
	}
	ceiling, src, err := q.ceilingFor(ctx, line, LimitRequest{Product: r.Product, Scope: r.Scope, ScopeID: r.ScopeID, Meter: r.Meter}, lkey, true)
	if err != nil {
		return q.storeFailed(ctx, r, d, line, err)
	}
	d.Ceiling, d.LimitSource = ceiling, src

	res, err := q.counter.Add(ctx, key, r.Amount, ceiling, end.Add(q.margin), r.ID)
	switch {
	case err == nil:
		d.Outcome = OutcomeAdmitted
		d.Replayed = res.Replayed
		d.Total = res.Total
		d.Remaining = max(ceiling-res.Total, 0)
	case errors.Is(err, ErrCeiling):
		d.Outcome = OutcomeExhausted
	default:
		return q.storeFailed(ctx, r, d, line, err)
	}
	q.observe(ctx, Event{Call: CallAdmit, Product: r.Product, Meter: r.Meter, Outcome: d.Outcome, Replayed: d.Replayed})
	return d, nil
}

// storeFailed turns an error of the store, on the read of the limit or on the add, into the line's fail mode. A contract break is a
// bug of ours or of the adapter and not an outage, and a cancelled context is the caller's.
func (q *Quota) storeFailed(ctx context.Context, r AdmitRequest, d Decision, line Line, err error) (Decision, error) {
	switch {
	case errors.Is(err, ErrInvalid):
		q.observeFailure(ctx, CallAdmit, r.Product, r.Meter, err)
		return Decision{}, err
	case ctx.Err() != nil:
		q.observeFailure(ctx, CallAdmit, r.Product, r.Meter, err)
		return Decision{}, ctx.Err() // the caller has gone; no fail mode speaks for it
	case line.Fail == FailOpen:
		d.Outcome, d.Flagged = OutcomeAdmitted, true
	default:
		d.Outcome = OutcomeUnavailable
	}
	q.observe(ctx, Event{Call: CallAdmit, Product: r.Product, Meter: r.Meter, Outcome: d.Outcome, Flagged: d.Flagged, Err: err})
	return d, nil
}
