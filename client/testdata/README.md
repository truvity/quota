# The cases of the client rules

[cases.json](cases.json) is the table of [record 0011](../../docs/decisions/0011-quota-service.md#what-the-product-does) as data, so that a client in any language can be held to the same rules. A runner needs a server that it controls, and the client under test. The Go runner is [cases_test.go](../cases_test.go).

## The file

- `times`: the client's time values for every case, in milliseconds: `totalMs`, `firstTryMs`, `pauseMs`, `pauseJitterMs`, `alertAfterMs`. They are longer than the record's first guesses, so that a loaded machine does not fail a case.
- `cases`: each has a `name`, the `rule` of the meter for no answer (`refuse` or `letPass`), optionally its own `alertAfterMs`, and `steps`.

One case is one client. Its steps are questions (`Admit`), asked one after the other, each with an id of its own.

A step:

| Field | Meaning |
|---|---|
| `waitMs` | wait this long before the question |
| `idFromCustomer` | the caller says that the id came from its customer |
| `cancelAfterMs` | the caller cancels the question this long after it asked |
| `server` | what the server does with each request it gets, in order |
| `expect` | what the client must do |

What the server does with one request (exactly one of these):

| Field | The server |
|---|---|
| `answer` | answers 200 with this `AdmitResponse`, given in the JSON form of protobuf, sent in the encoding of the request |
| `error` | answers with the HTTP status `status` and a Connect error in JSON: `code`, and, if `reason` is there, one detail of the type `atoom.common.v1alpha1.Refusal` whose field 1 is the reason |
| `raw` | answers with this `status`, `contentType` and `body`, which is no Connect answer |
| `hang` | does not answer, and waits until the client gives the request up |
| `drop` | closes the connection without an answer |
| `reset` | resets the connection (TCP RST) without an answer |

What is expected:

| Field | Meaning |
|---|---|
| `work` | the decision: do the work or refuse it |
| `reason` | `admitted`, `flagged`, `exhausted`, `unavailable`, `no_answer`, `fault` or `bad_id` |
| `alert` | whether the decision asks for an alert |
| `tries` | the number of requests the server got |
| `code` | optional: the Connect code of the last error |
| `cancelled` | the client reports the caller's cancel and gives no decision; `work` is false |
| `freshToken` | the second request carries a token that the client read after the first |
| `connections` | optional, one for each request: `new` is a connection that no earlier request of the case came on, `kept` is the connection of the request before |

A connection that is dropped or reset is "no answer", whatever a library calls it: connect-go calls a reset `canceled`, and a client must not take that for the caller's cancel or for a fault.

The runner also checks, for every case, that both requests of one question carry the same id, that every request is an `Admit` with a bearer token, and that no error or hook text holds the id, the customer id or the token. The error messages of its server hold all three, on purpose.

`connections` needs a server that sees connections apart. The Go runner serves HTTP/2 over TLS, which is where a kept connection matters most.
