package service

import (
	"context"
	"errors"
	"net/http"
	"time"

	"connectrpc.com/connect"

	"github.com/truvity/quota"
	"github.com/truvity/quota/gen/quota/v1alpha1/quotav1alpha1connect"
)

// errStoreSlow is what a store call that ran out of the question's budget returns. It does not wrap context.DeadlineExceeded on purpose:
// the block maps that error to the caller's deadline_exceeded, and this one is the store not answering, so that Admit takes the line's
// fail mode and the other calls answer unavailable.
var errStoreSlow = errors.New("quota-service: the store did not answer in time")

const (
	// usagePerMeter is what each meter of the Plan adds to the budget of Usage, which reads a limit and a counter for each.
	usagePerMeter = 20 * time.Millisecond
	// usageMost is the most the budget of Usage grows to; a --store-timeout above it stands as it is.
	usageMost = time.Second
)

// budgets are the limits for all the store calls of one question, by what the question is for.
type budgets struct {
	// question is for Admit and GetLimit, which somebody's work waits for.
	question time.Duration
	// write is for SetLimit and DeleteLimit, which nobody's work waits for, and which share a row with the questions.
	write time.Duration
	// meters is how many lines the Plan has.
	meters int
	// deadline is that of a call that carries none (--default-deadline), but for a write: see listenerDeadline.
	deadline time.Duration
}

// writeMargin is how much longer than the write budget a write that carries no deadline has, so that a store that does not answer it
// is answered as that, and not as the call's time being over.
const writeMargin = 500 * time.Millisecond

// listenerDeadline is the deadline the listener gives a call that carries none: the longest that any such call may have. The
// interceptor shortens it to deadline for the calls that are no write.
func (b budgets) listenerDeadline() time.Duration { return max(b.deadline, b.write+writeMargin) }

func isWrite(procedure string) bool {
	return procedure == quotav1alpha1connect.QuotaServiceSetLimitProcedure ||
		procedure == quotav1alpha1connect.QuotaServiceDeleteLimitProcedure
}

func (b budgets) of(procedure string) time.Duration {
	switch {
	case isWrite(procedure):
		return b.write
	case procedure == quotav1alpha1connect.QuotaServiceUsageProcedure:
		return max(b.question, min(b.question+time.Duration(b.meters)*usagePerMeter, usageMost))
	}
	return b.question
}

// budgetKey holds, in the context of a call, the instant by which all its store calls have to be done.
type budgetKey struct{}

// interceptor gives each call one limit for all its store calls, which starts when the handler gets the call: after the message is
// read, so that a caller that sends slowly does not use it up. It does not follow the caller's deadline: a caller could force "let
// pass" with a very short one.
func (b budgets) interceptor() connect.Interceptor {
	return connect.UnaryInterceptorFunc(func(next connect.UnaryFunc) connect.UnaryFunc {
		return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
			procedure := req.Spec().Procedure
			if !isWrite(procedure) && req.Header().Get("Connect-Timeout-Ms") == "" && req.Header().Get("Grpc-Timeout") == "" {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, b.deadline)
				defer cancel()
			}
			return next(context.WithValue(ctx, budgetKey{}, time.Now().Add(b.of(procedure))), req)
		}
	})
}

// cut gives every call of h a deadline of at most longest: a caller's longer one is cut to it.
func cut(h http.Handler, longest time.Duration) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), longest) // the earlier of the two deadlines holds
		defer cancel()
		h.ServeHTTP(w, r.WithContext(ctx))
	})
}

// bounded holds the calls to the counters and to the limits to the budget of the question.
//
// A store call does not carry the caller's deadline or its cancel, only the budget: a driver gives up at the deadline it is sent,
// rounded down to milliseconds, and so a little before the caller's own time is over, which would read as a store that does not answer
// and let a caller with a short deadline force "let pass". The caller's end wins at once, as the caller's own error. The store call
// that is then still running goes on until the store answers or the budget ends, and its answer is dropped. An add in that state may
// be counted: the caller repeats with the same id, which counts once.
type bounded struct {
	counter quota.Counter
	limits  quota.Limits
	limit   time.Duration // for a call that has no budget in its context
}

var (
	_ quota.Counter = bounded{}
	_ quota.Limits  = bounded{}
)

// inBudget runs f inside the budget of ctx, or of limit without one, and returns what it returned. With the budget used up it does not
// call. Only the budget's own expiry becomes errStoreSlow; the refusals of the contract (ceiling, invalid) stay as they are.
func inBudget[T any](ctx context.Context, limit time.Duration, f func(context.Context) (T, error)) (T, error) {
	var zero T
	until, ok := ctx.Value(budgetKey{}).(time.Time)
	if !ok {
		until = time.Now().Add(limit)
	}
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	own, cancel := context.WithDeadline(context.WithoutCancel(ctx), until)
	if own.Err() != nil {
		cancel()
		return zero, errStoreSlow
	}
	type answer struct {
		v   T
		err error
	}
	done := make(chan answer, 1) // room for the answer that nobody waits for any more
	go func() {
		defer cancel()
		v, err := f(own)
		if err != nil && errors.Is(own.Err(), context.DeadlineExceeded) &&
			!errors.Is(err, quota.ErrCeiling) && !errors.Is(err, quota.ErrInvalid) {
			err = errStoreSlow
		}
		done <- answer{v, err}
	}()
	select {
	case a := <-done:
		if err := ctx.Err(); err != nil {
			return zero, err
		}
		return a.v, a.err
	case <-ctx.Done():
		return zero, ctx.Err()
	}
}

type none = struct{}

// do is inBudget for a call that returns only an error.
func (b bounded) do(ctx context.Context, f func(context.Context) error) error {
	_, err := inBudget(ctx, b.limit, func(ctx context.Context) (none, error) { return none{}, f(ctx) })
	return err
}

// Add implements quota.Counter.
func (b bounded) Add(ctx context.Context, key string, delta, ceiling int64, expiresAt time.Time, idemKey string) (quota.AddResult, error) {
	return inBudget(ctx, b.limit, func(ctx context.Context) (quota.AddResult, error) {
		return b.counter.Add(ctx, key, delta, ceiling, expiresAt, idemKey)
	})
}

// read is an item, and whether it was there.
type read[T any] struct {
	v     T
	found bool
}

// Get implements quota.Counter.
func (b bounded) Get(ctx context.Context, key string) (int64, bool, error) {
	r, err := inBudget(ctx, b.limit, func(ctx context.Context) (read[int64], error) {
		total, found, err := b.counter.Get(ctx, key)
		return read[int64]{total, found}, err
	})
	return r.v, r.found, err
}

// GetLimit implements quota.Limits.
func (b bounded) GetLimit(ctx context.Context, req quota.LimitRequest) (quota.Limit, bool, error) {
	r, err := inBudget(ctx, b.limit, func(ctx context.Context) (read[quota.Limit], error) {
		l, found, err := b.limits.GetLimit(ctx, req)
		return read[quota.Limit]{l, found}, err
	})
	return r.v, r.found, err
}

// PutLimit implements quota.Limits.
func (b bounded) PutLimit(ctx context.Context, r quota.LimitRequest, l quota.Limit) error {
	return b.do(ctx, func(ctx context.Context) error { return b.limits.PutLimit(ctx, r, l) })
}

// DeleteLimit implements quota.Limits.
func (b bounded) DeleteLimit(ctx context.Context, r quota.LimitRequest) error {
	return b.do(ctx, func(ctx context.Context) error { return b.limits.DeleteLimit(ctx, r) })
}
