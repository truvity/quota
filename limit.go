package quota

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

// LimitSource says where the ceiling of a decision or of a usage row came from.
type LimitSource string

const (
	// LimitCustomer means the ceiling is the customer's stored limit (SetLimit).
	LimitCustomer LimitSource = "customer"
	// LimitDefault means the customer has no limit in force, so the ceiling is the default ceiling of the Plan's line.
	LimitDefault LimitSource = "default"
)

// maxLimitCacheEntries bounds the cache of WithLimitCache. A full cache keeps its entries until they expire and takes no new one.
const maxLimitCacheEntries = 10000

// LimitKey is the store key of a customer's limit: limit/product/scope/scope-id/meter (docs/decisions/0004). It has five parts and a
// counter key has four, and no part holds a slash, so a limit's key is never a counter's.
func LimitKey(product string, scope Scope, scopeID, meter string) string {
	return strings.Join([]string{"limit", product, string(scope), scopeID, meter}, "/")
}

// Limit is a customer's own ceiling for one meter, as the product's Limits holds it. It replaces the default ceiling of the Plan's line
// while it is in force (docs/decisions/0006). It has no expiry: it stays until DeleteLimit or the next SetLimit.
type Limit struct {
	// Ceiling is the most units the counter admits in a period, 0 to MaxCeiling. 0 admits nothing, which is how a product blocks a
	// customer.
	Ceiling int64
	// UpdatedAt is the time of the write, by the clock of the process that wrote it.
	UpdatedAt time.Time
	// ValidFrom is the instant the limit takes effect, by the clock of the process that reads it. Before it the limit counts as
	// absent and the default applies. The zero time means in force at once.
	ValidFrom time.Time
}

// InForce reports whether the limit applies at now.
func (l Limit) InForce(now time.Time) bool { return l.ValidFrom.IsZero() || !now.Before(l.ValidFrom) }

// limitDocument is the stored value of a limit.
type limitDocument struct {
	Ceiling   int64      `json:"ceiling"`
	UpdatedAt time.Time  `json:"updated_at"`
	ValidFrom *time.Time `json:"valid_from,omitempty"`
}

var errCorruptLimit = errors.New("quota: the stored limit is not readable")

func encodeLimit(l Limit) ([]byte, error) {
	d := limitDocument{Ceiling: l.Ceiling, UpdatedAt: l.UpdatedAt.UTC()}
	if !l.ValidFrom.IsZero() {
		v := l.ValidFrom.UTC()
		d.ValidFrom = &v
	}
	return json.Marshal(d)
}

func decodeLimit(b []byte) (Limit, error) {
	var d limitDocument
	if err := json.Unmarshal(b, &d); err != nil {
		return Limit{}, fmt.Errorf("%w: %w", errCorruptLimit, err)
	}
	if d.Ceiling < 0 || d.Ceiling > MaxCeiling {
		return Limit{}, fmt.Errorf("%w: ceiling %d is out of bounds", errCorruptLimit, d.Ceiling)
	}
	l := Limit{Ceiling: d.Ceiling, UpdatedAt: d.UpdatedAt}
	if d.ValidFrom != nil {
		l.ValidFrom = *d.ValidFrom
	}
	return l, nil
}

// LimitRequest names one customer's limit for one meter.
type LimitRequest struct {
	Product string
	Scope   Scope
	ScopeID string
	Meter   string
}

// Limits is where a customer's own limits live, and the product supplies it: the limits are the product's data, in its own database
// next to its other business data, and quota reads and writes them through this interface (docs/decisions/0006, amended 2026-12-11).
// The counters are not here: they are in the Counter. Quota keeps the checks (the Plan holds the meter, the scope is the line's, the
// ceiling is in bounds), so a Limits gets requests that are already well formed, and holds no rule of admission.
//
// Every call is a point read or write of one customer's limit for one meter, by the four parts of LimitRequest. There is no scan and
// no query, and no implementation may need one: Usage reads one limit for each meter of the Plan, and a product that wants a list
// keeps it in its own data. An implementation is safe for concurrent use. Its tests are package limitstest.
//
// An error from any call means the store did not answer, or holds something it cannot read: on the read of Admit the meter's fail mode
// decides, and on the other calls the caller learns it. An error that wraps ErrInvalid is a call that breaks this contract, and no
// fail mode hides it. Memory's sibling MemoryLimits is the in-process Limits for tests, and ItemLimits serves Limits from a store of
// Items, such as atoomstore.Store, for a product that keeps its limits beside its counters.
type Limits interface {
	// GetLimit reads the limit of r, and says whether there is one. It returns a limit whether or not it is in force yet
	// (Limit.InForce). Reading what is not there is (Limit{}, false, nil).
	GetLimit(ctx context.Context, r LimitRequest) (Limit, bool, error)

	// PutLimit stores l as the limit of r, replacing what is there whole: the ceiling, UpdatedAt and ValidFrom. Last write wins. The
	// zero ValidFrom is stored as no ValidFrom, and a time that is set is stored to at least the millisecond.
	PutLimit(ctx context.Context, r LimitRequest, l Limit) error

	// DeleteLimit removes the limit of r. Deleting a limit that is not there is not an error.
	DeleteLimit(ctx context.Context, r LimitRequest) error
}

