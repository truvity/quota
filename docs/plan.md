# The plan

What is built and what comes next, in order. The decisions are the [records](decisions/README.md).

## Built

- **Step 1, the Go library** (v0.1.0). The package `github.com/truvity/quota`: `Admit` ([0002](decisions/0002-admission-consumes-on-attempt.md)), the Plan loader and its validation ([0003](decisions/0003-the-plan-document.md)), the calendar periods in UTC, the period taken from the operation id's UUIDv7 time with its skew check, the `Counter` interface and its contract tests, and the in-memory `Memory` counter ([0004](decisions/0004-counter-keys-and-store.md)). The concurrency tests prove that a burst admits exactly the ceiling and that a repeated operation counts once.
- **Customer limits and the usage read** (v0.1.0). `SetLimit`, `GetLimit` and `DeleteLimit` store a customer's own ceiling (at first beside its counters, since v0.2.0 through the product's own `Limits`, [0006](decisions/0006-a-customers-limit-is-stored-beside-its-counters.md), amended); `Admit` reads it, with an optional cache, and falls back to the Plan's default ceiling; `Usage` gives a product's admin panel the live, approximate standing of each meter ([0006](decisions/0006-a-customers-limit-is-stored-beside-its-counters.md)). `Memory` models atoom's last-N idempotency keys, and the past bound of an id defaults to an hour ([0002](decisions/0002-admission-consumes-on-attempt.md)).

- **The adapter to atoom's store port** (v0.1.0). Package `atoomstore` serves `Counter` from atoom v0.16.0's `Add` (with its idempotency key), `Get` and `Transact`, with no condition on any transaction, and `countertest` holds it and `Memory` to one contract ([0004](decisions/0004-counter-keys-and-store.md)).

- **url-shortener, devel slice** (url-shortener v1.59.0, 2026-12-11). The first product to use quota, off by default. It links `quota`, ships a Plan with `links.created` at a default of 100 a month per customer and `fail: closed`, and calls `Admit` before a link is created. On devel the ceiling was proven for one test customer (the next create was refused with 402 semantics), then switched off again. [Integrating quota into a Go service](integrating.md) follows it.

- **The block** (v0.1.0). quota is a block in atoom's sense ([0007](decisions/0007-quota-is-a-block.md)): the contract `quota.v1alpha1.QuotaService` and its generated code, package `quotablock` (the handler, the in-process client, the rules hook) and the kit `conformance`, run over `Memory` and over the adapter. [The contract page](quota-block.md) is the reference.

- **The sidecar** (v0.3.0). `cmd/quota-sidecar` serves the quota services and audit's emit service on one local socket, with the guard and the probe ([0008](decisions/0008-the-sidecars-deployment-shape.md)). It links no store driver: it reaches atoom's driver over a second socket (`--store-socket`).

