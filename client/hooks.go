package client

import (
	"context"
	"time"

	"connectrpc.com/connect"
)

// Hooks tell the product what happened, for its log and counters. A hook may be nil. It runs on the goroutine of the call, on many
// at once, and should not block. Nothing it is given holds a token, a customer id or an operation id.
type Hooks struct {
	// Decided is called for every decision of Admit, with its reason: count them by reason, so that an installation can also alert on
	// the share of "no answer". A question that the caller's context ended has the reason [ReasonCancelled], and the hook gets that
	// context without its end. It is not called for [ErrNoRule] only.
	Decided func(context.Context, Event)
	// Called is called for every other call, when it ends.
	Called func(context.Context, CallEvent)
}

// Event is one decision.
type Event struct {
	Meter        string
	Work         bool
	Reason       Reason
	Alert        bool
	Code         connect.Code // 0 when the service answered
	ServerReason string
	Tries        int
	Elapsed      time.Duration
}

// CallEvent is one plain call.
type CallEvent struct {
	Call         string       // "SetLimit", "GetLimit", "DeleteLimit" or "Usage"
	Code         connect.Code // 0 when it succeeded
	ServerReason string
	Elapsed      time.Duration
}
