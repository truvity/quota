// Package quotametrics holds the counters of the quota service that cmd/quota-sidecar and cmd/quota-service both keep, under the same
// names: quota.decisions and quota.store.failures. Each program passes a meter of its own instrumentation scope.
package quotametrics

import (
	"context"
	"errors"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/truvity/quota"
)

// other is the value of a label for a product or a meter that is not in the loaded Plans.
const other = "other"

// Counters are fed with every event of the block (quota.WithObserver). No label holds a value that a caller can choose. A nil Counters
// counts nothing.
type Counters struct {
	decisions, storeFailures metric.Int64Counter
	meters                   map[string]map[string]bool // the products and meters of the loaded Plans
}

// New makes the counters on m.
func New(m metric.Meter, plans []*quota.Plan) (*Counters, error) {
	c := &Counters{meters: map[string]map[string]bool{}}
	for _, plan := range plans {
		lines := map[string]bool{}
		for _, l := range plan.Lines {
			lines[l.Meter] = true
		}
		c.meters[plan.Product] = lines
	}
	var errs [2]error
	c.decisions, errs[0] = m.Int64Counter("quota.decisions", metric.WithUnit("{decision}"),
		metric.WithDescription("Decisions of Admit, a replayed one included."))
	c.storeFailures, errs[1] = m.Int64Counter("quota.store.failures", metric.WithUnit("{call}"),
		metric.WithDescription("Calls for which the counters' or the limits' store gave no answer."))
	return c, errors.Join(errs[:]...)
}

// Zero makes the series of quota.store.failures for every call, with the value 0, so that an alert on an increase sees the first
// failure. A series of quota.decisions comes with its first decision.
func (c *Counters) Zero(ctx context.Context) {
	if c == nil {
		return
	}
	for _, call := range []quota.Call{quota.CallAdmit, quota.CallSetLimit, quota.CallGetLimit, quota.CallDeleteLimit, quota.CallUsage} {
		c.storeFailures.Add(ctx, 0, metric.WithAttributes(attribute.String("call", string(call))))
	}
}

// Event counts one event. An event can hold a decision and an error, when a store did not answer and the line's fail mode decided: it
// is one decision and one store failure. A call that the store refused as malformed is not a store failure.
func (c *Counters) Event(ctx context.Context, e quota.Event) {
	if c == nil {
		return
	}
	if e.Outcome != "" {
		product, meter := e.Product, e.Meter
		lines, ok := c.meters[product]
		if !ok {
			product = other
		}
		if !lines[meter] {
			meter = other
		}
		c.decisions.Add(ctx, 1, metric.WithAttributes(
			attribute.String("product", product), attribute.String("meter", meter), attribute.String("outcome", string(e.Outcome))))
	}
	if e.Err != nil && !errors.Is(e.Err, quota.ErrInvalid) {
		c.storeFailures.Add(ctx, 1, metric.WithAttributes(attribute.String("call", string(e.Call))))
	}
}
