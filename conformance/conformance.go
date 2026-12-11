// Package conformance is the kit of the quota block (docs/quota-block.md, "The kit"): the cases that the block, and any other
// implementation of QuotaService, must pass, run through a client of the contract.
//
// The kit declares its own Plan (Plans) and its own rules (Rules), and the block under test is started with them: a host that runs the
// kit gives them to quotablock.New. Every case writes under scope ids of its own run, so the kit can run again against the same store.
// The cases that take the store down need Target.Outage; without it they are reported as skipped, and a skip is not a pass.
//
// The repository's own tests run the kit through the block's Connect handler in-process, over quota.Memory and quota.MemoryLimits and over atoomstore's fake
// of the store port.
package conformance

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync/atomic"
	"time"

	"github.com/truvity/quota"
	"github.com/truvity/quota/gen/quota/v1alpha1/quotav1alpha1connect"
	"github.com/truvity/quota/quotablock"
)

// Client is a client of the block under test.
type Client = quotav1alpha1connect.QuotaServiceClient

// The product and the meters of the kit's Plan.
const (
	// Product is the one product of the kit's Plan.
	Product = "kit"
	// MeterClosed: ceiling 5 a month by customer, fail closed.
	MeterClosed = "kit.closed"
	// MeterOpen: ceiling 5 a month by customer, fail open.
	MeterOpen = "kit.open"
	// MeterOrg: ceiling 3 a day by organization, fail closed.
	MeterOrg = "kit.org"
	// MeterZero: ceiling 0 a month by customer, fail closed: it admits nothing until a customer's limit is set.
	MeterZero = "kit.zero"
)

// The ceilings of the kit's Plan.
const (
	CeilingClosed = 5
	CeilingOpen   = 5
	CeilingOrg    = 3
)

// The scope ids the kit's rules treat apart, by prefix.
const (
	// RefusedPrefix starts a scope id whose every call the kit's rules refuse.
	RefusedPrefix = "kit-refused-"
	// ReadOnlyPrefix starts a scope id for which the kit's rules allow Admit, GetLimit and Usage and refuse SetLimit and DeleteLimit:
	// the split of the product's request path from its admin path.
	ReadOnlyPrefix = "kit-readonly-"
	// NeedAuthPrefix starts a scope id for which the kit's rules allow a call only if its authorization is Token.
	NeedAuthPrefix = "kit-needauth-"
	// Token is the authorization the kit's rules want for a scope id that starts with NeedAuthPrefix.
	Token = "kit-token"
)

// Plans is the kit's declaration, which the block under test must serve: one product with four lines.
func Plans() []*quota.Plan {
	return []*quota.Plan{{Product: Product, Lines: []quota.Line{
		{Meter: MeterClosed, Period: quota.PeriodMonth, Ceiling: CeilingClosed, Scope: quota.ScopeCustomer, Fail: quota.FailClosed},
		{Meter: MeterOpen, Period: quota.PeriodMonth, Ceiling: CeilingOpen, Scope: quota.ScopeCustomer, Fail: quota.FailOpen},
		{Meter: MeterOrg, Period: quota.PeriodDay, Ceiling: CeilingOrg, Scope: quota.ScopeOrganization, Fail: quota.FailClosed},
		{Meter: MeterZero, Period: quota.PeriodMonth, Ceiling: 0, Scope: quota.ScopeCustomer, Fail: quota.FailClosed},
	}}}
}

// errRefused is the refusal of the kit's rules.
var errRefused = errors.New("conformance: the kit's rules refuse this call")

// Rules are the kit's rules: every call is allowed, except for a scope id that starts with RefusedPrefix (every call refused),
// ReadOnlyPrefix (SetLimit and DeleteLimit refused) or NeedAuthPrefix (refused unless the authorization is Token).
func Rules() quotablock.Rules {
	return quotablock.RulesFunc(func(_ context.Context, r quotablock.Request) error {
		switch {
		case strings.HasPrefix(r.ScopeID, RefusedPrefix):
			return errRefused
		case strings.HasPrefix(r.ScopeID, ReadOnlyPrefix) && (r.Op == quotablock.OpSetLimit || r.Op == quotablock.OpDeleteLimit):
			return errRefused
		case strings.HasPrefix(r.ScopeID, NeedAuthPrefix) && string(r.Authorization) != Token:
			return errRefused
		}
		return nil
	})
}

// ErrDown is what an Outage answers while it is down.
var ErrDown = errors.New("conformance: the store is down")

// Outage wraps a quota.Counter so that a host can take its stores down for the kit's outage cases: while it is down, every call of the
// Counter, and of the Limits that Limits makes, fails with ErrDown, which is a store that does not answer. The customers' limits are a
// store of their own (docs/decisions/0006), so a host that runs the kit over a Counter and a Limits wraps both with one Outage:
//
//	out := conformance.NewOutage(counter)
//	b, err := quotablock.New(quotablock.Options{Counter: out, Limits: out.Limits(limits), Plans: conformance.Plans(), Rules: conformance.Rules()})
type Outage struct {
	quota.Counter
	down atomic.Bool
}

