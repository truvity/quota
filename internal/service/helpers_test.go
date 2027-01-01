package service_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"

	"atoom.id/common/call"
	"atoom.id/common/refusal"
	"atoom.id/socket/sockettest"

	"github.com/truvity/quota"
	pb "github.com/truvity/quota/gen/quota/v1alpha1"
	"github.com/truvity/quota/gen/quota/v1alpha1/quotav1alpha1connect"
	"github.com/truvity/quota/internal/service"
)

const (
	audience = "quota-service.example"
	product  = "example"

	meterClosed = "tokens" // fail closed, ceiling 40
	meterOpen   = "pages"  // fail open, ceiling 40
)

const plan = `{"kind":"QuotaPlan","product":"example","lines":[
 {"meter":"tokens","period":"month","ceiling":40,"scope":"customer","fail":"closed"},
 {"meter":"pages","period":"month","ceiling":40,"scope":"customer","fail":"open"},
 {"meter":"bench","period":"month","ceiling":9007199254740991,"scope":"organization","fail":"closed"}]}`

// env is what the instances of one test share: a fake issuer of tokens, a certificate authority and the files.
type env struct {
	issuer    *sockettest.Issuer
	ca        *sockettest.CA
	cert, key string
	planFile  string
	pool      *x509.CertPool
}

func newEnv(t testing.TB) *env {
	t.Helper()
	e := &env{issuer: sockettest.NewIssuer(t), ca: sockettest.NewCA(t, "test CA")}
	e.cert, e.key = e.ca.ServerFiles(t, "127.0.0.1")
	e.planFile = filepath.Join(t.TempDir(), "plan.json")
	if err := os.WriteFile(e.planFile, []byte(plan), 0o600); err != nil {
		t.Fatal(err)
	}
	e.pool = x509.NewCertPool()
	e.pool.AppendCertsFromPEM(e.ca.PEM)
	return e
}

// args are the flags of serve that a good start needs, without --store-socket: the tests give the store.
func (e *env) args() []string {
	return []string{
		"serve", "--listen", "127.0.0.1:0", "--health-listen", "127.0.0.1:0", "--tls-cert", e.cert, "--tls-key", e.key,
		"--token-issuer", e.issuer.URL, "--token-audience", audience, "--token-jwks-ca", e.issuer.CAFile,
		"--plan", e.planFile,
		"--caller", "sa:app/spender=spend", "--caller", "sa:app/billing=limits", "--caller", "sa:app/both=spend,limits",
	}
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

type instance struct {
	addr, health string
	stop         context.CancelFunc // the stop signal
	done         chan int           // the exit status
	log          *syncBuffer
}

// start runs one service on ports of the loopback and returns once both are bound. It does not wait for the keys of the tokens.
func (e *env) start(t testing.TB, deps service.Deps, extra ...string) *instance {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	stderr := &syncBuffer{}
	bound := make(chan [2]string, 1)
	deps.Listening = func(calls, health net.Addr) { bound <- [2]string{calls.String(), health.String()} }
	in := &instance{stop: cancel, done: make(chan int, 1), log: stderr}
	exited := make(chan struct{})
	go func() {
		defer close(exited)
		in.done <- service.Run(ctx, "test", append(e.args(), extra...), stderr, stderr, &deps)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-exited:
		case <-time.After(15 * time.Second):
			t.Error("the service did not stop")
		}
	})
	select {
	case a := <-bound:
		in.addr, in.health = a[0], a[1]
	case <-exited:
		t.Fatalf("the service did not start: %s", stderr)
	case <-time.After(10 * time.Second):
		t.Fatalf("the service did not start in time: %s", stderr)
	}
	return in
}

// ready is start, and waits until /readyz answers 200.
func (e *env) ready(t testing.TB, deps service.Deps, extra ...string) *instance {
	t.Helper()
	in := e.start(t, deps, extra...)
	deadline := time.Now().Add(10 * time.Second)
	for in.probe(t, "/readyz") != http.StatusOK {
		if time.Now().After(deadline) {
			t.Fatal("the service did not become ready")
		}
		time.Sleep(10 * time.Millisecond)
	}
	return in
}

