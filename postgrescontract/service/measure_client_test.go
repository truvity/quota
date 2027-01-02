//go:build measure

package service_test

import (
	"os"
	"strings"
	"testing"

	"github.com/truvity/quota/client"
)

// The numbers of a burst through the thin client, with its default times, for the record of a run. Nothing is asserted about time:
// read them together with the load of the machine.
func TestMeasureClientFiftyAtOnce(t *testing.T) {
	load, _ := os.ReadFile("/proc/loadavg")
	t.Logf("load before: %s", strings.TrimSpace(string(load)))
	s := newStack(t, asInstalled)
	f := newFront(t, s.a, s.b)
	c, probe := s.good(t, f.addr), s.good(t, f.addr)
	probe.limit(t, meterClosed, "c1", 1_000_000)
	const rounds = 20
	for range rounds {
		c.atOnce(t, 50, meterClosed, "c1")
	}
	got := hear(c.seen())
	t.Logf("%d rounds of 50 at once: %v, repeats %d, alerts %d, slowest %s, connections %d, counted %d",
		rounds, got.reasons, got.repeats, got.alerts, got.slowest, f.accepted.Load(), probe.count(t, meterClosed, "c1"))
	if got.reasons[client.ReasonFault] != 0 {
		t.Errorf("a fault: %v", got.reasons)
	}
}
