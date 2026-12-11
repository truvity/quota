package quota

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"hash/fnv"
	"net/http"
	"strings"
	"testing"
	"time"
)

var testNow = time.Date(2026, 12, 10, 9, 30, 0, 0, time.UTC)

func testPlan(t testing.TB) *Plan {
	t.Helper()
	p, err := ParsePlan([]byte(validPlan))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// newTestQuota is a Quota over c. A counter that also holds Items keeps the limits beside its counters, through ItemLimits, which is the
// compatibility path of release v0.1 and so runs every behaviour test below over it; any other counter gets MemoryLimits, apart.
func newTestQuota(t testing.TB, c Counter, opts ...Option) *Quota {
	t.Helper()
	var l Limits = NewMemoryLimits()
	if it, ok := c.(Items); ok {
		l = ItemLimits(it)
	}
	return newTestQuotaWith(t, c, l, opts...)
}

// newTestQuotaWith is a Quota over c and l.
func newTestQuotaWith(t testing.TB, c Counter, l Limits, opts ...Option) *Quota {
	t.Helper()
	q, err := New(c, l, []*Plan{testPlan(t)}, append([]Option{WithClock(func() time.Time { return testNow })}, opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	return q
}

// opIDAt is the canonical UUIDv7 of the operation called name, made at the time at: the same name and time always give the same id,
// so that a test can retry an operation by name.
func opIDAt(at time.Time, name string) string {
	h := fnv.New64a()
	_, _ = h.Write([]byte(name))
	var u [16]byte
	binary.BigEndian.PutUint64(u[:8], uint64(at.UnixMilli())<<16) // the 48 bits of time in the first six bytes
	binary.BigEndian.PutUint64(u[8:], h.Sum64())
	u[6] = 0x70 | u[6]&0x0f // the version
	u[8] = 0x80 | u[8]&0x3f // the variant
	s := hex.EncodeToString(u[:])
	return s[0:8] + "-" + s[8:12] + "-" + s[12:16] + "-" + s[16:20] + "-" + s[20:]
}

// opID is the id of the operation called name, made at testNow.
func opID(name string) string { return opIDAt(testNow, name) }

func createAt(at time.Time, name string) AdmitRequest {
	return AdmitRequest{Product: "url-shortener", Scope: ScopeCustomer, ScopeID: "cust-1", Meter: "links.created", Amount: 1, ID: opIDAt(at, name)}
}

func create(name string) AdmitRequest { return createAt(testNow, name) }

// errCounter is a Counter whose store does not answer, or answers as the test says.
type errCounter struct{ err error }

func (e errCounter) Add(context.Context, string, int64, int64, time.Time, string) (AddResult, error) {
	return AddResult{}, e.err
}
func (e errCounter) Get(context.Context, string) (int64, bool, error)      { return 0, false, e.err }
func (e errCounter) PutItem(context.Context, string, []byte) error         { return e.err }
func (e errCounter) GetItem(context.Context, string) ([]byte, bool, error) { return nil, false, e.err }
func (e errCounter) DeleteItem(context.Context, string) error              { return e.err }

// peek reads a counter of m for a test, and fails the read as 0 when it is absent.
func peek(m *Memory, key string) (int64, bool) {
	n, ok, err := m.Get(context.Background(), key)
	if err != nil {
		panic(err)
	}
	return n, ok
}

// spyCounter records the last call it forwards.
type spyCounter struct {
	Counter
	key       string
	delta     int64
	ceiling   int64
	expiresAt time.Time
	idemKey   string
}

func (s *spyCounter) Add(ctx context.Context, key string, delta, ceiling int64, expiresAt time.Time, idemKey string) (AddResult, error) {
	s.key, s.delta, s.ceiling, s.expiresAt, s.idemKey = key, delta, ceiling, expiresAt, idemKey
	return s.Counter.Add(ctx, key, delta, ceiling, expiresAt, idemKey)
}

func TestAdmitUntilTheCeiling(t *testing.T) {
	ctx := context.Background()
	mem := NewMemory().WithClock(func() time.Time { return testNow })
	q := newTestQuota(t, mem)

	for i := 1; i <= 100; i++ {
		d, err := q.Admit(ctx, create("op-"+itoa(i)))
		if err != nil {
			t.Fatal(err)
		}
		if !d.Allowed() || d.Replayed || d.Flagged || d.Total != int64(i) || d.Remaining != int64(100-i) || d.Ceiling != 100 {
			t.Fatalf("attempt %d: %+v", i, d)
		}
	}
	d, err := q.Admit(ctx, create("op-101"))
	if err != nil {
		t.Fatal(err)
	}
	if d.Allowed() || d.Outcome != OutcomeExhausted || d.HTTPStatus() != http.StatusPaymentRequired {
		t.Fatalf("attempt 101: %+v", d)
	}
	// A refusal is never metered: the counter stays at the ceiling.
	if n, _ := peek(mem, d.Key); n != 100 {
		t.Fatalf("counter after a refusal = %d, want 100", n)
	}
}

func TestAdmitTable(t *testing.T) {
	tests := []struct {
		name        string
		preload     int64 // units already counted for cust-1, links.created, 2026-12
		req         func(AdmitRequest) AdmitRequest
		wantOutcome Outcome
		wantTotal   int64
		wantStatus  int
	}{
		{"first unit", 0, nil, OutcomeAdmitted, 1, 200},
		{"the unit that reaches the ceiling", 99, nil, OutcomeAdmitted, 100, 200},
		{"one past the ceiling", 100, nil, OutcomeExhausted, 0, 402},
		{"an amount that would pass the ceiling", 98, func(r AdmitRequest) AdmitRequest { r.Amount = 3; return r }, OutcomeExhausted, 0, 402},
		{"an amount that reaches it exactly", 98, func(r AdmitRequest) AdmitRequest { r.Amount = 2; return r }, OutcomeAdmitted, 100, 200},
		{"an amount larger than the ceiling", 0, func(r AdmitRequest) AdmitRequest { r.Amount = 101; return r }, OutcomeExhausted, 0, 402},
		{"another customer has its own counter", 100, func(r AdmitRequest) AdmitRequest { r.ScopeID = "cust-2"; return r }, OutcomeAdmitted, 1, 200},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			mem := NewMemory().WithClock(func() time.Time { return testNow })
			q := newTestQuota(t, mem)
			if tc.preload > 0 {
				r := create("preload")
				r.Amount = tc.preload
				if d, err := q.Admit(ctx, r); err != nil || !d.Allowed() {
					t.Fatalf("preload: %+v, %v", d, err)
				}
			}
			r := create("op-under-test")
			if tc.req != nil {
				r = tc.req(r)
			}
			d, err := q.Admit(ctx, r)
			if err != nil {
				t.Fatal(err)
			}
			if d.Outcome != tc.wantOutcome || d.Total != tc.wantTotal || d.HTTPStatus() != tc.wantStatus {
				t.Fatalf("got %+v, status %d; want %s, total %d, status %d", d, d.HTTPStatus(), tc.wantOutcome, tc.wantTotal, tc.wantStatus)
			}
		})
	}
}

func TestAdmitIdempotent(t *testing.T) {
	ctx := context.Background()
	mem := NewMemory().WithClock(func() time.Time { return testNow })
	q := newTestQuota(t, mem)

	first, err := q.Admit(ctx, create("op-1"))
	if err != nil || !first.Allowed() || first.Replayed {
		t.Fatalf("first: %+v, %v", first, err)
	}
	for range 5 {
		d, err := q.Admit(ctx, create("op-1"))
		if err != nil || !d.Allowed() || !d.Replayed || d.Total != 1 {
			t.Fatalf("repeat: %+v, %v", d, err)
		}
	}
	if n, _ := peek(mem, first.Key); n != 1 {
		t.Fatalf("counter = %d after one operation and five repeats", n)
	}
}

func TestAdmitRepeatAtTheCeilingIsStillAdmitted(t *testing.T) {
	ctx := context.Background()
	q := newTestQuota(t, NewMemory().WithClock(func() time.Time { return testNow }))
	for i := 1; i <= 100; i++ {
		if d, err := q.Admit(ctx, create("op-"+itoa(i))); err != nil || !d.Allowed() {
			t.Fatalf("attempt %d: %+v, %v", i, d, err)
		}
	}
	// The client of operation 100 retries after a timeout: it was admitted, so the retry is, though the counter is full.
	d, err := q.Admit(ctx, create("op-100"))
	if err != nil || !d.Allowed() || !d.Replayed {
		t.Fatalf("retry of the last admitted operation: %+v, %v", d, err)
	}
	// A refused operation retried is refused again.
	if d, _ := q.Admit(ctx, create("op-101")); d.Allowed() {
		t.Fatalf("op-101 admitted: %+v", d)
	}
	if d, _ := q.Admit(ctx, create("op-101")); d.Allowed() {
		t.Fatalf("retry of op-101 admitted: %+v", d)
	}
}

func TestAdmitPeriodRollsOver(t *testing.T) {
	ctx := context.Background()
	clock := &fakeClock{t: time.Date(2026, 12, 31, 23, 59, 59, 0, time.UTC)}
	mem := NewMemory().WithClock(clock.Now)
	q, err := New(mem, ItemLimits(mem), []*Plan{testPlan(t)}, WithClock(clock.Now))
	if err != nil {
		t.Fatal(err)
	}
	r := createAt(clock.Now(), "a")
	r.Amount = 100
	d, err := q.Admit(ctx, r)
	if err != nil || !d.Allowed() || d.Period != "2026-12" || !d.ResetsAt.Equal(time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("december: %+v, %v", d, err)
	}
	if d, _ := q.Admit(ctx, createAt(clock.Now(), "b")); d.Outcome != OutcomeExhausted {
		t.Fatalf("december, full: %+v", d)
	}
	clock.Advance(time.Second)
	d, err = q.Admit(ctx, createAt(clock.Now(), "c")) // a new operation, made after the turn
	if err != nil || !d.Allowed() || d.Period != "2027-01" || d.Total != 1 || d.Key != "url-shortener/cust-1/links.created/2027-01" {
		t.Fatalf("january: %+v, %v", d, err)
	}
}

// The period is the one of the id's time. A retry that arrives just after midnight carries the id of its first attempt, made just
// before it: it lands in the first attempt's counter and counts once.
func TestAdmitRetryAcrossMidnightCountsOnce(t *testing.T) {
	ctx := context.Background()
	clock := &fakeClock{t: time.Date(2026, 12, 31, 23, 59, 59, 0, time.UTC)}
	mem := NewMemory().WithClock(clock.Now)
	q, err := New(mem, ItemLimits(mem), []*Plan{testPlan(t)}, WithClock(clock.Now))
	if err != nil {
		t.Fatal(err)
	}
	r := createAt(clock.Now(), "op-1") // the monthly meter, id made 1 s before the end of December

	first, err := q.Admit(ctx, r)
	if err != nil || !first.Allowed() || first.Replayed || first.Period != "2026-12" || first.Total != 1 {
		t.Fatalf("first attempt: %+v, %v", first, err)
	}
	clock.Advance(2 * time.Second) // the retry arrives in January, on the same id
	retry, err := q.Admit(ctx, r)
	if err != nil || !retry.Allowed() || !retry.Replayed || retry.Period != "2026-12" || retry.Key != first.Key || retry.Total != 1 {
		t.Fatalf("retry after midnight: %+v, %v", retry, err)
	}
	if n, _ := peek(mem, "url-shortener/cust-1/links.created/2027-01"); n != 0 {
		t.Fatalf("January counter = %d after a retry of a December operation", n)
	}
	if n, _ := peek(mem, first.Key); n != 1 {
		t.Fatalf("December counter = %d, want 1", n)
	}
	// An operation first made after midnight is January's.
	if d, err := q.Admit(ctx, createAt(clock.Now(), "op-2")); err != nil || d.Period != "2027-01" || d.Total != 1 {
		t.Fatalf("new operation in January: %+v, %v", d, err)
	}
}

func TestAdmitRefusesAnIDThatIsNotACanonicalUUIDv7(t *testing.T) {
	ctx := context.Background()
	good := opID("x")
	tests := []struct{ name, id string }{
		{"empty", ""},
		{"an opaque name", "op-1"},
		{"upper case", strings.ToUpper(good)},
		{"no hyphens", strings.ReplaceAll(good, "-", "")},
		{"braced", "{" + good + "}"},
		{"urn", "urn:uuid:" + good},
		{"trailing space", good + " "},
		{"too long", good + "0"},
		{"version 4", good[:14] + "4" + good[15:]},
		{"version 1", good[:14] + "1" + good[15:]},
		{"variant 11", good[:19] + "c" + good[20:]},
		{"variant 0", good[:19] + "0" + good[20:]},
		{"not hexadecimal", good[:35] + "g"},
		{"misplaced hyphen", good[:8] + "0" + good[9:13] + "-" + good[14:]},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			spy := &spyCounter{Counter: NewMemory()}
			q := newTestQuota(t, spy)
			r := create("x")
			r.ID = tc.id
			d, err := q.Admit(ctx, r)
			if !errors.Is(err, ErrInvalid) || d != (Decision{}) {
				t.Fatalf("got %+v, %v; want ErrInvalid and no decision", d, err)
			}
			if spy.key != "" {
				t.Fatalf("the counter was called for a refused id: %q", spy.key)
			}
		})
	}
	// The good one is admitted, so the table above refuses for the id and not for another reason.
	if d, err := newTestQuota(t, NewMemory()).Admit(ctx, create("x")); err != nil || !d.Allowed() {
		t.Fatalf("a canonical id: %+v, %v", d, err)
	}
}

