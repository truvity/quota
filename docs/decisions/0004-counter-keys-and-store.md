# 0004. Counter keys and the store

Status: accepted, 2026-12-10. Amended 2026-12-10: `IDMaxAge` defaults to 1 hour, and the counter remembers only its last N keys (see "The idempotency key"). Partly superseded by [0006](0006-a-customers-limit-is-stored-beside-its-counters.md): the table also holds limit items, and the interface has reads (see "Limit items" and "Reading a counter").

## Context

[0002](0002-admission-consumes-on-attempt.md) needs a counter that many callers add to at once, with a ceiling and an idempotency key, in one write. atoom's store port has `Add(key, delta, ceiling, expires_at)` for it ([store port, Counters](https://github.com/truvity/atoom/blob/master/store/docs/store-port.md#counters)): one conditional write, refused at the ceiling with `resource_exhausted`, a counter that only grows, an expiry set when the counter is made, and drivers for DynamoDB, PostgreSQL, rqlite and memory. It has no idempotency key yet.

## Decision

### The key

`product/scope-id/meter/period`, for example `url-shortener/cust-1/links.created/2026-12`.

- **`scope-id`** is the customer id or the organization id, as audit's usage events carry them ([audit 0021](https://github.com/truvity/audit/blob/master/docs/decisions/0021-the-identifiers-of-a-usage-event-are-customer-id-product-id-and-organization-id.md)): opaque, never personal data. The meter's line fixes whether it is one or the other, so the key needs no marker of which.
- **`period`** is `2026-12` for a month and `2026-12-10` for a day, in UTC ([0003](0003-the-plan-document.md)). It is the period of the time inside the operation's UUIDv7 id, not of the clock at `Admit` ([0002](0002-admission-consumes-on-attempt.md)): the id is held to the clock (at most 2 minutes ahead, at most `IDMaxAge` behind), so the key of an attempt and of its retry is the same.
- **Every part** is printable ASCII with no space and no slash, and at most 128 bytes; the whole key is at most 512 bytes, the longest key of the store port. `Admit` refuses a request that breaks it.
- A key never holds a name, an address or any other personal data.

### The store

- **One DynamoDB table per project,** through atoom's `store/dynamodb`. A project is the unit that emits, runs and owns its data (the same unit as audit's writer), so a table that fails or is throttled stops that project's limits and no other. No table is shared, and no key-prefix rule in IAM has to keep one product out of another's counters. A deployment may use another driver of the port (PostgreSQL where a product has a database).
- **Tests use atoom's `store/memory`,** and this repository's own `Memory` counter, which holds the same contract in a few lines and needs no dependency.
- **Time to live: the end of the period plus a margin.** The margin is 7 days by default (`WithMargin`): long enough for a late retry and for a person to read the counter after the period, short enough that old counters leave. `expires_at` is read when the counter is made, which is the first admission of the period.
- **A refusal writes nothing.** Only an admitted attempt changes an item.

### The idempotency key

