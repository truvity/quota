package atoomstore

import (
	"context"
	"fmt"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/truvity/atoom/common/refusal"
	storev1alpha1 "github.com/truvity/atoom/store/gen/atoom/store/v1alpha1"
	"github.com/truvity/atoom/store/gen/atoom/store/v1alpha1/storev1alpha1connect"

	"github.com/truvity/quota"
)

const (
	maxKeyBytes     = 512 // the longest key of the store port
	maxIdemKeyBytes = 64  // the longest idempotency key of the store port

	// reasonCeiling is the reason of the refusal of an Add whose sum would pass its ceiling (store port, "Refusals").
	reasonCeiling = "ceiling"
)

// Store is a quota.Counter, and quota.Items, over a client of atoom's store port. It holds no state and is safe for concurrent use as
// far as its client is. Its Items are for quota.ItemLimits, which a product uses only when it keeps its limits beside its counters.
type Store struct {
	client storev1alpha1connect.ItemServiceClient
}

var (
	_ quota.Counter = (*Store)(nil)
	_ quota.Items   = (*Store)(nil)
)

// New returns the Counter of a client of the store port. The client should be made with call.ClientOptions() of atoom's common library,
// so that the deadline and the correlation id of a call reach the driver. Call Check once at start to hold the driver to what quota
// needs.
func New(client storev1alpha1connect.ItemServiceClient) (*Store, error) {
	if client == nil {
		return nil, fmt.Errorf("%w: no client of the store port", quota.ErrInvalid)
	}
	return &Store{client: client}, nil
}

// Check asks the driver what it offers and refuses one that cannot serve quota: it must serve Add (counter) and the idempotency key of
// Add (counter_idempotent). A driver that does not answer Capabilities is refused as well: it may predate the idempotency key and would
// count a repeat twice (store port, "Capabilities"). Check is for the start of a host; it is not part of the Counter contract.
func (s *Store) Check(ctx context.Context) error {
	res, err := s.client.Capabilities(ctx, connect.NewRequest(&storev1alpha1.CapabilitiesRequest{}))
	if err != nil {
		return fmt.Errorf("atoomstore: capabilities: %w", err)
	}
	m := res.Msg
	switch {
	case !m.GetCounter():
		return fmt.Errorf("atoomstore: the driver %q does not serve counters", m.GetStore())
	case !m.GetCounterIdempotent():
		return fmt.Errorf("atoomstore: the driver %q does not serve the idempotency key of Add", m.GetStore())
	}
	return nil
}

// Add implements quota.Counter: one ItemService.Add. A repeat of an idempotency key is answered by the store with the counter and
// the Replayed mark of the first answer.
func (s *Store) Add(ctx context.Context, key string, delta, ceiling int64, expiresAt time.Time, idemKey string) (quota.AddResult, error) {
	if err := ctx.Err(); err != nil {
		return quota.AddResult{}, err
	}
	switch {
	case delta < 1:
		return quota.AddResult{}, fmt.Errorf("%w: delta %d is below 1", quota.ErrInvalid, delta)
	case ceiling < 0:
		return quota.AddResult{}, fmt.Errorf("%w: ceiling %d is below 0", quota.ErrInvalid, ceiling)
	case idemKey == "":
		return quota.AddResult{}, fmt.Errorf("%w: idempotency key is empty", quota.ErrInvalid)
	case len(idemKey) > maxIdemKeyBytes || !printable(idemKey):
		return quota.AddResult{}, fmt.Errorf("%w: idempotency key is not 1 to %d bytes of printable ASCII without a space", quota.ErrInvalid, maxIdemKeyBytes)
	}
	if err := checkKey(key); err != nil {
		return quota.AddResult{}, err
	}
	req := &storev1alpha1.AddRequest{Key: []byte(key), Delta: delta, Ceiling: ceiling, IdempotencyKey: idemKey}
	if !expiresAt.IsZero() {
		req.ExpiresAt = timestamppb.New(expiresAt)
	}
	res, err := s.client.Add(ctx, connect.NewRequest(req))
	if err != nil {
		if connect.CodeOf(err) == connect.CodeResourceExhausted {
			if reason, _ := refusal.Reason(err); reason == reasonCeiling {
				return quota.AddResult{}, quota.ErrCeiling
			}
		}
		return quota.AddResult{}, mapErr("add", err)
	}
	return quota.AddResult{Total: res.Msg.GetCounter(), Replayed: res.Msg.GetReplayed()}, nil
}

