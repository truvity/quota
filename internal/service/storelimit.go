package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"runtime/debug"
	"sync/atomic"
	"time"

	"connectrpc.com/connect"

	"atoom.id/common/refusal"

	"github.com/truvity/quota"
	"github.com/truvity/quota/gen/quota/v1alpha1/quotav1alpha1connect"
	"github.com/truvity/quota/quotablock"
)

// errStoreSlow is what a store call that ran out of the question's budget returns. It does not wrap context.DeadlineExceeded on purpose:
// the block maps that error to the caller's deadline_exceeded, and this one is the store not answering, so that Admit takes the line's
// fail mode and the other calls answer unavailable.
var errStoreSlow = errors.New("quota-service: the store did not answer in time")

const (
	// usagePerMeter is what each meter of the Plan adds to the budget of Usage, which reads a limit and a counter for each.
	usagePerMeter = 20 * time.Millisecond
	// usageMost is the most the budget of Usage grows to, and it stays under four fifths of --default-deadline, so that a silent
	// store is answered as that and not as the call's time being over. A --store-timeout above this stands as it is.
	usageMost = time.Second

	// mostCalls is how many calls may be in the service at once, those whose caller has left and whose store call still runs
	// included. A driver with the smallest pool pgx makes (4 connections) and about 3 ms for a call on one row gets through about
	// 200 calls in the 0.15 s of a question, so more than this could not be answered in time anyway; without a bound, callers that
	// leave at once would pile up store calls without end.
	mostCalls = 256
	// reasonBusy is the reason of the refusal of a call past mostCalls.
	reasonBusy = "busy"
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
	// places holds one token for each call in the service; nil is no bound.
	places chan struct{}
	// full, when set, is told of a call that found no place.
	full func()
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
		most := min(usageMost, b.deadline-b.deadline/5)
		return max(b.question, min(b.question+time.Duration(b.meters)*usagePerMeter, most))
	}
	return b.question
}

// budgetKey holds the budget of a call in its context.
type budgetKey struct{}

type budget struct {
	until time.Time // by when all its store calls have to be done
	call  quota.Call
	place *place // nil without a bound
}

// place is a call's token of budgets.places. The handler holds it, and so does each of its store calls that still runs: it is given
// back when the last of them lets go.
type place struct {
	holders atomic.Int32
	free    func()
}

func (p *place) hold() {
	if p != nil {
		p.holders.Add(1)
	}
}

func (p *place) done() {
	if p != nil && p.holders.Add(-1) == 0 {
		p.free()
	}
}

var callOf = map[string]quota.Call{
	quotav1alpha1connect.QuotaServiceAdmitProcedure:       quota.CallAdmit,
	quotav1alpha1connect.QuotaServiceSetLimitProcedure:    quota.CallSetLimit,
	quotav1alpha1connect.QuotaServiceGetLimitProcedure:    quota.CallGetLimit,
	quotav1alpha1connect.QuotaServiceDeleteLimitProcedure: quota.CallDeleteLimit,
	quotav1alpha1connect.QuotaServiceUsageProcedure:       quota.CallUsage,
}

// interceptor gives each call one limit for all its store calls, which starts when the handler gets the call: after the message is
// read, so that a caller that sends slowly does not use it up. It does not follow the caller's deadline: a caller could force "let
// pass" with a very short one.
//
// A call that finds no place is answered unavailable before anything is decided, so the service never takes a line's fail mode for
// it. Of the codes in record 0011's table, unavailable is "no answer": being full passes, the caller may repeat once on a new
// connection and reach the other copy, and what then happens is what the product wrote down for a service that does not answer. Any
// other code, resource_exhausted among them, is read as a fault of the installation: the product would refuse and alert on a burst.
func (b budgets) interceptor() connect.Interceptor {
	return connect.UnaryInterceptorFunc(func(next connect.UnaryFunc) connect.UnaryFunc {
		return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
			procedure := req.Spec().Procedure
			if !isWrite(procedure) && req.Header().Get("Connect-Timeout-Ms") == "" && req.Header().Get("Grpc-Timeout") == "" {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, b.deadline)
				defer cancel()
			}
			own := budget{call: callOf[procedure]}
			if b.places != nil {
				select {
				case b.places <- struct{}{}:
				default:
					if b.full != nil {
						b.full()
					}
					return nil, refusal.New(connect.CodeUnavailable, reasonBusy, "")
				}
				own.place = &place{free: func() { <-b.places }}
				own.place.hold()
				defer own.place.done()
			}
			own.until = time.Now().Add(b.of(procedure))
			res, err := next(context.WithValue(ctx, budgetKey{}, own), req)
			return res, reasoned(err)
		}
	})
}

