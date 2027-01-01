package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/http/httptrace"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
)

// What a request met is read from the transport, not from the text of an error: whether it went out, whether a response came,
// whether the response broke, and what it said.

// observed is what one request met.
type observed struct {
	sent     bool // the request was handed to the transport
	answered bool // a response came
	broken   bool // the response broke while it was read
	whole    bool // the body of a 200 answer was read to its end
	status   int
	isJSON   bool
	body     bytes.Buffer // the start of a JSON body with another status than 200

	// The connection of the request; all but ended are guarded by peers.mu.
	peers *peers
	peer  *peer
	known bool // the transport reported the connection
	over  bool // the call has ended
	ended chan struct{}
}

type observedKey struct{}

// maxErrorBody bounds what is kept of an error's body.
const maxErrorBody = 64 << 10

// watched is a transport that fills the observed of each request's context.
type watched struct {
	next  http.RoundTripper
	peers *peers
}

// RoundTrip implements [http.RoundTripper].
func (w watched) RoundTrip(r *http.Request) (*http.Response, error) {
	o, ok := r.Context().Value(observedKey{}).(*observed)
	if !ok {
		return w.next.RoundTrip(r)
	}
	o.sent = true
	w.peers.begin(o)
	trace := &httptrace.ClientTrace{GotConn: func(i httptrace.GotConnInfo) { w.peers.got(o, i.Conn) }}
	res, err := w.next.RoundTrip(r.WithContext(httptrace.WithClientTrace(r.Context(), trace)))
	if err != nil || res == nil {
		return res, err
	}
	o.answered, o.status = true, res.StatusCode
	media, _, _ := mime.ParseMediaType(res.Header.Get("Content-Type"))
	o.isJSON = media == "application/json"
	if res.StatusCode == http.StatusOK {
		res.Body = &watchedBody{ReadCloser: res.Body, o: o}
		return res, nil
	}
	// An error's body is read here: connect-go does not read one that is not JSON, nor one of a try whose time is over, and whether
	// the body arrived whole is part of what the answer means.
	b, err := io.ReadAll(io.LimitReader(res.Body, maxErrorBody))
	_ = res.Body.Close()
	o.broken = err != nil
	if o.isJSON {
		o.body.Write(b)
	}
	var rest io.Reader = bytes.NewReader(b)
	if err != nil {
		rest = io.MultiReader(rest, failed{err})
	}
	res.Body = io.NopCloser(rest)
	return res, nil
}

// failed is the rest of a body that broke.
type failed struct{ err error }

func (f failed) Read([]byte) (int, error) { return 0, f.err }

type watchedBody struct {
	io.ReadCloser
	o      *observed
	closed bool
}

func (b *watchedBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	switch {
	case errors.Is(err, io.EOF):
		b.o.whole = true
	case err != nil && !b.closed:
		b.o.broken = true
	}
	return n, err
}

func (b *watchedBody) Close() error {
	b.closed = true
	return b.ReadCloser.Close()
}

// sentCode is the code that the server itself wrote: the one of a Connect error in the body. A code that a library makes out of an
// HTTP status is not one.
func (o *observed) sentCode() (connect.Code, bool) {
	if o.status == http.StatusOK || !o.isJSON {
		return 0, false
	}
	var e struct {
		Code string `json:"code"`
	}
	var code connect.Code
	if json.Unmarshal(o.body.Bytes(), &e) != nil || code.UnmarshalText([]byte(e.Code)) != nil {
		return 0, false
	}
	return code, true
}

var errNotEncoded = errors.New("quota client: the message cannot be encoded")

// encodes reports whether the message can be written at all, such as with strings that are UTF-8. connect-go sends an empty request
// when it cannot, so it is asked before anything is sent.
func encodes(msg any) bool {
	m, ok := msg.(proto.Message)
	if !ok {
		return false
	}
	_, err := proto.Marshal(m)
	return err == nil
}

// call sends one message with the token, and says what the request met.
func call[Req, Res any](ctx context.Context, cl *connect.Client[Req, Res], token string, msg *Req) (*Res, *observed, error) {
	o := &observed{}
	req := connect.NewRequest(msg)
	req.Header().Set("Authorization", "Bearer "+token)
	res, err := cl.CallUnary(context.WithValue(ctx, observedKey{}, o), req)
	if o.peers != nil {
		o.peers.end(o, err == nil, refusalReason(err))
	}
	if err != nil {
		return nil, o, err
	}
	return res.Msg, o, nil
}
