package client_test

import (
	"compress/gzip"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"

	"github.com/truvity/quota/client"
	quotav1alpha1 "github.com/truvity/quota/client/gen/quotaclient/v1alpha1"
)

// behaviour is what the server does with one request (testdata/README.md).
type behaviour struct {
	DelayMs int             `json:"delayMs"`
	Answer  json.RawMessage `json:"answer"`
	Error   *struct {
		Status int    `json:"status"`
		Code   string `json:"code"`
		Reason string `json:"reason"`
	} `json:"error"`
	Raw *struct {
		Status      int    `json:"status"`
		ContentType string `json:"contentType"`
		Body        string `json:"body"`
		Location    string `json:"location"`
		Then        string `json:"then"`
	} `json:"raw"`
	Hang     bool `json:"hang"`
	Drop     bool `json:"drop"`
	Reset    bool `json:"reset"`
	Truncate bool `json:"truncate"`
}

// seen is one request as the server got it.
type seen struct {
	path, token, contentType, remote string
	proto                            int
	body                             []byte
}

type server struct {
	*httptest.Server
	t *testing.T

	mu     sync.Mutex
	script []behaviour
	got    []seen
	choose func(body []byte) behaviour // when set, in place of the script
}

type netConnKey struct{}

func newServer(t *testing.T) *server {
	t.Helper()
	s := &server{t: t}
	s.Server = httptest.NewUnstartedServer(http.HandlerFunc(s.serve))
	s.EnableHTTP2 = true
	s.Config.ConnContext = func(ctx context.Context, c net.Conn) context.Context { return context.WithValue(ctx, netConnKey{}, c) }
	s.Config.ErrorLog = log.New(io.Discard, "", 0)
	s.StartTLS()
	t.Cleanup(s.Close)
	return s
}

// transports is the factory of the client under test: a new pool of HTTP/2 connections on every call.
func (s *server) transports() func() http.RoundTripper {
	roots := x509.NewCertPool()
	roots.AddCert(s.Certificate())
	return func() http.RoundTripper {
		return &http.Transport{
			TLSClientConfig:   &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS13},
			ForceAttemptHTTP2: true,
			IdleConnTimeout:   time.Minute,
		}
	}
}

func (s *server) play(script ...behaviour) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.script = script
}

func (s *server) requests() []seen {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]seen(nil), s.got...)
}

