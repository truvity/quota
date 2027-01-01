package service

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"atoom.id/socket"

	"github.com/truvity/quota"
	"github.com/truvity/quota/internal/quotametrics"
)

// logEvery is the shortest time between two lines of one kind, as in the sidecar.
const logEvery = time.Minute

const (
	logQueue = 16          // lines that wait to be written; a line that finds it full is dropped and counted in the next one
	logFlush = time.Second // the longest the end waits for the lines that are left
)

// meterScope is the name of the instrumentation scope of the service's own counters.
const meterScope = "github.com/truvity/quota/internal/service"

// refusedMessage is the message of atoom's line about a refused call, one for each; the service writes its own, once a minute.
const refusedMessage = "call refused"

// reporter writes the log of the service and counts. A line names the product, the meter, the call and a caller that the listener
// verified, and never a customer, a token or the text of a store's error (it can hold a key, and a key a customer's id). The lines are
// written by one goroutine, so that a stderr that cannot be written stops no call.
type reporter struct {
	log      *slog.Logger
	now      func() time.Time
	quota    *quotametrics.Counters
	refusals metric.Int64Counter
	panics   metric.Int64Counter
	queue    chan func()

	mu    sync.Mutex
	lines map[string]*line
	down  bool // a line said that the store gives no answer, and none has said since that it does
}

type line struct {
	last  time.Time
	count int // since the last line
}

func newReporter(ctx context.Context, log *slog.Logger, p metric.MeterProvider, plans []*quota.Plan) (*reporter, error) {
	r := &reporter{log: log, now: time.Now, queue: make(chan func(), logQueue), lines: map[string]*line{}}
	m := p.Meter(meterScope)
	var errs [3]error
	r.panics, errs[2] = m.Int64Counter("quota.store.panics", metric.WithUnit("{call}"),
		metric.WithDescription("Store calls that panicked: a bug, not a store that does not answer."))
	r.quota, errs[0] = quotametrics.New(m, plans)
	r.refusals, errs[1] = m.Int64Counter("quota.refusals", metric.WithUnit("{call}"),
		metric.WithDescription("Calls that the listener refused before their message was read, by reason."))
	if err := errors.Join(errs[:]...); err != nil {
		return nil, err
	}
	r.quota.Zero(ctx)
	for _, call := range callOf {
		r.panics.Add(ctx, 0, metric.WithAttributes(attribute.String("call", string(call))))
	}
	for _, reason := range refusalReasons {
		r.refusals.Add(ctx, 0, metric.WithAttributes(attribute.String("reason", reason)))
	}
	return r, nil
}

