package atoomstore_test

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"hash/fnv"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/truvity/atoom/common/refusal"
	storev1alpha1 "github.com/truvity/atoom/store/gen/atoom/store/v1alpha1"
	"github.com/truvity/atoom/store/gen/atoom/store/v1alpha1/storev1alpha1connect"

	"github.com/truvity/quota"
	"github.com/truvity/quota/atoomstore"
	"github.com/truvity/quota/countertest"
	"github.com/truvity/quota/limitstest"
)

// recorder is a client of the store port that records every call and forwards it. It is how the tests see what the adapter sends.
type recorder struct {
	storev1alpha1connect.ItemServiceClient
	mu       sync.Mutex
	transact []*storev1alpha1.TransactRequest
	adds     []*storev1alpha1.AddRequest
	gets     []*storev1alpha1.ItemGetRequest
}

func (r *recorder) Transact(ctx context.Context, req *connect.Request[storev1alpha1.TransactRequest]) (*connect.Response[storev1alpha1.TransactResponse], error) {
	r.mu.Lock()
	r.transact = append(r.transact, proto.Clone(req.Msg).(*storev1alpha1.TransactRequest))
	r.mu.Unlock()
	return r.ItemServiceClient.Transact(ctx, req)
}

func (r *recorder) Add(ctx context.Context, req *connect.Request[storev1alpha1.AddRequest]) (*connect.Response[storev1alpha1.AddResponse], error) {
	r.mu.Lock()
	r.adds = append(r.adds, proto.Clone(req.Msg).(*storev1alpha1.AddRequest))
	r.mu.Unlock()
	return r.ItemServiceClient.Add(ctx, req)
}

func (r *recorder) Get(ctx context.Context, req *connect.Request[storev1alpha1.ItemGetRequest]) (*connect.Response[storev1alpha1.ItemGetResponse], error) {
	r.mu.Lock()
	r.gets = append(r.gets, proto.Clone(req.Msg).(*storev1alpha1.ItemGetRequest))
	r.mu.Unlock()
	return r.ItemServiceClient.Get(ctx, req)
}

// violation says why a TransactRequest breaks the rule of the adapter, or "" when it holds: no condition, and exactly one write, which
// is a put or a delete with no expiry, no index entry and no change-log row. The rule is the role of a product over its table: a
// condition on a key that was never written is a ConditionCheck in atoom's DynamoDB driver, and that needs dynamodb:ConditionCheckItem.
func violation(req *storev1alpha1.TransactRequest) string {
	switch {
	case len(req.GetConditions()) > 0:
		return fmt.Sprintf("%d conditions", len(req.GetConditions()))
	case len(req.GetPuts())+len(req.GetDeletes()) != 1:
		return fmt.Sprintf("%d puts and %d deletes, want exactly one write", len(req.GetPuts()), len(req.GetDeletes()))
	}
	for _, p := range req.GetPuts() {
		if p.GetExpiresAt() != nil || len(p.GetIndexes()) > 0 || p.GetLog() {
			return "a put with an expiry, an index entry or a log row"
		}
	}
	for _, d := range req.GetDeletes() {
		if d.GetLog() {
			return "a delete with a log row"
		}
	}
	return ""
}

func (r *recorder) assertRule(t testing.TB) {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	for i, req := range r.transact {
		if v := violation(req); v != "" {
			t.Errorf("TransactRequest %d breaks the rule of the adapter: %s", i, v)
		}
	}
}

func newAdapter(t testing.TB, f *fakeStore) (*atoomstore.Store, *recorder) {
	t.Helper()
	rec := &recorder{ItemServiceClient: f.serve(t)}
	s, err := atoomstore.New(rec)
	if err != nil {
		t.Fatal(err)
	}
	return s, rec
}

