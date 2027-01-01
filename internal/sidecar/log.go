package sidecar

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"connectrpc.com/connect"

	"atoom.id/common/refusal"
	"atoom.id/transport/gen/atoom/transport/v1alpha1/transportv1alpha1connect"

	transportv1alpha1 "atoom.id/transport/gen/atoom/transport/v1alpha1"

	"github.com/truvity/audit/emitter/emitterblock"

	"github.com/truvity/quota"
)

// logEvery is the shortest time between two lines about the same thing. An outage fails every call, and a customer at the ceiling may
// ask again and again: the log says that it goes on and how often, and not once for each call.
const logEvery = time.Minute

// The writing of the lines is done by one goroutine, so that a stderr that cannot be written to does not stop the calls.
const (
	logQueue = 16                     // lines that wait to be written; a line that finds it full is dropped and counted in the next one
	logWait  = 100 * time.Millisecond // the longest a call waits for its own line
	logFlush = time.Second            // the longest the end waits for the lines that are left
)

// reporter writes the log of the sidecar's services. Its lines hold the product, the meter and the call, and never a customer, an operation
// id or a value of a request.
type reporter struct {
	log *slog.Logger
	now func() time.Time
	// count counts every event, whether a line is due or not; nil counts nothing.
	count *counters
	// queue takes the lines to the goroutine that start makes; nil writes a line in the goroutine that tells it, as a test of the lines does.
	queue chan func()

	mu    sync.Mutex
	lines map[string]*line // one for each thing that is told; the names are those of the Plans, so there are few
	down  bool             // a line said that the store gives no answer, and none has said since that it does
}

type line struct {
	last  time.Time
	count int // since the last line, with the call that is told now
}

// pending is what is left to do for the lines of one call once mu is released: to write a line, or to wait for its writing.
type pending []func()

func (p pending) run() {
	for _, f := range p {
		f()
	}
}

func newReporter(log *slog.Logger, now func() time.Time) *reporter {
	return &reporter{log: log, now: now, lines: map[string]*line{}}
}

// start makes the goroutine that writes the lines, before the reporter is used. The function it returns writes what is left, waits for
// that at most logFlush, and may be called again.
func (r *reporter) start() (stop func()) {
	queue, quit, done := make(chan func(), logQueue), make(chan struct{}), make(chan struct{})
	r.queue = queue
	go func() {
		defer close(done)
		for {
			select {
			case f := <-queue:
				f()
			case <-quit:
				for {
					select {
					case f := <-queue:
						f()
					default:
						return
					}
				}
			}
		}
	}()
	return sync.OnceFunc(func() {
		close(quit)
		select {
		case <-done:
		case <-time.After(logFlush):
		}
	})
}

// put hands a line to its writer, and adds to p what the caller does after it has released mu. It is false when the line is dropped. The
// caller holds mu, so that the lines are written in the order in which they were decided.
func (r *reporter) put(p *pending, write func()) bool {
	if r.queue == nil {
		*p = append(*p, write)
		return true
	}
	written := make(chan struct{})
	select {
	case r.queue <- func() { defer close(written); write() }:
	default:
		return false
	}
	*p = append(*p, func() {
		select {
		case <-written:
		case <-time.After(logWait):
		}
	})
	return true
}

// say writes one line about what key names, if one is due: attrs, the count since the last line, and rest. The caller holds mu.
func (r *reporter) say(ctx context.Context, p *pending, key string, level slog.Level, msg string, attrs []slog.Attr, rest ...slog.Attr) bool {
	l := r.lines[key]
	if l == nil {
		l = &line{}
		r.lines[key] = l
	}
	l.count++
	now := r.now()
	if !l.last.IsZero() && now.Sub(l.last) < logEvery {
		return false
	}
	all := append(append(append([]slog.Attr(nil), attrs...), slog.Int("count", l.count)), rest...)
	ctx = context.WithoutCancel(ctx) // the line may be written after the call has ended
	if !r.put(p, func() { r.log.LogAttrs(ctx, level, msg, all...) }) {
		return false // dropped: the count stays, and the next call tries again
	}
	l.count, l.last = 0, now
	return true
}

// quotaEvent is the observer of the quota service (quota.WithObserver).
func (r *reporter) quotaEvent(ctx context.Context, e quota.Event) {
	r.count.event(ctx, e)
	r.decide(ctx, e).run()
}

