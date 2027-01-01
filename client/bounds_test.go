package client_test

import (
	"context"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/truvity/quota/client"
	quotav1alpha1 "github.com/truvity/quota/client/gen/quotaclient/v1alpha1"
)

// handled is a server with a handler of the test's own. open, when set, counts the connections that are open.
func handled(t *testing.T, open *atomic.Int64, h http.HandlerFunc) *server {
	t.Helper()
	s := &server{t: t}
	s.Server = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		h(w, r)
	}))
	s.EnableHTTP2 = true
	s.Config.ErrorLog = log.New(io.Discard, "", 0)
	if open != nil {
		s.Config.ConnState = func(_ net.Conn, state http.ConnState) {
			switch state {
			case http.StateNew:
				open.Add(1)
			case http.StateClosed, http.StateHijacked:
				open.Add(-1)
			case http.StateActive, http.StateIdle:
			}
		}
	}
	s.StartTLS()
	t.Cleanup(s.Close)
	return s
}

// onlyRoundTrip is a wrapped transport that does not pass CloseIdleConnections on.
type onlyRoundTrip struct{ next http.RoundTripper }

func (o onlyRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return o.next.RoundTrip(r) }

// TestNoConnectionsLeftAfterAHang: a service that hangs leaves no connections open behind the questions, also when a wrapper of the
// transport hides CloseIdleConnections.
func TestNoConnectionsLeftAfterAHang(t *testing.T) {
	for name, wrap := range map[string]func(http.RoundTripper) http.RoundTripper{
		"a transport":         func(rt http.RoundTripper) http.RoundTripper { return rt },
		"a wrapped transport": func(rt http.RoundTripper) http.RoundTripper { return onlyRoundTrip{rt} },
	} {
		t.Run(name, func(t *testing.T) { noConnectionsLeft(t, wrap) })
	}
}

func noConnectionsLeft(t *testing.T, wrap func(http.RoundTripper) http.RoundTripper) {
	var open atomic.Int64
	s := handled(t, &open, func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	transports := s.transports()
	c := newClient(t, s, client.LetPass, func(cfg *client.Config) {
		cfg.NewTransport = func() http.RoundTripper { return wrap(transports()) }
		cfg.Times = client.Times{Total: 200 * time.Millisecond, FirstTry: 80 * time.Millisecond, Pause: 10 * time.Millisecond}
	})
	for range 10 {
		_, _ = c.Admit(context.Background(), admitRequest(id))
	}
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			for range 10 {
				_, _ = c.Admit(context.Background(), admitRequest(id))
			}
		})
	}
	wg.Wait()
	// A dial that was under way when its question ended is closed Total later.
	for end := time.Now().Add(5 * time.Second); open.Load() > 0 && time.Now().Before(end); {
		time.Sleep(50 * time.Millisecond)
	}
	if n := open.Load(); n != 0 {
		t.Errorf("%d connections are open after 210 questions to a service that hangs", n)
	}
}

// TestServerDeadlineBeforeTheCallers: the service is told the caller's deadline and can answer deadline_exceeded a moment before the
// caller's own clock says that it passed. That is the caller's deadline, not "no answer".
func TestServerDeadlineBeforeTheCallers(t *testing.T) {
	// The caller's deadline, which the test tells its server, so that the server can answer exactly a millisecond before it.
	var deadline atomic.Pointer[time.Time]
	var requests atomic.Int32
	s := handled(t, nil, func(w http.ResponseWriter, _ *http.Request) {
		status, code := http.StatusServiceUnavailable, "unavailable"
		// The first try is answered at once; the repeat, which the caller's deadline limits, just before that deadline.
		if requests.Add(1)%2 == 0 {
			time.Sleep(time.Until(*deadline.Load()) - time.Millisecond)
			status, code = http.StatusGatewayTimeout, "deadline_exceeded"
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, `{"code":"`+code+`"}`)
	})
	c := newClient(t, s, client.LetPass, func(cfg *client.Config) { cfg.Times.Pause = time.Millisecond })
	var passed int
	const questions = 40
	for range questions {
		requests.Store(0)
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
		end, _ := ctx.Deadline()
		deadline.Store(&end)
		d, err := c.Admit(ctx, admitRequest(id))
		cancel()
		if d.Work || !errors.Is(err, context.DeadlineExceeded) {
			passed++
		}
	}
	if passed != 0 {
		t.Errorf("%d of %d questions did not end with the caller's deadline", passed, questions)
	}
}

// switched is a token source whose token is set by the test.
type switched struct{ token atomic.Value }

func (s *switched) Token(context.Context, bool) (string, error) {
	t, _ := s.token.Load().(string)
	return t, nil
}

