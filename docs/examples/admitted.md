# A customer under the limit

A shop asks quota before it makes an export for a customer. Under the limit, the answer is yes.

The shop gives `customer-a` a limit of 3 exports, and asks for one.

```go
if _, err := quota.SetLimit(ctx, exportLimit("customer-a", 3)); err != nil {
	return err
}
d, err := quota.Admit(ctx, export("customer-a", newOperationID()))
if err != nil {
	return err
}
show(out, d)
```

It prints:

```text
work=true reason=admitted limit=3 used=1 left=2
```

`work=true` means: make the export. One is used, and two are left in this month.

## What the three examples share

The variable `quota` is the thin client, and `newOperationID` makes a new UUIDv7. The shop's Plan gives each customer 100 `exports` a month.

Setting a limit needs a caller with the right `limits`, and asking needs the right `spend`. The test's caller has both, so one client does both. In your installation these are two programs, as on [the install page](../guides/install.md#3-write-valuesyaml).

```go
// export is the question "may this customer make one more export?". The id names the piece of work: a UUIDv7, made once and kept
// for every retry.
func export(customerID, operationID string) *quotav1alpha1.AdmitRequest {
	return &quotav1alpha1.AdmitRequest{
		Product: "example-shop",
		Scope:   quotav1alpha1.Scope_SCOPE_CUSTOMER,
		ScopeId: customerID,
		Meter:   "exports",
		Amount:  1,
		Id:      operationID,
	}
}

// show prints what Admit returned. A refusal carries no count, so used and left are printed for a yes only.
func show(out *bytes.Buffer, d client.Decision) {
	fmt.Fprintf(out, "work=%t reason=%s limit=%d", d.Work, d.Reason, d.Answer.GetCeiling())
	if d.Work {
		fmt.Fprintf(out, " used=%d left=%d", d.Answer.GetTotal(), d.Answer.GetRemaining())
	}
	if d.Answer.GetReplayed() {
		fmt.Fprint(out, " replayed=true")
	}
	fmt.Fprintln(out)
}
```

Giving one customer a limit of their own ([how to set a limit](../guides/set-a-limit.md)):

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

The code and the output come from [one test](../../postgrescontract/service/site_examples_test.go), which runs the real service in two copies, its two store drivers and a real PostgreSQL. The test does not run in a Kubernetes cluster.

Next: [the limit is reached](limit-reached.md).
