# 0001. Purpose, scope and neighbours

Status: accepted, 2026-12-10. Amended 2026-12-10 (owner decision): a Plan is not signed ([0003](0003-the-plan-document.md)). Amended 2026-12-11: the ids follow audit record 0035. Amended 2026-12-11 (owner decision): sluis has no quota limits; the sluis row of the neighbours table and step 4 of the plan are withdrawn (see the note under the table). Amended 2026-12-15 (owner decision): metering the issuance of workload tokens, if it comes, is audit usage through a meter, not quota (see the note under the neighbours table). Partly superseded by [0011](0011-quota-service.md): a product's project may run quota as a service of its own, with still no central server and no shared table.

## Context

A product that sells by use, or that must cap what a customer can do, needs a check before the action: has this customer used up what the product allows in this period? [audit](https://github.com/truvity/audit) records what was used and never blocks an action it does not need to ([audit 0001](https://github.com/truvity/audit/blob/master/docs/decisions/0001-purpose-scope-and-neighbours.md)): a record is written with or after the action, and a burst of calls passes a ceiling long before the log shows it. audit says that a limit check is not its work, and that the check belongs next to the product.

[atoom](https://github.com/truvity/atoom) has the primitive: its store port's `Add` adds to a counter in one conditional write and refuses at a ceiling. What is missing is the small layer on top of it that every product would otherwise write for itself: a declared limit, a period, a key, an idempotency rule, a fail mode and an answer the product can map to an HTTP status.

## Decision

- **quota is a library that a product links, and a repository of design for it.** It decides, before an action, whether the action fits under a ceiling for a customer or an organization in a calendar period, and it counts the action when it does. The check is one atomic add ([0002](0002-admission-consumes-on-attempt.md)).
- **quota is a sibling of audit and is built on atoom.** The counter store is atoom's store port, one DynamoDB table per project ([0004](0004-counter-keys-and-store.md)). The default limits are a Plan, a document per product that is trusted by its delivery path and is not signed ([0003](0003-the-plan-document.md)), and a customer's own limit is an item in the same table ([0006](0006-a-customers-limit-is-stored-beside-its-counters.md)).
- **quota is generic.** The words in it are meter, scope, period, ceiling, plan and product. It names no product's feature.
- **The meters are audit's.** A line of a Plan names a meter that an audit `Meter` document declares, so that the unit a product limits is the unit it records. quota does not declare meters.

### What quota is not

- **Not billing.** quota holds no price, no plan name for a customer, no balance and no invoice, and it is not the truth of an invoice. A counter says how many units this check admitted, not what was used and not what is owed. What was used is audit's usage log, and what is owed is the product's own bill.
- **Not a ledger.** A product that sells prepaid lots with their own order of use and expiry keeps a ledger in its own database and its own transaction. quota serves ceilings without money: a count per period against a limit.
- **Not a rate limiter.** A count per calendar month or day, not a rate per second.
- **Not a service.** There is no central quota server and no shared table. A product's project runs the library against its own store, so that the failure of one project's store reaches that project only.
- **Not an identity or authorization check.** Who may call is the identity provider's and the product's policy. quota is asked after that, with ids the product already has.
- **Not an emitter.** quota records nothing in audit. The product makes the operation id it passes to `Admit` once, at the start of the operation. For a short action done inside the request it can be the id of the product's usage message too. For an action finished later through an outbox, the message id is made when the message is built, and the operation id travels in the usage event as `data.request_id` ([audit 0035](https://github.com/truvity/audit/blob/master/docs/decisions/0035-the-message-id-is-made-when-the-message-is-built.md), [0002](0002-admission-consumes-on-attempt.md)).

### Neighbours

| Neighbour | Relation |
|---|---|
| atoom | quota is a consumer: the store port, its DynamoDB driver and its memory driver for tests. atoom adds an idempotency key to `Add`, which quota needs ([0004](0004-counter-keys-and-store.md)). |
| audit | A sibling. audit records usage with an idempotency key, and quota counts attempts with one. The operation id is the usage message id only for a short action done inside the request; otherwise it travels in the usage event as `data.request_id`. Invoices come from audit's usage log, never from quota's counters, which are approximate and for admission only ([0002](0002-admission-consumes-on-attempt.md)). |
| sluis | The identity product. It limits its own operations and may use quota for them (step 4). It is not on the request path of other products and does not hold their counters. |

Note (2026-12-11): the sluis row above is withdrawn; the text is kept as accepted. sluis has no quota limits: its operations are held back by rate limits (Cloudflare's WAF at the edge, then entry's token buckets) and policy caps on mints, never by a count of use per customer or product ([sluis 0067](https://github.com/truvity/sluis/blob/main/docs/decisions/0067-sluis-has-no-quota-limits-its-operations-are-held-back-by-rate-limits-and-policy-caps-only-and-a-product-checks-its-own-quota.md)). It does not use quota, and step 4 of [the plan](../plan.md) is withdrawn. A product checks its own quota.
| Products | Link quota, publish a Plan, pass an operation id, and map a refusal to their answer. A product with a ledger of its own may keep it and use quota for ceilings only. |

Note (2026-12-15): metering the issuance of workload tokens, if it comes, is audit usage through a meter, not quota.

### Status of the work

Step 1 of [the plan](../plan.md) is built in this repository. Each record says what is built and what is planned.

## Consequences

- A product adopts quota by linking the package, publishing a Plan and calling `Admit` before the work. It writes no counter logic.
- The size of quota stays small: no meter declaration, no emitter, no money, no server.
- A refused attempt costs one store call and writes nothing, so a hot refusal does not grow a log.

## Roads not taken

- **Make quota a part of audit's emitter.** audit would own a hot path and not only evidence, and its public promise ("not a limit check") would change. A sibling package keeps audit's scope.
- **A shared quota service.** A hop and a single point of failure on every paid action of every product, with a caller-identity problem of its own, and one table for every tenant's counters.
- **A part of sluis.** The products' API calls do not pass through the identity product, so it cannot be their check.
- **Leave the check to each product.** Each would write the same race, the same retry rule and the same fail-mode question again.
