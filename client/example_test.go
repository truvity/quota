package client_test

// site:begin connect-imports
import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/truvity/quota/client"
	quotav1alpha1 "github.com/truvity/quota/client/gen/quotaclient/v1alpha1"
)

// site:end connect-imports

// The example of README.md and of the documentation site, which takes the lines between the marks.
func Example() {
	// site:begin connect
	ca, err := os.ReadFile("/var/run/quota/ca.crt")
	if err != nil {
		return
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(ca) {
		return
	}

	quota, err := client.New(client.Config{
		BaseURL: "https://quota-quota-service.shop.svc:8443",
		NewTransport: func() http.RoundTripper { // a new pool of connections on every call
			return &http.Transport{
				TLSClientConfig:     &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS13},
				ForceAttemptHTTP2:   true,
				DialContext:         (&net.Dialer{Timeout: 5 * time.Second}).DialContext,
				TLSHandshakeTimeout: 5 * time.Second,
				IdleConnTimeout:     time.Minute,
			}
		},
		Tokens:   client.FileToken("/var/run/quota/token"),
		NoAnswer: map[string]client.Rule{"exports": client.Refuse}, // as the Plan's fail mode
		Hooks: client.Hooks{Decided: func(ctx context.Context, e client.Event) {
			if e.Alert || e.Reason == client.ReasonNoAnswer {
				slog.WarnContext(ctx, "quota", "meter", e.Meter, "reason", e.Reason, "work", e.Work, "code", e.Code, "server_reason", e.ServerReason)
			}
		}},
	})
	if err != nil {
		return
	}

	export := func(ctx context.Context, customerID, operationID string) error {
		d, err := quota.Admit(ctx, &quotav1alpha1.AdmitRequest{
			Product: "example-shop", Scope: quotav1alpha1.Scope_SCOPE_CUSTOMER, ScopeId: customerID,
			Meter: "exports", Amount: 1, Id: operationID,
		})
		if err != nil {
			return err // the caller went away, or the meter has no rule
		}
		if !d.Work {
			return errors.New("refused: " + string(d.Reason))
		}
		return nil // do the work
	}
	// site:end connect
	_ = export
}
