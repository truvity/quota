package client_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/truvity/quota/client"
	quotav1alpha1 "github.com/truvity/quota/client/gen/quotaclient/v1alpha1"
)

const id = "019b7c1e-0000-7000-8000-000000000001"

// TestDependencies: the client depends on connect-go and protobuf only. Not atoom, not the root module and its package quota.
func TestDependencies(t *testing.T) {
	out, err := exec.Command("go", "list", "-deps", "-f", "{{with .Module}}{{.Path}}{{end}}", "./...").Output()
	if err != nil {
		t.Fatalf("go list: %v", err)
	}
	allowed := []string{"github.com/truvity/quota/client", "connectrpc.com/connect", "google.golang.org/protobuf"}
	seen := map[string]bool{}
	for _, m := range strings.Fields(string(out)) {
		seen[m] = true
		if !slices.Contains(allowed, m) {
			t.Errorf("the client depends on the module %s", m)
		}
	}
	if !seen["github.com/truvity/quota/client"] {
		t.Errorf("go list did not show the client itself: %v", seen)
	}
}

func TestDefaultTimes(t *testing.T) {
	want := client.Times{
		Total: 500 * time.Millisecond, FirstTry: 200 * time.Millisecond, Pause: 50 * time.Millisecond,
		PauseJitter: 20 * time.Millisecond, AlertAfter: 5 * time.Minute, Plain: 2 * time.Second, PlainMax: 30 * time.Second,
	}
	if got := client.DefaultTimes(); got != want {
		t.Errorf("DefaultTimes() = %+v, want %+v (record 0011)", got, want)
	}
}

func TestNewRefuses(t *testing.T) {
	good := func() client.Config {
		return client.Config{
			BaseURL:      "https://quota.example:8443",
			NewTransport: func() http.RoundTripper { return &http.Transport{} },
			Tokens:       &counting{},
			NoAnswer:     map[string]client.Rule{meter: client.Refuse},
		}
	}
	if _, err := client.New(good()); err != nil {
		t.Fatalf("the good configuration: %v", err)
	}
	shared := &http.Transport{}
	for name, change := range map[string]func(*client.Config){
		"no address":             func(c *client.Config) { c.BaseURL = "" },
		"not https":              func(c *client.Config) { c.BaseURL = "http://quota.example" },
		"a password in the URL":  func(c *client.Config) { c.BaseURL = "https://user:hunter2@quota.example" },
		"no transport factory":   func(c *client.Config) { c.NewTransport = nil },
		"one transport for all":  func(c *client.Config) { c.NewTransport = func() http.RoundTripper { return shared } },
		"a nil transport":        func(c *client.Config) { c.NewTransport = func() http.RoundTripper { return nil } },
		"no token source":        func(c *client.Config) { c.Tokens = nil },
		"no rules":               func(c *client.Config) { c.NoAnswer = nil },
		"a meter without a rule": func(c *client.Config) { c.NoAnswer = map[string]client.Rule{meter: 0} },
		"a rule that is none":    func(c *client.Config) { c.NoAnswer = map[string]client.Rule{meter: 3} },
		"LetPass without a hook": func(c *client.Config) { c.NoAnswer = map[string]client.Rule{meter: client.LetPass} },
		"a negative time":        func(c *client.Config) { c.Times.Pause = -1 },
		"a first try of it all":  func(c *client.Config) { c.Times.FirstTry = time.Second },
	} {
		cfg := good()
		change(&cfg)
		_, err := client.New(cfg)
		if err == nil {
			t.Errorf("%s: New accepted it", name)
		} else if strings.Contains(err.Error(), "hunter2") {
			t.Errorf("%s: the error repeats the password", name)
		}
	}
}

func TestMeterWithoutRule(t *testing.T) {
	s := newServer(t)
	c := newClient(t, s, client.LetPass)
	req := admitRequest(id)
	req.Meter = "another-meter"
	d, err := c.Admit(context.Background(), req)
	if !errors.Is(err, client.ErrNoRule) || d.Work || len(s.requests()) != 0 {
		t.Errorf("Admit = %+v, %v with %d requests, want ErrNoRule, a refusal and no request", d, err, len(s.requests()))
	}
}

