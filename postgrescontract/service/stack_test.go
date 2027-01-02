package service_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"atoom.id/common/call"
	"atoom.id/socket/sockettest"
	"atoom.id/store/postgres"

	pb "github.com/truvity/quota/gen/quota/v1alpha1"
	"github.com/truvity/quota/gen/quota/v1alpha1/quotav1alpha1connect"
)

const (
	dsnEnv     = "QUOTA_POSTGRES_DSN"
	requireEnv = "QUOTA_REQUIRE_POSTGRES"

	audience = "quota-service.example"
	product  = "example"

	meterClosed = "tokens" // fail closed, ceiling 100
	meterOpen   = "pages"  // fail open, ceiling 100
	meterBench  = "bench"  // no ceiling to speak of

	// storeTimeout is longer than the service's default, so that a burst on a loaded machine is not decided by the clock.
	storeTimeout = 500 * time.Millisecond
)

const plan = `{"kind":"QuotaPlan","product":"example","lines":[
 {"meter":"tokens","period":"month","ceiling":100,"scope":"customer","fail":"closed"},
 {"meter":"pages","period":"month","ceiling":100,"scope":"customer","fail":"open"},
 {"meter":"bench","period":"month","ceiling":9007199254740991,"scope":"customer","fail":"closed"}]}`

// The two programs, built once: the driver from the release of atom that go.mod requires, and quota-service from this tree.
var (
	build                     sync.Once
	buildErr                  error
	binDir, driverBin, svcBin string
)

func TestMain(m *testing.M) {
	code := m.Run()
	if binDir != "" {
		_ = os.RemoveAll(binDir)
	}
	os.Exit(code)
}

func programs(t testing.TB) {
	t.Helper()
	build.Do(func() {
		if binDir, buildErr = os.MkdirTemp("", "quota-bin"); buildErr != nil {
			return
		}
		driverBin, svcBin = filepath.Join(binDir, "driver"), filepath.Join(binDir, "quota-service")
		for _, b := range []struct{ dir, out, pkg string }{
			{".", driverBin, "atoom.id/store/postgres/cmd/postgres"},
			{"../..", svcBin, "./cmd/quota-service"},
		} {
			cmd := exec.Command("go", "build", "-o", b.out, b.pkg) //nolint:gosec // our own arguments
			cmd.Dir = b.dir
			if out, err := cmd.CombinedOutput(); err != nil {
				buildErr = fmt.Errorf("go build %s: %w: %s", b.pkg, err, out)
				return
			}
		}
	})
	if buildErr != nil {
		t.Fatal(buildErr)
	}
}

type buffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *buffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *buffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// process is a program this test started, and stops by its handle.
type process struct {
	cmd  *exec.Cmd
	log  *buffer
	done chan struct{}
}

// environment is the test's own, without the settings of telemetry.
func environment() []string {
	var out []string
	for _, e := range os.Environ() {
		if !strings.HasPrefix(e, "OTEL_") {
			out = append(out, e)
		}
	}
	return out
}

func startProcess(t testing.TB, name, bin string, args ...string) *process {
	t.Helper()
	p := &process{cmd: exec.Command(bin, args...), log: &buffer{}, done: make(chan struct{})} //nolint:gosec // our own build
	p.cmd.Env, p.cmd.Stdout, p.cmd.Stderr = environment(), p.log, p.log
	tied(p.cmd)
	if err := p.cmd.Start(); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	go func() {
		_ = p.cmd.Wait()
		close(p.done)
	}()
	t.Cleanup(func() {
		p.stop()
		if t.Failed() {
			t.Logf("%s:\n%s", name, tail(p.log.String()))
		}
	})
	return p
}

func tail(s string) string {
	if len(s) > 3000 {
		return s[len(s)-3000:]
	}
	return s
}

// stop asks the process to end, and ends it if it does not.
func (p *process) stop() {
	_ = p.cmd.Process.Signal(syscall.SIGTERM)
	select {
	case <-p.done:
	case <-time.After(10 * time.Second):
		p.kill()
	}
}

func (p *process) kill() {
	_ = p.cmd.Process.Kill()
	<-p.done
}

func (p *process) running() bool {
	select {
	case <-p.done:
		return false
	default:
		return true
	}
}

// table is one product's table: a schema, and the role the driver serves it as, which may not create tables.
type table struct {
	schema, role, passwordFile string
	socket                     string
	driver                     *process
}

// stack is what one test runs: the two tables and their drivers, and what the copies of the service share.
type stack struct {
	t                testing.TB
	dsn              string
	owner            *pgxpool.Pool
	dir              string
	issuer           *sockettest.Issuer
	cert, key, plan  string
	roots            *x509.CertPool
	counters, limits *table
	a, b             *copyOf
	// storeTimeout is the copies' --store-timeout; 0 leaves the service's default.
	storeTimeout time.Duration
	deadline     time.Duration // --default-deadline
	planText     string        // the Plan that the copies are installed with
}

// copyOf is one running copy of the service.
type copyOf struct {
	*process
	addr, health string
	client       quotav1alpha1connect.QuotaServiceClient
}

