# What happens between the question and the yes or no

This page follows one question to quota, from "may this customer do it?" to a yes or a no.

**State: released.**

## A yes

![Your program asks quota-service, which checks the caller, reads the customer's limit and adds one to the counter.](../architecture/one-more.svg)

1. **Your program asks,** before the work: which customer, which meter (the thing you count), how much, and an [id for this piece of work](ids-and-periods.md).
2. **The service checks the caller.** A program that is not on its list is refused.
3. **It reads the customer's limit,** the highest count in one period. Without a limit of the customer's own, the default in the Plan counts. The Plan is the file that lists your meters.
4. **The database adds the amount only if the limit allows it,** in one write. So two requests cannot both take the last place.
5. **Your program does the work** if the answer is `ADMITTED` (in the Go client: `admitted`).

The count happens at the question, before the work. If the work then fails, the count stays: there is no refund.

## A no

![The database refuses the add at the limit, quota-service answers exhausted, and your program refuses the customer.](../architecture/limit-reached.svg)

1. **Your program asks,** as always.
2. **The database refuses to add,** because the limit would be passed. The count does not move.
3. **The service answers `EXHAUSTED`.**
4. **Your program refuses the customer.** Nothing was counted and no work was done.

A request for more than what is left is refused whole: quota never admits a part of it.

The service gives the database 150 ms for one question. What happens when that is not enough is on [When something fails](when-something-fails.md). The rules behind the count are in the [record about admission](../decisions/0002-admission-consumes-on-attempt.md).

**Next:** [why a retry is counted once](ids-and-periods.md).
