# 0006. A customer's limit is stored beside its counters

Status: accepted, 2026-12-10. Amended 2026-12-10 (owner decision): a Plan is not signed ([0003](0003-the-plan-document.md)); the mentions of a signed Plan are changed to Plan

## Context

A Plan gives every customer of a product the same ceiling per meter ([0003](0003-the-plan-document.md)). A product that sells tiers, grants an exception or blocks a customer needs a ceiling per customer. [0003](0003-the-plan-document.md) left it open: one Plan per tier, or an overrides table.

Two facts frame the choice. The product's own plan data (which tier a customer bought, what an administrator granted) is the truth and stays the product's: quota holds no plan name, price or balance ([0001](0001-purpose-scope-and-neighbours.md)). And `Admit` is on the path of every paid action, so whatever it reads for a limit must be one point read from the store it already uses, and its role over that store is narrow (GetItem, UpdateItem, PutItem, [0004](0004-counter-keys-and-store.md)).

Each product also shows its customers' current quotas in its own admin panel, and that panel needs a read.

## Decision

- **A customer's limit is an item in the same per-project table as its counters,** written and read through the library, which the product uses to query and update limits. The product pushes a limit into the table when its own data changes (for example on a payment provider's subscription event); the product's data stays the source of truth, and the table holds a copy that `Admit` can read in one call.
- **The key** is `limit/<product>/<scope>/<scope-id>/<meter>`, for example `limit/url-shortener/customer/cust-1/links.created` ([0004](0004-counter-keys-and-store.md) has the layout). It has five parts and a counter key has four, and no part holds a slash, so the two never meet.
- **The value** is a small JSON object: `ceiling` (an integer, 0 to 2^53-1), `updated_at` (the time of the write) and an optional `valid_from`. **It has no time to live:** it stays until it is replaced or deleted.
- **The API on `Quota`:**
  - `SetLimit(ctx, SetLimitRequest{Product, Scope, ScopeID, Meter, Ceiling, ValidFrom})`: one `PutItem`. Last write wins. It validates that the product has a Plan, that the meter is in it, and that the scope is the line's; the same checks as `Admit`.
  - `GetLimit(ctx, LimitRequest{Product, Scope, ScopeID, Meter}) (Limit, bool, error)`: one `GetItem`, never from the cache.
  - `DeleteLimit(ctx, LimitRequest{...})`: one `DeleteItem`. The customer is back on the default; deleting what is not there is not an error.
  - A failure of the store on these calls is an error to the caller, and no fail mode applies: the caller learns that the write failed and retries.
- **The Plan's ceiling is the default ceiling.** The member keeps its name, `ceiling`, so a Plan document does not change shape. It is the ceiling of a customer that has no limit in force. **A default of 0 means no access without a limit:** a customer needs a `SetLimit` to use the meter.
- **`Admit` reads the limit and then adds.** The ceiling is the customer's stored limit if one is in force, else the default; one `GetItem`, then the atomic `Add` with that ceiling. `Decision` says which: `Ceiling` and `LimitSource` (`customer` or `default`).
  - **`valid_from`** is optional and in the clock of the reader. Before it the limit counts as absent, so the default applies, and not the limit the customer had before: a write replaces the stored limit whole. A product that wants the old limit until a date writes the new limit at that date, as the subscription event does.
  - **A store error on the read** follows the meter's fail mode like any store error ([0002](0002-admission-consumes-on-attempt.md)): `closed` refuses as unavailable, `open` admits with the flag, and nothing is counted. A stored limit that cannot be decoded is the same as a store that does not answer, so a damaged item cannot silently raise or drop a ceiling.
  - **A cache is optional.** `WithLimitCache(ttl)` keeps limits, and the absence of one, in the process for a short time, and is off by default. A limit set or deleted through the same `Quota` is forgotten at once; one changed by another process is seen within `ttl`, so a lowered ceiling is enforced `ttl` late at most. The cache is bounded and never holds a failure.
  - **The cost** of an `Admit` is one read more than before. A hot meter that cannot afford it turns the cache on.