// Get implements quota.Counter: one ItemService.Get, answering the counter of the item. The read is linearizable, so a counter read
// right after an add sees it (on DynamoDB, a strongly consistent read).
func (s *Store) Get(ctx context.Context, key string) (int64, bool, error) {
	it, found, err := s.get(ctx, "get", key)
	if err != nil || !found {
		return 0, false, err
	}
	return it.GetCounter(), true, nil
}

// GetItem implements quota.Items: one ItemService.Get, answering the value of the item.
func (s *Store) GetItem(ctx context.Context, key string) ([]byte, bool, error) {
	it, found, err := s.get(ctx, "get item", key)
	if err != nil || !found {
		return nil, false, err
	}
	v := it.GetValue()
	if v == nil {
		v = []byte{}
	}
	return v, true, nil
}

func (s *Store) get(ctx context.Context, op, key string) (*storev1alpha1.DriverItem, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	if err := checkKey(key); err != nil {
		return nil, false, err
	}
	res, err := s.client.Get(ctx, connect.NewRequest(&storev1alpha1.ItemGetRequest{Key: []byte(key), Linearizable: true}))
	if err != nil {
		if connect.CodeOf(err) == connect.CodeNotFound {
			return nil, false, nil // an absent or expired item
		}
		return nil, false, mapErr(op, err)
	}
	return res.Msg.GetItem(), true, nil
}

// PutItem implements quota.Items: one Transact with one put, no condition, no expiry, no index and no change-log row.
func (s *Store) PutItem(ctx context.Context, key string, value []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := checkKey(key); err != nil {
		return err
	}
	return s.transact(ctx, "put item", &storev1alpha1.TransactRequest{
		Puts: []*storev1alpha1.Put{{Key: []byte(key), Value: value}},
	})
}

// DeleteItem implements quota.Items: one Transact with one delete and no condition. The store does not refuse the delete of an
// absent key.
func (s *Store) DeleteItem(ctx context.Context, key string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := checkKey(key); err != nil {
		return err
	}
	return s.transact(ctx, "delete item", &storev1alpha1.TransactRequest{
		Deletes: []*storev1alpha1.Delete{{Key: []byte(key)}},
	})
}

// transact is the only place that sends a Transact, and it holds the rule of the package: no condition, and exactly one write. A
// request that breaks it is a bug of this package and is never sent.
func (s *Store) transact(ctx context.Context, op string, req *storev1alpha1.TransactRequest) error {
	if n := len(req.GetConditions()); n != 0 {
		return fmt.Errorf("atoomstore: %s: internal error: a transaction with %d conditions is never sent (it needs dynamodb:ConditionCheckItem)", op, n)
	}
	if n := len(req.GetPuts()) + len(req.GetDeletes()); n != 1 {
		return fmt.Errorf("atoomstore: %s: internal error: a transaction with %d writes is never sent", op, n)
	}
	if _, err := s.client.Transact(ctx, connect.NewRequest(req)); err != nil {
		return mapErr(op, err)
	}
	return nil
}

// checkKey refuses what the store would refuse as a bad address, before the call: a key is 1 to 512 bytes of printable ASCII without a
// space. A failure here is the caller's fault and never a store failure.
func checkKey(key string) error {
	switch {
	case key == "":
		return fmt.Errorf("%w: key is empty", quota.ErrInvalid)
	case len(key) > maxKeyBytes || !printable(key):
		return fmt.Errorf("%w: key is not 1 to %d bytes of printable ASCII without a space", quota.ErrInvalid, maxKeyBytes)
	}
	return nil
}

func printable(s string) bool {
	for i := range len(s) {
		if s[i] < 0x21 || s[i] > 0x7e {
			return false
		}
	}
	return true
}

// mapErr turns the error of a store call into the error of the Counter contract. invalid_argument is a break of the contract (a
// bug of the caller, or of this adapter), and is quota.ErrInvalid so that no fail mode hides it; every other error says that the store
// did not answer.
func mapErr(op string, err error) error {
	if connect.CodeOf(err) == connect.CodeInvalidArgument {
		reason, _ := refusal.Reason(err)
		return fmt.Errorf("%w: the store refused %s as invalid (reason %q): %w", quota.ErrInvalid, op, reason, err)
	}
	return fmt.Errorf("atoomstore: %s: %w", op, err)
}