// TestNewTokenEndsTheWait: a refused repeat holds the next repeats back for a second, and another token ends that at once.
func TestNewTokenEndsTheWait(t *testing.T) {
	s := newServer(t)
	source := &switched{}
	source.token.Store("secret-token-old")
	c := newClient(t, s, client.LetPass, func(cfg *client.Config) { cfg.Tokens = source })
	refused := failing(401, "unauthenticated", "token")
	ask := func(want int, script ...behaviour) {
		t.Helper()
		s.play(script...)
		d, err := c.Admit(context.Background(), admitRequest(id))
		if err != nil || d.Tries != want {
			t.Errorf("%+v, %v: want %d tries", d, err, want)
		}
	}
	ask(2, refused, refused)
	ask(1, refused)
	source.token.Store("secret-token-new")
	ask(2, refused, refused)
	ask(1, refused)
}

// stuck is a token source that does not return until it is let go.
type stuck struct {
	calls   atomic.Int32
	release chan struct{}
}

func (s *stuck) Token(context.Context, bool) (string, error) {
	s.calls.Add(1)
	<-s.release
	return "sample", nil
}

// TestSlowTokenSource: a source that hangs does not hold a question past its time or its caller's, and is read once at a time.
func TestSlowTokenSource(t *testing.T) {
	s := newServer(t)
	source := &stuck{release: make(chan struct{})}
	defer close(source.release)
	c := newClient(t, s, client.LetPass, func(cfg *client.Config) { cfg.Tokens = source; cfg.Times.Total = 700 * time.Millisecond })

	var wg sync.WaitGroup
	for range 30 {
		wg.Go(func() {
			start := time.Now()
			d, err := c.Admit(context.Background(), admitRequest(id))
			if err != nil || d.Work || d.Reason != client.ReasonFault || time.Since(start) > 2*time.Second {
				t.Errorf("after %v: %+v, %v", time.Since(start), d, err)
			}
		})
	}
	wg.Wait()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := c.Admit(ctx, admitRequest(id)); !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 500*time.Millisecond {
		t.Errorf("with a deadline of 50ms: %v after %v", err, time.Since(start))
	}
	if n := source.calls.Load(); n != 1 {
		t.Errorf("the source was called %d times while it had not returned, want once", n)
	}
}

// panicking panics on its first call.
type panicking struct{ n atomic.Int32 }

func (p *panicking) Token(context.Context, bool) (string, error) {
	if p.n.Add(1) == 1 {
		panic("source")
	}
	return "sample", nil
}

// TestTokenSourcePanics: a panic is a fault of that question, and the next one reads again.
func TestTokenSourcePanics(t *testing.T) {
	s := newServer(t)
	c := newClient(t, s, client.LetPass, func(cfg *client.Config) { cfg.Tokens = &panicking{} })
	d, err := c.Admit(context.Background(), admitRequest(id))
	if err != nil || d.Work || d.Reason != client.ReasonFault || d.Tries != 0 {
		t.Errorf("the panic: %+v, %v", d, err)
	}
	s.play(behaviour{Answer: []byte(`{"outcome":"OUTCOME_ADMITTED"}`)})
	if d, err = c.Admit(context.Background(), admitRequest(id)); err != nil || !d.Work {
		t.Errorf("the next question: %+v, %v", d, err)
	}
}

// TestPlainCallLongest: a plain call ends after PlainMax, however late the caller's deadline is.
func TestPlainCallLongest(t *testing.T) {
	s := handled(t, nil, func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	c := newClient(t, s, client.Refuse, func(cfg *client.Config) { cfg.Times.PlainMax = 200 * time.Millisecond })
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	start := time.Now()
	_, err := c.Usage(ctx, &quotav1alpha1.UsageRequest{})
	if connect.CodeOf(err) != connect.CodeDeadlineExceeded || time.Since(start) > 2*time.Second {
		t.Errorf("%v after %v", err, time.Since(start))
	}
}

// TestReplySize: a reply is read to 64 KiB, and a reply to Usage, which grows with the Plan, to 1 MiB.
func TestReplySize(t *testing.T) {
	long := strings.Repeat("m", 100)
	usage := &quotav1alpha1.UsageResponse{}
	for range 1000 {
		usage.Meters = append(usage.Meters, &quotav1alpha1.MeterUsage{Meter: long})
	}
	big, err := proto.Marshal(usage)
	if err != nil {
		t.Fatal(err)
	}
	s := handled(t, nil, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", r.Header.Get("Content-Type"))
		_, _ = w.Write(big) // an AdmitResponse skips the fields that it does not have
	})
	c := newClient(t, s, client.LetPass)
	got, err := c.Usage(context.Background(), &quotav1alpha1.UsageRequest{})
	if err != nil || len(got.GetMeters()) != 1000 {
		t.Errorf("Usage of %d bytes: %d meters, %v", len(big), len(got.GetMeters()), err)
	}
	d, err := c.Admit(context.Background(), admitRequest(id))
	if err != nil || d.Work || d.Reason != client.ReasonFault || d.Code != connect.CodeResourceExhausted {
		t.Errorf("Admit with a reply of %d bytes: %+v, %v", len(big), d, err)
	}
}