func (s *server) serve(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return
	}
	s.mu.Lock()
	q := seen{
		path: r.URL.Path, token: strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "), contentType: r.Header.Get("Content-Type"),
		remote: r.RemoteAddr, proto: r.ProtoMajor, body: body,
	}
	s.got = append(s.got, q)
	var b behaviour
	scripted := len(s.script) > 0 || s.choose != nil
	switch {
	case s.choose != nil:
		b = s.choose(body)
	case scripted:
		b, s.script = s.script[0], s.script[1:]
	}
	s.mu.Unlock()
	time.Sleep(time.Duration(b.DelayMs) * time.Millisecond)

	switch {
	case !scripted:
		s.t.Errorf("the server got a request that the script has no line for: %s", r.URL.Path)
		w.WriteHeader(http.StatusTeapot)
	case b.Hang:
		<-r.Context().Done()
	case b.Drop, b.Reset:
		if c, ok := r.Context().Value(netConnKey{}).(*tls.Conn); ok {
			if tcp, ok := c.NetConn().(*net.TCPConn); ok && b.Reset {
				_ = tcp.SetLinger(0) // Close then sends a reset
			}
			_ = c.NetConn().Close()
		}
		panic(http.ErrAbortHandler)
	case b.Truncate:
		// The head of a good answer, less of the body than it announces, and then the end of the connection.
		w.Header().Set("Content-Type", q.contentType)
		w.Header().Set("Content-Length", "100")
		_, _ = w.Write([]byte{0x08, 0x01})
		_ = http.NewResponseController(w).Flush()
		time.Sleep(50 * time.Millisecond) // let it arrive
		if c, ok := r.Context().Value(netConnKey{}).(*tls.Conn); ok {
			_ = c.NetConn().Close()
		}
		panic(http.ErrAbortHandler)
	case b.Raw != nil:
		if b.Raw.Location != "" {
			w.Header().Set("Location", b.Raw.Location)
		}
		w.Header().Set("Content-Type", b.Raw.ContentType)
		if b.Raw.Then != "" {
			w.Header().Set("Content-Length", strconv.Itoa(len(b.Raw.Body)+100))
		}
		w.WriteHeader(b.Raw.Status)
		_, _ = io.WriteString(w, b.Raw.Body)
		if b.Raw.Then == "" {
			return
		}
		_ = http.NewResponseController(w).Flush()
		if b.Raw.Then == "hang" {
			<-r.Context().Done()
			return
		}
		time.Sleep(50 * time.Millisecond) // let it arrive
		if c, ok := r.Context().Value(netConnKey{}).(*tls.Conn); ok {
			_ = c.NetConn().Close()
		}
		panic(http.ErrAbortHandler)
	case b.Error != nil:
		// The message holds what must never reach an error or a hook of the client.
		var req quotav1alpha1.AdmitRequest
		_ = proto.Unmarshal(body, &req)
		e := map[string]any{"code": b.Error.Code, "message": "refused " + req.GetId() + " " + req.GetScopeId() + " " + q.token}
		if b.Error.Reason != "" {
			detail := protowire.AppendString(protowire.AppendTag(nil, 1, protowire.BytesType), b.Error.Reason)
			e["details"] = []any{map[string]string{"type": "atoom.common.v1alpha1.Refusal", "value": base64.RawStdEncoding.EncodeToString(detail)}}
		}
		w.Header().Set("Content-Type", "application/json")
		var out io.Writer = w
		if strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") { // as a connect handler does
			w.Header().Set("Content-Encoding", "gzip")
			z := gzip.NewWriter(w)
			defer func() { _ = z.Close() }()
			out = z
		}
		w.WriteHeader(b.Error.Status)
		_ = json.NewEncoder(out).Encode(e)
	default:
		var res quotav1alpha1.AdmitResponse
		if err := protojson.Unmarshal(b.Answer, &res); err != nil {
			s.t.Errorf("the answer of the script: %v", err)
		}
		out, err := proto.Marshal(&res)
		if err != nil {
			s.t.Error(err)
		}
		w.Header().Set("Content-Type", q.contentType)
		_, _ = w.Write(out)
	}
}

// counting is a token source whose token changes when it is read again.
type counting struct {
	mu sync.Mutex
	n  int
}

func (c *counting) Token(_ context.Context, fresh bool) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if fresh {
		c.n++
	}
	return "secret-token-" + strconv.Itoa(c.n), nil
}

const meter = "links-created"

func admitRequest(id string) *quotav1alpha1.AdmitRequest {
	return &quotav1alpha1.AdmitRequest{
		Product: "example", Scope: quotav1alpha1.Scope_SCOPE_CUSTOMER, ScopeId: "customer-sample-1", Meter: meter, Amount: 1, Id: id,
	}
}

func newClient(t *testing.T, s *server, rule client.Rule, change ...func(*client.Config)) *client.Client {
	t.Helper()
	cfg := client.Config{
		BaseURL:      s.URL,
		NewTransport: s.transports(),
		Tokens:       &counting{},
		Times:        client.Times{Total: 1500 * time.Millisecond, FirstTry: 600 * time.Millisecond},
		NoAnswer:     map[string]client.Rule{meter: rule},
	}
	for _, f := range change {
		f(&cfg)
	}
	if cfg.Hooks.Decided == nil { // LetPass needs it
		cfg.Hooks.Decided = func(context.Context, client.Event) {}
	}
	c, err := client.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return c
}
