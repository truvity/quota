package atoomstore_test

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	"atoom.id/common/refusal"
	storev1alpha1 "atoom.id/store/gen/atoom/store/v1alpha1"
	"atoom.id/store/gen/atoom/store/v1alpha1/storev1alpha1connect"
)

// fakeStore is an in-process driver of atoom's store port, written from the contract in store/docs/store-port.md of atoom v0.16.0
// (the Go side has no memory driver: store/memory is a Rust crate, and store/dynamodb needs DynamoDB). It keeps the rules that quota
// depends on: Add as one atomic step with a ceiling, an expiry read only when the item is made, the idempotency key with its last N
// keys and the answer of the first call, a repeat judged before the ceiling, a refusal that writes nothing, put and delete with
// versions, conditions in Transact, and the refusals with their codes and reasons. It is served through a real Connect handler, so
// the adapter is tested across the wire.
type fakeStore struct {
	// Export and Restore, which quota does not call, answer unimplemented.
	storev1alpha1connect.UnimplementedItemServiceHandler

	mu       sync.Mutex
	now      func() time.Time
	keys     int // the idempotency keys kept for each item: the newest N
	items    map[string]*fakeItem
	down     error // when set, every call answers it, as a store that does not answer
	capsDown bool  // Capabilities answers unimplemented
	caps     *storev1alpha1.CapabilitiesResponse
}

type fakeItem struct {
	value   []byte
	counter int64
	version uint64
	expires time.Time // zero: none
	order   []string  // the remembered idempotency keys, oldest first
	answers map[string]fakeAnswer
}

type fakeAnswer struct {
	counter int64
	version uint64
}

func newFakeStore() *fakeStore {
	return &fakeStore{now: time.Now, keys: 16, items: map[string]*fakeItem{}}
}

var _ storev1alpha1connect.ItemServiceHandler = (*fakeStore)(nil)

// serve mounts the fake on a Connect server and returns a client of it. The server closes with the test.
func (f *fakeStore) serve(t testing.TB) storev1alpha1connect.ItemServiceClient {
	t.Helper()
	mux := http.NewServeMux()
	mux.Handle(storev1alpha1connect.NewItemServiceHandler(f))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return storev1alpha1connect.NewItemServiceClient(srv.Client(), srv.URL)
}

func (f *fakeStore) setDown(err error) { f.mu.Lock(); f.down = err; f.mu.Unlock() }

// live is the item at key, or nil when it is absent or past its expiry.
func (f *fakeStore) live(key string) *fakeItem {
	it, ok := f.items[key]
	if !ok || (!it.expires.IsZero() && !f.now().Before(it.expires)) {
		return nil
	}
	return it
}

func checkAddress(key []byte) error {
	if len(key) == 0 || len(key) > 512 {
		return refusal.New(connect.CodeInvalidArgument, "address", "key")
	}
	for _, b := range key {
		if b < 0x21 || b > 0x7e {
			return refusal.New(connect.CodeInvalidArgument, "address", "key")
		}
	}
	return nil
}

