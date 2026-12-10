package quota

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

func TestMemoryContract(t *testing.T) {
	runCounterContract(t, func(*testing.T) Counter { return NewMemory() })
}

// fakeClock is a clock a test moves.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time          { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *fakeClock) Advance(d time.Duration) { c.mu.Lock(); defer c.mu.Unlock(); c.t = c.t.Add(d) }

func TestMemoryExpiry(t *testing.T) {
	ctx := context.Background()
	clock := &fakeClock{t: time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)}
	m := NewMemory().WithClock(clock.Now)
	exp := clock.Now().Add(time.Hour)

	if _, err := m.Add(ctx, "k", 5, 5, exp, "a"); err != nil {
		t.Fatal(err)
	}
	if n, ok := peek(m, "k"); !ok || n != 5 {
		t.Fatalf("Get = %d, %v", n, ok)
	}
	clock.Advance(time.Hour - time.Nanosecond)
	if _, err := m.Add(ctx, "k", 1, 5, exp, "b"); !errors.Is(err, ErrCeiling) {
		t.Fatalf("just before expiry: %v", err)
	}
	clock.Advance(time.Nanosecond)
	if _, ok := peek(m, "k"); ok {
		t.Fatal("an expired counter is still visible")
	}
	// An expired counter is absent: it starts from 0, and forgets the ids it had accepted.
	got, err := m.Add(ctx, "k", 1, 5, exp.Add(time.Hour), "a")
	if err != nil || got.Total != 1 || got.Replayed {
		t.Fatalf("after expiry: %+v, %v", got, err)
	}
}

func TestMemoryExpiryIsReadOnlyAtCreation(t *testing.T) {
	ctx := context.Background()
	clock := &fakeClock{t: time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)}
	m := NewMemory().WithClock(clock.Now)
	if _, err := m.Add(ctx, "k", 1, 5, clock.Now().Add(time.Hour), "a"); err != nil {
		t.Fatal(err)
	}
	// A later add names a much later expiry; the counter keeps the one it was made with.
	if _, err := m.Add(ctx, "k", 1, 5, clock.Now().Add(100*time.Hour), "b"); err != nil {
		t.Fatal(err)
	}
	clock.Advance(2 * time.Hour)
	if _, ok := peek(m, "k"); ok {
		t.Fatal("the later add moved the expiry")
	}
}

func TestMemoryOverflow(t *testing.T) {
	ctx := context.Background()
	m := NewMemory()
	const maxInt64 = 1<<63 - 1
	if _, err := m.Add(ctx, "k", maxInt64, maxInt64, time.Time{}, "a"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Add(ctx, "k", 1, maxInt64, time.Time{}, "b"); !errors.Is(err, ErrCeiling) {
		t.Fatalf("overflow: %v", err)
	}
}

func TestMemoryItemsAreCopied(t *testing.T) {
	ctx := context.Background()
	m := NewMemory()
	in := []byte("abc")
	if err := m.PutItem(ctx, "i", in); err != nil {
		t.Fatal(err)
	}
	in[0] = 'x'
	out, _, _ := m.GetItem(ctx, "i")
	if string(out) != "abc" {
		t.Fatalf("a change of the caller's bytes reached the store: %q", out)
	}
	out[0] = 'y'
	if again, _, _ := m.GetItem(ctx, "i"); string(again) != "abc" {
		t.Fatalf("a change of the bytes read reached the store: %q", again)
	}
}

func TestMemoryItemsDoNotExpire(t *testing.T) {
	ctx := context.Background()
	clock := &fakeClock{t: time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)}
	m := NewMemory().WithClock(clock.Now)
	if err := m.PutItem(ctx, "i", []byte("x")); err != nil {
		t.Fatal(err)
	}
	clock.Advance(10 * 365 * 24 * time.Hour)
	if _, ok, _ := m.GetItem(ctx, "i"); !ok {
		t.Fatal("an item expired")
	}
}

