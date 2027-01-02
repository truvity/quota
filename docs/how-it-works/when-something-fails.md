# What if the database or the service is silent

This page says what happens to your work when the database or the quota service does not answer.

You decide in advance, for each thing you count, whether the work is refused or let pass. There is no default.

**State: released.**

Two different things can fail, and each has its own rule:

| What is silent | Who notices | Who decides | Where you write it |
|---|---|---|---|
| The database | `quota-service` | the Plan (the file that lists what you count) | `fail`: `closed` or `open` |
| `quota-service` | your program's client | your program | `NoAnswer`: `Refuse` or `LetPass` |

Write the same choice in both places.

## The database does not answer

![The database does not answer quota-service, and the fail mode of the meter in the Plan decides the answer to your program.](../architecture/store-down.svg)

In these words, "fail mode" is the `fail` line of the Plan.

1. **Your program asks.**
2. **The database gives no verdict** within the service's time limit, 150 ms.
3. **`closed`:** the service answers `UNAVAILABLE` (in the Go client: `unavailable`), and your program refuses the work.
4. **`open`:** the service answers `ADMITTED` with the mark `flagged` (in the Go client: `flagged`). The work runs. Log it and look into it.

The work may or may not have been counted: the database can have added it and lost the answer.

The service stays ready while the database is down, so that the Plan can decide. A lost or empty table of limits is treated the same way, so that no customer silently gets the default limit instead of their own.

## The service does not answer

![Your program gets no answer from quota-service, repeats once, then does what it has written down: refuse or let pass.](../architecture/service-down.svg)

1. **Your program asks.** The first try has 200 ms.
2. **The client pauses about 50 ms and tries once more,** with the same id, on a new connection. All of it takes at most 500 ms.
3. **Your program refuses or lets the work pass,** as you wrote down.
4. **Work that passed is not counted by quota,** so the limit can be passed by that much. If your program also reports use to audit, that report does not depend on quota.

## Not every failure is "no answer"

Only silence may let work pass. A wrong address path, a wrong token, or a program that is not on the list of callers is a fault: the client refuses the work and asks for an alert. Such a mistake would otherwise switch the limit off without anyone seeing it.

Some mistakes in an installation still look like silence, such as a wrong address or a wrong certificate authority. So the client also raises an alert when there has been no answer for more than five minutes, over three questions or more.

If your own request is cancelled or runs out of time, that is not "no answer": do not do the work.

The full table of cases is in the [record about the service](../decisions/0011-quota-service.md#what-the-product-does), and the client's side is on [Go client](../reference/go-client.md).

**Next:** [why each product has its own service](why-one-for-each-product.md).
