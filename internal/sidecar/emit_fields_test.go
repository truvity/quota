package sidecar

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	"atoom.id/common/refusal"

	"github.com/truvity/audit/emitter"
	"github.com/truvity/audit/emitter/conformance"
	pb "github.com/truvity/audit/emitter/gen/audit/emitter/v1alpha1"
)

// The fields that audit's emit service gained in emitter v0.35.0 and v0.36.0 go from the request, through the sidecar's own emitter and its
// socket, into the message: release, caller_lost, correlation_id and subject.pseudonym.

// member is the value at the dotted path of the first object of v, at any depth, that has it: a message is a record, or an envelope that
// holds one.
func member(v any, path string) any {
	head, rest, deeper := strings.Cut(path, ".")
	switch x := v.(type) {
	case map[string]any:
		if y, ok := x[head]; ok {
			if !deeper {
				return y
			}
			if z := member(y, rest); z != nil {
				return z
			}
		}
		for _, y := range x {
			if z := member(y, path); z != nil {
				return z
			}
		}
	case []any:
		for _, y := range x {
			if z := member(y, path); z != nil {
				return z
			}
		}
	}
	return nil
}

// decode is the record of a message: the message itself, or the record of the envelope that also holds its usage events.
func decode(t *testing.T, payload []byte) any {
	t.Helper()
	record, _, err := emitter.SplitPayload(payload)
	if err != nil {
		t.Fatalf("the message cannot be split: %v", err)
	}
	d := json.NewDecoder(bytes.NewReader(record))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		t.Fatalf("the record is not JSON: %v", err)
	}
	return v
}

// want holds the members of the message to the values, each written as JSON.
func want(t *testing.T, what string, payload []byte, members map[string]string) {
	t.Helper()
	msg := decode(t, payload)
	for path, value := range members {
		got, err := json.Marshal(member(msg, path))
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != value {
			t.Errorf("%s: %s is %s, want %s: %s", what, path, got, value, payload)
		}
	}
}

func TestEmitFieldsReachTheMessage(t *testing.T) {
	path := sock(t)
	sink := &conformance.Sink{}
	start(t, path, &Deps{Transport: sink}, append([]string{"--services", "emit"}, emitArgs(writeTable(t, tableJSON))...)...)
	c := emitClient(path)
	ctx := context.Background()

	// The ready pseudonym of this month; the sidecar has no key host, and needs none for it.
	pseudonym, err := emitter.FormatPseudonym(time.Now().UTC().Format("200601"), make([]byte, 16))
	if err != nil {
		t.Fatal(err)
	}
	const since = int64(1_700_000_000_000)
	event := func(action string) *pb.Event {
		e := callEvent(action)
		e.Tenant = "acme"
		e.Release = "2.3.4" // the sidecar's own is 1.0.0
		e.CorrelationId = "Req_1-a"
		e.Subject = &pb.Subject{Tenant: "acme", Kind: "person", Pseudonym: pseudonym}
		return e
	}
	base := map[string]string{
		"metadata.product.version": `"2.3.4"`,
		"metadata.correlation_uid": `"Req_1-a"`,
	}
	lost := map[string]string{
		"unmapped.demo.caller_lost.process": `"0123456789abcdef"`,
		"unmapped.demo.caller_lost.total":   `3`,
		"unmapped.demo.caller_lost.since":   `1700000000000`,
	}
	withLost := func(e *pb.Event) *pb.Event {
		e.CallerLost = &pb.CallerLost{Process: "0123456789abcdef", Total: 3, Since: since}
		return e
	}
	// sent is the one message of the call that was made.
	sent := func(what string, err error) []byte {
		t.Helper()
		if err != nil {
			p, _ := refusal.FieldPath(err)
			t.Fatalf("%s: %v (field %s)", what, err, p)
		}
		got := sink.Take()
		if len(got) != 1 {
			t.Fatalf("%s sent %d messages", what, len(got))
		}
		return got[0].Payload
	}
	check := func(what string, payload []byte, members ...map[string]string) {
		t.Helper()
		for _, m := range members {
			want(t, what, payload, m)
		}
		// An API Activity record names its subject as a resource.
		if r, _ := json.Marshal(member(decode(t, payload), "resources")); !strings.Contains(string(r), `"uid":"`+pseudonym+`"`) {
			t.Errorf("%s: the pseudonym is not the record's subject: %s", what, payload)
		}
	}

	_, err = c.Emit(ctx, connect.NewRequest(&pb.EmitRequest{Event: withLost(event("demo.call"))}))
	check("Emit", sent("Emit", err), base, lost)

	metered := event("demo.metered")
	metered.Usage = &pb.Usage{CustomerId: "cust-1", ProductId: "demo", Uses: []*pb.Use{{Meter: "demo.requests", Amount: 1}}}
	_, err = c.EmitRequired(ctx, connect.NewRequest(&pb.EmitRequiredRequest{Event: withLost(metered)}))
	check("EmitRequired", sent("EmitRequired", err), base, lost)

	// The outbox path. BuildMessage takes no caller_lost, since its message is sent later.
	metered.CallerLost = nil
	built, err := c.BuildMessage(ctx, connect.NewRequest(&pb.BuildMessageRequest{Event: metered}))
	if err != nil {
		t.Fatalf("BuildMessage: %v", err)
	}
	check("BuildMessage", built.Msg.GetPayload(), base)
	_, err = c.SendMessage(ctx, connect.NewRequest(&pb.SendMessageRequest{Id: built.Msg.GetMessageId(), Payload: built.Msg.GetPayload()}))
	check("SendMessage", sent("SendMessage", err), base)

	// What a product with stored rows does after a refusal, from the error as it arrives over the socket.
	refused := func(what string, err error, reason, field string, kind emitter.RefusalKind) {
		t.Helper()
		r, _ := refusal.Reason(err)
		p, _ := refusal.FieldPath(err)
		if err == nil || r != reason || p != field || emitter.RefusalKindOf(err) != kind {
			t.Errorf("%s: %v (reason %q, field %q, kind %q), want %q, %q, %q", what, err, r, p, emitter.RefusalKindOf(err), reason, field, kind)
		}
	}
	emit := func(e *pb.Event) error {
		_, err := c.EmitRequired(ctx, connect.NewRequest(&pb.EmitRequiredRequest{Event: e}))
		return err
	}
	e := event("demo.call")
	e.Release = "v2.3.4"
	refused("a release with a v", emit(e), "schema", "release", emitter.KindRowWaits)
	e = event("demo.call")
	e.CorrelationId = "a b"
	refused("a correlation id with a space", emit(e), "schema", "correlation_id", emitter.KindRowWrong)
	e = event("demo.call")
	e.Subject.Pseudonym = "user-1"
	refused("not a pseudonym", emit(e), "schema", "subject.pseudonym", emitter.KindRowWrong)
	e = event("demo.call")
	e.Subject = &pb.Subject{Tenant: "acme", Kind: "person", Value: "user-1"}
	refused("a subject by its identifier", emit(e), "keys", "subject", emitter.KindRowWaits)
	_, err = c.BuildMessage(ctx, connect.NewRequest(&pb.BuildMessageRequest{Event: withLost(event("demo.call"))}))
	refused("caller_lost in BuildMessage", err, "call", "caller_lost", emitter.KindRowWaits)
	if got := sink.Take(); len(got) != 0 {
		t.Fatalf("a refused call sent %d messages", len(got))
	}
}
