// Package host is what the programs that serve the quota block share: reading the --plan files, and opening the counter store on the
// socket of an atoom item-port driver. cmd/quota-sidecar (package internal/sidecar) and cmd/quota-service (package internal/service)
// use it.
package host

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"atoom.id/common/call"
	"atoom.id/socket"
	"atoom.id/store/gen/atoom/store/v1alpha1/storev1alpha1connect"

	"github.com/truvity/quota"
	"github.com/truvity/quota/atoomstore"
)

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