// ItemLimits returns the Limits that keeps each limit as a small JSON item in items, under LimitKey: the value is {"ceiling",
// "updated_at", optional "valid_from"}, with no expiry (docs/decisions/0004, "Limit items"). It is how a product that wants its
// limits in the same store as its counters has them, with atoomstore.Store as items, and it holds every limit exactly as release v0.1
// did: the same keys and the same values, so limits written then are read now. A stored value that cannot be decoded is an error of
// GetLimit, and so a store that does not answer. ItemLimits(nil) is nil, which New refuses.
//
// With atoom's DynamoDB driver, the role over the table needs DeleteItem for DeleteLimit, beside the counter's actions
// (docs/decisions/0004); a counter store whose limits are elsewhere does not need it.
func ItemLimits(items Items) Limits {
	if items == nil {
		return nil
	}
	return itemLimits{items}
}

type itemLimits struct{ items Items }

func (l itemLimits) GetLimit(ctx context.Context, r LimitRequest) (Limit, bool, error) {
	b, found, err := l.items.GetItem(ctx, LimitKey(r.Product, r.Scope, r.ScopeID, r.Meter))
	if err != nil || !found {
		return Limit{}, false, err
	}
	lim, err := decodeLimit(b)
	if err != nil {
		return Limit{}, false, err
	}
	return lim, true, nil
}

func (l itemLimits) PutLimit(ctx context.Context, r LimitRequest, lim Limit) error {
	b, err := encodeLimit(lim)
	if err != nil {
		return fmt.Errorf("quota: encode the limit: %w", err)
	}
	return l.items.PutItem(ctx, LimitKey(r.Product, r.Scope, r.ScopeID, r.Meter), b)
}

func (l itemLimits) DeleteLimit(ctx context.Context, r LimitRequest) error {
	return l.items.DeleteItem(ctx, LimitKey(r.Product, r.Scope, r.ScopeID, r.Meter))
}

// SetLimitRequest sets the limit of one customer for one meter.
type SetLimitRequest struct {
	Product string
	// Scope must be the scope of the meter's line in the product's Plan.
	Scope   Scope
	ScopeID string
	// Meter must be a meter of the product's Plan.
	Meter string
	// Ceiling is the customer's ceiling in a period, 0 to MaxCeiling. It replaces the Plan line's default ceiling.
	Ceiling int64
	// ValidFrom is optional. Before it the limit counts as absent, so the default applies, and not the limit the customer had before:
	// SetLimit replaces the stored limit whole. The zero time means in force at once.
	ValidFrom time.Time
}

// line resolves a request against the Plans: the product's Plan must hold the meter, and the request's scope must be the line's.
func (q *Quota) line(product string, scope Scope, scopeID, meter string) (Line, error) {
	plan, ok := q.plans[product]
	if !ok {
		return Line{}, invalid(ReasonProduct, "product", "no plan for product %q", product)
	}
	line, ok := plan.Line(meter)
	if !ok {
		return Line{}, invalid(ReasonMeter, "meter", "product %q has no line for meter %q", product, meter)
	}
	switch {
	case scope != line.Scope:
		return Line{}, invalid(ReasonScope, "scope", "meter %q counts by %s, the request says %s", meter, line.Scope, scope)
	case !validPart(scopeID):
		return Line{}, invalid(ReasonScopeID, "scope_id", "scope id is empty, too long or has a space, a slash or a non-ASCII byte")
	}
	return line, nil
}

// limitKey resolves a request and returns the key of its limit.
func (q *Quota) limitKey(r LimitRequest) (Line, string, error) {
	line, err := q.line(r.Product, r.Scope, r.ScopeID, r.Meter)
	if err != nil {
		return Line{}, "", err
	}
	key := LimitKey(r.Product, r.Scope, r.ScopeID, r.Meter)
	if len(key) > maxKeyBytes {
		return Line{}, "", invalid(ReasonKey, "scope_id", "limit key is %d bytes, the most is %d", len(key), maxKeyBytes)
	}
	return line, key, nil
}