// reasoned gives the end of a call's context its reason, when it comes without one: connect returns the context's own error for a
// call whose time passed, or whose caller left, after its message was read and before the handler.
func reasoned(err error) error {
	if _, ok := refusal.Reason(err); ok {
		return err
	}
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return refusal.New(connect.CodeDeadlineExceeded, quotablock.ReasonDeadline, "")
	case errors.Is(err, context.Canceled):
		return refusal.New(connect.CodeCanceled, quotablock.ReasonCanceled, "")
	}
	return err
}

// cut gives every call of h a deadline of at most longest: a caller's longer one is cut to it. Reading the message is held to it
// too, which the context alone does not do: a body that comes slowly would hold the call for as long as the caller likes. On HTTP/2
// the read deadline is that of the one stream, and on HTTP/1.1 the server sets the connection's anew for the next request.
func cut(h http.Handler, longest time.Duration) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Without support the context's deadline still holds the rest of the call.
		_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(longest))
		ctx, cancel := context.WithTimeout(r.Context(), longest) // the earlier of the two deadlines holds
		defer cancel()
		r = r.WithContext(ctx)
		if r.Body != nil {
			r.Body = timedBody{r.Body, ctx}
		}
		h.ServeHTTP(w, r)
	})
}

// timedBody is a message whose time can run out while it is read. That end is the service's own answer, and carries its reason as
// every other: without this it would be deadline_exceeded with none.
type timedBody struct {
	io.ReadCloser
	ctx context.Context
}

// Read implements io.Reader.
func (b timedBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if err != nil && err != io.EOF && //nolint:errorlint // io.EOF is returned as it is, never wrapped
		(errors.Is(err, os.ErrDeadlineExceeded) || errors.Is(b.ctx.Err(), context.DeadlineExceeded)) {
		err = refusal.New(connect.CodeDeadlineExceeded, quotablock.ReasonDeadline, "")
	}
	return n, err
}

// bounded holds the calls to the counters and to the limits to the budget of the question.
//
// A read or an add does not carry the caller's deadline or its cancel, only the budget: a driver gives up at the deadline it is sent,
// rounded down to milliseconds, and so a little before the caller's own time is over, which would read as a store that does not answer
// and let a caller with a short deadline force "let pass". The caller's end wins at once, as the caller's own error. The store call
// that is then still running goes on until the store answers or the budget ends, and its answer is dropped. An add in that state may
// be counted: the caller repeats with the same id, which counts once.
//
// A write of a limit is the opposite: it keeps the caller's deadline and cancel, and nothing of it starts after the caller's end. A
// write that ran on could land after a later one of the same caller and bring an old ceiling back.
type bounded struct {
	counter quota.Counter
	limits  quota.Limits
	limit   time.Duration // for a call that has no budget in its context
	// silent, when set, is told that a budget ended with no answer of the store for a caller that had left, which the block does
	// not tell its observer.
	silent func(quota.Call)
	// panicked, when set, is told that a store call panicked, and where.
	panicked func(quota.Call, []byte)
}

var (
	_ quota.Counter = bounded{}
	_ quota.Limits  = bounded{}
)

// errStorePanic is what a store call that panicked returns. It is an ErrInvalid on purpose: a bug, not a store that does not answer,
// so that no line's fail mode decides it (a request that always panics would always be let pass on an open meter) and the caller is
// answered internal.
var errStorePanic = fmt.Errorf("%w: quota-service: a store call panicked", quota.ErrInvalid)

// budgetOf is the budget of ctx, or one of limit from now.
func budgetOf(ctx context.Context, limit time.Duration) budget {
	own, ok := ctx.Value(budgetKey{}).(budget)
	if !ok {
		own.until = time.Now().Add(limit)
	}
	return own
}

