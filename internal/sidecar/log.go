package sidecar

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"connectrpc.com/connect"

	"atoom.id/common/refusal"

	"github.com/truvity/quota"
)

// logEvery is the shortest time between two lines about the same thing. An outage fails every call, and a customer at the ceiling may
// ask again and again: the log says that it goes on and how often, and not once for each call.
const logEvery = time.Minute

// reporter writes the log of the sidecar's services. Its lines hold the product, the meter and the call, and never a customer, an operation
// id or a value of a request.
type reporter struct {
	log *slog.Logger
	now func() time.Time
	// count counts every event, whether a line is due or not; nil counts nothing.
	count *counters

	mu    sync.Mutex
	lines map[string]*line // one for each thing that is told; the names are those of the Plans, so there are few
	down  bool             // a line said that the store gives no answer, and none has said since that it does
}

type line struct {
	last  time.Time
	count int // since the last line, with the call that is told now
}

func newReporter(log *slog.Logger, now func() time.Time) *reporter {
	return &reporter{log: log, now: now, lines: map[string]*line{}}
}

// due counts one more of what key names, and says whether a line is due and how many it stands for. The caller holds mu.
func (r *reporter) due(key string) (count int, ok bool) {
	l := r.lines[key]
	if l == nil {
		l = &line{}
		r.lines[key] = l
	}
	l.count++
	now := r.now()
	if !l.last.IsZero() && now.Sub(l.last) < logEvery {
		return 0, false
	}
	count, l.count, l.last = l.count, 0, now
	return count, true
}

// quotaEvent is the observer of the quota service (quota.WithObserver).
func (r *reporter) quotaEvent(ctx context.Context, e quota.Event) {
	r.count.event(ctx, e)
	r.mu.Lock()
	defer r.mu.Unlock()
	attrs := []slog.Attr{slog.String("call", string(e.Call)), slog.String("product", e.Product), slog.String("meter", e.Meter)}
	switch {
	case errors.Is(e.Err, quota.ErrInvalid):
		if n, ok := r.due("invalid"); ok {
			r.log.LogAttrs(ctx, slog.LevelError, "the store refused a call as malformed: this is a bug", append(attrs, slog.Int("count", n), slog.Any("err", e.Err))...)
		}
	case e.Err != nil:
		if n, ok := r.due("store"); ok {
			r.down = true
			if e.Outcome != "" {
				attrs = append(attrs, slog.String("outcome", string(e.Outcome)), slog.Bool("flagged", e.Flagged))
			}
			r.log.LogAttrs(ctx, slog.LevelWarn, "the store gives no answer", append(attrs, slog.Int("count", n), slog.Any("err", e.Err))...)
		}
	default: // the store answered
		if r.down {
			r.down = false
			r.log.LogAttrs(ctx, slog.LevelInfo, "the store answers again")
		}
		if e.Outcome == quota.OutcomeExhausted {
			if n, ok := r.due("refused/" + e.Product + "/" + e.Meter); ok {
				r.log.LogAttrs(ctx, slog.LevelInfo, "refused at the ceiling", append(attrs, slog.Int("count", n))...)
			}
		}
	}
}

// emitErrors tells the log of the emit calls that failed for a reason that is not the caller's: a transport that is away, for one. The
// emitter's refusals of a malformed event are the caller's, who has the reason.
func (r *reporter) emitErrors() connect.Interceptor {
	return connect.UnaryInterceptorFunc(func(next connect.UnaryFunc) connect.UnaryFunc {
		return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
			res, err := next(ctx, req)
			if err != nil {
				r.emitFailed(ctx, req.Spec().Procedure, err)
			}
			return res, err
		}
	})
}

func (r *reporter) emitFailed(ctx context.Context, procedure string, err error) {
	code := connect.CodeOf(err)
	switch code {
	case connect.CodeInvalidArgument, connect.CodeFailedPrecondition, connect.CodePermissionDenied, connect.CodeCanceled:
		return
	}
	reason, _ := refusal.Reason(err)
	r.count.emitFailure(ctx, code.String(), reason)
	r.mu.Lock()
	defer r.mu.Unlock()
	if n, ok := r.due("emit"); ok {
		r.log.LogAttrs(ctx, slog.LevelWarn, "an audit message was not handed on",
			slog.String("procedure", procedure), slog.String("code", code.String()), slog.String("reason", reason), slog.Int("count", n))
	}
}
