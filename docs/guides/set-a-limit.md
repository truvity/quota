# Set a customer's limit

Every customer has the default limit of the Plan. A program with the right to do so gives one customer a bigger or smaller one.

## Set it

The call is `SetLimit`, and it needs the right `limits`. The right `spend` cannot do it, so the program that serves customers cannot raise their limits.

In the code below, `quota` is a client in the program that has the right, `shop-billing` in the [values of the install page](install.md#3-write-valuesyaml). Make it there as on [Connect a product](connect.md): the same volume and the same `client.New`, in a pod with the ServiceAccount `shop-billing`. `NoAnswer` must have at least one rule, such as `{"exports": client.Refuse}`; `SetLimit` does not use it.

```go
// exportLimit gives one customer a limit of its own, in place of the Plan's 100 a month.
func exportLimit(customerID string, ceiling int64) *quotav1alpha1.SetLimitRequest {
	return &quotav1alpha1.SetLimitRequest{
		Product: "example-shop",
		Scope:   quotav1alpha1.Scope_SCOPE_CUSTOMER,
		ScopeId: customerID,
		Meter:   "exports",
		Ceiling: ceiling,
	}
}
```

```go
if _, err := quota.SetLimit(ctx, exportLimit("customer-a", 3)); err != nil {
	return err
}
```

- **A limit of 0** admits nothing. That is how you block a customer.
- **`SetLimit` replaces the stored limit whole,** and the last write wins. Let one program write limits, one write at a time for each customer and meter.
- **A write that got no answer** may or may not have happened. Before you send it again, read what the customer has bought now, and send that. A late repeat of an old value could otherwise bring it back.
- **`valid_from`** (optional) sets the time from which the limit counts. Before it, the default applies.
- **The Go client** does not repeat these calls. Give them a deadline; without one they have 2 seconds.

A new limit counts for the next question. With the cache of limits on (it is off by default), a copy can use the old one until the cache entry expires.

## A limit below what is used

A limit lowered below the present count stays exceeded until the period ends: the next questions are refused, and what was counted stays. `Usage` then shows more used than the limit.

## Remove it, read it

- `DeleteLimit` removes the customer's own limit. The default of the Plan applies again.
- `GetLimit` returns the stored limit, also one that does not count yet.
- `Usage` returns, for one customer, each meter's used count, limit, where the limit came from and when the period ends. It is for a page or an admin tool. It is approximate: a bill belongs to [audit](https://truvity.github.io/audit/)'s log, not to quota.

## Keep them safe

The service keeps the limits in a table of its own. Counters may be lost and start again; limits are business data, so [back them up](back-up.md).

quota does not record who changed a limit. The program that changes it does that.

**Next:** [operate quota-service](operate.md).
