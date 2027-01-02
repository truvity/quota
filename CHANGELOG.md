# Changelog

Notable changes, newest first. The versions follow [Semantic Versioning](https://semver.org/). Before 1.0 a minor release may break the Go API, and the contract `quota.v1alpha1` may change in any release; this file says so when it does.

## Unreleased

### Changed

- **`quota-sidecar check` takes every flag of `serve`,** `--socket` and `--store-socket` included, so a pipeline can check exactly the arguments that the pod gets. Before, it refused these two (exit status 2). It still opens no socket and dials nothing.
- **`check` now refuses what `serve` refuses,** and passed before: a release, product, scope or component that audit's emitter does not take, wrong flags of the socket's guard (`--socket-mode`, `--allow-uid` with `--allow-any-uid`), and, when `--socket` is given, a missing `--store-socket` with the quota service. A pipeline that passed can fail now: the pod with the same arguments did not start either.
- **`--audit-release` with a leading `v`, or not `MAJOR.MINOR.PATCH`, is refused with a sentence that says what to write,** by `check` and by `serve`, with exit status 2. `serve` has refused it since v0.7.0 (with status 1). **Up to v0.6.0 the sidecar started with it, and audit's writer kept every record of it out of the log** (in quarantine): if you come from such a version, write `1.2.3`, not `v1.2.3`, and look in the writer's quarantine.
- **`quota-service check` refuses what `serve` would stop at:** a listen address (`--listen`, `--health-listen`, `--metrics`) that is no `host:port` or shares its port with another, and a token issuer or key-set URL that is not `https` as the verifier needs; with `--listen` given, it also requires what `serve` requires. `serve` refuses a bad address with exit status 2.

### CI

- **CI runs the counter's contract on rqlite too,** through atoom's `store/rqlite` driver v0.45.0 over rqlite v10.6.6. Before, it was run by hand.

## v0.9.0 - 2027-01-02

The sidecar's emit service takes the new fields of audit's events. The quota service, `quota-service`, the Go API of quota, the client and the contract `quota.v1alpha1` are unchanged. The module moves to `github.com/truvity/audit/emitter` v0.36.0 (from v0.34.0).

### Upgrade

- **Update audit's writer first, then the sidecar, then the product.** A sidecar older than this one refuses a request with one of the new fields as `unknown_field`. A product that uses none of them needs no change.
- **The writer must be v0.35.0 or later before you update the sidecar:** an older one refuses a record with `caller_lost`, and puts into quarantine a record that reports lost facts (`lost`) for an action whose schema does not name it, which the sidecar now sends. Take v0.36.0: writers 0.23.0 to 0.35.0 can stop reading after their NATS login was refused twice in a row ([audit's changelog](https://github.com/truvity/audit/blob/v0.36.0/CHANGELOG.md)).
- **To go back, reverse the order:** the product first, then the sidecar, the writer last.

### Added

- **An event may name the release that did its action,** `release`. Empty, `--audit-release` is used, as before.
- **An event may name its correlation id,** `correlation_id`.
- **A product may report its own count of lost facts,** `caller_lost`. `BuildMessage` refuses it, since its message is sent later.
- **An event may name a person by a ready pseudonym,** `subject.pseudonym`, if the product holds a pseudonym key of its own. The sidecar has no key host, so this is the one way to name a person through it: a `subject.value` is refused (`keys`), as before.
- **A product with stored rows can tell what to do after a refusal,** by audit's [list of reasons](https://github.com/truvity/audit/blob/v0.36.0/emitter/vectors/refusal-kind-vectors.json) (`RefusalKindOf` in Go).

### Changed

- **A member `caller_lost` of the product object is refused:** the name is now the emitter's own.
- **A subject with neither a value nor a pseudonym is refused at the path `subject`** (before, `subject.value`).

### Corrected

The documents and the comments of the contract, with no change of behaviour.

- **A flagged or unavailable attempt may have been counted.** The documents of the contract said that a flagged one was not counted. It is not counted when the read of the limit failed; when the add was sent, the store can have made it and lost or delayed the answer. This was always so, for the library, the sidecar and the service.
- **Two words for two failures:** "the store gave no verdict" (the database did not answer the service) and "no answer" (the service did not answer the product).
- **Where a customer's limit lives** is said for each way quota runs.
- **Added:** how to [back up and restore the limits' table](charts/quota-service/README.md#back-up-and-restore-the-limits-table), what to know [with Argo CD](charts/quota-service/README.md#with-argo-cd), and [which client goes with which service](docs/integrating.md#which-client-goes-with-which-service).
- The README's library example compiles: it passes `Limits`, which has been required since v0.2.0.

## v0.8.0 - 2027-01-02

A product now asks quota over the network: `quota-service`, one for each product, beside it ([0011](docs/decisions/0011-quota-service.md)). This release has the service, its Helm chart and a thin Go client. The contract `quota.v1alpha1` and the Go API are unchanged. The sidecar works as before, and its image has a new address. The library and the sidecar are now older ways, supported until the last user has moved.

### Changed (breaking)

- **The sidecar's image moved.** From this release it is `ghcr.io/truvity/quota/images/quota-sidecar`. **If you use the sidecar, change the image's address in your installation when you update:** no new version is published under `ghcr.io/truvity/quota/quota-sidecar`, and a tool that follows versions there sees none. The versions up to v0.7.1 stay where they are.

### Added

- **The service, `quota-service`** (`cmd/quota-service`), published as the image `ghcr.io/truvity/quota/images/quota-service`. It serves `quota.v1alpha1.QuotaService` over TLS 1.3, and takes a projected ServiceAccount token on every call. Each caller is listed with the right `spend`, `limits` or both. The customers' limits are in a table of their own, which `init-limits` marks with the product; `copy-limits` copies and compares them when a product moves. Without the marker the limits count as a store that does not answer.
- **The chart, `oci://ghcr.io/truvity/quota/charts/quota-service`** ([its page](charts/quota-service/README.md)): two copies, each with the service and two PostgreSQL store drivers, a job that makes the tables, and an optional certificate and NetworkPolicy.
- **The thin client, a Go module of its own: `github.com/truvity/quota/client`** ([its page](client/README.md)). It depends on connect-go and protobuf only. It has a short time limit, and does what the product wrote down for each meter when there is no answer. The client's rules are also there as data, for a client in another language.
- **A release makes the client module's tag,** `client/vX.Y.Z`, on the commit of the release, and gets the module through the Go proxy.
- **The image and the chart of the service are signed and attested** as the sidecar's image is ([checking a release](README.md#checking-a-release)).

### What an installation needs

- Kubernetes 1.30 or later.
- A PostgreSQL database with three roles and two schemas, made as the chart's page says.
- atoom's PostgreSQL store driver, as an image of your own choice, in the version that quota's `go.mod` requires. The chart names none.
- A TLS certificate for the Service's names, and its CA for the callers.
- The issuer and the keys of the cluster's ServiceAccount tokens, and the list of callers with their rights.
- The product's Plan.

### Not done yet

- `quota-service` has not run in a cluster.
- The time of a call is measured on one computer only.
- With many questions at once for one customer, each waits for that customer's row, so a slow database disk turns some into "no verdict" at the default store limit of 150 ms. Measure on your own storage before you depend on it.
- The chart is for PostgreSQL only.
- `audit-receiver`, and the same server inside a program without a network service, are planned.

## v0.7.1 - 2027-01-01

### Added

- **A release has keyless build attestations** for the image `ghcr.io/truvity/quota/quota-sidecar`, which is signed with cosign too, and for the two release archives. [Checking a release](README.md#checking-a-release) has the commands. v0.7.0 and older do not have them.

## v0.7.0 - 2027-01-01

quota refuses a name or an id that audit's emitter would refuse, so that what a product limits can also be recorded. The Go API gains a function, `OperationIDFor`. The messages of `quota.v1alpha1` are unchanged. The module moves to atoom v0.45.0 (from v0.44.0) and to `github.com/truvity/audit/emitter` v0.34.0 (from v0.30.1).

### Changed (breaking)

- **A meter's name** is 1 to 64 characters of `a-z 0-9 _ . -` and starts with a letter. Capitals, `:` and up to 128 characters passed before. A Plan that breaks this is refused when it is read.
- **A product's name** starts with a letter. A digit passed before, and a meter's name, which starts with a letter, could not begin with such a product's name.
- **A customer's or an organization's id** is 1 to 128 characters of `A-Z a-z 0-9 . _ : + = @ ~ * -`, and neither an e-mail address nor a pseudonym. Any printable ASCII without a space and a slash passed before. The reason stays `scope_id`. A limit that is stored under an id refused now can no longer be read or deleted through quota: look for such ids before the update ([0010](docs/decisions/0010-names-and-ids-are-the-ones-that-audit-takes.md)).
- **The sidecar's emit service refuses a request with a field that it does not know,** at any depth, in binary Protobuf and in JSON (`invalid_argument`, reason `unknown_field`), since audit's emitter v0.33.0. Before, it dropped the field and answered with success. Update the sidecar before the product that calls it. The quota service is unchanged.
- **audit's emitter v0.33.0 checks the names in a usage event more strictly,** and an event's subject needs a tenant id of audit's form or none. [audit's changelog](https://github.com/truvity/audit/blob/v0.34.0/CHANGELOG.md) has the forms.
- **The emit service refuses to send a stored message that is too old:** `SendMessage` with an id of more than 13 days ago is `failed_precondition`, reason `too_old`, since audit's emitter v0.34.0. Before, the message was taken and audit's writer put it into quarantine. A product with an outbox keeps that row, marks it and raises an alert.
- **atoom's transport drivers have no default for the emitter's name** since atoom v0.45.0. A transport driver beside the sidecar that is moved to that version needs `--emitter <component>@<scope>`, the name in the sidecar's starting line ([the block page](docs/quota-block.md)).

### Added

- **`quota.OperationIDFor`** makes one operation id out of the caller's id and the content of the work: the same id with the same content gives the same value, and with other content another value. The result is a UUIDv7 with the time of the caller's id.
- **The emit service takes the time of an action,** `occurred_at`, for an event that is sent later than it happened. It needs a message id of the caller, and the time may be up to 13 days old.
- **The emit service takes a repair,** `original_id`: a new message that stands for one that was too old to send. It needs audit's writer v0.34.0 or later. A repair is not admitted again: quota counted the operation when it was asked.

### Changed

- **The guide says that a client's own id must be bound to the content of the work** before it goes to `Admit` ([the guide](docs/integrating.md#one-id-counts-for-one-piece-of-work)). quota counts one id once and cannot see that a second request with it asks for other work. A product that passes a client's id to `Admit` as it is should change that.
- **The module requires atoom v0.45.0**, in the root module and in `postgrescontract/`. quota's code builds and passes its tests unchanged. A program that links `store/postgres` itself reads atoom's upgrade notes: the driver moves to pgx 5.13.0, and password files are read by a stricter rule.

## v0.6.0 - 2027-01-01

The Go API gains an option, `WithObserver`, and its types `Event` and `Call` with the constants of `Call`; nothing else in it changes. The contract `quota.v1alpha1` is unchanged. The module moves to atoom v0.44.0 (from v0.27.1) and to `github.com/truvity/audit/emitter` v0.30.1 (from v0.30.0). A program that uses only the library now has OpenTelemetry's modules in its module graph, and no package of them in its build.

### Security

- **Please update: atoom v0.44.0 has security fixes in `socket`, which the sidecar serves on, and in `store/postgres`.** A program that links `store/postgres` or serves on `socket` itself reads atoom's changelog and its upgrade notes first. What changes for the sidecar: an answer of which the caller takes nothing for 2 minutes is ended, and the answer to a refused call has 10 seconds in all.

### Changed (breaking)

- **atoom's store port has two more calls, `Export` and `Restore`** (since atoom v0.28.0), and quota brings that version in. A program that implements the generated `ItemServiceClient`, which `atoomstore.New` takes, or `ItemServiceHandler` itself adds the two methods, or embeds the interface or `UnimplementedItemServiceHandler`; without them it does not compile. quota calls neither.

### Added

- **`quota.WithObserver`**: a host is told of every decision of `Admit`, and of every call for which the counters' or the limits' store gave no answer, with the cause. Until now nothing showed the cause of an outage. An event's fields name the product and the meter, and never a customer; its error is the text of the host's own store.
- **The sidecar writes a log**, on stderr: its start and stop, a store that gives no answer and that it answers again, a refusal at the ceiling, and an audit message that was not handed on, whatever code the transport refused it with. Lines about one of these come at most once a minute, with a count; the guard's lines about refused callers are not limited. A stderr that cannot be written does not stop the calls of the services.
- **The sidecar has telemetry**, with atoom's module [`atoom.id/otel`](https://atoom.id/otel). Nothing is sent and no port is opened unless an `OTEL_` address is set or `--metrics` is given. It counts the calls it serves and makes, and counts decisions (`quota.decisions`), calls for which a store gave no answer (`quota.store.failures`) and audit messages that were not handed on (`quota.emit.failures`). The two failure counters are there with 0 from the start, so that an alert on an increase sees the first failure. New flags: `--metrics` and `--otel-allow-plain-http` ([the block page](docs/quota-block.md)).
- **The sidecar's starting line names the transport's emitter** when the emit service is on: `transport_emitter=<component>@<scope>`, the name that the transport driver must be given.

### Changed

- **The sidecar refuses a `--audit-component` or `--audit-scope` that holds `@`, a space or a control character,** at start and in `check`. This changes something for a manifest that put an `@` into one of the two. Give the two parts separately.
- **`OTEL_` variables that are already in the pod now count.** `OTEL_EXPORTER_OTLP_PROTOCOL=grpc`, `OTEL_METRICS_EXPORTER=prometheus` or `console`, or an `http://` address that is not loopback without `--otel-allow-plain-http` stop the sidecar at start with code 2; a usable address makes it send at once. `check` judges them too, when it runs with the pod's environment. `OTEL_SDK_DISABLED=true` is the way out. [The block page](docs/quota-block.md) has the table.
- **The sidecar's lines about refused callers have the form of its other lines,** `time=... level=... msg=...`, and are sent too where logs are sent. They had the form of Go's plain log.
- **The module requires atoom v0.44.0**, in the root module (`atoom.id/common`, `otel`, `socket`, `store` and `transport`) and in `postgrescontract/` (the first three with `store/postgres`). Apart from the two calls above, quota's code builds and passes its tests unchanged.
- **The sidecar takes audit's emitter v0.30.1**, whose `emitterblock` now reads JSON with atoom's codec itself. The sidecar already gave that codec to the handler, so its answer to a JSON request that cannot be read held no value of the request before and holds none now.

## v0.5.2 - 2026-12-25

The module moves to atoom v0.27.1 (from v0.26.0). The Go API of quota and the contract `quota.v1alpha1` are unchanged.

### Fixed

- **A JSON request that cannot be read is no longer repeated in the answer.** A field that could not be read, such as an `authorization` that is not base64, came back whole in the error. The handler of `quotablock` and both services of the sidecar now use atoom's JSON codec (`atoom.id/common/codec`, new in atoom v0.27.1), and answer with the line and the column only. Binary Protobuf requests, which the generated clients send, were not affected.

### Changed

- **The module requires atoom v0.27.1**, in the root module (`atoom.id/common`, `socket`, `store` and `transport`) and in `postgrescontract/` (the first three with `store/postgres`).

## v0.5.1 - 2026-12-24

The module moves to atoom v0.26.0 (from v0.24.0). The Go API of quota, the contract `quota.v1alpha1` and the sidecar are unchanged.

### Changed

- **The module requires atoom v0.26.0**, in the root module (`atoom.id/common`, `socket`, `store` and `transport`) and in `postgrescontract/` (the first three with `store/postgres`). None of these libraries changed in atoom v0.25.0 or v0.26.0: the versions move because atoom tags the whole repository with one number. The code builds and passes its tests unchanged.

## v0.5.0 - 2026-12-24

The module moves to atoom v0.24.0 (from v0.21.0), whose Go modules are now `atoom.id/<dir>`, and to `github.com/truvity/audit/emitter` v0.30.0 (from v0.26.0). The Go API of quota keeps its names and the contract `quota.v1alpha1` is unchanged. It is a breaking minor for a program that also imports atoom under the old path.

### Changed (breaking)

- **atoom is imported as `atoom.id/<dir>`** (it was `github.com/truvity/atoom/<dir>`), in the root module and in `postgrescontract/`. quota's API takes and returns atoom's generated types, for example the store client of `atoomstore.New`, so they are now those of the new path. In the same change that takes this release, a program moves its own atoom imports to `atoom.id/` at v0.24.0 or later, and every other library it uses that uses atoom moves too. A program that holds atoom under both paths panics at start, because both register the same protobuf files.

### Changed

- **The sidecar takes audit's emitter v0.30.0.** The format of the action table that `--audit-table` reads is unchanged, so a table made for v0.26.0 loads as it is. The sidecar's flags, its request limit and the records its emit service writes are unchanged. The emitter's new `Event.VerifiedCaller` and `Event.UnverifiedCaller` are not carried by the emit service's contract.

## v0.4.0 - 2026-12-18

The module moves to atoom v0.21.0 (from v0.17.0). The Go API of quota and the contract `quota.v1alpha1` are unchanged. It is a minor release because atoom v0.21.0 is a breaking minor of atoom: a program that requires quota v0.4.0 also builds with atoom v0.21.0 or later.

### Changed

- **The module requires atoom v0.21.0.** `github.com/truvity/atoom/common`, `socket`, `store` and `transport` in the root module, and the same three with `store/postgres` (and the indirect `driver`, `key` and `source`) in `postgrescontract/`, are at v0.21.0. quota calls none of the APIs that atoom's v0.18 to v0.21 releases removed or changed (the `signed` module and the signed mode of `policy` and `blocks/state`, the SPIFFE cluster name, the key and seal ports, the blob path depth, the `common/harden` memory path): the code builds and passes its tests unchanged.
- **The sidecar names its request limit.** atoom v0.21.0 makes the Go socket server read at most 4 MiB of one request message, on the wire and once decompressed, and answer a larger one `resource_exhausted`. A request of the quota service has no repeated field, so it is far below the limit; the sidecar sets `ReadMaxBytes` to atoom's `socket.DefaultReadMaxBytes` (4 MiB) itself, so that a later change of atoom's default does not change it, and the emit service's own limit (`emitterblock.MaxRequestBytes`) is the same 4 MiB. A test (`TestRequestSizeBound`) holds it: a request of half the limit is served, and one over it is `resource_exhausted`.
- **The idle close of atoom's network listener does not touch quota.** The sidecar serves on a UNIX socket only, and atoom's new idle and first-bytes timeouts are those of the TLS listener.
- **A store whose write has an unknown outcome answers `unavailable`, not `aborted`.** atoom's stores now answer `unavailable` (reason `engine`) when they cannot tell whether a write was made, where some answered a refusal for a write that was made. `atoomstore` already takes every error but `invalid_argument` and the `ceiling` refusal as a store that does not answer, and the meter's fail mode decides; the retry of an `Admit` with the same id is the replay that the counter answers. No change.
- **atoom's PostgreSQL driver answers the expiry the row holds and saturates an expiry that is out of range.** quota sends an expiry only with `Add`, and always as the end of the period plus the margin (a duration, at most about 292 years), so it is never out of range, and it reads no expiry from an answer: the counter is the only value it takes from `Add`. `postgrescontract` is unchanged, and still skips without `QUOTA_POSTGRES_DSN`.

## v0.3.0 - 2026-12-15

The quota block's thin main, the sidecar that a product not written in Go runs beside it, decided in [0008](docs/decisions/0008-the-sidecars-deployment-shape.md). The Go API and the contract `quota.v1alpha1` are unchanged.

### Added

- **`cmd/quota-sidecar`, the thin main of the quota block.** It serves `quota.v1alpha1.QuotaService` and audit's emit service (`emitterblock` of `github.com/truvity/audit/emitter` v0.26.0) on one UNIX socket behind atoom's socket guard, from a mux at `/`: `serve` (`--socket`, `--services`, `--plan`, `--limit-cache-ttl`, `--store-socket`, `--audit-table`, `--audit-product`, `--audit-release`, `--audit-scope`, `--audit-component`, `--audit-socket` and atoom's guard flags), `probe`, `check` and `version`. `--services` is required and takes `quota`, `emit` or both; `emit` alone is count-only mode, with no Plan and no store. A list of `--allow-uid` has the sidecar's own uid appended so that its probe is admitted.
- **The sidecar's image,** `quota-sidecar` below the repository's name in GitHub's container registry, built by GoReleaser's `kos:` block on a digest-pinned static base and published by the release workflow; a Renovate rule keeps the base pin current. The package is made public by the organisation's setting after the first push.

### Changed

- The module requires `github.com/truvity/audit/emitter` v0.26.0 (a dependency of the sidecar's command and its tests) and `atoom/transport` v0.17.0.

## v0.2.0 - 2026-12-11

A breaking release of the Go API, as the rule above allows before 1.0: a customer's limits are read through an interface of their own, apart from the `Counter`. Decided by the owner on 2026-12-11: the limits are the product's data and stay in its main database, and the counters may move to an additional database of the product's own cluster ([0006](docs/decisions/0006-a-customers-limit-is-stored-beside-its-counters.md), amended; [0004](docs/decisions/0004-counter-keys-and-store.md)). The contract `quota.v1alpha1` is unchanged.

### Changed (breaking)

- **`quota.New` and `quotablock.Options` need a `Limits`.** `quota.New(counter, limits, plans, opts...)` takes the limits as its own argument, and `quotablock.New` refuses a block that has no `Options.Limits` (and refuses one given with `Options.Quota`). There is no default: one that kept the limits in the counter store when none is given would, for a product that moves its counters to an additional database and forgets `Limits`, write the limits there without a word.
- **`Counter` is `Add` and `Get` only.** `PutItem`, `GetItem` and `DeleteItem` moved to the new interface `Items`. `Memory` and `atoomstore.Store` keep them as methods, so code that holds those types is unchanged; only code that called the item methods through the `quota.Counter` type must change.
- **To keep v0.1's behaviour exactly, pass `quota.ItemLimits(store)`.** It keeps a limit as an item of the counter store, under the same key and in the same JSON item as v0.1, so a limit written by v0.1 is read now. `Memory` and `atoomstore.Store` are `Items`.

### Added

- **The `Limits` interface.** `GetLimit`, `PutLimit` and `DeleteLimit`, each a point read or write of one limit by `LimitRequest` (product, scope, scope id and meter); the product supplies it over its own database. quota keeps every check (the Plan holds the meter, the scope is the line's, the ceiling is in bounds), so a `Limits` gets well-formed requests and holds no rule of admission. An error from `Limits` is a store that does not answer, and the meter's fail mode decides on `Admit`; one that wraps `ErrInvalid` is a contract break and is never an outage. The limit cache, `valid_from`, `Usage` and `SetLimit`, `GetLimit` and `DeleteLimit` behave as before.
- **`quota.NewMemoryLimits`, `limitstest` and `countertest.RunItems`.** `MemoryLimits` serves tests. `limitstest.Run` is the contract that every `Limits` passes, like `countertest` for a `Counter`; `countertest.RunItems` is the contract of the `Items` that `ItemLimits` reads through.
- **`conformance.Outage.Limits`.** One `Outage` takes both stores of the block down, so the kit's cases of an unreachable store hold with the limits apart from the counters.
- **The counter store's role needs four actions.** Over DynamoDB the role is GetItem, BatchGetItem, UpdateItem and PutItem; DeleteItem is needed only by a product that keeps its limits in the counter table through `ItemLimits`, and only for `DeleteLimit`.
- **The adapter's contract runs against PostgreSQL in CI.** `countertest.Run` also runs against atoom's `store/postgres` on a PostgreSQL service container, as a role that holds exactly the documented grants (`postgrescontract/`, a module of its own, so the driver stays out of quota's dependencies). The decision records say that a product with its own PostgreSQL keeps its counters in an additional database of its own cluster ([0004](docs/decisions/0004-counter-keys-and-store.md)), and [the integration guide](docs/integrating.md) shows a `Limits` over `database/sql`.

## v0.1.0 - 2026-12-10

The first release: the admission check, the counters and customer limits in Go, and the quota block (a ConnectRPC contract, a handler over it, and a kit that tests it). Go module `github.com/truvity/quota`, built on atoom v0.16.0. Plans are not signed, by design; see [decisions/0003](docs/decisions/0003-the-plan-document.md).

### Added

- **`Admit`, the check before an action.** It consumes on attempt: one atomic add on a counter with the ceiling, keyed by the operation id, either admits and counts or refuses at the ceiling, with no reservation, commit or refund ([0002](docs/decisions/0002-admission-consumes-on-attempt.md)). The `Decision` it returns is `admitted`, `exhausted` or `unavailable`, with the `flagged` and `replayed` marks and the `LimitSource`. A refusal is never metered. The fail mode (`open` or `closed`) is declared per meter, with no default, and decides what an unreachable counter store means.
- **The operation id is a UUIDv7 and picks the period.** `ID` must be a canonical lower-case UUIDv7, and the counter's period is the one of the id's time, so a retry just after midnight UTC counts once. An id that is not a UUIDv7, more than `IDSkew` (2 minutes, `WithIDSkew`) ahead of the clock, or more than `IDMaxAge` (1 hour by default, at most the counter margin, `WithIDMaxAge`) behind it is refused as `ErrInvalid`. A retry inside `IDMaxAge` replays the first decision with the total of the first answer and counts once, while its key is among the counter's last N keys (atoom keeps 16 on DynamoDB and 128 in memory; quota does not raise it). A retry whose key was evicted may count again, which is accepted because counters are approximate.
- **The Plan loader and the calendar periods.** A Plan is a document per product, with lines of meter, period (calendar month or day, UTC), default ceiling, scope (customer or organization) and fail mode, validated on load ([0003](docs/decisions/0003-the-plan-document.md)). It holds no price. Plans are not signed, by design.
- **Customer limits and `Usage`.** `SetLimit`, `GetLimit` and `DeleteLimit` store a customer's own ceiling for a meter as an item beside its counters, with no time to live. `Admit` uses the stored limit if there is one, else the Plan line's default ceiling; `WithLimitCache(ttl)` is an optional in-process cache, off by default. `Usage` returns, for each meter of the Plan with a scope, the period, the counter's value, the ceiling and its source, the reset time and `Approximate`, by point reads only ([0006](docs/decisions/0006-a-customers-limit-is-stored-beside-its-counters.md)).
- **`quota.InvalidError` and `quota.InvalidReason`:** an `ErrInvalid` that carries a reason (`product`, `meter`, `scope`, `scope_id`, `amount`, `id`, `id_time`, `ceiling`, `key`) and the field at fault. `errors.Is(err, ErrInvalid)` still holds.
- **The `Counter` interface, `Memory` and `countertest`.** `Counter` has `Add`, `Get`, `PutItem`, `GetItem` and `DeleteItem`, all single-key. `Memory` is the in-memory counter and models atoom's last-N idempotency keys (`WithKeyLimit`, 128 by default). `countertest.Run` is the contract test every `Counter` runs; `Memory` and the adapter both pass it.
- **`atoomstore`, the adapter to atoom's store port, pinned to atoom v0.16.0.** `atoomstore.New(client)` serves `Counter` from the generated Connect client of the store port, so any atoom driver (DynamoDB, memory) can hold the counters. It never sends a `Transact` with a condition, and none with more than one write, because atoom's DynamoDB driver would turn a condition on an unwritten key into a `ConditionCheck` that the product's role does not hold (the role needs GetItem, BatchGetItem, UpdateItem, PutItem and DeleteItem). `Store.Check` refuses a driver without counters or the idempotency key ([0004](docs/decisions/0004-counter-keys-and-store.md), which also records the owner's decisions of 2026-12-10: N stays at DynamoDB's default, reads stay linearizable).
- **quota is a block ([0007](docs/decisions/0007-quota-is-a-block.md)).**
  - **The contract `quota.v1alpha1.QuotaService`** (`proto/quota/v1alpha1/quota.proto`) with `Admit`, `SetLimit`, `GetLimit`, `DeleteLimit` and `Usage`, each the Go call of the same name, and its generated Go code in `gen/` (buf, `protoc-gen-go`, `protoc-gen-connect-go`). The recipes `just generate`, `just generate-check` and `just proto-breaking` keep the code current and compare the contract with the last release. The contract is `v1alpha1`: it may change in any release.
  - **Package `quotablock`:** `New(Options{Counter, Plans, Rules, QuotaOptions})`, `Block.Handler()` for a socket, and `Block.InProcess()` for the generated client over atoom's `socket.InProcess`. The in-process client is the way a Go host calls quota. A refused call is a Connect error with atoom's `Refusal` detail and a reason from quota's own list; an `Admit` that the ceiling refuses, or that the store could not answer, is an `AdmitResponse` with its outcome and HTTP status (402 or 503).
  - **The rules hook** `quotablock.Rules` (`Decide(ctx, Request) error`), asked before every call and before the Plan, with the operation, product, scope, scope id, meter and the caller's opaque authorization. There is no default (`New` refuses a block without rules), with `AllowAll` and `DenyAll` for tests.
  - **`quotablock.BindProducts`** binds each caller of a host to the products it may name, and refuses an unknown caller or an unbound product with one and the same `permission_denied`, reason `rule`.
  - **The kit, package `conformance`:** 14 cases through a client of the contract (`Plans`, `Rules`, `Run`, `Target`, and `Outage` to take a counter down), run here through the handler in-process over `Memory` and over the adapter.
  - **[The contract page](docs/quota-block.md).**
- **The decision records 0001 to 0007 and [the plan](docs/plan.md).** Decided by the owner on 2026-12-10: the sidecar for a consumer in another language is Go with no Rust twin (design only: [0005](docs/decisions/0005-polyglot-sidecar.md)); the Plans are fixed at block start; a host with several callers binds caller to product.
- **The tests:** table tests for the plan, the periods and `Admit`; concurrency tests with `Memory` (a burst of 8 at 99 of 100 admits exactly one, 1,000 callers admit exactly the ceiling, 50 repeats of one operation count once); the contract tests of `Counter`; the block tests and the conformance kit.

### Not in this release

- **A thin main** for the block (a process for a consumer in another language), which waits for the first such consumer.
- **A move into atoom.** The block lives here until its second consumer; after the move, Go hosts use only the in-process client and the core API of package `quota` stops being public.
- Everything in steps 2 to 4 of [the plan](docs/plan.md). Step 2 was built afterwards, in url-shortener v1.59.0.