func TestAdmitRefusesAnIDOutsideTheBounds(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name    string
		offset  time.Duration // the id's time relative to the clock
		wantErr bool
	}{
		{"the same instant", 0, false},
		{"just inside, ahead", IDSkew, false},
		{"ahead of the bound", IDSkew + time.Millisecond, true},
		{"3 minutes ahead", 3 * time.Minute, true},
		{"a month ahead", 30 * 24 * time.Hour, true},
		{"5 minutes behind", -5 * time.Minute, false},
		{"just inside the max age", -DefaultIDMaxAge, false},
		{"behind the max age", -DefaultIDMaxAge - time.Millisecond, true},
		{"2 hours behind", -2 * time.Hour, true},
		{"8 days behind", -8 * 24 * time.Hour, true},
		{"the epoch", -time.Duration(testNow.UnixNano()), true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			spy := &spyCounter{Counter: NewMemory().WithClock(func() time.Time { return testNow })}
			q := newTestQuota(t, spy)
			d, err := q.Admit(ctx, createAt(testNow.Add(tc.offset), "x"))
			if tc.wantErr {
				if !errors.Is(err, ErrInvalid) || d != (Decision{}) || spy.key != "" {
					t.Fatalf("got %+v, %v, store called with %q; want ErrInvalid, no decision, no store call", d, err, spy.key)
				}
				return
			}
			if err != nil || !d.Allowed() {
				t.Fatalf("got %+v, %v", d, err)
			}
		})
	}
}

