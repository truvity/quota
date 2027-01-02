# Why a retry is counted once, and in which month

Each piece of work has one id: quota counts that id once, in the day or month that the id's time falls in.

**State: released.**

## The operation id

The **operation id** is the id of one piece of work. Make it once, when the work starts, and send the same id on every retry.

It is a UUIDv7 in lower case: a random id that starts with the time it was made. quota takes no other form.

Asked again with the same id, quota answers yes again, with the total of the first answer, and marks the answer as a repeat (`replayed`). It answers yes even when the limit has been reached since.

A refusal writes nothing. So an id that was refused is a new attempt when you send it again, for example after the limit was raised.

## For how long

Two limits:

- **One hour.** An id whose time is more than an hour in the past is refused as invalid. It is not counted again. An id more than 2 minutes in the future is refused too.
- **The last ids.** The database keeps only the last ids of each count: 128 with PostgreSQL. A retry that comes after that many other requests for the same customer and meter is counted again.

## One id for one piece of work

quota cannot see what your work is. The same id with other work would be counted once. So when your **customer** chooses the id, make a new one from their id and the content of the work, and send that:

```go
id, err := client.OperationIDFor(customersID, exportFormat, exportName)
```

The same id with the same content gives the same result, which is a retry. Other content gives another id, which is counted.

## In which day or month

A **period** is a calendar day or month in UTC, as the Plan says for each meter (each thing you count). The count starts at 0 in each new period.

The period comes from the time **inside the id**, not from the time the question arrives. A retry just after midnight, with the id of an attempt made just before, lands in the first attempt's period and counts once.

A count expires 7 days after its period ends.

The reasons are in the [record about admission](../decisions/0002-admission-consumes-on-attempt.md) and the [record about counters and their storage](../decisions/0004-counter-keys-and-store.md).

**Next:** [when something fails](when-something-fails.md).
