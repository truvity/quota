//go:build measure

// Measurements, not tests: QUOTA_MEASURE=<file to append to> go test -tags measure -run TestMeasure ./service/, with the integration test's variables.

package service_test

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	"atoom.id/common/call"
	"atoom.id/socket"
	"atoom.id/socket/sockettest"
	"atoom.id/store/gen/atoom/store/v1alpha1/storev1alpha1connect"

	"github.com/truvity/quota"
	"github.com/truvity/quota/atoomstore"
	pb "github.com/truvity/quota/gen/quota/v1alpha1"
	"github.com/truvity/quota/gen/quota/v1alpha1/quotav1alpha1connect"
)

var burstSizes = []int{5, 10, 25, 50, 100}

var setupRetries int

const (
	rounds     = 3
	clientWait = 2 * time.Second
)

func out(t *testing.T) func(string, ...any) {
	t.Helper()
	path := os.Getenv("QUOTA_MEASURE")
	if path == "" {
		t.Skip("QUOTA_MEASURE is not set")
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600) //nolint:gosec // our own flag
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return func(format string, args ...any) { _, _ = fmt.Fprintf(f, format+"\n", args...) }
}

func load() string {
	b, _ := os.ReadFile("/proc/loadavg")
	return strings.Join(strings.Fields(string(b))[:3], " ")
}

// copyWith is startService with more flags; the later of two equal flags wins.
func (s *stack) copyWith(name string, extra ...string) *copyOf {
	t := s.t
	t.Helper()
	c := &copyOf{addr: s.freeAddress(), health: s.freeAddress()}
	c.process = startProcess(t, name, svcBin, append(s.serveArgs(c.addr, c.health, s.counters.socket, s.limits.socket), extra...)...)
	s.await(name, c.process, func() bool { return c.ready() })
	claims := s.issuer.Claims(audience, "app", "both", time.Now())
	claims["exp"] = time.Now().Add(10 * time.Minute).Unix()
	tr := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: s.roots, MinVersion: tls.VersionTLS13}, ForceAttemptHTTP2: true}
	t.Cleanup(tr.CloseIdleConnections)
	hc := &http.Client{Transport: bearer{token: s.issuer.Mint(t, sockettest.Token{Claims: claims}), next: tr}}
	c.client = quotav1alpha1connect.NewQuotaServiceClient(hc, "https://"+c.addr, call.ClientOptions()...)
	return c
}

func (s *stack) library() *quota.Quota {
	store := func(path string) *atoomstore.Store {
		st, err := atoomstore.New(storev1alpha1connect.NewItemServiceClient(socket.Client(path), "http://store", call.ClientOptions()...))
		if err != nil {
			s.t.Fatal(err)
		}
		return st
	}
	p, err := quota.ParsePlan([]byte(plan))
	if err != nil {
		s.t.Fatal(err)
	}
	q, err := quota.New(store(s.counters.socket), quota.ItemLimits(store(s.limits.socket)), []*quota.Plan{p})
	if err != nil {
		s.t.Fatal(err)
	}
	return q
}

func libAdmit(ctx context.Context, q *quota.Quota, customer string) error {
	d, err := q.Admit(ctx, quota.AdmitRequest{
		Product: product, Scope: quota.ScopeCustomer, ScopeID: customer, Meter: meterBench, Amount: 1, ID: newID(),
	})
	if err == nil && (d.Outcome != quota.OutcomeAdmitted || d.Flagged) {
		err = fmt.Errorf("%v", d.Outcome)
	}
	return err
}

type tally struct {
	admitted, unavailable, late, other, countedAnyway int
	took                                              []time.Duration
	perRound                                          []string
}

func (a *tally) percentile(p int) float64 {
	slices.Sort(a.took)
	i := (p*len(a.took)+99)/100 - 1
	return float64(a.took[max(i, 0)].Microseconds()) / 1000
}

func (a *tally) row(label string) string {
	return fmt.Sprintf("| %s | %d | %d | %d | %d | %d | %.1f | %.1f | %s |", label, a.admitted, a.unavailable, a.late, a.other,
		a.countedAnyway, a.percentile(50), a.percentile(99), strings.Join(a.perRound, " "))
}

const head = "| case | admitted | unavailable | client out of time | other | unanswered but counted | p50 ms | p99 ms | admitted per round |\n|---|---|---|---|---|---|---|---|---|"

// together runs n calls that begin at one moment.
func together(n int, call func(i int)) {
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			call(i)
		}()
	}
	close(start)
	wg.Wait()
}

