# 0002. Admission consumes on attempt

Status: accepted, 2026-12-10

## Context

The check must hold under a burst: eight concurrent creates at 99 of 100 admit exactly one. A read of the counter followed by a write cannot do it. It must also hold under retries: a client that times out and sends the same operation again must not use two units. And a product must know what to answer when the counter store is down.

A fuller design is possible: reserve units before the action, commit them when it succeeds and release them when it fails, with an expiry on a reservation that nobody settles. It costs a second item per operation, a second write per action, a settlement path in every product and a reaper. atoom's store port has none of it, and DynamoDB measured about a tenth of its bare throughput when a transaction also wrote an idempotency record ([sluis](https://github.com/truvity/sluis), record 0046: 91 to 149 a second, against about 1,000).

## Decision

### Admit

`Admit(ctx, AdmitRequest{Product, Scope, ScopeID, Meter, Amount, ID}) (Decision, error)` does one thing: it adds `Amount` to the counter of the request's key with the line's ceiling, and with `ID` as the idempotency key. The add is atomic and conditional, one write of the store.

- **Consume on attempt.** The unit is counted when the check passes, before the action. There is no reservation, no commit and no refund. An action that fails after its check has used its unit.
- **One id.** `ID` is the operation's id, the id of the product's usage message, made once when the operation first arrives and kept for every retry. The same `ID` asked again counts once and answers admitted, with `Replayed` set, even when the counter has since reached its ceiling. A new `ID` at the ceiling is refused.
- **The id is a canonical lower-case UUIDv7,** the form of audit's message ids (RFC 9562, section 5.7: 36 characters, lower-case hexadecimal, version 7, variant 10). `Admit` refuses anything else as a request error, an error and not a `Decision`: an upper-case, braced, URN or hyphen-less form, another version, or an opaque name. A caller that has an id of another kind makes a UUIDv7 once at the door and keeps it with the operation.
- **The period comes from the id's time, not from the clock.** The counter's period is the one the 48-bit millisecond time inside the `ID` falls in, in UTC. The clock is read for one thing only: the skew check below. So a retry that reaches `Admit` just after midnight UTC, on the id of an attempt made just before it, lands in the first attempt's counter and counts once.
- **The id's time is held to the clock, within 2 minutes.** `Admit` refuses, as a request error, an id whose time is more than `IDSkew` (2 minutes, `WithIDSkew`) ahead of or behind its clock. It is the same bound as audit's emitter holds between a message id and its record time. The bound closes two doors. An id that names the past would put an attempt into a period that is over, with room left in it. An id that names the future would put it into a period that has not begun. It also means a retry is accepted for 2 minutes either side of its id's time: that is the idempotency window of `Admit`, and a retry later than that is a request error and not a second count. A product that retries for longer widens the bound, which widens the same door.
- **A refusal is never metered.** A refused attempt writes nothing, adds nothing and carries no usage record. This is audit's rule ([audit 0007](https://github.com/truvity/audit/blob/master/docs/decisions/0007-meters.md)): a refusal by a limit is not use.
- **A refusal maps to HTTP 402.** `Decision.HTTPStatus` gives 402 for an exhausted counter. A product may answer 429 for a plan's cap where that is its language; quota names the one status.
- **The ceiling is the line's, per call.** A change of the Plan applies from the next call.

### The fail mode

The line declares what happens when the store does not answer, and there is no default ([0003](0003-the-plan-document.md)).

- **`open`:** the action is admitted and the decision is flagged (`Flagged`). Nothing is counted for it, now or later. The product records the flag and its usage message as for any action, so that the use is in audit's log.
- **`closed`:** the action is refused as unavailable (`OutcomeUnavailable`, HTTP 503). It is never reported as exhausted, because the counter did not say so.
- "Does not answer" is any error of the store other than the ceiling refusal: down, throttled, timed out. A malformed call is a fault of the caller and an error of `Admit` (among them an id that is not a UUIDv7 or is outside the skew), and no fail mode covers it. A cancelled context is the caller's and returns its error.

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