// run calls f. A panic in it becomes the call's error and does not end the process. An error at the end of the budget of ctx becomes
// errStoreSlow; the refusals of the contract (ceiling, invalid) stay as they are.
func run[T any](ctx context.Context, b bounded, call quota.Call, f func(context.Context) (T, error)) (v T, err error) {
	defer func() {
		if recover() != nil { // the value may hold a key, and a key a customer's id: it is not logged
			var zero T
			v, err = zero, errStorePanic
			if b.panicked != nil {
				b.panicked(call, debug.Stack())
			}
		}
	}()
	v, err = f(ctx)
	if err != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) &&
		!errors.Is(err, quota.ErrCeiling) && !errors.Is(err, quota.ErrInvalid) {
		err = errStoreSlow
	}
	return v, err
}

// inBudget runs f, which reads or adds, inside the budget of ctx, and returns what it returned. With the budget used up it does not
// call.
func inBudget[T any](ctx context.Context, b bounded, f func(context.Context) (T, error)) (T, error) {
	var zero T
	q := budgetOf(ctx, b.limit)
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	own, cancel := context.WithDeadline(context.WithoutCancel(ctx), q.until)
	if own.Err() != nil {
		cancel()
		return zero, errStoreSlow
	}
	type answer struct {
		v   T
		err error
	}
	done := make(chan answer, 1)
	var settled atomic.Bool // set by the first of the two: the answer is there, or the caller has left
	silent := func(err error) {
		if b.silent != nil && errors.Is(err, errStoreSlow) {
			b.silent(q.call)
		}
	}
	q.place.hold()
	go func() {
		defer q.place.done()
		defer cancel()
		v, err := run(own, b, q.call, f)
		if !settled.CompareAndSwap(false, true) {
			silent(err) // nobody waits any more
		}
		done <- answer{v, err}
	}()
	select {
	case a := <-done:
		if err := ctx.Err(); err != nil {
			silent(a.err)
			return zero, err
		}
		return a.v, a.err
	case <-ctx.Done():
		if !settled.CompareAndSwap(false, true) {
			silent((<-done).err) // the answer is there already
		}
		return zero, ctx.Err()
	}
}

// write runs f, which writes a limit, inside the budget of ctx and for as long as the caller waits.
func (b bounded) write(ctx context.Context, f func(context.Context) error) error {
	q := budgetOf(ctx, b.limit)
	if err := ctx.Err(); err != nil {
		return err
	}
	own, cancel := context.WithDeadline(ctx, q.until)
	defer cancel()
	if own.Err() != nil {
		return errStoreSlow
	}
	_, err := run(own, b, q.call, func(ctx context.Context) (none, error) { return none{}, f(ctx) })
	if gone := ctx.Err(); gone != nil {
		return gone
	}
	return err
}

type none = struct{}

// do is inBudget for a read that returns only an error.
func (b bounded) do(ctx context.Context, f func(context.Context) error) error {
	_, err := inBudget(ctx, b, func(ctx context.Context) (none, error) { return none{}, f(ctx) })
	return err
}

// Add implements quota.Counter.
func (b bounded) Add(ctx context.Context, key string, delta, ceiling int64, expiresAt time.Time, idemKey string) (quota.AddResult, error) {
	return inBudget(ctx, b, func(ctx context.Context) (quota.AddResult, error) {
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
	r, err := inBudget(ctx, b, func(ctx context.Context) (read[int64], error) {
		total, found, err := b.counter.Get(ctx, key)
		return read[int64]{total, found}, err
	})
	return r.v, r.found, err
}

// GetLimit implements quota.Limits.
func (b bounded) GetLimit(ctx context.Context, req quota.LimitRequest) (quota.Limit, bool, error) {
	r, err := inBudget(ctx, b, func(ctx context.Context) (read[quota.Limit], error) {
		l, found, err := b.limits.GetLimit(ctx, req)
		return read[quota.Limit]{l, found}, err
	})
	return r.v, r.found, err
}

// PutLimit implements quota.Limits.
func (b bounded) PutLimit(ctx context.Context, r quota.LimitRequest, l quota.Limit) error {
	return b.write(ctx, func(ctx context.Context) error { return b.limits.PutLimit(ctx, r, l) })
}

// DeleteLimit implements quota.Limits.
func (b bounded) DeleteLimit(ctx context.Context, r quota.LimitRequest) error {
	return b.write(ctx, func(ctx context.Context) error { return b.limits.DeleteLimit(ctx, r) })
}
