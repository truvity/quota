// Package limitstest holds a quota.Limits to the contract of the interface: the behavioural tests that quota.MemoryLimits and
// quota.ItemLimits pass and that the product's own implementation must pass too (docs/decisions/0006, amended 2026-12-11). A product
// keeps its customers' limits in its own database and writes a Limits over it; this kit tells it whether the implementation is what
// quota expects. It is written over quota.Limits alone.
//
// The kit holds the interface and nothing about the product's tables: it makes no assumption about how a limit is stored, only that a
// limit put is the limit got, whole, and that the four parts of a request are the identity of a limit. Quota itself checks the request
// (the Plan holds the meter, the scope is the line's, the ceiling is in bounds), so the kit gives a Limits well-formed requests only.
package limitstest

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/truvity/quota"
)

var (
	// at is a time with a whole number of milliseconds, the precision that Limits promises to keep.
	at       = time.Date(2026, 12, 10, 9, 30, 0, 123_000_000, time.UTC)
	validAt  = time.Date(2027, 1, 1, 0, 0, 0, 500_000_000, time.UTC)
	baseline = quota.LimitRequest{Product: "kit", Scope: quota.ScopeCustomer, ScopeID: "cust-1", Meter: "kit.closed"}
)

// Run holds a Limits to the contract of the interface, one subtest for each rule. newLimits makes an empty Limits for each subtest;
// the ones it makes must not share state.
func Run(t *testing.T, newLimits func(t *testing.T) quota.Limits) {
	ctx := context.Background()

	t.Run("an absent limit is not found", func(t *testing.T) {
		l := newLimits(t)
		got, found, err := l.GetLimit(ctx, baseline)
		if err != nil || found || got != (quota.Limit{}) {
			t.Fatalf("absent limit: %+v, %v, %v", got, found, err)
		}
	})
	t.Run("a limit put is the limit got", func(t *testing.T) {
		l := newLimits(t)
		if err := l.PutLimit(ctx, baseline, quota.Limit{Ceiling: 7, UpdatedAt: at}); err != nil {
			t.Fatal(err)
		}
		for range 2 { // a read changes nothing
			got, found, err := l.GetLimit(ctx, baseline)
			if err != nil || !found {
				t.Fatalf("get: %+v, %v, %v", got, found, err)
			}
			if got.Ceiling != 7 || !got.UpdatedAt.Equal(at) || !got.ValidFrom.IsZero() {
				t.Fatalf("got %+v; want ceiling 7, updated at %s and no valid from", got, at)
			}
		}
	})
	t.Run("valid from is kept, and it is an instant", func(t *testing.T) {
		l := newLimits(t)
		zone := time.FixedZone("plus-one", 3600)
		if err := l.PutLimit(ctx, baseline, quota.Limit{Ceiling: 3, UpdatedAt: at.In(zone), ValidFrom: validAt.In(zone)}); err != nil {
			t.Fatal(err)
		}
		got, found, err := l.GetLimit(ctx, baseline)
		if err != nil || !found || !got.ValidFrom.Equal(validAt) || !got.UpdatedAt.Equal(at) {
			t.Fatalf("got %+v, %v, %v; want valid from %s and updated at %s", got, found, err, validAt, at)
		}
	})
	t.Run("a limit is returned whether or not it is in force", func(t *testing.T) {
		l := newLimits(t)
		future := time.Now().Add(100 * 24 * time.Hour).Truncate(time.Millisecond)
		if err := l.PutLimit(ctx, baseline, quota.Limit{Ceiling: 9, UpdatedAt: at, ValidFrom: future}); err != nil {
			t.Fatal(err)
		}
		got, found, err := l.GetLimit(ctx, baseline)
		if err != nil || !found || got.Ceiling != 9 || got.InForce(time.Now()) {
			t.Fatalf("got %+v, %v, %v; want a limit that is not in force yet", got, found, err)
		}
	})
	t.Run("a put replaces the limit whole", func(t *testing.T) {
		l := newLimits(t)
		if err := l.PutLimit(ctx, baseline, quota.Limit{Ceiling: 5, UpdatedAt: at, ValidFrom: validAt}); err != nil {
			t.Fatal(err)
		}
		later := at.Add(time.Hour)
		if err := l.PutLimit(ctx, baseline, quota.Limit{Ceiling: 8, UpdatedAt: later}); err != nil {
			t.Fatal(err)
		}
		got, found, err := l.GetLimit(ctx, baseline)
		if err != nil || !found || got.Ceiling != 8 || !got.UpdatedAt.Equal(later) || !got.ValidFrom.IsZero() {
			t.Fatalf("got %+v, %v, %v; want ceiling 8, no valid from (the earlier one is gone)", got, found, err)
		}
	})
	t.Run("the bounds of a ceiling are kept", func(t *testing.T) {
		l := newLimits(t)
		for i, c := range []int64{0, 1, quota.MaxCeiling} {
			r := baseline
			r.Meter = fmt.Sprintf("kit.bound-%d", i)
			if err := l.PutLimit(ctx, r, quota.Limit{Ceiling: c, UpdatedAt: at}); err != nil {
				t.Fatalf("put %d: %v", c, err)
			}
			if got, found, err := l.GetLimit(ctx, r); err != nil || !found || got.Ceiling != c {
				t.Fatalf("ceiling %d: got %+v, %v, %v", c, got, found, err)
			}
		}
	})
	t.Run("delete removes the limit, and deleting nothing is fine", func(t *testing.T) {
		l := newLimits(t)
		if err := l.DeleteLimit(ctx, baseline); err != nil {
			t.Fatalf("deleting an absent limit: %v", err)
		}
		if err := l.PutLimit(ctx, baseline, quota.Limit{Ceiling: 4, UpdatedAt: at}); err != nil {
			t.Fatal(err)
		}
		if err := l.DeleteLimit(ctx, baseline); err != nil {
			t.Fatal(err)
		}
		if got, found, err := l.GetLimit(ctx, baseline); err != nil || found {
			t.Fatalf("after delete: %+v, %v, %v", got, found, err)
		}
		if err := l.DeleteLimit(ctx, baseline); err != nil {
			t.Fatalf("a second delete: %v", err)
		}
		// A limit put again after a delete is there again.
		if err := l.PutLimit(ctx, baseline, quota.Limit{Ceiling: 6, UpdatedAt: at}); err != nil {
			t.Fatal(err)
		}
		if got, found, err := l.GetLimit(ctx, baseline); err != nil || !found || got.Ceiling != 6 {
			t.Fatalf("after put again: %+v, %v, %v", got, found, err)
		}
	})
	t.Run("the four parts of a request are the identity of a limit", func(t *testing.T) {
		l := newLimits(t)
		variants := map[string]quota.LimitRequest{
			"baseline":      baseline,
			"product":       {Product: "other", Scope: baseline.Scope, ScopeID: baseline.ScopeID, Meter: baseline.Meter},
			"scope":         {Product: baseline.Product, Scope: quota.ScopeOrganization, ScopeID: baseline.ScopeID, Meter: baseline.Meter},
			"scope id":      {Product: baseline.Product, Scope: baseline.Scope, ScopeID: "cust-2", Meter: baseline.Meter},
			"meter":         {Product: baseline.Product, Scope: baseline.Scope, ScopeID: baseline.ScopeID, Meter: "kit.open"},
			"id like meter": {Product: baseline.Product, Scope: baseline.Scope, ScopeID: "kit.closed", Meter: "cust-1"},
		}
		ceiling := int64(10)
		want := map[string]int64{}
		for name, r := range variants {
			ceiling++
			want[name] = ceiling
			if err := l.PutLimit(ctx, r, quota.Limit{Ceiling: ceiling, UpdatedAt: at}); err != nil {
				t.Fatalf("put %s: %v", name, err)
			}
		}
		for name, r := range variants {
			if got, found, err := l.GetLimit(ctx, r); err != nil || !found || got.Ceiling != want[name] {
				t.Fatalf("%s: got %+v, %v, %v; want ceiling %d (another request's limit leaked in)", name, got, found, err, want[name])
			}
		}
		if err := l.DeleteLimit(ctx, variants["meter"]); err != nil {
			t.Fatal(err)
		}
		for name, r := range variants {
			_, found, err := l.GetLimit(ctx, r)
			if err != nil || found != (name != "meter") {
				t.Fatalf("after deleting the meter's limit, %s: found %v, %v", name, found, err)
			}
		}
	})
	t.Run("a call with a cancelled context fails and changes nothing", func(t *testing.T) {
		l := newLimits(t)
		cc, cancel := context.WithCancel(ctx)
		cancel()
		if err := l.PutLimit(cc, baseline, quota.Limit{Ceiling: 2, UpdatedAt: at}); err == nil {
			t.Error("put with a cancelled context: no error")
		}
		if _, _, err := l.GetLimit(cc, baseline); err == nil {
			t.Error("get with a cancelled context: no error")
		}
		if err := l.DeleteLimit(cc, baseline); err == nil {
			t.Error("delete with a cancelled context: no error")
		}
		if got, found, err := l.GetLimit(ctx, baseline); err != nil || found {
			t.Fatalf("a cancelled put wrote: %+v, %v, %v", got, found, err)
		}
		if err := l.PutLimit(ctx, baseline, quota.Limit{Ceiling: 2, UpdatedAt: at}); err != nil {
			t.Fatal(err)
		}
		if err := l.DeleteLimit(cc, baseline); err == nil {
			t.Error("delete with a cancelled context: no error")
		}
		if _, found, err := l.GetLimit(ctx, baseline); err != nil || !found {
			t.Fatalf("a cancelled delete removed the limit: %v, %v", found, err)
		}
	})
	t.Run("concurrent writers of different limits lose none", func(t *testing.T) {
		l := newLimits(t)
		const writers = 32
		var wg sync.WaitGroup
		for i := range writers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				r := baseline
				r.ScopeID = fmt.Sprintf("cust-%d", i)
				if err := l.PutLimit(ctx, r, quota.Limit{Ceiling: int64(i), UpdatedAt: at}); err != nil {
					t.Errorf("put %d: %v", i, err)
				}
			}()
		}
		wg.Wait()
		for i := range writers {
			r := baseline
			r.ScopeID = fmt.Sprintf("cust-%d", i)
			if got, found, err := l.GetLimit(ctx, r); err != nil || !found || got.Ceiling != int64(i) {
				t.Fatalf("limit %d: %+v, %v, %v", i, got, found, err)
			}
		}
	})
}
