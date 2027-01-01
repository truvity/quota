# 0005. The polyglot sidecar

Status: accepted, 2026-12-10. Amended 2026-12-10 by 0007/owner: the sidecar is Go, with one implementation of quota and no Rust twin; the decision bullets below are as amended, and the Rust option is under Roads not taken. Design only: nothing here is built. Extended by [0006](0006-a-customers-limit-is-stored-beside-its-counters.md): the sidecar also serves the limit calls and `Usage`. Amended 2026-12-11: the ids follow audit record 0035. Partly superseded by [0011](0011-quota-service.md): the normal way is a service over the network, whose client has a setting of its own for no answer.

## Context

quota is a Go library, and so is audit's emitter, which has a Rust twin. atoom's blocks are mostly in Rust, with Go as a client of a socket. Some products run on the JVM, or are otherwise not in Go. Another implementation of the same rules, with its own bugs, for one product is the wrong price: record building, canonical JSON and the counter's contract are subtle enough to write once. This record first proposed a Rust sidecar with a Rust twin of quota; [0007](0007-quota-is-a-block.md) made quota a block with one Go implementation, and the owner decided on 2026-12-10 that the sidecar is Go.

## Decision

- **A product that is not in Go uses a sidecar,** a Go process in the product's pod that serves `Admit` on a local socket, as atoom's socket host serves its ports. The sidecar is the quota block's thin main (a `main` under `cmd/`, as atoom's `token` block has one): the block handler of package `quotablock`, audit's existing Go emitter and atoom's Go DynamoDB driver, linked into one process.
- **The socket is local.** A UNIX socket in a directory the pod shares between the two containers, behind atoom's socket guard. No TCP port, no token, no network hop beyond the pod.
- **One contract for every language.** The sidecar serves Connect services on the socket: the calls of quota and the emit calls of audit. The client of a non-Go product is generated from the proto files, not written by hand, over a socket-capable HTTP client.
- **The sidecar serves the limit calls and `Usage` too.** Beside `Admit`, the same Connect service has `SetLimit`, `GetLimit`, `DeleteLimit` and `Usage` ([0006](0006-a-customers-limit-is-stored-beside-its-counters.md)), so that a non-Go product pushes a customer's limit when its plan changes and reads the standing of a customer for its admin panel, with the same requests, the same validation against the Plan and the same point reads as the block in-process. A call that writes or reads limits needs no fail mode: a socket that is down is an error to the caller, who retries. The sidecar reads the limit cache's `ttl` from its own configuration, and the cache lives in the sidecar's process.
- **The sidecar adds no semantics.** `Admit` through the socket gives the decision and the HTTP status of the library. The fail mode is the Plan's. A socket that is down is a store that does not answer: the client maps it to the line's fail mode, which the client reads from the same Plan.
- **A product with an outbox sends its stored usage message through the emitter's `SendMessage`.** The product builds the usage message when it records the use, in the transaction that marks the work done, with a new UUIDv7 as the message id, made at that step. The operation id it passed to `Admit` (or a reservation id) goes inside the event as `data.request_id`; it is never the message id ([audit 0035](https://github.com/truvity/audit/blob/master/docs/decisions/0035-the-message-id-is-made-when-the-message-is-built.md)). The product stores the prebuilt bytes in its outbox. The outbox relay then sends those stored bytes through `SendMessage` of audit's emitter, which takes the caller-supplied UUIDv7 id as it is and does not make a new one (audit pull request 66). The sidecar serves that call beside `Admit`, so the product's relay needs no emitter of its own. The relay may run long after the action: only `Admit` holds the operation id to the clock.
- **One implementation of quota: Go.** There is no Rust twin. A Go product calls the block in-process; a product in another language calls the same Go block through the sidecar. The block's contract is the proto of [0007](0007-quota-is-a-block.md) and its kit holds any host to it.
- **Later.** The thin main is not built now. It comes when the first consumer that is not in Go is named (step 3 of [the plan](../plan.md)), and its deployment shape is a record of its own, written when the step starts.

## Consequences

- One implementation of the check, in Go. The sidecar is the same block that a Go host runs in-process, behind a socket; the kit holds both to one behaviour.
- A pod with a non-Go product has a second container to run, size and watch. Its failure is the product's failure for every call that needs a check, and the Plan's fail modes already say what each meter does then.
- The client of the socket must carry the operation id the product already has. The id is the product's, and the sidecar never invents one.

## Roads not taken

- **A Rust sidecar with a Rust twin of quota** (this record's first decision). Two implementations of quota to keep in agreement, for rules as subtle as the idempotency key, the replay total and the fail modes. atoom's record 0008 allows a second implementation of a block only when a kit holds it to the first, and that kit would be the price of keeping the twin honest for one product. A Go sidecar needs no twin and reuses audit's Go emitter and atoom's Go DynamoDB driver. Decided against on 2026-12-10 by the owner.
- **A port of the library into the product's own language.** Another implementation of the same rules for one product, and the vectors to keep it honest.
- **A shared HTTP service.** A cross-project hop and a single point of failure on every paid action, and the caller-identity problem ([0001](0001-purpose-scope-and-neighbours.md)).
- **A native library over a foreign-function interface.** Ties the product's build and its crashes to a native toolchain.
- **A product's own counter table in its own database.** Right for a product with a ledger, and outside quota ([0001](0001-purpose-scope-and-neighbours.md)).
