package quota

import (
	"fmt"
	"time"
)

// Period is the span a counter counts in. Every period is a calendar span in UTC, so that two replicas on two clocks and two time
// zones agree on the key.
type Period string

const (
	// PeriodMonth is a calendar month in UTC; its key is "2026-12".
	PeriodMonth Period = "month"
	// PeriodDay is a calendar day in UTC; its key is "2026-12-10".
	PeriodDay Period = "day"
)

// Valid reports whether p is a period quota knows.
func (p Period) Valid() bool { return p == PeriodMonth || p == PeriodDay }

// Key is the name of the period t falls in. It panics on a period that is not Valid; a Plan never holds one.
func (p Period) Key(t time.Time) string {
	t = t.UTC()
	switch p {
	case PeriodMonth:
		return t.Format("2006-01")
	case PeriodDay:
		return t.Format("2006-01-02")
	}
	panic(fmt.Sprintf("quota: unknown period %q", string(p)))
}

// End is the first instant after the period t falls in, in UTC. It panics on a period that is not Valid.
func (p Period) End(t time.Time) time.Time {
	t = t.UTC()
	switch p {
	case PeriodMonth:
		return time.Date(t.Year(), t.Month()+1, 1, 0, 0, 0, 0, time.UTC)
	case PeriodDay:
		return time.Date(t.Year(), t.Month(), t.Day()+1, 0, 0, 0, 0, time.UTC)
	}
	panic(fmt.Sprintf("quota: unknown period %q", string(p)))
}
