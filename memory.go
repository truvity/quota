package quota

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"sync"
	"time"
)

// Memory is a Counter in process memory. It holds the whole contract of Counter, so a test of Admit means what a test over the store
// means, and it loses everything when the process ends: it is for tests and for a process that wants no backend, never for a limit
// that must survive a restart.
type Memory struct {
	mu    sync.Mutex
	now   func() time.Time
	items map[string]*memoryItem
	docs  map[string][]byte // the items of PutItem
	keys  int               // how many idempotency keys a counter remembers
}

// DefaultKeyLimit is how many idempotency keys a Memory counter remembers: the last 128, as the memory driver of atoom's store port
// does by default (atoom's DynamoDB driver keeps 16 by default, and quota does not raise it: docs/decisions/0004). When a new key
// arrives at a full counter, the oldest is forgotten, and a repeat of that one counts again.
const DefaultKeyLimit = 128

type memoryItem struct {
	total     int64
	expiresAt time.Time        // the zero time: no expiry
	seen      map[string]int64 // each remembered key, with the total the counter answered when the key was first accepted
	order     []string         // the remembered keys, oldest first
}

// NewMemory returns an empty Memory that reads the time of expiry from the system clock.
func NewMemory() *Memory {
	return &Memory{now: time.Now, items: map[string]*memoryItem{}, docs: map[string][]byte{}, keys: DefaultKeyLimit}
}

// WithClock sets the clock that decides whether a counter has expired, and returns m. Call it before use.
func (m *Memory) WithClock(now func() time.Time) *Memory { m.now = now; return m }

// WithKeyLimit sets how many idempotency keys each counter remembers (DefaultKeyLimit), and returns m. It is at least 1. Like atoom's
// store port, a Memory keeps the last n keys of a counter and evicts the oldest; it never refuses an Add because the set is full.
// Call it before use.
func (m *Memory) WithKeyLimit(n int) *Memory { m.keys = max(n, 1); return m }

// Add implements Counter.
func (m *Memory) Add(ctx context.Context, key string, delta, ceiling int64, expiresAt time.Time, idemKey string) (AddResult, error) {
	if err := ctx.Err(); err != nil {
		return AddResult{}, err
	}
	switch {
	case key == "":
		return AddResult{}, fmt.Errorf("%w: key is empty", ErrInvalid)
	case delta < 1:
		return AddResult{}, fmt.Errorf("%w: delta %d is below 1", ErrInvalid, delta)
	case ceiling < 0:
		return AddResult{}, fmt.Errorf("%w: ceiling %d is below 0", ErrInvalid, ceiling)
	case idemKey == "":
		return AddResult{}, fmt.Errorf("%w: idempotency key is empty", ErrInvalid)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	it, ok := m.items[key]
	if ok && !it.expiresAt.IsZero() && !m.now().Before(it.expiresAt) {
		delete(m.items, key) // an expired counter is absent
		ok = false
	}
	if !ok {
		it = &memoryItem{expiresAt: expiresAt, seen: map[string]int64{}}
	}
	if first, replay := it.seen[idemKey]; replay {
		return AddResult{Total: first, Replayed: true}, nil // the total of the first answer, as atoom's store answers
	}
	if it.total > math.MaxInt64-delta || it.total+delta > ceiling {
		return AddResult{}, ErrCeiling
	}
	it.total += delta
	it.seen[idemKey] = it.total
	it.order = append(it.order, idemKey)
	if len(it.order) > m.keys {
		delete(it.seen, it.order[0]) // the oldest key is forgotten: a repeat of it counts again
		it.order = it.order[1:]
	}
	m.items[key] = it
	return AddResult{Total: it.total}, nil
}

// Get implements Counter.
func (m *Memory) Get(ctx context.Context, key string) (int64, bool, error) {
	if err := ctx.Err(); err != nil {
		return 0, false, err
	}
	if key == "" {
		return 0, false, fmt.Errorf("%w: key is empty", ErrInvalid)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	it, ok := m.items[key]
	if !ok || (!it.expiresAt.IsZero() && !m.now().Before(it.expiresAt)) {
		return 0, false, nil
	}
	return it.total, true, nil
}

// PutItem implements Counter.
func (m *Memory) PutItem(ctx context.Context, key string, value []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if key == "" {
		return fmt.Errorf("%w: key is empty", ErrInvalid)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.docs[key] = bytes.Clone(value)
	return nil
}

// GetItem implements Counter.
func (m *Memory) GetItem(ctx context.Context, key string) ([]byte, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	if key == "" {
		return nil, false, fmt.Errorf("%w: key is empty", ErrInvalid)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.docs[key]
	if !ok {
		return nil, false, nil
	}
	return bytes.Clone(v), true, nil
}

// DeleteItem implements Counter.
func (m *Memory) DeleteItem(ctx context.Context, key string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if key == "" {
		return fmt.Errorf("%w: key is empty", ErrInvalid)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.docs, key)
	return nil
}