func TestAdmitIDSkewOption(t *testing.T) {
	ctx := context.Background()
	q := newTestQuota(t, NewMemory(), WithIDSkew(time.Hour))
	if d, err := q.Admit(ctx, createAt(testNow.Add(30*time.Minute), "x")); err != nil || !d.Allowed() {
		t.Fatalf("30 minutes ahead, with a skew of an hour: %+v, %v", d, err)
	}
	if _, err := q.Admit(ctx, createAt(testNow.Add(2*time.Hour), "y")); !errors.Is(err, ErrInvalid) {
		t.Fatalf("2 hours ahead: %v; want ErrInvalid", err)
	}
}

func TestAdmitIDMaxAgeOption(t *testing.T) {
	ctx := context.Background()
	q := newTestQuota(t, NewMemory(), WithIDMaxAge(10*time.Minute))
	if d, err := q.Admit(ctx, createAt(testNow.Add(-5*time.Minute), "x")); err != nil || !d.Allowed() {
		t.Fatalf("5 minutes behind, with a max age of 10 minutes: %+v, %v", d, err)
	}
	if _, err := q.Admit(ctx, createAt(testNow.Add(-30*time.Minute), "y")); !errors.Is(err, ErrInvalid) {
		t.Fatalf("30 minutes behind: %v; want ErrInvalid", err)
	}
	long := newTestQuota(t, NewMemory(), WithIDMaxAge(3*24*time.Hour))
	if d, err := long.Admit(ctx, createAt(testNow.Add(-2*24*time.Hour), "z")); err != nil || !d.Allowed() {
		t.Fatalf("2 days behind, with a max age of 3 days: %+v, %v", d, err)
	}
}

