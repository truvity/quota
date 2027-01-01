// Package client is the thin Go client of quota-service (planned: docs/decisions/0011-quota-service.md).
//
// [Client.Admit] asks one question and returns one decision, work or refuse, by the record's table: a short time limit, at most one
// repeat, on a new connection, and for each meter a written rule for the case that no answer comes. The other calls of the contract are
// plain calls with the sign-in.
//
// No error and no hook of this package holds a token, a customer id or an operation id.
package client

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"

	quotav1alpha1 "github.com/truvity/quota/client/gen/quotaclient/v1alpha1"
)

// Rule says what the product does with a meter's work when quota-service gives no answer. There is no default: the zero value is no
// rule, and [New] refuses it.
type Rule int

// The two rules. Write the same choice here as the fail mode of the meter's line in the Plan.
const (
	Refuse  Rule = iota + 1 // without an answer the work is refused
	LetPass                 // without an answer the work runs, and is not counted by quota
)

// Times are the time values of [Client.Admit]. A field that is 0 has the value of [DefaultTimes].
type Times struct {
	Total       time.Duration // the whole question: both tries and the pause
	FirstTry    time.Duration // the first try
	Pause       time.Duration // between the tries
	PauseJitter time.Duration // the random part of the pause: it is Pause plus or minus up to this
	AlertAfter  time.Duration // "no answer" that goes on for longer than this, over three questions or more, is an alert
	Plain       time.Duration // a plain call, when the caller's context has no deadline
	PlainMax    time.Duration // the longest that a plain call takes, whatever the caller's deadline
}

// DefaultTimes are the values of record 0011, and 2 seconds for a plain call, 30 at the longest. They are first guesses until they are
// measured.
func DefaultTimes() Times {
	return Times{
		Total:       500 * time.Millisecond,
		FirstTry:    200 * time.Millisecond,
		Pause:       50 * time.Millisecond,
		PauseJitter: 20 * time.Millisecond,
		AlertAfter:  5 * time.Minute,
		Plain:       2 * time.Second,
		PlainMax:    30 * time.Second,
	}
}

// defaultMaxRepeats is how many repeats after no answer one client has in flight at once.
const defaultMaxRepeats = 8

// The most that the client reads of one reply. A reply to Usage has one entry of about 120 bytes for each meter of the Plan, and a
// Plan has no limit of meters: 1 MiB is more than 8000 of them. Every other reply is one small message.
const (
	maxReply      = 64 << 10
	maxUsageReply = 1 << 20
)

// alertQuestions is how many questions without an answer, with none answered between, a long spell has at least.
const alertQuestions = 3

// Config is what [New] needs. Only Times, MaxRepeats and Hooks may be left out.
type Config struct {
	// BaseURL is the service's address, "https://host:port", with a path prefix if there is one in front of it.
	BaseURL string

	// NewTransport returns a transport with connections of its own, never one that shares a connection pool with an earlier one. The
	// client keeps one transport and calls NewTransport again for a repeat, so that the repeat does not go out on the kept connection,
	// which stays on one copy of the service. It sets the TLS settings (TLS 1.3, the CA of the service), and not
	// http.DefaultTransport itself.
	//
	// What the transport must offer, as a *http.Transport does:
	//   - it reports the connection of each request through net/http/httptrace (GotConn). The client uses it to see which calls
	//     shared a connection, and to close the connections of a transport that it has given up;
	//   - CloseIdleConnections;
	//   - its own limits for what no request waits for any more: set TLSHandshakeTimeout, a dial timeout and IdleConnTimeout.
	NewTransport func() http.RoundTripper

	// Tokens gives the workload token of each call. [FileToken] reads a projected token.
	Tokens TokenSource

	// Times are the time values.
	Times Times

	// NoAnswer is the rule of each meter that the product asks about. A meter without a rule is an error of Admit.
	NoAnswer map[string]Rule

	// MaxRepeats is how many repeats after no answer may be in flight at once; 0 means 8. Above it the first try alone decides,
	// so that a service that struggles does not get twice the load. A repeat after a refused token is not under it.
	MaxRepeats int

	// Hooks are for the product's log and counters.
	Hooks Hooks
}

