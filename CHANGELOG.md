# Changelog

Notable changes, newest first. The versions follow [Semantic Versioning](https://semver.org/); nothing is released yet.

## Unreleased

### Added

- **quota is a block ([0007](docs/decisions/0007-quota-is-a-block.md)):** atoom's block shape (records 0008 and 0009), in this repository until its second consumer.
  - **The contract** `quota.v1alpha1.QuotaService` (`proto/quota/v1alpha1/quota.proto`) with `Admit`, `SetLimit`, `GetLimit`, `DeleteLimit` and `Usage`, each the Go call of the same name; the generated Go code in `gen/` (buf, `protoc-gen-go` 1.36.12, `protoc-gen-connect-go` as a Go tool of `go.mod`), `buf.yaml`, `buf.gen.yaml`, and the recipes `just generate`, `just generate-check` and `just proto-breaking`. `buf` and `protoc-gen-go` join the devbox as atoom pins them; `just lint` runs `buf lint`, and `just check` and CI check that `gen/` is current.
  - **Package `quotablock`:** `New(Options{Counter, Plans, Rules, QuotaOptions})` (or `Quota` for a host that has one), `Block.Handler()` for a socket, and `Block.InProcess()` for the generated client over `socket.InProcess` (atoom v0.16.0). A refusal of a call is a Connect error with atoom's `Refusal` detail and a reason from quota's own list; an `Admit` the ceiling refuses or the store could not answer is an `AdmitResponse` with its outcome and HTTP status.
  - **The rules hook** `quotablock.Rules` (`Decide(ctx, Request) error`), asked before every call and before the Plan, with the operation, product, scope, scope id, meter and the caller's opaque authorization; no default (`New` refuses none), with `AllowAll` and `DenyAll`.
  - **The kit, package `conformance`:** 14 cases through a client of the contract (`Plans`, `Rules`, `Run`, `Target`, and `Outage` to take a counter down), run in this repository through the handler in-process over `Memory` and over the `atoomstore` adapter on its fake of the store port, where every request is also held to the no-condition rule.
  - **`docs/quota-block.md`**, the contract page.
- **`quota.InvalidError` and `quota.InvalidReason`:** an `ErrInvalid` that carries a reason (`product`, `meter`, `scope`, `scope_id`, `amount`, `id`, `id_time`, `ceiling`, `key`) and the field at fault. `errors.Is(err, ErrInvalid)` and the messages are unchanged.

- **The decision records 0001 to 0005 and [the plan](docs/plan.md):** purpose and neighbours, admission that consumes on attempt, the Plan document, the counter keys and the store, and the polyglot sidecar (design only).
- **The Go package `github.com/truvity/quota`:** `Admit` with the decision it returns (`admitted`, `exhausted`, `unavailable`, and the `flagged` and `replayed` marks), the Plan loader with its validation (signature verification is a TODO), the calendar periods in UTC, the `Counter` interface with its contract tests, and the in-memory `Memory` counter.
- **The tests:** table tests for the plan, the periods and `Admit`, and concurrency tests with `Memory`: a burst of 8 at 99 of 100 admits exactly one, 1,000 callers admit exactly the ceiling, and 50 repeats of one operation count once.

- **Customer limits, `Usage` and a decision record:** `SetLimit`, `GetLimit` and `DeleteLimit` store a customer's own ceiling for a meter as an item beside its counters (key `limit/product/scope/scope-id/meter`, no time to live). `Admit` uses the stored limit when one is in force, else the Plan line's default ceiling, with one read of the limit and then the atomic add; `WithLimitCache(ttl)` is an optional in-process cache, off by default. A limit that cannot be read follows the meter's fail mode. `Usage` returns, for each meter of the Plan with a scope, the period, the counter's value, the ceiling and its source (`customer` or `default`), the reset time and `Approximate`, by point reads only. `Decision` gains `LimitSource`. [0006](docs/decisions/0006-a-customers-limit-is-stored-beside-its-counters.md) records it, and 0003, 0004 and 0005 are amended: the Plan's `ceiling` is the default ceiling, the table's role needs **DeleteItem** (for `DeleteLimit`) beside GetItem, UpdateItem and PutItem, and the sidecar serves the limit calls and `Usage`.
- **The `Counter` interface** gains `Get`, `PutItem`, `GetItem` and `DeleteItem`, all single-key; `Memory` implements them, and `Memory.Get(key)` is now `Get(ctx, key)`.
- **`Memory` models atoom's last-N idempotency keys** (`WithKeyLimit`, 128 by default, the memory driver's; DynamoDB's default of 16 is not raised): a repeat whose key was evicted counts again.

- **The adapter to atoom's store port, `atoomstore`, pinned to atoom v0.16.0:** `atoomstore.New(client)` serves `Counter` from the generated Connect client of the store port: `Add` is the port's `Add` with the idempotency key, `Get` and `GetItem` are `Get`, `PutItem` and `DeleteItem` are `Transact` with exactly one write. **It never sends a `Transact` with a condition** (atoom's DynamoDB driver turns a condition on an unwritten key into a `ConditionCheck`, which needs `dynamodb:ConditionCheckItem`, and the product's role does not hold it); `Store.transact` refuses such a request and a test records every request and fails on a condition or on other than one write. `ErrCeiling` is `resource_exhausted` with the reason `ceiling`, `invalid_argument` is `ErrInvalid`, and every other error is a store that did not answer (the fail mode). `Store.Check` refuses a driver without counters or the idempotency key. [0004](docs/decisions/0004-counter-keys-and-store.md) records the owner's decisions of 2026-12-10 on the total of a replay, the number of keys kept (16 on DynamoDB, not raised) and linearizable reads (their cost accepted); where the adapter lives is still open.
- **`countertest.Run`:** the contract tests of `Counter`, moved out of the test files so that `Memory` and the adapter run the same ones; the adapter runs them against an in-process store across a Connect handler.

### Changed

- **BREAKING for implementers of `Counter`: a replay answers the total of the first answer.** A repeat of an idempotency key now answers the counter right after the key's first add, not the counter as it is now, as atoom's store does; `Memory` stores that first total beside each remembered key, `AddResult.Total` and the `Counter.Add` contract say so, and `countertest.Run` asserts it ("a replay answers the total of the first answer"). Decided by the owner, 2026-12-10, with two more decisions recorded in [0004](docs/decisions/0004-counter-keys-and-store.md): N stays at DynamoDB's default of 16, and reads stay linearizable.
- **`IDMaxAge` defaults to 1 hour** (`DefaultIDMaxAge`), not the 7-day margin. It is still at most the margin.

- **Ownership:** the usage and quota track owns the repository, as it owns audit (README, AGENTS.md).

- **`Admit` takes the period from the operation id.** `ID` must be a canonical lower-case UUIDv7, and the counter's period is the one of the id's time, so a retry just after midnight UTC counts once. An id that is not a UUIDv7, or whose time is more than `IDSkew` (2 minutes, `WithIDSkew`) ahead of the clock or more than `IDMaxAge` (1 hour by default, at most the counter margin; `WithIDMaxAge`) behind it, is refused as a request error (`ErrInvalid`). A retry inside `IDMaxAge` replays the original decision and counts once, while its key is still among the counter's last N keys (atoom's store port keeps 128 by default and evicts the oldest). A retry whose key has been evicted counts again, which is accepted because counters are approximate. `Memory` models the same eviction (`WithKeyLimit`).

### Not built yet

- Plan signature verification with atoom's `signed` package.
- A thin main for the block (a process for a consumer in another language), when that consumer is named.
- Everything in steps 2 to 4 of [the plan](docs/plan.md).
