package client

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"time"
)

// TokenSource gives the token of a call. The client calls it from a goroutine of its own, at most once at a time with fresh and once
// without, and shares the answer with all who wait. A question waits no longer than its own time, also when Token does not return.
type TokenSource interface {
	// Token returns the token. With fresh the service has refused the last one: read it again, do not answer from memory. The
	// client does not repeat an error's text, so it may say what it likes.
	Token(ctx context.Context, fresh bool) (string, error)
}

// tokenAge is how long a token that was read from a file is used before the file is read again.
const tokenAge = time.Minute

// FileToken reads the token from a file, such as a projected service account token: at the first call, again when the last read is a
// minute old, and at once when the service refused the token.
func FileToken(path string) TokenSource { return &fileToken{path: path, now: time.Now} }

type fileToken struct {
	path string
	now  func() time.Time

	mu    sync.Mutex
	value string
	read  time.Time
}

// Token implements [TokenSource].
func (f *fileToken) Token(_ context.Context, fresh bool) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !fresh && f.value != "" && f.now().Sub(f.read) < tokenAge {
		return f.value, nil
	}
	b, err := os.ReadFile(f.path)
	if err != nil {
		f.value = ""
		return "", err
	}
	f.value, f.read = strings.TrimSpace(string(b)), f.now()
	return f.value, nil
}

// token asks the source and checks that the answer can go into a header: a token that cannot is a fault here, and would otherwise
// look like "no answer".
func (c *Client) token(ctx context.Context, fresh bool) (string, error) {
	t, err := c.readToken(ctx, fresh)
	if err != nil {
		// The source's own text is not passed on: it may hold anything.
		return "", errNoToken
	}
	if t == "" || strings.IndexFunc(t, func(r rune) bool { return r <= ' ' || r > '~' }) >= 0 {
		return "", errNoToken
	}
	return t, nil
}

var errNoToken = errors.New("quota client: no usable token")

// tokenRead is one call of the source, shared by all who ask while it runs.
type tokenRead struct {
	done  chan struct{} // closed when token and err are set
	token string
	err   error
}

// readToken asks the source in a goroutine and waits as long as ctx allows, so that a source that is slow or hangs does not hold a
// question longer than its time. One read runs at a time, and one more for a refused token: during a change of the token many calls
// are refused at once and share it.
func (c *Client) readToken(ctx context.Context, fresh bool) (string, error) {
	kind := 0
	if fresh {
		kind = 1
	}
	c.mu.Lock()
	r := c.reads[kind]
	if r == nil {
		r = &tokenRead{done: make(chan struct{})}
		c.reads[kind] = r
		// The read is for the others too: the end of this caller's context does not end it.
		go c.runRead(context.WithoutCancel(ctx), r, kind)
	}
	c.mu.Unlock()
	select {
	case <-r.done:
		return r.token, r.err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func (c *Client) runRead(parent context.Context, r *tokenRead, kind int) {
	ctx, cancel := context.WithTimeout(parent, c.times.Total)
	defer cancel()
	defer func() {
		// A source that panics must not take the program down from a goroutine that the product cannot recover in.
		if recover() != nil {
			r.token, r.err = "", errNoToken
		}
		c.mu.Lock()
		c.reads[kind] = nil
		c.mu.Unlock()
		close(r.done)
	}()
	r.token, r.err = c.tokens.Token(ctx, kind == 1)
}
