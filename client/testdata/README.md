# The cases of the client rules

[cases.json](cases.json) is the table of [record 0011](../../docs/decisions/0011-quota-service.md#what-the-product-does) as data, so that a client in any language can be held to the same rules. A runner needs a server that it controls, and the client under test. The Go runner is [cases_test.go](../cases_test.go).

## The file

- `times`: the client's time values for every case, in milliseconds: `totalMs`, `firstTryMs`, `pauseMs`, `pauseJitterMs`, `alertAfterMs`. They are longer than the record's first guesses, so that a loaded machine does not fail a case.
- `cases`: each has a `name`, optionally a `description`, the `rule` of the meter for no answer (`refuse` or `letPass`), optionally its own `alertAfterMs`, `maxRepeats` (the repeats after no answer that may be in flight; the client's default when absent) and `token`, and `steps`.

`token` is the token source of the case: absent for one that answers at once and gives a new token when asked to read again; `fixed` for one that gives the same token every time; `unusable` for one whose token cannot go into a header; `slow` for one that does not answer within any time of the case.

One case is one client. Its steps are asked one after the other, each question (`Admit`) with an id of its own.

A step:

| Field | Meaning |
|---|---|
| `waitMs` | wait this long before the question |
| `idFromCustomer` | the caller says that the id came from its customer |
| `cancelAfterMs` | the caller cancels the question this long after it asked |
| `deadlineMs` | the caller's question has this deadline |
| `meter` | ask about this meter, one that has no rule, in place of the case's |
| `atOnce` | ask this many questions at once. `server` then holds the behaviours in the order the requests arrive, `tries` is their sum, and everything else in `expect` holds for each question |
| `server` | what the server does with each request it gets, in order |
| `expect` | what the client must do |

What the server does with one request (exactly one of these, and optionally `delayMs`, a wait before it):

| Field | The server |
|---|---|
| `answer` | answers 200 with this `AdmitResponse`, given in the JSON form of protobuf, sent in the encoding of the request |
| `error` | answers with the HTTP status `status` and a Connect error in JSON: `code`, and, if `reason` is there, one detail of the type `atoom.common.v1alpha1.Refusal` whose field 1 is the reason |
| `raw` | answers with this `status`, `contentType`, `body` and, if it is there, `location`, which is no Connect answer. With `then`, it announces more body than it sends and then closes the connection (`close`) or sends nothing more (`hang`) |
| `hang` | does not answer, and waits until the client gives the request up |
| `drop` | closes the connection without an answer |
| `reset` | resets the connection (TCP RST) without an answer |
| `truncate` | sends the head of a 200 answer and less of the body than it announces, then closes the connection |

What is expected:

| Field | Meaning |
|---|---|
| `work` | the decision: do the work or refuse it |
| `reason` | `admitted`, `flagged`, `exhausted`, `unavailable`, `no_answer`, `fault` or `bad_id` |
| `alert` | whether the decision asks for an alert |
| `tries` | the number of requests the server got |
| `code` | optional: the Connect code of the last error |
| `cancelled` | the client reports the caller's cancel and gives no decision; `work` is false, and the question is counted as `cancelled` |
| `deadlineExceeded` | the client reports the caller's deadline and gives no decision; counted as `cancelled`, with `alert` as given |
| `noRule` | the client reports that the meter has no rule, and asks nothing |
| `maxMs` | optional: the step takes no longer than this |
| `freshToken` | the second request carries a token that the client read after the first |
| `connections` | optional, one for each request: `new` is a connection that no earlier request of the case came on, `kept` is the connection of the request before |

A client decides by what arrived, not by what its library calls a failure: a connection that is dropped, reset or truncated is "no answer" (connect-go calls a reset `canceled`), and a code that a library makes out of an HTTP status is not a code that the server sent. No answer that is not of the contract is "no answer": a bare 502, 503 or 504 is a fault, though a ConnectRPC library may report it as `unavailable`, so the client must look at the body. The one exception is a 503 or 504 whose body did not arrive whole, because the connection broke or the client's own time for the try ended: in this contract the two statuses are only `unavailable` and `deadline_exceeded`, so it is "no answer". Any other status than 200 with a cut-off body is a fault.

## Rules that the cases rest on

- **An accepted connection** is one on which a call got a 200 answer. A client remembers this for each connection, not for each client or transport.
- **Not examined.** atoom's listener does not look at every call of a connection that it has not accepted. It answers those `unavailable` without a reason (a later version may say `not_examined`), and every `unavailable` of the service itself has a reason. So an `unavailable` without a reason on a connection that was never accepted is a call that was not examined: it is repeated once on a new connection, outside the limit of repeats, and without a verdict there it is a fault. On an accepted connection it is "no answer".
- **A refused connection.** No answer at all on a connection that was refused and never accepted is treated the same, and the refusal's code is the decision's.
- **Keys.** A call that was not examined on a connection whose calls were answered with the reason `keys` is "no answer", with the alert of `keys`. The client waits for the calls still open on the connection before it decides, because the answer without a reason can arrive first. A refusal that is known, of that connection or of the one that the question left, wins over `keys`.
- **The token.** After `unauthenticated` the token is read again and the question repeated once, on the same connection if it was ever accepted and else on a new one. Once such a repeat was refused too, only one question a second repeats, on a new connection, which is kept if it answers; the others end after one try. A source that gives another token ends that at once.
- **The caller's deadline.** A try that the deadline limited and that fails when the deadline is past or less than 2 ms away counts as ended by the deadline. A case cannot show this portably; test it in your language.
- **The pause** between the tries has a random part: by default 50 ms plus or minus 20 ms.
- **A long spell** of no answer is an alert only after `alertAfterMs` and three questions or more without one between them that was answered.

The server compresses an error's body with gzip when the request accepts that.

The runner also checks, for every case, that both requests of one question carry the same id, that every request is an `Admit` with a bearer token, and that no error or hook text holds the id, the customer id or the token. The error messages of its server hold all three, on purpose.

`connections` needs a server that sees connections apart. The Go runner serves HTTP/2 over TLS, which is where a kept connection matters most.
