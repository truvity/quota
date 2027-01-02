# quota

A check before an action, with a ceiling: **admit it or refuse it, once, atomically.** A product asks `Admit` before it does paid or limited work. One atomic add on a counter either admits the action and counts it, or refuses it at the ceiling. The same operation id asked twice counts once, in the period of the id's own time.

quota is a **block** in atoom's sense ([record 0008](https://github.com/truvity/atoom/blob/master/docs/decisions/0008-blocks.md)): a ConnectRPC contract, [`quota.v1alpha1.QuotaService`](proto/quota/v1alpha1/quota.proto), with a kit that tests it, over a Go implementation that calls only the store port. A Go host calls the block in-process through its generated client (`(*quotablock.Block).InProcess()`, below); a consumer in another language calls the same Go block as a process, behind a Go sidecar ([0007](docs/decisions/0007-quota-is-a-block.md), [the contract page](docs/quota-block.md)). quota stays its own project on atoom's store ([0009](docs/decisions/0009-quota-stays-its-own-project.md)).

**The normal way is a `quota-service` for each product, asked over the network, released in v0.8.0** ([0011](docs/decisions/0011-quota-service.md)): the service, its [chart](charts/quota-service/README.md) and a [thin client](client/README.md) in Go. It has not run in a cluster yet. The library and the sidecar, which this page describes below, are older ways, supported until the last user has moved; no new program starts with them. A program without a network service will run the same server inside itself, which is planned.