- **`quota-service`, its chart and the thin client** (v0.8.0, [0011](decisions/0011-quota-service.md)). The normal way to ask quota; [Next](#next) has what is left.

Plans are not signed, by design (owner decision, 2026-12-10): a Plan is trusted by its delivery path ([0003](decisions/0003-the-plan-document.md)). Not built: a reload of Plans (they are fixed at block start), and the generated client for a non-Go language of step 3 below (step 4 is withdrawn).

## The steps

In order. Each step is one pull request or a few. A step that needs an atoom or audit step starts when that step is released.

| Step | What | Needs |
| --- | --- | --- |
| 1 | **The Go library**, as above, plus the adapter from `Counter` to atoom's store port (built) | atoom's store port |
| 1b | **The table's role.** The infrastructure change that creates a product's table grants GetItem, BatchGetItem, UpdateItem and PutItem (and **DeleteItem** only for a product that keeps its limits in the table through `ItemLimits`), and no Scan or Query ([0004](decisions/0004-counter-keys-and-store.md)) | step 1 |
| 2 | **url-shortener, devel slice** (built: v1.59.0, off by default). Link `quota`, publish a Plan with `links.created` at a default of 100 a month per customer and `fail: closed`, call `Admit` before a link is created, answer 402; push a limit with `SetLimit` when a customer's plan changes, and show `Usage` in the admin panel. The acceptance test: **a burst of 8 creates at 99 of 100 admits exactly one**, against the real DynamoDB driver. The table of the project, and its IAM, are the deployment's | step 1; the project's table |
| 3 | **The Go sidecar and the first non-Go product.** The process is built (v0.3.0, [0008](decisions/0008-the-sidecars-deployment-shape.md)); what is left is the first product that turns it on, and a generated client in that product's language ([0005](decisions/0005-polyglot-sidecar.md)). One implementation of quota, in Go; no Rust twin. The product keeps any ledger it has, and uses quota for ceilings | step 2; atoom's socket host |
| 3b | ~~**The move into atoom**, at the block's second consumer~~ **Withdrawn 2026-12-31.** quota stays its own project on atoom's store ([0009](decisions/0009-quota-stays-its-own-project.md)). The step number is kept so that the links to it hold. | none |
| 4 | ~~**sluis's own operations** limited through quota, by the keys sluis already uses for its own callers~~ **Withdrawn 2026-12-11.** sluis has no quota limits: its operations are held back by rate limits (Cloudflare's WAF at the edge, then entry's token buckets) and policy caps on mints, never by a count of use per customer or product ([sluis 0067](https://github.com/truvity/sluis/blob/main/docs/decisions/0067-sluis-has-no-quota-limits-its-operations-are-held-back-by-rate-limits-and-policy-caps-only-and-a-product-checks-its-own-quota.md)). The step number is kept so that the links to it hold. | none |

## Next

In this order.

1. **`quota-service`** ([0011](decisions/0011-quota-service.md)), released in v0.8.0:
   1. the program `cmd/quota-service`, with its wall (TLS and a workload token) and its rights (built);
   2. the separate table of limits, with its marker and the command that copies and compares limits (built);
   3. the thin client and its test cases (built);
   4. measured and tested as the record says (not done: it has not run in a cluster, and the time of a call is measured on one computer only);
   5. released, with a Helm chart for PostgreSQL;
   6. then the first product moves, and the other programs that call the Go library directly after it. A program without a network service gets [the same server inside itself](decisions/0011-quota-service.md#a-program-without-a-network-service), planned, built when the first one needs it.
2. **The counter contract on rqlite.** The adapter reaches every engine through atoom's store port, and rqlite has a driver there. Built: the test (`rqlitecontract/`) and `just test-rqlite`, which pass by hand against the driver of atoom v0.45.0 over rqlite v10.6.6. CI does not run it yet; it runs the contract against PostgreSQL.
3. **A usage event of every product** goes to `audit-receiver`, which audit builds in front of its queue ([audit's record 0052](https://github.com/truvity/audit/blob/master/docs/decisions/0052-audit-receiver-the-service-every-product-reports-to.md)). It takes the place of the single helper program that was planned here for 0.8.0. The emit service of the sidecar stays until its last user has moved, and the quota service of the sidecar is not touched by this.

## Open

- The order of two writers of one customer's limit ([0006](decisions/0006-a-customers-limit-is-stored-beside-its-counters.md)).
- The cost of the idempotency key on DynamoDB ([0004](decisions/0004-counter-keys-and-store.md)).

## Decided 2026-12-10 (owner)

How the sidecar of [0005](decisions/0005-polyglot-sidecar.md) meets atoom's one implementation per block: the sidecar is Go, with no Rust twin. The opaque authorization stays on every request, a host with several callers binds caller to product (`quotablock.BindProducts`), and Plans are fixed at block start for v0.1.0 ([0007](decisions/0007-quota-is-a-block.md)). The fifth decision of that day, that Go hosts use only the in-process client after a move into atoom, fell with the move ([0009](decisions/0009-quota-stays-its-own-project.md)).

## Roads not taken

- **A reconciler of the counters.** Counters are approximate, admission-only, and reset each period by key; invoices come from audit's usage log, never from counters ([0002](decisions/0002-admission-consumes-on-attempt.md)). A consumer that corrected them would need a way to lower a counter in atoom, and would fix an error that is bounded, safe for a ceiling and gone with the period.
