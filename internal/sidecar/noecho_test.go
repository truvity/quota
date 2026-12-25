package sidecar

import (
	"context"
	"testing"

	"atoom.id/common/codec"
	"atoom.id/socket"

	"github.com/truvity/audit/emitter/conformance"
	"github.com/truvity/audit/emitter/gen/audit/emitter/v1alpha1/emitterv1alpha1connect"

	"github.com/truvity/quota"
	"github.com/truvity/quota/gen/quota/v1alpha1/quotav1alpha1connect"
)

// TestNoEcho: neither service of the sidecar repeats a value of a JSON request that it cannot read.
func TestNoEcho(t *testing.T) {
	path := sock(t)
	args := append([]string{"--services", "quota,emit", "--plan", writePlan(t, planJSON)}, emitArgs(writeTable(t, tableJSON))...)
	start(t, path, &Deps{Counter: quota.NewMemory(), Transport: &conformance.Sink{}}, args...)

	for _, procedure := range []string{quotav1alpha1connect.QuotaServiceAdmitProcedure, emitterv1alpha1connect.EmitterServiceEmitProcedure} {
		if err := codec.CheckNoEcho(context.Background(), socket.Client(path), "http://sidecar", procedure); err != nil {
			t.Errorf("%s: %v", procedure, err)
		}
	}
}
