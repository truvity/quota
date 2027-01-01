package clientcontract_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"io"
	"log/slog"
	"math/big"
	mrand "math/rand/v2"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"atoom.id/socket"

	"github.com/truvity/quota/client"
	thin "github.com/truvity/quota/client/gen/quotaclient/v1alpha1"
)

// guard is atoom's own network listener in front of nothing: it refuses every call, by the authenticator or by the rule. It examines
// 16 calls of a connection that has no accepted call, and answers the others "unavailable" without looking at them.
type guard struct{ unauthenticated, keys bool }

// Authenticate implements [socket.Authenticator]. It takes a random moment, so that the answers arrive in many orders.
func (g guard) Authenticate(context.Context, http.Header, *tls.ConnectionState) (socket.Workload, error) {
	time.Sleep(mrand.N(3 * time.Millisecond)) //nolint:gosec // spreading the order, not a secret
	if g.keys {
		return socket.Workload{}, errors.New(socket.DetailKeys)
	}
	if g.unauthenticated {
		return socket.Workload{}, errors.New("expired")
	}
	return socket.Workload{Namespace: "example", ServiceAccount: "example"}, nil
}

// listen serves the guard and returns its address and the roots that it is trusted by.
func listen(t *testing.T, g guard) (string, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "quota.example"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)}, IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	certFile, keyFile := filepath.Join(dir, "tls.crt"), filepath.Join(dir, "tls.key")
	for path, block := range map[string]*pem.Block{certFile: {Type: "CERTIFICATE", Bytes: der}, keyFile: {Type: "EC PRIVATE KEY", Bytes: keyDER}} {
		if err := os.WriteFile(path, pem.EncodeToMemory(block), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	bound, err := socket.ListenTLS(socket.TLSConfig{
		Listener: ln, CertFile: certFile, KeyFile: keyFile, Authenticator: g,
		Allow:  socket.AllowCaller(func(socket.Caller, string) string { return "caller" }),
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- bound.Serve(ctx, "/", http.NotFoundHandler()) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(cert)
	return "https://" + ln.Addr().String(), roots
}

// TestRefusedCallerNeverReachesTheRule: a caller that atoom's listener refuses asks 40 questions at once, about a meter that lets work
// pass without an answer. The listener does not examine all of them, and those must not be read as "no answer".
func TestRefusedCallerNeverReachesTheRule(t *testing.T) {
	const rounds, atOnce, waves = 25, 40, 2
	for name, g := range map[string]guard{"permission_denied": {}, "unauthenticated": {unauthenticated: true}} {
		for _, repeats := range []int{1, 8} {
			t.Run(name, func(t *testing.T) {
				url, roots := listen(t, g)
				var passed, notFault, unexamined atomic.Int32
				var last atomic.Value
				for range rounds {
					c, err := client.New(client.Config{
						BaseURL: url,
						NewTransport: func() http.RoundTripper {
							return &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS13}, ForceAttemptHTTP2: true}
						},
						Tokens:     staticToken{},
						Times:      client.Times{Total: 3 * time.Second, FirstTry: 1500 * time.Millisecond},
						NoAnswer:   map[string]client.Rule{"links-created": client.LetPass},
						MaxRepeats: repeats,
						Hooks:      client.Hooks{Decided: func(context.Context, client.Event) {}},
					})
					if err != nil {
						t.Fatal(err)
					}
					// The second wave meets the connections that the first one left.
					for range waves {
						var wg sync.WaitGroup
						for i := range atOnce {
							wg.Go(func() {
								d, err := c.Admit(context.Background(), &thin.AdmitRequest{
									Product: "example", Scope: thin.Scope_SCOPE_CUSTOMER, ScopeId: "customer-sample-1",
									Meter: "links-created", Amount: 1, Id: newID(i),
								})
								if err != nil {
									t.Error(err)
								}
								if d.Work {
									passed.Add(1)
								}
								if d.Reason != client.ReasonFault || !d.Alert {
									notFault.Add(1)
									last.Store(d.Reason)
								}
								if d.ServerReason == "" {
									unexamined.Add(1)
								}
							})
						}
						wg.Wait()
					}
				}
				if passed.Load() != 0 || notFault.Load() != 0 {
					t.Errorf("of %d questions: %d let work pass, %d were not a fault (%v)",
						rounds*waves*atOnce, passed.Load(), notFault.Load(), last.Load())
				}
				t.Logf("repeats %d: %d questions ended without a reason from the server", repeats, unexamined.Load())
			})
		}
	}
}

// asker is a client of the listener, and one question of it about the meter that lets work pass. dials counts its connections.
func asker(t *testing.T, url string, roots *x509.CertPool, times client.Times, dials *atomic.Int32) func(context.Context, int) (client.Decision, error) {
	t.Helper()
	c, err := client.New(client.Config{
		BaseURL: url,
		NewTransport: func() http.RoundTripper {
			return &http.Transport{
				TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS13}, ForceAttemptHTTP2: true,
				DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
					dials.Add(1)
					return (&net.Dialer{}).DialContext(ctx, network, address)
				},
			}
		},
		Tokens:   staticToken{},
		Times:    times,
		NoAnswer: map[string]client.Rule{"links-created": client.LetPass},
		Hooks:    client.Hooks{Decided: func(context.Context, client.Event) {}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return func(ctx context.Context, i int) (client.Decision, error) {
		return c.Admit(ctx, &thin.AdmitRequest{
			Product: "example", Scope: thin.Scope_SCOPE_CUSTOMER, ScopeId: "customer-sample-1", Meter: "links-created", Amount: 1,
			Id: newID(i),
		})
	}
}

// TestRefusedCallerWithCallersThatGiveUp: a third of the callers give up before a verdict arrives. The others still never pass.
func TestRefusedCallerWithCallersThatGiveUp(t *testing.T) {
	url, roots := listen(t, guard{})
	var dials, passed atomic.Int32
	for range 20 {
		ask := asker(t, url, roots, client.Times{Total: 3 * time.Second, FirstTry: 1500 * time.Millisecond}, &dials)
		var wg sync.WaitGroup
		for i := range 60 {
			wg.Go(func() {
				ctx := context.Background()
				if i < 20 {
					var stop context.CancelFunc
					ctx, stop = context.WithTimeout(ctx, 6*time.Millisecond)
					defer stop()
				}
				if d, _ := ask(ctx, i); d.Work {
					passed.Add(1)
				}
			})
		}
		wg.Wait()
	}
	if passed.Load() != 0 {
		t.Errorf("%d questions let work pass", passed.Load())
	}
}

// TestWrongTokenDoesNotDialForEachQuestion: questions one after the other with a token that stays wrong.
func TestWrongTokenDoesNotDialForEachQuestion(t *testing.T) {
	url, roots := listen(t, guard{unauthenticated: true})
	var dials atomic.Int32
	ask := asker(t, url, roots, client.Times{Total: 3 * time.Second, FirstTry: 1500 * time.Millisecond}, &dials)
	const questions = 64
	start, tries := time.Now(), 0
	for i := range questions {
		d, err := ask(context.Background(), i)
		if err != nil || d.Work || d.Reason != client.ReasonFault {
			t.Fatalf("question %d: %+v, %v", i, d, err)
		}
		tries += d.Tries
	}
	// One connection for each 16 refusals, and one more for each repeat, of which there is one at once and one a second.
	seconds := int(time.Since(start)/time.Second) + 1
	if n := int(dials.Load()); n > questions/16+1+2*seconds {
		t.Errorf("%d connections for %d questions in %ds", n, questions, seconds)
	}
	if tries > questions+seconds {
		t.Errorf("%d requests for %d questions in %ds", tries, questions, seconds)
	}
	t.Logf("%d connections, %d requests", dials.Load(), tries)
}

// TestNoTokenKeysIsNoAnswer: the listener has no token keys. It says so for the calls it looks at and nothing for the others, and
// both are "no answer", with its alert.
func TestNoTokenKeysIsNoAnswer(t *testing.T) {
	url, roots := listen(t, guard{keys: true})
	var dials, wrong atomic.Int32
	var last atomic.Value
	const rounds, atOnce = 25, 40
	for range rounds {
		ask := asker(t, url, roots, client.Times{Total: 3 * time.Second, FirstTry: 1500 * time.Millisecond}, &dials)
		var wg sync.WaitGroup
		for i := range atOnce {
			wg.Go(func() {
				d, err := ask(context.Background(), i)
				if err != nil || !d.Work || d.Reason != client.ReasonNoAnswer || !d.Alert {
					wrong.Add(1)
					last.Store(d)
				}
			})
		}
		wg.Wait()
	}
	if wrong.Load() != 0 {
		t.Errorf("%d of %d questions were not no answer with an alert (%+v)", wrong.Load(), rounds*atOnce, last.Load())
	}
}
