package service

import (
	"context"
	"log/slog"
	"net"
	"strings"

	"atoom.id/socket/satoken"
)

// listenAddress is a TCP address to listen on, taken apart.
type listenAddress struct {
	flag, host string
	port       int
}

// everyHost says whether the address is on every interface: then no other listener can have its port.
func (a listenAddress) everyHost() bool {
	ip := net.ParseIP(a.host)
	return a.host == "" || ip != nil && ip.IsUnspecified()
}

// checkAddresses refuses, without opening a port, what the bind of a listen address would refuse by its form: an address that is not
// host:port, a port that is none, and two listeners of one port. A flag that is not given is not judged. Whether the host is one of this
// machine's and whether the port is free is known only at the bind. A message never repeats the value.
func (s *settings) checkAddresses() error {
	metrics := s.metricsAddress
	if strings.HasPrefix(metrics, "unix:") {
		metrics = ""
	}
	var taken []listenAddress
	for _, f := range []struct{ flag, v string }{
		{"--listen", s.listener.Lookup("listen").Value.String()}, {"--health-listen", s.healthListen}, {"--metrics", metrics},
	} {
		if f.v == "" {
			continue
		}
		host, service, err := net.SplitHostPort(f.v)
		if err != nil {
			return usagef("%s is not an address as host:port, such as :8443", f.flag)
		}
		port, err := net.LookupPort("tcp", service)
		if err != nil {
			return usagef("%s has a port that is no TCP port: a number up to 65535", f.flag)
		}
		a := listenAddress{flag: f.flag, host: host, port: port}
		for _, b := range taken {
			if port != 0 && port == b.port && (host == b.host || a.everyHost() || b.everyHost()) {
				return usagef("%s and %s take one port: give each its own", b.flag, a.flag)
			}
		}
		taken = append(taken, a)
	}
	return nil
}

// checkIssuer holds --token-issuer and --token-jwks-url to the rule of atoom's token verifier, which serve makes: without the second, the
// first is an https URL. No file is read and nothing is fetched: the verifier is made with a context that has ended.
func (s *settings) checkIssuer() error {
	value := func(name string) string { return s.listener.Lookup(name).Value.String() }
	if value("token-issuer") == "" {
		return nil
	}
	over, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := satoken.New(over, satoken.Options{
		Issuer: value("token-issuer"), Audience: s.audience(), JWKSURL: value("token-jwks-url"), Logger: slog.New(slog.DiscardHandler),
	})
	if err != nil {
		return usagef("--token-issuer, --token-jwks-url: without the second, the first is an https URL, and the second is one always")
	}
	return nil
}

// checkWholeCommandLine is what serve requires beyond load, for a check that was given --listen and so the whole command line of serve.
func (s *settings) checkWholeCommandLine() error {
	value := func(name string) string { return s.listener.Lookup(name).Value.String() }
	if value("listen") == "" {
		return nil
	}
	for _, r := range []struct{ flag, v string }{
		{"--tls-cert", value("tls-cert")}, {"--tls-key", value("tls-key")}, {"--token-issuer", value("token-issuer")},
		{"--health-listen", s.healthListen}, {"--store-socket", s.storeSocket}, {"--limits-store-socket", s.limitsSocket},
	} {
		if r.v == "" {
			return usagef("%s is required: --listen is given, so the flags are held to what serve requires", r.flag)
		}
	}
	return nil
}
