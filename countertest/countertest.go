// Package countertest holds a quota.Counter to the contract of the interface: the behavioural tests that quota.Memory passes and that
// every adapter to a store (atoomstore) must pass too. It is written over quota.Counter alone. RunItems holds a store of quota.Items,
// which ItemLimits turns into Limits, to its contract; the contract of Limits itself is package limitstest.
package countertest

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/truvity/quota"
)

// Run holds a Counter to the contract of the interface, one subtest for each rule. newCounter makes an empty counter for each subtest;
// the counters it makes must not share state. The expiry the tests give an add is a day from the real clock, so a store that checks
// expiry by its own clock needs no fake time.
func Run(t *testing.T, newCounter func(t *testing.T) quota.Counter) {
	ctx := context.Background()
	exp := time.Now().Add(24 * time.Hour)

	t.Run("starts from zero and adds", func(t *testing.T) {
		c := newCounter(t)
		for i, want := range []int64{1, 3, 8} {
			delta := []int64{1, 2, 5}[i]
			got, err := c.Add(ctx, "k", delta, 10, exp, string(rune('a'+i)))
			if err != nil || got.Total != want || got.Replayed {
				t.Fatalf("add %d: %+v, %v; want total %d", i, got, err, want)
			}
		}
	})
	t.Run("refuses at the ceiling and writes nothing", func(t *testing.T) {
		c := newCounter(t)
		if _, err := c.Add(ctx, "k", 9, 10, exp, "a"); err != nil {
			t.Fatal(err)
		}
		if _, err := c.Add(ctx, "k", 2, 10, exp, "b"); !errors.Is(err, quota.ErrCeiling) {
			t.Fatalf("over the ceiling: %v", err)
		}
		got, err := c.Add(ctx, "k", 1, 10, exp, "c")
		if err != nil || got.Total != 10 {
			t.Fatalf("after a refusal the counter is not 9: %+v, %v", got, err)
		}
	})
	t.Run("a ceiling of zero refuses everything", func(t *testing.T) {
		c := newCounter(t)
		if _, err := c.Add(ctx, "k", 1, 0, exp, "a"); !errors.Is(err, quota.ErrCeiling) {
			t.Fatalf("got %v", err)
		}
	})
	t.Run("a repeat of an id adds nothing, even at the ceiling", func(t *testing.T) {
		c := newCounter(t)
		if _, err := c.Add(ctx, "k", 5, 5, exp, "op-1"); err != nil {
			t.Fatal(err)
		}
		got, err := c.Add(ctx, "k", 5, 5, exp, "op-1")
		if err != nil || !got.Replayed || got.Total != 5 {
			t.Fatalf("repeat: %+v, %v", got, err)
		}
		if _, err := c.Add(ctx, "k", 1, 5, exp, "op-2"); !errors.Is(err, quota.ErrCeiling) {
			t.Fatalf("a new id at the ceiling: %v", err)
		}
	})
	t.Run("a replay answers the total of the first answer, not the counter now", func(t *testing.T) {
		c := newCounter(t)
		first, err := c.Add(ctx, "k", 2, 100, exp, "op-1")
		if err != nil || first.Total != 2 || first.Replayed {
			t.Fatalf("first add: %+v, %v", first, err)
		}
		// Other adds land between the first call and the replay: on this key, and on another key with the same id.
		if got, err := c.Add(ctx, "k", 3, 100, exp, "op-2"); err != nil || got.Total != 5 {
			t.Fatalf("second add: %+v, %v", got, err)
		}
		if _, err := c.Add(ctx, "other", 7, 100, exp, "op-1"); err != nil {
			t.Fatal(err)
		}
		got, err := c.Add(ctx, "k", 2, 100, exp, "op-1")
		if err != nil || !got.Replayed || got.Total != first.Total {
			t.Fatalf("replay of op-1: %+v, %v; want the first total %d, not the counter now (5)", got, err, first.Total)
		}
		again, err := c.Add(ctx, "k", 3, 100, exp, "op-2") // the later key keeps its own first total
		if err != nil || !again.Replayed || again.Total != 5 {
			t.Fatalf("replay of op-2: %+v, %v; want 5", again, err)
		}
		if n, ok, err := c.Get(ctx, "k"); err != nil || !ok || n != 5 {
			t.Fatalf("a replay counted: %d, %v, %v", n, ok, err)
		}
	})
	t.Run("an id counts once for one key, and again for another", func(t *testing.T) {
		c := newCounter(t)
		if _, err := c.Add(ctx, "k1", 1, 5, exp, "op"); err != nil {
			t.Fatal(err)
		}
		got, err := c.Add(ctx, "k2", 1, 5, exp, "op")
		if err != nil || got.Replayed || got.Total != 1 {
			t.Fatalf("same id, other key: %+v, %v", got, err)
		}
	})
	t.Run("a refused id is not remembered", func(t *testing.T) {
		c := newCounter(t)
		if _, err := c.Add(ctx, "k", 5, 5, exp, "a"); err != nil {
			t.Fatal(err)
		}
		if _, err := c.Add(ctx, "k", 1, 5, exp, "b"); !errors.Is(err, quota.ErrCeiling) {
			t.Fatal(err)
		}
		// The ceiling is the caller's per call, and may be raised; "b" was refused, so it is still new.
		got, err := c.Add(ctx, "k", 1, 6, exp, "b")
		if err != nil || got.Replayed || got.Total != 6 {
			t.Fatalf("retry after a raise: %+v, %v", got, err)
		}
	})
	t.Run("refuses a call that breaks the contract", func(t *testing.T) {
		c := newCounter(t)
		for name, f := range map[string]func() error{
			"delta 0":     func() error { _, err := c.Add(ctx, "k", 0, 5, exp, "a"); return err },
			"delta -1":    func() error { _, err := c.Add(ctx, "k", -1, 5, exp, "a"); return err },
			"ceiling -1":  func() error { _, err := c.Add(ctx, "k", 1, -1, exp, "a"); return err },
			"no idem key": func() error { _, err := c.Add(ctx, "k", 1, 5, exp, ""); return err },
			"empty key":   func() error { _, err := c.Add(ctx, "", 1, 5, exp, "a"); return err },
			"cancelled ctx": func() error {
				cc, cancel := context.WithCancel(ctx)
				cancel()
				_, err := c.Add(cc, "k", 1, 5, exp, "a")
				return err
			},
		} {
			if err := f(); err == nil || errors.Is(err, quota.ErrCeiling) {
				t.Errorf("%s: got %v", name, err)
			}
		}
	})
	t.Run("Get reads a counter without adding", func(t *testing.T) {
		c := newCounter(t)
		if n, ok, err := c.Get(ctx, "k"); err != nil || ok || n != 0 {
			t.Fatalf("absent counter: %d, %v, %v", n, ok, err)
		}
		if _, err := c.Add(ctx, "k", 3, 10, exp, "a"); err != nil {
			t.Fatal(err)
		}
		for range 2 { // a read changes nothing
			if n, ok, err := c.Get(ctx, "k"); err != nil || !ok || n != 3 {
				t.Fatalf("counter: %d, %v, %v", n, ok, err)
			}
		}
		if got, err := c.Add(ctx, "k", 1, 10, exp, "b"); err != nil || got.Total != 4 {
			t.Fatalf("add after reads: %+v, %v", got, err)
		}
	})
	t.Run("Get refuses a call that breaks the contract", func(t *testing.T) {
		c := newCounter(t)
		if _, _, err := c.Get(ctx, ""); err == nil {
			t.Error("empty key: no error")
		}
		cc, cancel := context.WithCancel(ctx)
		cancel()
		if _, _, err := c.Get(cc, "k"); err == nil {
			t.Error("cancelled ctx: no error")
		}
	})
	t.Run("a concurrent burst never passes the ceiling and loses no unit", func(t *testing.T) {
		c := newCounter(t)
		const callers, ceiling = 64, 40
		var admitted, refused atomic.Int64
		var wg sync.WaitGroup
		for i := range callers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, err := c.Add(ctx, "k", 1, ceiling, exp, fmt.Sprintf("op-%d", i))
				switch {
				case err == nil:
					admitted.Add(1)
				case errors.Is(err, quota.ErrCeiling):
					refused.Add(1)
				default:
					t.Errorf("unexpected: %v", err)
				}
			}()
		}
		wg.Wait()
		if admitted.Load() != ceiling || refused.Load() != callers-ceiling {
			t.Fatalf("admitted %d, refused %d; want %d and %d", admitted.Load(), refused.Load(), ceiling, callers-ceiling)
		}
	})
}