New to quota? Start with [With quota-service](docs/integrating.md#with-quota-service). [The architecture in pictures](docs/architecture.md) shows each use case.

## Terms

- **Operation id.** The UUIDv7 a product makes once, at the start of an operation, and passes to `Admit` on every retry. It is the idempotency key, and its time picks the period. When a client chooses it, the product first binds it to the content of the work with `quota.OperationIDFor`, so that one id counts for one piece of work ([the guide](docs/integrating.md#one-id-counts-for-one-piece-of-work)).
- **Plan** (capital P) is the JSON document, one per product, that declares meters, periods, default ceilings, scopes and fail modes. **plan** (lower case) is a customer's tariff, which quota never holds.
- **Block** is quota's service, `quota.v1alpha1.QuotaService`, with a kit that tests it. A Go host runs it in-process.
- **Sidecar** is the program `quota-sidecar`, a Go process that serves the block to a host not written in Go, on a local socket ([0008](docs/decisions/0008-the-sidecars-deployment-shape.md)).

## Usage

This is the library, an older way; a new program [asks `quota-service`](docs/integrating.md#with-quota-service). **With the library, call quota through the block's in-process client.** That is the way to call it ([0007](docs/decisions/0007-quota-is-a-block.md)): the generated `QuotaServiceClient` over an in-memory transport, `Block.InProcess()`.

```go
// Limits and Rules have no default. In a test: quota.NewMemoryLimits() and quotablock.AllowAll().
b, err := quotablock.New(quotablock.Options{Counter: counter, Limits: limits, Plans: []*quota.Plan{plan}, Rules: myRules})
if err != nil { /* the options or the Plan are wrong */ }
client, stop := b.InProcess()
defer stop()

res, err := client.Admit(ctx, connect.NewRequest(&quotav1alpha1.AdmitRequest{
    Product: "url-shortener", Scope: quotav1alpha1.Scope_SCOPE_CUSTOMER, ScopeId: customerID,
    Meter: "links.created", Amount: 1, Id: operationID, // a lower-case UUIDv7, made once and kept for every retry
}))
if err != nil { /* a refused call (a Connect error with atoom's Refusal detail): a malformed request, an id outside the clock bounds, or the host's rules: a bug or a denial */ }
switch res.Msg.Outcome { /* ADMITTED; EXHAUSTED: answer res.Msg.HttpStatus (402); UNAVAILABLE: 503 when the counter store is down */ }

// when a customer's plan changes, and for the admin panel:
_, _ = client.SetLimit(ctx, connect.NewRequest(&quotav1alpha1.SetLimitRequest{Product: "url-shortener", Scope: quotav1alpha1.Scope_SCOPE_CUSTOMER, ScopeId: customerID, Meter: "links.created", Ceiling: 1000}))
usage, err := client.Usage(ctx, connect.NewRequest(&quotav1alpha1.UsageRequest{Product: "url-shortener", Scope: quotav1alpha1.Scope_SCOPE_CUSTOMER, ScopeId: customerID}))
if err == nil {
    for _, row := range usage.Msg.Meters { /* each row is approximate */ _ = row }
}
```

The core Go API (`quota.New`, `Quota.Admit` and the rest) is public and stays so ([0009](docs/decisions/0009-quota-stays-its-own-project.md)), and it is what the block is built over. New hosts should call the block's in-process client and not the core: a direct call asks no rules.

The rules, each decided in a [record](docs/decisions/README.md):

- **Admit consumes on attempt.** One atomic add with a ceiling and the operation id as the idempotency key. No reservation, no commit, no refund ([0002](docs/decisions/0002-admission-consumes-on-attempt.md)).
- **The operation id is a UUIDv7, and it picks the period.** The counter's period is the one of the id's time, so a retry just after midnight UTC counts once.
- **The id's time is held to the clock.** An id that is not a canonical lower-case UUIDv7, or whose time is more than 2 minutes ahead of the clock or more than 1 hour (`IDMaxAge`) behind it, is a request error.
- **A late retry replays while its key is remembered.** A retry inside that hour replays the original decision, with the total of the first answer, while its key is among the counter's last N keys (atoom's default: 16 on DynamoDB, 128 in memory and on PostgreSQL; quota does not raise it). On a busy counter a retry later than the last N requests on it may count twice, which is accepted because counters are approximate ([0002](docs/decisions/0002-admission-consumes-on-attempt.md), [0004](docs/decisions/0004-counter-keys-and-store.md)).
- **The operation id is the message id only for a short action done inside the request.** The product makes the operation id once, at the start, and reuses it on every retry. The usage message id is made when the message is built.
  - For a short action done inside the request, the two can be one id.
  - For an action finished later through an outbox (a provider call that can take hours, such as eIDV), the message id is made at that later step. The operation id, or a reservation id, travels in the usage event as `data.request_id`. It is never the message id.
  - audit refuses a message id whose time is more than two minutes from its record ([audit record 0034](https://github.com/truvity/audit/blob/master/docs/decisions/0034-a-product-supplies-the-message-id-and-quota-admission-is-not-audits.md)), so the id of the start cannot be the message id of an effect that comes hours later. [Audit record 0035](https://github.com/truvity/audit/blob/master/docs/decisions/0035-the-message-id-is-made-when-the-message-is-built.md) sets the rule.
- **A refusal is never metered, and maps to HTTP 402.** The counter does not move for a refused attempt.
- **A Plan declares the limits.** A document per product, not signed and trusted by its delivery path: lines of meter, period (calendar month or day, UTC), default ceiling, scope (customer or organization) and fail mode. No price ([0003](docs/decisions/0003-the-plan-document.md)).
- **Where a customer's own limit lives depends on the way quota runs.** `quota-service` keeps it in a table of its own beside the table of the counters ([0011](docs/decisions/0011-quota-service.md#limits-move-to-the-service)); [back that table up](charts/quota-service/README.md#back-up-and-restore-the-limits-table). The sidecar keeps it in the counters' store, beside the counters. With the library it is the product's data, read through a `Limits` that the product supplies: it lives in the product's own main database, next to its other business data, and not in the counter store (decided 2026-12-11). The product pushes it with `SetLimit` when a customer's plan changes, reads it with `GetLimit` and drops it with `DeleteLimit`; quota reaches the store through the interface `Limits` (`GetLimit`, `PutLimit`, `DeleteLimit`), which is separate from the `Counter`. `Admit` uses the stored limit if there is one, else the Plan's default; a default of 0 means no access without a limit ([0006](docs/decisions/0006-a-customers-limit-is-stored-beside-its-counters.md), amended).
- **`Usage` is the read for an admin panel.** For one customer it returns each meter's period, used, ceiling, where the ceiling came from and when it resets, as live counters marked approximate. Point reads only: no scan, no query. A bill is built from audit's usage log, never from this.
- **The fail mode is declared per meter, with no default.** When the counter store does not answer, `open` allows the action with a flagged result, and `closed` refuses it as *unavailable*, never as *exhausted*.
- **With the library, the counters live in the product's own PostgreSQL cluster when it has one, and otherwise in one DynamoDB table per project.** Both go through atoom's store port, by the adapter in package `atoomstore`, which sends no transaction with a condition. On PostgreSQL it is atoom's `store/postgres`, in an additional database of the product's own cluster (not its main database, and never one shared with another product), with the schema `quota`. The database's owner role makes the tables, and the service's role gets `USAGE` on the schema and `SELECT`, `INSERT`, `UPDATE` and `DELETE` on the tables, and nothing on sequences. On DynamoDB it is `store/dynamodb`, and the product's role over the table is GetItem, BatchGetItem, UpdateItem and PutItem, and DeleteItem only if the product keeps its limits in the same table through `ItemLimits`. With the library, a customer's limits are not counters and are not kept in the additional database: they are the product's data in its main database, read through `Limits` (above). `Memory` and an in-process store serve tests, and the adapter's contract also runs against `store/postgres` in CI. It passes against atoom's rqlite driver, `store/rqlite` v0.45.0, too, which is run by hand (`just test-rqlite`) and not in CI ([0004](docs/decisions/0004-counter-keys-and-store.md), [integrating on PostgreSQL](docs/integrating.md#counters-on-postgresql)).
- **quota is a block.** The Go core is the implementation; package `quotablock` serves `QuotaService` over it, asks the host's rules before every call and refuses with atoom's `Refusal` detail; package `conformance` is the kit ([0007](docs/decisions/0007-quota-is-a-block.md)).
- **A non-Go product on the older way uses a Go sidecar over a local socket.** Built: the block's thin main `cmd/quota-sidecar` ([0008](docs/decisions/0008-the-sidecars-deployment-shape.md)): the quota services and audit's emit service (`emitterblock`, from audit's release `emitter/v0.36.0`) on one socket, the guard and the probe. `--services emit` alone is count-only mode, with no Plan and no store. On stderr it logs when the store gives no answer, when it answers again, and when a customer is refused at the ceiling, at most once a minute for each, and never which customer. With an `OTEL_` address or `--metrics` it also gives OpenTelemetry logs and metrics, by atoom's `otel` module ([the contract page](docs/quota-block.md)). No generated client for a non-Go language is built. One implementation of quota, in Go, and no Rust twin; the first non-Go consumer is not named yet ([0005](docs/decisions/0005-polyglot-sidecar.md), [0007](docs/decisions/0007-quota-is-a-block.md)).
- **A host with several callers binds caller to product** in its rules, with `quotablock.BindProducts`; the Plans are fixed at block start, and a product redeploys to change them ([0007](docs/decisions/0007-quota-is-a-block.md)).

## What quota is not

- **Not billing.** It holds no price, plan name, balance or invoice, and it is not the truth of an invoice. [audit](https://github.com/truvity/audit) records what was used; a product builds its bills from that record.
- **Not a rate limiter.** A counter counts units in a calendar period. A request rate per second is another problem.
- **Not a ledger.** The counters never read the usage log or the consumption stream, and quota is not where a balance is kept. A product with a ledger of its own, such as a payments ledger, keeps that as its check, and may use quota for ceilings only.
- **Not sluis.** sluis is the identity product, and it is not on the path of a product's calls. sluis has no quota limits: its operations are held back by rate limits (Cloudflare's WAF at the edge, then entry's token buckets) and policy caps on mints, never by a count of use per customer or product ([sluis 0067](https://github.com/truvity/sluis/blob/main/docs/decisions/0067-sluis-has-no-quota-limits-its-operations-are-held-back-by-rate-limits-and-policy-caps-only-and-a-product-checks-its-own-quota.md)). A product checks its own quota.
- **Not a shared service.** It is a service beside each product, one for each (or, the older way, a library or a sidecar in its process or pod), on a store that product's project owns (an additional database in its own PostgreSQL cluster, or its own DynamoDB table). There is no central quota server.

## quota or atoom's state `Count`?

quota counts through atoom's store port, by the adapter `atoomstore`: the port's atomic `Add` with a ceiling and an idempotency key ([atoom record 0044](https://github.com/truvity/atoom/blob/master/docs/decisions/0044-an-idempotency-key-on-add-and-count.md)). It does not use the state block's `Count`.

- **Use quota** for plans, a limit per customer, calendar periods, and a 402 answer that a product gives its caller.
- **Use the state block's `Count`** for a plain counter inside a service built on atoom, with no plan, period or customer limit.

## Status

### Built in v0.1.0

- The Go package `github.com/truvity/quota`: `Admit`, the Plan loader, the period arithmetic, the `Counter` interface and the in-memory `Memory` counter.
- The adapter to atoom's store port, package `atoomstore`.
- Customer limits (`SetLimit`, `GetLimit`, `DeleteLimit`) and `Usage`.
- Tests that prove exactly-ceiling admission and idempotent repeats under concurrency, and a contract (`countertest`) that `Memory` and the adapter both pass.
- The block ([0007](docs/decisions/0007-quota-is-a-block.md)): the contract (`proto/`, generated code in `gen/`), the handler and the rules hook (`quotablock`), and the kit (`conformance`), run over `Memory` and over the adapter.

Plans are not signed, by design ([0003](docs/decisions/0003-the-plan-document.md)).

### Changed in v0.2.0, after v0.1.0

- **A customer's limits are read through the interface `Limits`, apart from the `Counter`** ([0006](docs/decisions/0006-a-customers-limit-is-stored-beside-its-counters.md), amended 2026-12-11). Built: `Limits`, `MemoryLimits`, `ItemLimits` (the one-store compatibility), the kit `limitstest`, and a `Limits` argument of `quota.New` and field of `quotablock.Options`. This breaks the Go API: `quota.New` and `quotablock.Options` need a `Limits`, and `Counter` no longer has `PutItem`, `GetItem` and `DeleteItem` (they are now `Items`, used by `ItemLimits`). The contract `quota.v1alpha1` is unchanged.

### Added in v0.3.0

- **The sidecar, `cmd/quota-sidecar`** ([0008](docs/decisions/0008-the-sidecars-deployment-shape.md)): the quota services and audit's emit service on one UNIX socket, with the guard, the probe and the subcommand `check`. Each release publishes it as a binary and as the image `ghcr.io/truvity/quota/images/quota-sidecar` (`ghcr.io/truvity/quota/quota-sidecar` up to v0.7.1; [checking a release](#checking-a-release)).

### Added in v0.8.0

- **`quota-service`** (`cmd/quota-service`, image `ghcr.io/truvity/quota/images/quota-service`), its [chart](charts/quota-service/README.md) and the [thin client](client/README.md), a Go module of its own ([0011](docs/decisions/0011-quota-service.md), [changelog](CHANGELOG.md)). Not run in a cluster yet; the chart is for PostgreSQL only.

### In use

[url-shortener](https://github.com/truvity/url-shortener) is the first product to use quota, through its admission package. Admission is off by default. On devel the ceiling was proven: 100 a month for one test customer, and the next create was refused with 402 semantics. It was then switched off again. [Integrating quota into a Go service](docs/integrating.md) follows that integration.

### Not built

The same server inside a program without a network service, which is planned; a generated client for a language other than Go for the sidecar; and a reload of Plans. See [the plan](docs/plan.md).

## The store

```go
client := storev1alpha1connect.NewItemServiceClient(httpClient, storeURL, call.ClientOptions()...) // atoom's store port, any driver
counter, _ := atoomstore.New(client)
if err := counter.Check(ctx); err != nil { /* the driver cannot serve counters or the idempotency key */ }
q, _ := quota.New(counter, limits, []*quota.Plan{plan}) // limits is the product's own quota.Limits: its database, not the counter store
```

`limits` is a `quota.Limits` that the product writes over its own database, and tests with `limitstest.Run`; `quota.MemoryLimits` serves tests. A product that wants its limits beside its counters, as release v0.1 kept them, passes `quota.ItemLimits(counter)`: it is the one-store option, and it is explicit, because `New` has no default for it.

`atoomstore` needs the version of `atoom.id/store` that [go.mod](go.mod) requires, or a later one. It sends no `Transact` with a condition and none with more than one write, because atoom's DynamoDB driver would turn a condition on an unwritten key into a `ConditionCheck`, and the product's role over its table (GetItem, BatchGetItem, UpdateItem and PutItem, and DeleteItem for limits kept there) does not hold `dynamodb:ConditionCheckItem` ([0004](docs/decisions/0004-counter-keys-and-store.md)). A test fails if any request carries one.

## The block

`b.Handler()` mounts the same service on a socket, and a consumer in another language calls it there with a client generated from the proto. `quotablock.BindProducts` binds each caller of a host to its products in the rules. `conformance.Run` is the kit: it holds any host of the contract to the rules, with `conformance.Plans()` and `conformance.Rules()`. See [the contract page](docs/quota-block.md).

## Checking a release

Releases after v0.7.0 have build attestations for the sidecar's image and for the two release archives, and from v0.8.0 also for the service's image and its chart. v0.7.0 and older have none. The GitHub CLI checks them:

```sh
# the sidecar's image, by digest (up to v0.7.1 it is ghcr.io/truvity/quota/quota-sidecar)
gh attestation verify oci://ghcr.io/truvity/quota/images/quota-sidecar@sha256:<digest> --repo truvity/quota --signer-workflow truvity/ci-workflows/.github/workflows/sign-images.yaml

# the service's image and its chart, by their digests
gh attestation verify oci://ghcr.io/truvity/quota/images/quota-service@sha256:<digest> --repo truvity/quota --signer-workflow truvity/ci-workflows/.github/workflows/sign-images.yaml
gh attestation verify oci://ghcr.io/truvity/quota/charts/quota-service@sha256:<digest> --repo truvity/quota --signer-workflow truvity/ci-workflows/.github/workflows/sign-images.yaml

# an archive, after you downloaded it from the release
gh attestation verify quota_X.Y.Z_linux_amd64.tar.gz --repo truvity/quota
```

The digest to check is that of the multi-architecture index, the one a deployment pins, not that of one platform's image. Read it from a tag with this command (the image tag has no `v`):

```sh
docker buildx imagetools inspect ghcr.io/truvity/quota/images/quota-sidecar:X.Y.Z
docker buildx imagetools inspect ghcr.io/truvity/quota/images/quota-service:X.Y.Z
docker buildx imagetools inspect ghcr.io/truvity/quota/charts/quota-service:X.Y.Z   # the chart's digest
```

A check that passes proves that the release workflow of this repository published this digest or this file. For an image or the chart, the signing step is the shared workflow that the command names. It does not prove that the code is free of faults.

## Read next

- [Integrating quota into a Go service](docs/integrating.md): a worked path, from the Plan to the tests.
- [The architecture in pictures](docs/architecture.md): one picture for each use case, with audit's part.
- [The plan](docs/plan.md): the steps in order.
- [The quota block](docs/quota-block.md): the contract, the rules hook, the refusals and the kit.
- [Decision records](docs/decisions/README.md): why it is built this way.
- [AGENTS.md](AGENTS.md): the working rules of this repository.
- [CHANGELOG.md](CHANGELOG.md).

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
| [atoom](https://github.com/truvity/atoom) | Quota is built on atoom's store port: the counter is the port's `Add`, served by the `atoomstore` package. The Plan is not an atoom document and is not signed ([0003](docs/decisions/0003-the-plan-document.md)). |
| [audit](https://github.com/truvity/audit) | A sibling. audit records what was used and never blocks; quota decides before the action and records nothing. The operation id is the message id only for a short action done inside the request; see above. |
| [sluis](https://github.com/truvity/sluis) | The identity product. sluis has no quota limits: its operations are held back by rate limits (Cloudflare's WAF at the edge, then entry's token buckets) and policy caps on mints, never by a count of use per customer or product ([sluis 0067](https://github.com/truvity/sluis/blob/main/docs/decisions/0067-sluis-has-no-quota-limits-its-operations-are-held-back-by-rate-limits-and-policy-caps-only-and-a-product-checks-its-own-quota.md)). |
| [url-shortener](https://github.com/truvity/url-shortener) | The first product to use it, through its admission package; off by default ([the plan](docs/plan.md)). |

## Ownership

The usage and quota track owns this repository, as it owns [audit](https://github.com/truvity/audit). Like audit, it names no team in the repository: the maintainer decides ([AGENTS.md](AGENTS.md)).

## Licence

MIT. See [LICENSE](LICENSE).