- **The key of an add is the operation id,** the id of the product's usage message: a canonical lower-case UUIDv7 ([0002](0002-admission-consumes-on-attempt.md)). An add whose id the counter has accepted adds nothing, answers the counter as it is, and says it was a replay, even at the ceiling.
- **atoom supplies it.** An idempotency key on `Add` is in review in atoom. quota is coded against a small interface of its own, `Counter.Add(ctx, key, delta, ceiling, expiresAt, idemKey)`, and the adapter to the store port is written when atoom releases. Until then `Memory` is the counter.
- **The counter remembers its last N keys, not all of them.** atoom keeps the last N idempotency keys of a counter item, 128 by default (atoom record 0044), and evicts the oldest. It never refuses an add because the key set is full. A late retry therefore replays the original decision only while its key is still among the counter's last N **and** its id is within `IDMaxAge`. Past either, it counts again. That is accepted: counters are approximate and for admission only ([0002](0002-admission-consumes-on-attempt.md)), and the error is on the safe side for a ceiling. The in-memory `Memory` counter models the same eviction, with N set by `WithKeyLimit`.
- **The ids live as long as the counter, and no longer than the last N.** `Admit` accepts an id only when its time is at most 2 minutes ahead of the clock and at most `IDMaxAge` behind it ([0002](0002-admission-consumes-on-attempt.md)). `IDMaxAge` defaults to 1 hour and may not exceed the margin, so an id that `Admit` accepts always has its counter still there; whether its key is still among the last N depends on how many operations reached that counter since.
- **Open: the cost of the key.** A transaction that wrote a counter and an id record separately measured 91 to 149 a second on DynamoDB, against about 1,000 for a bare add ([0002](0002-admission-consumes-on-attempt.md)). atoom's design of the key decides whether it stays one conditional write on one item. quota's rule meanwhile: **gate only expensive, low-rate actions** (a link created, a document read by a vendor), never a cheap, high-rate one.
- **Open: one hot item.** A product whose records carry one customer id puts every attempt on one item. A meter of that kind is not to be gated. atoom's issue on the DynamoDB hot partition is the place to measure it.

### Limit items

A customer's own limit is an item in the same table ([0006](0006-a-customers-limit-is-stored-beside-its-counters.md)), beside its counters.

- **The key** is `limit/product/scope/scope-id/meter`, for example `limit/url-shortener/customer/cust-1/links.created`. It has five parts, and a counter key four, and no part holds a slash, so no key is both. The same rules hold for each part, and the whole key is at most 512 bytes.
- **The value** is a small JSON object: `ceiling`, `updated_at` and an optional `valid_from`.
- **No time to live.** A limit item carries no expiry attribute, so the table's time to live never removes it. It stays until `DeleteLimit` or the next `SetLimit`.
- **The calls** are `PutItem` (`SetLimit`), `GetItem` (`GetLimit`, and the read of `Admit` and `Usage`) and `DeleteItem` (`DeleteLimit`): the store port's `Put`, `Get` and `Delete`.

### The role of the product over the table

The product's role over its project's table holds these four actions, on the table and nothing wider:

| Action | Used by |
|---|---|
| `GetItem` | the read of a counter or a limit |
| `UpdateItem` | the counter's atomic add (the store port's `Add`) |
| `PutItem` | `SetLimit` |
| `DeleteItem` | `DeleteLimit` only |

`DeleteItem` is new with [0006](0006-a-customers-limit-is-stored-beside-its-counters.md), and the table's infrastructure change must grant it. **No `Scan`, no `Query`, no `BatchGetItem` and no index:** every read of quota is a point read of one key, `Usage` included, and the library has no call that lists.

### Reading a counter

`Counter.Get` reads a counter's value without adding to it, for `Usage`. `Decision.Total` and `Remaining` still come with the add. The value is approximate and for admission only, and what was used is in audit's usage log ([0002](0002-admission-consumes-on-attempt.md), [0006](0006-a-customers-limit-is-stored-beside-its-counters.md)).

## Consequences

- A failed store call is the fail mode's business ([0002](0002-admission-consumes-on-attempt.md)); the table's throttling is a failed store call.
- The counters are cheap to inspect and to drop: they are derived from attempts, and the usage log is the evidence.
- Two products in one account have two tables.

## Roads not taken

- **A shared table or service for all products.** Blast radius of every product and tenant, noisy neighbours, a leading-keys IAM rule to keep prefixes apart, and a service that is a single point of failure.
- **Redis.** A second store with no durability story that the products already run; atoom's port has the primitive.
- **Sharded counters for throughput.** The ceiling is exact only on one item. A chunked pre-allocation (a caller takes a block of units) is possible later and belongs in atoom.
- **A key per day under a month's ceiling.** A month is one key, and a day's ceiling is its own meter.
