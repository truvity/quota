# Connect a product

Your program asks before each piece of paid work, and does what the answer says. This page is for a program in Go; [another language](connect-another-language.md) needs a client of its own.

## Two things that can fail

- **The store gave no verdict:** the database did not answer the service. The service still answers, by the fail mode that the Plan gives the meter: `closed` refuses, `open` lets pass with a flag.
- **No answer:** the service did not answer your program. The client does what you wrote down for the meter: `Refuse` or `LetPass`.

Neither has a default. After both, the attempt may or may not have been counted.

## Before the code

1. **Declare what you count** in the [Plan](../reference/plan.md): each meter, its period, its default limit and its fail mode.
2. **[Install the service](install.md)** and list your program as a caller with the right `spend`.
3. **Give your pod** a ServiceAccount token with the audience `quota-service.<project>` and a life of at most 10 minutes, and the CA of the service's certificate:

```yaml
volumes:
  - name: quota-token
    projected:
      sources:
        - serviceAccountToken: {path: token, audience: quota-service.example-shop, expirationSeconds: 600}
```

4. **Add the client,** a Go module of its own:

```sh
go get github.com/truvity/quota/client@v0.9.0
```

## Ask before the work

Make one client for the process. `ca` holds the CA file; the address is that of your installation.

```go
roots := x509.NewCertPool()
if !roots.AppendCertsFromPEM(ca) {
	return
}

quota, err := client.New(client.Config{
	BaseURL: "https://quota-service.example.svc:8443",
	NewTransport: func() http.RoundTripper { // a new pool of connections on every call
		return &http.Transport{
			TLSClientConfig:     &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS13},
			ForceAttemptHTTP2:   true,
			TLSHandshakeTimeout: 5 * time.Second,
			IdleConnTimeout:     time.Minute,
		}
	},
	Tokens:   client.FileToken("/var/run/quota/token"),
	NoAnswer: map[string]client.Rule{"links-created": client.Refuse}, // as the Plan's fail mode
	Hooks: client.Hooks{Decided: func(ctx context.Context, e client.Event) {
		if e.Alert || e.Reason == client.ReasonNoAnswer {
			slog.WarnContext(ctx, "quota", "meter", e.Meter, "reason", e.Reason, "work", e.Work, "code", e.Code, "server_reason", e.ServerReason)
		}
	}},
})
if err != nil {
	return
}

create := func(ctx context.Context, customerID, operationID string) error {
	d, err := quota.Admit(ctx, &quotav1alpha1.AdmitRequest{
		Product: "example", Scope: quotav1alpha1.Scope_SCOPE_CUSTOMER, ScopeId: customerID,
		Meter: "links-created", Amount: 1, Id: operationID,
	})
	if err != nil {
		return err // the caller went away, or the meter has no rule
	}
	if !d.Work {
		return errors.New("refused: " + string(d.Reason))
	}
	return nil // do the work
}
```

- `NewTransport` returns a new pool of connections on every call. The client repeats on a new connection, and refuses a factory that hands out one transport twice.
- `NoAnswer` has a rule for every meter you ask about. A meter without one passes `client.New`, which does not know what you count; its first `Admit` returns `client.ErrNoRule` and sends nothing.
- `LetPass` also needs `Hooks.Decided`: work that runs uncounted must be counted and alerted somewhere.
- Ask after everything that answers without writing, such as a malformed request, and before the first write.

## What `Admit` returns

| What happened | `d.Work` | `d.Reason` | `err` |
|---|---|---|---|
| Under the limit | `true` | `admitted` | nil |
| Limit reached | `false` | `exhausted` | nil |
| The service gives no answer, rule `Refuse` | `false` | `no_answer` | nil |
| The service gives no answer, rule `LetPass` | `true` | `no_answer` | nil |
| The database gives no verdict, the Plan says `closed` | `false` | `unavailable` | nil |
| The database gives no verdict, the Plan says `open` | `true` | `flagged` | nil |
| Your program is not on the list | `false` | `fault` | nil |
| Your own request was ended | `false` | empty | set |

`d.Work` is the decision: work, or refuse. `d.Alert` asks you to have somebody look. When the customer chose the operation id, pass `client.IDFromCustomer()`: a refused id is then `bad_id`, the customer's fault. [All of the client](../reference/go-client.md).

A lasting mistake, such as a wrong token or a caller that is not listed, refuses, also under `LetPass`. It does not switch the limit off in silence.

## One id for one piece of work

The id is a UUIDv7 that you make once, at the start of the work, and send again with every retry. quota counts one id once. Its time picks the day or month, and it must be at most 2 minutes ahead of the clock and at most 1 hour behind it.

quota cannot see what the work is. A caller who chooses the id and sends it again for other work would get that work uncounted. So bind the id to the content first, with the parts that make two requests the same work, in a fixed order:

```go
id, err := client.OperationIDFor(operationID, msg.GetKey(), msg.GetLongUrl())
```

## Time and retries

The client does this itself. A question takes at most 0.5 seconds: a first try of 0.2 seconds, a short pause, and at most one more try with the same id on a new connection. If your own request ends first, the work must not start.

## Which client goes with which service

Nothing is promised across versions. A release tags the client and the service on the same commit, and that pair is what the tests run together. Before you run another pair, read the [changelog](../../CHANGELOG.md) for every release between the two.
