package quota

import (
	"errors"
	"fmt"
)

// The reasons of an InvalidError: a closed list, the words of the Refusal detail that the Connect contract carries (docs/quota-block.md,
// "Refusals"). A reason names the rule the request broke, never a value.
const (
	ReasonProduct = "product"  // no Plan for the product
	ReasonMeter   = "meter"    // the product's Plan has no line for the meter
	ReasonScope   = "scope"    // the scope is not the line's, or not customer or organization
	ReasonScopeID = "scope_id" // the scope id is empty, too long, has a character that an id may not have, or is an address or a pseudonym
	ReasonAmount  = "amount"   // an amount below 1 or above MaxCeiling
	ReasonID      = "id"       // an operation id that is not a canonical lower-case UUIDv7, or nothing to make one from (OperationIDFor)
	ReasonIDTime  = "id_time"  // an operation id whose time is too far ahead of the clock (IDSkew) or behind it (IDMaxAge)
	ReasonCeiling = "ceiling"  // a ceiling below 0 or above MaxCeiling
	ReasonKey     = "key"      // the counter's or the limit's store key would be longer than the store port takes
)

// InvalidError is a request that cannot be decided: a fault of the caller, never a store failure. It is an ErrInvalid (errors.Is), and
// it carries the reason and the field that the Connect contract turns into its Refusal detail. The message may name values, for a log;
// the reason and the field never do.
type InvalidError struct {
	// Reason is one of the Reason constants.
	Reason string
	// Field is the path of the request field at fault ("scope_id", "amount"), or "" when no one field is.
	Field string
	msg   string
}

// Error implements error. The text begins as ErrInvalid does.
func (e *InvalidError) Error() string { return ErrInvalid.Error() + ": " + e.msg }

// Is makes an InvalidError an ErrInvalid.
func (e *InvalidError) Is(target error) bool { return target == ErrInvalid }

// invalid makes an InvalidError.
func invalid(reason, field, format string, a ...any) error {
	return &InvalidError{Reason: reason, Field: field, msg: fmt.Sprintf(format, a...)}
}

// InvalidReason returns the reason and the field of the InvalidError in err's chain, and false when there is none. An ErrInvalid that
// is not an InvalidError (a Counter's contract break, which a request that Admit has accepted cannot cause) has no reason.
func InvalidReason(err error) (reason, field string, ok bool) {
	var ie *InvalidError
	if errors.As(err, &ie) {
		return ie.Reason, ie.Field, true
	}
	return "", "", false
}
