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
	"github.com/truvity/quota/internal/quotametrics"
)

// serviceName is service.name of the sidecar's telemetry; OTEL_SERVICE_NAME replaces it.
const serviceName = "quota-sidecar"

// meterScope is the name of the instrumentation scope of the sidecar's own counters.
const meterScope = "github.com/truvity/quota/internal/sidecar"

// labelNone is the label of a reason that is not a known code word, or of no reason.
const labelNone = "none"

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
// value that a caller can choose. A nil counters counts nothing. Those of the quota service are package quotametrics', which
// cmd/quota-service keeps too.
type counters struct {
	quota        *quotametrics.Counters
	emitFailures metric.Int64Counter
}

func newCounters(p metric.MeterProvider, plans []*quota.Plan) (*counters, error) {
	m := p.Meter(meterScope)
	var (
		c    = &counters{}
		errs [2]error
	)
	c.quota, errs[0] = quotametrics.New(m, plans)
	c.emitFailures, errs[1] = m.Int64Counter("quota.emit.failures", metric.WithUnit("{message}"),
		metric.WithDescription("Audit messages that were not handed on, for a reason that is not the caller's."))
	return c, errors.Join(errs[:]...)
}

// zero makes the series of the two failure counters of the services named, with the value 0, so that an alert on an increase sees the
// first failure: every call of the quota service, and the reasons that audit's emitterblock names itself, with "none". A reason of
// atoom's list that is not one of those gets its series with its first failure, and so does every series of quota.decisions.
func (c *counters) zero(ctx context.Context, services []string) {
	if slicesContain(services, "quota") {
		c.quota.Zero(ctx)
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

// event counts one event of the quota service (quotametrics.Counters.Event).
func (c *counters) event(ctx context.Context, e quota.Event) {
	if c == nil {
		return
	}
	c.quota.Event(ctx, e)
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
