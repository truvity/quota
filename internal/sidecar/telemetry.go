package sidecar

import (
	"context"
	"errors"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"atoom.id/common/observe"
	"atoom.id/otel"
	"atoom.id/store/gen/atoom/store/v1alpha1/storev1alpha1connect"
	"atoom.id/transport/gen/atoom/transport/v1alpha1/transportv1alpha1connect"

	"github.com/truvity/audit/emitter/emitterblock"
	"github.com/truvity/audit/emitter/gen/audit/emitter/v1alpha1/emitterv1alpha1connect"

	"github.com/truvity/quota"
	"github.com/truvity/quota/gen/quota/v1alpha1/quotav1alpha1connect"
)

// serviceName is service.name of the sidecar's telemetry; OTEL_SERVICE_NAME replaces it.
const serviceName = "quota-sidecar"

// meterScope is the name of the instrumentation scope of the sidecar's own counters.
const meterScope = "github.com/truvity/quota/internal/sidecar"

// The values of a label that stand for what is not in a closed list.
const (
	labelOther = "other" // a product or a meter that is not in the loaded Plans
	labelNone  = "none"  // a reason that is not a known code word, or no reason
)

// ports are the calls of the ports that the sidecar makes for the services named: atoom counts them and their errors. No caller is
// trusted with a traceparent.
func ports(services []string) *otel.Ports {
	p := &otel.Ports{}
	if slicesContain(services, "quota") {
		p.Serves = append(p.Serves,
			quotav1alpha1connect.QuotaServiceAdmitProcedure, quotav1alpha1connect.QuotaServiceSetLimitProcedure,
			quotav1alpha1connect.QuotaServiceGetLimitProcedure, quotav1alpha1connect.QuotaServiceDeleteLimitProcedure,
			quotav1alpha1connect.QuotaServiceUsageProcedure)
		p.Calls = append(p.Calls, storev1alpha1connect.ItemServiceName)
	}
	if slicesContain(services, "emit") {
		p.Serves = append(p.Serves,
			emitterv1alpha1connect.EmitterServiceEmitProcedure, emitterv1alpha1connect.EmitterServiceEmitRequiredProcedure,
			emitterv1alpha1connect.EmitterServiceBuildMessageProcedure, emitterv1alpha1connect.EmitterServiceSendMessageProcedure)
		p.Calls = append(p.Calls, transportv1alpha1connect.TransportServiceName)
	}
	return p
}

// counters are the sidecar's own counters, fed by the reporter with every event, also one whose log line is held back. No label holds a
// value that a caller can choose. A nil counters counts nothing.
type counters struct {
	decisions, storeFailures, emitFailures metric.Int64Counter
	meters                                 map[string]map[string]bool // the products and meters of the loaded Plans
}

func newCounters(p metric.MeterProvider, plans []*quota.Plan) (*counters, error) {
	c := &counters{meters: map[string]map[string]bool{}}
	for _, plan := range plans {
		lines := map[string]bool{}
		for _, l := range plan.Lines {
			lines[l.Meter] = true
		}
		c.meters[plan.Product] = lines
	}
	m := p.Meter(meterScope)
	var errs [3]error
	c.decisions, errs[0] = m.Int64Counter("quota.decisions", metric.WithUnit("{decision}"),
		metric.WithDescription("Decisions of Admit, a replayed one included."))
	c.storeFailures, errs[1] = m.Int64Counter("quota.store.failures", metric.WithUnit("{call}"),
		metric.WithDescription("Calls for which the counters' or the limits' store gave no answer."))
	c.emitFailures, errs[2] = m.Int64Counter("quota.emit.failures", metric.WithUnit("{message}"),
		metric.WithDescription("Audit messages that were not handed on, for a reason that is not the caller's."))
	return c, errors.Join(errs[:]...)
}

// zero makes the series of the two failure counters of the services named, with the value 0, so that an alert on an increase sees the
// first failure: every call of the quota service, and the reasons that audit's emitterblock names itself, with "none". A reason of
// atoom's list that is not one of those gets its series with its first failure, and so does every series of quota.decisions.
func (c *counters) zero(ctx context.Context, services []string) {
	if slicesContain(services, "quota") {
		for _, call := range []quota.Call{quota.CallAdmit, quota.CallSetLimit, quota.CallGetLimit, quota.CallDeleteLimit, quota.CallUsage} {
			c.storeFailures.Add(ctx, 0, metric.WithAttributes(attribute.String("call", string(call))))
		}
	}
	if slicesContain(services, "emit") {
		for _, reason := range []string{
			emitterblock.ReasonRule, emitterblock.ReasonUpstream, emitterblock.ReasonCanceled, emitterblock.ReasonDeadline,
			emitterblock.ReasonInternal, labelNone,
		} {
			c.emitFailures.Add(ctx, 0, metric.WithAttributes(attribute.String("reason", reason)))
		}
	}
}

// event counts one event of the quota service. An event can hold a decision and an error, when a store did not answer and the line's
// fail mode decided: it is one decision and one store failure. A call that the store refused as malformed is not a store failure.
func (c *counters) event(ctx context.Context, e quota.Event) {
	if c == nil {
		return
	}
	if e.Outcome != "" {
		product, meter := e.Product, e.Meter
		lines, ok := c.meters[product]
		if !ok {
			product = labelOther
		}
		if !lines[meter] {
			meter = labelOther
		}
		c.decisions.Add(ctx, 1, metric.WithAttributes(
			attribute.String("product", product), attribute.String("meter", meter), attribute.String("outcome", string(e.Outcome))))
	}
	if e.Err != nil && !errors.Is(e.Err, quota.ErrInvalid) {
		c.storeFailures.Add(ctx, 1, metric.WithAttributes(attribute.String("call", string(e.Call))))
	}
}

// emitFailure counts one audit message that was not handed on.
func (c *counters) emitFailure(ctx context.Context, code, reason string) {
	if c == nil {
		return
	}
	c.emitFailures.Add(ctx, 1, metric.WithAttributes(attribute.String("reason", reasonLabel(code, reason))))
}

// reasonLabel is the reason as a label: a word of emitterblock's own reasons or of atoom's closed list (atoom.id/common/observe), else
// "none". The word comes from what the emitter calls, which could say anything.
func reasonLabel(code, reason string) string {
	switch reason {
	case "":
		return labelNone
	case emitterblock.ReasonRule, emitterblock.ReasonUpstream, emitterblock.ReasonCanceled, emitterblock.ReasonDeadline,
		emitterblock.ReasonInternal:
		return reason
	}
	if observe.Classify(code, reason).Reason == reason {
		return reason
	}
	return labelNone
}
