# Decision records

These records are the design of quota. Each one stands alone: Status and date, Context, Decision, Consequences, Roads not taken. They are written in reading order, one subject each.

## The rule: append-only

An accepted record is not rewritten. To change a decision, write a new record with the next number that supersedes the old one, and move the old record to `archive/` with a pointer to its successor. A typo or a broken link may be fixed in place. A record that a later one supersedes only in part stays where it is, and its Status line changes (see below). The same rule is in [AGENTS.md](../../AGENTS.md).

## Status values

The Status line of a record is one of:

- `accepted, <date>`
- `accepted, <date>. Partly superseded by [NNNN](NNNN-slug.md): <what changed>`
- `superseded by [NNNN](NNNN-slug.md)`: the whole record is replaced. It moves to `archive/`.

## The records

| No. | Record | Decides |
|---|---|---|
| [0001](0001-purpose-scope-and-neighbours.md) | Purpose, scope and neighbours | What quota is and is not, and how it relates to audit, atoom, sluis and the products (in part superseded by [0011](0011-quota-service.md)) |
| [0002](0002-admission-consumes-on-attempt.md) | Admission consumes on attempt | One atomic add with a ceiling and an idempotency key (a UUIDv7 that also picks the period); no reservation, no refund; the fail mode; 402; counters approximate, no reconciler |
| [0003](0003-the-plan-document.md) | The Plan document | The kind `QuotaPlan`, not signed (amended 2026-12-10): lines of meter, period, ceiling, scope and fail mode; no prices |
| [0004](0004-counter-keys-and-store.md) | Counter keys and the store | The key; the store (an additional database in the product's own PostgreSQL cluster through atoom's `store/postgres` when it has one, amended 2026-12-11, otherwise one DynamoDB table per project); the time to live; the idempotency key (where limits are kept is in part superseded by [0011](0011-quota-service.md)) |
| [0005](0005-polyglot-sidecar.md) | The polyglot sidecar | How a non-Go product uses quota: a Go sidecar over a local socket (amended 2026-12-10: Go, no Rust twin). Built as 0008 says. (in part superseded by [0011](0011-quota-service.md)) |
| [0006](0006-a-customers-limit-is-stored-beside-its-counters.md) | A customer's limit is stored beside its counters | A limit per customer and meter, the product's data in its own main database and read through the interface `Limits` (amended 2026-12-11; first decided as an item in the counters' table, which stays as `ItemLimits`); the Plan's ceiling is the default; `SetLimit`, `GetLimit`, `DeleteLimit`, `Usage`; the counter store's role needs `DeleteItem` only for `ItemLimits` (in part superseded by [0011](0011-quota-service.md)) |
| [0007](0007-quota-is-a-block.md) | quota is a block | atoom's block shape (0008, 0009): the contract `quota.v1alpha1.QuotaService`, a kit, the Go core as the implementation, the host's rules; in this repository (the move into atoom is superseded by [0009](0009-quota-stays-its-own-project.md)). The four options and why the third (where a block runs is in part superseded by [0011](0011-quota-service.md)) |
| [0008](0008-the-sidecars-deployment-shape.md) | The sidecar's deployment shape | Accepted. The binary `cmd/quota-sidecar`; a native sidecar (init container with `restartPolicy: Always`); the socket in a shared `emptyDir` behind atoom's guard, no TCP; an exec `probe` subcommand; flags (count-only mode with the emit service alone, no Plan, no store); the image through GoReleaser's `kos:` and the shared release workflow; the client for a non-Go product; failure modes. limits beside the counters (`ItemLimits`), the store over a socket. Open: the emit mount waits for audit's `emitter/v0.26.0` (in part superseded by [0011](0011-quota-service.md)) |
| [0009](0009-quota-stays-its-own-project.md) | quota stays its own project | On atoom's store port, and not split: nothing moves into atoom, whatever the number of consumers. Package `quota` stays public. Supersedes 0007 in part (direct calls of the package are in part superseded by [0011](0011-quota-service.md)) |
| [0010](0010-names-and-ids-are-the-ones-that-audit-takes.md) | Names and ids are the ones that audit takes | One form for products, meters and customer ids in quota and audit, the stricter one |
| [0011](0011-quota-service.md) | `quota-service`: every product asks over the network | One service for each product, at least two copies, as the normal way; TLS and a workload token, the rights `spend` and `limits`; the customers' limits move to the service; a thin client that refuses or lets pass without an answer; no program calls the Go library directly, and one without a network service runs the same server inside itself. Accepted; released in v0.8.0, except the server inside a program, which is planned |
