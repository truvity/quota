# 0004. Counter keys and the store

Status: accepted, 2026-12-10. Amended 2026-12-10: `IDMaxAge` defaults to 1 hour, and the counter remembers only its last N keys (see "The idempotency key"). Amended 2026-12-10: the adapter to atoom's store port is built against atoom v0.16.0 (see "The adapter"). Amended 2026-12-10: the owner decided the total of a replay, the number of keys and the consistency of reads (see "The adapter"). Partly superseded by [0006](0006-a-customers-limit-is-stored-beside-its-counters.md): the table also holds limit items (now only through `ItemLimits`), and the interface has reads (see "Limit items" and "Reading a counter"). Amended 2026-12-11: the ids follow audit record 0035. Amended 2026-12-11: a product that runs PostgreSQL keeps its counters in an additional database of its own cluster, in the schema `quota`, through atoom's `store/postgres`; DynamoDB is for a product with no database; a customer's limits are not counters and are not kept there (see "The store" and "Counters across a table change"). Amended 2026-12-11 (owner decision): a customer's limit is no longer an item of the counter store by default: `Counter` has `Add` and `Get` only, the limits are read through the separate interface `Limits` that the product supplies, and the limit items are the compatibility path `ItemLimits` (see "Limit items", "The adapter" and the two role sections). Partly superseded by [0010](0010-names-and-ids-are-the-ones-that-audit-takes.md): the form of a part of a key. Partly superseded by [0011](0011-quota-service.md): for a product that uses `quota-service`, its customers' limits are in a table that the service keeps, not in the product's main database.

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

- **The product's own PostgreSQL cluster, when it has one; otherwise one DynamoDB table per project.** The store is the project's and no other's, so a store that fails or is throttled stops that project's limits only, and no store is shared. A product that already runs PostgreSQL keeps its counters in an additional database of its own cluster, next to its main database and not in it, through atoom's `store/postgres` (owner decision, 2026-12-11): no cloud table, no cloud role and no second store to back up. The database holds one schema, `quota`. It is never a database or a cluster shared with another product. A product with no database uses one DynamoDB table through atoom's `store/dynamodb`, as before.
- **A customer's limits are not in this store, on PostgreSQL.** They are the product's data in its main database, next to its other business data, and quota reads and writes them through a separate interface that the product supplies (owner decision, 2026-12-11, which amends [0006](0006-a-customers-limit-is-stored-beside-its-counters.md)). **Built:** the interface is `Limits` (`GetLimit`, `PutLimit`, `DeleteLimit`), separate from `Counter`, and `quota.New` and `quotablock.New` need one. A product on PostgreSQL passes its own `Limits` over its main database; `ItemLimits(store)` keeps the limit as an item of the counter store, and is for a product on DynamoDB that wants release v0.1's behaviour (see "Limit items").
- **On PostgreSQL the database's owner role makes the tables, and the service only uses them.** The tables are the ones `store-postgres schema` prints for the pinned atom version. The owner role of the additional database makes the schema `quota` and the tables in it, in the product's migration, and grants `USAGE` on the schema and `SELECT`, `INSERT`, `UPDATE` and `DELETE` on the tables to the service's role. That is the whole grant: no `CREATE`, no `TRUNCATE`, and no grant on sequences (see "The role of the product over the tables (PostgreSQL)"). At start the service runs `CheckSchema`, not `EnsureSchema`, and refuses to start on tables of another version.
- **Durability.** The driver commits every session with `synchronous_commit = on` and refuses a server with `fsync` off. That an acknowledged add survives a failover is the cluster's: a synchronous standby. A cluster without one may lose the last adds on a failover; for counters that is the approximation [0002](0002-admission-consumes-on-attempt.md) already accepts. A cluster that keeps no backups loses its counters when it is rebuilt, and counters are derived and approximate; the customers' limits are in the main database and its backups.
- **Tests use this repository's own `Memory` counter,** which holds the same contract in a few lines and needs no dependency, and the adapter's tests run the same contract against an in-process store (see "The adapter"). atoom's `store/memory` is a Rust crate, so a Go test cannot link it.
- **Time to live: the end of the period plus a margin.** The margin is 7 days by default (`WithMargin`): long enough for a late retry and for a person to read the counter after the period, short enough that old counters leave. `expires_at` is read when the counter is made, which is the first admission of the period.
- **A refusal writes nothing.** Only an admitted attempt changes an item.

