# The Plan file

How to write the Plan, the JSON file that lists what you count with quota and the default limit of each.

One product has one Plan.

**State: released.**

## An example

A made-up shop, `example-shop`: 100 exports a month and 1000 previews a day for each customer.

```json
{
  "kind": "QuotaPlan",
  "product": "example-shop",
  "lines": [
    {"meter": "exports", "period": "month", "ceiling": 100, "scope": "customer", "fail": "closed"},
    {"meter": "previews", "period": "day", "ceiling": 1000, "scope": "customer", "fail": "open"}
  ]
}
```

## The members

| Member | Value | Meaning |
|---|---|---|
| `kind` | `QuotaPlan` | Says what this file is |
| `product` | 1 to 63 of `a-z`, `0-9` and `-`, starting with a letter | Your product's name |
| `lines` | a list, at least one | One line for each meter |

Each line has five members, and all are required:

| Member | Value | Meaning |
|---|---|---|
| `meter` | 1 to 64 of `a-z`, `0-9`, `_`, `.` and `-`, starting with a letter | The name of a thing you count |
| `period` | `month` or `day` | A calendar month or day in UTC. The count starts at 0 in each new one |
| `ceiling` | a whole number from 0 to 2^53-1 | The **default limit**: the highest count in one period for a customer with no limit of its own. `0` admits nothing until the customer gets a limit |
| `scope` | `customer` or `organization` | Whose count it is. One meter has one of the two |
| `fail` | `closed` or `open` | What happens when the database does not answer: refuse the work (`closed`) or let it pass (`open`). There is no default |

## What is refused

The service does not start with a Plan that has an unknown member, a value outside these lists, two lines for one meter, or text after the object. It reports all faults in the values together. A member that is written twice is not reported.

The names are the ones that [audit](https://github.com/truvity/audit) takes too, so that what you limit can also be recorded.

## Changing a Plan

- **You may change** a default limit or `fail`. The new value counts from the next question after the service has the new Plan.
- **Do not change** the `period` or the `scope` of a meter. That would give every customer a fresh count. Make a new meter instead. quota does not check this for you.
- **A new meter** must be in the Plan of the service before your program asks for it.

The Plan is not signed. Whoever can change your installation's configuration can change it.

## Giving it to the service

With the chart, write the Plan under `plans.inline` in your values, or name a ConfigMap of your own in `plans.existingConfigMap`. A change of `plans.inline` restarts the pods; for your own ConfigMap, restart them yourself. See the [chart's page](../../charts/quota-service/README.md).

**Next:** [what the answers mean](answers.md).
