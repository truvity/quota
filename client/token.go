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
	t, err := c.tokens.Token(ctx, fresh)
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
