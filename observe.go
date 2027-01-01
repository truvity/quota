package quota

import (
	"context"
	"errors"
)

// Call names a call of Quota in an Event.
type Call string

// The calls of Quota.
const (
	CallAdmit       Call = "admit"
	CallSetLimit    Call = "set_limit"
	CallGetLimit    Call = "get_limit"
	CallDeleteLimit Call = "delete_limit"
	CallUsage       Call = "usage"
)

// Event is what a call came to, for the log and the metrics of a host. Its fields name no customer, no operation and no key, so that a
// host may use Product and Meter as they are: both are names of a Plan. Err is the exception: it is the text of the host's own store,
// which can hold a key, and a key can hold a customer's id. Where it can, log a code of the error and not its text.
type Event struct {
	Call    Call
	Product string
	// Meter is the meter of the call. For CallUsage it is the meter whose read failed.
	Meter string
	// Outcome is the decision of an Admit. It is empty when there was none: for the other calls, and for an Admit that ended with Err and
	// no decision.
	Outcome Outcome
	// Flagged and Replayed are those of the Decision.
	Flagged  bool
	Replayed bool
	// Err is why a store, the counters' or the limits', gave no answer; nil when it did. An Admit has it beside the Outcome that the line's fail
	// mode chose. It wraps ErrInvalid when the store or its adapter refused the call as malformed, which is a bug and not an outage. It is
	// the text of the store's adapter: for a log, never for a caller.
	Err error
}

// WithObserver sets a function that is told of every decision of Admit, and of every call for which a store gave no answer. That is
// the only place where the cause of an outage is seen: a Decision says unavailable or flagged and not why. A malformed request is not
// told, because the caller has the error, and neither is a call whose caller has gone. A store that is silent until the deadline of the
// caller is told, with context.DeadlineExceeded.
//
// f runs in the goroutine of the call and before its answer, so it must be quick, and it is called by several goroutines at once. A
// panic in f leaves Admit after the units have been counted. A caller whose own deadline is very short is told as a store that did not
// answer. The default is no observer.
func WithObserver(f func(context.Context, Event)) Option { return func(q *Quota) { q.observer = f } }

func (q *Quota) observe(ctx context.Context, e Event) {
	if q.observer != nil {
		q.observer(ctx, e)
	}
}

// observeFailure tells the observer that a store gave no answer to a call that has no fail mode, or to an Admit without a decision.
func (q *Quota) observeFailure(ctx context.Context, call Call, product, meter string, err error) {
	if errors.Is(ctx.Err(), context.Canceled) {
		return // the caller has gone, and the store may be well
	}
	if ctx.Err() != nil && !errors.Is(err, context.DeadlineExceeded) {
		err = errors.Join(ctx.Err(), err)
	}
	q.observe(ctx, Event{Call: call, Product: product, Meter: meter, Err: err})
}