func TestAdmitIDMaxAgeDefault(t *testing.T) {
	ctx := context.Background()
	if DefaultIDMaxAge != time.Hour {
		t.Fatalf("DefaultIDMaxAge = %s", DefaultIDMaxAge)
	}
	// A margin below the default lowers the default: the counter that remembers an id must outlive it.
	q := newTestQuota(t, NewMemory(), WithMargin(30*time.Minute))
	if _, err := q.Admit(ctx, createAt(testNow.Add(-45*time.Minute), "x")); !errors.Is(err, ErrInvalid) {
		t.Fatalf("45 minutes behind, with a margin of 30 minutes: %v; want ErrInvalid", err)
	}
}

// A queue worker retries long after the first attempt, on the id it was given: it gets the original decision, and the unit counts once.
func TestAdmitLateRetryReplays(t *testing.T) {
	ctx := context.Background()
	for _, late := range []time.Duration{5 * time.Minute, 50 * time.Minute} {
		t.Run(late.String(), func(t *testing.T) {
			clock := &fakeClock{t: testNow}
			mem := NewMemory().WithClock(clock.Now)
			q, err := New(mem, ItemLimits(mem), []*Plan{testPlan(t)}, WithClock(clock.Now))
			if err != nil {
				t.Fatal(err)
			}
			r := create("op-1")
			first, err := q.Admit(ctx, r)
			if err != nil || !first.Allowed() || first.Replayed || first.Total != 1 {
				t.Fatalf("first: %+v, %v", first, err)
			}
			clock.Advance(late)
			retry, err := q.Admit(ctx, r)
			if err != nil || !retry.Allowed() || !retry.Replayed || retry.Key != first.Key || retry.Total != 1 {
				t.Fatalf("retry after %s: %+v, %v", late, retry, err)
			}
			if n, _ := peek(mem, first.Key); n != 1 {
				t.Fatalf("counter = %d after an attempt and a late retry", n)
			}
		})
	}
}

