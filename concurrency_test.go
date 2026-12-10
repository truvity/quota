package quota

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type tally struct{ admitted, replayed, refused, other atomic.Int64 }

func (c *tally) record(d Decision, err error) {
	switch {
	case err != nil:
		c.other.Add(1)
	case d.Outcome == OutcomeAdmitted && d.Replayed:
		c.replayed.Add(1)
	case d.Outcome == OutcomeAdmitted:
		c.admitted.Add(1)
	case d.Outcome == OutcomeExhausted:
		c.refused.Add(1)
	default:
		c.other.Add(1)
	}
}

// burst releases n goroutines at once, so that the calls overlap as much as the scheduler lets them.
func burst(n int, f func(i int)) {
	var ready, done sync.WaitGroup
	gate := make(chan struct{})
	for i := range n {
		ready.Add(1)
		done.Add(1)
		go func() {
			defer done.Done()
			ready.Done()
			<-gate
			f(i)
		}()
	}
	ready.Wait()
	close(gate)
	done.Wait()
}

// The acceptance test of step 2 of the plan, over the in-memory counter: a burst of 8 creates at 99 of 100 admits exactly one.
func TestBurstOf8At99Of100AdmitsExactlyOne(t *testing.T) {
	for round := range 200 {
		mem := NewMemory().WithClock(func() time.Time { return testNow })
		q := newTestQuota(t, mem)
		ctx := context.Background()
		r := create("seed")
		r.Amount = 99
		if d, err := q.Admit(ctx, r); err != nil || !d.Allowed() {
			t.Fatalf("seed: %+v, %v", d, err)
		}

		var c tally
		burst(8, func(i int) { c.record(q.Admit(ctx, create(fmt.Sprintf("op-%d", i)))) })

		if c.admitted.Load() != 1 || c.refused.Load() != 7 || c.replayed.Load() != 0 || c.other.Load() != 0 {
			t.Fatalf("round %d: admitted %d, refused %d, replayed %d, other %d; want 1, 7, 0, 0",
				round, c.admitted.Load(), c.refused.Load(), c.replayed.Load(), c.other.Load())
		}
		if n, _ := peek(mem, "url-shortener/cust-1/links.created/2026-12"); n != 100 {
			t.Fatalf("round %d: counter %d, want 100", round, n)
		}
	}
}

func TestManyCallersAdmitExactlyTheCeiling(t *testing.T) {
	ctx := context.Background()
	mem := NewMemory().WithClock(func() time.Time { return testNow })
	q := newTestQuota(t, mem)

	var c tally
	burst(1000, func(i int) { c.record(q.Admit(ctx, create(fmt.Sprintf("op-%d", i)))) })

	if c.admitted.Load() != 100 || c.refused.Load() != 900 || c.other.Load() != 0 {
		t.Fatalf("admitted %d, refused %d, other %d; want 100, 900, 0", c.admitted.Load(), c.refused.Load(), c.other.Load())
	}
	if n, _ := peek(mem, "url-shortener/cust-1/links.created/2026-12"); n != 100 {
		t.Fatalf("counter %d, want 100", n)
	}
}

func TestConcurrentRepeatsOfOneOperationCountOnce(t *testing.T) {
	ctx := context.Background()
	mem := NewMemory().WithClock(func() time.Time { return testNow })
	q := newTestQuota(t, mem)

	var c tally
	burst(50, func(int) { c.record(q.Admit(ctx, create("one-operation"))) })

	if c.admitted.Load() != 1 || c.replayed.Load() != 49 || c.refused.Load() != 0 || c.other.Load() != 0 {
		t.Fatalf("admitted %d, replayed %d, refused %d, other %d; want 1, 49, 0, 0", c.admitted.Load(), c.replayed.Load(), c.refused.Load(), c.other.Load())
	}
	if n, _ := peek(mem, "url-shortener/cust-1/links.created/2026-12"); n != 1 {
		t.Fatalf("counter %d, want 1", n)
	}
}

// 150 operations, each tried twice at once: the ceiling holds, and each admitted operation counts once.
func TestConcurrentRetriesNearTheCeiling(t *testing.T) {
	ctx := context.Background()
	mem := NewMemory().WithClock(func() time.Time { return testNow })
	q := newTestQuota(t, mem)

	var c tally
	var mu sync.Mutex
	won := map[string]int{}
	burst(300, func(i int) {
		id := fmt.Sprintf("op-%d", i%150)
		d, err := q.Admit(ctx, create(id))
		c.record(d, err)
		if err == nil && d.Allowed() {
			mu.Lock()
			won[id]++
			mu.Unlock()
		}
	})
	if c.other.Load() != 0 {
		t.Fatalf("other %d", c.other.Load())
	}
	n, _ := peek(mem, "url-shortener/cust-1/links.created/2026-12")
	if n > 100 || n != int64(len(won)) {
		t.Fatalf("counter %d, distinct admitted operations %d; want equal and at most 100", n, len(won))
	}
}
