package quota

import (
	"context"
	"errors"
	"time"
)

// Counter is the store of quota's counters, and nothing else (docs/decisions/0004). Add is the shape of atoom's store port call Add
// with its idempotency key (atoom v0.16.0); Get is the port's Get. A customer's limit is not a counter: it is read and written through
// Limits, which the product supplies (docs/decisions/0006). Memory is the in-process Counter, and package atoomstore is the adapter to
// atoom's store port.
//
// Every call is a point read or write of one key. The interface has no scan and no query, and no implementation may need one: the
// role of a product over its counters is point reads and writes only (docs/decisions/0004).
//
// The contract below is what an implementation must hold. Its tests are package countertest, which Memory and atoomstore pass.
type Counter interface {
	// Add adds delta to the counter at key in one atomic write, and answers the counter after the add.
	//
	// The add is refused with ErrCeiling, and nothing is written, when the sum would pass ceiling. An absent or expired counter starts
	// from 0; expiresAt is read only when the counter is made. idemKey names the operation: an Add whose idemKey the counter has
	// already accepted, and still remembers, adds nothing and sets Replayed, even when the counter has since reached its ceiling.
	// The Total it answers is the total of the FIRST answer for that idemKey, the counter right after the first add, and not the
	// counter as it is now: an add of another key between the two calls does not change what the replay answers. Every implementation
	// holds this, as atoom's store does (docs/decisions/0004), so a replayed Decision says what the first attempt was told. A counter
	// remembers only its last N keys (atoom's store port: 128 by default for its memory driver, 16 for its DynamoDB driver, atoom
	// record 0044) and evicts the oldest; it never refuses an Add because the set is full, and a repeat of an evicted key counts again.
	// That is accepted: counters are approximate (docs/decisions/0002). delta is at least 1, ceiling at least 0 and idemKey is not empty.
	//
	// Any other error means the store did not answer, and says nothing about the counter.
	Add(ctx context.Context, key string, delta, ceiling int64, expiresAt time.Time, idemKey string) (AddResult, error)

	// Get reads the counter at key without adding to it, and says whether a live counter is there: an absent or expired counter is
	// (0, false, nil). It is a point read, and it is approximate like the counter itself (docs/decisions/0002).
	Get(ctx context.Context, key string) (total int64, found bool, err error)
}

// Items is a store of small items under a key, which ItemLimits turns into Limits. It is the part of the old Counter interface that
// held a customer's limit beside its counters, kept so that a product that wants its limits in the same store as its counters can
// still have that (docs/decisions/0006, amended 2026-12-11). Memory and atoomstore.Store implement it. It is not part of Counter, and
// Quota never asks a Counter for it: a Quota reads limits through Limits only.
//
// Every call is a point read or write of one key, and an implementation must not need a conditional transaction: PutItem and
// DeleteItem are one unconditional write each (docs/decisions/0004). Its tests are countertest.RunItems.
type Items interface {
	// PutItem writes value at key, replacing what is there. An item has no expiry: it stays until DeleteItem. key is not empty.
	// The keys of items and the keys of counters are disjoint by construction (docs/decisions/0004), so no call touches both.
	PutItem(ctx context.Context, key string, value []byte) error

	// GetItem reads the item at key, and says whether it exists. The caller must not change the bytes it gets.
	GetItem(ctx context.Context, key string) (value []byte, found bool, err error)

	// DeleteItem removes the item at key. Deleting an absent item is not an error.
	DeleteItem(ctx context.Context, key string) error
}

// AddResult is the answer of an Add that the counter accepted.
type AddResult struct {
	// Total is the counter after the add; for a replay, the counter after the first add of that idempotency key.
	Total int64
	// Replayed is true when idemKey had been accepted before, so that nothing was added.
	Replayed bool
}

var (
	// ErrCeiling is the refusal of an Add whose sum would pass the ceiling. It is the one error that says the counter answered.
	ErrCeiling = errors.New("quota: ceiling reached")

	// ErrInvalid is a call that breaks the contract of Counter, Limits or Admit: a bad delta, ceiling, key or id. It is a fault of the
	// caller, never a store failure, and no fail mode applies to it.
	ErrInvalid = errors.New("quota: invalid argument")
)