// Client asks one quota-service. It is safe for concurrent use.
type Client struct {
	base         string
	newTransport func() http.RoundTripper
	tokens       TokenSource
	times        Times
	noAnswer     map[string]Rule
	hooks        Hooks
	repeats      chan struct{} // one place for each repeat in flight

	mu            sync.Mutex
	kept          *conn         // the kept connection; nil until it is needed, and after one that gave no answer
	noAnswerSince time.Time     // the start of the unbroken run of questions without an answer
	noAnswers     int           // the questions in that run; 0 while there is an answer
	reads         [2]*tokenRead // the calls of the token source that run: the plain one and the one for a refused token
	stale         string        // the token that a repeat was refused with, or ""
	probed        time.Time     // when a question last repeated with it
}

// New checks the configuration. It does not connect.
func New(cfg Config) (*Client, error) {
	u, err := url.Parse(cfg.BaseURL)
	// The address is not repeated in the error: it may hold a password.
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("quota client: BaseURL must be https://host, without user, query or fragment")
	}
	if cfg.NewTransport == nil {
		return nil, errors.New("quota client: NewTransport is required")
	}
	if first, second := cfg.NewTransport(), cfg.NewTransport(); first == nil || second == nil || same(first, second) {
		return nil, errors.New("quota client: NewTransport must return a new transport on every call")
	}
	if cfg.Tokens == nil {
		return nil, errors.New("quota client: Tokens is required")
	}
	times, err := withDefaults(cfg.Times)
	if err != nil {
		return nil, err
	}
	if cfg.MaxRepeats < 0 {
		return nil, errors.New("quota client: MaxRepeats is below 0")
	}
	if cfg.MaxRepeats == 0 {
		cfg.MaxRepeats = defaultMaxRepeats
	}
	if len(cfg.NoAnswer) == 0 {
		return nil, errors.New("quota client: NoAnswer needs a rule for each meter")
	}
	rules := make(map[string]Rule, len(cfg.NoAnswer))
	for meter, rule := range cfg.NoAnswer {
		if meter == "" || (rule != Refuse && rule != LetPass) {
			return nil, fmt.Errorf("quota client: the meter %q needs the rule Refuse or LetPass", meter)
		}
		rules[meter] = rule
		// Work that runs uncounted must be seen somewhere: the hook is where its count and its alert go.
		if rule == LetPass && cfg.Hooks.Decided == nil {
			return nil, fmt.Errorf("quota client: the meter %q has the rule LetPass, which needs Hooks.Decided", meter)
		}
	}
	return &Client{
		base:         strings.TrimSuffix(cfg.BaseURL, "/"),
		newTransport: cfg.NewTransport,
		tokens:       cfg.Tokens,
		times:        times,
		noAnswer:     rules,
		hooks:        cfg.Hooks,
		repeats:      make(chan struct{}, cfg.MaxRepeats),
	}, nil
}

// same reports whether two transports are one value. Values that cannot be compared, such as functions, are taken as different.
func same(a, b http.RoundTripper) bool {
	return reflect.ValueOf(a).Comparable() && reflect.ValueOf(b).Comparable() && a == b
}

func withDefaults(t Times) (Times, error) {
	d := DefaultTimes()
	for _, f := range []struct {
		v   *time.Duration
		def time.Duration
	}{
		{&t.Total, d.Total},
		{&t.FirstTry, d.FirstTry},
		{&t.Pause, d.Pause},
		{&t.PauseJitter, d.PauseJitter},
		{&t.AlertAfter, d.AlertAfter},
		{&t.Plain, d.Plain},
		{&t.PlainMax, d.PlainMax},
	} {
		if *f.v < 0 {
			return t, errors.New("quota client: a time value is below 0")
		}
		if *f.v == 0 {
			*f.v = f.def
		}
	}
	if t.FirstTry >= t.Total {
		return t, errors.New("quota client: FirstTry must be shorter than Total")
	}
	return t, nil
}

func (c *Client) pause() time.Duration {
	jitter := min(c.times.PauseJitter, c.times.Pause)
	return c.times.Pause - jitter + rand.N(2*jitter+1) //nolint:gosec // spreading load, not a secret
}

// conn is one transport and the calls over it.
type conn struct {
	users  int // the questions and calls that are on it; guarded by Client.mu
	peers  *peers
	rt     http.RoundTripper
	admit  *connect.Client[quotav1alpha1.AdmitRequest, quotav1alpha1.AdmitResponse]
	set    *connect.Client[quotav1alpha1.SetLimitRequest, quotav1alpha1.SetLimitResponse]
	get    *connect.Client[quotav1alpha1.GetLimitRequest, quotav1alpha1.GetLimitResponse]
	delete *connect.Client[quotav1alpha1.DeleteLimitRequest, quotav1alpha1.DeleteLimitResponse]
	usage  *connect.Client[quotav1alpha1.UsageRequest, quotav1alpha1.UsageResponse]
}