func TestAdmitRetryAfterTheMaxAgeIsRefused(t *testing.T) {
	ctx := context.Background()
	clock := &fakeClock{t: testNow}
	mem := NewMemory().WithClock(clock.Now)
	q, err := New(mem, ItemLimits(mem), []*Plan{testPlan(t)}, WithClock(clock.Now))
	if err != nil {
		t.Fatal(err)
	}
	r := create("op-1")
	if d, err := q.Admit(ctx, r); err != nil || !d.Allowed() {
		t.Fatalf("first: %+v, %v", d, err)
	}
	clock.Advance(2 * time.Hour)
	if d, err := q.Admit(ctx, r); !errors.Is(err, ErrInvalid) || d != (Decision{}) {
		t.Fatalf("retry after 2 hours: %+v, %v; want ErrInvalid", d, err)
	}
}

func TestAdmitDayPeriodAndOrganizationScope(t *testing.T) {
	ctx := context.Background()
	spy := &spyCounter{Counter: NewMemory().WithClock(func() time.Time { return testNow })}
	q := newTestQuota(t, spy)
	d, err := q.Admit(ctx, AdmitRequest{Product: "url-shortener", Scope: ScopeOrganization, ScopeID: "org-9", Meter: "api.calls", Amount: 4, ID: opID("m-1")})
	if err != nil || !d.Allowed() {
		t.Fatalf("%+v, %v", d, err)
	}
	if spy.key != "url-shortener/org-9/api.calls/2026-12-10" || d.Key != spy.key || spy.ceiling != 5000 || spy.delta != 4 || spy.idemKey != opID("m-1") {
		t.Fatalf("store call: %+v", spy)
	}
}

func TestAdmitKeyAndExpiry(t *testing.T) {
	ctx := context.Background()
	spy := &spyCounter{Counter: NewMemory().WithClock(func() time.Time { return testNow })}
	q := newTestQuota(t, spy)
	if _, err := q.Admit(ctx, create("op-1")); err != nil {
		t.Fatal(err)
	}
	if want := "url-shortener/cust-1/links.created/2026-12"; spy.key != want {
		t.Errorf("key = %q, want %q", spy.key, want)
	}
	if want := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC).Add(DefaultMargin); !spy.expiresAt.Equal(want) {
		t.Errorf("expiresAt = %v, want the end of the period plus the margin, %v", spy.expiresAt, want)
	}

	q = newTestQuota(t, spy, WithMargin(time.Hour))
	if _, err := q.Admit(ctx, create("op-2")); err != nil {
		t.Fatal(err)
	}
	if want := time.Date(2027, 1, 1, 1, 0, 0, 0, time.UTC); !spy.expiresAt.Equal(want) {
		t.Errorf("expiresAt with a margin of an hour = %v, want %v", spy.expiresAt, want)
	}
}

