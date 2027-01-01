// Package host is what the programs that serve the quota block share: reading the --plan files, opening a store on the socket of an
// atoom item-port driver, the version and the check of the telemetry settings. cmd/quota-sidecar (package internal/sidecar) and cmd/quota-service (package internal/service)
// use it.
package host

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"runtime/debug"
	"strings"
	"time"

	"atoom.id/common/call"
	"atoom.id/otel"
	"atoom.id/socket"
	"atoom.id/store/gen/atoom/store/v1alpha1/storev1alpha1connect"

	"github.com/truvity/quota"
	"github.com/truvity/quota/atoomstore"
)

// Version is the stamped version, or the module's version for a build without one.
func Version(stamped string) string {
	if stamped != "" {
		return stamped
	}
	if bi, ok := debug.ReadBuildInfo(); ok && bi.Main.Version != "" {
		return bi.Main.Version
	}
	return "(devel)"
}

// CheckTelemetry holds the OTEL_ settings of the environment to atoom's rules, as a serve does. options names the program and its
// ports; metrics says whether --metrics was given. atoom.id/otel has no call that only judges the settings, so it is started and shut
// down at once: Start opens no connection, and a Shutdown whose time is already over sends nothing. No listener is opened.
func CheckTelemetry(options otel.Options, metrics bool) error {
	options.Stderr, options.Prometheus = slog.DiscardHandler, metrics
	t, err := otel.Start(context.Background(), options)
	if err != nil {
		return err
	}
	over, cancel := context.WithDeadline(context.Background(), time.Unix(0, 0))
	defer cancel()
	t.Shutdown(over)
	return nil
}

// PlanList is a repeatable --plan.
type PlanList []string

// String implements flag.Value.
func (l *PlanList) String() string { return strings.Join(*l, ",") }

// Set implements flag.Value.
func (l *PlanList) Set(s string) error {
	if s == "" {
		return errors.New("a path")
	}
	*l = append(*l, s)
	return nil
}

// Read parses every Plan file. A message names the path and the Plan's own reason, never a value.
func (l PlanList) Read() ([]*quota.Plan, error) {
	var plans []*quota.Plan
	for _, p := range l {
		b, err := os.ReadFile(p) //nolint:gosec // the path is the operator's flag
		if err != nil {
			return nil, fmt.Errorf("--plan: %s cannot be read", p)
		}
		plan, err := quota.ParsePlan(b)
		if err != nil {
			return nil, fmt.Errorf("--plan %s: %w", p, err)
		}
		plans = append(plans, plan)
	}
	return plans, nil
}

// OpenStore is the counter store on the socket of an atoom item-port driver. Check refuses a driver that cannot serve counters or the
// idempotency key; it does not call the store.
func OpenStore(ctx context.Context, path string) (quota.Counter, error) {
	client := storev1alpha1connect.NewItemServiceClient(socket.Client(path), "http://store", call.ClientOptions()...)
	s, err := atoomstore.New(client)
	if err != nil {
		return nil, err
	}
	if err := s.Check(ctx); err != nil {
		return nil, fmt.Errorf("--store-socket: %w", err)
	}
	return s, nil
}
