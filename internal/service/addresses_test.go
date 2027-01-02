package service_test

import (
	"slices"
	"strings"
	"testing"
)

// TestCheckRefusesAnAddressThatServeCannotBind: a listen address of a wrong form is refused by check and by serve, without a port being
// opened.
func TestCheckRefusesAnAddressThatServeCannotBind(t *testing.T) {
	e := newEnv(t)
	good := []string{"--token-audience", audience, "--plan", e.planFile, "--caller", "sa:app/spender=spend"}
	for _, c := range []struct {
		name  string
		flags []string
		want  string
	}{
		{"listen without a port", []string{"--listen", "nonsense"}, "--listen is not an address"},
		{"health without a port", []string{"--health-listen", "nonsense"}, "--health-listen is not an address"},
		{"an IPv6 address without brackets", []string{"--health-listen", "::1:8080"}, "--health-listen is not an address"},
		{"a port out of range", []string{"--listen", ":70000"}, "--listen has a port"},
		{"a port that is no service", []string{"--health-listen", ":no-such-service"}, "--health-listen has a port"},
		{"a metrics port that is none", []string{"--metrics", "127.0.0.1:no-such-service"}, "--metrics has a port"},
		{"one port twice", []string{"--listen", ":8443", "--health-listen", "127.0.0.1:8443"}, "--listen and --health-listen take one port"},
		{"one port for metrics too", []string{"--health-listen", "127.0.0.1:9090", "--metrics", "127.0.0.1:9090"}, "--health-listen and --metrics take one port"},
	} {
		for _, name := range []string{"check", "serve"} {
			s, out := command(t, slices.Concat([]string{name}, good, c.flags)...)
			if s != 2 || !strings.Contains(out, c.want) {
				t.Errorf("%s, %s: exit %d, want 2 with %q: %s", name, c.name, s, c.want, out)
			}
		}
	}
	// One port on two addresses, a port that the system picks, and a socket for the metrics are fine.
	for _, flags := range [][]string{
		{"--health-listen", "127.0.0.1:8080", "--metrics", "[::1]:8080"},
		{"--health-listen", "127.0.0.1:0", "--metrics", "127.0.0.1:0"},
		{"--health-listen", ":http", "--metrics", "unix:/nonexistent/m.sock"},
	} {
		if s, out := command(t, slices.Concat([]string{"check"}, good, flags)...); s != 0 {
			t.Errorf("check %v: exit %d: %s", flags, s, out)
		}
	}
}

// TestCheckTakesListenAsTheWholeCommandLine: with --listen, check requires what serve requires; and it holds the issuer to the verifier's
// rule.
func TestCheckTakesListenAsTheWholeCommandLine(t *testing.T) {
	e := newEnv(t)
	full := append(append([]string{"check"}, e.args()[1:]...),
		"--store-socket", "/nonexistent/counters", "--limits-store-socket", "/nonexistent/limits")
	without := func(flag string) []string {
		i := slices.Index(full, flag)
		return slices.Concat(full[:i], full[i+2:])
	}
	for _, flag := range []string{"--tls-cert", "--tls-key", "--token-issuer", "--health-listen", "--store-socket", "--limits-store-socket"} {
		if s, out := command(t, without(flag)...); s != 2 || !strings.Contains(out, flag+" is required") {
			t.Errorf("without %s: exit %d: %s", flag, s, out)
		}
	}
	good := []string{"check", "--token-audience", audience, "--plan", e.planFile, "--caller", "sa:app/spender=spend"}
	for name, flags := range map[string][]string{
		"an issuer that is no URL":     {"--token-issuer", "issuer"},
		"an issuer over http":          {"--token-issuer", "http://issuer.example"},
		"a key set URL over http":      {"--token-issuer", "https://issuer.example", "--token-jwks-url", "http://issuer.example/keys"},
		"a key set URL with a user":    {"--token-issuer", "https://issuer.example", "--token-jwks-url", "https://u@issuer.example/keys"},
		"a key set URL without a host": {"--token-issuer", "https://issuer.example", "--token-jwks-url", "https:///keys"},
	} {
		if s, out := command(t, append(slices.Clone(good), flags...)...); s != 2 || !strings.Contains(out, "--token-jwks-url") {
			t.Errorf("%s: exit %d: %s", name, s, out)
		}
	}
	for _, flags := range [][]string{
		{"--token-issuer", "https://issuer.example"},
		{"--token-issuer", "issuer", "--token-jwks-url", "https://issuer.example/keys"},
		{"--token-issuer", "https://issuer.example", "--token-jwks-ca", "/nonexistent/ca.pem"},
	} {
		if s, out := command(t, append(slices.Clone(good), flags...)...); s != 0 {
			t.Errorf("check %v: exit %d: %s", flags, s, out)
		}
	}
}
