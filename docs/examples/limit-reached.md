# The limit is reached

A customer uses up the limit. The next question is answered no, and nothing more is counted.

`customer-b` has a limit of 3 exports. The shop asks four times, each time for a new export.

```go
if _, err := quota.SetLimit(ctx, exportLimit("customer-b", 3)); err != nil {
	return err
}
for range 4 {
	d, err := quota.Admit(ctx, export("customer-b", newOperationID()))
	if err != nil {
		return err
	}
	show(out, d)
}
```

It prints:

```text
work=true reason=admitted limit=3 used=1 left=2
work=true reason=admitted limit=3 used=2 left=1
work=true reason=admitted limit=3 used=3 left=0
work=false reason=exhausted limit=3
```

The fourth answer is `work=false` with the reason `exhausted`: do not make the export. A refusal counts nothing.

The answer also holds the time at which the count starts again (`d.Answer.GetResetsAt()`). It is not printed here, because it is another one each month.

The variable `quota` is the thin client, `newOperationID` makes a new UUIDv7, and `export` and `show` are [shared by the three examples](admitted.md#what-the-three-examples-share). The shop's Plan gives each customer 100 `exports` a month.

The code and the output come from [one test](../../postgrescontract/service/site_examples_test.go), which runs the real service in two copies, its two store drivers and a real PostgreSQL. The test does not run in a Kubernetes cluster.

Next: [the same id twice](same-id-twice.md).
