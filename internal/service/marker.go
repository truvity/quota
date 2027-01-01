package service

import (
	"bytes"
	"context"
	"errors"
	"time"

	"connectrpc.com/connect"

	"atoom.id/common/refusal"

	"github.com/truvity/quota"
	"github.com/truvity/quota/gen/quota/v1alpha1/quotav1alpha1connect"
	"github.com/truvity/quota/quotablock"
)

// No limit means the Plan's ceiling, so a lost or a wrong table of limits must not look healthy (record 0011). init-limits writes one
// item, the marker, and an answer "no limit" counts only when the marker is there.
//
// The marker is read after each read of a limit that found none, and never before it. The order matters: a table that was emptied
// before the read of the limit answers "no limit", and the read of the marker that follows finds it gone, so an emptied table always
// shows. With the marker read first, or remembered from earlier, the table could be emptied in between and the Plan's ceiling would be
// given to a customer whose ceiling was 0. A limit that is found is used as it is, and costs no second call.
//
// This holds only without a cache of limits (quota.WithLimitCache), which this service does not have: a cached "no limit" would not
// reach the store and its marker.
const (
	// markerKey is no limit's key: a limit's key starts with "limit/" and has five parts (quota.LimitKey), and a counter's has four.
	markerKey   = "quota-service/limits-marker"
	markerValue = `{"kind":"QuotaLimitsMarker"}`

	// markerTimeout is the time of the reads of the marker at the start and in check.
	markerTimeout = time.Second
)

// errNoMarker is a store of limits that cannot be trusted.
var errNoMarker = errors.New("quota-service: the limits store has no marker (quota-service init-limits writes it in a new table)")

// readMarker says whether the marker is in items.
func readMarker(ctx context.Context, items quota.Items) (bool, error) {
	v, found, err := items.GetItem(ctx, markerKey)
	if err != nil {
		return false, err
	}
	return found && bytes.Equal(v, []byte(markerValue)), nil
}

// writeMarker writes the marker.
func writeMarker(ctx context.Context, items quota.Items) error {
	return items.PutItem(ctx, markerKey, []byte(markerValue))
}

// marked is the limits of a store that has the marker.
type marked struct {
	items  quota.Items
	limits quota.Limits
	// missing, when set, is told that a read found no marker.
	missing func()
}

var _ quota.Limits = (*marked)(nil)

func newMarked(items quota.Items) *marked {
	return &marked{items: items, limits: quota.ItemLimits(items)}
}

// check reads the marker: errNoMarker when it is not there.
func (m *marked) check(ctx context.Context) error {
	present, err := readMarker(ctx, m.items)
	switch {
	case err != nil:
		return err
	case present:
		return nil
	}
	if m.missing != nil {
		m.missing()
	}
	return errNoMarker
}

// afterKey holds, in the context of a call, the *afterReads of a call that reads several limits.
type afterKey struct{}

// afterReads notes that a limit was not found, for the one read of the marker after all the reads of limits. A call's reads are made
// one after another, so a plain field does.
type afterReads struct{ missing bool }

// GetLimit implements quota.Limits.
func (m *marked) GetLimit(ctx context.Context, r quota.LimitRequest) (quota.Limit, bool, error) {
	l, found, err := m.limits.GetLimit(ctx, r)
	if err != nil || found {
		return l, found, err
	}
	if after, ok := ctx.Value(afterKey{}).(*afterReads); ok {
		after.missing = true
		return l, false, nil
	}
	if err := m.check(ctx); err != nil {
		return quota.Limit{}, false, err
	}
	return l, false, nil
}

// afterUsage makes Usage, which reads a limit for each of its meters and answers only when all are read, read the marker once: after
// them, when any was missing. It goes inside the budget's interceptor. An answer that cannot be trusted is not given: the call is
// unavailable, as for a store that does not answer. failed is told why.
func (m *marked) afterUsage(store bounded, failed func(context.Context, quota.Event)) connect.Interceptor {
	return connect.UnaryInterceptorFunc(func(next connect.UnaryFunc) connect.UnaryFunc {
		return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
			if req.Spec().Procedure != quotav1alpha1connect.QuotaServiceUsageProcedure {
				return next(ctx, req)
			}
			after := &afterReads{}
			res, err := next(context.WithValue(ctx, afterKey{}, after), req)
			if err != nil || !after.missing {
				return res, err
			}
			if err := store.call(ctx, m.check); err != nil {
				product := ""
				if u, ok := req.Any().(interface{ GetProduct() string }); ok {
					product = u.GetProduct() // it has passed the Plan: the call before succeeded
				}
				failed(ctx, quota.Event{Call: quota.CallUsage, Product: product, Err: err})
				return nil, refusal.New(connect.CodeUnavailable, quotablock.ReasonStore, "")
			}
			return res, nil
		}
	})
}

// PutLimit implements quota.Limits.
func (m *marked) PutLimit(ctx context.Context, r quota.LimitRequest, l quota.Limit) error {
	if err := m.check(ctx); err != nil {
		return err
	}
	return m.limits.PutLimit(ctx, r, l)
}

// DeleteLimit implements quota.Limits.
func (m *marked) DeleteLimit(ctx context.Context, r quota.LimitRequest) error {
	if err := m.check(ctx); err != nil {
		return err
	}
	return m.limits.DeleteLimit(ctx, r)
}
