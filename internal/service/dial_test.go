package service_test

import (
	"testing"

	"atoom.id/common/call"
	"atoom.id/socket"
	"atoom.id/socket/sockettest"

	"github.com/truvity/quota/gen/quota/v1alpha1/quotav1alpha1connect"
)

// dialled is the client a product would use: atoom's DialTLS, which reads the token file at each call.
func dialled(t testing.TB, e *env, in *instance, tokenFile string) quotav1alpha1connect.QuotaServiceClient {
	t.Helper()
	hc, err := socket.DialTLS(socket.DialConfig{Address: in.addr, CAFile: e.ca.File(), TokenFile: tokenFile})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(hc.CloseIdleConnections)
	return quotav1alpha1connect.NewQuotaServiceClient(hc, "https://quota", call.ClientOptions()...)
}

// TestDialTLS holds the service to atom's own client of the network listener.
func TestDialTLS(t *testing.T) {
	e := newEnv(t)
	in := e.ready(t, memory())
	file := t.TempDir() + "/token"
	sockettest.WriteFile(t, file, []byte(e.good(t, "spender")))
	if err := fiveCalls[0].do(t.Context(), dialled(t, e, in, file), product); err != nil {
		t.Fatal(err)
	}
}