// TestContract runs the tests that quota.Memory passes against the adapter over the in-process store, across the wire, and then holds
// every request the adapter sent to the rule: no condition, one write.
func TestContract(t *testing.T) {
	var recs []*recorder
	countertest.Run(t, func(t *testing.T) quota.Counter {
		s, rec := newAdapter(t, newFakeStore())
		recs = append(recs, rec)
		return s
	})
	countertest.RunItems(t, func(t *testing.T) countertest.ItemCounter {
		s, rec := newAdapter(t, newFakeStore())
		recs = append(recs, rec)
		return s
	})
	// The limits of a product that keeps them beside its counters: the contract of Limits over the adapter's items.
	limitstest.Run(t, func(t *testing.T) quota.Limits {
		s, rec := newAdapter(t, newFakeStore())
		recs = append(recs, rec)
		return quota.ItemLimits(s)
	})
	var transacts int
	for _, r := range recs {
		r.assertRule(t)
		transacts += len(r.transact)
	}
	if transacts == 0 {
		t.Fatal("the contract tests sent no Transact: the rule was not exercised")
	}
}

// TestNeverSendsAConditionOrMoreThanOneWrite exercises every method of the adapter, with the values that are easy to get wrong, and
// fails if any TransactRequest has a condition or other than one write.
func TestNeverSendsAConditionOrMoreThanOneWrite(t *testing.T) {
	ctx := context.Background()
	s, rec := newAdapter(t, newFakeStore())
	exp := time.Now().Add(time.Hour)

	if _, err := s.Add(ctx, "counter/a", 1, 5, exp, "op-1"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Get(ctx, "counter/a"); err != nil {
		t.Fatal(err)
	}
	for _, v := range [][]byte{[]byte("limit"), {}, nil, make([]byte, 64<<10)} {
		if err := s.PutItem(ctx, "limit/a", v); err != nil { // a put of a key that was never written, then over one that was
			t.Fatal(err)
		}
		if _, _, err := s.GetItem(ctx, "limit/a"); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.DeleteItem(ctx, "limit/a"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteItem(ctx, "limit/never-written"); err != nil { // a delete of a key that was never written
		t.Fatal(err)
	}
	// Refused calls send nothing, and failed ones are no exception to the rule.
	_ = s.PutItem(ctx, "", []byte("x"))
	_ = s.DeleteItem(ctx, "has space")

	rec.mu.Lock()
	n := len(rec.transact)
	rec.mu.Unlock()
	if n != 6 { // four puts, two deletes
		t.Fatalf("the adapter sent %d Transact calls, want 6", n)
	}
	rec.assertRule(t)
}

func TestNoConditionEvenWhenTheStoreFails(t *testing.T) {
	ctx := context.Background()
	f := newFakeStore()
	s, rec := newAdapter(t, f)
	f.setDown(connect.NewError(connect.CodeUnavailable, errors.New("engine")))
	if err := s.PutItem(ctx, "k", []byte("v")); err == nil {
		t.Fatal("a put to a store that is down did not fail")
	}
	if err := s.DeleteItem(ctx, "k"); err == nil {
		t.Fatal("a delete from a store that is down did not fail")
	}
	rec.assertRule(t)
	if len(rec.transact) != 2 {
		t.Fatalf("%d Transact calls, want 2: the adapter does not retry on its own", len(rec.transact))
	}
}

// TestTheRuleCheckBites shows that the check the tests rely on catches what it is for.
func TestTheRuleCheckBites(t *testing.T) {
	key := []byte("k")
	for name, req := range map[string]*storev1alpha1.TransactRequest{
		"a condition and a put": {
			Conditions: []*storev1alpha1.Condition{{Key: key, Expect: &storev1alpha1.Condition_Absent{Absent: true}}},
			Puts:       []*storev1alpha1.Put{{Key: key}},
		},
		"a version condition and a delete": {
			Conditions: []*storev1alpha1.Condition{{Key: key, Expect: &storev1alpha1.Condition_Version{Version: 1}}},
			Deletes:    []*storev1alpha1.Delete{{Key: key}},
		},
		"two puts":             {Puts: []*storev1alpha1.Put{{Key: key}, {Key: []byte("j")}}},
		"a put and a delete":   {Puts: []*storev1alpha1.Put{{Key: key}}, Deletes: []*storev1alpha1.Delete{{Key: []byte("j")}}},
		"no write":             {},
		"a put with a log row": {Puts: []*storev1alpha1.Put{{Key: key, Log: true}}},
	} {
		if violation(req) == "" {
			t.Errorf("%s: not caught", name)
		}
	}
	if v := violation(&storev1alpha1.TransactRequest{Puts: []*storev1alpha1.Put{{Key: key, Value: []byte("v")}}}); v != "" {
		t.Errorf("one plain put: %s", v)
	}
	if v := violation(&storev1alpha1.TransactRequest{Deletes: []*storev1alpha1.Delete{{Key: key}}}); v != "" {
		t.Errorf("one plain delete: %s", v)
	}
}

func TestAddRequestFields(t *testing.T) {
	ctx := context.Background()
	s, rec := newAdapter(t, newFakeStore())
	exp := time.Date(2027, 1, 8, 0, 0, 0, 0, time.UTC)

	got, err := s.Add(ctx, "url-shortener/cust-1/links.created/2026-12", 3, 100, exp, "0197a2f0-0000-7000-8000-000000000001")
	if err != nil || got.Total != 3 || got.Replayed {
		t.Fatalf("add: %+v, %v", got, err)
	}
	req := rec.adds[0]
	if string(req.GetKey()) != "url-shortener/cust-1/links.created/2026-12" || req.GetDelta() != 3 || req.GetCeiling() != 100 ||
		req.GetIdempotencyKey() != "0197a2f0-0000-7000-8000-000000000001" || !req.GetExpiresAt().AsTime().Equal(exp) {
		t.Fatalf("AddRequest = %v", req)
	}

	// No expiry given: none is sent.
	if _, err := s.Add(ctx, "k2", 1, 1, time.Time{}, "a"); err != nil {
		t.Fatal(err)
	}
	if rec.adds[1].GetExpiresAt() != nil {
		t.Fatalf("a zero expiry was sent as %v", rec.adds[1].GetExpiresAt())
	}
}

func TestGetReadsTheCounterAndTheValue(t *testing.T) {
	ctx := context.Background()
	s, rec := newAdapter(t, newFakeStore())
	if _, err := s.Add(ctx, "c", 2, 9, time.Now().Add(time.Hour), "a"); err != nil {
		t.Fatal(err)
	}
	if n, ok, err := s.Get(ctx, "c"); err != nil || !ok || n != 2 {
		t.Fatalf("Get = %d, %v, %v", n, ok, err)
	}
	if err := s.PutItem(ctx, "i", []byte{}); err != nil {
		t.Fatal(err)
	}
	if v, ok, err := s.GetItem(ctx, "i"); err != nil || !ok || v == nil || len(v) != 0 {
		t.Fatalf("an empty item: %#v, %v, %v", v, ok, err)
	}
	for i, g := range rec.gets {
		if !g.GetLinearizable() {
			t.Errorf("read %d is not linearizable", i)
		}
	}
}

func TestExpiryComesFromTheStore(t *testing.T) {
	ctx := context.Background()
	f := newFakeStore()
	now := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	f.now = func() time.Time { return now }
	s, _ := newAdapter(t, f)
	exp := now.Add(time.Hour)

	if _, err := s.Add(ctx, "k", 5, 5, exp, "a"); err != nil {
		t.Fatal(err)
	}
	// The expiry is read when the counter is made: a later add names a later one and the counter keeps the first.
	if _, err := s.Add(ctx, "k", 0+1, 6, exp.Add(100*time.Hour), "b"); err != nil {
		t.Fatal(err)
	}
	now = exp
	if _, ok, err := s.Get(ctx, "k"); err != nil || ok {
		t.Fatalf("an expired counter: %v, %v", ok, err)
	}
	got, err := s.Add(ctx, "k", 1, 5, exp.Add(time.Hour), "a") // an expired counter starts from 0 and has forgotten its keys
	if err != nil || got.Total != 1 || got.Replayed {
		t.Fatalf("after expiry: %+v, %v", got, err)
	}
}

// What the store answers to a repeat is the first answer (store port, "The idempotency key"). quota.Memory answers the same, and so
// does every Counter (countertest: "a replay answers the total of the first answer").
func TestReplayAnswersTheFirstTotal(t *testing.T) {
	ctx := context.Background()
	s, _ := newAdapter(t, newFakeStore())
	exp := time.Now().Add(time.Hour)
	if _, err := s.Add(ctx, "k", 1, 10, exp, "a"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Add(ctx, "k", 1, 10, exp, "b"); err != nil {
		t.Fatal(err)
	}
	got, err := s.Add(ctx, "k", 1, 10, exp, "a")
	if err != nil || !got.Replayed || got.Total != 1 {
		t.Fatalf("repeat of the first add: %+v, %v; the store answers the counter of the first call", got, err)
	}
	if n, _, _ := s.Get(ctx, "k"); n != 2 {
		t.Fatalf("a repeat counted: %d", n)
	}
}

func TestOnlyTheLastKeysAreRemembered(t *testing.T) {
	ctx := context.Background()
	f := newFakeStore()
	f.keys = 2
	s, _ := newAdapter(t, f)
	exp := time.Now().Add(time.Hour)
	for _, id := range []string{"a", "b", "c"} {
		if _, err := s.Add(ctx, "k", 1, 10, exp, id); err != nil {
			t.Fatal(err)
		}
	}
	if got, _ := s.Add(ctx, "k", 1, 10, exp, "c"); !got.Replayed {
		t.Fatal("the newest key is not remembered")
	}
	got, err := s.Add(ctx, "k", 1, 10, exp, "a") // "a" was pushed out by two newer keys: it counts again
	if err != nil || got.Replayed || got.Total != 4 {
		t.Fatalf("an evicted key: %+v, %v", got, err)
	}
}

func TestErrorMapping(t *testing.T) {
	ctx := context.Background()
	exp := time.Now().Add(time.Hour)
	cases := []struct {
		name       string
		err        error
		wantCeil   bool
		wantInvald bool
	}{
		{"ceiling", refusal.New(connect.CodeResourceExhausted, "ceiling", "ceiling"), true, false},
		{"another resource_exhausted is not the ceiling", refusal.New(connect.CodeResourceExhausted, "throttled", ""), false, false},
		{"resource_exhausted without a reason", connect.NewError(connect.CodeResourceExhausted, nil), false, false},
		{"invalid_argument", refusal.New(connect.CodeInvalidArgument, "counter", "delta"), false, true},
		{"unavailable", refusal.New(connect.CodeUnavailable, "engine", ""), false, false},
		{"unimplemented", refusal.New(connect.CodeUnimplemented, "idempotency_key", "idempotency_key"), false, false},
		{"internal", connect.NewError(connect.CodeInternal, nil), false, false},
		{"deadline", connect.NewError(connect.CodeDeadlineExceeded, nil), false, false},
		{"aborted", refusal.New(connect.CodeAborted, "version", "conditions[0]"), false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeStore()
			s, _ := newAdapter(t, f)
			f.setDown(tc.err)
			calls := map[string]error{
				"Add":        func() error { _, err := s.Add(ctx, "k", 1, 5, exp, "a"); return err }(),
				"Get":        func() error { _, _, err := s.Get(ctx, "k"); return err }(),
				"GetItem":    func() error { _, _, err := s.GetItem(ctx, "k"); return err }(),
				"PutItem":    s.PutItem(ctx, "k", []byte("v")),
				"DeleteItem": s.DeleteItem(ctx, "k"),
			}
			for name, err := range calls {
				if err == nil {
					t.Errorf("%s: no error", name)
					continue
				}
				// Only Add can say "ceiling"; no other call turns that code into the ceiling.
				if got := errors.Is(err, quota.ErrCeiling); got != (tc.wantCeil && name == "Add") {
					t.Errorf("%s: ErrCeiling = %v for %v", name, got, err)
				}
				if got := errors.Is(err, quota.ErrInvalid); got != tc.wantInvald {
					t.Errorf("%s: ErrInvalid = %v for %v", name, got, err)
				}
			}
		})
	}
}

func TestRefusesWhatTheStoreWouldRefuse(t *testing.T) {
	ctx := context.Background()
	s, rec := newAdapter(t, newFakeStore())
	exp := time.Now().Add(time.Hour)
	long := strings.Repeat("k", 513)
	for name, err := range map[string]error{
		"key with a space":    func() error { _, err := s.Add(ctx, "a b", 1, 5, exp, "a"); return err }(),
		"key with non-ASCII":  func() error { _, err := s.Add(ctx, "ключ", 1, 5, exp, "a"); return err }(),
		"key of 513 bytes":    func() error { _, err := s.Add(ctx, long, 1, 5, exp, "a"); return err }(),
		"idem key with space": func() error { _, err := s.Add(ctx, "k", 1, 5, exp, "a b"); return err }(),
		"idem key of 65":      func() error { _, err := s.Add(ctx, "k", 1, 5, exp, strings.Repeat("i", 65)); return err }(),
		"get, long key":       func() error { _, _, err := s.Get(ctx, long); return err }(),
		"put, space":          s.PutItem(ctx, "a b", nil),
		"delete, long key":    s.DeleteItem(ctx, long),
	} {
		if !errors.Is(err, quota.ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if len(rec.adds)+len(rec.gets)+len(rec.transact) != 0 {
		t.Fatal("a call that breaks the contract reached the store")
	}
	// The longest keys the store takes go through.
	if _, err := s.Add(ctx, strings.Repeat("k", 512), 1, 5, exp, strings.Repeat("i", 64)); err != nil {
		t.Fatalf("the longest key and idempotency key: %v", err)
	}
}

func TestNewAndCheck(t *testing.T) {
	ctx := context.Background()
	if _, err := atoomstore.New(nil); !errors.Is(err, quota.ErrInvalid) {
		t.Fatalf("New(nil) = %v", err)
	}
	f := newFakeStore()
	s, _ := newAdapter(t, f)
	if err := s.Check(ctx); err != nil {
		t.Fatalf("a driver that serves counters and keys: %v", err)
	}
	for name, mut := range map[string]func(){
		"no counters": func() { f.caps = &storev1alpha1.CapabilitiesResponse{Store: "x", Counter: false} },
		"no idem keys": func() {
			f.caps = &storev1alpha1.CapabilitiesResponse{Store: "x", Counter: true, CounterIdempotent: false}
		},
		"no capabilities": func() { f.caps = nil; f.capsDown = true },
		"store down":      func() { f.capsDown = false; f.setDown(connect.NewError(connect.CodeUnavailable, nil)) },
	} {
		mut()
		if err := s.Check(ctx); err == nil {
			t.Errorf("%s: Check passed", name)
		}
	}
}

// --- quota over the adapter: the fail modes and the limit calls, end to end ---

const plan = `{"kind": "QuotaPlan", "product": "url-shortener", "lines": [
  {"meter": "links.created", "period": "month", "ceiling": 2, "scope": "customer", "fail": "closed"},
  {"meter": "api.calls", "period": "day", "ceiling": 3, "scope": "organization", "fail": "open"}]}`

var now = time.Date(2026, 12, 10, 9, 30, 0, 0, time.UTC)

// opID is a canonical UUIDv7 of the time now, one for each name.
func opID(name string) string {
	h := fnv.New64a()
	_, _ = h.Write([]byte(name))
	var u [16]byte
	binary.BigEndian.PutUint64(u[:8], uint64(now.UnixMilli())<<16)
	binary.BigEndian.PutUint64(u[8:], h.Sum64())
	u[6] = 0x70 | u[6]&0x0f
	u[8] = 0x80 | u[8]&0x3f
	s := hex.EncodeToString(u[:])
	return s[0:8] + "-" + s[8:12] + "-" + s[12:16] + "-" + s[16:20] + "-" + s[20:]
}

func newQuota(t testing.TB, c countertest.ItemCounter) *quota.Quota {
	t.Helper()
	p, err := quota.ParsePlan([]byte(plan))
	if err != nil {
		t.Fatal(err)
	}
	q, err := quota.New(c, quota.ItemLimits(c), []*quota.Plan{p}, quota.WithClock(func() time.Time { return now }))
	if err != nil {
		t.Fatal(err)
	}
	return q
}

func TestAdmitOverTheStore(t *testing.T) {
	ctx := context.Background()
	f := newFakeStore()
	s, rec := newAdapter(t, f)
	q := newQuota(t, s)
	req := func(name string) quota.AdmitRequest {
		return quota.AdmitRequest{Product: "url-shortener", Scope: quota.ScopeCustomer, ScopeID: "cust-1", Meter: "links.created", Amount: 1, ID: opID(name)}
	}

	for i, want := range []quota.Outcome{quota.OutcomeAdmitted, quota.OutcomeAdmitted, quota.OutcomeExhausted} {
		d, err := q.Admit(ctx, req(fmt.Sprint("op-", i)))
		if err != nil || d.Outcome != want {
			t.Fatalf("admit %d: %+v, %v; want %s", i, d, err, want)
		}
	}
	if d, err := q.Admit(ctx, req("op-0")); err != nil || !d.Allowed() || !d.Replayed { // a repeat at the ceiling replays
		t.Fatalf("repeat: %+v, %v", d, err)
	}

	// The customer's own limit is an item beside the counters.
	lr := quota.LimitRequest{Product: "url-shortener", Scope: quota.ScopeCustomer, ScopeID: "cust-1", Meter: "links.created"}
	if err := q.SetLimit(ctx, quota.SetLimitRequest{Product: lr.Product, Scope: lr.Scope, ScopeID: lr.ScopeID, Meter: lr.Meter, Ceiling: 5}); err != nil {
		t.Fatal(err)
	}
	if l, ok, err := q.GetLimit(ctx, lr); err != nil || !ok || l.Ceiling != 5 {
		t.Fatalf("GetLimit: %+v, %v, %v", l, ok, err)
	}
	if d, err := q.Admit(ctx, req("op-3")); err != nil || !d.Allowed() || d.LimitSource != quota.LimitCustomer || d.Total != 3 {
		t.Fatalf("admit under the customer's limit: %+v, %v", d, err)
	}
	rows, err := q.Usage(ctx, quota.UsageRequest{Product: "url-shortener", Scope: quota.ScopeCustomer, ScopeID: "cust-1"})
	if err != nil || len(rows) != 1 || rows[0].Used != 3 || rows[0].Ceiling != 5 {
		t.Fatalf("Usage: %+v, %v", rows, err)
	}
	if err := q.DeleteLimit(ctx, lr); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := q.GetLimit(ctx, lr); err != nil || ok {
		t.Fatalf("after DeleteLimit: %v, %v", ok, err)
	}
	rec.assertRule(t)
}

func TestStoreDownFollowsTheFailMode(t *testing.T) {
	ctx := context.Background()
	f := newFakeStore()
	s, _ := newAdapter(t, f)
	q := newQuota(t, s)
	f.setDown(refusal.New(connect.CodeUnavailable, "engine", ""))

	closed, err := q.Admit(ctx, quota.AdmitRequest{Product: "url-shortener", Scope: quota.ScopeCustomer, ScopeID: "cust-1", Meter: "links.created", Amount: 1, ID: opID("a")})
	if err != nil || closed.Outcome != quota.OutcomeUnavailable || closed.HTTPStatus() != http.StatusServiceUnavailable {
		t.Fatalf("closed line: %+v, %v; want unavailable, 503", closed, err)
	}
	open, err := q.Admit(ctx, quota.AdmitRequest{Product: "url-shortener", Scope: quota.ScopeOrganization, ScopeID: "org-1", Meter: "api.calls", Amount: 1, ID: opID("b")})
	if err != nil || !open.Allowed() || !open.Flagged {
		t.Fatalf("open line: %+v, %v; want admitted and flagged", open, err)
	}

	// The same for a store that answers with an error that is not a refusal at all, and for a deadline.
	for _, e := range []error{connect.NewError(connect.CodeInternal, errors.New("boom")), connect.NewError(connect.CodeDeadlineExceeded, nil)} {
		f.setDown(e)
		d, err := q.Admit(ctx, quota.AdmitRequest{Product: "url-shortener", Scope: quota.ScopeCustomer, ScopeID: "cust-1", Meter: "links.created", Amount: 1, ID: opID("c")})
		if err != nil || d.Outcome != quota.OutcomeUnavailable {
			t.Fatalf("%v: %+v, %v", e, d, err)
		}
	}

	// When the store is back the counter has lost nothing and counted nothing of the failed attempts.
	f.setDown(nil)
	d, err := q.Admit(ctx, quota.AdmitRequest{Product: "url-shortener", Scope: quota.ScopeCustomer, ScopeID: "cust-1", Meter: "links.created", Amount: 1, ID: opID("a")})
	if err != nil || !d.Allowed() || d.Replayed || d.Total != 1 {
		t.Fatalf("after the outage: %+v, %v", d, err)
	}
}
