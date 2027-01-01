package sidecar

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"connectrpc.com/connect"

	"atoom.id/common/call"
	"atoom.id/common/refusal"
	"atoom.id/socket"

	"github.com/truvity/audit/emitter"
	"github.com/truvity/audit/emitter/conformance"
	pb "github.com/truvity/audit/emitter/gen/audit/emitter/v1alpha1"
	"github.com/truvity/audit/emitter/gen/audit/emitter/v1alpha1/emitterv1alpha1connect"

	"github.com/truvity/quota"
	quotapb "github.com/truvity/quota/gen/quota/v1alpha1"
)

// tableJSON is an action table in the file form of audit's emitterblock: one plain action and one metered action.
const tableJSON = `{
  "version": 1,
  "rows": [
    {"name": "demo.call", "component": "demo", "class": 6003, "activities": [{"id": 99, "name": "Call"}], "outcomes": ["success", "failure"]},
    {"name": "demo.metered", "component": "demo", "class": 6003, "activities": [{"id": 99, "name": "Meter"}], "outcomes": ["success", "failure"],
     "meters": [{"name": "demo.requests", "unit": "requests", "kind": "count"}]}
  ],
  "schemas": {
    "defs.schema.json": {},
    "demo.call.schema.json": {"type": "object"},
    "demo.metered.schema.json": {"type": "object"}
  }
}`

func writeTable(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "table.json")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// emitArgs are the flags of the emit service; the socket of the transport is named but a test hands the sidecar a fake transport.
func emitArgs(table string) []string {
	return []string{"--audit-table", table, "--audit-product", "demo", "--audit-release", "1.0.0", "--audit-scope", "test", "--audit-component", "demo", "--audit-socket", "/nonexistent/transport.sock"}
}

func emitClient(path string) emitterv1alpha1connect.EmitterServiceClient {
	return emitterv1alpha1connect.NewEmitterServiceClient(socket.Client(path), "http://sidecar", call.ClientOptions()...)
}

func callEvent(name string) *pb.Event {
	activity := "Call"
	if name == "demo.metered" {
		activity = "Meter"
	}
	return &pb.Event{Action: &pb.Action{Name: name, ClassUid: 6003, ActivityId: 99, ActivityName: activity}, Status: pb.Status_STATUS_SUCCESS, Caller: "test", Operation: "demo.op"}
}

