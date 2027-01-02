# The quota block

`quota.v1alpha1.QuotaService`: admit a paid or limited action before it runs, keep a customer's own ceiling, and read the standing of a customer's meters. The contract is [quota.proto](../proto/quota/v1alpha1/quota.proto); this page is its rules in prose, and the kit holds every implementation to them.

It is a block in the sense of [atoom's record 0008](https://github.com/truvity/atoom/blob/master/docs/decisions/0008-blocks.md), decided in [0007](decisions/0007-quota-is-a-block.md): a contract with a kit, built from a port, with its dependencies passed in and its rules supplied by its host. It lives in this repository and stays here ([0009](decisions/0009-quota-stays-its-own-project.md)). The Go implementation is the package `quota`; the package `quotablock` serves the contract over it. The decisions behind each rule are the [records](decisions/README.md), which this page links and does not restate.

`quota-service` serves this contract over the network, released in v0.8.0 ([0011](decisions/0011-quota-service.md), [its chart](../charts/quota-service/README.md), [integrating](integrating.md#with-quota-service)); it is the normal way. This page describes the contract, which did not change, and the block and the sidecar, the older ways, supported until the last user has moved.

## What it is built from

| Dependency | What the block asks of it |
| --- | --- |
| the [store port](https://github.com/truvity/atoom/blob/master/store/docs/store-port.md) | `Add` with its idempotency key and `Get`; no condition on any transaction ([0004](decisions/0004-counter-keys-and-store.md)). In Go, the package `atoomstore` serves it as the `quota.Counter`; `quota.Memory` is the in-process one for tests |
| a store of customers' limits | one limit by product, scope, scope id and meter: get, put and delete ([0006](decisions/0006-a-customers-limit-is-stored-beside-its-counters.md), amended). In Go, the interface `quota.Limits`, which the product writes over its main database; `quota.MemoryLimits` is the in-process one for tests, and `limitstest` the kit for it. `quota.ItemLimits(store)` keeps limits beside the counters, for a product that wants one store. Where a limit lives depends on the way quota runs, [below](#where-a-customers-limit-lives) |
| the host | the Plans (one per product), the rules, and the options of the implementation (clock, id bounds, limit cache) |

The host passes them in (`quotablock.Options`); the block looks nothing up.

### Where a customer's limit lives

| The way quota runs | Where the limit is kept | Who writes it |
| --- | --- | --- |
| `quota-service`, the normal way | a table of the service's own, beside the table of the counters ([0011](decisions/0011-quota-service.md#limits-move-to-the-service)); [back it up](../charts/quota-service/README.md#back-up-and-restore-the-limits-table) | the service, on `SetLimit` from a caller with the right `limits` |
| the library in a Go product (older) | the product's own database, through the product's `quota.Limits` | the product |
| `quota-sidecar` (older) | the counters' store, beside the counters (`ItemLimits`, [0008](decisions/0008-the-sidecars-deployment-shape.md)) | the sidecar, on `SetLimit` |

## The calls

| Call | What it does | The Go call |
| --- | --- | --- |
| `Admit` | adds the amount to the counter of (product, scope id, meter, period) in one atomic write that refuses at the ceiling, with the operation id as the idempotency key; answers a decision | `Quota.Admit` |
| `SetLimit` | stores a customer's own ceiling for a meter, replacing what was stored; optionally from a later time | `Quota.SetLimit` |
| `GetLimit` | the stored limit, whether or not it is in force yet, and whether there is one | `Quota.GetLimit` |
| `DeleteLimit` | removes the stored limit, so the Plan's default applies again; deleting nothing is not an error | `Quota.DeleteLimit` |
| `Usage` | for each meter of the Plan with the request's scope, ordered by name: the period, the counter, the ceiling in force and its source, the reset time, always `approximate` | `Quota.Usage` |

The semantics are those of the records: consume on attempt, no reservation, no refund ([0002](decisions/0002-admission-consumes-on-attempt.md)); the operation id is a canonical lower-case UUIDv7 whose time picks the period and is held to the clock, 2 minutes ahead and (by default) an hour behind, and an id that a client chose is [bound to the content of the work](integrating.md#one-id-counts-for-one-piece-of-work) before it goes to `Admit`; a replay answers the total of its first answer while its key is among the counter's last N ([0002](decisions/0002-admission-consumes-on-attempt.md), [0004](decisions/0004-counter-keys-and-store.md)); a customer's limit replaces the line's default ceiling, a default of 0 admits nothing without one, and a limit set below the counter refuses until the period ends ([0006](decisions/0006-a-customers-limit-is-stored-beside-its-counters.md)).

### What `Admit` answers

An `Admit` that can be decided is an `AdmitResponse`, never an error:

| `outcome` | Meaning | `http_status` | Other fields |
| --- | --- | --- | --- |
| `ADMITTED` | the action may run | 200 | `total` and `remaining` after this attempt; `replayed` when an earlier attempt of the same id was counted (`total` is then the first answer's); `flagged` when the line fails open and the store gave no verdict (the amount [may or may not have been counted](#a-flagged-or-unavailable-attempt-may-be-counted); `total` and `remaining` are 0) |
| `EXHAUSTED` | the ceiling would be passed; nothing was counted | 402 | `ceiling` and `limit_source`; `total` and `remaining` are 0, because the store's refusal does not carry the counter |
| `UNAVAILABLE` | the store gave no verdict and the line fails closed; not a statement about the ceiling | 503 | `total` and `remaining` are 0 |

#### A flagged or unavailable attempt may be counted

"The store gave no verdict" means that the counters' or the limits' store did not answer quota in time, or answered with a fault. quota then does not know whether the attempt was counted. This holds for the library, the sidecar and the service, which decide by the same code.

- **Not counted** when the read of the customer's limit failed: the add was never sent.
- **Perhaps counted** when the add was sent: the store can have made it and lost or delayed the answer. In `quota-service` this includes a slow store that ran out of the service's time limit.
- quota never counts it later by itself, and never takes it back. A repeat with the same id counts it once, or answers the first count again (`replayed`), within the limits of a replay above.

`key`, `period` and `resets_at` are set in every answer. `ceiling` and `limit_source` are set when the limit was read before the store failed, and are 0 and unspecified when the read itself failed. **The fail mode is the Plan's line's** (`open` or `closed`, no default, [0003](decisions/0003-the-plan-document.md)), a host's declaration, and the response says what it did and not which mode it was: `UNAVAILABLE` is closed, `flagged` is open. The limit calls and `Usage` have no fail mode: a store that does not answer is an error to the caller, `unavailable`, reason `store`.

## Plans, scopes and ids

- **The Plans are the host's declaration.** `quotablock.New` takes the Plans, one for each product, as `quota.New` does; a call names a product that has one and a meter that its Plan holds, and any other is refused (`product`, `meter`). A Plan is not signed and the block does not verify one: it is trusted by its delivery path, the product's code or its own project configuration, behind review, release and project isolation (decided 2026-12-10, [0003](decisions/0003-the-plan-document.md)). The Plans are fixed at block start (decided 2026-12-10): a product redeploys to change them, and a reload may come later ([the plan](plan.md)).
- **A scope** is `SCOPE_CUSTOMER` or `SCOPE_ORGANIZATION`, and must be the scope of the meter's line: a request with the other is refused (`scope`), so one meter is never counted twice. `SCOPE_UNSPECIFIED` is refused.
- **A scope id** is the customer's or organization's id: 1 to 128 characters of `A-Z a-z 0-9 . _ : + = @ ~ * -`, opaque and never personal data. An e-mail address and a pseudonym are refused. audit takes the same ids in a usage event, so an id that is counted here can be recorded there.
- **The authorization** of a call is opaque bytes that the block hands to the rules and never reads. It stays on every request (decided 2026-12-10); a host that does not use it sends nothing.

## The rules

The host supplies the rules (atoom's 0008): `Options.Rules`, asked **before every call**, after the form of the request is checked (the scope is set, a timestamp is valid) and **before the Plan is consulted**, so that a caller who may not ask learns nothing of the Plans. The rules see:

```go
type Request struct {
    Op            Op          // OpAdmit, OpSetLimit, OpGetLimit, OpDeleteLimit or OpUsage
    Product       string
    Scope         quota.Scope
    ScopeID       string
    Meter         string      // empty for OpUsage
    Authorization []byte      // opaque, from the request
}
type Rules interface { Decide(ctx context.Context, r Request) error }
```

- **A nil return allows the call.** An error refuses it: a `*connect.Error` goes to the caller as it is (a host that answers with its own reasons), and any other error is `permission_denied`, reason `rule`, with nothing of its text.
- **The operations split by what they are for.** `OpAdmit` is the product's request path, for any caller that may do the action. `OpSetLimit` and `OpDeleteLimit` are the product's admin path, made when a customer's plan changes. `OpGetLimit` and `OpUsage` are reads, for an admin panel. A host with one in-process consumer that is the only caller may allow all; a host with more tells them apart here, and binds each caller to its products.
- **There is no default.** `quotablock.New` refuses options without `Rules`. `AllowAll()` allows every call, for tests and for a host that has decided who may call by giving the client to one consumer; `DenyAll()` refuses every call.
- **A host with several callers binds each to its products** (next section).
- **The caller is the host's to find in the context:** a peer from the socket, or what the host's interceptor put there (`Handler(opts...)` and `InProcessWith` take handler options). The block knows no identity.

### Binding callers to products

The block trusts the `product` of a request as far as the rules allow it, so a host that serves more than one caller must bind each caller to the products it may name ([0007](decisions/0007-quota-is-a-block.md), 2026-12-10). `quotablock.BindProducts` is the helper:

```go
rules := quotablock.BindProducts(
    func(ctx context.Context) (string, bool) { return callerFromMyInterceptor(ctx) }, // the host's way to find the caller
    map[string][]string{"billing-service": {"url-shortener"}, "admin-panel": {"url-shortener", "other-product"}},
    quotablock.AllowAll(), // next: what a bound caller may do; a rule that tells Admit from SetLimit when the binding is not the whole rule
)
```

A call is denied, and `next` is not asked, when the function finds no caller, when the caller has no entry, or when the product is not one of the caller's (an empty or unknown product included). Every denial is the same plain refusal, `permission_denied` with reason `rule`, so a caller learns nothing of which products exist, which callers exist, or which products another caller has; the rules run before the Plan is consulted. A call that passes goes to `next`, whose answer stands. The table is copied when the rules are built. A nil function or a nil `next` denies every call. A host behind a gate that verifies workload tokens takes the caller from the gate's verified workload name.

## Refusals

A refusal of a call is a Connect error with the `atoom.common.v1alpha1.Refusal` detail of atoom's [common](https://github.com/truvity/atoom/blob/master/common/docs/refusal.md): a reason from this closed list and the path of the field at fault, never a value. The reasons are quota's own (atoom keeps no shared list); the same table is in the proto.

| Code | Reason | Field | When |
| --- | --- | --- | --- |
| `invalid_argument` | `product` | `product` | the product has no Plan |
| `invalid_argument` | `meter` | `meter` | the product's Plan has no line for the meter |
| `invalid_argument` | `scope` | `scope` | unset, or not the scope of the meter's line (`Usage`: not customer or organization) |
| `invalid_argument` | `scope_id` | `scope_id` | empty, longer than 128, with a character other than `A-Z a-z 0-9 . _ : + = @ ~ * -`, or an e-mail address or a pseudonym |
| `invalid_argument` | `amount` | `amount` | below 1 or above 2^53-1 |
| `invalid_argument` | `id` | `id` | not a canonical lower-case UUIDv7 |
| `invalid_argument` | `id_time` | `id` | the time of the id is more than 2 minutes ahead of the clock, or more than the maximum age behind it (1 hour by default) |
| `invalid_argument` | `ceiling` | `ceiling` | below 0 or above 2^53-1 |
| `invalid_argument` | `key` | `scope_id` | the key of the counter or of the limit would be longer than the store port takes (not reachable with valid parts; kept as a guard) |
| `invalid_argument` | `timestamp` | `valid_from`, `at` | not a valid timestamp |
| `permission_denied` | `rule` | | the host's rules refused the call |
| `unavailable` | `store` | | the store did not answer `SetLimit`, `GetLimit`, `DeleteLimit` or `Usage`, or a stored limit could not be read |
| `canceled` | `canceled` | | the caller went away |
| `deadline_exceeded` | `deadline` | | the caller's deadline passed |
| `internal` | `internal` | | a fault of the block or of its store adapter (a `Counter` that breaks its contract) |

In Go, `quota.InvalidError` carries the reason and the field out of the core (`quota.InvalidReason(err)`), and the handler turns it into the detail. `refusal.Strip` of atoom's `common` removes the detail at an edge that faces a public caller.

## The kit

The kit (package `conformance`) speaks the contract only. It declares its own Plan (`conformance.Plans()`: one product, `kit`, with a customer meter that fails closed, one that fails open, an organization meter by day and a customer meter with a default of 0) and its own rules (`conformance.Rules()`: a scope id that starts with `kit-refused-` is refused for every call; one that starts with `kit-readonly-` may `Admit`, `GetLimit` and `Usage` but not `SetLimit` or `DeleteLimit`; one that starts with `kit-needauth-` needs the authorization `kit-token`). The block under test is started with both, with the default id bounds. Every case writes under scope ids of its own run, so the kit can run again against the same store. The cases that take the store down need `Target.Outage`; without it they are reported as skipped, and a skip is not a pass.

| Case | What it holds the block to |
| --- | --- |
| `admit_under_at_and_over_the_ceiling` | under, at and over the ceiling; the key, period and reset time; a refusal is a decision with 402 and is not metered; an attempt that does not fit is refused whole |
| `a_replay_answers_the_first_total` | the same id counts once and answers the total of its first answer, also after another operation and at the ceiling |
| `a_burst_admits_exactly_the_ceiling` | 20 concurrent attempts at a ceiling of 5 admit exactly 5 |
| `the_scope_of_the_line_decides` | an organization meter counts by organization and by day; a customer's counter is another; the other scope is refused |
| `admit_refusals_have_their_reasons` | 19 malformed requests, each with its code, reason and field, and none of them counts |
| `a_customers_limit_replaces_the_default` | a default of 0 admits nothing; a limit admits up to it; lowered, raised, replaced whole; set below the counter it refuses; `limit_source` and `Usage` follow |
| `a_limit_can_wait_and_can_go` | a limit not yet in force counts as absent and `GetLimit` still returns it; delete restores the default; deleting nothing is fine |
| `usage_is_the_standing_of_each_meter` | the meters of the scope, by name, with used, ceiling, source, period, reset and `approximate`; a past period; reading writes nothing |
| `limit_and_usage_refusals_have_their_reasons` | 18 malformed limit and usage requests, with their reasons; none writes |
| `the_hosts_rules_decide` | each of the five calls refused in a refused scope, `permission_denied/rule`; rules before the Plan; the request path allowed and the admin path refused; a refused call does nothing |
| `the_authorization_reaches_the_rules` | the opaque authorization decides in the rules |
| `a_store_down_fails_closed` | `UNAVAILABLE`, 503, never `EXHAUSTED`, nothing counted |
| `a_store_down_fails_open_and_flags` | `ADMITTED` with `flagged`, 200; nothing is counted, because the kit's store is down and the add never reaches it |
| `a_store_down_is_unavailable_to_the_limit_calls` | `unavailable/store` for the four other calls; a failed set wrote nothing |

The tests of this repository run the kit through the handler in-process over `quota.Memory` and `quota.MemoryLimits` (behind `conformance.NewOutage`, which takes both stores down with one switch) and over the `atoomstore` adapter on its fake of the store port, and fail unless every case ran. The second run also holds the adapter to the rule of [0004](decisions/0004-counter-keys-and-store.md): no `Transact` with a condition, and exactly one write. A third test shows that a host that allows everything fails the kit's rules cases. What the kit cannot test is in the package tests: the options, the rules' own refusals, a Quota shared with the host.

## Hosting the block

```go
counter, _ := atoomstore.New(storeClient) // or quota.NewMemory() in a test
b, err := quotablock.New(quotablock.Options{
    Counter: counter,
    Limits:  limits, // the product's own store of limits (quota.MemoryLimits in a test); required, with no default
    Plans:   plans,  // the host's declaration (not signed; see decisions/0003)
    Rules:   myRules,               // who may do what: the host's
    QuotaOptions: []quota.Option{quota.WithLimitCache(5 * time.Second)},
})
client, stop := b.InProcess() // the generated client over an in-memory transport (atoom's record 0009)
defer stop()
res, err := client.Admit(ctx, connect.NewRequest(&quotav1alpha1.AdmitRequest{ /* product, scope, scope_id, meter, amount, id */ }))
```

- **In-process:** `Block.InProcess` is `socket.InProcess(b.Handler())` and `NewQuotaServiceClient(hc, "http://quota", call.ClientOptions()...)`, as atoom's blocks are hosted. **On a socket:** a host mounts `b.Handler()` on `socket.Serve`; moving between the two is configuration. A consumer in another language calls the block as a process over ConnectRPC with a client generated from the proto.
- **A host that already has a `quota.Quota`** passes it as `Options.Quota` (and gives no `Counter`, `Limits` or `Plans` with it), so that the handler and its direct Go calls share the limit cache.
- **The thin main is `cmd/quota-sidecar`** ([0008](decisions/0008-the-sidecars-deployment-shape.md)). Built: the quota services and audit's emit service (the handler `emitterblock` of audit's release `emitter/v0.36.0`) on one UNIX socket behind atoom's guard, the exec probe and the check of the flags and Plans; each service registers itself in `internal/sidecar/services.go`. `--services` is a comma list of `quota` and `emit`, and `emit` alone is count-only mode: no Plan and no store, and the quota calls are not mounted (a client reads Unimplemented). It has no pseudonym key host: an event names a person by a ready pseudonym (`subject.pseudonym`), and one that names them by an identifier is refused (`keys`). The flags of `quota` are `--plan`, `--limit-cache-ttl` and `--store-socket`; those of `emit` are `--audit-table`, `--audit-product`, `--audit-release`, `--audit-scope`, `--audit-component` and `--audit-socket`. `check` takes every flag of `serve`, so a pipeline gives it exactly the arguments of the pod; it builds the services, opens no socket and dials nothing. With `--socket` it also requires what `serve` requires. A release publishes its image, `ghcr.io/truvity/quota/images/quota-sidecar` (`ghcr.io/truvity/quota/quota-sidecar` up to v0.7.1), built by GoReleaser's `kos:` block (no Dockerfile); the package is public. Releases after v0.7.0 attest the image: [checking a release](guides/check-a-release.md#the-sidecar-an-older-way).
- **A product with several pods, such as an API and a worker,** gives each pod a sidecar and a transport driver of its own, and all of them the same names. This matters for the emit service:
  - `--audit-component` and `--audit-scope` are the same in every pod. They name the program that writes the record, not the pod.
  - The name that the transport driver gives its messages (`--emitter` of atoom's NATS driver, which has no default since atoom v0.45.0) is exactly `<component>@<scope>` of those two flags. For example, with `--audit-component demo --audit-scope test` the driver gets `--emitter demo@test`.
  - The sidecar's starting line says that name, as `transport_emitter=demo@test`. The sidecar refuses a `--audit-component` or `--audit-scope` that holds `@`, a space or a control character, at start and in `check`.
  - **A wrong name is not refused by the sidecar.** `BuildMessage` and `SendMessage` succeed and the transport takes the message; audit's writer then puts it into quarantine, because the record's actor is not the emitter that the transport named. An outbox that deletes its rows on success looks healthy. So test it to the end: send one message from each pod and find it in the log.
- **Telemetry** is atoom's module [`atoom.id/otel`](https://atoom.id/otel). Nothing is sent and no port is opened unless an address is set or `--metrics` is given. The log on stderr stays as it is.
  - **Flags.** `--metrics unix:/run/quota/metrics.sock` or `--metrics 127.0.0.1:9090` gives the metrics to be read at `/metrics`, without TLS and without a check of the caller. A port alone, such as `:9090`, listens on every interface of the pod. The page shows the names of the products and meters, the volumes of their calls, the sidecar's version and what `OTEL_RESOURCE_ATTRIBUTES` holds. With `OTEL_SDK_DISABLED=true` the port still opens, and the page is empty. `--otel-allow-plain-http` lets the sidecar send over `http` to a collector that is not on loopback.
  - **Variables** are OpenTelemetry's. An env block copied from a neighbouring container brings these along, and they count for the sidecar. "Stops" is: the sidecar does not start, and exits with 2. `check` judges the same settings with the same status when it runs with the same environment, files and flags, and connects to nothing.

    | Variable | What it does | What a bad value does |
    | --- | --- | --- |
    | `OTEL_SDK_DISABLED` | `true` switches all sending off; no other variable of this table is then judged | any other value, such as `1`, is ignored |
    | `OTEL_EXPORTER_OTLP_ENDPOINT` | the base address: logs go to `/v1/logs` below it and metrics to `/v1/metrics`, so a usable address makes the sidecar send at once | stops: no `http://` or `https://` (such as `collector:4317`), a user in it, or `http` to a host that is not loopback without `--otel-allow-plain-http` (not when both exporters are `none`) |
    | `OTEL_EXPORTER_OTLP_LOGS_ENDPOINT`, `..._METRICS_ENDPOINT`, `..._TRACES_ENDPOINT` | the address of one signal, used as it is | stops, as the base address does |
    | `OTEL_EXPORTER_OTLP_PROTOCOL`, and per signal | only `http/protobuf` | stops, `grpc` included, also when no address is set |
    | `OTEL_LOGS_EXPORTER`, `OTEL_METRICS_EXPORTER` | `otlp` (the default) or `none` | stops, `console` and `prometheus` included, also when no address is set |
    | `OTEL_TRACES_EXPORTER` | traces are off unless it is `otlp` | stops, unless it is `otlp` or `none` |
    | `OTEL_EXPORTER_OTLP_TIMEOUT`, and per signal | milliseconds for one request; 10 seconds without it | stops when an address is set; else ignored |
    | `OTEL_EXPORTER_OTLP_CERTIFICATE`, `..._CLIENT_CERTIFICATE`, `..._CLIENT_KEY`, and per signal | the TLS files of an `https` address | stops: a certificate file that cannot be read, or a client certificate without its key |
    | `OTEL_EXPORTER_OTLP_HEADERS`, `..._COMPRESSION`, `OTEL_METRIC_EXPORT_INTERVAL` | read by the OpenTelemetry libraries | the sidecar starts, and a line on stderr says that the library reported a fault |
    | `OTEL_BLRP_*`, `OTEL_BSP_*`, `OTEL_TRACES_SAMPLER` | batching and sampling, read by the libraries | not tried |
    | `OTEL_SERVICE_NAME` | replaces `quota-sidecar` as the service's name | any value is taken, so a neighbour's name goes on the sidecar's telemetry without a word |
    | `OTEL_RESOURCE_ATTRIBUTES` | adds attributes to the telemetry and to the metrics page | stops when something is sent or `--metrics` is given, such as for a value without `=`; else ignored |

    Tried with the built sidecar on 2027-01-01, except the row that says "not tried". Only read in the module's source, not tried: the `..._LOGS_ENDPOINT` and `..._TRACES_ENDPOINT`, and the per-signal forms of the timeout and of the TLS files.
  - **Calls.** atoom counts the calls that the sidecar serves and makes (`rpc.server.call.duration`, `rpc.client.call.duration`, `atoom.rpc.errors`, `atoom.rpc.active`). It takes no `traceparent` from a caller.
  - **quota's counters:** `quota.decisions` by `product`, `meter` and `outcome` (a replayed decision counts too); `quota.store.failures` by `call`; `quota.emit.failures` by `reason`. An `Admit` that a store did not answer, and that the fail mode decided, is one decision and one store failure. A malformed call is no store failure, and the emitter's refusal of a caller's bad request is no emit failure; every message that the transport does not take is one, whatever code it answers with, unless the call was cancelled. A product or meter that is not in the Plans is `other`, and a reason that is no known word is `none`. No label holds a customer or an id. The two failure counters are there with the value 0 from the start, each with its service: `quota.store.failures` for every `call`, and `quota.emit.failures` for the emit service's own reasons and `none`; a series for another reason, and every series of `quota.decisions`, appears with its first count.
  - **Sent log lines** are filtered by atoom's list of fields: of quota's fields only a few are on it, so read stderr for the whole line.
  - A collector that is away or hangs makes no call wait or fail.
- **The log** is on stderr. A line about a store, a refusal at the ceiling or an audit message comes at most once a minute, with a count. The guard's lines about refused callers are not limited: one for each refused call. Where logs are sent, these lines are sent too. A stderr that cannot be written does not stop those of the sidecar's services: a call waits at most a tenth of a second for its own line, and lines beyond a short queue are dropped and counted in the next one. The guard's lines are written by the refused call itself.
- **Stopping** takes up to 11 seconds: 5 for the calls that run, then 1 for a scrape of the metrics, then 5 for the collector. The sidecar stops after the product's containers and within the same `terminationGracePeriodSeconds`, so set that to the product's own time to stop and 15 seconds more.
- **Memory.** The sidecar is a Go program: give its container a limit of 128 MB and set `GOMEMLIMIT=100MiB`. It took less on 8 CPUs than on 32; how much it takes beyond 32 was not measured. With the emit service, 100 calls at once and a small action table:
  - On 32 CPUs, v0.5.0 peaked at 120 MB under a limit of 128 MB, and at 93 MB with `GOMEMLIMIT=100MiB`; a limit of 64 MB without it was exceeded and the process killed. Measured once, on 2026-12-31.
  - On 8 CPUs, v0.6.0 peaked at 62 to 67 MB with telemetry off, at 67 to 78 MB while it sent to a collector that answers, and at 67 to 80 MB with a collector that never answers, with and without `GOMEMLIMIT=100MiB`; v0.5.2 peaked at 60 to 67 MB. Nothing was killed. Sending to a collector that answers, it also lived under a limit of 64 MB with `GOMEMLIMIT=51MiB`. Measured on 2027-01-01 on a busy machine, three runs of 4 seconds each, with metrics sent every second and traces off.
- **Regenerate** with `just generate`; `just generate-check` fails when `gen/` is not what buf makes from the proto.