// probe asks the health port and returns the status, 0 when it does not answer.
func (in *instance) probe(t testing.TB, path string) int {
	t.Helper()
	c := &http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
	res, err := c.Get("http://" + in.health + path)
	if err != nil {
		return 0
	}
	_ = res.Body.Close()
	return res.StatusCode
}

// claims are those of a good token of sa:app/<name>, which lives for life from issued.
func (e *env) claims(name string, issued time.Time, life time.Duration) map[string]any {
	c := e.issuer.Claims(audience, "app", name, issued)
	c["exp"] = issued.Add(life).Unix()
	return c
}

func (e *env) token(t testing.TB, claims map[string]any) string {
	t.Helper()
	return e.issuer.Mint(t, sockettest.Token{Claims: claims})
}

func (e *env) good(t testing.TB, name string) string {
	t.Helper()
	return e.token(t, e.claims(name, time.Now(), 10*time.Minute))
}

type bearer struct {
	token string
	next  http.RoundTripper
}

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	if b.token != "" {
		r = r.Clone(r.Context())
		r.Header.Set("Authorization", "Bearer "+b.token)
	}
	return b.next.RoundTrip(r)
}

// httpClient is a client over TLS that sends token, or no token when it is empty.
func (e *env) httpClient(t testing.TB, token string) *http.Client {
	t.Helper()
	tr := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: e.pool, MinVersion: tls.VersionTLS13}, ForceAttemptHTTP2: true}
	t.Cleanup(tr.CloseIdleConnections)
	return &http.Client{Transport: bearer{token: token, next: tr}}
}

func (e *env) client(t testing.TB, in *instance, token string) quotav1alpha1connect.QuotaServiceClient {
	t.Helper()
	return quotav1alpha1connect.NewQuotaServiceClient(e.httpClient(t, token), "https://"+in.addr, call.ClientOptions()...)
}

// newID is an operation id: a UUIDv7 of now.
func newID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	ms := uint64(time.Now().UnixMilli())
	for i := range 6 {
		b[i] = byte(ms >> (40 - 8*i)) //nolint:gosec // one byte of it
	}
	b[6] = b[6]&0x0f | 0x70
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

func admitRequest(prod, meter, customer, id string) *connect.Request[pb.AdmitRequest] {
	return connect.NewRequest(&pb.AdmitRequest{Product: prod, Scope: pb.Scope_SCOPE_CUSTOMER, ScopeId: customer, Meter: meter, Amount: 1, Id: id})
}

type calls struct {
	name string
	do   func(ctx context.Context, c quotav1alpha1connect.QuotaServiceClient, prod string) error
}

// fiveCalls are the five calls of the contract, each with a good message.
var fiveCalls = []calls{
	{"Admit", func(ctx context.Context, c quotav1alpha1connect.QuotaServiceClient, prod string) error {
		_, err := c.Admit(ctx, admitRequest(prod, meterClosed, "c1", newID()))
		return err
	}},
	{"SetLimit", func(ctx context.Context, c quotav1alpha1connect.QuotaServiceClient, prod string) error {
		_, err := c.SetLimit(ctx, connect.NewRequest(&pb.SetLimitRequest{Product: prod, Scope: pb.Scope_SCOPE_CUSTOMER, ScopeId: "c1", Meter: meterClosed, Ceiling: 40}))
		return err
	}},
	{"GetLimit", func(ctx context.Context, c quotav1alpha1connect.QuotaServiceClient, prod string) error {
		_, err := c.GetLimit(ctx, connect.NewRequest(&pb.GetLimitRequest{Product: prod, Scope: pb.Scope_SCOPE_CUSTOMER, ScopeId: "c1", Meter: meterClosed}))
		return err
	}},
	{"DeleteLimit", func(ctx context.Context, c quotav1alpha1connect.QuotaServiceClient, prod string) error {
		_, err := c.DeleteLimit(ctx, connect.NewRequest(&pb.DeleteLimitRequest{Product: prod, Scope: pb.Scope_SCOPE_CUSTOMER, ScopeId: "c1", Meter: meterClosed}))
		return err
	}},
	{"Usage", func(ctx context.Context, c quotav1alpha1connect.QuotaServiceClient, prod string) error {
		_, err := c.Usage(ctx, connect.NewRequest(&pb.UsageRequest{Product: prod, Scope: pb.Scope_SCOPE_CUSTOMER, ScopeId: "c1"}))
		return err
	}},
}

