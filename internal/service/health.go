package service

import (
	"io"
	"net"
	"net/http"
	"sync"
	"time"
)

const (
	healthTimeout   = 2 * time.Second
	healthMaxHeader = 4 << 10
	healthMaxConns  = 1000
)

// limited is a listener that has at most as many connections open as places; a further one waits to be accepted.
type limited struct {
	net.Listener
	places chan struct{}
	closed chan struct{}
	close  sync.Once
}

func newLimited(ln net.Listener, n int) *limited {
	return &limited{Listener: ln, places: make(chan struct{}, n), closed: make(chan struct{})}
}

// Accept implements net.Listener.
func (l *limited) Accept() (net.Conn, error) {
	select {
	case l.places <- struct{}{}:
	case <-l.closed:
		return nil, net.ErrClosed
	}
	c, err := l.Listener.Accept()
	if err != nil {
		<-l.places
		return nil, err
	}
	return &placed{Conn: c, free: sync.OnceFunc(func() { <-l.places })}, nil
}

// Close implements net.Listener.
func (l *limited) Close() error {
	l.close.Do(func() { close(l.closed) })
	return l.Listener.Close()
}

// placed is a connection that gives its place back when it is closed.
type placed struct {
	net.Conn
	free func()
}

// Close implements net.Conn.
func (c *placed) Close() error {
	defer c.free()
	return c.Conn.Close()
}

// serveHealth serves the health port on ln in plain HTTP, for the probes of the kubelet: GET /livez answers 200 while the process runs,
// and GET /readyz 200 while ready says so, 503 otherwise. It names no caller and no key. The function it returns closes the port.
func serveHealth(ln net.Listener, ready func() bool) (closeServer func()) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /livez", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "ok\n") })
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, _ *http.Request) {
		if !ready() {
			http.Error(w, "not ready", http.StatusServiceUnavailable)
			return
		}
		_, _ = io.WriteString(w, "ok\n")
	})
	// The port names nobody, so it is held small: short times, small headers, one request a connection, and a bound on the
	// connections that is far above what the probes need: a program without any right must not be able to take every place from
	// /livez, or the kubelet restarts the copy.
	srv := &http.Server{
		Handler: mux, ReadHeaderTimeout: healthTimeout, ReadTimeout: healthTimeout, WriteTimeout: healthTimeout,
		MaxHeaderBytes: healthMaxHeader,
	}
	srv.SetKeepAlivesEnabled(false)
	go func() { _ = srv.Serve(newLimited(ln, healthMaxConns)) }()
	return func() { _ = srv.Close() }
}
