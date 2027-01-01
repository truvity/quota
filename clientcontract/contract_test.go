// Package clientcontract holds the thin client (module client/) to the root module: one program links both, the two copies of the
// contract's messages are the same on the wire, and the client's calls reach the block that the root module serves. It is a module of
// its own, so that the client's module depends on connect-go and protobuf only.
package clientcontract_test

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/truvity/quota"
	"github.com/truvity/quota/client"
	thin "github.com/truvity/quota/client/gen/quotaclient/v1alpha1"
	"github.com/truvity/quota/conformance"
	root "github.com/truvity/quota/gen/quota/v1alpha1"
	"github.com/truvity/quota/quotablock"
)

// That this test binary runs at all is the first check: two copies of one proto name in one program panic at start.

// TestSameOnTheWire compares the two descriptors: the services' methods, and every message and enum with its fields.
func TestSameOnTheWire(t *testing.T) {
	a, b := root.File_quota_v1alpha1_quota_proto, thin.File_quotaclient_v1alpha1_quota_proto

	describe := func(f protoreflect.FileDescriptor) map[string]string {
		out := map[string]string{}
		local := func(d protoreflect.Descriptor) string {
			if d.ParentFile() == f {
				return string(d.Name())
			}
			return string(d.FullName())
		}
		for i := range f.Services().Len() {
			s := f.Services().Get(i)
			for j := range s.Methods().Len() {
				m := s.Methods().Get(j)
				out["rpc "+string(s.Name())+"."+string(m.Name())] = local(m.Input()) + " " + local(m.Output())
			}
		}
		for i := range f.Messages().Len() {
			m := f.Messages().Get(i)
			if m.Messages().Len() != 0 || m.Enums().Len() != 0 {
				t.Errorf("%s has a nested type: compare it here too", m.Name())
			}
			for j := range m.Fields().Len() {
				fd := m.Fields().Get(j)
				typ := fd.Kind().String()
				if msg := fd.Message(); msg != nil {
					typ = local(msg)
				}
				if enum := fd.Enum(); enum != nil {
					typ = local(enum)
				}
				out[fmt.Sprintf("field %s %d", m.Name(), fd.Number())] = fmt.Sprintf("%s %s %s", fd.Name(), fd.Cardinality(), typ)
			}
		}
		for i := range f.Enums().Len() {
			e := f.Enums().Get(i)
			for j := range e.Values().Len() {
				v := e.Values().Get(j)
				out[fmt.Sprintf("enum %s %d", e.Name(), v.Number())] = string(v.Name())
			}
		}
		return out
	}

	want, got := describe(a), describe(b)
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s: the client has %q, the contract %q", k, got[k], v)
		}
	}
	if len(got) != len(want) {
		t.Errorf("the client has %d entries, the contract %d", len(got), len(want))
	}
	// The service's name is on the wire; the client writes it by hand.
	if name := a.Services().Get(0).FullName(); name != "quota.v1alpha1.QuotaService" {
		t.Errorf("the service is %s: change servicePath in the client", name)
	}
}

// newID is a UUIDv7 of now.
func newID(n int) string {
	ms := time.Now().UnixMilli()
	return fmt.Sprintf("%08x-%04x-7000-8000-%012d", ms>>16, ms&0xffff, n)
}

