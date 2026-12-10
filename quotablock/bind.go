package quotablock

import (
	"context"
	"slices"
)

// BindProducts binds each caller of a host to the products it may ask about (docs/decisions/0007: a host with more than one caller binds
// caller to product in its rules). It returns Rules that deny a call unless the caller is known and the call's product is one of the
// products bound to it, and that defer every call it lets through to next, which decides what the caller may do with the product
// (AllowAll when the binding is the whole rule; a rule that tells OpAdmit from OpSetLimit when it is not).
//
// who finds the caller's identity in ctx: the peer of the socket, or what the host's interceptor put there. It returns false when
// there is none. bound maps a caller to its products; it is copied, so a later change of the map changes nothing. A call is denied, and
// next is not asked, when who finds no caller, when the caller has no entry, or when the product is not among its products, including
// an empty or unknown product. A denial is the same plain refusal in every case, so that the reason rule reaches the caller with
// nothing of why: not whether the caller is unknown, not whether the product exists, not which products the caller has. The rules run
// before the Plan is consulted, so a caller learns nothing of the Plans by asking for a product that is not its own.
//
// A nil who or a nil next denies every call: a rule that was not given its parts must fail closed.
func BindProducts(who func(ctx context.Context) (caller string, ok bool), bound map[string][]string, next Rules) Rules {
	if who == nil || next == nil {
		return DenyAll()
	}
	table := make(map[string][]string, len(bound))
	for caller, products := range bound {
		table[caller] = slices.Clone(products)
	}
	return RulesFunc(func(ctx context.Context, r Request) error {
		caller, ok := who(ctx)
		if !ok {
			return errDenied
		}
		products, ok := table[caller]
		if !ok || r.Product == "" || !slices.Contains(products, r.Product) {
			return errDenied
		}
		return next.Decide(ctx, r)
	})
}