func TestAdmitFailModes(t *testing.T) {
	ctx := context.Background()
	storeDown := errors.New("connection refused")
	tests := []struct {
		name        string
		req         AdmitRequest
		err         error
		wantOutcome Outcome
		wantFlagged bool
		wantStatus  int
	}{
		{"closed line, store down", create("a"), storeDown, OutcomeUnavailable, false, 503},
		{"open line, store down", AdmitRequest{Product: "url-shortener", Scope: ScopeOrganization, ScopeID: "org-9", Meter: "api.calls", Amount: 1, ID: opID("a")}, storeDown, OutcomeAdmitted, true, 200},
		{"closed line, store throttled", create("a"), context.DeadlineExceeded, OutcomeUnavailable, false, 503},
		{"closed line, the store's refusal is not the ceiling", create("a"), errors.New("resource_exhausted: throughput"), OutcomeUnavailable, false, 503},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			q := newTestQuota(t, errCounter{tc.err})
			d, err := q.Admit(ctx, tc.req)
			if err != nil {
				t.Fatal(err)
			}
			if d.Outcome != tc.wantOutcome || d.Flagged != tc.wantFlagged || d.HTTPStatus() != tc.wantStatus {
				t.Fatalf("got %+v, status %d", d, d.HTTPStatus())
			}
			if d.Outcome == OutcomeUnavailable && d.HTTPStatus() == http.StatusPaymentRequired {
				t.Fatal("an outage was reported as exhausted")
			}
			if d.Total != 0 || d.Remaining != 0 {
				t.Errorf("a decision without an answer carries a number: %+v", d)
			}
		})
	}
}

func TestAdmitCancelledContextIsNotAFailMode(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for name, c := range map[string]Counter{"memory": NewMemory(), "dead store": errCounter{errors.New("down")}} {
		q := newTestQuota(t, c)
		if d, err := q.Admit(ctx, create("a")); !errors.Is(err, context.Canceled) {
			t.Errorf("%s: %+v, %v; want context.Canceled", name, d, err)
		}
	}
}

func TestAdmitContextCancelledDuringTheCall(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	q := newTestQuota(t, cancellingCounter{errCounter{errors.New("interrupted")}, cancel})
	if d, err := q.Admit(ctx, create("a")); !errors.Is(err, context.Canceled) {
		t.Fatalf("%+v, %v; want context.Canceled, not an open-fail admission", d, err)
	}
}

type cancellingCounter struct {
	errCounter
	cancel func()
}

func (c cancellingCounter) Add(context.Context, string, int64, int64, time.Time, string) (AddResult, error) {
	c.cancel()
	return AddResult{}, errors.New("interrupted")
}

func (c cancellingCounter) GetItem(context.Context, string) ([]byte, bool, error) {
	c.cancel()
	return nil, false, errors.New("interrupted")
}

