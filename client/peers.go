package client

import (
	"context"
	"net"
	"sync"

	"connectrpc.com/connect"
)

// A listener of atoom examines only 16 calls of a connection that has no accepted call yet. After the last refused one it answers
// those that wait "unavailable", without a reason and without looking at them, and ends the connection. Every unavailable of the
// service itself carries a reason. Such an answer says nothing about the service, and reading it as "no answer" would let a refused
// caller reach the rule of a meter. So the client remembers, for each connection, whether a call on it was ever accepted, how one was
// refused, and whether one was answered that the service has no token keys.

// maxPeers bounds the connections of one transport that are remembered.
const maxPeers = 64

// peers is what one transport knows about its connections. The connection is the one that the transport reports through
// [net/http/httptrace]; a transport that reports none has all its calls under the nil one.
type peers struct {
	mu sync.Mutex
	m  map[net.Conn]*peer
}

type peer struct {
	accepted bool                   // a call got an answer of the service
	refusal  connect.Code           // 0, CodeUnauthenticated or CodePermissionDenied, which wins
	keys     bool                   // a call was answered with the reason "keys"
	told     chan struct{}          // closed at the first refusal
	open     map[*observed]struct{} // the calls on it that have not ended
}

// join puts a call on a connection, and takes it off the one it was on. The lock is held.
func (p *peers) join(o *observed, nc net.Conn) {
	if o.peer != nil {
		delete(o.peer.open, o)
	}
	at := p.m[nc]
	if at == nil {
		if p.m == nil {
			p.m = map[net.Conn]*peer{}
		}
		if len(p.m) >= maxPeers {
			for k, old := range p.m {
				if len(old.open) == 0 {
					delete(p.m, k)
				}
			}
		}
		at = &peer{told: make(chan struct{}), open: map[*observed]struct{}{}}
		p.m[nc] = at
	}
	at.open[o] = struct{}{}
	o.peer = at
}

// begin is called when a request is handed to the transport.
func (p *peers) begin(o *observed) {
	p.mu.Lock()
	defer p.mu.Unlock()
	o.peers, o.ended = p, make(chan struct{})
	p.join(o, nil)
}

// got is called when the transport has chosen a connection for the request.
func (p *peers) got(o *observed, nc net.Conn) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if o.over {
		return
	}
	o.known = true
	p.join(o, nc)
}

// end records what a call that has ended says about its connection. ok is an answer of the service, and reason the one of its error.
func (p *peers) end(o *observed, ok bool, reason string) {
	code, sent := o.sentCode()
	refused := sent && (code == connect.CodeUnauthenticated || code == connect.CodePermissionDenied)
	keys := sent && code == connect.CodeUnavailable && reason == reasonKeys
	p.mu.Lock()
	defer p.mu.Unlock()
	at := o.peer
	if ok {
		at.accepted = true
	}
	if refused && at.refusal == 0 {
		close(at.told)
	}
	if refused && at.refusal != connect.CodePermissionDenied {
		at.refusal = code
	}
	at.keys = at.keys || keys
	if (refused || keys) && !o.known {
		// The calls of all connections are under one entry: an accepted one says nothing about the connection refused now.
		at.accepted = false
	}
	o.over = true
	delete(at.open, o)
	close(o.ended)
}

// accepted reports whether a call on the connection of o was ever accepted.
func (p *peers) accepted(o *observed) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return o.peer.accepted
}

// held is what is known of the connection of o when no call on it was ever accepted: how a call was refused, and whether the service
// had no token keys. Both are empty otherwise.
//
// An answer for a call that was not examined can arrive before the answers that ended the connection. A transport reports the
// connection before it writes a request, so every call that the server can have counted is open or ended by now. With wait, held
// therefore waits for the open calls, until one of them is refused, all have ended, or ctx ends. A "keys" does not end the wait:
// a refusal that is still on its way wins over it.
func (p *peers) held(ctx context.Context, o *observed, wait bool) (refusal connect.Code, keys bool) {
	p.mu.Lock()
	at := o.peer
	var others []chan struct{}
	if wait && !at.accepted {
		for other := range at.open {
			others = append(others, other.ended)
		}
	}
	p.mu.Unlock()

wait:
	for _, ended := range others {
		select {
		case <-ended:
		case <-at.told:
			break wait
		case <-ctx.Done():
			break wait
		}
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	if at.accepted {
		return 0, false
	}
	return at.refusal, at.keys
}

// conns are the connections that the transport has reported.
func (p *peers) conns() []net.Conn {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []net.Conn
	for nc := range p.m {
		if nc != nil {
			out = append(out, nc)
		}
	}
	return out
}
