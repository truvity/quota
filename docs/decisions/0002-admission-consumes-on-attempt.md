# 0002. Admission consumes on attempt

Status: accepted, 2026-12-10. Amended 2026-12-10: `IDMaxAge` defaults to 1 hour, and a late retry replays only while its key is among the counter's last N keys (see "The id's time is held to the clock"). Amended 2026-12-11: the ids follow audit record 0035. Amended 2027-01-02: "nothing is counted for it" under "The fail mode" does not always hold; an add that reached the store may be counted, as [0011](0011-quota-service.md#what-the-product-does) says.

## Context

The check must hold under a burst: eight concurrent creates at 99 of 100 admit exactly one. A read of the counter followed by a write cannot do it. It must also hold under retries: a client that times out and sends the same operation again must not use two units. And a product must know what to answer when the counter store is down.

A fuller design is possible: reserve units before the action, commit them when it succeeds and release them when it fails, with an expiry on a reservation that nobody settles. It costs a second item per operation, a second write per action, a settlement path in every product and a reaper. atoom's store port has none of it, and DynamoDB measured about a tenth of its bare throughput when a transaction also wrote an idempotency record ([sluis](https://github.com/truvity/sluis), record 0046: 91 to 149 a second, against about 1,000).

## Decision

### Admit

`Admit(ctx, AdmitRequest{Product, Scope, ScopeID, Meter, Amount, ID}) (Decision, error)` does one thing: it adds `Amount` to the counter of the request's key with the line's ceiling, and with `ID` as the idempotency key. The add is atomic and conditional, one write of the store.

