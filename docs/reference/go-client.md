# The Go client

What you can tell quota's Go client, and how long it waits for the service.

**State: released.** Get it with `go get github.com/truvity/quota/client@v0.9.0`. Use the client and the service of the same version: nothing is promised across versions.

The client is a module of its own and needs only Connect and protobuf. A complete program is in [example_test.go](../../client/example_test.go); how to use it step by step is on [Connect a product](../guides/connect.md).

## What you give it

`client.New` takes a `client.Config`:

| Field | What it is | Required |
|---|---|---|
| `BaseURL` | The service's address, `https://host:port` | yes |
| `NewTransport` | A function that returns a new HTTP transport on every call, with its own connections and your TLS settings | yes |
| `Tokens` | Where the token comes from. `client.FileToken(path)` reads the file that Kubernetes writes, again after a minute and when the token is refused | yes |
| `NoAnswer` | For each meter (each thing you count), `client.Refuse` or `client.LetPass` when the service does not answer | yes |
| `Hooks` | Functions for your log and metrics: `Decided` for each question, `Called` for the other calls | `Decided` is required with `LetPass` |
| `Times` | Other time limits | no |
| `MaxRepeats` | How many second tries may run at once; above it a question gets one try | no, 8 |

Make **one client for the process.**

A transport must do what `*http.Transport` does: report each connection through `net/http/httptrace`, have `CloseIdleConnections`, and have its own time limits for idle connections and handshakes.

## Time limits

| `Times` field | Default | What it limits |
|---|---|---|
| `Total` | 500 ms | the whole question, both tries and the pause |
| `FirstTry` | 200 ms | the first try |
| `Pause` | 50 ms | the wait before the second try |
| `PauseJitter` | 20 ms | the random part of the pause, more or less |
| `AlertAfter` | 5 min | how long "no answer" may go on before an alert |
| `Plain` | 2 s | `SetLimit`, `GetLimit`, `DeleteLimit` and `Usage`, when your context has no deadline |
| `PlainMax` | 30 s | the longest such a call takes, whatever your deadline |

These values are first guesses; they have not been measured in a cluster.

## Asking

`Admit(ctx, request)` returns a `Decision`: do the work or not (`Work`), why (`Reason`), and whether someone should look (`Alert`). The reasons are on [Answers and refusals](answers.md#what-the-go-client-decides).

It returns an error in two cases only, and then you must not do the work:

- your context was cancelled or ran out of time;
- the meter has no rule in `NoAnswer` (`client.ErrNoRule`).

Options and helpers:

- `client.IDFromCustomer()` says that the id came from your customer, so a bad id is their fault (`bad_id`) and not yours.
- `client.OperationIDFor(id, parts...)` makes an [id for one piece of work](../how-it-works/ids-and-periods.md#one-id-for-one-piece-of-work) from the customer's id and the content.

## The other calls

`SetLimit`, `GetLimit`, `DeleteLimit` and `Usage` are plain calls: one try, no rule for no answer. Their error is a Connect error with the code and the reason word. Their fields are on [the calls and their fields](api.md).

## What the hooks get

The meter, the decision or call, the error code and reason word, the number of tries and the time. Never a token, a customer id or an operation id.
