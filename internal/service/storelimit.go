package service

import (
	"context"
	"errors"
	"time"

	"github.com/truvity/quota"
)

// errStoreSlow is what a store call that ran out of its own time limit returns. It does not wrap context.DeadlineExceeded on purpose:
// the block maps that error to the caller's deadline_exceeded, and this one is the store not answering, so that Admit takes the line's
// fail mode and the other calls answer unavailable.
var errStoreSlow = errors.New("quota-service: the store did not answer in time")

// bounded gives each call to the counters and to the limits a time limit of its own.
//
// An Admit makes up to two calls (the limit, then the add) and a Usage two for each meter, each with the whole limit. A write that ran
// out of time may still have been applied by the store: a repeat with the same id is then replayed.
type bounded struct {
	counter quota.Counter
	limits  quota.Limits
	limit   time.Duration
}

var (
	_ quota.Counter = bounded{}
	_ quota.Limits  = bounded{}
)

// call runs f with the limit. Only the limit's own expiry becomes errStoreSlow: when the caller's context has ended, f's error stays as
// it is, and the caller's cancel is still the caller's. The refusals of the contract (ceiling, invalid) stay as they are too.
func (b bounded) call(ctx context.Context, f func(context.Context) error) error {
	own, cancel := context.WithTimeout(ctx, b.limit)
	defer cancel()
	err := f(own)
	if err != nil && ctx.Err() == nil && errors.Is(own.Err(), context.DeadlineExceeded) &&
		!errors.Is(err, quota.ErrCeiling) && !errors.Is(err, quota.ErrInvalid) {
		return errStoreSlow
	}
	return err
}

// Add implements quota.Counter.
func (b bounded) Add(ctx context.Context, key string, delta, ceiling int64, expiresAt time.Time, idemKey string) (res quota.AddResult, err error) {
	err = b.call(ctx, func(ctx context.Context) (err error) {
		res, err = b.counter.Add(ctx, key, delta, ceiling, expiresAt, idemKey)
		return err
	})
	return res, err
}

// Get implements quota.Counter.
func (b bounded) Get(ctx context.Context, key string) (total int64, found bool, err error) {
	err = b.call(ctx, func(ctx context.Context) (err error) {
		total, found, err = b.counter.Get(ctx, key)
		return err
	})
	return total, found, err
}

// GetLimit implements quota.Limits.
func (b bounded) GetLimit(ctx context.Context, r quota.LimitRequest) (l quota.Limit, found bool, err error) {
	err = b.call(ctx, func(ctx context.Context) (err error) {
		l, found, err = b.limits.GetLimit(ctx, r)
		return err
	})
	return l, found, err
}

// PutLimit implements quota.Limits.
func (b bounded) PutLimit(ctx context.Context, r quota.LimitRequest, l quota.Limit) error {
	return b.call(ctx, func(ctx context.Context) error { return b.limits.PutLimit(ctx, r, l) })
}

// DeleteLimit implements quota.Limits.
func (b bounded) DeleteLimit(ctx context.Context, r quota.LimitRequest) error {
	return b.call(ctx, func(ctx context.Context) error { return b.limits.DeleteLimit(ctx, r) })
}
