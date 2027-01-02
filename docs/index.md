# Ask before the action: may this customer still do it?

Usage that quota counts stays at or under each customer's limit. A repeated request with the same id is counted once, for up to one hour.

(Not the ResourceQuota of Kubernetes: this limits **your** customers.)

**Version 0.9.0, early: released, and not yet run in a Kubernetes cluster; before version 1.0 a release may change the API.**
It runs beside your product; your program asks it with a small Go library.

**Known limit:** many questions at once for one customer wait in line in the database. quota stops waiting for the database after 150 ms; then your rule decides.

<picture>
  <source media="(max-width: 600px)" srcset="architecture/front-tall.svg">
  <img src="architecture/front.svg" alt="Your program asks quota-service, which reads the customer's limit and adds one to the count in your database, then answers yes or no.">
</picture>

1. Your program asks before the work.
2. quota checks that your program is on its list.
3. It reads this customer's limit, or takes the default from the Plan: a small file that lists what you count, with the default limit, and is given to the service when it is installed.
4. The database adds one only if the limit allows it, in one step, so two requests cannot both take the last one.

## Three things you can rely on

**Counted work stops at the limit.** Also with two copies, one of them killed. Work let through without a count can pass it. [Tests][t1]

**A repeat with the same id counts once, for up to an hour.** Only while the database still remembers the id: with PostgreSQL, the last 128 of one customer's count. [Tests][t1]

**Your rule decides when quota cannot count.** Refuse, or let pass: you write it in the Plan for a silent database, and in your program for a silent service. Neither has a default. [Tests][t2]

Tests run on one machine, with a real PostgreSQL.

[t1]: https://github.com/truvity/quota/blob/v0.9.0/postgrescontract/service/service_test.go
[t2]: https://github.com/truvity/quota/blob/v0.9.0/postgrescontract/service/client_test.go

## Is it for you?

**Yes, when** you limit a customer or an organization by day or month (UTC), and:

- you run Kubernetes and PostgreSQL;
- you supply [atoom's PostgreSQL driver](https://atoom.id/store/postgres#get-it) as a container image;
- your program is in Go, or you will write a small client.

**No, when** you need [a limit per second, billing, a balance, a refund when the work fails, or one central service for all products](when-not.md).

## One example: an export

The Plan gives each customer 100 `exports` a month; `SetLimit` gives one customer another limit.
Only listed programs may ask, with a Kubernetes token, over an encrypted connection. The list says who may count and who may set limits.

```go
import (
	"context"
	"fmt"
	"log"

	"github.com/truvity/quota/client"
	quotav1alpha1 "github.com/truvity/quota/client/gen/quotaclient/v1alpha1"
)

// What to do when quota does not answer, for each thing you count. Given to client.New as NoAnswer.
var noAnswer = map[string]client.Rule{"exports": client.Refuse}

func export(ctx context.Context, quota *client.Client, customerID, operationID string, makeExport func() error) error {
	d, err := quota.Admit(ctx, &quotav1alpha1.AdmitRequest{
		Product: "example-shop",
		Scope:   quotav1alpha1.Scope_SCOPE_CUSTOMER,
		ScopeId: customerID,
		Meter:   "exports", // what you count
		Amount:  1,
		Id:      operationID, // a UUIDv7: made once, kept for every retry
	})
	if err != nil {
		return err // your request ended, or the meter has no rule: do not work
	}
	if !d.Work { // no. d.Reason is "exhausted" when the limit is reached
		return fmt.Errorf("export refused: %s", d.Reason)
	}
	if d.Reason != client.ReasonAdmitted { // let through: no answer, or no verdict from the database
		log.Printf("export without a sure count: %s", d.Reason)
	}
	return makeExport() // yes
}
```

[Making `quota`](guides/connect.md). What `Admit` returns:

| What happened | `d.Work` | `d.Reason` | `err` |
|---|---|---|---|
| Under the limit | `true` | `admitted` | nil |
| Limit reached | `false` | `exhausted` | nil |
| No answer from the service, rule `Refuse` | `false` | `no_answer` | nil |

With the rule `LetPass`, no answer gives `true`: the work runs, and quota may not have counted it. [Every other case](guides/connect.md#what-admit-returns).

Next: [install it](guides/install.md). More [examples](examples/admitted.md).

## Where it fits

quota works without the other three. The only part it needs from them is atoom's database driver.
It keeps working without audit; a bill belongs to audit's log, not to quota.

- [**session**](https://truvity.github.io/session/): sign-in for your websites.
- [**audit**](https://truvity.github.io/audit/): the log of what was used.
- **quota**: the question before the work.
- [**atoom**](https://atoom.id): the shared parts.