func TestAdmitRefusesWhatItCannotDecide(t *testing.T) {
	ctx := context.Background()
	q := newTestQuota(t, NewMemory())
	tests := []struct {
		name string
		req  func(AdmitRequest) AdmitRequest
	}{
		{"unknown product", func(r AdmitRequest) AdmitRequest { r.Product = "other"; return r }},
		{"unknown meter", func(r AdmitRequest) AdmitRequest { r.Meter = "links.deleted"; return r }},
		{"wrong scope for the meter", func(r AdmitRequest) AdmitRequest { r.Scope = ScopeOrganization; return r }},
		{"no scope", func(r AdmitRequest) AdmitRequest { r.Scope = ""; return r }},
		{"no scope id", func(r AdmitRequest) AdmitRequest { r.ScopeID = ""; return r }},
		{"scope id with a slash", func(r AdmitRequest) AdmitRequest { r.ScopeID = "a/b"; return r }},
		{"scope id with a space", func(r AdmitRequest) AdmitRequest { r.ScopeID = "a b"; return r }},
		{"scope id not ASCII", func(r AdmitRequest) AdmitRequest { r.ScopeID = "café"; return r }},
		{"scope id too long", func(r AdmitRequest) AdmitRequest { r.ScopeID = strings.Repeat("a", 129); return r }},
		{"no id", func(r AdmitRequest) AdmitRequest { r.ID = ""; return r }},
		{"an id that is not a UUIDv7", func(r AdmitRequest) AdmitRequest { r.ID = "op-1"; return r }},
		{"zero amount", func(r AdmitRequest) AdmitRequest { r.Amount = 0; return r }},
		{"negative amount", func(r AdmitRequest) AdmitRequest { r.Amount = -1; return r }},
		{"amount over the bound", func(r AdmitRequest) AdmitRequest { r.Amount = MaxCeiling + 1; return r }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			d, err := q.Admit(ctx, tc.req(create("op")))
			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("got %+v, %v; want ErrInvalid", d, err)
			}
			if d != (Decision{}) {
				t.Errorf("an invalid request got a decision: %+v", d)
			}
		})
	}
}

func TestAdmitDoesNotMaskACounterContractBreak(t *testing.T) {
	q := newTestQuota(t, errCounter{ErrInvalid})
	if _, err := q.Admit(context.Background(), create("a")); !errors.Is(err, ErrInvalid) {
		t.Fatalf("got %v; an ErrInvalid from the store is a bug, not an outage", err)
	}
}

func TestNew(t *testing.T) {
	p := testPlan(t)
	other := *p
	tests := []struct {
		name    string
		counter Counter
		plans   []*Plan
		opts    []Option
		wantErr bool
	}{
		{"ok", NewMemory(), []*Plan{p}, nil, false},
		{"no plans is ok", NewMemory(), nil, nil, false},
		{"no counter", nil, []*Plan{p}, nil, true},
		{"nil plan", NewMemory(), []*Plan{nil}, nil, true},
		{"invalid plan", NewMemory(), []*Plan{{Product: "x"}}, nil, true},
		{"two plans for a product", NewMemory(), []*Plan{p, &other}, nil, true},
		{"negative margin", NewMemory(), []*Plan{p}, []Option{WithMargin(-1)}, true},
		{"zero id skew", NewMemory(), []*Plan{p}, []Option{WithIDSkew(0)}, true},
		{"negative id skew", NewMemory(), []*Plan{p}, []Option{WithIDSkew(-time.Second)}, true},
		{"negative id max age", NewMemory(), []*Plan{p}, []Option{WithIDMaxAge(-time.Second)}, true},
		{"id max age over the margin", NewMemory(), []*Plan{p}, []Option{WithIDMaxAge(DefaultMargin + time.Second)}, true},
		{"id max age over a short margin", NewMemory(), []*Plan{p}, []Option{WithMargin(time.Hour), WithIDMaxAge(2 * time.Hour)}, true},
		{"id max age equal to the margin", NewMemory(), []*Plan{p}, []Option{WithIDMaxAge(DefaultMargin)}, false},
		{"a short margin lowers the default max age", NewMemory(), []*Plan{p}, []Option{WithMargin(time.Hour)}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := New(tc.counter, NewMemoryLimits(), tc.plans, tc.opts...)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tc.wantErr)
			}
		})
	}
	if _, err := New(NewMemory(), nil, []*Plan{p}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("no limits: %v; want ErrInvalid, and no default that would keep them beside the counters", err)
	}
	if ItemLimits(nil) != nil {
		t.Fatal("ItemLimits(nil) is not nil, so New would not refuse it")
	}
}

func TestOutcomeStatuses(t *testing.T) {
	for o, want := range map[Outcome]int{OutcomeAdmitted: 200, OutcomeExhausted: 402, OutcomeUnavailable: 503} {
		if got := (Decision{Outcome: o}).HTTPStatus(); got != want {
			t.Errorf("%s: status %d, want %d", o, got, want)
		}
	}
}

func itoa(i int) string {
	const digits = "0123456789"
	if i == 0 {
		return "0"
	}
	var b []byte
	for ; i > 0; i /= 10 {
		b = append([]byte{digits[i%10]}, b...)
	}
	return string(b)
}