// The caller's own deadline is the caller's, also when it is shorter than the question's time and the meter lets work pass.
func TestCallerDeadline(t *testing.T) {
	s := newServer(t)
	s.play(behaviour{Hang: true})
	c := newClient(t, s, client.LetPass)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	d, err := c.Admit(ctx, admitRequest(id))
	if !errors.Is(err, context.DeadlineExceeded) || d.Work {
		t.Errorf("Admit = %+v, %v, want the caller's deadline and no work", d, err)
	}
}

// brokenToken fails or returns what cannot go into a header.
type brokenToken struct {
	value string
	err   error
}

func (b brokenToken) Token(context.Context, bool) (string, error) { return b.value, b.err }

// A token that cannot be sent is a fault of the installation. It must not look like "no answer".
func TestNoUsableToken(t *testing.T) {
	s := newServer(t)
	for name, source := range map[string]client.TokenSource{
		"an error":            brokenToken{err: errors.New("secret-token in the error")},
		"empty":               brokenToken{},
		"two lines":           brokenToken{value: "secret-token\nsecond"},
		"a file that is gone": client.FileToken(filepath.Join(t.TempDir(), "none")),
	} {
		c := newClient(t, s, client.LetPass, func(cfg *client.Config) { cfg.Tokens = source })
		d, err := c.Admit(context.Background(), admitRequest(id))
		if err != nil || d.Work || d.Reason != client.ReasonFault || !d.Alert || d.Tries != 0 {
			t.Errorf("%s: Admit = %+v, %v, want a fault with an alert and no try", name, d, err)
		}
		_, err = c.Usage(context.Background(), &quotav1alpha1.UsageRequest{})
		if connect.CodeOf(err) != connect.CodeUnauthenticated || strings.Contains(fmt.Sprint(err), "secret-token") {
			t.Errorf("%s: Usage err = %v, want unauthenticated without the token", name, err)
		}
	}
	if n := len(s.requests()); n != 0 {
		t.Errorf("%d requests were sent", n)
	}
}