// ItemCounter is a Counter that also holds Items: the store of a product that keeps its limits beside its counters.
type ItemCounter interface {
	quota.Counter
	quota.Items
}

// RunItems holds the Items of a store to their contract, one subtest for each rule: put, get, overwrite, delete, and that an item
// changes no counter. newStore makes an empty store for each subtest; the stores it makes must not share state. Memory and
// atoomstore.Store pass it, and ItemLimits is only as good as they are.
func RunItems(t *testing.T, newStore func(t *testing.T) ItemCounter) {
	ctx := context.Background()
	exp := time.Now().Add(24 * time.Hour)

	t.Run("items: put, get, overwrite, delete", func(t *testing.T) {
		c := newStore(t)
		if v, ok, err := c.GetItem(ctx, "i"); err != nil || ok || v != nil {
			t.Fatalf("absent item: %q, %v, %v", v, ok, err)
		}
		if err := c.PutItem(ctx, "i", []byte("one")); err != nil {
			t.Fatal(err)
		}
		if v, ok, err := c.GetItem(ctx, "i"); err != nil || !ok || string(v) != "one" {
			t.Fatalf("item: %q, %v, %v", v, ok, err)
		}
		if err := c.PutItem(ctx, "i", []byte("two")); err != nil {
			t.Fatal(err)
		}
		if v, _, _ := c.GetItem(ctx, "i"); string(v) != "two" {
			t.Fatalf("overwrite: %q", v)
		}
		if err := c.DeleteItem(ctx, "i"); err != nil {
			t.Fatal(err)
		}
		if _, ok, err := c.GetItem(ctx, "i"); err != nil || ok {
			t.Fatalf("after delete: %v, %v", ok, err)
		}
		if err := c.DeleteItem(ctx, "i"); err != nil {
			t.Fatalf("deleting an absent item: %v", err)
		}
	})
	t.Run("an item changes no counter", func(t *testing.T) {
		c := newStore(t)
		if _, err := c.Add(ctx, "k", 2, 10, exp, "a"); err != nil {
			t.Fatal(err)
		}
		if err := c.PutItem(ctx, "i", []byte("x")); err != nil {
			t.Fatal(err)
		}
		if n, ok, _ := c.Get(ctx, "k"); !ok || n != 2 {
			t.Fatalf("counter after an item: %d, %v", n, ok)
		}
	})
	t.Run("items refuse a call that breaks the contract", func(t *testing.T) {
		c := newStore(t)
		cc, cancel := context.WithCancel(ctx)
		cancel()
		for name, f := range map[string]func() error{
			"put, empty key":     func() error { return c.PutItem(ctx, "", []byte("x")) },
			"get, empty key":     func() error { _, _, err := c.GetItem(ctx, ""); return err },
			"delete, empty key":  func() error { return c.DeleteItem(ctx, "") },
			"put, cancelled ctx": func() error { return c.PutItem(cc, "i", []byte("x")) },
			"get, cancelled ctx": func() error { _, _, err := c.GetItem(cc, "i"); return err },
			"delete, cancelled":  func() error { return c.DeleteItem(cc, "i") },
		} {
			if err := f(); err == nil {
				t.Errorf("%s: no error", name)
			}
		}
	})
}
