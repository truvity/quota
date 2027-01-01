package service

import (
	"io"
	"net"
	"net/http"
	"time"
)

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
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	return func() { _ = srv.Close() }
}