- **A ceiling lowered below the counter refuses.** The counter is not touched by a limit. The next `Admit` finds the counter above the ceiling and is refused; `Usage` shows `Used` above `Ceiling` until the period ends. A retry of an operation that was admitted earlier still replays.
- **`Usage` is the read for the admin panel.** `Usage(ctx, UsageRequest{Product, Scope, ScopeID, At})` returns, for each meter of the Plan with that scope, ordered by name: `Meter`, `Period` (the key), `Used` (the counter, 0 if absent), `Ceiling`, `LimitSource`, `ResetsAt` and `Approximate`, always true. `At` picks the period and defaults to now.
  - **Point reads only:** one `Get` of the counter and one `GetItem` of the limit per meter. Never a scan or a query, because the product's role has neither.
  - **The numbers are live and approximate.** A counter is for admission only ([0002](0002-admission-consumes-on-attempt.md)). The panel labels them approximate, and a bill is built from [audit's](https://github.com/truvity/audit) usage log and never from here.
  - **No fail mode:** a store error is an error of the call, and the panel shows it.
- **The `Counter` interface grows by four calls,** all single-key: `Get`, `PutItem`, `GetItem` and `DeleteItem`. They map to atoom's store port `Get`, `Put` and `Delete` on the same table. `Memory` implements them.

## Consequences

- A product changes a customer's ceiling with a call, not a release. The Plan still carries every default, the periods, scopes and fail modes, and a change of those stays a reviewed change ([0003](0003-the-plan-document.md)).
- **The table's role needs `DeleteItem`,** beside GetItem, UpdateItem and PutItem ([0004](0004-counter-keys-and-store.md)), and only for `DeleteLimit`. A deployment that will not grant it can set a limit and cannot delete one.
- Whoever holds the product's role can raise a customer's limit. That is the same trust as writing a counter, and no wider than the role already is. A limit is not signed, and is not a record of who changed it: the product's own log is where a change is recorded.
- A limit is stored per customer and meter, so a product with many customers has many small items, with no expiry. A customer that leaves is the product's to delete.
- A drift between the product's data and the table (a missed event) is the product's to repair: it pushes the limit again, which is idempotent. quota does not reconcile.

## Roads not taken

- **A callback into the product.** `Admit` asks the product for the customer's limit. A product in Go could pass a function, but a JVM product behind the sidecar ([0005](0005-polyglot-sidecar.md)) would need the sidecar to call back into the JVM, a reverse call over the socket on the path of every action, with a second failure mode and a deadlock to avoid. And the admin panel would need the same call for every meter.
- **Joins in the product for the admin view.** The product reads its own plan data and joins it with counters it reads from the store. Every product would write the join, with its own idea of the period and the key, and the numbers that the panel and `Admit` use could differ.
- **Per-customer overrides in the Plan.** A change per customer would be a reviewed release for what is a business event; a Plan with thousands of customers is not a configuration document, and a subscription event would have to wait for a release.
- **One Plan per tier.** Still possible on top: a product that has few tiers can use one Plan per tier and choose by customer, but quota holds one Plan per product, and the choice is a customer attribute that the product must carry into every call. A stored limit needs no such choice.
- **A tombstone instead of `DeleteItem`.** `DeleteLimit` could write an item that means no limit, and the role would need no new action. It leaves an item for every customer that ever had a limit and makes `GetLimit` lie about what is there. Not taken; one more action on the role is the smaller cost.
- **A scan for the admin panel.** A listing of every customer with a limit is a scan, which the role does not have and a large table should not serve. The panel asks about one customer at a time; a product that wants a list keeps one in its own data, where the limits come from.
- **A rename of `ceiling` in the Plan to `default_ceiling`.** Clearer, and it changes the document's shape for a name. Not taken: the document says `ceiling`, and this record says what it means.

## Open

- **Open: the order of two writers.** `SetLimit` is last write wins. Two events for one customer that arrive out of order write the older one last. A product that cares orders them itself (by its event's own time). A conditional write on `updated_at` would need an atoom call with a condition on a value; not planned.