func database(t testing.TB) string {
	t.Helper()
	dsn := os.Getenv(dsnEnv)
	if dsn == "" {
		if os.Getenv(requireEnv) != "" {
			t.Fatalf("%s is not set and %s requires a PostgreSQL", dsnEnv, requireEnv)
		}
		t.Skipf("SKIP: %s is not set: no PostgreSQL", dsnEnv)
	}
	return dsn
}

// newStack makes the two tables, starts their drivers, writes the marker and starts two copies of the service.
func newStack(t testing.TB, options ...func(*stack)) *stack {
	t.Helper()
	s := &stack{t: t, dsn: database(t), storeTimeout: storeTimeout, deadline: 2 * time.Second, planText: plan}
	for _, o := range options {
		o(s)
	}
	programs(t)
	pool, err := postgres.Open(context.Background(), postgres.Settings{DSN: s.dsn})
	if err != nil {
		t.Fatalf("open the pool: %v", err)
	}
	s.owner = pool
	t.Cleanup(pool.Close)
	if s.dir, err = os.MkdirTemp("", "q"); err != nil { // short: a socket's path has a small limit
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(s.dir) })

	s.issuer = sockettest.NewIssuer(t)
	ca := sockettest.NewCA(t, "test CA")
	s.cert, s.key = ca.ServerFiles(t, "127.0.0.1")
	s.roots = x509.NewCertPool()
	s.roots.AppendCertsFromPEM(ca.PEM)
	s.plan = filepath.Join(s.dir, "plan.json")
	if err := os.WriteFile(s.plan, []byte(s.planText), 0o600); err != nil {
		t.Fatal(err)
	}

	s.counters, s.limits = s.newTable("counters"), s.newTable("limits")
	s.startDriver(s.counters)
	s.startDriver(s.limits)
	if out, err := s.initLimits(); err != nil {
		t.Fatalf("init-limits: %v %s", err, out)
	}
	s.a, s.b = s.startService("copy a"), s.startService("copy b")
	return s
}

// newTable makes the schema and its tables as the owner, with the driver's create-schema, and a role with the documented grants only.
func (s *stack) newTable(name string) *table {
	t := s.t
	t.Helper()
	var r [20]byte
	if _, err := rand.Read(r[:]); err != nil {
		t.Fatal(err)
	}
	n := hex.EncodeToString(r[:4])
	tb := &table{schema: "quota_e2e_" + name + "_" + n, role: "quota_e2e_" + name + "_svc_" + n, socket: filepath.Join(s.dir, name)}
	password := hex.EncodeToString(r[4:]) // hex only: safe as a SQL literal
	tb.passwordFile = filepath.Join(s.dir, name+".password")
	if err := os.WriteFile(tb.passwordFile, []byte(password), 0o600); err != nil {
		t.Fatal(err)
	}
	qs, qr := pgx.Identifier{tb.schema}.Sanitize(), pgx.Identifier{tb.role}.Sanitize()
	t.Cleanup(func() {
		s.exec("DROP SCHEMA IF EXISTS " + qs + " CASCADE")
		s.exec("DROP ROLE IF EXISTS " + qr)
	})
	if out, err := exec.Command(driverBin, "create-schema", "--dsn", s.dsn, "--schema", tb.schema).CombinedOutput(); err != nil { //nolint:gosec // our own build
		t.Fatalf("create-schema: %v %s", err, out)
	}
	s.exec("CREATE ROLE " + qr + " LOGIN PASSWORD '" + password + "'")
	s.exec("GRANT USAGE ON SCHEMA " + qs + " TO " + qr)
	s.exec("GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA " + qs + " TO " + qr)
	return tb
}

func (s *stack) exec(q string) {
	s.t.Helper()
	if _, err := s.owner.Exec(context.Background(), q); err != nil {
		s.t.Errorf("%s: %v", strings.SplitN(q, " PASSWORD", 2)[0], err)
	}
}

// connection is the driver's flags for the table, as its role.
func (s *stack) connection(tb *table) []string {
	if _, err := url.Parse(s.dsn); err != nil {
		s.t.Fatal("the DSN is not a URL")
	}
	return []string{"--dsn", s.dsn, "--user", tb.role, "--password-file", tb.passwordFile, "--schema", tb.schema}
}

// startDriver starts the driver of a table on its socket, and returns once it answers.
func (s *stack) startDriver(tb *table) {
	t := s.t
	t.Helper()
	tb.driver = startProcess(t, "driver of "+tb.schema, driverBin, append([]string{"serve", "--socket", tb.socket}, s.connection(tb)...)...)
	s.await("the driver of "+tb.schema, tb.driver, func() bool {
		conn, err := net.Dial("unix", tb.socket)
		if err == nil {
			_ = conn.Close()
		}
		return err == nil
	})
}