// SetLimit stores the customer's own ceiling for a meter: from now on Admit and Usage use it in place of the Plan line's default
// ceiling (docs/decisions/0006). It is the product's call, made when the customer's plan changes; the product's own data stays the
// source of truth, and a call that is repeated with the same request writes the same limit. SetLimit replaces what was stored, and is
// last write wins: two writers that must agree are the product's to order.
//
// The limit takes effect at the next Admit of this process, and of another process within the limit cache's time to live
// (WithLimitCache), if it has one. It does not move a counter: units already counted stay counted, so a ceiling set below them
// refuses the next Admit until the period ends. An error is a malformed request, a meter the Plan does not hold or a scope other than
// the line's, or the store's own failure. No fail mode applies: the caller learns that the write failed, and retries.
func (q *Quota) SetLimit(ctx context.Context, r SetLimitRequest) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	lr := LimitRequest{Product: r.Product, Scope: r.Scope, ScopeID: r.ScopeID, Meter: r.Meter}
	_, key, err := q.limitKey(lr)
	if err != nil {
		return err
	}
	if r.Ceiling < 0 || r.Ceiling > MaxCeiling {
		return invalid(ReasonCeiling, "ceiling", "ceiling %d must be between 0 and %d", r.Ceiling, int64(MaxCeiling))
	}
	err = q.limits.PutLimit(ctx, lr, Limit{Ceiling: r.Ceiling, UpdatedAt: q.now(), ValidFrom: r.ValidFrom})
	q.forget(key) // also after a failure: the store may have taken the write
	if err != nil {
		q.observeFailure(ctx, CallSetLimit, r.Product, r.Meter, err)
		return fmt.Errorf("quota: set the limit: %w", err)
	}
	return nil
}

// GetLimit reads the customer's stored limit for a meter, and says whether there is one. It reads the Limits, not the cache, and it
// returns a limit whether or not it is in force yet (Limit.InForce). The ceiling Admit would use is in Usage.
func (q *Quota) GetLimit(ctx context.Context, r LimitRequest) (Limit, bool, error) {
	if err := ctx.Err(); err != nil {
		return Limit{}, false, err
	}
	if _, _, err := q.limitKey(r); err != nil {
		return Limit{}, false, err
	}
	l, found, err := q.limits.GetLimit(ctx, r)
	if err != nil {
		q.observeFailure(ctx, CallGetLimit, r.Product, r.Meter, err)
		return Limit{}, false, fmt.Errorf("quota: get the limit: %w", err)
	}
	return l, found, nil
}

// DeleteLimit removes the customer's stored limit for a meter, so that the Plan line's default ceiling applies again. Deleting a limit
// that is not there is not an error.
func (q *Quota) DeleteLimit(ctx context.Context, r LimitRequest) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	_, key, err := q.limitKey(r)
	if err != nil {
		return err
	}
	err = q.limits.DeleteLimit(ctx, r)
	q.forget(key)
	if err != nil {
		q.observeFailure(ctx, CallDeleteLimit, r.Product, r.Meter, err)
		return fmt.Errorf("quota: delete the limit: %w", err)
	}
	return nil
}

// cachedLimit is readLimit through the cache of WithLimitCache, if there is one. An absent limit is cached too, because it is the
// common answer and the one a hot path would otherwise ask for on every call. A failure is never cached.
func (q *Quota) cachedLimit(ctx context.Context, r LimitRequest, key string) (Limit, bool, error) {
	if q.cache == nil {
		return q.limits.GetLimit(ctx, r)
	}
	now := q.now()
	if e, ok := q.cache.get(key, now); ok {
		return e.limit, e.found, nil
	}
	l, found, err := q.limits.GetLimit(ctx, r)
	if err != nil {
		return Limit{}, false, err
	}
	q.cache.put(key, limitEntry{limit: l, found: found, until: now.Add(q.cacheTTL)}, now)
	return l, found, nil
}

// forget drops a key from the cache after this process wrote it.
func (q *Quota) forget(key string) {
	if q.cache != nil {
		q.cache.drop(key)
	}
}

// ceilingFor is the ceiling in force for a customer's meter: the stored limit if there is one in force, else the line's default. The
// read of the limit is one point read, through the cache when asked for.
func (q *Quota) ceilingFor(ctx context.Context, line Line, r LimitRequest, key string, cached bool) (int64, LimitSource, error) {
	var (
		l     Limit
		found bool
		err   error
	)
	if cached {
		l, found, err = q.cachedLimit(ctx, r, key)
	} else {
		l, found, err = q.limits.GetLimit(ctx, r)
	}
	if err != nil {
		return 0, "", err
	}
	if found && l.InForce(q.now()) {
		return l.Ceiling, LimitCustomer, nil
	}
	return line.Ceiling, LimitDefault, nil
}

type limitEntry struct {
	limit Limit
	found bool
	until time.Time
}

// limitCache is a small in-process cache of limits with a time to live. It trades staleness, at most the time to live in a process
// that did not write the limit, for one store read fewer per Admit.
type limitCache struct {
	mu sync.Mutex
	m  map[string]limitEntry
}

func (c *limitCache) get(key string, now time.Time) (limitEntry, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.m[key]
	if !ok || !now.Before(e.until) {
		delete(c.m, key)
		return limitEntry{}, false
	}
	return e, true
}

func (c *limitCache) put(key string, e limitEntry, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.m[key]; !ok && len(c.m) >= maxLimitCacheEntries {
		for k, old := range c.m {
			if !now.Before(old.until) {
				delete(c.m, k)
			}
		}
		if len(c.m) >= maxLimitCacheEntries {
			return
		}
	}
	c.m[key] = e
}

func (c *limitCache) drop(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.m, key)
}