// servicePath is the name of the service on the wire. It is the proto's, not the name of the package of this module's messages.
const servicePath = "/quota.v1alpha1.QuotaService/"

func (c *Client) newConn() *conn {
	rt := c.newTransport()
	known := &peers{}
	h := &http.Client{
		Transport: watched{next: rt, peers: known},
		// A redirect is never followed: the token goes to the configured address only.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	base := c.base + servicePath
	// Without connect's own compression an error's body arrives as the transport unpacked it, and can be read.
	plainBody := connect.WithAcceptCompression("gzip", nil, nil)
	small := connect.WithClientOptions(plainBody, connect.WithReadMaxBytes(maxReply))
	large := connect.WithClientOptions(plainBody, connect.WithReadMaxBytes(maxUsageReply))
	return &conn{
		peers:  known,
		rt:     rt,
		admit:  connect.NewClient[quotav1alpha1.AdmitRequest, quotav1alpha1.AdmitResponse](h, base+"Admit", small),
		set:    connect.NewClient[quotav1alpha1.SetLimitRequest, quotav1alpha1.SetLimitResponse](h, base+"SetLimit", small),
		get:    connect.NewClient[quotav1alpha1.GetLimitRequest, quotav1alpha1.GetLimitResponse](h, base+"GetLimit", small),
		delete: connect.NewClient[quotav1alpha1.DeleteLimitRequest, quotav1alpha1.DeleteLimitResponse](h, base+"DeleteLimit", small),
		usage:  connect.NewClient[quotav1alpha1.UsageRequest, quotav1alpha1.UsageResponse](h, base+"Usage", large),
	}
}

func (cn *conn) closeIdle() {
	if t, ok := cn.rt.(interface{ CloseIdleConnections() }); ok {
		t.CloseIdleConnections()
	}
}

// current is the kept connection. Whoever takes one releases it.
func (c *Client) current() *conn {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.kept == nil {
		c.kept = c.newConn()
	}
	c.kept.users++
	return c.kept
}

// fresh makes a new connection, which is the kept one from now on.
func (c *Client) fresh() *conn { return c.after(nil) }

// replace is a connection other than failed: the kept one if it is another already, else a new one. All who leave one connection at
// once share the next.
func (c *Client) replace(failed *conn) *conn { return c.after(failed) }

func (c *Client) after(failed *conn) *conn {
	c.mu.Lock()
	old := c.kept
	if failed != nil && old != nil && old != failed {
		old.users++
		c.mu.Unlock()
		return old
	}
	cn := c.newConn()
	cn.users++
	c.kept = cn
	unused := old != nil && old.users == 0
	c.mu.Unlock()
	if unused {
		c.shut(old)
	} else if old != nil {
		old.closeIdle()
	}
	return cn
}

// apart is a new connection that is not the kept one: it is shut when released, unless it is kept first.
func (c *Client) apart() *conn {
	c.mu.Lock()
	defer c.mu.Unlock()
	cn := c.newConn()
	cn.users++
	return cn
}

// keep makes a connection that answered the kept one.
func (c *Client) keep(cn *conn) {
	c.mu.Lock()
	old := c.kept
	c.kept = cn
	unused := old != nil && old != cn && old.users == 0
	c.mu.Unlock()
	if unused {
		c.shut(old)
	}
}

// drop forgets a connection that gave no answer.
func (c *Client) drop(cn *conn) {
	c.mu.Lock()
	if c.kept == cn {
		c.kept = nil
	}
	c.mu.Unlock()
	cn.closeIdle()
}

// release ends the use of a connection. One that is no longer the kept one is shut when the last use of it ends.
func (c *Client) release(cn *conn) {
	c.mu.Lock()
	cn.users--
	kept, last := c.kept == cn, cn.users == 0
	c.mu.Unlock()
	if kept {
		return
	}
	if last {
		c.shut(cn)
	} else {
		cn.closeIdle()
	}
}

// shut closes the connections of a transport that nothing uses any more. A transport's own CloseIdleConnections leaves a connection
// open while it still counts a request that was given up on, as on a service that hangs, so each one that the transport reported is
// closed here. One that is dialled after this is idle when it arrives, and is closed then.
func (c *Client) shut(cn *conn) {
	cn.closeIdle()
	for _, nc := range cn.peers.conns() {
		_ = nc.Close()
	}
	time.AfterFunc(c.times.Total, cn.closeIdle)
}
