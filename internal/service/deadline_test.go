package service_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/truvity/quota"
	pb "github.com/truvity/quota/gen/quota/v1alpha1"
	"github.com/truvity/quota/internal/service"
)

// A caller's short deadline never makes a healthy store look silent. The drivers are real sockets, so each call of a store carries its
// deadline to the driver, which gives up when it passes; and they are slow against the caller's deadline, not against the store's
// budget.
func TestACallersShortDeadlineFlagsNothing(t *testing.T) {
	e := newEnv(t)
	limits := quota.NewMemory()
	withMarker(limits)
	counters, limitsSocket := serveSlowDriver(t, quota.NewMemory(), time.Millisecond), serveSlowDriver(t, limits, time.Millisecond)
	addr := freeAddress(t)
	ctx, cancel := context.WithCancel(context.Background())
	var log syncBuffer
	done := make(chan int, 1)
	args := append(e.args(), "--store-socket", counters, "--limits-store-socket", limitsSocket, "--listen", addr)
	go func() { done <- service.Run(ctx, "test", args, &log, &log, nil) }()
	stopped := false
	stop := func() {
		if !stopped {
			stopped = true
			cancel()
			<-done
		}
	}
	defer stop()
	c := e.client(t, &instance{addr: addr}, e.good(t, "spender"))
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if _, err := c.Admit(context.Background(), admitRequest(product, meterOpen, "c1", newID())); err == nil {
			break
		} else if time.Now().After(deadline) {
			t.Fatal(err, log.String())
		}
	}

	// The deadlines run from 1 ms to twice what a call takes here, which the load of the machine decides, so that some calls
	// make it and some do not.
	began := time.Now()
	for range 10 {
		if _, err := c.Admit(context.Background(), admitRequest(product, meterOpen, "c1", newID())); err != nil {
			t.Fatal(err)
		}
	}
	span := max(10*time.Millisecond, 2*time.Since(began)/10)

	var answered, late int
	for round := range 200 {
		short, done := context.WithTimeout(context.Background(), time.Millisecond+span*time.Duration(round%10)/9)
		res, err := c.Admit(short, admitRequest(product, meterOpen, "c1", newID()))
		done()
		switch {
		case err != nil:
			if code := connect.CodeOf(err); code != connect.CodeDeadlineExceeded && code != connect.CodeCanceled {
				t.Fatal(err)
			}
			late++
		case res.Msg.GetFlagged() || res.Msg.GetOutcome() == pb.Outcome_OUTCOME_UNAVAILABLE:
			t.Fatalf("round %d: %v flagged %v", round, res.Msg.GetOutcome(), res.Msg.GetFlagged())
		default:
			answered++
		}
	}
	time.Sleep(300 * time.Millisecond)
	stop()
	// The server may have decided a call whose caller had gone: the log says what it decided.
	for _, line := range []string{"admitted without the store's answer", "the store gives no answer"} {
		if strings.Contains(log.String(), line) {
			t.Errorf("the service logged %q", line)
		}
	}
	if late == 0 || answered == 0 {
		t.Errorf("answered %d, late %d: the deadlines did not straddle the store's time", answered, late)
	}
}
