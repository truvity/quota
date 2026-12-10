# quota

A check before an action, with a ceiling: **admit it or refuse it, once, atomically.** A product asks `Admit` before it does paid or limited work. One atomic add on a counter either admits the action and counts it, or refuses it at the ceiling. The same operation id asked twice counts once, in the period of the id's own time.

quota is a **block** in atoom's sense ([record 0008](https://github.com/truvity/atoom/blob/master/docs/decisions/0008-blocks.md)): a ConnectRPC contract, [`quota.v1alpha1.QuotaService`](proto/quota/v1alpha1/quota.proto), with a kit that tests it, over a Go implementation that calls only the store port. A Go product calls the library directly, as below, or the block in-process; a consumer in another language calls it as a process ([0007](docs/decisions/0007-quota-is-a-block.md), [the contract page](docs/quota-block.md)). It lives here until its second consumer, then moves into atoom.

```go
q, _ := quota.New(counter, []*quota.Plan{plan})

d, err := q.Admit(ctx, quota.AdmitRequest{
    Product: "url-shortener", Scope: quota.ScopeCustomer, ScopeID: customerID,
    Meter: "links.created", Amount: 1, ID: operationID, // a lower-case UUIDv7, made once and kept for every retry
})
if err != nil { /* a malformed request, an id that is not a UUIDv7 or is outside the clock bounds: a bug, not a refusal */ }
if !d.Allowed() { /* answer d.HTTPStatus(): 402 at the ceiling, 503 when the counter store is down */ }

// when a customer's plan changes, and for the admin panel:
_ = q.SetLimit(ctx, quota.SetLimitRequest{Product: "url-shortener", Scope: quota.ScopeCustomer, ScopeID: customerID, Meter: "links.created", Ceiling: 1000})
rows, _ := q.Usage(ctx, quota.UsageRequest{Product: "url-shortener", Scope: quota.ScopeCustomer, ScopeID: customerID}) // each row is Approximate
```

The rules, each decided in a [record](docs/decisions/README.md):

- **Admit consumes on attempt.** One atomic add with a ceiling and the operation id as the idempotency key. No reservation, no commit, no refund ([0002](docs/decisions/0002-admission-consumes-on-attempt.md)).
- **The operation id is a UUIDv7, and it picks the period.** The counter's period is the one of the id's time, so a retry just after midnight UTC counts once. An id that is not a canonical lower-case UUIDv7, or whose time is more than 2 minutes ahead of the clock or more than 1 hour (`IDMaxAge`) behind it, is a request error. A retry inside that hour replays the original decision, with the total of the first answer, while its key is among the counter's last N keys (atoom's default: 16 on DynamoDB, 128 in memory; quota does not raise it). On a busy counter a retry later than the last N requests on it may count twice, which is accepted because counters are approximate ([0002](docs/decisions/0002-admission-consumes-on-attempt.md), [0004](docs/decisions/0004-counter-keys-and-store.md)).
- **A refusal is never metered, and maps to HTTP 402.** The counter does not move for a refused attempt.
- **A Plan declares the limits.** A signed document per product: lines of meter, period (calendar month or day, UTC), default ceiling, scope (customer or organization) and fail mode. No price ([0003](docs/decisions/0003-the-plan-document.md)).
- **A customer's own limit is stored beside its counters.** The product pushes it with `SetLimit` when a customer's plan changes (its own plan data stays the truth), reads it with `GetLimit` and drops it with `DeleteLimit`. `Admit` uses the stored limit if there is one, else the Plan's default; a default of 0 means no access without a limit ([0006](docs/decisions/0006-a-customers-limit-is-stored-beside-its-counters.md)).
- **`Usage` is the read for an admin panel.** For one customer it returns each meter's period, used, ceiling, where the ceiling came from and when it resets, as live counters marked approximate. Point reads only: no scan, no query. A bill is built from audit's usage log, never from this.
- **The fail mode is declared per meter, with no default.** When the counter store does not answer, `open` allows the action with a flagged result, and `closed` refuses it as *unavailable*, never as *exhausted*.
- **The counters and the limits are DynamoDB items, one table per project**, through atoom's store port, by the adapter in package `atoomstore`, which sends no transaction with a condition; `Memory` and an in-process store serve tests. The product's role over the table is GetItem, UpdateItem, PutItem and DeleteItem ([0004](docs/decisions/0004-counter-keys-and-store.md)).
- **quota is a block.** The Go core is the implementation; package `quotablock` serves `QuotaService` over it, asks the host's rules before every call and refuses with atoom's `Refusal` detail; package `conformance` is the kit ([0007](docs/decisions/0007-quota-is-a-block.md)).
- **A JVM product uses a sidecar over a local socket.** Described, not built; whether it is the Go block behind a thin main or the Rust twin of 0005 is open ([0005](docs/decisions/0005-polyglot-sidecar.md), [0007](docs/decisions/0007-quota-is-a-block.md)).