// The file is read again at once after unauthenticated.
func TestFileTokenFresh(t *testing.T) {
	path := filepath.Join(t.TempDir(), "token")
	write := func(v string) {
		if err := os.WriteFile(path, []byte(v+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("first")
	source := client.FileToken(path)
	read := func(fresh bool) string {
		v, err := source.Token(context.Background(), fresh)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	if got := read(false); got != "first" {
		t.Errorf("the first read: %q", got)
	}
	write("second")
	if got := read(false); got != "first" {
		t.Errorf("within a minute the token is from memory: %q", got)
	}
	if got := read(true); got != "second" {
		t.Errorf("fresh: %q", got)
	}
}

func failing(status int, code, reason string) behaviour {
	var b behaviour
	b.Error = new(struct {
		Status int    `json:"status"`
		Code   string `json:"code"`
		Reason string `json:"reason"`
	})
	b.Error.Status, b.Error.Code, b.Error.Reason = status, code, reason
	return b
}

// The plain calls sign in, never repeat, and say no more in an error than the code and the reason word.
func TestPlainCalls(t *testing.T) {
	s := newServer(t)
	var events []client.CallEvent
	c := newClient(t, s, client.Refuse, func(cfg *client.Config) {
		cfg.Hooks.Called = func(_ context.Context, e client.CallEvent) { events = append(events, e) }
	})
	ctx := context.Background()
	calls := map[string]func() error{
		"SetLimit": func() error {
			_, err := c.SetLimit(ctx, &quotav1alpha1.SetLimitRequest{ScopeId: "customer-sample-1"})
			return err
		},
		"GetLimit": func() error {
			_, err := c.GetLimit(ctx, &quotav1alpha1.GetLimitRequest{ScopeId: "customer-sample-1"})
			return err
		},
		"DeleteLimit": func() error {
			_, err := c.DeleteLimit(ctx, &quotav1alpha1.DeleteLimitRequest{ScopeId: "customer-sample-1"})
			return err
		},
		"Usage": func() error {
			_, err := c.Usage(ctx, &quotav1alpha1.UsageRequest{ScopeId: "customer-sample-1"})
			return err
		},
	}
	for name, do := range calls {
		for _, f := range []struct {
			b    behaviour
			code connect.Code
		}{
			{failing(503, "unavailable", "store"), connect.CodeUnavailable},
			{failing(401, "unauthenticated", "token"), connect.CodeUnauthenticated},
			{failing(403, "permission_denied", "rule"), connect.CodePermissionDenied},
		} {
			before := len(s.requests())
			s.play(f.b)
			err := do()
			got := s.requests()[before:]
			if connect.CodeOf(err) != f.code || len(got) != 1 {
				t.Fatalf("%s: err = %v with %d requests, want %v and one", name, err, len(got), f.code)
			}
			if got[0].path != "/quota.v1alpha1.QuotaService/"+name {
				t.Errorf("%s: path %q", name, got[0].path)
			}
			for _, secret := range []string{"customer-sample-1", "secret-token"} {
				if strings.Contains(err.Error(), secret) {
					t.Errorf("%s: the error holds %q", name, secret)
				}
			}
			if e := events[len(events)-1]; e.Call != name || e.Code != f.code || e.ServerReason != f.b.Error.Reason {
				t.Errorf("%s: the hook got %+v", name, e)
			}
		}
	}

	// The token is read again after unauthenticated, for the next call.
	got := s.requests()
	if got[1].token == got[2].token {
		t.Error("the call after unauthenticated carried the same token")
	}

	s.play(behaviour{Answer: []byte(`{}`)}) // an empty message is a valid SetLimitResponse too
	if err := calls["SetLimit"](); err != nil {
		t.Errorf("SetLimit: %v", err)
	}
}

// A redirect is not followed: the token goes to the configured address only.
func TestNoRedirect(t *testing.T) {
	var followed sync.Map
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { followed.Store("yes", true) }))
	defer other.Close()
	s := httptest.NewTLSServer(http.RedirectHandler(other.URL, http.StatusTemporaryRedirect))
	defer s.Close()
	c, err := client.New(client.Config{
		BaseURL:      s.URL,
		NewTransport: func() http.RoundTripper { return s.Client().Transport.(*http.Transport).Clone() },
		Tokens:       &counting{},
		NoAnswer:     map[string]client.Rule{meter: client.Refuse},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Admit(context.Background(), admitRequest(id)); err != nil {
		t.Fatal(err)
	}
	if _, ok := followed.Load("yes"); ok {
		t.Error("the redirect was followed")
	}
}

// At most MaxRepeats repeats are in flight, 8 by default: above that the first try alone decides.
func TestMaxRepeats(t *testing.T) {
	for _, tc := range []struct{ set, want int }{{0, 8}, {2, 2}} {
		t.Run(fmt.Sprint(tc.set), func(t *testing.T) {
			t.Parallel()
			const questions = 12
			s := newServer(t)
			firsts := map[string]bool{}
			arrived := make(chan struct{})
			s.choose = func(body []byte) behaviour { // under the server's lock
				if !firsts[string(body)] {
					firsts[string(body)] = true
					if len(firsts) == questions {
						close(arrived)
					}
					return failing(503, "unavailable", "store")
				}
				return behaviour{Hang: true} // a repeat holds its place until the question's time is over
			}
			c := newClient(t, s, client.LetPass, func(cfg *client.Config) {
				cfg.MaxRepeats = tc.set
				// The pause holds every place until all first tries are in, also on a loaded machine.
				cfg.Times = client.Times{Total: 4 * time.Second, FirstTry: time.Second, Pause: time.Second, PauseJitter: 1}
			})

			var mu sync.Mutex
			tries := map[int]int{}
			var wg sync.WaitGroup
			for i := range questions {
				wg.Go(func() {
					d, err := c.Admit(context.Background(), admitRequest(fmt.Sprintf("019b7c1e-0000-7000-8000-%012d", i)))
					if err != nil || d.Reason != client.ReasonNoAnswer || !d.Work {
						t.Errorf("Admit = %+v, %v", d, err)
					}
					mu.Lock()
					tries[d.Tries]++
					mu.Unlock()
				})
			}
			<-arrived
			wg.Wait()
			if tries[2] != tc.want || tries[1] != questions-tc.want {
				t.Errorf("questions by tries: %v, want %d with a repeat", tries, tc.want)
			}

			// The places are free again.
			d, err := c.Admit(context.Background(), admitRequest(id))
			if err != nil || d.Tries != 2 {
				t.Errorf("after the others: %+v, %v, want a repeat", d, err)
			}
		})
	}
}

// slowFresh counts the fresh reads and takes long over each, as a change of the token does to many calls at once.
type slowFresh struct {
	counting
	reads atomic.Int32
}

func (s *slowFresh) Token(ctx context.Context, fresh bool) (string, error) {
	if fresh {
		s.reads.Add(1)
		time.Sleep(time.Second)
	}
	return s.counting.Token(ctx, fresh)
}

// The repeat after a refused token is not under MaxRepeats, and those who are refused at once share one fresh read.
func TestManyUnauthenticated(t *testing.T) {
	const questions = 12
	s := newServer(t)
	refused := map[string]bool{}
	s.choose = func(body []byte) behaviour { // under the server's lock
		if !refused[string(body)] {
			refused[string(body)] = true
			return failing(401, "unauthenticated", "token")
		}
		return behaviour{Answer: []byte(`{"outcome":"OUTCOME_ADMITTED"}`)}
	}
	source := &slowFresh{}
	c := newClient(t, s, client.Refuse, func(cfg *client.Config) {
		cfg.MaxRepeats = 1
		cfg.Tokens = source
		cfg.Times = client.Times{Total: 5 * time.Second, FirstTry: 3 * time.Second}
	})
	var wg sync.WaitGroup
	for i := range questions {
		wg.Go(func() {
			d, err := c.Admit(context.Background(), admitRequest(fmt.Sprintf("019b7c1e-0000-7000-8000-%012d", i)))
			if err != nil || !d.Work || d.Tries != 2 {
				t.Errorf("Admit = %+v, %v, want work after a repeat", d, err)
			}
		})
	}
	wg.Wait()
	if n := source.reads.Load(); n != 1 {
		t.Errorf("%d fresh reads, want one for all", n)
	}
}

// A question that the caller ended before it began is counted too.
func TestCancelledIsCounted(t *testing.T) {
	s := newServer(t)
	var events []client.Event
	c := newClient(t, s, client.LetPass, func(cfg *client.Config) {
		cfg.Hooks.Decided = func(ctx context.Context, e client.Event) {
			if ctx.Err() != nil {
				t.Error("the hook got an ended context")
			}
			events = append(events, e)
		}
	})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	d, err := c.Admit(ctx, admitRequest(id))
	if !errors.Is(err, context.Canceled) || d.Work || len(s.requests()) != 0 {
		t.Errorf("Admit = %+v, %v", d, err)
	}
	if len(events) != 1 || events[0].Reason != client.ReasonCancelled || events[0].Work || events[0].Tries != 0 {
		t.Errorf("the hook got %+v", events)
	}
}

// A plain call without a deadline of its own has the Plain time.
func TestPlainCallTime(t *testing.T) {
	s := newServer(t)
	s.play(behaviour{Hang: true}, behaviour{Hang: true})
	c := newClient(t, s, client.Refuse, func(cfg *client.Config) { cfg.Times.Plain = 300 * time.Millisecond })

	start := time.Now()
	_, err := c.Usage(context.Background(), &quotav1alpha1.UsageRequest{})
	if connect.CodeOf(err) != connect.CodeDeadlineExceeded || time.Since(start) < 300*time.Millisecond || time.Since(start) > 2*time.Second {
		t.Errorf("without a deadline: %v after %v", err, time.Since(start))
	}

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if _, err := c.Usage(ctx, &quotav1alpha1.UsageRequest{}); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("with the caller's deadline: %v", err)
	}
}

// A request that cannot be made is a fault, not "no answer".
func TestRequestThatCannotBeSent(t *testing.T) {
	s := newServer(t)
	c := newClient(t, s, client.LetPass)
	req := admitRequest(id)
	req.ScopeId = "\xff" // not UTF-8
	d, err := c.Admit(context.Background(), req)
	if err != nil || d.Work || d.Reason != client.ReasonFault || !d.Alert || len(s.requests()) != 0 {
		t.Errorf("Admit = %+v, %v with %d requests, want a fault", d, err, len(s.requests()))
	}
}

// Many questions at once over a server that drops, fails and answers: for the race detector.
func TestConcurrent(t *testing.T) {
	s := newServer(t)
	answer := behaviour{Answer: []byte(`{"outcome":"OUTCOME_ADMITTED"}`)}
	var script []behaviour
	for i := range 200 {
		switch i % 10 {
		case 3:
			script = append(script, failing(503, "unavailable", "store"))
		case 7:
			script = append(script, failing(401, "unauthenticated", "token"))
		default:
			script = append(script, answer)
		}
	}
	s.play(script...)
	c := newClient(t, s, client.LetPass)
	var wg sync.WaitGroup
	for range 50 {
		wg.Go(func() {
			if _, err := c.Admit(context.Background(), admitRequest(id)); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
}
