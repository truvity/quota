# Integrating quota into a Go service

This is a worked path for a Go service that wants a ceiling on something a customer does, in a calendar period. It follows the reference integration in [url-shortener](https://github.com/truvity/url-shortener), pinned to the commit [`83af16e58`](https://github.com/truvity/url-shortener/tree/83af16e58f964faf0e720af70ab3d78bcf815015), so every excerpt below is real code that you can open.

The [terms](#terms) are at the end of this page. **The normal way is [`quota-service`](#with-quota-service), asked over the network** ([0011](decisions/0011-quota-service.md)), released in v0.8.0. The rest of this page is [the library](#with-the-library-an-older-way), an older way, supported until the last user has moved.

## With quota-service

The service runs beside your product, one for each product. It has not run in a cluster yet.

Two things can fail to answer, and this guide keeps them apart:

- **The store gave no verdict:** the database did not answer the service. The service still answers, by the meter's fail mode: `UNAVAILABLE`, or `ADMITTED` with `flagged`. The attempt [may or may not have been counted](quota-block.md#a-flagged-or-unavailable-attempt-may-be-counted).
- **No answer:** the service did not answer the product. The thin client does what the product wrote down for the meter.

1. **Declare the limits** in a Plan, as in [step 1](#1-declare-the-limits-in-a-plan).
2. **Install** the service with its [chart](../charts/quota-service/README.md), which also says what the database needs. List your program as a caller with the right `spend`, and the program that writes limits with the right `limits`.
3. **Give your pod** a projected ServiceAccount token with the audience `quota-service.<project>` ([calling it](../charts/quota-service/README.md#calling-it)), and the CA of the service's certificate.
4. **Add the thin client,** a module of its own ([its page](../client/README.md)): `go get github.com/truvity/quota/client@v0.9.0`.
5. **Ask before the work.** One client for the process; a rule for no answer for every meter. This is the client's compiled [example](../client/example_test.go), where `ca` holds the CA file:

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
	return err
}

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
// do the work
```

The operation id follows [step 4](#4-make-the-operation-id-at-the-start), and the usage event [step 7](#7-carry-the-operation-id-into-the-usage-event): the service records nothing. `SetLimit`, `GetLimit`, `DeleteLimit` and `Usage` are calls of the same client, and the service keeps the limits. [Record 0011](decisions/0011-quota-service.md#what-the-product-does) says what the product does with every answer. A product that moves from the library or the sidecar follows [moving a product](decisions/0011-quota-service.md#moving-a-product).

### Which client goes with which service

**Nothing is promised across versions.** The contract is `quota.v1alpha1`, which may change in any release, and before 1.0 no release states that an older client or a newer one works with a service. What there is:

- A release tags the client module `client/vX.Y.Z` on the same commit as `vX.Y.Z`, the version of the service and its chart. That pair is the one that the tests run together.
- Before you run any other pair, read the [changelog](../CHANGELOG.md) for every release between the two: it says when the contract changes.
- The client refuses an outcome that it does not know, as a fault. It does not let such work pass.

## With the library, an older way

The steps, in order:

1. Declare the limits in a Plan.
2. Wire the store.
3. Build the block with deny-by-default rules.
4. Make the operation id at the start.
5. Ask `Admit` before the first write.
6. Map the three outcomes.
7. Carry the operation id into the usage event.
8. Ask your platform team for the table and the role.
9. Watch it.
10. Test.

Do you need quota, or atoom's state `Count`? See [When not to use quota](when-not.md). quota itself counts through atoom's store port, with its atomic `Add` with a ceiling and an idempotency key ([atoom record 0044](https://github.com/truvity/atoom/blob/master/docs/decisions/0044-an-idempotency-key-on-add-and-count.md)), and does not use the state block's `Count`.

The steps wire a DynamoDB table. A product that runs PostgreSQL follows [Counters on PostgreSQL](#counters-on-postgresql) for the store and the platform request, and the other steps as they are.

## 1. Declare the limits in a Plan

A Plan is a JSON document, one per product. Each line names a meter, a calendar period, a default ceiling, a scope and a fail mode ([0003](decisions/0003-the-plan-document.md)). The fail mode has no default. Source: [`internal/business/admission/plan.json`, lines 1-13](https://github.com/truvity/url-shortener/blob/83af16e58f964faf0e720af70ab3d78bcf815015/internal/business/admission/plan.json#L1-L13).

```json
{
  "kind": "QuotaPlan",
  "product": "url-shortener",
  "lines": [
    {
      "meter": "url-shortener.links.created",
      "period": "month",
      "ceiling": 100,
      "scope": "customer",
      "fail": "closed"
    }
  ]
}
```

The service embeds the file and parses it at start. Embedding means the binary answers with the Plan it shipped with. A Plan is not signed, by design: it is trusted like the code that carries it. Source: [`internal/business/admission/admission.go`, lines 55-59](https://github.com/truvity/url-shortener/blob/83af16e58f964faf0e720af70ab3d78bcf815015/internal/business/admission/admission.go#L55-L59).

```go
//go:embed plan.json
var planJSON []byte

// Plan returns the embedded Plan, parsed and validated.
func Plan() (*quota.Plan, error) { return quota.ParsePlan(planJSON) }
```

## 2. Wire the store

The counters are items in one DynamoDB table that your project owns. atoom's DynamoDB driver runs in your process, and `atoomstore.New` turns it into quota's `Counter`. `Check` refuses, at start, a driver that cannot serve counters or the idempotency key. It does not call AWS. Source: [`internal/business/admission/dynamodb.go`, lines 44-84](https://github.com/truvity/url-shortener/blob/83af16e58f964faf0e720af70ab3d78bcf815015/internal/business/admission/dynamodb.go#L44-L84).

```go
func OpenDynamoDB(ctx context.Context, log *slog.Logger, d DynamoDB, opts Options) (*Admission, error) {
	awsCfg, err := awsconfig.LoadDefaultConfig(ctx, awsconfig.WithRegion(d.Region))
	if err != nil {
		return nil, fmt.Errorf("load the AWS configuration: %w", err)
	}
	svc, err := atoomdynamodb.New(atoomdynamodb.Options{
		DynamoDB: awsdynamodb.NewFromConfig(awsCfg),
		Table:    d.Table,
		Logger:   log,
	})
	if err != nil {
		return nil, fmt.Errorf("the DynamoDB item driver: %w", err)
	}
	hc, stopStore := socket.InProcess(svc.Handler())
	client := storev1alpha1connect.NewItemServiceClient(hc, "http://store", call.ClientOptions()...)

	counter, err := atoomstore.New(client)
	if err != nil {
		stopStore()
		return nil, err
	}
	// Capabilities is answered by the driver itself, without a call to AWS:
	// this holds the driver to what quota needs (counters, with their
	// idempotency key) at start.
	if err := counter.Check(ctx); err != nil {
		stopStore()
		return nil, err
	}

	a, err := New(counter, opts)
	if err != nil {
		stopStore()
		return nil, err
	}
	closeBlock := a.stop
	a.stop = func() {
		closeBlock()
		stopStore()
	}
	return a, nil
}
```

Nothing here creates or describes the table. A missing table or a role that is too narrow shows at the first `Admit`, as an unavailable decision when the meter fails closed.

### The customers' limits are a store of their own

The table holds counters and nothing else. A customer's own limit is the product's data and stays in its main database, next to its other business data ([0006](decisions/0006-a-customers-limit-is-stored-beside-its-counters.md), amended 2026-12-11). quota reads and writes it through `quota.Limits`, an interface of three point calls that the product supplies:

```go
type Limits interface {
	GetLimit(ctx context.Context, r quota.LimitRequest) (quota.Limit, bool, error)
	PutLimit(ctx context.Context, r quota.LimitRequest, l quota.Limit) error
	DeleteLimit(ctx context.Context, r quota.LimitRequest) error
}
```

`LimitRequest` is the product, the scope, the scope id and the meter; `Limit` is the ceiling, the time of the write (`UpdatedAt`) and an optional `ValidFrom`. quota has already checked the request against the Plan, so the implementation is a table and three statements. A sketch over `database/sql` (a table `customer_limit` with the four request fields as its key and the three value fields as its columns; it is an example, not part of the library):

```go
func (l sqlLimits) GetLimit(ctx context.Context, r quota.LimitRequest) (quota.Limit, bool, error) {
	var lim quota.Limit
	var from sql.NullTime
	err := l.db.QueryRowContext(ctx,
		`SELECT ceiling, updated_at, valid_from FROM customer_limit WHERE product = $1 AND scope = $2 AND scope_id = $3 AND meter = $4`,
		r.Product, string(r.Scope), r.ScopeID, r.Meter).Scan(&lim.Ceiling, &lim.UpdatedAt, &from)
	if errors.Is(err, sql.ErrNoRows) {
		return quota.Limit{}, false, nil
	}
	if err != nil {
		return quota.Limit{}, false, err // the store gave no verdict: the meter's fail mode decides
	}
	if from.Valid {
		lim.ValidFrom = from.Time
	}
	return lim, true, nil
}
```

`PutLimit` is an `INSERT ... ON CONFLICT (product, scope, scope_id, meter) DO UPDATE` of all three columns (a put replaces the limit whole, `valid_from` included), and `DeleteLimit` is a `DELETE` that does not mind an absent row. Run `limitstest.Run` against it in your tests. A product that wants its limits beside its counters, as release v0.1 kept them, passes `quota.ItemLimits(counter)` instead: the one-store option, with the items of [0004](decisions/0004-counter-keys-and-store.md), and it needs `DeleteItem` on the table (step 8).

## 3. Build the block with deny-by-default rules

`quotablock.New` takes the counter, the limits, the Plans, the host's rules and the options of the core. The rules are asked before every call, and there is no default: `New` refuses a block without them. Write the narrowest rules that work. Here the only caller is the service itself, and the only thing it may do is `Admit` one unit of its own meter for a customer scope. Source: [`internal/business/admission/admission.go`, lines 121-136](https://github.com/truvity/url-shortener/blob/83af16e58f964faf0e720af70ab3d78bcf815015/internal/business/admission/admission.go#L121-L136).

```go
// Rules are the host's rules for the block (deny by default): the only caller
// is this binary, and the only thing it may do is Admit one unit of its own
// meter for a customer scope. Everything else, including every call of the
// admin path, is refused until the service has an admin path.
func Rules() quotablock.Rules {
	return quotablock.RulesFunc(func(_ context.Context, r quotablock.Request) error {
		switch {
		case r.Op != quotablock.OpAdmit,
			r.Product != Product,
			r.Meter != MeterLinksCreated,
			r.Scope != quota.ScopeCustomer:
			return errors.New("admission: refused by the host's rules")
		}
		return nil
	})
}
```

Then build the block and take its in-process client. The in-process client is the Go way in ([0007](decisions/0007-quota-is-a-block.md)). Source: [`internal/business/admission/admission.go`, lines 155-175](https://github.com/truvity/url-shortener/blob/83af16e58f964faf0e720af70ab3d78bcf815015/internal/business/admission/admission.go#L155-L175).

```go
func New(counter quota.Counter, opts Options) (*Admission, error) {
	plan, err := Plan()
	if err != nil {
		return nil, fmt.Errorf("the embedded plan: %w", err)
	}
	block, err := quotablock.New(quotablock.Options{
		Counter:      counter,
		Limits:       limits, // since v0.2.0: the product's own quota.Limits, apart from the counter
		Plans:        []*quota.Plan{plan},
		Rules:        Rules(),
		QuotaOptions: opts.QuotaOptions,
	})
	if err != nil {
		return nil, fmt.Errorf("the quota block: %w", err)
	}
	client, stop := block.InProcess()
	customer := opts.Customer
	if customer == "" {
		customer = DefaultCustomer
	}
	return &Admission{client: client, stop: stop, customer: customer}, nil
}
```

Moving the block behind a socket later is a change at `InProcess()` and nowhere else.

The core Go API (`quota.New`, `Quota.Admit` and the rest) is public and stays so ([0009](decisions/0009-quota-stays-its-own-project.md)), and the block is built over it. A new host calls the block's in-process client and not the core: a direct call asks no rules.

## 4. Make the operation id at the start

The operation id is made once, at the start of the operation, and reused on every retry. Its time picks the period. Take the client's own id when it sends a well-formed one, so that a client retry counts once. Otherwise make one. A client's id does not go to quota as it is: see [one id counts for one piece of work](#one-id-counts-for-one-piece-of-work) below. Source: [`internal/business/urls/handler.go`, lines 157-179](https://github.com/truvity/url-shortener/blob/83af16e58f964faf0e720af70ab3d78bcf815015/internal/business/urls/handler.go#L157-L179).

```go
// operationID is the id this Create is counted under. A client's own, when the
// request carries one, must be a canonical lower-case UUIDv7: anything else is
// the caller's fault and is refused before anything is read or written, whether
// or not admission is on, so that a client can start sending ids before the
// switch is turned on. With none, and admission on, one is made here. With none
// and admission off, there is nothing to make.
func (h *Handler) operationID(msg *v1.CreateRequest) (id string, fromClient bool, err error) {
	if given := msg.GetOperationId(); given != "" {
		if !admission.ValidOperationID(given) {
			return "", false, connect.NewError(connect.CodeInvalidArgument,
				errors.New("operation_id must be a lower-case UUIDv7"))
		}
		return given, true, nil
	}
	if h.admit == nil {
		return "", false, nil
	}
	id, err = admission.NewOperationID()
	if err != nil {
		return "", false, connect.NewError(connect.CodeInternal, err)
	}
	return id, false, nil
}
```

The call site is the first lines of the handler. Source: [`internal/business/urls/handler.go`, lines 84-90](https://github.com/truvity/url-shortener/blob/83af16e58f964faf0e720af70ab3d78bcf815015/internal/business/urls/handler.go#L84-L90).

```go
	// The operation's id: the client's, when it sent one and it is well formed,
	// otherwise made here, ONCE, at the start. It is what admission counts this
	// attempt under, and it picks the period. A client that sends the same id
	// on a retry is counted once; one that sends none is counted again.
	operationID, fromClient, err := h.operationID(req.Msg)
	if err != nil {
		return nil, err
```

The id is a canonical lower-case UUIDv7. Make it with a UUID library and check the form of a client's id before anything is read or written. Source: [`internal/business/admission/admission.go`, lines 99-119](https://github.com/truvity/url-shortener/blob/83af16e58f964faf0e720af70ab3d78bcf815015/internal/business/admission/admission.go#L99-L119).

```go
// NewOperationID makes the id of one operation: a canonical lower-case UUIDv7,
// made once and kept for every retry of that operation. Its time picks the
// period, so a retry just after midnight UTC at a month's end counts once, in
// the month of the first attempt.
func NewOperationID() (string, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return "", fmt.Errorf("make an operation id: %w", err)
	}
	return id.String(), nil
}

// ValidOperationID reports whether id is what Admit takes: a canonical
// lower-case UUIDv7. It is the check the quota block makes of the id's form,
// made earlier so that a caller's malformed id is refused as the caller's
// fault, before anything is read or written. (The id's time is checked by the
// block, against its clock.)
func ValidOperationID(id string) bool {
	u, err := uuid.Parse(id)
	return err == nil && u.Version() == 7 && u.Variant() == uuid.RFC4122 && u.String() == id
}
```

### One id counts for one piece of work

quota cannot see what an operation does. Asked twice with one id, it counts once, also when the second request asks for other work. So a caller who chooses the id and sends it again with other content would get that work uncounted, for as long as quota takes the id for a repeat (at most an hour, unless you set it otherwise). Give quota an id made of the client's id **and** the content:

```go
// The same id with the same content is a retry and counts once. With other content it is another operation and counts again.
id, err := quota.OperationIDFor(operationID, msg.GetKey(), msg.GetLongUrl())
```

- **The parts** are what makes two requests the same piece of work, in a fixed order, as the client sent them. Leave out what a retry may change.
- **One path for all ids.** An id that the service made itself can go through the same function.
- **Check the client's id first,** as above. The function refuses an id of another form, and the time in the id stays, so the period does too.
- **Call it only when admission is on.** It refuses an empty id too, and with quota switched off a request may come without one.
- **Do not refuse a replay instead** because its result is not there: an honest retry of a request that failed after it was counted looks the same.
- **Not in Go?** The form is fixed and written at [`OperationIDFor`](../opid.go), with test values in [`opid_test.go`](../opid_test.go). Make the id yourself and put it into `AdmitRequest.id`.

Test it: the same id and content twice counts once, the same id with other content counts twice, and a request that failed after it was counted counts once when it is sent again.

## 5. Ask Admit before the first write

Ask after everything that answers without writing (a malformed request, a result that already exists), and before the first write. A refusal counts nothing and writes nothing. Source: [`internal/business/urls/handler.go`, lines 130-136](https://github.com/truvity/url-shortener/blob/83af16e58f964faf0e720af70ab3d78bcf815015/internal/business/urls/handler.go#L130-L136).

```go
	// Admission, when it is on: AFTER everything that answers without writing
	// (a malformed request, a URL that is already shortened, a key that is
	// taken), because none of those creates a link, and BEFORE the first write.
	// A refusal counts nothing and writes nothing.
	if err := h.admitCreate(ctx, operationID, fromClient); err != nil {
		return nil, err
	}
```

`Admit` is one call on the in-process client. A decision that cannot be taken (a malformed id, a refusal by the rules, a fault of the block) is an error, never a decision. Source: [`internal/business/admission/admission.go`, lines 183-218](https://github.com/truvity/url-shortener/blob/83af16e58f964faf0e720af70ab3d78bcf815015/internal/business/admission/admission.go#L183-L218).

```go
func (a *Admission) Admit(ctx context.Context, operationID string) (Decision, error) {
	res, err := a.client.Admit(ctx, connect.NewRequest(&quotav1alpha1.AdmitRequest{
		Product: Product,
		Scope:   quotav1alpha1.Scope_SCOPE_CUSTOMER,
		ScopeId: a.customer,
		Meter:   MeterLinksCreated,
		Amount:  1,
		Id:      operationID,
	}))
	if err != nil {
		return Decision{}, fmt.Errorf("admit: %w", err)
	}
	m := res.Msg
	d := Decision{
		Flagged:    m.GetFlagged(),
		Replayed:   m.GetReplayed(),
		Period:     m.GetPeriod(),
		Ceiling:    m.GetCeiling(),
		Total:      m.GetTotal(),
		HTTPStatus: int(m.GetHttpStatus()),
	}
	if t := m.GetResetsAt(); t != nil {
		d.ResetsAt = t.AsTime().UTC().Format("2006-01-02T15:04:05Z")
	}
	switch m.GetOutcome() {
	case quotav1alpha1.Outcome_OUTCOME_ADMITTED:
		d.Outcome = Admitted
	case quotav1alpha1.Outcome_OUTCOME_EXHAUSTED:
		d.Outcome = Exhausted
	case quotav1alpha1.Outcome_OUTCOME_UNAVAILABLE:
		d.Outcome = Unavailable
	default:
		return Decision{}, fmt.Errorf("admit: the block answered with outcome %v", m.GetOutcome())
	}
	return d, nil
}
```

## 6. Map the three outcomes

- **`ADMITTED`:** do the work. If the decision is `Flagged`, the meter fails open and the store gave no verdict. The action runs, and may or may not have been counted. Log it, loudly.
- **`EXHAUSTED`:** the ceiling is reached and nothing was counted. Answer 402 with the reset time.
- **`UNAVAILABLE`:** the store gave no verdict and the meter fails closed. Answer 503. Never tell a customer under its ceiling that it is over it.
- **A Connect error:** the block could not decide (a fault, or the host's rules). It is your service's problem. Answer 500 and log the cause. If the id came from the client and the error is `invalid_argument`, the id is the client's fault: say so.

Connect has no 402. url-shortener answers `resource_exhausted` and carries the decision in the error's headers `Quota-Http-Status: 402` and `Quota-Resets-At`. Source: [`internal/business/urls/handler.go`, lines 190-235](https://github.com/truvity/url-shortener/blob/83af16e58f964faf0e720af70ab3d78bcf815015/internal/business/urls/handler.go#L190-L235).

```go
func (h *Handler) admitCreate(ctx context.Context, operationID string, fromClient bool) error {
	if h.admit == nil {
		return nil
	}
	d, err := h.admit.Admit(ctx, operationID)
	if err != nil {
		// …
		// Not a decision: a fault of the block or of its rules. This service's
		// own problem, and said as one, with no detail for the caller.
		h.log.ErrorContext(ctx, "admission failed", slog.String("error", err.Error()))
		return connect.NewError(connect.CodeInternal, errors.New("admission failed"))
	}
	switch d.Outcome {
	case admission.Admitted:
		if d.Flagged {
			// The meter fails open and the store did not answer: the link is
			// created and was not counted. Loud, so that the gap is seen.
			h.log.WarnContext(ctx, "link admitted without the counter",
				slog.String("meter", admission.MeterLinksCreated), slog.Bool("flagged", true))
		}
		return nil
	case admission.Exhausted:
		h.log.InfoContext(ctx, "link refused: ceiling reached",
			slog.String("meter", admission.MeterLinksCreated), slog.String("period", d.Period),
			slog.Int64("ceiling", d.Ceiling))
		e := connect.NewError(connect.CodeResourceExhausted,
			errors.New("the link quota for this period is used up"))
		e.Meta().Set("Quota-Http-Status", "402")
		e.Meta().Set("Quota-Resets-At", d.ResetsAt)
		return e
	default:
		h.log.ErrorContext(ctx, "link refused: counter unavailable",
			slog.String("meter", admission.MeterLinksCreated))
		e := connect.NewError(connect.CodeUnavailable,
			errors.New("the link quota could not be checked; try again"))
		e.Meta().Set("Quota-Http-Status", "503")
		return e
	}
}
```

The web front end of the service turns those headers into HTTP 402 with a `Retry-After` of the reset time, and `unavailable` into 503. Anything else stays what it was. Source: [`web/src/server/quota.ts`, lines 36-63](https://github.com/truvity/url-shortener/blob/83af16e58f964faf0e720af70ab3d78bcf815015/web/src/server/quota.ts#L36-L63).

```ts
export function quotaFailure(error: unknown): Failure | undefined {
  if (!(error instanceof ConnectError)) return undefined;

  if (error.code === Code.ResourceExhausted) {
    // `resource_exhausted` that did not come from the quota block says no more
    // than "too many": 429, with no reset time to give.
    if (error.metadata.get("Quota-Http-Status") !== "402") {
      return { status: 429, headers: {}, body: { error: error.rawMessage } };
    }
    const resetsAt = error.metadata.get("Quota-Resets-At") ?? "";
    const when = Date.parse(resetsAt);
    if (resetsAt === "" || Number.isNaN(when)) {
      // Refused, but with no usable reset time: still a 402, with nothing to wait for.
      return { status: 402, headers: {}, body: { error: error.rawMessage } };
    }
    return {
      status: 402,
      headers: { "retry-after": new Date(when).toUTCString() },
      body: { error: error.rawMessage, resetsAt },
    };
  }

  if (error.code === Code.Unavailable) {
    return { status: 503, headers: {}, body: { error: error.rawMessage } };
  }

  return undefined;
}
```

## 7. Carry the operation id into the usage event

If the product also emits usage through [audit](https://github.com/truvity/audit), the usage message has an id of its own, made when the message is built. For a short action done inside the request, the operation id can be that id; use the one that is bound to the content (step 4), or two pieces of work share one message id. For an action finished later through an outbox, make the message id at that later step, and put the operation id (or a reservation id) in the event as `data.request_id` ([audit record 0035](https://github.com/truvity/audit/blob/master/docs/decisions/0035-the-message-id-is-made-when-the-message-is-built.md)). Never use the operation id as the message id of an effect that comes later.

quota records nothing in audit, and its counters never read the usage log. Bill from the usage log, not from a counter.

## 8. Ask your platform team for the table and the role

The service never creates a table. Your platform team provides the table and the role. Ask for:

- **One DynamoDB table per project,** on demand, with a binary partition key `pk` and a binary sort key `sk`, a time-to-live attribute named `ttl`, and point-in-time recovery.
- **A role for the workload,** on that table only, with exactly four actions: `GetItem`, `BatchGetItem`, `UpdateItem` and `PutItem`. The customers' limits are in your own database, so the role has no `DeleteItem`. It needs it, as a fifth action, only if you keep the limits in this table through `quota.ItemLimits` (the one-store option), and then only for `DeleteLimit`.
- **No `Scan`, no `Query`, no `TransactWriteItems`, no `ConditionCheckItem`, no index.** Every read of quota is a point read of one key ([0004](decisions/0004-counter-keys-and-store.md)).

## 9. Watch it

A `Decision` says that the store gave no verdict (`UNAVAILABLE`, or `flagged` on a line that fails open), and not why. Give `quota.New`, or `quotablock.Options.QuotaOptions`, a `quota.WithObserver(f)`: `f` is told of every decision, and of every call for which a store gave no verdict, with the error. Count the decisions by product, meter and outcome, and log the errors. The fields of an event name no customer. Its `Err` is the text of your own store's error, which can hold a key, and a key can hold a customer's id: where it can, log a code (such as the Connect code) and not the text.

Two things about the observer. It runs inside the call, after the units have been counted: a panic in it leaves `Admit`, and the units stay counted. And a caller with a very short deadline shows as a store failure, because the store did not answer within it.

Do not log every event: an outage fails every call. The sidecar writes one line a minute for each kind, with the count. It also counts every event: its flags `--metrics` and `--otel-allow-plain-http` and the `OTEL_` variables are on [the contract page](quota-block.md).

## 10. Test

- **`quota.NewMemory()`** is the in-memory counter and **`quota.NewMemoryLimits()`** the in-memory limits. Use them under `quota.New` or `quotablock.New` in unit tests. `Memory` models atoom's last-N idempotency keys.
- **`quotablock.AllowAll()`** is the rules value for a test that is not about the rules. Never ship it: write your own rules, as in step 3, and test that they refuse the calls you did not allow.
- **`countertest.Run`** is the contract that every `Counter` passes. Run it only if you write a `Counter`.
- **`limitstest.Run`** is the contract that every `Limits` passes. Run it against the `Limits` you write over your own database: it tells you whether a limit put is the limit got, whole, and whether the four parts of a request are the identity of a limit.
- **`conformance.Run`** is the kit that holds a host of the contract to its rules. Run it only if you host the block ([the contract page](quota-block.md)).

```go
counter := quota.NewMemory()
b, _ := quotablock.New(quotablock.Options{Counter: counter, Limits: quota.NewMemoryLimits(), Plans: []*quota.Plan{plan}, Rules: quotablock.AllowAll()})
client, stop := b.InProcess()
defer stop()
```

Then test the outcomes of step 6: a burst at the ceiling admits exactly the ceiling, a repeat of one operation id with the same content counts once, and with other content again, and a store that is down gives your fail mode.

## Counters on PostgreSQL

Steps 2 and 8 above are for a product that has no database and uses DynamoDB. A product that already runs PostgreSQL keeps its counters there instead, through atoom's [`store/postgres`](https://github.com/truvity/atoom/tree/master/store/postgres), so it has no cloud table, no cloud role and no second store to back up ([0004](decisions/0004-counter-keys-and-store.md)). Steps 1 and 3 to 7 do not change: only the store behind `atoomstore.New` does. The `Limits` of step 2 is the same on either store.

Choose it when the product already runs PostgreSQL. The counters go to an **additional database in the product's own cluster**: not the product's main database, and never a database or a cluster that another product shares. In that database quota has one schema, `quota`.

A customer's limits are not counters and do not go there. They are the product's data and stay in its **main database**, next to its other business data; quota reads and writes them through a separate interface that the product supplies (decided 2026-12-11, which amends [0006](decisions/0006-a-customers-limit-is-stored-beside-its-counters.md)). That interface is `Limits` (see [the customers' limits are a store of their own](#the-customers-limits-are-a-store-of-their-own)), and `quota.New` and `quotablock.New` need one, so the product passes its own over its main database and a limit never goes into the additional database. A product with no database uses DynamoDB.

An example integration will follow.

### The migration makes the tables

The service never makes its tables. The product's migration does, as the owner role of the additional database (the role that owns the database and the schema `quota`):

1. Create the schema `quota` in the additional database with the driver's DDL for the pinned version of `atoom.id/store/postgres`. `store-postgres schema --schema quota` prints it, and `postgres.SchemaScript("quota", 0)` returns the same script to a Go migration.
2. Grant the service's role `USAGE` on the schema and `SELECT`, `INSERT`, `UPDATE` and `DELETE` on the tables. No `CREATE`, no `TRUNCATE`, and nothing outside the schema. **No grant on sequences is needed:** the table of idempotency keys has an identity column, and the implicit `nextval` of an identity column is not permission-checked in PostgreSQL. The driver's advisory locks need no grant:

```sql
GRANT USAGE ON SCHEMA quota TO service_role;
GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA quota TO service_role;
```

`service_role` is the role the service connects as. A new version of the driver may change the tables, and the driver migrates no data (see "Counters across a table change" below).

### The service code

The service opens a pool to the additional database, checks the tables, runs the driver in its own process, and gives the driver's in-process client to `atoomstore.New`. `Check` then holds the driver to what quota needs. The service calls `CheckSchema` at start and never `EnsureSchema`: `EnsureSchema` would try to create tables, which the service's role may not do, and the check refuses to start on tables that are missing or of another version. The sweeper runs beside it and deletes expired counters.

```go
import (
	"context"
	"fmt"

	"atoom.id/common/call"
	"atoom.id/socket"
	"atoom.id/store/gen/atoom/store/v1alpha1/storev1alpha1connect"
	"atoom.id/store/postgres"

	"github.com/truvity/quota"
	"github.com/truvity/quota/atoomstore"
)

// OpenPostgres returns quota's Counter over the additional database of the product's own cluster (dsn names that database, not the main one), and a function that stops what it started.
func OpenPostgres(ctx context.Context, dsn string) (quota.Counter, func(), error) {
	pool, err := postgres.Open(ctx, postgres.Settings{DSN: dsn})
	if err != nil {
		return nil, nil, fmt.Errorf("open the pool: %w", err)
	}
	// The migration made the tables. Refuse to start on missing tables or on tables of another version.
	if err := postgres.CheckSchema(ctx, pool, "quota"); err != nil {
		pool.Close()
		return nil, nil, fmt.Errorf("the quota schema: %w", err)
	}
	svc, err := postgres.New(postgres.Options{Pool: pool, Schema: "quota"})
	if err != nil {
		pool.Close()
		return nil, nil, fmt.Errorf("the PostgreSQL item driver: %w", err)
	}

	// The sweeper frees expired counters. It runs as the same role and only deletes.
	sweepCtx, stopSweeper := context.WithCancel(context.Background())
	swept := make(chan struct{})
	go func() {
		defer close(swept)
		svc.RunSweeper(sweepCtx, postgres.SweepOptions{})
	}()

	hc, stopStore := socket.InProcess(svc.Handler())
	stop := func() {
		stopSweeper()
		<-swept
		stopStore()
		pool.Close()
	}
	client := storev1alpha1connect.NewItemServiceClient(hc, "http://store", call.ClientOptions()...)
	counter, err := atoomstore.New(client)
	if err == nil {
		err = counter.Check(ctx) // answered by the driver itself: counters, with their idempotency key
	}
	if err != nil {
		stop()
		return nil, nil, err
	}
	return counter, stop, nil
}
```

Pass the returned `Counter` to `quotablock.New` as in step 3, and call the returned function when the service stops.

### Durability

- **The driver commits every session with `synchronous_commit = on` and refuses a server with `fsync` off.** That an acknowledged add survives a failover is the cluster's job: run it with a synchronous standby. Without one, a failover may lose the last adds and the last limit writes. For counters that is the approximation quota already accepts ([0002](decisions/0002-admission-consumes-on-attempt.md)).
- **Back the cluster up.** The counters are in the backups of the additional database. A cluster that keeps no backups loses its counters when it is rebuilt, and counters are derived and approximate. The customers' limits are in the main database and its backups.

### Counters across a table change

atoom's PostgreSQL driver migrates no data. Tables of another version are refused, and the store's data must be made again. Counters are derived and approximate, so the migration drops the schema `quota` and makes it again, and the counters start from zero. The customers' limits are not in these tables: they are in the product's main database ([0004](decisions/0004-counter-keys-and-store.md)), so a table change loses no limit and needs no export. A product that still keeps its limits in these tables, until the interface for them ships, exports them first.

### Test

`countertest.Run` also runs against `store/postgres` on a local PostgreSQL in this repository's CI (`postgrescontract/`, a module of its own), as a role that holds exactly the grants above (and none on sequences), so a missing grant fails there. Your own tests use `quota.NewMemory()` as in step 10.

## Terms

- **Operation id.** The UUIDv7 a product makes once, at the start of an operation, and passes to `Admit` on every retry. It is the idempotency key, and its time picks the period. When a client chooses it, the product first [binds it to the content of the work](#one-id-counts-for-one-piece-of-work).
- **Plan** (capital P) is the JSON document, one per product, that declares meters, periods, default ceilings, scopes and fail modes. **plan** (lower case) is a customer's tariff, which quota never holds.
- **Block** is quota's service, `quota.v1alpha1.QuotaService`, with a kit that tests it ([the contract page](quota-block.md)). A Go host runs it in-process.
- **Sidecar** is the program `quota-sidecar`, a Go process that serves the block to a host not written in Go, on a local socket ([0008](decisions/0008-the-sidecars-deployment-shape.md)).