// wantRefused fails unless err has the code and the reason.
func wantRefused(t testing.TB, err error, code connect.Code, reason string) {
	t.Helper()
	if err == nil {
		t.Fatalf("admitted, want %s %s", code, reason)
	}
	got, _ := refusal.Reason(err)
	if connect.CodeOf(err) != code || got != reason {
		t.Fatalf("got %s %q (%v), want %s %q", connect.CodeOf(err), got, err, code, reason)
	}
}

func used(t testing.TB, c quotav1alpha1connect.QuotaServiceClient, meter, customer string) int64 {
	t.Helper()
	res, err := c.Usage(context.Background(), connect.NewRequest(&pb.UsageRequest{Product: product, Scope: pb.Scope_SCOPE_CUSTOMER, ScopeId: customer}))
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range res.Msg.GetMeters() {
		if m.GetMeter() == meter {
			return m.GetUsed()
		}
	}
	t.Fatalf("no meter %s", meter)
	return 0
}

// deaf is quota.Memory whose read of an item answers after wait, whatever its context says.
type deaf struct {
	*quota.Memory
	wait time.Duration
}

func (d *deaf) GetItem(_ context.Context, key string) ([]byte, bool, error) {
	time.Sleep(d.wait)
	return d.Memory.GetItem(context.Background(), key)
}

// withMarker is items with the marker of a store of limits written, as init-limits writes it.
func withMarker(items quota.Items) quota.Items {
	if err := items.PutItem(context.Background(), service.MarkerKey, []byte(service.MarkerValue)); err != nil {
		panic(err)
	}
	return items
}

// over are the dependencies with counter as the store of the counters, and a marked store of limits of its own.
func over(counter quota.Counter) service.Deps {
	return service.Deps{Counter: counter, LimitItems: withMarker(quota.NewMemory())}
}

func memory() service.Deps { return over(quota.NewMemory()) }

// faulty is quota.Memory with a store that can fail, hang, be slow or hold its adds.
type faulty struct {
	*quota.Memory
	failing            atomic.Bool
	hangAdd, hangItems atomic.Bool
	slow               time.Duration
	entered, release   chan struct{} // when set, an Add says that it is there and waits for release
}

func newFaulty(slow time.Duration) *faulty {
	f := &faulty{Memory: quota.NewMemory(), slow: slow}
	withMarker(f.Memory)
	return f
}

func (f *faulty) do(ctx context.Context, hang bool) error {
	switch {
	case f.failing.Load():
		return fmt.Errorf("the store is down at the key of c-secret")
	case hang:
		<-ctx.Done()
		return ctx.Err()
	}
	select {
	case <-time.After(f.slow):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (f *faulty) Add(ctx context.Context, key string, delta, ceiling int64, expiresAt time.Time, idem string) (quota.AddResult, error) {
	if f.release != nil {
		f.entered <- struct{}{}
		select {
		case <-f.release:
		case <-ctx.Done():
			return quota.AddResult{}, ctx.Err()
		}
	}
	if err := f.do(ctx, f.hangAdd.Load()); err != nil {
		return quota.AddResult{}, err
	}
	return f.Memory.Add(ctx, key, delta, ceiling, expiresAt, idem)
}

func (f *faulty) Get(ctx context.Context, key string) (int64, bool, error) {
	if err := f.do(ctx, f.hangAdd.Load()); err != nil {
		return 0, false, err
	}
	return f.Memory.Get(ctx, key)
}

func (f *faulty) GetItem(ctx context.Context, key string) ([]byte, bool, error) {
	if err := f.do(ctx, f.hangItems.Load()); err != nil {
		return nil, false, err
	}
	return f.Memory.GetItem(ctx, key)
}

func (f *faulty) PutItem(ctx context.Context, key string, value []byte) error {
	if err := f.do(ctx, f.hangItems.Load()); err != nil {
		return err
	}
	return f.Memory.PutItem(ctx, key, value)
}

func (f *faulty) DeleteItem(ctx context.Context, key string) error {
	if err := f.do(ctx, f.hangItems.Load()); err != nil {
		return err
	}
	return f.Memory.DeleteItem(ctx, key)
}
