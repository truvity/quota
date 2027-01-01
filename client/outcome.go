package client

import (
	"context"
	"errors"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protowire"
)

// The reasons of a refusal of the service that the client reads (docs/quota-block.md and record 0011).
const (
	reasonKeys   = "keys"    // unavailable: the service has no token keys
	reasonID     = "id"      // invalid_argument: not a canonical UUIDv7
	reasonIDTime = "id_time" // invalid_argument: the time of the id is out of range
)

// refusalType is the detail of the errors of atoom's services. It is read by hand, so that the client does not depend on atoom.
const refusalType = "atoom.common.v1alpha1.Refusal"

// kind is what an error means for a question.
type kind int

const (
	noAnswer        kind = iota + 1 // unavailable, deadline_exceeded, unknown, or nothing in time
	unauthenticated                 // the token was refused
	fault                           // everything else
)

// classify reads the error of one try; tryCtx is the context of that try. The code alone decides, never the reason. An error that the
// server did not send, after the try's time ran out, is "nothing in time".
func classify(tryCtx context.Context, err error) (kind, connect.Code, string) {
	code, reason := connect.CodeOf(err), refusalReason(err)
	// connect-go makes "canceled" out of a connection that was reset or broke (ECONNRESET, EPIPE), on the client's side too. The
	// caller has not cancelled, which is checked before, and the try's context is only ever ended by its time: so a "canceled" that
	// the server did not send is a connection that gave no answer.
	if code == connect.CodeCanceled && !connect.IsWireError(err) {
		return noAnswer, connect.CodeUnavailable, reason
	}
	switch code {
	case connect.CodeUnavailable, connect.CodeDeadlineExceeded, connect.CodeUnknown:
		return noAnswer, code, reason
	case connect.CodeUnauthenticated:
		return unauthenticated, code, reason
	}
	if !connect.IsWireError(err) && tryCtx.Err() != nil {
		return noAnswer, connect.CodeDeadlineExceeded, reason
	}
	return fault, code, reason
}

// refusalReason is the reason of the error's Refusal detail, or "". A reason is a word of a closed list; anything that does not look
// like one is dropped, so that no value reaches an error or a hook.
func refusalReason(err error) string {
	var cerr *connect.Error
	if !errors.As(err, &cerr) {
		return ""
	}
	for _, d := range cerr.Details() {
		if d.Type() != refusalType {
			continue
		}
		b := d.Bytes()
		for len(b) > 0 {
			num, typ, n := protowire.ConsumeTag(b)
			if n < 0 {
				return ""
			}
			b = b[n:]
			if num == 1 && typ == protowire.BytesType {
				v, n := protowire.ConsumeString(b)
				if n < 0 || !isWord(v) {
					return ""
				}
				return v
			}
			n = protowire.ConsumeFieldValue(num, typ, b)
			if n < 0 {
				return ""
			}
			b = b[n:]
		}
	}
	return ""
}

func isWord(s string) bool {
	if s == "" || len(s) > 32 {
		return false
	}
	for _, r := range s {
		if (r < 'a' || r > 'z') && r != '_' {
			return false
		}
	}
	return true
}
