# The same id twice

A retry sends the same id again. It gets a yes again, and it is counted once.

`customer-c` has a limit of 3 exports. The shop asks for one export, asks again with the same id, and then asks for another export.

```go
if _, err := quota.SetLimit(ctx, exportLimit("customer-c", 3)); err != nil {
	return err
}
first := newOperationID()
// The export, its retry with the same id, and then another export.
for _, id := range []string{first, first, newOperationID()} {
	d, err := quota.Admit(ctx, export("customer-c", id))
	if err != nil {
		return err
	}
	show(out, d)
}
```

It prints:

```text
work=true reason=admitted limit=3 used=1 left=2
work=true reason=admitted limit=3 used=1 left=2 replayed=true
work=true reason=admitted limit=3 used=2 left=1
```

The second answer is `replayed=true`: the count stayed at 1. The third question has a new id, so it is counted.

This holds for up to an hour, and only while the database still remembers the id: with PostgreSQL, the last 128 of one customer's count. One id stands for one piece of work ([how to make it](../guides/connect.md#one-id-for-one-piece-of-work)).

The variable `quota` is the thin client, `newOperationID` makes a new UUIDv7, and `export` and `show` are [shared by the three examples](admitted.md#what-the-three-examples-share). The shop's Plan gives each customer 100 `exports` a month.

The code and the output come from [one test](../../postgrescontract/service/site_examples_test.go), which runs the real service in two copies, its two store drivers and a real PostgreSQL. The test does not run in a Kubernetes cluster.

Next: [install quota-service](../guides/install.md).
