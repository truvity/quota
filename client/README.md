# The thin client of `quota-service`

**Released with quota v0.8.0.** Get it with `go get github.com/truvity/quota/client@v0.9.0`. It is the client of `quota-service` ([record 0011](../docs/decisions/0011-quota-service.md)).

A Go module of its own, `github.com/truvity/quota/client`. It depends on connect-go and protobuf only.

## Use

The same code as [example_test.go](example_test.go):

```go
roots := x509.NewCertPool()
if !roots.AppendCertsFromPEM(ca) {
	return errors.New("no certificate in the CA file")
}

quota, err := client.New(client.Config{
	BaseURL: "https://quota-quota-service.shop.svc:8443",
	NewTransport: func() http.RoundTripper { // a new pool of connections on every call
		return &http.Transport{
			TLSClientConfig:     &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS13},
			ForceAttemptHTTP2:   true,
			DialContext:         (&net.Dialer{Timeout: 5 * time.Second}).DialContext,
			TLSHandshakeTimeout: 5 * time.Second,
			IdleConnTimeout:     time.Minute,
		}
	},
	Tokens:   client.FileToken("/var/run/quota/token"),
	NoAnswer: map[string]client.Rule{"exports": client.Refuse}, // as the Plan's fail mode
	Hooks: client.Hooks{Decided: func(ctx context.Context, e client.Event) {
		if e.Alert || e.Reason == client.ReasonNoAnswer {
			slog.WarnContext(ctx, "quota", "meter", e.Meter, "reason", e.Reason, "work", e.Work, "code", e.Code, "server_reason", e.ServerReason)
		}
	}},
})
if err != nil {
	return err
}

d, err := quota.Admit(ctx, &quotav1alpha1.AdmitRequest{
	Product: "example-shop", Scope: quotav1alpha1.Scope_SCOPE_CUSTOMER, ScopeId: customerID,
	Meter: "exports", Amount: 1, Id: operationID,
})
if err != nil {
	return err // the caller went away, or the meter has no rule
}
if !d.Work {
	return refused(d.Reason)
}
// do the work
```

- **"No answer" is the service not answering the product.** It is not **"the store gave no verdict"**, which is the database not
  answering the service: then the service does answer, with `flagged` or `unavailable`, and the client's reason says which.
  Either way the attempt may have been counted. How versions go together: [the guide](../docs/integrating.md#which-client-goes-with-which-service).
- **`Admit` decides.** What it does with each answer and each error is [the table of record 0011](../docs/decisions/0011-quota-service.md#what-the-product-does). `Decision` says whether to work, why, whether to alert, and holds the service's answer if there was one.
- **The id is the caller's:** one for one piece of work, the same on every repeat ([the guide](../docs/integrating.md#one-id-counts-for-one-piece-of-work)). Say `client.IDFromCustomer()` when it came from the customer.
- **A meter needs a rule for no answer.** There is no default. `LetPass` also needs `Hooks.Decided`: work that runs uncounted must be counted and alerted somewhere.
- **`NewTransport` must return a new pool of connections.** The repeat goes out on it, and it is kept from then on. A factory that hands out one transport is refused by `New`.
- **What a transport must offer,** as `*http.Transport` does: it reports each request's connection through `net/http/httptrace` (`GotConn`), it has `CloseIdleConnections`, and it limits by itself what no request waits for any more (`TLSHandshakeTimeout`, a dial timeout, `IdleConnTimeout`). The client closes the connections of a transport that it has given up as soon as the last question on it ends.
- **A refused caller never reaches the rule.** atoom's listener does not look at every call of a connection that it refuses; the client repeats such a call once on a new connection, and if that one is not looked at either it refuses with the first refusal.
- **A caller's own deadline or cancel is the caller's:** `Admit` returns its error, and the work must not start. Questions that end by the deadline without an answer count towards the alert of a long spell.
- **At most 8 repeats after no answer are in flight** (`MaxRepeats`). Above that the first try alone decides. The repeat after a refused token or a call that was not examined is not under the limit, and calls that are refused at once share one fresh read of the token.
- **A token source** is read in a goroutine: a question waits no longer than its own time, and one read runs at a time.
- **The hook counts every question,** one that the caller cancelled as `cancelled`.
- **`OperationIDFor`** makes the id from the customer's id and the content of the work, with the results of `quota.OperationIDFor`.
- **`SetLimit`, `GetLimit`, `DeleteLimit` and `Usage`** are plain calls under the caller's context, with no repeat, with a limit of 2 seconds when the context has no deadline, and of 30 seconds at the longest. Their error is a `*connect.Error` with the code and the reason word only.
- **Log and count through `Hooks`.** No error and no hook holds a token, a customer id or an operation id.
- **"No answer" for longer than five minutes, over three questions or more,** is measured across the questions of one `Client`. Use one for the process.

## The messages

`gen/` holds messages of its own, made by `just generate` from [the contract](../proto/quota/v1alpha1/quota.proto) with the proto package renamed to `quotaclient.v1alpha1`. The wire is the contract's. A program may therefore link this module and `github.com/truvity/quota`, whose messages are other Go types. [clientcontract](../clientcontract/contract_test.go) holds the two to each other.

## In another language

The rules exist as data: [testdata/](testdata/README.md).
