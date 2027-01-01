# The architecture in pictures

quota answers before the work: may this customer do one more? [audit](https://github.com/truvity/audit) writes down after the work: what happened, and what was used. This page shows how quota runs, one picture for each use case.

![A product asks quota before the work, does the work only after a yes, and then records the use with audit.](architecture/overview.svg)

1. The product asks quota before the work. quota counts one more, or refuses at the limit.
2. The product does the work only after a yes.
3. The product records the use with audit. Bills are built from audit's usage log, never from quota's counters.

quota and audit do not call each other. A product installs what it needs: one of the two, or both.

**How to read the pictures.** Yellow is quota, green is audit, pink is an [atoom](https://atoom.id) driver, white is everything else. The numbers are the steps written under the picture. Dimmed parts take no part in that case.

## Who does what

| Part | Where it runs | Its job | State |
| --- | --- | --- | --- |
| Product | Your program | Asks before the work. Does the work only after a yes. Records the use after it. | |
| quota library | Inside a product written in Go | Counts and answers yes or no. It cannot prove later what was used: that is audit's job. | Released |
| `quota-sidecar` | A Go program in the pod of a product that is not in Go | Serves the quota calls and audit's emit calls on a local UNIX socket ([record 0008](decisions/0008-the-sidecars-deployment-shape.md)). It cannot record an event that names a person: the emit call refuses it. | Released |
| Store driver | Inside a Go product, or beside the sidecar | Reaches the counter store through atoom's store port. | Released (atoom) |
| Counter store | A database that the product's project owns | Holds what each customer used in the current period. | |
| Product's database | The product | Holds each customer's own limit, for a Go product. The sidecar keeps limits beside the counters. | |
| Emitter, `audit-writer`, `audit-seal` | audit | Record the use after the work ([audit](https://github.com/truvity/audit)). | Released |

## The store

quota knows only atoom's [store port](https://github.com/truvity/atoom/blob/master/store/docs/store-port.md). The engine behind the port can be PostgreSQL, DynamoDB or rqlite, and an in-memory store serves tests. In the pictures this is "any store".

- Today CI runs quota's counter contract against PostgreSQL.
- The contract also passes on rqlite, through the driver of atoom v0.45.0. That test is run by hand (`just test-rqlite`), not in CI yet.

## Quota and audit together

### Limited and billed

The full path of one paid action. **State: Released.**

![A Go product asks quota, which counts in the store, then sends a usage record through a queue to audit-writer, which has audit-seal seal it and writes the usage log.](architecture/limited-and-billed.svg)

1. **Product:** asks the quota library inside it: may this customer do one more?
2. **quota library:** adds one to the customer's counter, and refuses at the limit, in one write.
3. **Product:** does the work.
4. **Product:** sends one usage record to the queue with the emitter library. If the queue does not take it, the call fails.
5. **audit-writer:** takes it, checks it and drops a repeat.
6. **audit-seal:** seals it with the customer's key.
7. **audit-writer:** writes the use to the usage log and the event to the audit log.

Only the product knows whether the work was done, so it asks first and records after. A product that is not in Go does both through `quota-sidecar`. A bill is built from the usage log. The part of audit that reads the log for a bill is not released yet. [audit's page](https://github.com/truvity/audit/blob/master/docs/how-it-works.md) shows what happens after the queue.

## Quota: limits

The cases below show a product written in Go, except the first. A product that is not in Go makes the same calls to its `quota-sidecar`.

### May this customer do one more?

The question before every paid action, from a product that is not in Go. **State: Released.**

![A product that is not in Go asks quota-sidecar over a local socket in its pod. The sidecar counts in the counter store through a driver.](architecture/one-more.svg)

1. **Product:** asks `quota-sidecar` over a local socket, before the work, with an id for this piece of work.
2. **quota-sidecar:** sends one add with a ceiling to the store driver.
3. **Counter store:** adds one if the limit allows it, in one write. Two requests at once cannot both take the last place.
4. **Product:** does the work if the answer is yes. If it asks again with the same id, quota counts it once.

A repeat counts once while the id is at most one hour old and the counter still remembers it ([record 0002](decisions/0002-admission-consumes-on-attempt.md)). When a client chooses the id, bind it to the content of the work first ([how](integrating.md#one-id-counts-for-one-piece-of-work)). No generated client for a language other than Go is built.

### A Go product asks itself

quota built into the product, as in [url-shortener](https://github.com/truvity/url-shortener). **State: Released.**

![A Go product calls the quota library inside it, which reads the customer's limit from the product's database and counts in the counter store.](architecture/go-asks.svg)

1. **Product:** asks the quota library inside it. There is no network step to another service.
2. **quota library:** reads the customer's own limit from the product's database. Without one, the default in the Plan counts.
3. **quota library:** adds one to the counter and compares, in one write.

### The limit is reached

100 of 100 are used. **State: Released.**

![A Go product asks, the counter store refuses the add at the ceiling, and the product refuses the customer.](architecture/limit-reached.svg)

1. **Product:** asks, as always.
2. **Counter store:** refuses the add at the ceiling. The counter does not move.
3. **quota library:** answers "exhausted", with status 402.
4. **Product:** refuses the customer. No work is done, so there is no use to record and nothing to bill.

### How much is left?

For a page that the customer or support sees. **State: Released.**

![An admin tool asks the product, which reads limits from its database and counters from the counter store through the quota library.](architecture/how-much-left.svg)

1. **Admin tool or page:** asks the product for the standing of one customer.
2. **Product:** calls `Usage`, if its rules allow that caller.
3. **quota library:** reads the customer's limits.
4. **quota library:** reads the counters. Nothing changes.
5. **Answer:** for each meter the used amount, the limit, where the limit came from and when the period ends. It is marked approximate.

### Change a customer's limit

A customer buys a bigger tariff. **State: Released.**

![An admin tool asks the product to change a limit. The quota library stores it in the product's database, and the product reports the change to audit.](architecture/change-limit.svg)

1. **Admin tool:** tells the product that this customer has a new limit.
2. **Product:** calls `SetLimit`. Its rules decide who may do this.
3. **quota library:** stores the limit in the product's database. It applies from the next question. Another process that has the limit cache on sees it when the cache entry expires.
4. **Product:** reports to audit who changed what.
5. **If the limit is removed** (`DeleteLimit`): the default in the Plan counts again.

Through `quota-sidecar` the limit is stored beside the counters.

### The counter store does not answer

The Plan says what happens. **State: Released.**

![A Go product asks, the counter store does not answer, and the fail mode of the meter decides whether the work runs.](architecture/store-down.svg)

1. **Product:** asks.
2. **Counter store:** does not answer.
3. **Meter fails closed:** quota answers "unavailable" (503) and the product refuses the work. Use this for things that cost money.
4. **Meter fails open:** quota admits the action and marks the answer. Nothing is counted, now or later. Use this for things that are cheap.

Each line of the Plan declares its fail mode. There is no default. If `quota-sidecar` itself does not answer, the product gets no decision and must choose on its own.

## Not built

A quota service that runs outside the product's pods, for products to call over the network, is not built and not decided. Today quota is a library in a Go product and a sidecar for the others.

audit builds a receiver, `audit-receiver`, that runs outside the product's pods and takes the usage reports of products that are not in Go or Rust. It is planned, not released. Until then the emit service of `quota-sidecar` takes them. The quota calls of the sidecar are not affected ([the plan](plan.md)).

## About these pictures

[`architecture/generate.py`](architecture/generate.py) writes the SVG files. It needs Python and nothing else: `python3 docs/architecture/generate.py`. Change a picture there, never in the SVG, and keep the numbers of the steps here the same.

## Read next

- [How audit works, case by case](https://github.com/truvity/audit/blob/master/docs/how-it-works.md): the same kind of pictures for audit's side
- [Integrating quota into a Go service](integrating.md)
- [The quota block](quota-block.md): the contract and its rules
- [Decision records](decisions/README.md)
- [The plan](plan.md)