func (s *stack) await(what string, p *process, ok func() bool) {
	s.t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for !ok() {
		if !p.running() || time.Now().After(deadline) {
			s.t.Fatalf("%s did not start: %s", what, tail(p.log.String()))
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (s *stack) initLimits() (string, error) {
	out, err := exec.Command(svcBin, "init-limits", "--limits-store-socket", s.limits.socket, "--plan", s.plan).CombinedOutput() //nolint:gosec // our own build
	return string(out), err
}

func (s *stack) freeAddress() string {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		s.t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	return ln.Addr().String()
}

func (s *stack) serveArgs(listen, health, counters, limits string) []string {
	args := []string{
		"serve", "--listen", listen, "--health-listen", health, "--tls-cert", s.cert, "--tls-key", s.key,
		"--token-issuer", s.issuer.URL, "--token-audience", audience, "--token-jwks-ca", s.issuer.CAFile,
		"--plan", s.plan, "--caller", "sa:app/both=spend,limits",
		"--store-socket", counters, "--limits-store-socket", limits,
		"--default-deadline", s.deadline.String(),
	}
	if s.storeTimeout > 0 {
		args = append(args, "--store-timeout", s.storeTimeout.String())
	}
	return args
}

type bearer struct {
	token string
	next  http.RoundTripper
}

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	return b.next.RoundTrip(r)
}

func (s *stack) startService(name string) *copyOf {
	t := s.t
	t.Helper()
	c := &copyOf{addr: s.freeAddress(), health: s.freeAddress()}
	c.process = startProcess(t, name, svcBin, s.serveArgs(c.addr, c.health, s.counters.socket, s.limits.socket)...)
	s.await(name, c.process, func() bool { return c.ready() })

	claims := s.issuer.Claims(audience, "app", "both", time.Now())
	claims["exp"] = time.Now().Add(10 * time.Minute).Unix()
	tr := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: s.roots, MinVersion: tls.VersionTLS13}, ForceAttemptHTTP2: true}
	t.Cleanup(tr.CloseIdleConnections)
	hc := &http.Client{Transport: bearer{token: s.issuer.Mint(t, sockettest.Token{Claims: claims}), next: tr}}
	c.client = quotav1alpha1connect.NewQuotaServiceClient(hc, "https://"+c.addr, call.ClientOptions()...)
	return c
}

func (c *copyOf) ready() bool {
	hc := &http.Client{Timeout: time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
	res, err := hc.Get("http://" + c.health + "/readyz")
	if err != nil {
		return false
	}
	_ = res.Body.Close()
	return res.StatusCode == http.StatusOK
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

// answer is what a call of Admit came to.
type answer struct {
	outcome pb.Outcome
	flagged bool
	err     error
}

// counted says that the store admitted it.
func (a answer) counted() bool {
	return a.err == nil && a.outcome == pb.Outcome_OUTCOME_ADMITTED && !a.flagged
}

func (a answer) String() string {
	if a.err != nil {
		return a.err.Error()
	}
	if a.flagged {
		return a.outcome.String() + " flagged"
	}
	return a.outcome.String()
}

func (c *copyOf) admit(meter, customer, id string, amount int64) answer {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	res, err := c.client.Admit(ctx, connect.NewRequest(&pb.AdmitRequest{
		Product: product, Scope: pb.Scope_SCOPE_CUSTOMER, ScopeId: customer, Meter: meter, Amount: amount, Id: id,
	}))
	if err != nil {
		return answer{err: err}
	}
	return answer{outcome: res.Msg.GetOutcome(), flagged: res.Msg.GetFlagged()}
}

// one is admit of one unit under a new id.
func (c *copyOf) one(meter, customer string) answer { return c.admit(meter, customer, newID(), 1) }

func (c *copyOf) setLimit(t testing.TB, meter, customer string, ceiling int64) {
	t.Helper()
	_, err := c.client.SetLimit(context.Background(), connect.NewRequest(&pb.SetLimitRequest{
		Product: product, Scope: pb.Scope_SCOPE_CUSTOMER, ScopeId: customer, Meter: meter, Ceiling: ceiling,
	}))
	if err != nil {
		t.Fatal(err)
	}
}

func (c *copyOf) getLimit(customer string) error {
	_, err := c.client.GetLimit(context.Background(), connect.NewRequest(&pb.GetLimitRequest{
		Product: product, Scope: pb.Scope_SCOPE_CUSTOMER, ScopeId: customer, Meter: meterClosed,
	}))
	return err
}

func (c *copyOf) usage(customer string) (map[string]int64, error) {
	res, err := c.client.Usage(context.Background(), connect.NewRequest(&pb.UsageRequest{
		Product: product, Scope: pb.Scope_SCOPE_CUSTOMER, ScopeId: customer,
	}))
	if err != nil {
		return nil, err
	}
	used := map[string]int64{}
	for _, m := range res.Msg.GetMeters() {
		used[m.GetMeter()] = m.GetUsed()
	}
	return used, nil
}

func (c *copyOf) used(t testing.TB, meter, customer string) int64 {
	t.Helper()
	u, err := c.usage(customer)
	if err != nil {
		t.Fatal(err)
	}
	return u[meter]
}

// at99 brings a customer to 99 of 100 on a meter.
func (s *stack) at99(meter, customer string) {
	s.t.Helper()
	if got := s.a.admit(meter, customer, newID(), 99); !got.counted() {
		s.t.Fatalf("the first 99: %s", got)
	}
}