- **Consume on attempt.** The unit is counted when the check passes, before the action. There is no reservation, no commit and no refund. An action that fails after its check has used its unit.
- **One id.** `ID` is the operation's id. The product makes it once, at the start of the operation, and reuses it on every retry. It is the usage message's id only for a short action done inside the request; for an action finished later through an outbox the message id is made when the message is built, and the operation id travels in the usage event as `data.request_id` ([audit 0035](https://github.com/truvity/audit/blob/master/docs/decisions/0035-the-message-id-is-made-when-the-message-is-built.md)). The same `ID` asked again counts once and answers admitted, with `Replayed` set, even when the counter has since reached its ceiling. A new `ID` at the ceiling is refused.
- **The id is a canonical lower-case UUIDv7,** the form of audit's message ids (RFC 9562, section 5.7: 36 characters, lower-case hexadecimal, version 7, variant 10). `Admit` refuses anything else as a request error, an error and not a `Decision`: an upper-case, braced, URN or hyphen-less form, another version, or an opaque name. A caller that has an id of another kind makes a UUIDv7 once at the door and keeps it with the operation.
- **The period comes from the id's time, not from the clock.** The counter's period is the one the 48-bit millisecond time inside the `ID` falls in, in UTC. The clock is read for one thing only: the skew check below. So a retry that reaches `Admit` just after midnight UTC, on the id of an attempt made just before it, lands in the first attempt's counter and counts once.
- **The id's time is held to the clock by two bounds, one for each side.**
  - **Ahead: at most `IDSkew`, 2 minutes** (`WithIDSkew`). The allowance for two clocks that disagree, and the same bound as audit's emitter holds between a message id and its record time. An id further ahead is a request error, because it would put an attempt into a period that has not begun.
  - **Behind: at most `IDMaxAge`, 1 hour by default** (`DefaultIDMaxAge`, `WithIDMaxAge`). `New` refuses an `IDMaxAge` that is not above zero or is above the margin ([0004](0004-counter-keys-and-store.md)): the counter that remembers an id lives until the end of the id's period plus the margin, so an id younger than the margin has its counter still there. When the margin is set below an hour, the default `IDMaxAge` follows it.
  - **A late retry replays, while its key is still remembered.** A retry of an operation, a queue worker's for instance, that reaches `Admit` after 5 minutes or 50 minutes, on the id it was given, gets the original decision back: admitted with `Replayed`, counted once. Two limits bound this. Past `IDMaxAge` the id is a request error, and not a second count. And the counter remembers only its last N idempotency keys (atoom's store port, record 0044: 128 by default), evicting the oldest, and it never refuses an add because the key set is full: so a retry whose key has been evicted by N later operations on the same counter **counts again**. That is accepted: counters are approximate and for admission only (see "What a counter is" below), the error is on the safe side for a ceiling, and it is bounded by the operations that reach one counter inside `IDMaxAge`. This is why the default is an hour and not the margin: a long bound promises a replay that a busy counter's last 128 keys cannot keep.
  - **The price of a long past bound.** An id that is new but names a time up to `IDMaxAge` back is indistinguishable from a retry, and counts in the period of its own time, if that counter still has room. A caller that makes its ids when the operation arrives never meets this. A product that wants a tighter bound sets `WithIDMaxAge`.
- **A refusal is never metered.** A refused attempt writes nothing, adds nothing and carries no usage record. This is audit's rule ([audit 0007](https://github.com/truvity/audit/blob/master/docs/decisions/0007-meters.md)): a refusal by a limit is not use.
- **A refusal maps to HTTP 402.** `Decision.HTTPStatus` gives 402 for an exhausted counter. A product may answer 429 for a plan's cap where that is its language; quota names the one status.
- **The ceiling is read per call.** It is the customer's stored limit if there is one in force, else the line's default ceiling ([0006](0006-a-customers-limit-is-stored-beside-its-counters.md)). A change of the Plan or of a limit applies from the next call.

### The fail mode

The line declares what happens when the store does not answer, and there is no default ([0003](0003-the-plan-document.md)).

- **`open`:** the action is admitted and the decision is flagged (`Flagged`). Nothing is counted for it, now or later. The product records the flag and its usage message as for any action, so that the use is in audit's log.
- **`closed`:** the action is refused as unavailable (`OutcomeUnavailable`, HTTP 503). It is never reported as exhausted, because the counter did not say so.
- "Does not answer" is any error of the store other than the ceiling refusal: down, throttled, timed out. A malformed call is a fault of the caller and an error of `Admit` (among them an id that is not a UUIDv7, is more than 2 minutes ahead of the clock or is older than `IDMaxAge`), and no fail mode covers it. A cancelled context is the caller's and returns its error.

### What a counter is

- **Approximate and for admission only.** A counter says how many units `Admit` let through under this key, and nothing else. A unit wasted by a crash or a failed action is in it. A unit admitted with `fail: open` while the store was down is not.
- **It resets each period, by key.** The period is in the key ([0004](0004-counter-keys-and-store.md)), so a new period is a new counter that starts at 0, and the old one leaves with its time to live. Nothing resets, lowers or sets a counter.
- **Invoices come from audit's usage log, never from counters.** What was used is in the usage log ([audit 0007](https://github.com/truvity/audit/blob/master/docs/decisions/0007-meters.md)), and what is owed is the product's own bill. A product that bills must not read a counter for it.

### What consume on attempt costs, and why it is acceptable

- **A crash between the check and the action wastes a unit.** So does a failed action. The counter errs high, never low, which is the safe direction for a ceiling. The loss is bounded by the actions in flight at the crash.
- **A retry across a period boundary counts once,** because the period is the id's and the idempotency key is kept per counter: both attempts name the same counter.
- **Over-count and under-count are not corrected.** A counter is approximate, and nothing adjusts it: see "What a counter is" above.

## Consequences

- One store call per paid action, and none that writes more than one item.
- Concurrency is the store's: the add is conditional, and the memory driver proves it in this repository's tests with 1,000 callers.
- A product with a non-undoable effect (a vendor charged per call) wants the unit counted before the call. This is that.
- A product that needs a refund, or a pool of lots with priorities and expiry, does not fit here and keeps its own ledger ([0001](0001-purpose-scope-and-neighbours.md)).

## Roads not taken

- **A reconciler.** A consumer of audit's usage log that totals the units of each key and period and corrects the counters, for the over-count that consume on attempt leaves and for the units admitted with `fail: open`. Not taken. It needs a way to lower or set a counter, which atoom's `Add` does not have (a counter only grows), a consumer to run and watch, and a stream from audit's writer that is only planned. And it buys little: the error is bounded (the actions in flight at a crash, the outage of a store that fails open), it is on the safe side for a ceiling, it ends with the period, and no invoice reads a counter.

- **Reserve, commit and release with a time to live.** Exact, and the right shape for money. It doubles the writes, needs a reaper and a verb in every product, and quota does not sell anything. It can be added as a second call beside `Admit` if a product without a ledger needs it, and `Admit` stays as it is.
- **Refund on failure.** A refund needs a signed delta and a floor in atom, and a product that calls it on every error path. It would make a crash window larger than the failure it mends: a refund lost to a crash is a unit that was spent, and a duplicated refund is a unit that was never spent.
- **Check and count in two steps.** Races.
- **Enforce after the fact from the log.** A burst passes the ceiling before the log shows it. This is the reason audit does not block.
- **The emitter blocks.** The emitter waits for a transport acknowledgement, keeps no state, and runs with the action. Blocking before the action is a different call on shared state, which is this one.