func (f *fakeStore) Capabilities(context.Context, *connect.Request[storev1alpha1.CapabilitiesRequest]) (*connect.Response[storev1alpha1.CapabilitiesResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down != nil {
		return nil, f.down
	}
	if f.capsDown {
		return nil, connect.NewError(connect.CodeUnimplemented, nil)
	}
	if f.caps != nil {
		return connect.NewResponse(f.caps), nil
	}
	return connect.NewResponse(&storev1alpha1.CapabilitiesResponse{
		Store: "fake", Durability: storev1alpha1.Durability_DURABILITY_LOSSY, Counter: true, CounterIdempotent: true, CounterIdempotentKeys: uint32(f.keys), //nolint:gosec // small
	}), nil
}

func (f *fakeStore) Get(_ context.Context, req *connect.Request[storev1alpha1.ItemGetRequest]) (*connect.Response[storev1alpha1.ItemGetResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down != nil {
		return nil, f.down
	}
	if err := checkAddress(req.Msg.GetKey()); err != nil {
		return nil, err
	}
	it := f.live(string(req.Msg.GetKey()))
	if it == nil {
		return nil, refusal.New(connect.CodeNotFound, "absent", "")
	}
	return connect.NewResponse(&storev1alpha1.ItemGetResponse{Item: it.driverItem(req.Msg.GetKey())}), nil
}

func (it *fakeItem) driverItem(key []byte) *storev1alpha1.DriverItem {
	d := &storev1alpha1.DriverItem{Key: bytes.Clone(key), Version: it.version, Value: bytes.Clone(it.value), Counter: it.counter}
	if !it.expires.IsZero() {
		d.ExpiresAt = timestamppb.New(it.expires)
	}
	return d
}

func (f *fakeStore) Add(_ context.Context, req *connect.Request[storev1alpha1.AddRequest]) (*connect.Response[storev1alpha1.AddResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down != nil {
		return nil, f.down
	}
	m := req.Msg
	if err := checkAddress(m.GetKey()); err != nil {
		return nil, err
	}
	if m.GetDelta() < 1 {
		return nil, refusal.New(connect.CodeInvalidArgument, "counter", "delta")
	}
	if m.GetCeiling() < 0 {
		return nil, refusal.New(connect.CodeInvalidArgument, "counter", "ceiling")
	}
	idem := m.GetIdempotencyKey()
	if len(idem) > 64 || !printableASCII(idem) {
		return nil, refusal.New(connect.CodeInvalidArgument, "idempotency_key", "idempotency_key")
	}
	key := string(m.GetKey())
	it := f.live(key)
	if it != nil && idem != "" {
		if a, ok := it.answers[idem]; ok { // a repeat is judged before the ceiling, and answers the first call
			return connect.NewResponse(&storev1alpha1.AddResponse{Counter: a.counter, Version: a.version, Replayed: true}), nil
		}
	}
	if it == nil {
		prev := f.items[key] // an expired item not yet freed: the version continues
		it = &fakeItem{value: []byte{}, answers: map[string]fakeAnswer{}}
		if prev != nil {
			it.version = prev.version
		}
		if m.GetExpiresAt() != nil {
			it.expires = m.GetExpiresAt().AsTime()
		}
	}
	if it.counter > m.GetCeiling()-m.GetDelta() { // written so that it cannot overflow
		return nil, refusal.New(connect.CodeResourceExhausted, "ceiling", "ceiling")
	}
	it.counter += m.GetDelta()
	it.version++
	if idem != "" {
		it.answers[idem] = fakeAnswer{counter: it.counter, version: it.version}
		it.order = append(it.order, idem)
		if len(it.order) > f.keys {
			delete(it.answers, it.order[0])
			it.order = it.order[1:]
		}
	}
	f.items[key] = it
	return connect.NewResponse(&storev1alpha1.AddResponse{Counter: it.counter, Version: it.version}), nil
}

func printableASCII(s string) bool {
	for i := range len(s) {
		if s[i] < 0x21 || s[i] > 0x7e {
			return false
		}
	}
	return true
}

func (f *fakeStore) Transact(_ context.Context, req *connect.Request[storev1alpha1.TransactRequest]) (*connect.Response[storev1alpha1.TransactResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down != nil {
		return nil, f.down
	}
	m := req.Msg
	written := map[string]bool{}
	for i, c := range m.GetConditions() {
		if err := checkAddress(c.GetKey()); err != nil {
			return nil, err
		}
		if c.GetExpect() == nil {
			return nil, refusal.New(connect.CodeInvalidArgument, "batch", fmt.Sprintf("conditions[%d]", i))
		}
	}
	for _, p := range m.GetPuts() {
		if err := checkAddress(p.GetKey()); err != nil {
			return nil, err
		}
		if written[string(p.GetKey())] {
			return nil, refusal.New(connect.CodeInvalidArgument, "batch", "puts")
		}
		written[string(p.GetKey())] = true
	}
	for _, d := range m.GetDeletes() {
		if err := checkAddress(d.GetKey()); err != nil {
			return nil, err
		}
		if written[string(d.GetKey())] {
			return nil, refusal.New(connect.CodeInvalidArgument, "batch", "deletes")
		}
		written[string(d.GetKey())] = true
	}
	for i, c := range m.GetConditions() {
		it := f.live(string(c.GetKey()))
		held := false
		switch e := c.GetExpect().(type) {
		case *storev1alpha1.Condition_Absent:
			held = it == nil == e.Absent
		case *storev1alpha1.Condition_Version:
			held = it != nil && it.version == e.Version
		}
		if !held {
			return nil, refusal.New(connect.CodeAborted, "version", fmt.Sprintf("conditions[%d]", i))
		}
	}
	for _, d := range m.GetDeletes() {
		delete(f.items, string(d.GetKey())) // a delete of an absent key is not an error
	}
	res := &storev1alpha1.TransactResponse{}
	for _, p := range m.GetPuts() {
		key := string(p.GetKey())
		it := &fakeItem{value: bytes.Clone(p.GetValue()), version: 1, answers: map[string]fakeAnswer{}} // a put replaces the counter and the keys
		if prev := f.items[key]; prev != nil {
			it.version = prev.version + 1
		}
		if p.GetExpiresAt() != nil {
			it.expires = p.GetExpiresAt().AsTime()
		}
		f.items[key] = it
		res.Items = append(res.Items, it.driverItem(p.GetKey()))
	}
	return connect.NewResponse(res), nil
}

func (f *fakeStore) Query(context.Context, *connect.Request[storev1alpha1.QueryRequest]) (*connect.Response[storev1alpha1.QueryResponse], error) {
	return nil, connect.NewError(connect.CodeUnimplemented, nil) // quota never lists
}

func (f *fakeStore) TailLog(context.Context, *connect.Request[storev1alpha1.TailLogRequest], *connect.ServerStream[storev1alpha1.TailLogResponse]) error {
	return connect.NewError(connect.CodeUnimplemented, nil)
}
