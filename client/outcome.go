package client

import (
	"context"
	"errors"
	"net/http"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protowire"
)

// The reasons of a refusal of the service that the client reads (docs/quota-block.md and record 0011).
const (
	reasonKeys   = "keys"    // unavailable: the service has no token keys
	reasonID     = "id"      // invalid_argument: not a canonical UUIDv7
	reasonIDTime = "id_time" // invalid_argument: the time of the id is out of range

	// unavailable: the listener did not look at this call, because it was ending the connection. A later atoom may send it; the one
	// of today sends no reason (peers.go).
	reasonNotExamined = "not_examined"
)

// refusalType is the detail of the errors of atoom's services. It is read by hand, so that the client does not depend on atoom.
const refusalType = "atoom.common.v1alpha1.Refusal"

// kind is what an error means for a question.
type kind int

const (
	noAnswer        kind = iota + 1 // nothing in time, a broken connection, or the server's unavailable or deadline_exceeded
	unauthenticated                 // the token was refused
	notExamined                     // the listener did not look at the call
	bare                            // unavailable without a reason: not examined, unless the connection was accepted
	fault                           // everything else
)

// classify reads the failure of one try; tryCtx is the context of that try, and o what its request met. What arrived decides, and
// then the code that the server wrote: never the reason, and never the text of an error. The code that it returns is for the log.
func classify(tryCtx context.Context, err error, o *observed) (kind, connect.Code, string) {
	reason := refusalReason(err)
	nothing := connect.CodeUnavailable
	if tryCtx.Err() != nil {
		nothing = connect.CodeDeadlineExceeded
	}
	switch {
	case !o.sent && tryCtx.Err() == nil:
		// The request could not be made, such as a string that is not UTF-8: a wait does not mend it.
		return fault, connect.CodeOf(err), reason
	case !o.answered || o.status == http.StatusOK && (o.broken || !o.whole && tryCtx.Err() != nil):
		// Nothing in time, or a connection that failed or broke, whatever the library calls it.
		return noAnswer, nothing, reason
	}
	if code, ok := o.sentCode(); ok {
		switch code {
		case connect.CodeUnavailable:
			switch reason {
			case reasonNotExamined:
				return notExamined, code, reason
			case "":
				return bare, code, reason
			}
			return noAnswer, code, reason
		case connect.CodeDeadlineExceeded:
			return noAnswer, code, reason
		case connect.CodeUnauthenticated:
			return unauthenticated, code, reason
		}
		return fault, code, reason
	}
	// In this contract 503 is only unavailable and 504 only deadline_exceeded, and TLS ends in the service, so a head of one whose
	// body did not arrive whole, by the try's limit or by a broken connection, is the service's own "no answer" cut off.
	if o.broken {
		switch o.status {
		case http.StatusServiceUnavailable:
			return noAnswer, connect.CodeUnavailable, ""
		case http.StatusGatewayTimeout:
			return noAnswer, connect.CodeDeadlineExceeded, ""
		}
	}
	// Not an answer of the contract, whatever the status, a whole 502, 503 or 504 too: no gateway answers for the service. A
	// library may report such a status as unavailable; the body decides.
	return fault, connect.CodeOf(err), reason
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
