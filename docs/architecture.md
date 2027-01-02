# The architecture in pictures

quota answers before the work: may this customer do one more? [audit](https://github.com/truvity/audit) writes down after the work: what happened, and what was used. This page shows how quota runs, one picture for each use case.

**The normal way is a `quota-service` asked over the network, released in v0.8.0** ([record 0011](decisions/0011-quota-service.md)). It has not run in a cluster yet. `audit-receiver`, and the same server inside a program, are planned. The library and the sidecar are [older ways](#older-ways-supported-until-the-last-user-has-moved).

**How to read the pictures.** A dashed part is planned and not released. A solid part is released, or it is your own. Yellow is quota, green is audit, pink is an [atoom](https://atoom.id) driver, white is everything else. The numbers are the steps written under the picture. Dimmed parts take no part in that case. A part with a dashed outline in the highlight colour and the words "no answer" is the one that fails.

## The normal way

**State: quota's part released in v0.8.0; `audit-receiver` planned.**

![A product asks its own quota-service before the work, which counts in the store through a driver. After the work the product reports the use to audit-receiver, which is planned, in front of audit's queue and audit-writer.](architecture/overview-with-audit.svg)

1. Before the work, the product's thin client asks `quota-service`. It counts one more, or refuses at the limit.
2. The product does the work only after a yes.
3. After the work, the product reports the use through a thin client to `audit-receiver`, which is in front of audit's queue. Bills are built from audit's usage log, never from quota's counters.

Until `audit-receiver` is released, a product sends its usage report as before, with audit's emitter library or the sidecar's emit service.

Each product has its own `quota-service`, in at least two copies. One never serves several products. quota and `audit-receiver` do not call each other. A product installs what it needs: one of the two, or both. The service needs Kubernetes, because its sign-in needs a token that Kubernetes issues. Elsewhere a program will run [the same server inside itself](decisions/0011-quota-service.md#a-program-without-a-network-service), and ask it with the same thin client; that is planned.

## Who does what

| Part | Where it runs | Its job | State |
| --- | --- | --- | --- |
| Product | Your program | Asks before the work. Does the work only after a yes. Reports the use after it. | Yours |
| Thin client | Inside the product | Asks over the network, with a short time limit. Does what the product wrote down when there is no answer. | Released (v0.8.0) |
| `quota-service` | Beside its product, at least two copies | Checks the caller, counts, and keeps the customers' limits. | Released (v0.8.0) |
| Store driver | Beside `quota-service` (one for counters, one for limits), beside the sidecar, or inside a Go product | Reaches the store through atoom's store port. | Released (atoom) |
| Store | A database that the product's project owns | Holds what each customer used in the current period. | Yours |
| Table of limits | In the store of `quota-service`, beside the counters | Holds each customer's own limit. Only `quota-service` writes it. | Released (v0.8.0) |
| quota library | Inside a product written in Go | Counts and answers yes or no. It cannot prove later what was used: that is audit's job. | Released, [older way](#older-ways-supported-until-the-last-user-has-moved) |
| `quota-sidecar` | A Go program in the pod of a product that is not in Go | Serves the quota calls and audit's emit calls on a local UNIX socket ([record 0008](decisions/0008-the-sidecars-deployment-shape.md)). | Released, [older way](#older-ways-supported-until-the-last-user-has-moved) |
| Product's database | The product | Holds each customer's own limit, for a product with the library. | Yours |
| `audit-receiver` | In front of audit's queue | Takes the usage reports of every product ([audit's record 0052](https://github.com/truvity/audit/blob/master/docs/decisions/0052-audit-receiver-the-service-every-product-reports-to.md)). | Planned |
| Queue, `audit-writer` | audit | Keep and write the record ([audit](https://github.com/truvity/audit)). | Released |

## The normal way, case by case

### Limited and billed

The full path of one paid action. **State: quota's part released in v0.8.0; `audit-receiver` planned.**

![A product asks quota-service, which reads the limit and counts in the store. The product does the work, then reports it to audit-receiver, which is planned and puts it on the queue for audit-writer.](architecture/limited-and-billed.svg)

1. **Product:** asks `quota-service`, with an id for this piece of work and its workload token.
2. **quota-service:** checks the token and that the caller has the right `spend`.
3. **quota-service:** reads the customer's limit from its own table. Without one, the default in the Plan counts.
4. **quota-service:** adds one to the customer's counter, and refuses at the limit, in one write.
5. **Product:** does the work, only after `ADMITTED`.
6. **Product:** reports the use to `audit-receiver`.
7. **audit-receiver:** puts the report on audit's queue.
8. **audit-writer:** writes it to the logs.

Only the product knows whether the work was done, so it asks first and reports after. quota's id and the message id of the audit event are two ids, and the event names quota's id in its `request_id`. [audit's page](https://github.com/truvity/audit/blob/master/docs/how-it-works.md) shows what happens after the queue.

### May this customer do one more?

The question before every paid action, in any language. **State: released in v0.8.0.** The thin client is in Go; a program in another language calls the [contract](quota-block.md) and follows [the client's rules](../client/testdata/README.md) itself.

![A product asks quota-service, which checks the caller, reads the customer's limit and adds one to the counter.](architecture/one-more.svg)

1. **Product:** asks, before the work, with an id for this piece of work. The whole question has 0.5 seconds.
2. **quota-service:** checks the caller. A caller that is not listed is refused before its message is read. A request for another product than the service's own is refused.
3. **quota-service:** reads the customer's limit, or takes the default in the Plan.
4. **Store:** adds one if the limit allows it, in one write. Two copies of the service cannot admit more than one could.
5. **Product:** does the work if the answer is `ADMITTED`.

A repeat with the same id gets the first answer back and is counted once, while the id is not older than an hour and the store still remembers it ([record 0002](decisions/0002-admission-consumes-on-attempt.md)). When a client chooses the id, bind it to the content of the work first ([how](integrating.md#one-id-counts-for-one-piece-of-work)).

### The limit is reached

100 of 100 are used. **State: released in v0.8.0.**

![The store refuses the add at the limit, quota-service answers exhausted, and the product refuses the customer.](architecture/limit-reached.svg)

1. **Product:** asks, as always.
2. **Store:** refuses the add at the customer's ceiling, which the service has read first. The counter does not move.
3. **quota-service:** answers `EXHAUSTED`.
4. **Product:** refuses the customer. No work is done, so there is no use to report and nothing to bill.

### How much is left?

For a page that the customer or support sees. **State: released in v0.8.0.**

![A page or admin tool asks the product, which asks quota-service for the limits and the counters.](architecture/how-much-left.svg)

1. **Page or admin tool:** asks the product for the standing of one customer.
2. **Product:** calls `Usage`. The rights `spend` and `limits` both allow it.
3. **quota-service:** reads the customer's limits.
4. **quota-service:** reads the counters. Nothing changes.
5. **Answer:** for each meter the used amount, the limit, where the limit came from and when the period ends. It is marked approximate.

### Change a customer's limit

A customer buys a bigger tariff. **State: quota's part released in v0.8.0; `audit-receiver` planned.**

![A program with the right limits sends the new limit to quota-service, which stores it in its own table. The program reports the change to audit, through audit-receiver, which is planned.](architecture/change-limit.svg)

1. **Program that writes limits:** calls `SetLimit` with the ceiling that follows from the customer's tier. It runs under a service account of its own.
2. **quota-service:** checks that the caller has the right `limits`. The right `spend` cannot set or delete a limit.
3. **quota-service:** stores the limit in its own table. A copy with the limit cache on (it is off by default) can use the old limit until the cache entry expires.
4. **Program that writes limits:** reports to audit who changed what.
5. **If the limit is removed** (`DeleteLimit`): the default in the Plan counts again.

The tier that a customer bought stays a fact of the product. One program writes the limits, one write at a time for each customer and meter. The last write wins, so each repeat reads the customer's current tier again and sends that, until it has an answer. The write no longer shares a transaction with the product's own change. The table of limits is business data: it is backed up.

### The store does not answer

The Plan says what happens. **State: released in v0.8.0.**

![The store does not answer quota-service, and the fail mode of the meter in the Plan decides the answer to the product.](architecture/store-down.svg)

1. **Product:** asks.
2. **Store:** does not answer. The service gives its store calls a time limit of their own, shorter than the client's.
3. **Meter fails closed:** the outcome is `UNAVAILABLE` and the product refuses the work.
4. **Meter fails open:** the outcome is `ADMITTED` with `flagged`. The product works, logs, counts the case and alerts. The use is probably not counted in quota.

Both copies stay ready while the store is down, so that the Plan can decide. A table of limits without its marker counts the same as a store that does not answer: an empty table must not give every customer the Plan's default ([record 0011](decisions/0011-quota-service.md#limits-move-to-the-service)).

### `quota-service` does not answer

The product's written rule says what happens. **State: released in v0.8.0; `audit-receiver` planned.**

![The product gets no answer from quota-service, repeats once, then does what it has written down: refuse or let pass.](architecture/service-down-with-audit.svg)

1. **Product:** asks. A first try has 0.2 seconds.
2. **Thin client:** pauses about 0.05 seconds, with a random part, and repeats at most once, with the same id, on a new connection. All of it takes at most 0.5 seconds.
3. **Product:** refuses or lets the work pass, as it wrote down for this meter. There is no default. It logs and counts the case.
4. **If the work passed:** it is not counted here, and audit still records the use. The ceiling can be passed by that amount.

Only "no answer" may let work pass. A wrong path, a wrong token or a caller that is not listed stays wrong for ever, and would switch the limit off in silence. For a token that is refused, the product reads it again, repeats once, then refuses and alerts. Some faults of the installation still look like no answer, such as a wrong address or a wrong CA: so no answer for more than five minutes is an alert. The time values are first guesses until they are measured in a cluster. [Record 0011](decisions/0011-quota-service.md#what-the-product-does) says what the product does with every answer.

### The store or its driver is exchanged

The product is not touched. **State: released in v0.8.0.** The chart is made and tested with PostgreSQL only.

![The store driver beside quota-service, or the store, is exchanged. The product and its calls stay as they are.](architecture/exchange-store.svg)

1. **Installation:** puts another driver beside `quota-service`, in a container of its own.
2. **quota-service:** reaches it over the same local socket. The service needs no build. Its copies are replaced one after the other.
3. **A move to another store** is still an event. Counters that start at 0 give every customer a new allowance, and two copies on two stores count apart. So the move is made at the edge of a period, or the writers are stopped while the counters are copied. The limits are copied and compared first.
4. **Product:** asks as before. It needs no build, no release and no restart.

## Older ways, supported until the last user has moved

quota is also a library in a Go product, or a sidecar beside a product that is not in Go. The calls are the same. Both stay supported until the last user has moved to `quota-service`, as [record 0011](decisions/0011-quota-service.md#moving-a-product) says. No new program starts with them. A program that has no place for a service that runs all the time, such as a function or a single host, will run [the same server inside itself](decisions/0011-quota-service.md#a-program-without-a-network-service); that is planned.

### The library in a Go product

As in [url-shortener](https://github.com/truvity/url-shortener). **State: released.**

![A Go product calls the quota library inside it, which counts in the store and reads limits from the product's database. The emitter library sends the usage report to the queue for audit-writer.](architecture/today-library.svg)

1. **Product:** asks the quota library inside it. There is no network step to another service.
2. **quota library:** reads the customer's own limit from the product's database. Without one, the default in the Plan counts.
3. **quota library:** adds one to the counter and compares, in one write. At the limit it answers "exhausted", with status 402.
4. **Product:** after the work, sends one usage record to the queue with audit's emitter library. If the queue does not take it, the call fails.
5. **audit-writer:** writes it. The part of audit that reads the log for a bill is not released yet.

`SetLimit` stores a limit in the product's database, and the product reports the change to audit. If the store does not answer, the Plan's fail mode for the meter decides, as in [the normal way](#the-store-does-not-answer). There is no default.

### `quota-sidecar`

For a product that is not in Go. **State: released.**

![A product that is not in Go asks quota-sidecar over a local socket in its pod. The sidecar counts in the store, which holds the limits too, and sends usage reports to the queue for audit-writer.](architecture/today-sidecar.svg)

1. **Product:** asks over a local socket, before the work, with an id for this piece of work.
2. **quota-sidecar:** reads the customer's limit, which is stored beside the counters.
3. **quota-sidecar:** adds one if the limit allows it, in one write.
4. **Product:** after the work, reports the use to audit's emit service on the same socket. That service refuses an event that names a person.
5. **audit-writer:** writes it.

If `quota-sidecar` does not answer, the product gets no decision and must choose on its own. No generated client for a language other than Go is built for it.

## The store

quota knows only atoom's [store port](https://github.com/truvity/atoom/blob/master/store/docs/store-port.md). The engine behind the port can be PostgreSQL, DynamoDB or rqlite, and an in-memory store serves tests. In the pictures this is "any store". The chart of `quota-service` is for PostgreSQL only.

- CI runs quota's counter contract against PostgreSQL, and against rqlite through the driver of atoom v0.45.0 (`just test-rqlite`).

## About these pictures

[`architecture/generate.py`](architecture/generate.py) writes the SVG files. It needs Python and nothing else: `python3 docs/architecture/generate.py`. Change a picture there, never in the SVG, and keep the numbers of the steps here the same.

## Read next

- [How audit works, case by case](https://github.com/truvity/audit/blob/master/docs/how-it-works.md): the same kind of pictures for audit's side
- [Integrating quota into a Go service](integrating.md)
- [The quota block](quota-block.md): the contract and its rules
- [Decision records](decisions/README.md)
- [The plan](plan.md)
