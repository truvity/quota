package sidecar

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// run is one command of the sidecar and what it wrote to stderr. serve is only run with arguments that it refuses.
func run(args ...string) (int, string) {
	var out, errb bytes.Buffer
	return Run(context.Background(), "", args, &out, &errb, nil), errb.String()
}

// TestCheckTakesTheFlagsOfServe: the arguments of a pod go to check unchanged, and check opens nothing.
func TestCheckTakesTheFlagsOfServe(t *testing.T) {
	noOTel(t)
	dir := t.TempDir()
	socket, store, transport, metrics := filepath.Join(dir, "s.sock"), filepath.Join(dir, "store.sock"), filepath.Join(dir, "t.sock"), filepath.Join(dir, "m.sock")
	plan, table := writePlan(t, planJSON), writeTable(t, tableJSON)
	pod := []string{
		"--socket", socket, "--socket-mode", "0660", "--socket-gid", "1000", "--allow-uid", "1000",
		"--services", "quota,emit", "--plan", plan, "--limit-cache-ttl", "5s", "--store-socket", store,
		"--audit-table", table, "--audit-product", "demo", "--audit-release", "1.2.3", "--audit-scope", "test",
		"--audit-component", "demo", "--audit-socket", transport,
		"--metrics", "unix:" + metrics, "--otel-allow-plain-http",
	}
	if code, stderr := run(append([]string{"check"}, pod...)...); code != 0 || stderr != "" {
		t.Fatalf("check with the arguments of the pod: exit %d: %s", code, stderr)
	}
	for _, p := range []string{socket, store, transport, metrics} {
		if _, err := os.Lstat(p); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("check made %s", filepath.Base(p))
		}
	}

	// with is the pod's arguments with one flag's value changed, or the flag and its value left out for "".
	with := func(flag, value string) []string {
		var out []string
		for i := 0; i < len(pod); i++ {
			if pod[i] != flag {
				out = append(out, pod[i])
				continue
			}
			if value != "" {
				out = append(out, flag, value)
			}
			i++
		}
		return out
	}
	for _, c := range []struct {
		name string
		args []string
		want int
		msg  string
	}{
		{"a mode that is not octal", with("--socket-mode", "rw"), 2, "--socket-mode"},
		{"two rules of callers", append(with("", ""), "--allow-any-uid"), 2, "exclude each other"},
		{"a metrics address that is none", with("--metrics", "nine"), 2, "host:port"},
		{"no store socket, which serve requires", with("--store-socket", ""), 2, "--store-socket is required"},
		{"a product that the emitter does not take", with("--audit-product", "Demo"), 1, "product must be"},
	} {
		code, stderr := run(append([]string{"check"}, c.args...)...)
		if code != c.want || !strings.Contains(stderr, c.msg) {
			t.Errorf("%s: exit %d, want %d with %q: %s", c.name, code, c.want, c.msg, stderr)
		}
	}
	// Without --socket, check is asked about the Plans and the services only, as before.
	if code, stderr := run("check", "--services", "quota", "--plan", plan); code != 0 {
		t.Errorf("check of a Plan alone: exit %d: %s", code, stderr)
	}
}

// TestAuditReleaseIsRefusedAtStart: a release that audit does not take is refused by check and by serve, with what to write instead.
func TestAuditReleaseIsRefusedAtStart(t *testing.T) {
	noOTel(t)
	table := writeTable(t, tableJSON)
	for _, release := range []string{"v1.2.3", "1.2", "latest"} {
		args := append(append([]string{"--services", "emit"}, emitArgs(table)...), "--audit-release", release)
		for _, command := range [][]string{{"check"}, {"serve", "--socket", sock(t)}} {
			code, stderr := run(append(command, args...)...)
			if code != 2 || !strings.Contains(stderr, "--audit-release must be a semantic version MAJOR.MINOR.PATCH, without a v: write 1.2.3, not v1.2.3") {
				t.Errorf("%s --audit-release %s: exit %d: %s", command[0], release, code, stderr)
			}
		}
	}
	for _, release := range []string{"1.2.3", "1.2.3-rc.1+build.7"} {
		args := append(append([]string{"check", "--services", "emit"}, emitArgs(table)...), "--audit-release", release)
		if code, stderr := run(args...); code != 0 {
			t.Errorf("check --audit-release %s: exit %d: %s", release, code, stderr)
		}
	}
}
