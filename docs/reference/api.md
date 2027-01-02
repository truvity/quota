<!-- Made from proto/quota/v1alpha1/quota.proto. Do not edit: run UPDATE_DOCS=1 go test -run TestAPIPage . -->

# The calls and their fields

The five calls of quota's API, `quota.v1alpha1.QuotaService`, and the fields of each request and answer.

**State: released**, as version `v1alpha1`: it may change in any release, and the [changelog](../../CHANGELOG.md) says when it does.

A program calls it over HTTPS with [Connect](https://connectrpc.com/). A Go program uses the [Go client](go-client.md) and does not
call it directly. What the answers mean is on [Answers and refusals](answers.md). The source is
[quota.proto](../../proto/quota/v1alpha1/quota.proto).

## The five calls

QuotaService is served by quota-service, and by quota's other ways to run. A Plan is the file that lists what is counted (the meters), each with its default limit. The field names say "ceiling" for the limit: the highest count in one period, a UTC month or day.

| Call | Request | Answer | What it does |
|---|---|---|---|
| `Admit` | [AdmitRequest](#admitrequest) | [AdmitResponse](#admitresponse) | one attempt of one operation: counted and admitted, or refused at the limit |
| `SetLimit` | [SetLimitRequest](#setlimitrequest) | [SetLimitResponse](#setlimitresponse) | sets a customer's own limit for a meter, replacing what was stored |
| `GetLimit` | [GetLimitRequest](#getlimitrequest) | [GetLimitResponse](#getlimitresponse) | a customer's stored limit for a meter, if there is one |
| `DeleteLimit` | [DeleteLimitRequest](#deletelimitrequest) | [DeleteLimitResponse](#deletelimitresponse) | removes a customer's stored limit: the Plan's default applies again |
| `Usage` | [UsageRequest](#usagerequest) | [UsageResponse](#usageresponse) | how much of each meter a customer has used, for a page that shows it |

## Requests, answers and their values

### Scope

Scope says whose counter it is: one counter per customer, or one per organization, never both for one meter.

| Value | Meaning |
|---|---|
| `SCOPE_UNSPECIFIED` | not set: a request must name a scope |
| `SCOPE_CUSTOMER` | one counter per customer id |
| `SCOPE_ORGANIZATION` | one counter per organization id |

### Outcome

Outcome is what Admit decided.

| Value | Meaning |
|---|---|
| `OUTCOME_UNSPECIFIED` | never sent |
| `OUTCOME_ADMITTED` | the action may run: counted now, or counted by an earlier attempt of the same id (replayed), or admitted although the database gave no verdict (flagged) |
| `OUTCOME_EXHAUSTED` | the limit would be passed; nothing was counted. The product answers 402 |
| `OUTCOME_UNAVAILABLE` | the database gave no verdict and the Plan says to refuse then ("closed"); not a statement about the limit, and the attempt may have been counted. The product answers 503 |

### LimitSource

LimitSource says where a limit came from.

| Value | Meaning |
|---|---|
| `LIMIT_SOURCE_UNSPECIFIED` | not known: the limit could not be read |
| `LIMIT_SOURCE_CUSTOMER` | the customer's own limit, in force |
| `LIMIT_SOURCE_DEFAULT` | the customer has no limit of its own in force: the default of the Plan |

### AdmitRequest

AdmitRequest is one attempt of one operation, that is, of one piece of work.

| Field | Type | Meaning |
|---|---|---|
| `product` | string | the product whose Plan holds the meter |
| `scope` | Scope | the scope that the Plan gives the meter; another scope is refused (reason `scope`), so one meter is never counted both by customer and by organization |
| `scope_id` | string | the customer id or the organization id: never personal data; 1 to 128 of `A-Z a-z 0-9 . _ : + = @ ~ * -`, and neither an e-mail address nor a pseudonym |
| `meter` | string | a meter of the product's Plan |
| `amount` | int64 | the units of this attempt, 1 to 2^53-1 |
| `id` | string | the operation id: a lower-case UUIDv7 (an id that starts with the time it was made) that the caller makes once and keeps for every retry; its time picks the period |
| `authorization` | bytes | for the host's own rules when quota runs inside a program; quota-service does not read it |

### AdmitResponse

AdmitResponse is the decision.

| Field | Type | Meaning |
|---|---|---|
| `outcome` | Outcome | admitted, exhausted or unavailable |
| `flagged` | bool | admitted although the database gave no verdict, because the Plan says to let work pass then ("open"). The amount may or may not have been counted: a count that reached the database can stand although its answer was lost or late. quota does not count it later by itself. The caller records the flag |
| `replayed` | bool | an earlier attempt with the same id had been admitted, so this one counted nothing; `total` is the total of that first answer |
| `key` | string | the name of the counter: `product/scope-id/meter/period` |
| `period` | string | the period of the counter: "2026-12" or "2026-12-10" |
| `resets_at` | Timestamp | the instant the period ends and the counter starts again from 0 |
| `ceiling` | int64 | the limit in force; 0, with `limit_source` unspecified, when the limit could not be read |
| `limit_source` | LimitSource | where the limit came from |
| `total` | int64 | the count after this attempt; 0 when there is no number (unavailable, flagged, exhausted) |
| `remaining` | int64 | the units left under the limit; 0 in the same cases |
| `http_status` | int32 | what a product answers: 200 admitted, 402 exhausted, 503 unavailable |

### SetLimitRequest

SetLimitRequest sets the limit of one customer for one meter. It replaces the stored limit whole and is last write wins.

| Field | Type | Meaning |
|---|---|---|
| `product` | string | a product with a Plan |
| `scope` | Scope | the scope that the Plan gives the meter |
| `scope_id` | string | the customer or organization id, as for Admit |
| `meter` | string | a meter of the product's Plan |
| `ceiling` | int64 | the most units admitted in one period, 0 to 2^53-1; 0 admits nothing, which is how a product blocks a customer |
| `valid_from` | Timestamp | optional: before it the limit counts as absent and the default applies. Unset means in force at once |
| `authorization` | bytes | for the host's own rules when quota runs inside a program; quota-service does not read it |

### SetLimitResponse

SetLimitResponse says the limit was written.

No fields.

### GetLimitRequest

GetLimitRequest names one customer's limit for one meter.

| Field | Type | Meaning |
|---|---|---|
| `product` | string | a product with a Plan |
| `scope` | Scope | the scope that the Plan gives the meter |
| `scope_id` | string | the customer or organization id |
| `meter` | string | a meter of the product's Plan |
| `authorization` | bytes | for the host's own rules when quota runs inside a program; quota-service does not read it |

### GetLimitResponse

GetLimitResponse is the stored limit, whether or not it is in force yet.

| Field | Type | Meaning |
|---|---|---|
| `found` | bool | whether a limit is stored; when false the other fields are unset |
| `ceiling` | int64 | the stored limit |
| `updated_at` | Timestamp | the time of the write, by the clock of the server that wrote it |
| `valid_from` | Timestamp | the instant it takes effect; unset means it was in force at once |

### DeleteLimitRequest

DeleteLimitRequest names the limit to remove.

| Field | Type | Meaning |
|---|---|---|
| `product` | string | a product with a Plan |
| `scope` | Scope | the scope that the Plan gives the meter |
| `scope_id` | string | the customer or organization id |
| `meter` | string | a meter of the product's Plan |
| `authorization` | bytes | for the host's own rules when quota runs inside a program; quota-service does not read it |

### DeleteLimitResponse

DeleteLimitResponse says the limit is gone; deleting a limit that was not there is the same answer.

No fields.

### UsageRequest

UsageRequest asks for the standing of one customer or organization, for a page that shows it.

| Field | Type | Meaning |
|---|---|---|
| `product` | string | a product with a Plan |
| `scope` | Scope | selects the meters: those of the Plan that have this scope |
| `scope_id` | string | the customer or organization id |
| `at` | Timestamp | picks the period of each meter: the one the time falls in. Unset means now. Counts are removed some days after their period ends (7 by default) and then read as 0 |
| `authorization` | bytes | for the host's own rules when quota runs inside a program; quota-service does not read it |

### UsageResponse

UsageResponse is the standing, ordered by meter name.

| Field | Type | Meaning |
|---|---|---|
| `meters` | list of MeterUsage | empty when the Plan has no meter of the scope |

### MeterUsage

MeterUsage is the standing of one meter for one customer in one period.

| Field | Type | Meaning |
|---|---|---|
| `meter` | string | the meter |
| `period` | string | the period: "2026-12" or "2026-12-10" |
| `used` | int64 | the count, 0 if nothing was counted in the period; it may be above `ceiling` after a limit was lowered |
| `ceiling` | int64 | the limit: the customer's own if one is in force, else the default of the Plan |
| `limit_source` | LimitSource | which of the two |
| `resets_at` | Timestamp | the instant the period ends and the counter starts again from 0 |
| `approximate` | bool | always true: a count says what quota let through, which can differ from what was done; do not bill from it |
