# 0011. `quota-service`: every product asks over the network

Status: accepted, 2027-01-01. Amended 2027-01-01: the client's rules say which answers that look like no answer are not, and that a token that stays refused is not repeated by every question. Released in v0.8.0, except the server inside a program, which is planned. It partly supersedes [0001](0001-purpose-scope-and-neighbours.md), [0004](0004-counter-keys-and-store.md), [0005](0005-polyglot-sidecar.md), [0006](0006-a-customers-limit-is-stored-beside-its-counters.md), [0007](0007-quota-is-a-block.md), [0008](0008-the-sidecars-deployment-shape.md) and [0009](0009-quota-stays-its-own-project.md) ([which words](#which-words-it-overtakes)).

## Context

- **A product that links quota is rebuilt for quota's changes.** A new store driver, a repair or a new rule reaches a Go product only with a new build and a new release of that product. This is the main reason for this record.
- **A product in another language runs quota in its pod** ([0005](0005-polyglot-sidecar.md)). Each new version of the sidecar restarts the product.
- **Two ways are more than one.** A Go product links the library, any other product calls a sidecar. Both must be built, tested and explained.
- **The product holds the access to the counters,** in its process or its pod. It needs the answer, not the store.
- **A shared service for all products was refused** ([0001](0001-purpose-scope-and-neighbours.md), [0004](0004-counter-keys-and-store.md), [0007](0007-quota-is-a-block.md)): one fault stops every product, and one table holds every tenant's counters. That reason still holds, and this record keeps to it.

## Decision

### The service

