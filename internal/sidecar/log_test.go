package sidecar

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	emitconformance "github.com/truvity/audit/emitter/conformance"
	emitpb "github.com/truvity/audit/emitter/gen/audit/emitter/v1alpha1"

	"github.com/truvity/quota"
	"github.com/truvity/quota/conformance"
)

// logged is a reporter whose clock and lines a test holds.
type logged struct {
	*reporter
	out bytes.Buffer
	at  time.Time
}

func newLogged() *logged {
	l := &logged{at: time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)}
	l.reporter = newReporter(slog.New(slog.NewTextHandler(&l.out, nil)), func() time.Time { return l.at })
	return l
}

// take returns the lines since the last take.
func (l *logged) take() []string {
	s := strings.TrimSpace(l.out.String())
	l.out.Reset()
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

func (l *logged) want(t *testing.T, step string, parts ...[]string) {
	t.Helper()
	got := l.take()
	if len(got) != len(parts) {
		t.Fatalf("%s: %d lines, want %d: %q", step, len(got), len(parts), got)
	}
	for i, ps := range parts {
		for _, p := range ps {
			if !strings.Contains(got[i], p) {
				t.Errorf("%s: line %d has no %q: %s", step, i, p, got[i])
			}
		}
	}
}

func TestStoreAwayIsToldOnceAMinute(t *testing.T) {
	l, ctx := newLogged(), context.Background()
	away := quota.Event{Call: quota.CallAdmit, Product: "demo", Meter: "demo.things", Outcome: quota.OutcomeUnavailable, Err: errors.New("dial failed")}
	ok := quota.Event{Call: quota.CallAdmit, Product: "demo", Meter: "demo.things", Outcome: quota.OutcomeAdmitted}

	l.quotaEvent(ctx, ok)
	l.want(t, "a call that worked")
	for range 5 {
		l.quotaEvent(ctx, away)
	}
	l.want(t, "the start of an outage", []string{"level=WARN", "the store gives no answer", "call=admit", "outcome=unavailable", "count=1", "dial failed"})
	l.at = l.at.Add(logEvery)
	l.quotaEvent(ctx, away)
	l.want(t, "an outage that goes on", []string{"count=5"})
	l.quotaEvent(ctx, ok)
	l.quotaEvent(ctx, ok)
	l.want(t, "the end", []string{"level=INFO", "the store answers again"})
}

func TestRefusedIsToldOnceAMinuteForEachMeter(t *testing.T) {
	l, ctx := newLogged(), context.Background()
	refused := func(meter string) quota.Event {
		return quota.Event{Call: quota.CallAdmit, Product: "demo", Meter: meter, Outcome: quota.OutcomeExhausted}
	}
	for range 3 {
		l.quotaEvent(ctx, refused("demo.things"))
	}
	l.quotaEvent(ctx, refused("demo.others"))
	l.want(t, "two meters", []string{"refused at the ceiling", "meter=demo.things", "count=1"}, []string{"meter=demo.others"})
	l.at = l.at.Add(logEvery)
	l.quotaEvent(ctx, refused("demo.things"))
	l.want(t, "a minute later", []string{"count=3"})
}

func TestABugIsAnError(t *testing.T) {
	l := newLogged()
	l.quotaEvent(context.Background(), quota.Event{Call: quota.CallAdmit, Product: "demo", Meter: "demo.things", Err: quota.ErrInvalid})
	l.want(t, "a malformed store call", []string{"level=ERROR", "this is a bug"})
}

// TestServeLogs runs the sidecar with both services, takes the store and the transport away, and reads its stderr. No line holds the customer.
func TestServeLogs(t *testing.T) {
	path := sock(t)
	store, sink := conformance.NewOutage(quota.NewMemory()), &emitconformance.Sink{}
	args := append([]string{"--services", "quota,emit", "--plan", writePlan(t, planJSON)}, emitArgs(writeTable(t, tableJSON))...)
	stderr := start(t, path, &Deps{Counter: store, Limits: store.Limits(quota.NewMemoryLimits()), Transport: sink}, args...)
	c, ctx := client(path), context.Background()

	store.Set(true)
	admit(t, c, "secret-customer", newID(t))
	store.Set(false)
	for range 3 { // the ceiling of the Plan is 2
		admit(t, c, "secret-customer", newID(t))
	}
	sink.SetDown(true)
	if _, err := emitClient(path).EmitRequired(ctx, connect.NewRequest(&emitpb.EmitRequiredRequest{Event: callEvent("demo.call")})); err == nil {
		t.Fatal("EmitRequired passed with the transport away")
	}

	got := stderr()
	for _, want := range []string{
		`msg="quota-sidecar starting" version=test services=quota,emit`,
		`level=WARN msg="the store gives no answer" call=admit product=demo meter=demo.things outcome=unavailable flagged=false count=1 err="conformance: the store is down"`,
		`level=INFO msg="the store answers again"`,
		`level=INFO msg="refused at the ceiling" call=admit product=demo meter=demo.things count=1`,
		`level=WARN msg="an audit message was not handed on" procedure=/audit.emitter.v1alpha1.EmitterService/EmitRequired code=unavailable reason=upstream count=1`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("stderr has no line %s\n%s", want, got)
		}
	}
	if strings.Contains(got, "secret-customer") {
		t.Errorf("stderr names the customer:\n%s", got)
	}
}
