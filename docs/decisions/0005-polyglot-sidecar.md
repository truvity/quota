# 0005. The polyglot sidecar

Status: accepted, 2026-12-10. Design only: nothing here is built. Extended by [0006](0006-a-customers-limit-is-stored-beside-its-counters.md): the sidecar also serves the limit calls and `Usage`.

## Context

quota is a Go library, and so is audit's emitter, with a Rust twin. atoom's blocks are in Rust, with Go as a client of a socket. Some products run on the JVM. A third implementation of the same rules, with its own bugs, for one product is the wrong price: record building, canonical JSON and the counter's contract are subtle enough to write once.

## Decision

- **A JVM product uses a sidecar,** a Rust process in the product's pod that serves `Admit` on a local socket, as atoom's socket host serves its ports. The sidecar is the thin main of atoom's socket host with three things linked in: the store port client (the DynamoDB driver), audit's Rust emitter and quota's Rust twin.
- **The socket is local.** A UNIX socket in a directory the pod shares between the two containers, behind atoom's socket guard. No TCP port, no token, no network hop beyond the pod.
- **One contract for every language.** The sidecar serves Connect services on the socket: `Admit` of quota and the emit calls of audit. The JVM client is generated from the proto files, not written by hand, over a socket-capable HTTP client.
- **The sidecar serves the limit calls and `Usage` too.** Beside `Admit`, the same Connect service has `SetLimit`, `GetLimit`, `DeleteLimit` and `Usage` ([0006](0006-a-customers-limit-is-stored-beside-its-counters.md)), so that a JVM product pushes a customer's limit when its plan changes and reads the standing of a customer for its admin panel, with the same requests, the same validation against the Plan and the same point reads as the Go library. A call that writes or reads limits needs no fail mode: a socket that is down is an error to the caller, who retries. The sidecar reads the limit cache's `ttl` from its own configuration, and the cache lives in the sidecar's process.
- **The sidecar adds no semantics.** `Admit` through the socket gives the decision and the HTTP status of the library. The fail mode is the Plan's. A socket that is down is a store that does not answer: the JVM client maps it to the line's fail mode, which the client reads from the same Plan.
- **A product with an outbox sends its stored usage message through the emitter's `SendMessage`.** The product builds the usage message inside the transaction of its action, with the operation id it passed to `Admit` as the message id (a UUIDv7, [0002](0002-admission-consumes-on-attempt.md)), and stores the prebuilt bytes in its outbox. The outbox relay then sends those stored bytes through `SendMessage` of audit's emitter, which takes the caller-supplied UUIDv7 id as it is and does not make a new one (audit pull request 66). The sidecar serves that call beside `Admit`, so a JVM product's relay needs no emitter of its own. The relay may run long after the action: the id's time is the time of the attempt, and only `Admit` holds it to the clock.
- **Go and Rust products link the library** and need no sidecar.
- **Later.** quota's Rust twin and the sidecar come after the Go library has run in a product (step 3 of [the plan](../plan.md)). Until then nothing is decided beyond this record: the proto, the Rust crate and the deployment shape are each a record of their own, written when the step starts.

## Consequences

- One implementation of the check per language family, two in all: Go and Rust, held to the same test vectors.
- A pod with a JVM product has a second container to run, size and watch. Its failure is the product's failure for every call that needs a check, and the Plan's fail modes already say what each meter does then.
- The client of the socket must carry the operation id the product already has. The id is the product's, and the sidecar never invents one.

## Roads not taken

- **A JVM port of the library.** A third implementation of the same rules for one product, and the vectors to keep it honest.
- **A shared HTTP service.** A cross-project hop and a single point of failure on every paid action, and the caller-identity problem ([0001](0001-purpose-scope-and-neighbours.md)).
- **A native library over a foreign-function interface.** Ties the product's build and its crashes to a native toolchain.
- **A product's own counter table in its own database.** Right for a product with a ledger, and outside quota ([0001](0001-purpose-scope-and-neighbours.md)).