- **One `quota-service` for each product, at least two copies, beside that product.** Never one for several products. A fault, a bad update or a full store reaches one product.
- **It serves the contract `quota.v1alpha1.QuotaService` unchanged:** the same five calls as `quota-sidecar`. For the quota calls a product moves from the sidecar to the service by a new address and a sign-in.
- **It is the normal way for every product, in Go too.** The product holds a thin client ([below](#what-the-product-does)).
- **It is a new program, `cmd/quota-service`,** over the same block ([0007](0007-quota-is-a-block.md)). The rules of admission are not written twice. `quota-sidecar` keeps its promise to open no network port for its services ([0008](0008-the-sidecars-deployment-shape.md)).
- **No program calls quota's Go library directly.** The library is the inside of the server. A program that calls it directly today may do so until it has moved, and the sidecar stays supported until its last user has moved. Once `quota-service` is released, neither is for a new program.
- **It and audit's receiver ([audit's record 0052](https://github.com/truvity/audit/blob/master/docs/decisions/0052-audit-receiver-the-service-every-product-reports-to.md)) never call each other.** The product asks quota before the work and reports the use to audit after it.
- **It holds no balance.** Paid credits, if they come, live in the product's own database, in one step with the work.
- **Kubernetes only for now.** The sign-in needs a token that Kubernetes issues. Elsewhere the same server runs [inside the program](#a-program-without-a-network-service).

### A program without a network service

- **It runs the same server inside itself,** and calls it over a connection in memory. This is for a program with no place for a service that runs all the time, such as a function or a single host.
- **It is the same contract with the same thin client,** and the same rules for what came back. So it can move to `quota-service` later by a setting. There is no token, because the only caller is the program itself.
- **The program then holds the access to the counters,** and is still rebuilt for quota's changes. It may keep its customers' limits in its own database, through the interface `Limits` ([0006](0006-a-customers-limit-is-stored-beside-its-counters.md)).
- **State:** in Go the server side exists: the handler of [0007](0007-quota-is-a-block.md) and its connection in memory. The thin client over it is built with the first program that needs it. For another language there is only the sidecar today, and nothing more is planned until a program needs it.

### What may change behind it

None of this needs a build, a release or a restart of the product:

- **The store and its driver.** The service reaches atoom's store port over a local socket in its own pod, as the sidecar does. The driver is a container of its own, a native sidecar, so that it stops after the service and not with it. PostgreSQL, DynamoDB or rqlite is a choice of the installation. It needs no build of `quota-service` either.
  - **A move to another store is still an event.** Counters that start at 0 give every customer a new allowance, and two copies on two stores count apart. So the move is made at the edge of a period, or the writers are stopped while the counters are copied.
- **The Plan.** A new Plan is a rolling restart of the service. While two Plans run side by side, two requests can meet two ceilings. A new meter reaches every copy before the product that asks for it.
- **quota itself,** as long as the contract holds.

**What still needs a build of the product:** a security repair of the thin client or of the TLS library inside it, and a new meter that the product has to ask for.

### Who may call

- **TLS 1.3 only, and a projected workload token on every call,** by atoom's network listener, as audit's `audit-seal` does it. The audience is `quota-service.<project>`. A token for another service is refused here, and this one is refused there.
- **A reviewed list names each caller** (a service account) and its rights. No wildcard, no default, and no entry for a `default` service account. A caller that is not listed is refused before its message is read (`permission_denied`).
- **Two rights, given apart:**

| Right | Calls |
|---|---|
| `spend` | `Admit`, `Usage`, `GetLimit` |
| `limits` | `SetLimit`, `DeleteLimit`, `GetLimit`, `Usage` |

- **A stolen `spend` token can use up a customer's month:** one `Admit` with a large amount is enough, and a counter cannot be lowered. So the longest accepted life of a token is set to 10 minutes, and not left at atoom's default.
- **A caller with both rights is listed with both, by name.** A program that serves customers should have `spend` only: a fault in it must not raise its own customers' limits. The program that changes limits runs under a service account of its own.
- **The request still names the product,** because the contract does. The service starts with the Plan of one product only. A request for another product is refused, never corrected.
- **The service trusts the product for the customer.** A caller with `spend` can ask for any customer of its product, as today.

### Limits move to the service

- **The service keeps the customers' limits,** in a table of its own beside the table of the counters. Nobody else writes it.
- **The product's plan data stays the product's.** Which tier a customer bought is a fact of the product. The product, or its billing, writes the ceiling that follows from it with `SetLimit`.
- **One program writes the limits, and one write at a time for each customer and meter.** The last write wins, so a late repeat could bring an old ceiling back. Each repeat therefore reads the customer's current tier again and sends that, until it has an answer. The write no longer shares a transaction with the product's own change.
- **A limit is not a counter.** Counters may be dropped and start again. Limits are business data: the table is backed up, and a move to another store copies and compares it first.
- **An empty table must not look healthy.** No limit means the Plan's ceiling, so after a lost table or a wrong setting a blocked customer is let in and a paying one is cut. The installation writes one marker into the table, and the marker names the product. When no limit is found for a customer, the service looks for the marker. Without the marker of this product, the read counts as a store that does not answer. So a customer without a limit of their own costs one more read. The driver of this table has no right to create tables.
- **How it is built:** a second store socket (`--limits-store-socket`) with a driver of its own, and `ItemLimits` ([0006](0006-a-customers-limit-is-stored-beside-its-counters.md)) over it. The drivers can do this today. The flag, the marker and a command that copies and compares limits are new. The command gets the list of customers from the product and reads one limit at a time: the store is never scanned.
- **Who changed a limit** is recorded by the program that changes it, as an event to audit.

### What the product does

The client is generated from the proto. The rules below are the same in every language and exist once as test cases.

- **One id for one piece of work,** made as [the guide](../integrating.md#one-id-counts-for-one-piece-of-work) says, and the same id on every repeat. It is not the message id of the audit event: they are two ids, and the event names quota's id in its `request_id`.
- **A short time limit.** 0.5 seconds for the whole question. A first try of 0.2 seconds, then a pause of about 0.05 seconds with a random part, so that a slow service is not loaded further, then at most one repeat, on a new connection, and only a few repeats at the same time: a kept connection stays on one copy, and that copy may be the dead one. The values are first guesses until they are measured.
- **A caller that gives up by itself does not start the work.** That is not "no answer", and the rule below does not apply.
- **The product decides what happens without an answer, for each meter, and must write it down: refuse or let pass.** There is no default. It is the same choice as the Plan's fail mode ([0003](0003-the-plan-document.md)), and the two should say the same. The product logs and counts every such case.

| What came back | What the product does |
|---|---|
| `ADMITTED` | It works |
| `ADMITTED` with `flagged` | It works, logs, counts and alerts. The store did not answer in time and the Plan let it pass. The use is probably not counted, but a slow store may still have counted it |
| `EXHAUSTED` | It refuses: the customer's ceiling is reached |
| `UNAVAILABLE` as the outcome: the service answered, its store did not | It refuses. The Plan has decided |
| Nothing in time, a connection that fails or breaks, or the error `unavailable` or `deadline_exceeded` | **No answer:** refuse or let pass, as written down. A client library may name a broken connection otherwise, such as `canceled`: what counts is that no answer came |
| The error `unauthenticated` | It reads the token again and repeats once. Then it refuses and alerts |
| The error `invalid_argument` for an id that the customer sent (`id`, `id_time`) | It refuses, as a fault of the customer's request |
| Every other error, `unknown` too, an outcome that it does not know, and an answer that is not of this contract, such as a web page | It refuses and alerts |

- **Only "no answer" may let work pass.** A wrong path, a wrong token or a caller that is not listed stays wrong for ever, and would switch the limit off in silence.
- **Some faults of the installation still look like no answer,** such as a wrong address, a wrong CA or token keys that cannot be fetched. So "no answer" that goes on for more than five minutes, over three questions or more, is an alert, also where the product lets work pass. The client counts every case by its reason, so that the installation can also alert on their share. An error that carries the reason `keys` (the service has no token keys) is an alert at once. The code decides whether work may pass. A reason, or the lack of one, may only make the client stricter, with one exception: `keys`, which lets a call that the listener did not look at be "no answer", as said below.
- **A 503 or 504 that is cut off is "no answer":** its head arrived and its body did not arrive whole. Here the two statuses mean only `unavailable` and `deadline_exceeded`. A whole 502, 503 or 504 that is not of this contract is not.
- **The listener does not look at every call of a connection that it has not accepted,** and every `unavailable` of the service carries a reason. A connection is accepted once a call on it got a 200 answer of this contract. So an `unavailable` without a reason, before the connection was accepted, is not "no answer". Neither is no answer at all on a connection that was refused and never accepted. The client repeats such a call once on a new connection, outside the limit of repeats, and without a verdict there it refuses and alerts. Where other calls of the connection were answered with `keys`, the call that was not looked at is "no answer" like them. A refusal that is known wins over `keys`.
- **A token that stays refused is not repeated by every question.** Once a repeat was refused too, one question a second repeats, on a new connection, and the others end after one try, until the source gives another token.
- **A lost answer may have been counted,** and so may an `UNAVAILABLE` from a slow store. A repeat with the same id gets the first answer back and is counted once, as long as the id is not older than an hour and is still among the last ones that the store remembers ([0004](0004-counter-keys-and-store.md)). Later than that it is counted again or refused. If nobody repeats, one use is counted that was never done. All of this errs against the customer by a small amount, never past the ceiling, and is gone with the period.
- **Work that is let pass is not counted here.** audit still records the use, so the bill is right. The ceiling can be passed by that amount.

### Two copies

- **No copy holds state that the other needs.** The store counts in one step with the ceiling ([0002](0002-admission-consumes-on-attempt.md)), so two copies cannot admit more than one could.
- **The cache of limits is off** unless the installation turns it on. With it, one copy can use an old limit until its time is over.
- **Ready means: the Plans, the list of callers and the keys for the tokens are loaded.** It does not ask the store. Otherwise a short fault of the database takes both copies away, and the Plan's fail mode never gets to decide.
- **A clean stop:** the copy says it is not ready, finishes the calls it has, then ends.
  - **A copy that starts while the store is down does not become ready,** because its driver does not start. The running copies go on.
  - **The pause between "not ready" and the closed port** is the installation's, by a `preStop` sleep: atoom's listener closes at once when it is told to stop, and then gives running calls 5 seconds.
- **A slow store is a store that does not answer.** All store calls of one question share one limit, 0.15 seconds as a first guess, shorter than the client's first try. Without it the client gives up first, and the Plan's fail mode never decides. The limit is the service's own and does not follow the caller's: a caller could otherwise force "let pass" with a very short time. This is new: today a call that runs out of time is an error and not a decision.
- **A call without a time limit gets one from the service,** so that calls do not pile up.
- **Token keys** are kept for a day when they cannot be fetched. After that both copies are not ready. The installation alerts long before.

### Moving a product

1. Install the service against **the same counters** that the product uses today. The keys are the same, so a running month goes on.
2. Release a version of the product that writes each limit to both places, and still reads its own.
3. Copy the limits into the service and compare the two. No limit is written during this short time.
4. Release the version with the thin client. Old and new copies of the product may run together: they count in the same store and see the same limits.
5. Keep both writes until nobody wants to go back. Up to here the way back is the previous version of the product.
6. Stop the old writes and take the access to the counters away from the product. From then on the service alone owns them.

A product moves to one new service at a time, `quota-service` or audit's receiver, so that a fault has one cause.

## Consequences

- **One more network step and a token check for every paid action.** On one shared computer with PostgreSQL, 2027-01-01, the middle call took 3.8 ms through the service and 3.1 ms through the library. There, with two copies and the store limit of 0.15 seconds, 50 questions at once for one customer were all answered, and 287 of 300 when 100 came at once.
- **Measured before the first use, and written here:** the time of a call, and the memory of one copy (three containers: the service and two store drivers).
- **One more service for each product** to run, update and watch, with two copies and two store drivers beside each: one for the counters, one for the limits.
- **While both copies are down,** paid work stops, or runs without a limit, as the product wrote down.
- **The limits need a backup** that the counters did not need, and their write is no longer in the product's own transaction.
- **Two rules of this repository change with it:** the line of `AGENTS.md` on where a limit is stored, and the plan.

## Tests before the first use

- A burst at 99 of 100 through two copies admits exactly one. While one copy is killed in the middle it admits at most one, and the counter ends at 100.
- The store driver is exchanged while the product keeps running.
- An unlisted caller, a token for another service, an expired token and no token are refused on all five calls. `spend` cannot set or delete a limit.
- A product that is not in the Plans is refused.
- Each row of the table above, in Go and in one other language, from the same test cases.
- A repeat after a lost answer is counted once, also when the other copy gets it.
- Both copies down: each meter does what its product wrote down, and says so.
- The store down, and the store that hangs: both copies stay ready and answer by the Plan inside the client's time.
- An empty table of limits, and one without the marker: no customer gets the Plan's ceiling by mistake.
- A wrong address, a wrong path, a wrong CA, a wrong audience: each refuses or raises the alert, and no meter lets work pass in silence.
- The time of a call is measured in a cluster: with and without the service, at the 50th and the 99th percentile.

## Which words it overtakes

| Record | Words | Now |
|---|---|---|
| 0001 | "Not a service. There is no central quota server and no shared table. A product's project runs the library against its own store" | Still no central server and no shared table. The product's project runs a service of its own against its own store |
| 0004 | The limits are in the product's main database | As for 0006 below |
| 0005 | The client reads the fail mode from the same Plan | The client has a setting of its own for no answer, with no default |
| 0005 | "No TCP port, no token, no network hop beyond the pod." | Holds for the sidecar. The normal way is the service |
| 0006 | "A customer's limit is the product's data, in the product's main database" | For a product that uses the service, the service keeps it. The interface `Limits` stays for the server inside a program |
| 0007 | "A block runs in each product's process or pod, on that product's own store." | Or in a service of that product |
| 0008 | A customer's limits live in the sidecar's store, by a record that is still to be written | For the service, this is that record. The sidecar is unchanged |
| 0009 | "Package `quota` stays public." "A Go host that calls it directly keeps its import path." | Until the last such host has moved. What then becomes of the package is decided then |

## Roads not taken

- **One service for all products.** Refused before, and refused here.
- **The service only for products that are not in Go.** Saves Go products the network step. It keeps two ways, and each change of quota still needs a build of every Go product.
- **The library stays for a program that has no place for a service.** Nothing to change there. But it keeps a second way to call quota for ever, with rules of its own for errors. The server inside the program gives it the one contract without a network step.
- **A network port on `quota-sidecar`.** One program less. But it would be one program with two very different walls, and a wrong setting would open the sidecar's calls, which check no caller, to the network.
- **The store driver inside `quota-service`.** One container less and one local step less. But each new driver, and each repair of one, would be a build of `quota-service`.
- **The product sends the ceiling with each question,** and limits stay in its database. No second copy of a limit. But the program that spends would then also set its own ceiling, every product would read its limit first, and `Usage` could not show it.
- **The service reads the product's database.** Nothing to copy. But quota would know each product's tables, and a change of them would break it.
- **Keep a slot, then confirm.** Closes the gap of a lost answer. [0002](0002-admission-consumes-on-attempt.md) refused it for its cost, and a monthly ceiling does not need it.
