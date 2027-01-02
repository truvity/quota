package service_test

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	"github.com/truvity/quota"
	pb "github.com/truvity/quota/gen/quota/v1alpha1"
)

func TestInitAndServe(t *testing.T) {
	s := newStack(t)
	if out, err := s.initLimits(); err == nil || !strings.Contains(out, "there already") {
		t.Fatalf("a second init-limits: %v %s", err, out)
	}
	s.a.setLimit(t, meterClosed, "c-blocked", 0)
	if got := s.b.one(meterClosed, "c-blocked"); got.outcome != pb.Outcome_OUTCOME_EXHAUSTED {
		t.Fatalf("a ceiling of 0 set through the other copy: %s", got)
	}
	if got := s.b.one(meterClosed, "c1"); !got.counted() {
		t.Fatalf("%s", got)
	}
	if got := s.a.used(t, meterClosed, "c1"); got != 1 {
		t.Fatalf("used %d", got)
	}

	// A second driver over the limits' table, given as the counters': one table under two sockets.
	other := &table{schema: s.limits.schema, role: s.limits.role, passwordFile: s.limits.passwordFile, socket: s.limits.socket + "2"}
	s.startDriver(other)
	p := startProcess(t, "one table", svcBin, s.serveArgs(s.freeAddress(), s.freeAddress(), other.socket, s.limits.socket)...)
	select {
	case <-p.done:
	case <-time.After(10 * time.Second):
		t.Fatal("the service serves with one table for both")
	}
	if code := p.cmd.ProcessState.ExitCode(); code != 2 || !strings.Contains(p.log.String(), "one table") {
		t.Fatalf("exit %d: %s", code, p.log)
	}
}

// burst sends n calls of one unit each, by turns to the two copies, and returns the ids and the answers.
func (s *stack) burst(meter, customer string, n int) ([]string, []answer) {
	ids, answers := make([]string, n), make([]answer, n)
	var wg sync.WaitGroup
	for i := range n {
		ids[i] = newID()
		c := s.a
		if i%2 == 1 {
			c = s.b
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			answers[i] = c.admit(meter, customer, ids[i], 1)
		}()
	}
	wg.Wait()
	return ids, answers
}

// holdCounters locks the customer's counters in a transaction of the test, so that every add to them waits in the database until
// release is called.
func (s *stack) holdCounters(customer string) (tx pgx.Tx, release func()) {
	s.t.Helper()
	ctx := context.Background()
	tx, err := s.owner.Begin(ctx)
	if err != nil {
		s.t.Fatal(err)
	}
	release = func() { _ = tx.Rollback(ctx) } // a second call does nothing
	tag, err := tx.Exec(ctx, "SELECT key FROM "+pgx.Identifier{s.counters.schema, "items"}.Sanitize()+" WHERE key LIKE $1 FOR UPDATE",
		quota.Key(product, customer, "%", "%"))
	if err != nil || tag.RowsAffected() == 0 {
		release()
		s.t.Fatalf("no counter of %s was locked: %v", customer, err)
	}
	return tx, release
}

