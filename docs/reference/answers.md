# What each answer and refusal means

What each answer, error and refusal of quota means.

A question gets either an answer that says what was decided, or an error that says why no decision was made.

**State: released.**

If you use the [Go client](go-client.md), read its decision first. The rest of this page is what the service sends.

## What the Go client decides

| `d.Reason` | `d.Work` | What happened | Alert |
|---|---|---|---|
| `admitted` | yes | Counted, or already counted under this id | no |
| `flagged` | yes | The database gave no verdict, and the Plan says `open` | yes |
| `exhausted` | no | The limit is reached | no |
| `unavailable` | no | The database gave no verdict, and the Plan says `closed` | no |
| `no_answer` | your rule | The service did not answer | when it goes on |
| `fault` | no | Something is wrong that waiting does not mend | yes |
| `bad_id` | no | The id that your customer sent is not one quota takes | no |

`d.Alert` says the same as the last column; it can also be set when the service reports that it cannot check tokens.

## What the service answers

A question that can be decided gets an answer, never an error:

| `outcome` | `http_status` | Meaning |
|---|---|---|
| `OUTCOME_ADMITTED` | 200 | Do the work |
| `OUTCOME_EXHAUSTED` | 402 | The limit would be passed. Nothing was counted |
| `OUTCOME_UNAVAILABLE` | 503 | The database gave no verdict and the Plan says `closed`. This says nothing about the limit |

`http_status` is a suggestion for what your product answers its own caller.

Two marks can come with `OUTCOME_ADMITTED`:

- `replayed`: this id was admitted before, and nothing was counted now.
- `flagged`: the database gave no verdict and the Plan says `open`.

**A flagged or unavailable attempt may have been counted:** the database can have added it and lost the answer. quota never adds it later and never takes it back. A retry with the same id counts it once at most, as long as [the id is still remembered](../how-it-works/ids-and-periods.md#for-how-long).

## Errors

An error is a [Connect](https://connectrpc.com/docs/protocol#error-codes) error. Most carry a short reason word and, for a bad request, the name of the field.

| Code | Reason | When |
|---|---|---|
| `invalid_argument` | `product` | the service has no Plan for this product |
| `invalid_argument` | `meter` | the Plan does not list this meter, that is, this thing to count |
| `invalid_argument` | `scope` | not set, or not the scope of the meter (`customer` or `organization`) |
| `invalid_argument` | `scope_id` | not a valid customer or organization id |
| `invalid_argument` | `amount` | below 1 or above 2^53-1 |
| `invalid_argument` | `id` | not a lower-case UUIDv7 |
| `invalid_argument` | `id_time` | the id's time is more than 2 minutes in the future or more than an hour in the past |
| `invalid_argument` | `ceiling` | a limit below 0 or above 2^53-1 |
| `invalid_argument` | `timestamp` | `valid_from` or `at` is not a valid time |
| `invalid_argument` | `key` | the counter's name would be too long. Valid values do not reach this |
| `unauthenticated` | | the token was not accepted |
| `permission_denied` | | your program is not on the list of callers, or has not the right for this call |
| `unavailable` | `store` | the database did not answer `SetLimit`, `GetLimit`, `DeleteLimit` or `Usage` |
| `unavailable` | `keys` | the service cannot fetch the keys that it checks tokens with |
| `unavailable` | `busy` | too many calls are running in this copy |
| `deadline_exceeded` | `deadline` | the call's time ran out |
| `canceled` | `canceled` | the caller went away |
| `internal` | `internal` | a fault in the service |

A connection that the service has refused can also answer `unavailable` without a reason. The Go client handles this; a client of your own must follow [the client rules](../../client/testdata/README.md).

## Which ids are taken

A customer or organization id is 1 to 128 characters of `A-Z a-z 0-9 . _ : + = @ ~ * -`. An e-mail address is refused, and so is a pseudonym of [audit](https://github.com/truvity/audit)'s form. Do not use personal data as an id.

**Next:** [the calls and their fields](api.md).