## What quota is not

- **Not billing.** It holds no price, plan name, balance or invoice, and it is not the truth of an invoice. [audit](https://github.com/truvity/audit) records what was used; a product builds its bills from that record.
- **Not a rate limiter.** A counter counts units in a calendar period. A request rate per second is another problem.
- **Not a shared service.** It is a library, or a block, in each product's process or pod, on a store that product's project owns. There is no central quota server.

## Status

Step 1 of [the plan](docs/plan.md) and the block ([0007](docs/decisions/0007-quota-is-a-block.md)) are built here and not released: the Go package `github.com/truvity/quota` with `Admit`, the Plan loader, the period arithmetic, the counter interface and an in-memory counter, the adapter to atoom's store port (package `atoomstore`, pinned to atoom v0.16.0), customer limits (`SetLimit`, `GetLimit`, `DeleteLimit`) and `Usage`, with tests that prove exactly-ceiling admission and idempotent repeats under concurrency, and a contract (`countertest`) that `Memory` and the adapter both pass; the block's contract (`proto/`, generated code in `gen/`), the handler and the rules hook (`quotablock`), and the kit (`conformance`), run over `Memory` and over the adapter. Plan signature verification is a TODO with atoom's `signed` package. Nothing else is built.

## Read next

- [The plan](docs/plan.md): the steps in order.
- [The quota block](docs/quota-block.md): the contract, the rules hook, the refusals and the kit.
- [Decision records](docs/decisions/README.md): 0001 to 0007.
- [AGENTS.md](AGENTS.md): the working rules of this repository.
- [CHANGELOG.md](CHANGELOG.md).

## The store

```go
client := storev1alpha1connect.NewItemServiceClient(httpClient, storeURL, call.ClientOptions()...) // atoom's store port, any driver
counter, _ := atoomstore.New(client)
if err := counter.Check(ctx); err != nil { /* the driver cannot serve counters or the idempotency key */ }
q, _ := quota.New(counter, []*quota.Plan{plan})
```

`atoomstore` needs atoom v0.16.0 or later (`github.com/truvity/atoom/store`). It sends no `Transact` with a condition and none with more than one write, because atoom's DynamoDB driver would turn a condition on an unwritten key into a `ConditionCheck`, and the product's role over its table (GetItem, UpdateItem, PutItem, DeleteItem) does not hold `dynamodb:ConditionCheckItem` ([0004](docs/decisions/0004-counter-keys-and-store.md)). A test fails if any request carries one.

## The block

```go
b, _ := quotablock.New(quotablock.Options{Counter: counter, Plans: []*quota.Plan{plan}, Rules: myRules}) // no default rules: AllowAll() for a test
client, stop := b.InProcess() // the generated QuotaServiceClient over an in-memory transport; b.Handler() mounts it on a socket
defer stop()
res, _ := client.Admit(ctx, connect.NewRequest(&quotav1alpha1.AdmitRequest{
    Product: "url-shortener", Scope: quotav1alpha1.Scope_SCOPE_CUSTOMER, ScopeId: customerID, Meter: "links.created", Amount: 1, Id: operationID,
}))
// res.Msg.Outcome is ADMITTED, EXHAUSTED (res.Msg.HttpStatus 402) or UNAVAILABLE (503); a refused call is a Connect error with atoom's Refusal detail
```

`conformance.Run` is the kit: it holds any host of the contract to the rules, with `conformance.Plans()` and `conformance.Rules()`. See [the contract page](docs/quota-block.md).

## Develop

Run the recipes inside the devbox shell (`devbox shell`, or `devbox run -- just <recipe>`).

```sh
just build   # go build and go vet
just test    # go test -race
just lint    # gofmt and golangci-lint
just generate # buf generate: gen/ from proto/
just check   # all of them, the generated code, and govulncheck
```

## Neighbours

| Repository | Relation |
|---|---|
| [atoom](https://github.com/truvity/atoom) | Quota is built on atoom's store port: the counter is the port's `Add`, served by the `atoomstore` package (atoom v0.16.0). The Plan is an atoom signed document. |
| [audit](https://github.com/truvity/audit) | A sibling. audit records what was used and never blocks; quota decides before the action and records nothing. The operation id is the same in both. |
| [sluis](https://github.com/truvity/sluis) | The identity product. It may use quota for the limits of its own operations. |
| [url-shortener](https://github.com/truvity/url-shortener) | The first product to use it ([the plan](docs/plan.md), step 2). |

## Ownership

The usage and quota track owns this repository, as it owns [audit](https://github.com/truvity/audit). Like audit, it names no team in the repository: the maintainer decides ([AGENTS.md](AGENTS.md)).

## Licence

MIT. See [LICENSE](LICENSE).