// TestClientAgainstTheBlock: the five calls of the client against the block's own handler, with the refusals as atoom makes them.
func TestClientAgainstTheBlock(t *testing.T) {
	block, err := quotablock.New(quotablock.Options{
		Counter: quota.NewMemory(), Limits: quota.NewMemoryLimits(), Plans: conformance.Plans(), Rules: conformance.Rules(),
	})
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle(block.Handler())
	s := httptest.NewUnstartedServer(mux)
	s.EnableHTTP2 = true
	s.StartTLS()
	defer s.Close()

	roots := x509.NewCertPool()
	roots.AddCert(s.Certificate())
	c, err := client.New(client.Config{
		BaseURL: s.URL,
		NewTransport: func() http.RoundTripper {
			return &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS13}, ForceAttemptHTTP2: true}
		},
		Tokens:   staticToken{},
		NoAnswer: map[string]client.Rule{conformance.MeterClosed: client.Refuse, "no-such-meter": client.LetPass},
		Hooks:    client.Hooks{Decided: func(context.Context, client.Event) {}},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	const customer = "customer-sample-1"
	admit := func(meter, id string, amount int64, opts ...client.AdmitOption) client.Decision {
		t.Helper()
		d, err := c.Admit(ctx, &thin.AdmitRequest{
			Product: conformance.Product, Scope: thin.Scope_SCOPE_CUSTOMER, ScopeId: customer, Meter: meter, Amount: amount, Id: id,
		}, opts...)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	check := func(name string, d client.Decision, reason client.Reason, serverReason string) {
		t.Helper()
		if d.Reason != reason || d.ServerReason != serverReason {
			t.Errorf("%s: %+v, want %s %q", name, d, reason, serverReason)
		}
	}

	if _, err := c.SetLimit(ctx, &thin.SetLimitRequest{
		Product: conformance.Product, Scope: thin.Scope_SCOPE_CUSTOMER, ScopeId: customer, Meter: conformance.MeterClosed, Ceiling: 2,
	}); err != nil {
		t.Fatalf("SetLimit: %v", err)
	}
	limit, err := c.GetLimit(ctx, &thin.GetLimitRequest{
		Product: conformance.Product, Scope: thin.Scope_SCOPE_CUSTOMER, ScopeId: customer, Meter: conformance.MeterClosed,
	})
	if err != nil || !limit.GetFound() || limit.GetCeiling() != 2 {
		t.Fatalf("GetLimit = %v, %v", limit, err)
	}

	first := newID(1)
	d := admit(conformance.MeterClosed, first, 2)
	check("admit", d, client.ReasonAdmitted, "")
	if !d.Work || d.Answer.GetTotal() != 2 {
		t.Errorf("admit: %+v", d)
	}
	if d = admit(conformance.MeterClosed, first, 2); !d.Answer.GetReplayed() {
		t.Errorf("the same id again: %+v", d)
	}
	check("at the ceiling", admit(conformance.MeterClosed, newID(2), 1), client.ReasonExhausted, "")
	check("a customer's bad id", admit(conformance.MeterClosed, "not-an-id", 1, client.IDFromCustomer()), client.ReasonBadID, "id")
	check("a customer's old id", admit(conformance.MeterClosed, "019b7c1e-0000-7000-8000-000000000001", 1, client.IDFromCustomer()),
		client.ReasonBadID, "id_time")
	check("a meter the Plan lacks", admit("no-such-meter", newID(3), 1), client.ReasonFault, "meter")

	usage, err := c.Usage(ctx, &thin.UsageRequest{Product: conformance.Product, Scope: thin.Scope_SCOPE_CUSTOMER, ScopeId: customer})
	if err != nil || len(usage.GetMeters()) == 0 {
		t.Fatalf("Usage = %v, %v", usage, err)
	}
	if _, err := c.DeleteLimit(ctx, &thin.DeleteLimitRequest{
		Product: conformance.Product, Scope: thin.Scope_SCOPE_CUSTOMER, ScopeId: customer, Meter: conformance.MeterClosed,
	}); err != nil {
		t.Fatalf("DeleteLimit: %v", err)
	}
	_, err = c.Usage(ctx, &thin.UsageRequest{Product: conformance.Product, Scope: thin.Scope_SCOPE_CUSTOMER, ScopeId: conformance.RefusedPrefix + "1"})
	if connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Errorf("a refused call: %v", err)
	}
}

type staticToken struct{}

func (staticToken) Token(context.Context, bool) (string, error) { return "sample", nil }