// TestCountOnly: with the emit service alone there is no Plan and no store, and the quota calls are not served. Emit, EmitRequired and
// SendMessage (after BuildMessage) reach the transport, and a failure of the transport is an error to the caller.
func TestCountOnly(t *testing.T) {
	path := sock(t)
	sink := &conformance.Sink{}
	start(t, path, &Deps{Transport: sink}, append([]string{"--services", "emit"}, emitArgs(writeTable(t, tableJSON))...)...)
	c := emitClient(path)
	ctx := context.Background()

	if _, err := c.Emit(ctx, connect.NewRequest(&pb.EmitRequest{Event: callEvent("demo.call")})); err != nil {
		t.Fatalf("Emit: %v", err)
	}
	sent := sink.Take()
	if len(sent) != 1 || sent[0].Blocking || !strings.Contains(string(sent[0].Payload), `"demo"`) {
		t.Fatalf("Emit reached the transport as %+v", sent)
	}

	use := callEvent("demo.metered")
	use.Tenant = "acme" // the aggregation key of a usage event is its key, or else its tenant
	use.Usage = &pb.Usage{CustomerId: "cust-1", ProductId: "demo", Uses: []*pb.Use{{Meter: "demo.requests", Amount: 1}}}
	if _, err := c.EmitRequired(ctx, connect.NewRequest(&pb.EmitRequiredRequest{Event: use})); err != nil {
		fp, _ := refusal.FieldPath(err)
		t.Fatalf("EmitRequired with a usage part: %v (field %s)", err, fp)
	}
	sent = sink.Take()
	if len(sent) != 1 || !sent[0].Blocking || !strings.Contains(string(sent[0].Payload), "cust-1") {
		t.Fatalf("EmitRequired with usage must reach the transport blocking, with its usage event: %+v", sent)
	}

	// A usage part on Emit is refused by the library, and so by the service; nothing is sent.
	bad := callEvent("demo.metered")
	bad.Usage = use.Usage
	if _, err := c.Emit(ctx, connect.NewRequest(&pb.EmitRequest{Event: bad})); err == nil {
		t.Fatal("Emit with a usage part must be refused")
	}
	if _, err := c.Emit(ctx, connect.NewRequest(&pb.EmitRequest{Event: callEvent("demo.nothing")})); err == nil {
		t.Fatal("an action that is not in the table must be refused")
	}
	if got := sink.Take(); len(got) != 0 {
		t.Fatalf("a refused call sent %d messages", len(got))
	}

	// The outbox path: build the message, keep it, send it later under its own id.
	built, err := c.BuildMessage(ctx, connect.NewRequest(&pb.BuildMessageRequest{Event: use}))
	if err != nil {
		t.Fatalf("BuildMessage: %v", err)
	}
	if got := sink.Take(); len(got) != 0 {
		t.Fatalf("BuildMessage sent %d messages", len(got))
	}
	if _, err := c.SendMessage(ctx, connect.NewRequest(&pb.SendMessageRequest{Id: built.Msg.GetMessageId(), Payload: built.Msg.GetPayload()})); err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	sent = sink.Take()
	if len(sent) != 1 || sent[0].ID != built.Msg.GetMessageId() || !bytes.Equal(sent[0].Payload, built.Msg.GetPayload()) || !sent[0].Blocking {
		t.Fatalf("SendMessage must send the stored bytes under their id: %+v", sent)
	}

	// A transport that is down is an error to the caller, which the product's outbox retries.
	sink.SetDown(true)
	if _, err := c.EmitRequired(ctx, connect.NewRequest(&pb.EmitRequiredRequest{Event: callEvent("demo.call")})); err == nil {
		t.Fatal("a transport that does not answer must be an error to the caller")
	}
	sink.SetDown(false)

	// Count-only: the quota calls are not served, and the client reads the 404 as Unimplemented.
	_, err = client(path).Admit(ctx, connect.NewRequest(&quotapb.AdmitRequest{Product: "demo"}))
	if connect.CodeOf(err) != connect.CodeUnimplemented {
		t.Fatalf("a quota call in count-only mode: want unimplemented, got %v", err)
	}
	for _, name := range []string{"SetLimit", "GetLimit", "DeleteLimit", "Usage"} {
		var err error
		switch name {
		case "SetLimit":
			_, err = client(path).SetLimit(ctx, connect.NewRequest(&quotapb.SetLimitRequest{}))
		case "GetLimit":
			_, err = client(path).GetLimit(ctx, connect.NewRequest(&quotapb.GetLimitRequest{}))
		case "DeleteLimit":
			_, err = client(path).DeleteLimit(ctx, connect.NewRequest(&quotapb.DeleteLimitRequest{}))
		case "Usage":
			_, err = client(path).Usage(ctx, connect.NewRequest(&quotapb.UsageRequest{}))
		}
		if connect.CodeOf(err) != connect.CodeUnimplemented {
			t.Errorf("%s in count-only mode: want unimplemented, got %v", name, err)
		}
	}
	if err := Probe(ctx, path, DefaultProbeTimeout); err != nil {
		t.Fatalf("the probe in count-only mode: %v", err)
	}
}