// NewOutage returns an Outage over c, up.
func NewOutage(c quota.Counter) *Outage { return &Outage{Counter: c} }

// Set takes the stores down (true) or brings them back (false).
func (o *Outage) Set(down bool) { o.down.Store(down) }

// Add implements quota.Counter.
func (o *Outage) Add(ctx context.Context, key string, delta, ceiling int64, expiresAt time.Time, idemKey string) (quota.AddResult, error) {
	if o.down.Load() {
		return quota.AddResult{}, ErrDown
	}
	return o.Counter.Add(ctx, key, delta, ceiling, expiresAt, idemKey)
}

// Get implements quota.Counter.
func (o *Outage) Get(ctx context.Context, key string) (int64, bool, error) {
	if o.down.Load() {
		return 0, false, ErrDown
	}
	return o.Counter.Get(ctx, key)
}

// Limits wraps l so that it goes down and comes back with this Outage.
func (o *Outage) Limits(l quota.Limits) quota.Limits { return outageLimits{o: o, l: l} }

type outageLimits struct {
	o *Outage
	l quota.Limits
}

func (x outageLimits) GetLimit(ctx context.Context, r quota.LimitRequest) (quota.Limit, bool, error) {
	if x.o.down.Load() {
		return quota.Limit{}, false, ErrDown
	}
	return x.l.GetLimit(ctx, r)
}

func (x outageLimits) PutLimit(ctx context.Context, r quota.LimitRequest, l quota.Limit) error {
	if x.o.down.Load() {
		return ErrDown
	}
	return x.l.PutLimit(ctx, r, l)
}

func (x outageLimits) DeleteLimit(ctx context.Context, r quota.LimitRequest) error {
	if x.o.down.Load() {
		return ErrDown
	}
	return x.l.DeleteLimit(ctx, r)
}

// Target is the block under test.
type Target struct {
	// Client reaches the block.
	Client Client
	// Outage takes the block's store down (true) and brings it back (false), so that the cases of the fail modes can run. A kit that
	// reaches a block it does not host leaves it nil, and those cases are skipped.
	Outage func(down bool)
}

// Case is one case of the kit.
type Case struct {
	Name string
	// NeedsOutage says that the case takes the store down.
	NeedsOutage bool
	Run         func(ctx context.Context, k *Kit) error
}

// Kit is one run: the target and the identity of the run.
type Kit struct {
	Target
	run string
}

// ScopeID is a scope id of this run for a case, so that a second run against the same store starts clean.
func (k *Kit) ScopeID(name string) string { return "kit-" + k.run + "-" + name }

// scopeIDWith is a scope id of this run that starts with prefix, which the kit's rules treat apart.
func (k *Kit) scopeIDWith(prefix, name string) string { return prefix + k.run + "-" + name }

// Result is the outcome of a run.
type Result struct {
	Cases, OK, Skipped, Failed int
}

// Run runs every case against the block behind target, prints one line for each and a summary to out, and fails when a case failed or
// none ran. A case that needs an outage and has none is skipped, and the summary says so.
func Run(ctx context.Context, target Target, out io.Writer) (Result, error) {
	return RunCases(ctx, target, Cases(), out)
}

// RunCases runs the given cases.
func RunCases(ctx context.Context, target Target, cases []Case, out io.Writer) (Result, error) {
	res := Result{Cases: len(cases)}
	if len(cases) == 0 {
		return res, errors.New("conformance: no case ran")
	}
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	k := &Kit{Target: target, run: hex.EncodeToString(b)}
	for _, c := range cases {
		if c.NeedsOutage && target.Outage == nil {
			res.Skipped++
			_, _ = fmt.Fprintf(out, "skip %s: the target has no Outage\n", c.Name)
			continue
		}
		cctx, cancel := context.WithTimeout(ctx, 60*time.Second)
		err := c.Run(cctx, k)
		cancel()
		if c.NeedsOutage {
			target.Outage(false) // a case that failed must not leave the store down for the next
		}
		if err != nil {
			res.Failed++
			_, _ = fmt.Fprintf(out, "FAIL %s: %v\n", c.Name, err)
			continue
		}
		res.OK++
		_, _ = fmt.Fprintf(out, "ok   %s\n", c.Name)
	}
	_, _ = fmt.Fprintf(out, "%d cases, %d ok, %d skipped, %d failed\n", res.Cases, res.OK, res.Skipped, res.Failed)
	if res.Failed > 0 {
		return res, fmt.Errorf("conformance: %d of %d cases failed", res.Failed, res.Cases)
	}
	return res, nil
}

// newID makes a canonical lower-case UUIDv7 with the time t.
func newID(t time.Time) string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	var ms [8]byte
	binary.BigEndian.PutUint64(ms[:], uint64(t.UnixMilli()))
	copy(b[:6], ms[2:])
	b[6] = 0x70 | b[6]&0x0f
	b[8] = 0x80 | b[8]&0x3f
	h := hex.EncodeToString(b[:])
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32]
}
