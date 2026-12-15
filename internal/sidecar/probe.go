package sidecar

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/truvity/atoom/socket"
)

// ProbePath is the path that the sidecar's own mux answers with 200 and no body once it is serving. It is a plain GET and not a Connect
// call: it carries no message, reads no store and calls no emitter, so a store or a transport that does not answer never makes the
// pod unready (decision 0008). It passes the guard like any call.
const ProbePath = "/probe"

// DefaultProbeTimeout is the time a probe waits for the answer.
const DefaultProbeTimeout = 2 * time.Second

// Probe asks the sidecar on the socket at path whether it is serving: nil when it answers 200.
func Probe(ctx context.Context, path string, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://sidecar"+ProbePath, http.NoBody)
	if err != nil {
		return err
	}
	hc := socket.Client(path)
	defer hc.CloseIdleConnections()
	res, err := hc.Do(req)
	if err != nil {
		return fmt.Errorf("probe: %w", err)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("probe: the sidecar answered %d", res.StatusCode)
	}
	return nil
}
