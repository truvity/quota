# The plan

What is built and what comes next, in order. The decisions are the [records](decisions/README.md).

## Built

- **Step 1, the Go library** (not released). The package `github.com/truvity/quota`: `Admit` ([0002](decisions/0002-admission-consumes-on-attempt.md)), the Plan loader and its validation ([0003](decisions/0003-the-plan-document.md)), the calendar periods in UTC, the `Counter` interface and its contract tests, and the in-memory `Memory` counter ([0004](decisions/0004-counter-keys-and-store.md)). The concurrency tests prove that a burst admits exactly the ceiling and that a repeated operation counts once.

Not built: the adapter to atoom's store port, Plan signature verification, and everything below.

## The steps

In order. Each step is one pull request or a few. A step that needs an atoom or audit step starts when that step is released.

| Step | What | Needs |
| --- | --- | --- |
| 1 | **The Go library**, as above, plus the adapter from `Counter` to atoom's store port and the verification of the signed Plan | atoom's idempotency key on `Add`, released; atoom's `signed` package |
| 2 | **url-shortener, devel slice.** Link `quota`, publish a Plan with `links.created` at 100 a month per customer and `fail: closed`, call `Admit` before a link is created, answer 402. The acceptance test: **a burst of 8 creates at 99 of 100 admits exactly one**, against the real DynamoDB driver. The table of the project, and its IAM, are the deployment's | step 1; the project's table |
| 3 | **The reconciler from the consumption stream.** audit's writer republishes the usage events in clear (a planned audit record 0033). A consumer of the stream totals the units of each key and period and corrects the counters: the over-count that consume-on-attempt leaves, and the units of attempts admitted with `fail: open`. Chaos test: kill between each step of a create | step 2; audit 0033 built; a way to lower or set a counter in atoom |
| 4 | **The sidecar and the first JVM product.** quota's Rust twin, the sidecar on atoom's socket host with audit's Rust emitter, a generated JVM client ([0005](decisions/0005-polyglot-sidecar.md)). The product keeps any ledger it has, and uses quota for ceilings | step 3; atoom's socket host |
| 5 | **sluis's own operations** limited through quota, by the keys sluis already uses for its own callers | step 2 |

## Open

- The per-customer ceiling ([0003](decisions/0003-the-plan-document.md)).
- The cost of the idempotency key on DynamoDB ([0004](decisions/0004-counter-keys-and-store.md)).
- The period of a retry across a boundary ([0002](decisions/0002-admission-consumes-on-attempt.md)).
- How the reconciler lowers a counter ([0002](decisions/0002-admission-consumes-on-attempt.md)).
