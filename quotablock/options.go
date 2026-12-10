package quotablock

import (
	"context"
	"errors"

	"github.com/truvity/quota"
)

// Op is what a call asks of the block, as the rules see it.
type Op string

// The operations: one for each RPC of the contract.
const (
	OpAdmit       Op = "admit"
	OpSetLimit    Op = "set_limit"
	OpGetLimit    Op = "get_limit"
	OpDeleteLimit Op = "delete_limit"
	OpUsage       Op = "usage"
)

// Request is what the rules decide on: one call. The block has checked that the scope is set and that every timestamp is valid; the
// product, the meter and the scope id are as the caller sent them, and the Plan's checks follow the rules, so that a caller that may not
// ask learns nothing of the Plans.
type Request struct {
	Op Op
	// Product, Scope and ScopeID name whose counters the call touches.
	Product string
	Scope   quota.Scope
	ScopeID string
	// Meter is the meter of the call; empty for OpUsage, which reads every meter of the scope.
	Meter string
	// Authorization is the caller's opaque proof (a signed grant, say); the block never reads it.
	Authorization []byte
}

// Rules is the host's rules hook (atoom record 0008: the host supplies the rules). It is asked before every call, after the form of
// the request is checked and before the Plan is consulted. A nil return allows the call. An error refuses it: a *connect.Error is
// returned to the caller as it is, and any other error is permission_denied with the reason rule. The caller's identity is the host's
// to find in ctx (a peer from the socket, or what the host's interceptor put there); the block knows none.
//
// The operations split by what they are for. OpAdmit is the product's request path: any caller that may do the action. OpSetLimit and
// OpDeleteLimit are the product's admin path, called when a customer's plan changes. OpGetLimit and OpUsage are reads, for an admin
// panel. A host that runs one product in-process may allow them all (AllowAll); one that serves more callers tells them apart here.
type Rules interface {
	Decide(ctx context.Context, r Request) error
}

// RulesFunc is a function as Rules.
type RulesFunc func(ctx context.Context, r Request) error

// Decide calls f.
func (f RulesFunc) Decide(ctx context.Context, r Request) error { return f(ctx, r) }

// errDenied is the refusal of DenyAll.
var errDenied = errors.New("quotablock: denied")

// DenyAll refuses every call. It is the rules of a host that has not decided who may call, and it is what a test uses to see a block
// refuse; the block has no default, and New refuses Options without Rules.
func DenyAll() Rules {
	return RulesFunc(func(context.Context, Request) error { return errDenied })
}

// AllowAll allows every call. It is for tests, and for a host that has decided who may call by giving the client to one consumer (an
// in-process consumer that is the block's only caller).
func AllowAll() Rules {
	return RulesFunc(func(context.Context, Request) error { return nil })
}
