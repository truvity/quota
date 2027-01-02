# Connect a program in another language

quota has a client in Go only. For another language you write a small one from the contract, and hold it to the same rules, which are kept as test cases.

No client in another language exists or is tested. This page is what you need to write one.

## The contract

[`quota.v1alpha1.QuotaService`](../../proto/quota/v1alpha1/quota.proto) is a ConnectRPC service with five calls: `Admit`, `SetLimit`, `GetLimit`, `DeleteLimit` and `Usage` ([reference](../reference/api.md)). Generate the messages and the calls from that file. It may change in any release before 1.0.

Every call needs:

- TLS 1.3, with the CA of the service's certificate;
- a Kubernetes ServiceAccount token as the bearer, with the audience `quota-service.<project>` and a life of at most 10 minutes. Read it again from its file: it changes.

## What your client must do

- **Send one id for one piece of work,** and the same id on every repeat. [`OperationIDFor`](../../opid.go) binds a customer's id to the content; its form is fixed, with [test values](../../opid_test.go).
- **Keep it short:** 0.5 seconds for the whole question, a first try of 0.2 seconds, a pause of about 0.05 seconds with a random part, then at most one repeat, on a new connection. Let only a few repeats run at once.
- **Leave your caller's cancel alone.** When your own request ends, do not start the work. That is not "no answer".
- **Have a rule for no answer for every meter,** refuse or let pass, with no default.

## What came back, and what to do

| What came back | Do |
|---|---|
| `ADMITTED` | Work |
| `ADMITTED` with `flagged` | Work, log, count, alert. The database gave no verdict and the Plan let it pass |
| `EXHAUSTED` | Refuse: the limit is reached |
| `UNAVAILABLE` as the outcome | Refuse: the database gave no verdict and the Plan refuses |
| Nothing in time, a broken connection, or the error `unavailable` or `deadline_exceeded` | **No answer:** your rule |
| The error `unauthenticated` | Read the token again and repeat once. Then refuse and alert |
| The error `invalid_argument` for an id that the customer sent (`id`, `id_time`) | Refuse, as the customer's fault |
| Every other error, an outcome you do not know, an answer that is not of this contract | Refuse and alert |

Only "no answer" may let work pass. Alert also when "no answer" goes on for more than five minutes, over three questions or more.

The finer rules matter, above all on when an `unavailable` is not "no answer": a connection that the service refuses answers some calls without looking at them. Read [the rules that the cases rest on](../../client/testdata/README.md).

## Test it

[`cases.json`](../../client/testdata/cases.json) is the rules as data: what a server does with each request, and what the client must then do. To run it you need a test server that you control; [its page](../../client/testdata/README.md) says how each case reads. The [Go runner](../../client/cases_test.go) is an example.

**Next:** [set a customer's limit](set-a-limit.md).
