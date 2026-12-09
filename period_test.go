package quota

import (
	"testing"
	"time"
)

func TestPeriod(t *testing.T) {
	plus2 := time.FixedZone("plus2", 2*3600)
	minus5 := time.FixedZone("minus5", -5*3600)
	tests := []struct {
		name    string
		period  Period
		at      time.Time
		wantKey string
		wantEnd time.Time
	}{
		{"month in the middle", PeriodMonth, time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC), "2026-12", time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)},
		{"month first instant", PeriodMonth, time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), "2026-12", time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)},
		{"month last instant", PeriodMonth, time.Date(2026, 12, 31, 23, 59, 59, 999999999, time.UTC), "2026-12", time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)},
		{"month next year", PeriodMonth, time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC), "2027-01", time.Date(2027, 2, 1, 0, 0, 0, 0, time.UTC)},
		{"february leap", PeriodMonth, time.Date(2028, 2, 29, 10, 0, 0, 0, time.UTC), "2028-02", time.Date(2028, 3, 1, 0, 0, 0, 0, time.UTC)},
		{"february common", PeriodMonth, time.Date(2027, 2, 28, 10, 0, 0, 0, time.UTC), "2027-02", time.Date(2027, 3, 1, 0, 0, 0, 0, time.UTC)},
		{"day in the middle", PeriodDay, time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC), "2026-12-10", time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC)},
		{"day at month end", PeriodDay, time.Date(2026, 12, 31, 23, 0, 0, 0, time.UTC), "2026-12-31", time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)},
		{"day at leap day", PeriodDay, time.Date(2028, 2, 28, 23, 0, 0, 0, time.UTC), "2028-02-28", time.Date(2028, 2, 29, 0, 0, 0, 0, time.UTC)},
		// A local time is converted to UTC first: 2026-12-31 23:30 at +02:00 is 21:30 UTC on the same day, but 2027-01-01 01:30 at
		// +02:00 is 2026-12-31 23:30 UTC.
		{"zone ahead falls back a day", PeriodDay, time.Date(2027, 1, 1, 1, 30, 0, 0, plus2), "2026-12-31", time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)},
		{"zone ahead falls back a month", PeriodMonth, time.Date(2027, 1, 1, 1, 30, 0, 0, plus2), "2026-12", time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)},
		{"zone behind moves on a day", PeriodDay, time.Date(2026, 12, 31, 20, 0, 0, 0, minus5), "2027-01-01", time.Date(2027, 1, 2, 0, 0, 0, 0, time.UTC)},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.period.Key(tc.at); got != tc.wantKey {
				t.Errorf("Key = %q, want %q", got, tc.wantKey)
			}
			end := tc.period.End(tc.at)
			if !end.Equal(tc.wantEnd) || end.Location() != time.UTC {
				t.Errorf("End = %v, want %v in UTC", end, tc.wantEnd)
			}
			if tc.period.Key(end) == tc.wantKey {
				t.Errorf("the instant End returns is still in period %q", tc.wantKey)
			}
			if tc.period.Key(end.Add(-time.Nanosecond)) != tc.wantKey {
				t.Errorf("the instant before End is not in period %q", tc.wantKey)
			}
		})
	}
}

func TestPeriodValid(t *testing.T) {
	for p, want := range map[Period]bool{PeriodMonth: true, PeriodDay: true, "": false, "week": false, "Month": false} {
		if got := p.Valid(); got != want {
			t.Errorf("Period(%q).Valid() = %v, want %v", string(p), got, want)
		}
	}
}

func TestUnknownPeriodPanics(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("Key of an unknown period did not panic")
		}
	}()
	Period("week").Key(time.Now())
}
