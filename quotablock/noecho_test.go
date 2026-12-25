package quotablock_test

import (
	"context"
	"testing"

	"atoom.id/common/codec"
	"atoom.id/socket"

	"github.com/truvity/quota"
	"github.com/truvity/quota/conformance"
	"github.com/truvity/quota/gen/quota/v1alpha1/quotav1alpha1connect"
	"github.com/truvity/quota/quotablock"
)

// TestHandlerDoesNotEcho: the handler that a host mounts repeats no value of a JSON request that it cannot read.
func TestHandlerDoesNotEcho(t *testing.T) {
	b, err := quotablock.New(quotablock.Options{Counter: quota.NewMemory(), Limits: quota.NewMemoryLimits(), Plans: conformance.Plans(), Rules: conformance.Rules()})
	if err != nil {
		t.Fatal(err)
	}
	hc, stop := socket.InProcess(b.Handler())
	defer stop()
	for _, procedure := range []string{
		quotav1alpha1connect.QuotaServiceAdmitProcedure, quotav1alpha1connect.QuotaServiceSetLimitProcedure,
		quotav1alpha1connect.QuotaServiceGetLimitProcedure, quotav1alpha1connect.QuotaServiceDeleteLimitProcedure,
		quotav1alpha1connect.QuotaServiceUsageProcedure,
	} {
		if err := codec.CheckNoEcho(context.Background(), hc, "http://quota", procedure); err != nil {
			t.Errorf("%s: %v", procedure, err)
		}
	}
}