// TestEmitKit runs audit's kit for the emit block against the service mounted by the sidecar, over its UNIX socket.
func TestEmitKit(t *testing.T) {
	path := sock(t)
	sink := &conformance.Sink{}
	cfg, err := conformance.Config(sink)
	if err != nil {
		t.Fatal(err)
	}
	e, err := emitter.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	start(t, path, &Deps{Emitter: e, EmitRules: conformance.Rules()}, append([]string{"--services", "emit"}, emitArgs(writeTable(t, tableJSON))...)...)
	var out bytes.Buffer
	res, err := conformance.Run(context.Background(), conformance.Target{Client: emitClient(path), Sink: sink, HTTP: socket.Client(path), URL: "http://sidecar"}, &out)
	t.Log("\n" + out.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("the kit ran %d cases, %d ok", res.Cases, res.OK)
	if res.Cases == 0 || res.OK != res.Cases {
		t.Fatalf("the kit ran %d cases, %d ok, %d failed", res.Cases, res.OK, res.Failed)
	}
}

// TestBothServices: quota and emit on one socket, in one process, behind one probe.
func TestBothServices(t *testing.T) {
	path := sock(t)
	sink := &conformance.Sink{}
	args := append([]string{"--services", "quota,emit", "--plan", writePlan(t, planJSON)}, emitArgs(writeTable(t, tableJSON))...)
	start(t, path, &Deps{Counter: quota.NewMemory(), Transport: sink}, args...)
	if r := admit(t, client(path), "cust-1", newID(t)); r.GetTotal() != 1 {
		t.Fatalf("Admit: %v", r)
	}
	if _, err := emitClient(path).EmitRequired(context.Background(), connect.NewRequest(&pb.EmitRequiredRequest{Event: callEvent("demo.call")})); err != nil {
		t.Fatalf("EmitRequired: %v", err)
	}
	if got := sink.Take(); len(got) != 1 {
		t.Fatalf("the emit reached the transport %d times", len(got))
	}
}

// TestTransportName: a component or a scope that holds "@", a space or a control character is refused, and the value is not repeated. The
// starting line names the transport's emitter with the emit service, and not without it.
func TestTransportName(t *testing.T) {
	table := writeTable(t, tableJSON)
	for _, name := range []string{"--audit-component", "--audit-scope"} {
		for _, bad := range []string{"demo@test", "demo test", "demo\ttest", "demo\x01test"} {
			args := append(emitArgs(table), name, bad) // the last value of a flag stands
			for _, command := range [][]string{{"check"}, {"serve", "--socket", sock(t)}} {
				var out, errb bytes.Buffer
				code := Run(context.Background(), "", append(append(command, "--services", "emit"), args...), &out, &errb, &Deps{})
				got := errb.String()
				if code != 2 || !strings.Contains(got, name) || !strings.Contains(got, `give the two parts separately, without "@"`) {
					t.Errorf("%s %s %q: exit %d: %s", command[0], name, bad, code, got)
				}
				if strings.Contains(got, bad) || strings.Contains(got, "demo") {
					t.Errorf("%s repeats the value: %s", command[0], got)
				}
			}
		}
	}

	with := start(t, sock(t), &Deps{Transport: &conformance.Sink{}},
		append(append([]string{"--services", "emit"}, emitArgs(table)...), "--audit-component", "Demo.API")...)
	if got := with(); !strings.Contains(got, "services=emit transport_emitter=Demo.API@test\n") {
		t.Errorf("the starting line with emit: %s", got)
	}
	without := start(t, sock(t), &Deps{Counter: quota.NewMemory()}, "--services", "quota", "--plan", writePlan(t, planJSON))
	if got := without(); !strings.Contains(got, "services=quota\n") || strings.Contains(got, "transport_emitter") {
		t.Errorf("the starting line without emit: %s", got)
	}
}

// TestEmitFlags: what check and serve refuse for the emit service.
func TestEmitFlags(t *testing.T) {
	good := writeTable(t, tableJSON)
	for _, c := range []struct {
		name string
		args []string
		want int
		msg  string
	}{
		{"a table that loads", append([]string{"check", "--services", "emit"}, emitArgs(good)...), 0, ""},
		{"no product", []string{"check", "--services", "emit", "--audit-table", good}, 2, "--audit-product is required"},
		{"a table that is not there", append([]string{"check", "--services", "emit"}, emitArgs("/nonexistent/table.json")...), 1, "--audit-table"},
		{"a table with an unknown member", append([]string{"check", "--services", "emit"}, emitArgs(writeTable(t, `{"version":1,"rows":[],"schemas":{},"price":3}`))...), 1, "--audit-table"},
		{"both services need both sets of flags", append([]string{"check", "--services", "quota,emit", "--plan", writePlan(t, planJSON)}, "--audit-table", good), 2, "--audit-product is required"},
	} {
		var out, errb bytes.Buffer
		if got := Run(context.Background(), "", c.args, &out, &errb, nil); got != c.want {
			t.Errorf("%s: exit %d, want %d (%s)", c.name, got, c.want, errb.String())
			continue
		}
		if !strings.Contains(errb.String(), c.msg) {
			t.Errorf("%s: stderr %q does not say %q", c.name, errb.String(), c.msg)
		}
	}
}
