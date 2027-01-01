package service

import (
	"bytes"
	"context"
	"errors"
	"sync/atomic"
	"time"

	"github.com/truvity/quota"
)

// No limit means the Plan's ceiling, so a lost or a wrong table of limits must not look healthy (record 0011). init-limits writes one
// item, the marker, and without it the limits' store counts as a store that does not answer.
//
// atom's item port reads one item in a call, so the marker cannot be read together with a limit. Instead it is read at the start, and then
// every markerEvery by one goroutine; a question costs no call for it. So a store that is emptied while the service runs is noticed
// after at most markerEvery and the time of one read. When the reads of the marker fail, the last good one counts for markerStale and no
// longer. Inside that gap an emptied store answers "no limit". SetLimit and DeleteLimit, which are rare, read the marker each time.
const (
	// markerKey is no limit's key: a limit's key starts with "limit/" and has five parts (quota.LimitKey), and a counter's has four.
	markerKey   = "quota-service/limits-marker"
	markerValue = `{"kind":"QuotaLimitsMarker"}`

	markerEvery   = time.Second
	markerTimeout = time.Second
	markerStale   = 3 * time.Second
)

// errNoMarker is a store of limits that cannot be trusted.
var errNoMarker = errors.New("quota-service: the limits store has no marker (quota-service init-limits writes it)")

// readMarker says whether the marker is in items.
func readMarker(ctx context.Context, items quota.Items) (bool, error) {
	v, found, err := items.GetItem(ctx, markerKey)
	if err != nil {
		return false, err
	}
	return found && bytes.Equal(v, []byte(markerValue)), nil
}

// writeMarker writes the marker; writing it again changes nothing.
func writeMarker(ctx context.Context, items quota.Items) error {
	return items.PutItem(ctx, markerKey, []byte(markerValue))
}

// marked is the limits of a store that has the marker.
type marked struct {
	items  quota.Items
	limits quota.Limits
	// seen is when the marker was last read and found; nil when it never was, or the last answer was that it is not there.
	seen atomic.Pointer[time.Time]
	// missing, when set, is told that a read found no marker.
	missing func()
}

var _ quota.Limits = (*marked)(nil)

func newMarked(items quota.Items) *marked {
	return &marked{items: items, limits: quota.ItemLimits(items)}
}

// check reads the marker and remembers the answer. A read that fails changes nothing: the last good one grows old.
func (m *marked) check(ctx context.Context) error {
	began := time.Now()
	present, err := readMarker(ctx, m.items)
	switch {
	case err != nil:
		return err
	case present:
		m.seen.Store(&began)
		return nil
	}
	m.seen.Store(nil)
	if m.missing != nil {
		m.missing()
	}
	return errNoMarker
}

func (m *marked) checkWithin(ctx context.Context) {
	own, cancel := context.WithTimeout(ctx, markerTimeout)
	defer cancel()
	_ = m.check(own) // a question that follows finds the state; the log of the questions says it
}

// watch checks the marker every markerEvery until ctx ends.
func (m *marked) watch(ctx context.Context) {
	t := time.NewTicker(markerEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			m.checkWithin(ctx)
		}
	}
}

func (m *marked) trusted() bool {
	t := m.seen.Load()
	return t != nil && time.Since(*t) < markerStale
}

// GetLimit implements quota.Limits.
func (m *marked) GetLimit(ctx context.Context, r quota.LimitRequest) (quota.Limit, bool, error) {
	l, found, err := m.limits.GetLimit(ctx, r)
	if err == nil && !m.trusted() {
		return quota.Limit{}, false, errNoMarker
	}
	return l, found, err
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
