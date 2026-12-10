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
