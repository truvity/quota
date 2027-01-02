# When not to use quota

quota answers one question before a piece of work: is this customer still under the limit for this day or month? This page says what it does not do.

## It is not the tool for

| You need | Why not quota | Take instead |
|---|---|---|
| A limit per second or per minute | Periods are a calendar day or month, in UTC | The rate limit of your gateway or proxy |
| Bills | It holds no price, plan name or invoice, and its counts are approximate | A billing system, fed from a log of what was used, such as [audit](https://truvity.github.io/audit/)'s |
| A balance or credits | It is no ledger | A ledger in your own database |
| A refund when the work fails | It counts the attempt. There is no reservation and no refund | A counter that you change in the same database transaction as the work |
| One central service for all products | There is one service for each product | A central quota or API management product |
| A plain counter inside a service, with no plan, period or customer limit | quota is more than you need | atoom's state `Count`, for a service built on [atoom](https://atoom.id) |

## It does not fit when

- **You do not run Kubernetes.** A caller signs in with a Kubernetes token. The [older library](guides/older-ways.md) works without it, but is not for new programs; running the server inside a program is planned.
- **You have no PostgreSQL.** The chart is made and tested with PostgreSQL only, and you supply atoom's driver as a container image.
- **Your limit must never be passed,** also when something is down. With the rule "let pass", work runs without being counted. With "refuse", paid work stops while quota or its database is down.
- **Every single use must be counted exactly.** A lost answer may count a use that was never done. A retry that comes after 128 other counted requests of the same customer and meter is counted twice. A retry more than an hour after the id was made is refused, not counted; if your program then makes a new id, the work counts again.
- **You cannot trust your own program to name the customer.** quota takes the customer id from the caller.

## What it costs you

- One more network step for every paid action.
- A service to run, update and watch, in two copies, each with two store drivers.
- A backup of the table of limits.

## What is measured, and what is not

quota-service has not run in a Kubernetes cluster yet. On 1 January 2027, on one shared computer with PostgreSQL:

- the middle call took 3.8 ms through the service (3.1 ms through the older Go library);
- two copies gave the database 150 ms for each question. With 50 questions at once for one customer, the database answered all in time. In three rounds of 100 at once, it answered 287 of the 300 in time, and 13 got no verdict.

Many questions at once for one customer wait for one row of the database. Measure on your own storage before you depend on it. Memory and time in a cluster are not measured.