// total is the sum of the counters of the customers, read when nothing runs.
func (s *stack) total(c *copyOf, customers []string) int64 {
	var sum int64
	seen := map[string]bool{}
	for _, customer := range customers {
		if seen[customer] {
			continue
		}
		seen[customer] = true
		for try := 0; ; try++ {
			u, err := c.usage(customer)
			if err == nil {
				sum += u[meterBench]
				break
			}
			if try > 100 {
				s.t.Fatal(err)
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
	return sum
}

// prepare gives a customer a limit far away and a counter.
func (s *stack) prepare(c *copyOf, q *quota.Quota, customer string) {
	// Setting up is not measured: a call that the time limit cut short is made again.
	for try := 0; ; try++ {
		_, err := c.client.SetLimit(context.Background(), connect.NewRequest(&pb.SetLimitRequest{
			Product: product, Scope: pb.Scope_SCOPE_CUSTOMER, ScopeId: customer, Meter: meterBench, Ceiling: quota.MaxCeiling,
		}))
		if err == nil {
			break
		}
		if try > 100 {
			s.t.Fatal(err)
		}
		setupRetries++
		time.Sleep(100 * time.Millisecond)
	}
	if err := libAdmit(context.Background(), q, customer); err != nil {
		s.t.Fatal(err)
	}
}

func (s *stack) round(a, b *copyOf, customers []string, t *tally) {
	n := len(customers)
	before := s.total(a, customers)
	answers, took := make([]answer, n), make([]time.Duration, n)
	together(n, func(i int) {
		c := a
		if i%2 == 1 {
			c = b
		}
		ctx, cancel := context.WithTimeout(context.Background(), clientWait)
		defer cancel()
		began := time.Now()
		res, err := c.client.Admit(ctx, connect.NewRequest(&pb.AdmitRequest{
			Product: product, Scope: pb.Scope_SCOPE_CUSTOMER, ScopeId: customers[i], Meter: meterBench, Amount: 1, Id: newID(),
		}))
		took[i] = time.Since(began)
		if err != nil {
			answers[i] = answer{err: err}
			return
		}
		answers[i] = answer{outcome: res.Msg.GetOutcome(), flagged: res.Msg.GetFlagged()}
	})
	admitted := 0
	for i, got := range answers {
		t.took = append(t.took, took[i])
		switch {
		case got.counted():
			admitted++
		case got.err == nil && got.outcome == pb.Outcome_OUTCOME_UNAVAILABLE:
			t.unavailable++
		case connect.CodeOf(got.err) == connect.CodeDeadlineExceeded || errors.Is(got.err, context.DeadlineExceeded):
			t.late++
		default:
			t.other++
			s.t.Log(got.String())
		}
	}
	time.Sleep(1500 * time.Millisecond) // what was abandoned has been applied or dropped
	t.admitted += admitted
	t.countedAnyway += int(s.total(a, customers)-before) - admitted
	t.perRound = append(t.perRound, strconv.Itoa(admitted))
}

func TestMeasureBursts(t *testing.T) {
	say := out(t)
	for _, timeout := range []time.Duration{150 * time.Millisecond, 300 * time.Millisecond, time.Second} {
		for _, spread := range []bool{false, true} {
			s := newStack(t)
			s.a.stop()
			s.b.stop()
			a, b := s.copyWith("a", "--store-timeout", timeout.String()), s.copyWith("b", "--store-timeout", timeout.String())
			q := s.library()
			name := "one customer"
			if spread {
				name = "N customers"
			}
			many := make([]string, 100)
			for i := range many {
				many[i] = fmt.Sprintf("m%d", i)
				s.prepare(a, q, many[i])
			}
			// The pools of the drivers and the connections of the clients are open before anything is measured.
			for range 3 {
				var warm tally
				s.round(a, b, many, &warm)
			}
			say("\n### service, %s, --store-timeout %s, client waits %s, two copies, %d rounds\nload before: %s\n\n%s",
				name, timeout, clientWait, rounds, load(), head)
			for _, n := range burstSizes {
				var sum tally
				for r := range rounds {
					customers := many[:n]
					if !spread {
						one := fmt.Sprintf("one-%d-%d", n, r)
						s.prepare(a, q, one)
						customers = slices.Repeat([]string{one}, n)
					}
					s.round(a, b, customers, &sum)
				}
				say("%s", sum.row(fmt.Sprintf("N=%d", n)))
			}
			say("\nload after: %s; SetLimit calls of the setup that had to be repeated so far: %d", load(), setupRetries)
			a.stop()
			b.stop()
			s.counters.driver.stop()
			s.limits.driver.stop()
		}
	}
}

func TestMeasureLibraryBursts(t *testing.T) {
	say := out(t)
	s := newStack(t)
	q := s.library()
	warm := make([]string, 100)
	for i := range warm {
		warm[i] = fmt.Sprintf("m%d", i)
		s.prepare(s.a, q, warm[i])
	}
	for range 3 {
		together(100, func(i int) { _ = libAdmit(context.Background(), q, warm[i]) })
	}
	say("\n### library over the same drivers, one customer, no time limit, %d rounds\nload before: %s\n\n%s", rounds, load(), head)
	for _, n := range burstSizes {
		var sum tally
		for r := range rounds {
			one := fmt.Sprintf("lib-%d-%d", n, r)
			s.prepare(s.a, q, one)
			took, errs := make([]time.Duration, n), make([]error, n)
			together(n, func(i int) {
				began := time.Now()
				errs[i] = libAdmit(context.Background(), q, one)
				took[i] = time.Since(began)
			})
			admitted := 0
			for i := range n {
				sum.took = append(sum.took, took[i])
				if errs[i] == nil {
					admitted++
				} else {
					sum.other++
				}
			}
			sum.admitted += admitted
			sum.perRound = append(sum.perRound, strconv.Itoa(admitted))
		}
		say("%s", sum.row(fmt.Sprintf("N=%d", n)))
	}
	say("\nload after: %s", load())
}

// served reads the sum (seconds) and the count of the duration of the calls a program serves, by procedure, from its metrics.
func served(t *testing.T, path string) map[string][2]float64 {
	t.Helper()
	hc := &http.Client{Transport: &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", path)
	}}}
	res, err := hc.Get("http://m/metrics")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	m := map[string][2]float64{}
	line := regexp.MustCompile(`(?m)^rpc_server\w*duration\w*_(sum|count)\{([^}]*)\} (\S+)$`)
	method := regexp.MustCompile(`(Admit|Get|Add)\b`)
	for _, f := range line.FindAllStringSubmatch(string(b), -1) {
		name := method.FindString(f[2])
		v, _ := strconv.ParseFloat(f[3], 64)
		e := m[name]
		if f[1] == "sum" {
			e[0] += v
		} else {
			e[1] += v
		}
		m[name] = e
	}
	if len(m) == 0 {
		t.Fatalf("no durations in the metrics:\n%s", b)
	}
	return m
}

// Where the time of one call goes: the three ways in turn, many times, so that the order of the runs does not decide.
func TestMeasureOneCall(t *testing.T) {
	say := out(t)
	s := newStack(t)
	s.a.stop()
	s.b.stop()
	// The drivers again, with their metrics.
	s.counters.driver.stop()
	s.limits.driver.stop()
	metrics := map[string]string{}
	for name, tb := range map[string]*table{"counters": s.counters, "limits": s.limits} {
		metrics[name] = s.dir + "/m-" + name
		tb.driver = startProcess(t, name, driverBin,
			append([]string{"serve", "--socket", tb.socket, "--metrics", "unix:" + metrics[name]}, s.connection(tb)...)...)
		s.await(name, tb.driver, func() bool {
			_, err := os.Stat(metrics[name])
			conn, dial := net.Dial("unix", tb.socket)
			if dial == nil {
				_ = conn.Close()
			}
			return err == nil && dial == nil
		})
	}
	metrics["service"] = s.dir + "/m-service"
	a := s.copyWith("a", "--metrics", "unix:"+metrics["service"])
	q := s.library()
	customers := map[string]string{"library": "c-lib", "library, with a deadline": "c-dl", "service": "c-svc"}
	for _, c := range customers {
		s.prepare(a, q, c)
	}
	ways := []string{"library", "library, with a deadline", "service"}
	calls := map[string]func(){
		"library": func() {
			if err := libAdmit(context.Background(), q, "c-lib"); err != nil {
				t.Fatal(err)
			}
		},
		"library, with a deadline": func() {
			ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
			defer cancel()
			if err := libAdmit(ctx, q, "c-dl"); err != nil {
				t.Fatal(err)
			}
		},
		"service": func() {
			if got := a.one(meterBench, "c-svc"); !got.counted() {
				t.Fatal(got)
			}
		},
	}
	took := map[string][]time.Duration{}
	sums := map[string]map[string][2]float64{}
	programs := []string{"service", "counters", "limits"}
	for block := range 30 {
		for k := range ways {
			way := ways[(block+k)%len(ways)]
			before := map[string]map[string][2]float64{}
			time.Sleep(20 * time.Millisecond)
			for _, p := range programs {
				before[p] = served(t, metrics[p])
			}
			for range 40 {
				began := time.Now()
				calls[way]()
				took[way] = append(took[way], time.Since(began))
			}
			time.Sleep(20 * time.Millisecond)
			if sums[way] == nil {
				sums[way] = map[string][2]float64{}
			}
			for _, p := range programs {
				for name, v := range served(t, metrics[p]) {
					key := p + " " + name
					e := sums[way][key]
					e[0] += v[0] - before[p][name][0]
					e[1] += v[1] - before[p][name][1]
					sums[way][key] = e
				}
			}
		}
	}
	say("\n### one call at a time, customer with a limit, 30 blocks of 40 calls for each way, in turning order\nload: %s\n", load())
	say("| way | client p50 ms | client mean ms | mean ms served by: service Admit | driver of limits Get | driver of counters Add |\n|---|---|---|---|---|---|")
	for _, way := range ways {
		d := took[way]
		slices.Sort(d)
		var total time.Duration
		for _, v := range d {
			total += v
		}
		mean := func(key string) string {
			e := sums[way][key]
			if e[1] == 0 {
				return "-"
			}
			return fmt.Sprintf("%.2f (%.0f calls)", e[0]/e[1]*1000, e[1])
		}
		say("| %s | %.2f | %.2f | %s | %s | %s |", way, float64(d[len(d)/2].Microseconds())/1000,
			float64((total/time.Duration(len(d))).Microseconds())/1000, mean("service Admit"), mean("limits Get"), mean("counters Add"))
	}

	// The statements of one call of each way, as the server logs them.
	container := os.Getenv("QUOTA_MEASURE_CONTAINER")
	if container == "" {
		return
	}
	psql := func(q string) {
		if b, err := exec.Command("docker", "exec", container, "psql", "-U", "quota", "-d", "quota", "-c", q).CombinedOutput(); err != nil { //nolint:gosec // our own container
			t.Fatalf("%v %s", err, b)
		}
	}
	psql("ALTER SYSTEM SET log_min_duration_statement = 0")
	psql("SELECT pg_reload_conf()")
	defer func() {
		psql("ALTER SYSTEM RESET log_min_duration_statement")
		psql("SELECT pg_reload_conf()")
	}()
	for _, way := range []string{"library", "service"} {
		time.Sleep(time.Second)
		for range 3 {
			calls[way]()
		}
		mark := time.Now()
		time.Sleep(300 * time.Millisecond)
		calls[way]()
		time.Sleep(300 * time.Millisecond)
		b, err := exec.Command("docker", "logs", "--since", mark.Format(time.RFC3339Nano), container).CombinedOutput() //nolint:gosec // our own container
		if err != nil {
			t.Fatal(err)
		}
		say("\nstatements of one call, %s:\n```", way)
		for _, l := range strings.Split(string(b), "\n") {
			if strings.Contains(l, "duration:") {
				if i := strings.Index(l, "duration:"); i >= 0 {
					say("%.150s", l[i:])
				}
			}
		}
		say("```")
	}
}

// The two ways in long runs one after the other, as a benchmark runs them: does the time go with the way, or with the moment?
func TestMeasureOrder(t *testing.T) {
	say := out(t)
	s := newStack(t)
	q := s.library()
	s.prepare(s.a, q, "c-order")
	say("\n### the same customer, runs of 600 calls one after the other\nload: %s\n\n| run | way | mean ms | p50 ms |\n|---|---|---|---|", load())
	for i, way := range []string{"service", "library", "service", "library", "service", "library", "library", "service"} {
		var d []time.Duration
		var total time.Duration
		for range 600 {
			began := time.Now()
			if way == "library" {
				if err := libAdmit(context.Background(), q, "c-order"); err != nil {
					t.Fatal(err)
				}
			} else if got := s.a.one(meterBench, "c-order"); !got.counted() {
				t.Fatal(got)
			}
			d = append(d, time.Since(began))
			total += d[len(d)-1]
		}
		slices.Sort(d)
		say("| %d | %s | %.2f | %.2f |", i+1, way, float64(total.Microseconds())/600000, float64(d[300].Microseconds())/1000)
	}
	say("\nload after: %s", load())
}