// start makes the goroutine that writes the lines. The function it returns writes what is left and may be called again.
func (r *reporter) start() (stop func()) {
	quit, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case f := <-r.queue:
				f()
			case <-quit:
				for {
					select {
					case f := <-r.queue:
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

// say writes one line of the kind, if one is due, with the count since the last one. The caller holds mu.
func (r *reporter) say(ctx context.Context, kind string, level slog.Level, msg string, attrs ...slog.Attr) bool {
	l := r.lines[kind]
	if l == nil {
		l = &line{}
		r.lines[kind] = l
	}
	l.count++
	now := r.now()
	if !l.last.IsZero() && now.Sub(l.last) < logEvery {
		return false
	}
	all := append(append([]slog.Attr(nil), attrs...), slog.Int("count", l.count))
	ctx = context.WithoutCancel(ctx) // the line may be written after the call has ended
	select {
	case r.queue <- func() { r.log.LogAttrs(ctx, level, msg, all...) }:
	default:
		return false
	}
	l.count, l.last = 0, now
	return true
}

// cause is the word for why a store gave no answer.
func cause(err error) string {
	var cerr *connect.Error
	switch {
	case errors.Is(err, errStoreSlow), errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, errNoMarker):
		return "no marker"
	case errors.As(err, &cerr):
		return cerr.Code().String()
	}
	return "other"
}

// quotaEvent is the observer of the block (quota.WithObserver).
func (r *reporter) quotaEvent(ctx context.Context, e quota.Event) {
	if e.Err != nil && ctx.Err() != nil {
		return // the caller has gone: nothing is known about the store
	}
	r.quota.Event(ctx, e)
	r.mu.Lock()
	defer r.mu.Unlock()
	where := []slog.Attr{slog.String("call", string(e.Call)), slog.String("product", e.Product), slog.String("meter", e.Meter)}
	switch {
	case errors.Is(e.Err, errStorePanic):
		return // panicked has counted and logged it
	case errors.Is(e.Err, quota.ErrInvalid):
		r.say(ctx, "invalid", slog.LevelError, "the store refused a call as malformed: this is a bug", where...)
		return
	case e.Err != nil:
		if r.say(ctx, "store", slog.LevelWarn, "the store gives no answer", append(where, slog.String("cause", cause(e.Err)))...) {
			r.down = true
		}
	case r.down:
		if r.say(ctx, "back", slog.LevelInfo, "the store answers again") {
			r.down = false
		}
	}
	switch {
	case e.Flagged:
		r.say(ctx, "flagged", slog.LevelWarn, "admitted without the store's answer", where...)
	case e.Err == nil && e.Outcome == quota.OutcomeExhausted:
		r.say(ctx, "ceiling/"+e.Meter, slog.LevelInfo, "refused at the ceiling", where...)
	}
}

// silent is what a budget that ended for a caller that had left is told to: a store failure of that call, as any other.
func (r *reporter) silent(product string) func(quota.Call) {
	return func(call quota.Call) {
		r.quotaEvent(context.Background(), quota.Event{Call: call, Product: product, Err: errStoreSlow})
	}
}

// panicked is told of a store call that panicked. Each is counted; the line, with where the first one was, is held as every other.
func (r *reporter) panicked(call quota.Call, stack []byte) {
	r.panics.Add(context.Background(), 1, metric.WithAttributes(attribute.String("call", string(call))))
	r.mu.Lock()
	defer r.mu.Unlock()
	r.say(context.Background(), "panic", slog.LevelError, "a store call panicked", slog.String("call", string(call)), slog.String("stack", string(stack)))
}

// busy is told of a call that found the service full.
func (r *reporter) busy() {
	ctx := context.Background()
	r.refusals.Add(ctx, 1, metric.WithAttributes(attribute.String("reason", reasonBusy)))
	r.mu.Lock()
	defer r.mu.Unlock()
	r.say(ctx, "busy", slog.LevelWarn, "too many calls at once: refused", slog.Int("most", mostCalls))
}

// markerMissing is told by a read that found no marker of the product.
func (r *reporter) markerMissing(err error) {
	msg := "the limits store has no marker: an answer of no limit counts as a store that does not answer"
	if errors.Is(err, errOtherMarker) {
		msg = "the limits store holds the marker of another product: an answer of no limit counts as a store that does not answer"
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.say(context.Background(), "marker", slog.LevelError, msg)
}

// handshakeLog is the standard logger's writer while the service serves. A client that fails its TLS handshake costs one line there,
// and costs nothing to make: one line a minute is written, with the count, and every other line passes.
type handshakeLog struct {
	report *reporter
	next   io.Writer
}

// Write implements io.Writer for the log package, which writes one line a call.
func (h handshakeLog) Write(p []byte) (int, error) {
	_, detail, ok := strings.Cut(string(p), "TLS handshake error ")
	if !ok {
		return h.next.Write(p)
	}
	h.report.mu.Lock()
	defer h.report.mu.Unlock()
	h.report.say(context.Background(), "handshake", slog.LevelWarn, "a TLS handshake failed", slog.String("detail", strings.TrimSpace(detail)))
	return len(p), nil
}

// refusalReasons are the reasons of the listener's refusals: atoom's and the guard's own.
var refusalReasons = []string{socket.ReasonToken, socket.ReasonKeys, socket.ReasonCaller, reasonRight, reasonProcedure, reasonBusy}

// refused is the listener's OnRefused. It does not block.
func (r *reporter) refused(f socket.Refused) {
	reason := "other"
	for _, known := range refusalReasons {
		if f.Reason == known {
			reason = known
		}
	}
	ctx := context.Background()
	r.refusals.Add(ctx, 1, metric.WithAttributes(attribute.String("reason", reason)))
	attrs := []slog.Attr{slog.String("reason", reason)}
	if f.Detail != "" {
		attrs = append(attrs, slog.String("detail", f.Detail)) // the verifier's fixed word, never the token
	}
	if f.Known {
		attrs = append(attrs, slog.String("caller", f.Caller.Workload.String()))
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.say(ctx, "refused/"+reason, slog.LevelWarn, "refused a caller", attrs...)
}

// withoutRefusals drops atoom's line about each refused call from a log, and keeps every other line.
type withoutRefusals struct{ slog.Handler }

// Handle implements slog.Handler.
func (h withoutRefusals) Handle(ctx context.Context, rec slog.Record) error {
	if rec.Message == refusedMessage {
		return nil
	}
	return h.Handler.Handle(ctx, rec)
}
