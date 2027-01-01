package client

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// The file is read again when the last read is a minute old.
func TestFileTokenAge(t *testing.T) {
	path := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(path, []byte("first"), 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	source := &fileToken{path: path, now: func() time.Time { return now }}
	for _, step := range []struct {
		after time.Duration
		write string
		want  string
	}{
		{0, "", "first"},
		{59 * time.Second, "second", "first"},
		{time.Second, "", "second"},
	} {
		if step.write != "" {
			if err := os.WriteFile(path, []byte(step.write), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		now = now.Add(step.after)
		got, err := source.Token(context.Background(), false)
		if err != nil || got != step.want {
			t.Errorf("after %v: %q, %v, want %q", step.after, got, err, step.want)
		}
	}
}