// awaitBlocked returns once a statement of another session waits for a lock that tx holds.
func (s *stack) awaitBlocked(tx pgx.Tx) {
	s.t.Helper()
	ctx := context.Background()
	var holder int32
	if err := tx.QueryRow(ctx, "SELECT pg_backend_pid()").Scan(&holder); err != nil {
		s.t.Fatal(err)
	}
	deadline := time.Now().Add(20 * time.Second)
	for {
		var waiting int
		err := s.owner.QueryRow(ctx, "SELECT count(*) FROM pg_stat_activity WHERE $1 = ANY(pg_blocking_pids(pid))", holder).Scan(&waiting)
		if err != nil {
			s.t.Fatal(err)
		}
		if waiting > 0 {
			return
		}
		if time.Now().After(deadline) {
			s.t.Fatal("no call reached the held counter")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// decided is the answer a caller ends with: a call that got no decision is repeated with the same id, which counts once.
func (s *stack) decided(c *copyOf, meter, customer, id string, a answer) answer {
	deadline := time.Now().Add(15 * time.Second)
	for (a.err != nil || a.outcome == pb.Outcome_OUTCOME_UNAVAILABLE) && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
		a = c.admit(meter, customer, id, 1)
	}
	return a
}

func TestBurstAtNinetyNineAdmitsOne(t *testing.T) {
	s := newStack(t)
	s.at99(meterClosed, "c1")
	ids, answers := s.burst(meterClosed, "c1", 40)
	admitted := 0
	for i, a := range answers {
		switch a = s.decided(s.b, meterClosed, "c1", ids[i], a); {
		case a.counted():
			admitted++
		case a.err != nil || a.outcome != pb.Outcome_OUTCOME_EXHAUSTED:
			t.Errorf("%s", a)
		}
	}
	if used := s.b.used(t, meterClosed, "c1"); admitted != 1 || used != 100 {
		t.Fatalf("admitted %d, used %d; want 1 and 100", admitted, used)
	}
}

// A copy is killed while calls of it run. That it hits running calls does not depend on the machine's speed: the counter is held in
// the database, the first calls go to that copy alone, and it is killed once one of them is known to wait there.
func TestOneCopyKilledInTheMiddle(t *testing.T) {
	// patient: no call may end on its own while the counter is held.
	s := newStack(t, patient)
	s.at99(meterClosed, "c1")
	tx, release := s.holdCounters("c1")
	defer release()

	const calls = 80
	ids, answers := make([]string, calls), make([]answer, calls)
	var wg sync.WaitGroup
	var ended atomic.Int64 // calls of copy a that have ended
	send := func(i int, c *copyOf) {
		ids[i] = newID()
		wg.Add(1)
		go func() {
			defer wg.Done()
			answers[i] = c.admit(meterClosed, "c1", ids[i], 1)
			if c == s.a {
				ended.Add(1)
			}
		}()
	}
	for i := 0; i < calls; i += 2 {
		send(i, s.a)
	}
	s.awaitBlocked(tx) // only copy a has been asked: the call that waits is one of its calls
	for i := 1; i < calls; i += 2 {
		send(i, s.b)
	}
	early := ended.Load()
	s.a.kill()
	release()
	wg.Wait()
	if early != 0 {
		t.Fatalf("%d calls of the copy had ended before the kill: the machine stood still for longer than the service waits", early)
	}

	admitted, lost, cut, winner := 0, 0, 0, ""
	for i, a := range answers {
		// A caller that got no decision repeats the same operation on the copy that is left.
		if a.err != nil || a.outcome == pb.Outcome_OUTCOME_UNAVAILABLE {
			lost++
		}
		if i%2 == 0 && a.err != nil {
			cut++
		}
		switch a = s.decided(s.b, meterClosed, "c1", ids[i], a); {
		case a.counted():
			admitted++
			winner = ids[i]
		case a.err != nil || a.outcome != pb.Outcome_OUTCOME_EXHAUSTED:
			t.Errorf("%s", a)
		}
	}
	t.Logf("%d calls of 80 were repeated after the kill, %d of them cut off by it", lost, cut)
	if cut == 0 {
		t.Fatal("the kill lost no call: the test showed nothing about repeats")
	}
	if used := s.b.used(t, meterClosed, "c1"); admitted != 1 || used != 100 {
		t.Fatalf("admitted %d, used %d; want 1 and 100", admitted, used)
	}
	// The id that was admitted, asked once more, is answered as admitted and not counted again.
	again := s.decided(s.b, meterClosed, "c1", winner, s.b.admit(meterClosed, "c1", winner, 1))
	if used := s.b.used(t, meterClosed, "c1"); !again.counted() || used != 100 {
		t.Fatalf("the admitted id, asked again: %s, used %d; want admitted and 100", again, used)
	}
}

// neverLetIn fails unless a customer is refused on the closed line and admitted only with the flag on the open one, by both copies.
func (s *stack) neverLetIn(customer string) {
	s.t.Helper()
	for _, c := range []*copyOf{s.a, s.b} {
		if got := c.one(meterClosed, customer); got.err != nil || got.outcome != pb.Outcome_OUTCOME_UNAVAILABLE {
			s.t.Fatalf("%s on the closed line: %s, want unavailable", customer, got)
		}
		if got := c.one(meterOpen, customer); got.err != nil || got.outcome != pb.Outcome_OUTCOME_ADMITTED || !got.flagged {
			s.t.Fatalf("%s on the open line: %s, want admitted and flagged", customer, got)
		}
	}
}

func TestTheLimitsTablesEmptiedWhileRunning(t *testing.T) {
	s := newStack(t)
	for _, meter := range []string{meterClosed, meterOpen} {
		s.a.setLimit(t, meter, "c-blocked", 0)
		if got := s.b.one(meter, "c-blocked"); got.outcome != pb.Outcome_OUTCOME_EXHAUSTED {
			t.Fatalf("%s: %s", meter, got)
		}
	}
	schema := pgx.Identifier{s.limits.schema}.Sanitize()
	s.exec(fmt.Sprintf("TRUNCATE %[1]s.items, %[1]s.entries, %[1]s.keys, %[1]s.log", schema))
	// No pause: the next call already has to see it.
	s.neverLetIn("c-blocked")
	s.neverLetIn("c-free")
	for name, err := range map[string]error{
		"GetLimit": s.a.getLimit("c-blocked"),
		"Usage": func() error {
			_, err := s.b.usage("c-blocked")
			return err
		}(),
	} {
		if connect.CodeOf(err) != connect.CodeUnavailable {
			t.Errorf("%s: %v, want unavailable", name, err)
		}
	}
}

// eventually repeats a call until it is decided by the store again.
func (s *stack) eventually(c *copyOf, customer string) {
	s.t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		got := c.one(meterClosed, customer)
		if got.counted() {
			return
		}
		if time.Now().After(deadline) {
			s.t.Fatalf("the store's answer did not come back: %s", got)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestTheCountersDriverStoppedAndStartedAgain(t *testing.T) {
	s := newStack(t)
	if got := s.a.one(meterClosed, "c1"); !got.counted() {
		t.Fatalf("%s", got)
	}
	s.counters.driver.stop()
	s.neverLetIn("c1") // by the Plan: closed refuses, open lets pass with the flag
	if !s.a.ready() || !s.b.ready() {
		t.Fatal("a copy is not ready")
	}
	s.startDriver(s.counters)
	s.eventually(s.a, "c1")
	s.eventually(s.b, "c1")
	// A call that ran out of time after the restart may have been counted all the same.
	if got := s.a.used(t, meterClosed, "c1"); got < 3 {
		t.Fatalf("used %d, want 3 or more", got)
	}
}

func TestADriverReplacedUnderCalls(t *testing.T) {
	for _, which := range []string{"counters", "limits"} {
		t.Run(which, func(t *testing.T) {
			s := newStack(t)
			s.a.setLimit(t, meterClosed, "c1", 1_000_000)
			tb := s.counters
			if which == "limits" {
				tb = s.limits
			}
			var admitted, unavailable atomic.Int64
			stop, done := make(chan struct{}), make(chan struct{})
			go func() {
				defer close(done)
				for i := 0; ; i++ {
					select {
					case <-stop:
						return
					case <-time.After(5 * time.Millisecond):
					}
					c := []*copyOf{s.a, s.b}[i%2]
					switch got := c.one(meterClosed, "c1"); {
					case got.counted():
						admitted.Add(1)
					case got.err == nil && got.outcome == pb.Outcome_OUTCOME_UNAVAILABLE:
						unavailable.Add(1)
					default:
						t.Errorf("%s", got)
						return
					}
				}
			}()
			time.Sleep(300 * time.Millisecond)
			tb.driver.stop()
			time.Sleep(200 * time.Millisecond)
			s.startDriver(tb)
			time.Sleep(500 * time.Millisecond)
			close(stop)
			<-done
			s.eventually(s.a, "c1")
			n, u := admitted.Load()+1, unavailable.Load()
			used := s.b.used(t, meterClosed, "c1")
			t.Logf("admitted %d, unavailable %d, counted %d", n, u, used)
			if u == 0 || used < n || used > n+u {
				t.Fatalf("admitted %d, unavailable %d, counted %d", n, u, used)
			}
		})
	}
}

// The database does not answer: another transaction holds the counter's row, or the limits' table.
func TestTheDatabaseHangs(t *testing.T) {
	for _, which := range []string{"the counter's row", "the limits' table"} {
		t.Run(which, func(t *testing.T) {
			s := newStack(t)
			// A customer with a limit on each line, and a counter on each.
			for _, meter := range []string{meterClosed, meterOpen} {
				s.a.setLimit(t, meter, "c1", 10)
				if got := s.a.one(meter, "c1"); !got.counted() {
					t.Fatalf("%s", got)
				}
			}
			ctx := context.Background()
			tx, err := s.owner.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback(ctx) }()
			if which == "the limits' table" {
				_, err = tx.Exec(ctx, "LOCK TABLE "+pgx.Identifier{s.limits.schema, "items"}.Sanitize()+" IN ACCESS EXCLUSIVE MODE")
			} else {
				var tag interface{ RowsAffected() int64 }
				tag, err = tx.Exec(ctx, "SELECT key FROM "+pgx.Identifier{s.counters.schema, "items"}.Sanitize()+" WHERE key LIKE $1 FOR UPDATE",
					quota.Key(product, "c1", "%", "%"))
				if err == nil && tag.RowsAffected() != 2 {
					t.Fatalf("locked %d counters, want 2", tag.RowsAffected())
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			began := time.Now()
			s.neverLetIn("c1")
			if took := time.Since(began); took > 4*storeTimeout+2*time.Second {
				t.Errorf("four calls took %s", took)
			}
			if !s.a.ready() || !s.b.ready() {
				t.Fatal("a copy is not ready")
			}
			if err := tx.Rollback(ctx); err != nil {
				t.Fatal(err)
			}
			s.eventually(s.a, "c1")
			s.eventually(s.b, "c1")
		})
	}
}

// rss is the resident memory of a process, in KiB.
func rss(t testing.TB, p *process) int {
	t.Helper()
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", p.cmd.Process.Pid))
	if err != nil {
		t.Skip("no /proc here")
	}
	for _, line := range strings.Split(string(b), "\n") {
		if f := strings.Fields(line); len(f) > 1 && f[0] == "VmRSS:" {
			n, _ := strconv.Atoi(f[1])
			return n
		}
	}
	t.Fatal("no VmRSS")
	return 0
}

// The memory after 1000 calls, for the record of a run: it asserts nothing about it.
func TestMemoryAfterAThousandCalls(t *testing.T) {
	s := newStack(t)
	s.a.setLimit(t, meterBench, "c1", quota.MaxCeiling)
	for i := range 1000 {
		customer, id := []string{"c1", "c-free"}[i%2], newID()
		if got := s.decided(s.a, meterBench, customer, id, s.a.admit(meterBench, customer, id, 1)); !got.counted() {
			t.Fatalf("call %d: %s", i, got)
		}
	}
	t.Logf("resident memory after 1000 calls: service %d KiB, driver of the counters %d KiB, driver of the limits %d KiB",
		rss(t, s.a.process), rss(t, s.counters.driver), rss(t, s.limits.driver))
}