### The idempotency key

- **The key of an add is the operation id,** the id the product made once at the start of the operation (it is the usage message's id only for a short action done inside the request): a canonical lower-case UUIDv7 ([0002](0002-admission-consumes-on-attempt.md)). An add whose id the counter has accepted adds nothing, answers the total of its first answer, and says it was a replay, even at the ceiling.
- **atoom supplies it.** atoom's `Add` takes an idempotency key from atoom v0.16.0 (atoom record 0044). quota is coded against a small interface of its own, `Counter.Add(ctx, key, delta, ceiling, expiresAt, idemKey)`, and the adapter to the store port is built (see "The adapter").
- **The counter remembers its last N keys, not all of them.** atoom keeps the last N idempotency keys of a counter item and evicts the oldest: N is 128 by default for atoom's memory driver and 16 by default for its DynamoDB driver (up to 128; atoom record 0044). It never refuses an add because the key set is full. A late retry therefore replays the original decision only while its key is still among the counter's last N **and** its id is within `IDMaxAge`. Past either, it counts again. That is accepted: counters are approximate and for admission only ([0002](0002-admission-consumes-on-attempt.md)), and the error is on the safe side for a ceiling. The in-memory `Memory` counter models the same eviction, with N set by `WithKeyLimit` (128 by default, the memory driver's). atoom's PostgreSQL driver keeps 128 by default (up to 4096); quota does not change it, so a retry on PostgreSQL replays for longer than on DynamoDB.
- **Decided (2026-12-10, owner): N stays at the DynamoDB driver's default of 16 on DynamoDB, and quota does not raise it.** Counters are approximate (an earlier decision, [0002](0002-admission-consumes-on-attempt.md)), and a larger N makes the item and the write units of every `Admit` larger: the key set rides on the counter item, so each add reads and writes it whole. The cost of 16: with `IDMaxAge` at 1 hour, on a busy counter a retry that arrives later than the last 16 requests on that counter may count twice. 128 is the memory driver's default and `Memory`'s, not the DynamoDB driver's.
- **The ids live as long as the counter, and no longer than the last N.** `Admit` accepts an id only when its time is at most 2 minutes ahead of the clock and at most `IDMaxAge` behind it ([0002](0002-admission-consumes-on-attempt.md)). `IDMaxAge` defaults to 1 hour and may not exceed the margin, so an id that `Admit` accepts always has its counter still there; whether its key is still among the last N depends on how many operations reached that counter since.
- **Open: the cost of the key.** A transaction that wrote a counter and an id record separately measured 91 to 149 a second on DynamoDB, against about 1,000 for a bare add ([0002](0002-admission-consumes-on-attempt.md)). atoom's design of the key decides whether it stays one conditional write on one item. quota's rule meanwhile: **gate only expensive, low-rate actions** (a link created, a document read by a vendor), never a cheap, high-rate one.
- **Open: one hot item.** A product whose records carry one customer id puts every attempt on one item. A meter of that kind is not to be gated. atoom's issue on the DynamoDB hot partition is the place to measure it.

### Limit items

**Amended 2026-12-11: this section is for `ItemLimits` only.** A customer's limit is the product's data in its own main database and is read through `Limits` ([0006](0006-a-customers-limit-is-stored-beside-its-counters.md), amended); the counter store holds no limit unless the product asks for the compatibility path, `ItemLimits(store)`, which keeps the limit as an item in the same table, beside its counters, exactly as release v0.1 did.

- **The key** is `limit/product/scope/scope-id/meter`, for example `limit/url-shortener/customer/cust-1/links.created`. It has five parts, and a counter key four, and no part holds a slash, so no key is both. The same rules hold for each part, and the whole key is at most 512 bytes.
- **The value** is a small JSON object: `ceiling`, `updated_at` and an optional `valid_from`.
- **No time to live.** A limit item carries no expiry attribute, so the table's time to live never removes it. It stays until `DeleteLimit` or the next `SetLimit`.
- **The calls** are `Items.PutItem` (`PutLimit`, for `SetLimit`), `Items.GetItem` (`GetLimit`, and the read of `Admit` and `Usage`) and `Items.DeleteItem` (`DeleteLimit`): the store port's `Put`, `Get` and `Delete`. `Items` is a separate interface from `Counter`; `atoomstore.Store` and `Memory` serve both.

### The adapter

The Go package `github.com/truvity/quota/atoomstore` serves `Counter` (and `Items`, for `ItemLimits`) from atoom's store port, pinned to atoom v0.16.0 (`github.com/truvity/atoom/store` and `common`, no `replace`). It takes the generated Connect client of `atoom.store.v1alpha1.ItemService`, so the same code runs over a socket, in process, or against any driver of the port.

| Method | Store call |
|---|---|
| `Counter.Add` | `Add`: key, delta, ceiling, `expires_at` (unset for a zero time) and `idempotency_key`. `resource_exhausted` with the reason `ceiling` is `ErrCeiling`; the answer's `counter` and `replayed` are the `AddResult` |
| `Counter.Get` | `Get`, linearizable: the item's `counter`; `not_found` is "no live counter" |
| `Items.GetItem` | `Get`, linearizable: the item's value; `not_found` is "no item" |
| `Items.PutItem` | `Transact` with **one put and no condition** |
| `Items.DeleteItem` | `Transact` with **one delete and no condition** |

- **Never a condition.** The adapter sends no `Transact` with a condition, and none with other than one write. atoom's DynamoDB driver turns a condition on a key that was not written into a `ConditionCheck` of a transaction, which needs `dynamodb:ConditionCheckItem`; the role of the product ([below](#the-role-of-the-product-over-the-table-dynamodb)) does not hold it and is not widened. One put or one delete with no condition is one conditional `PutItem` or `DeleteItem` in the driver, so the actions of the role are enough. The rule is in the code (`Store.transact` refuses such a request) and in a test that records every `TransactRequest`.
- **Errors.** `invalid_argument` is `ErrInvalid`, so no fail mode hides it; a key or an idempotency key the store would refuse is `ErrInvalid` before the call. Every other error (`unavailable`, `unimplemented`, a deadline, an unknown code) means the store did not answer, and `Admit` follows the meter's fail mode.
- **`Check` at start.** `Store.Check` asks `Capabilities` and refuses a driver that does not serve `Add` or its idempotency key; a driver that does not answer is refused too, since it may predate the key and count a repeat twice.
- **Tests.** atoom has no Go in-memory driver (`store/memory` is Rust, `store/dynamodb` needs DynamoDB), so the tests run `countertest.Run`, the contract `Memory` passes, against an in-process store written from atoom's store port document, served through a real Connect handler. The conformance of the DynamoDB driver itself is atoom's. The adapter's contract (`countertest.Run`) also runs against `store/postgres` on a local PostgreSQL in CI.
- **Decided (2026-12-10, owner): the total of a replay is the total of the first answer.** A repeat of an idempotency key answers the counter right after the key's first add, as atoom's store does, and not the counter as it is now; an add of another key between the two calls does not change it. This is the contract of every `Counter` (documented on the interface and held by `countertest`, "a replay answers the total of the first answer"), so a replayed `Decision` says what the first attempt was told. `Memory` follows atoom: it remembers the first total beside each remembered key. This is a breaking change for any implementer of `Counter`.
- **Decided (2026-12-10, owner): reads stay linearizable.** Both reads (`Counter.Get`, `Items.GetItem`) are linearizable (DynamoDB `ConsistentRead`), so that a counter just added to, and a limit just set through `ItemLimits`, are read as they are. The cost is accepted: `Usage` and `Admit` read twice as many units as an eventually consistent read would. A product's own `Limits` reads as its database does.
- **Open: where the adapter lives.** Whether `atoomstore` stays a sub-package of this module (it pulls atoom's store module and Connect into the dependencies of every user of `quota`) or moves to its own module or repository is not decided.

### The role of the product over the table (DynamoDB)

**Amended 2026-12-11:** with the customers' limits in the product's own database, the role over the counter table holds four actions, `GetItem`, `BatchGetItem`, `UpdateItem` and `PutItem`, on the table and nothing wider. It holds a fifth, `DeleteItem`, only when the product keeps its limits in this table through `ItemLimits`, and only for `DeleteLimit`. The table lists all five and says which each is for:

| Action | Used by |
|---|---|
| `GetItem` | the read of a counter (the store port's `Get`), and with `ItemLimits` of a limit |
| `BatchGetItem` | atoom's read of one key before a conditional write: in `Add`, when the update finds no item (the first add of a period); with `ItemLimits` also in every `Transact` (`SetLimit`, `DeleteLimit`) |
| `UpdateItem` | the counter's atomic add (the store port's `Add`) |
| `PutItem` | the first add of a period (the item is made by a conditional put); with `ItemLimits` also `SetLimit` |
| `DeleteItem` | `DeleteLimit` through `ItemLimits` only; **not needed when the limits are in the product's own database** |

`DeleteItem` came with the first version of [0006](0006-a-customers-limit-is-stored-beside-its-counters.md); after its amendment of 2026-12-11 the table's infrastructure change grants it only to a product that keeps its limits in this table. `BatchGetItem` was missing from the first version of this table: atoom's DynamoDB driver (v0.16.0, `store/dynamodb` `batchGet`) reads the key it is about to write with a strongly consistent `BatchGetItem` of that one key, so a role without it is refused on the first add of every period (and, with `ItemLimits`, on every limit write). It is still a point read: quota never asks for more than the key it writes. **No `Scan`, no `Query`, no `TransactWriteItems`, no `ConditionCheckItem` and no index:** every read of quota is a point read of one key, `Usage` included, the library has no call that lists, and one write with no condition is sent by the driver as a single `PutItem` or `DeleteItem`, never as a transaction.

### The role of the product over the tables (PostgreSQL)

The additional database is the product's own, in its own cluster, and is never shared with another product. Its owner role makes the schema `quota` and the tables. The service's role gets `USAGE` on the schema and `SELECT`, `INSERT`, `UPDATE` and `DELETE` on the tables. No `CREATE`, no `TRUNCATE`, and nothing outside the schema. **No grant on sequences:** the table of idempotency keys has an identity column, and the implicit `nextval` of an identity column is not permission-checked in PostgreSQL, so an insert needs no `USAGE` on its sequence. The driver's advisory locks need no grant. The adapter's contract in CI runs as a role that holds exactly these grants, so a grant that proves missing fails there. The sweeper of the driver runs as the same role and only deletes expired rows.

### Reading a counter

`Counter.Get` reads a counter's value without adding to it, for `Usage`. `Decision.Total` and `Remaining` still come with the add. The value is approximate and for admission only, and what was used is in audit's usage log ([0002](0002-admission-consumes-on-attempt.md), [0006](0006-a-customers-limit-is-stored-beside-its-counters.md)).

### Counters across a table change

- **Decided (2026-12-11): counters are dropped at a table change.** atoom's PostgreSQL driver migrates no data: tables of another version are refused, and the store's data must be made again. Counters are derived and approximate, so the product's migration drops the schema and makes it again for the new version, and the counters start from zero. Customers' limits are not in these tables: they are the product's data in its main database ([0006](0006-a-customers-limit-is-stored-beside-its-counters.md), as the owner amended it on 2026-12-11), so a table change loses no limit and needs no export. This closes the open point that earlier stood here. A product that has not yet moved its limits and still stores them in these tables (see "Limit items") exports them first.

## Consequences

- A failed store call is the fail mode's business ([0002](0002-admission-consumes-on-attempt.md)); the table's throttling is a failed store call.
- The counters are cheap to inspect and to drop: they are derived from attempts, and the usage log is the evidence.
- Two products have two stores: two DynamoDB tables, or two additional databases, each in its product's own cluster.
- On PostgreSQL the counters are in the additional database's backups, and the product's migration owns the tables. The product's main database holds its limits and is not touched.

## Roads not taken

- **A shared table or service for all products.** Blast radius of every product and tenant, noisy neighbours, a leading-keys IAM rule to keep prefixes apart, and a service that is a single point of failure.
- **Redis.** A second store with no durability story that the products already run; atoom's port has the primitive.
- **Sharded counters for throughput.** The ceiling is exact only on one item. A chunked pre-allocation (a caller takes a block of units) is possible later and belongs in atoom.
- **A key per day under a month's ceiling.** A month is one key, and a day's ceiling is its own meter.
- **The service makes its own tables (`EnsureSchema`).** It needs `CREATE` on the database for the service's role, which the products' database roles do not grant; the migration that already owns the product's schemas makes them instead.
