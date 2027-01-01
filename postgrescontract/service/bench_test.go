package service_test

import (
	"context"
	"testing"

	"atoom.id/common/call"
	"atoom.id/socket"
	"atoom.id/store/gen/atoom/store/v1alpha1/storev1alpha1connect"

	"github.com/truvity/quota"
	"github.com/truvity/quota/atoomstore"
)

// BenchmarkAdmit is one Admit after another: through quota-service over its kept connection, and through the library in this process
// over the same two drivers and the same PostgreSQL.
func BenchmarkAdmit(b *testing.B) {
	s := newStack(b)
	s.a.setLimit(b, meterBench, "c-limit", quota.MaxCeiling)

	store := func(path string) *atoomstore.Store {
		st, err := atoomstore.New(storev1alpha1connect.NewItemServiceClient(socket.Client(path), "http://store", call.ClientOptions()...))
		if err != nil {
			b.Fatal(err)
		}
		return st
	}
	p, err := quota.ParsePlan([]byte(plan))
	if err != nil {
		b.Fatal(err)
	}
	lib, err := quota.New(store(s.counters.socket), quota.ItemLimits(store(s.limits.socket)), []*quota.Plan{p})
	if err != nil {
		b.Fatal(err)
	}

	for _, who := range []struct{ name, customer string }{{"with a limit", "c-limit"}, {"without a limit", "c-none"}} {
		b.Run("service, "+who.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if got := s.a.one(meterBench, who.customer); !got.counted() {
					b.Fatal(got)
				}
			}
		})
		b.Run("library, "+who.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				d, err := lib.Admit(context.Background(), quota.AdmitRequest{
					Product: product, Scope: quota.ScopeCustomer, ScopeID: who.customer, Meter: meterBench, Amount: 1, ID: newID(),
				})
				if err != nil || d.Outcome != quota.OutcomeAdmitted || d.Flagged {
					b.Fatal(d, err)
				}
			}
		})
	}
}