func TestMemoryGetHonoursExpiry(t *testing.T) {
	ctx := context.Background()
	clock := &fakeClock{t: time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)}
	m := NewMemory().WithClock(clock.Now)
	if _, err := m.Add(ctx, "k", 1, 5, clock.Now().Add(time.Hour), "a"); err != nil {
		t.Fatal(err)
	}
	clock.Advance(time.Hour)
	if n, ok, err := m.Get(ctx, "k"); err != nil || ok || n != 0 {
		t.Fatalf("an expired counter reads %d, %v, %v", n, ok, err)
	}
}

// A counter remembers its last N keys. N+1 distinct operations all count; the first one, retried then, has been evicted and counts
// again, and the newest N still replay. This is atoom's behaviour (record 0044) and is accepted, because counters are approximate.
func TestMemoryKeepsOnlyTheLastKeys(t *testing.T) {
	ctx := context.Background()
	exp := time.Now().Add(time.Hour)
	const n = 4
	m := NewMemory().WithKeyLimit(n)
	for i := 1; i <= n+1; i++ {
		got, err := m.Add(ctx, "k", 1, 100, exp, "op-"+itoa(i))
		if err != nil || got.Replayed || got.Total != int64(i) {
			t.Fatalf("op-%d: %+v, %v", i, got, err)
		}
	}
	// op-2 .. op-5 are remembered: a repeat adds nothing.
	for i := 2; i <= n+1; i++ {
		got, err := m.Add(ctx, "k", 1, 100, exp, "op-"+itoa(i))
		if err != nil || !got.Replayed || got.Total != n+1 {
			t.Fatalf("repeat of op-%d: %+v, %v", i, got, err)
		}
	}
	// op-1 was evicted when op-5 arrived: it counts again, and is never refused for want of room.
	got, err := m.Add(ctx, "k", 1, 100, exp, "op-1")
	if err != nil || got.Replayed || got.Total != n+2 {
		t.Fatalf("repeat of the evicted op-1: %+v, %v", got, err)
	}
}

func TestMemoryKeyLimitDefaultAndFloor(t *testing.T) {
	ctx := context.Background()
	exp := time.Now().Add(time.Hour)
	if DefaultKeyLimit != 128 {
		t.Fatalf("DefaultKeyLimit = %d", DefaultKeyLimit)
	}
	m := NewMemory()
	for i := 1; i <= DefaultKeyLimit+1; i++ {
		if _, err := m.Add(ctx, "k", 1, 1000, exp, "op-"+itoa(i)); err != nil {
			t.Fatal(err)
		}
	}
	if got, _ := m.Add(ctx, "k", 1, 1000, exp, "op-1"); got.Replayed {
		t.Error("op-1 is remembered past 128 keys")
	}
	if got, _ := m.Add(ctx, "k", 1, 1000, exp, "op-"+itoa(DefaultKeyLimit+1)); !got.Replayed {
		t.Error("the newest key is forgotten")
	}
	one := NewMemory().WithKeyLimit(0) // at least 1
	if _, err := one.Add(ctx, "k", 1, 10, exp, "a"); err != nil {
		t.Fatal(err)
	}
	if got, _ := one.Add(ctx, "k", 1, 10, exp, "a"); !got.Replayed {
		t.Error("a limit of 1 forgot the only key")
	}
}

// Through Admit: the same, for a retry inside IDMaxAge whose key has been evicted by later operations.
func TestAdmitRetryWithAnEvictedKeyCountsAgain(t *testing.T) {
	ctx := context.Background()
	mem := NewMemory().WithClock(func() time.Time { return testNow }).WithKeyLimit(3)
	q := newTestQuota(t, mem)
	for i := 1; i <= 4; i++ {
		if d, err := q.Admit(ctx, create("op-"+itoa(i))); err != nil || !d.Allowed() || d.Replayed {
			t.Fatalf("op-%d: %+v, %v", i, d, err)
		}
	}
	d, err := q.Admit(ctx, create("op-1"))
	if err != nil || !d.Allowed() || d.Replayed || d.Total != 5 {
		t.Fatalf("retry of an evicted operation: %+v, %v", d, err)
	}
}
