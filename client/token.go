package client

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"time"
)

// TokenSource gives the token of a call.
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
	var (
		t   string
		err error
	)
	if fresh {
		t, err = c.freshToken(ctx)
	} else {
		t, err = c.tokens.Token(ctx, false)
	}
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

// freshRead is one read of the token after it was refused, shared by all who ask while it runs.
type freshRead struct {
	done  chan struct{} // closed when token and err are set
	token string
	err   error
}

// freshToken reads the token again. During a change of the token many calls are refused at once: they share one read.
func (c *Client) freshToken(ctx context.Context) (string, error) {
	c.mu.Lock()
	r := c.reading
	if r != nil {
		c.mu.Unlock()
		select {
		case <-r.done:
			return r.token, r.err
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	r = &freshRead{done: make(chan struct{})}
	c.reading = r
	c.mu.Unlock()

	// The read is for the others too: the end of this caller's context does not end it.
	shared, cancel := context.WithTimeout(context.WithoutCancel(ctx), c.times.Total)
	defer cancel()
	r.token, r.err = c.tokens.Token(shared, true)

	c.mu.Lock()
	c.reading = nil
	c.mu.Unlock()
	close(r.done)
	return r.token, r.err
}
