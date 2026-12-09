package quota

import (
	"context"
	"errors"
	"time"
)

// Counter is the counter store, as quota needs it. It is the shape of atoom's store port call Add plus an idempotency key, which
// atoom is adding to the port (a change in review there); the adapter to atoom's store port is written when atoom releases it.
//
// TODO: adapter over the store port of github.com/truvity/atoom/store (drivers dynamodb and memory): Counter.Add becomes one
// ItemService.Add call, with the idempotency key as the call's own field. The contract below is what the adapter must hold. The tests of
// it, runCounterContract in counter_contract_test.go, are written over Counter alone; they move to an importable package when the
// adapter exists, and run against it and against atoom's DynamoDB Local.
type Counter interface {
	// Add adds delta to the counter at key in one atomic write, and answers the counter after the add.
	//
	// The add is refused with ErrCeiling, and nothing is written, when the sum would pass ceiling. An absent or expired counter starts
	// from 0; expiresAt is read only when the counter is made. idemKey names the operation: an Add whose idemKey the counter has
	// already accepted adds nothing, answers the counter as it is, and sets Replayed, even when the counter has since reached its
	// ceiling. delta is at least 1, ceiling at least 0 and idemKey is not empty.
	//
	// Any other error means the store did not answer, and says nothing about the counter.
	Add(ctx context.Context, key string, delta, ceiling int64, expiresAt time.Time, idemKey string) (AddResult, error)
}

// AddResult is the answer of an Add that the counter accepted.
type AddResult struct {
	// Total is the counter after the add; for a replay, the counter as it is now.
	Total int64
	// Replayed is true when idemKey had been accepted before, so that nothing was added.
	Replayed bool
}

var (
	// ErrCeiling is the refusal of an Add whose sum would pass the ceiling. It is the one error that says the counter answered.
	ErrCeiling = errors.New("quota: ceiling reached")

	// ErrInvalid is a call that breaks the contract of Counter or of Admit: a bad delta, ceiling, key or id. It is a fault of the
	// caller, never a store failure, and no fail mode applies to it.
	ErrInvalid = errors.New("quota: invalid argument")
)