// decide decides, under mu, what is said about e.
func (r *reporter) decide(ctx context.Context, e quota.Event) (p pending) {
	r.mu.Lock()
	defer r.mu.Unlock()
	attrs := []slog.Attr{slog.String("call", string(e.Call)), slog.String("product", e.Product), slog.String("meter", e.Meter)}
	switch {
	case errors.Is(e.Err, quota.ErrInvalid):
		r.say(ctx, &p, "invalid", slog.LevelError, "the store refused a call as malformed: this is a bug", attrs, slog.Any("err", e.Err))
	case e.Err != nil:
		if e.Outcome != "" {
			attrs = append(attrs, slog.String("outcome", string(e.Outcome)), slog.Bool("flagged", e.Flagged))
		}
		if r.say(ctx, &p, "store", slog.LevelWarn, "the store gives no answer", attrs, slog.Any("err", e.Err)) {
			r.down = true
		}
	default: // the store answered
		if r.down {
			back := context.WithoutCancel(ctx)
			if r.put(&p, func() { r.log.LogAttrs(back, slog.LevelInfo, "the store answers again") }) {
				r.down = false
			}
		}
		if e.Outcome == quota.OutcomeExhausted {
			r.say(ctx, &p, "refused/"+e.Product+"/"+e.Meter, slog.LevelInfo, "refused at the ceiling", attrs)
		}
	}
	return p
}

// emitCall is what the transport needs to know about the emit call that it serves.
type emitCall struct {
	procedure string
	told      bool // the transport failed in this call, and that has been dealt with
}

type emitCallKey struct{}

// emitErrors tells the log of the emit calls that failed before or beside the transport for a reason that is not the caller's. The
// emitter's refusals of a malformed event are the caller's, who has the reason. A failure of the transport is told by watched.
func (r *reporter) emitErrors() connect.Interceptor {
	return connect.UnaryInterceptorFunc(func(next connect.UnaryFunc) connect.UnaryFunc {
		return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
			c := &emitCall{procedure: req.Spec().Procedure}
			res, err := next(context.WithValue(ctx, emitCallKey{}, c), req)
			if err != nil && !c.told {
				r.emitFailed(ctx, c.procedure, err)
			}
			return res, err
		}
	})
}

// watched is the transport that the emitter hands its messages to, with every failure told. A message that the transport did not take
// is lost whatever code it answers with: its guard's permission_denied is not the caller's.
type watched struct {
	transportv1alpha1connect.TransportServiceClient
	report *reporter
}

func (w watched) Emit(ctx context.Context, req *connect.Request[transportv1alpha1.EmitRequest]) (*connect.Response[transportv1alpha1.EmitResponse], error) {
	res, err := w.TransportServiceClient.Emit(ctx, req)
	if err != nil {
		procedure := req.Spec().Procedure
		if c, ok := ctx.Value(emitCallKey{}).(*emitCall); ok {
			c.told, procedure = true, c.procedure
		}
		w.report.transportFailed(ctx, procedure, err)
	}
	return res, err
}

// transportFailed tells of a message that the transport did not take, with the code and the reason that the caller of the emit service
// gets from audit's emitterblock. A cancelled call is not told: the caller has gone.
func (r *reporter) transportFailed(ctx context.Context, procedure string, err error) {
	code, reason := connect.CodeInternal, emitterblock.ReasonInternal
	var cerr *connect.Error
	switch {
	case errors.As(err, &cerr):
		code = cerr.Code()
		var ok bool
		if reason, ok = refusal.Reason(cerr); !ok {
			reason = emitterblock.ReasonUpstream
		}
	case errors.Is(err, context.Canceled):
		return
	case errors.Is(err, context.DeadlineExceeded):
		code, reason = connect.CodeDeadlineExceeded, emitterblock.ReasonDeadline
	}
	if code == connect.CodeCanceled {
		return
	}
	r.notHandedOn(ctx, procedure, code, reason)
}

// emitFailed tells of a failure of an emit call that is not the transport's, unless its code says that it is the caller's.
func (r *reporter) emitFailed(ctx context.Context, procedure string, err error) {
	code := connect.CodeOf(err)
	switch code {
	case connect.CodeInvalidArgument, connect.CodeFailedPrecondition, connect.CodePermissionDenied, connect.CodeCanceled:
		return
	}
	reason, _ := refusal.Reason(err)
	r.notHandedOn(ctx, procedure, code, reason)
}

// notHandedOn counts one message that was not handed on, and says so. The reason is the word of the counter's label: what the other
// side sent is not printed.
func (r *reporter) notHandedOn(ctx context.Context, procedure string, code connect.Code, reason string) {
	r.count.emitFailure(ctx, code.String(), reason)
	var p pending
	r.mu.Lock()
	r.say(ctx, &p, "emit", slog.LevelWarn, "an audit message was not handed on", []slog.Attr{
		slog.String("procedure", procedure), slog.String("code", code.String()), slog.String("reason", reasonLabel(code.String(), reason)),
	})
	r.mu.Unlock()
	p.run()
}
