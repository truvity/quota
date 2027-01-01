# 0003. The Plan document

Status: accepted, 2026-12-10. Amended 2026-12-10 (owner decision): a Plan is not signed, and quota does not verify one; it is trusted by its delivery path (see the bullet "A Plan is not signed"). The decision bullets below are as amended. Partly superseded by [0006](0006-a-customers-limit-is-stored-beside-its-counters.md): the ceiling of a line is the default ceiling, and a customer's own limit is stored beside its counters. Partly superseded by [0010](0010-names-and-ids-are-the-ones-that-audit-takes.md): the form of `meter` and `product`.

## Context

A ceiling is a decision of the product, changed by a reviewed change. audit already has the shape of a configuration kind ([audit 0015](https://github.com/truvity/audit/blob/master/docs/decisions/0015-configuration-kinds.md)); its configuration kinds are signed documents, and quota does not follow that part (see the bullet "A Plan is not signed"). Its `Meter` document names a meter, its unit and its kind. A limit needs the rest: how much, in which span, for whom, and what to do when the store is down.

## Decision

- **A Plan is a document of the kind `QuotaPlan`,** one per product: a JSON object, which the host hands to `ParsePlan`. The kind carries the prefix of the repository, as audit's kinds carry theirs.
- **A Plan is not signed, and quota does not verify one (owner decision, 2026-12-10).** A Plan is trusted by its delivery path: built into the product's code, or shipped in the product's own project configuration, behind pull-request review, release and project isolation (the permissions that separate one project's configuration and secrets from another's). That is the same trust as a customer's limit, which is stored unsigned in the project's own table behind the product's role ([0006](0006-a-customers-limit-is-stored-beside-its-counters.md)). Wide write rights to a project's configuration are a question of platform permissions, and a signature on one file does not answer it.
- **The payload has a kind, a product and lines.** A line has five members, all required:

| Member | Values | Meaning |
|---|---|---|
| `meter` | an audit meter name without a slash | What is counted. The name of an audit `Meter` document |
| `period` | `month`, `day` | A calendar month or day in UTC. There is no other span, and no span of the customer's own |
| `ceiling` | an integer, 0 to 2^53-1 | The **default ceiling**: the most units a counter admits in a period for a customer with no limit of its own ([0006](0006-a-customers-limit-is-stored-beside-its-counters.md)). 0 admits nothing, so a customer needs a limit to use the meter |
| `scope` | `customer`, `organization` | Whose counter it is. One meter has one scope, so a counter is never kept by both |
| `fail` | `open`, `closed` | What `Admit` does when the store does not answer. **No default**: a line without it is invalid |

```json
{
  "kind": "QuotaPlan",
  "product": "url-shortener",
  "lines": [
    {"meter": "links.created", "period": "month", "ceiling": 100, "scope": "customer", "fail": "closed"}
  ]
}
```

- **No prices, no balances, no names of tiers.** A Plan says how many units a counter admits, and nothing about what they cost or who bought them.
- **The loader refuses what it does not know.** An unknown member, a second line for a meter, a period, scope or fail mode outside the lists, a ceiling out of bounds and data after the object are errors, and all faults are reported together. `ParsePlan` and `Plan.Validate` do it.
- **A meter never changes its period or its scope.** As in audit ([0007](https://github.com/truvity/audit/blob/master/docs/decisions/0007-meters.md)), a change is a new meter. A new period names new counters, which start from 0, so a change of period would hand every customer a fresh allowance. The default ceiling and the fail mode may change: the ceiling is read at each call, and takes effect at the next one.
- **The order of the lines means nothing.**

### What is built and what is not

- **Built:** the structs, `ParsePlan` and `Validate`, with table tests.
- **Planned:** a check that every `meter` is declared by an audit `Meter` document in force; a check at publication that a change keeps every meter's period and scope.

### Open

- **Decided in [0006](0006-a-customers-limit-is-stored-beside-its-counters.md): a customer with a ceiling of its own.** The ceiling of a line is the default. A customer's own limit is an item in the product's table, beside its counters, set through the library. Neither one Plan per tier nor overrides in the Plan.

## Consequences

- A default ceiling is a reviewed change, and it takes effect when the product ships the Plan. A customer's own limit is not: it is the product's data, pushed into the table ([0006](0006-a-customers-limit-is-stored-beside-its-counters.md)).
- Who may change a Plan is whoever may change the product's code or project configuration. There is no second check in quota, and no sequence to refuse an older Plan; a rollback of the product is a rollback of its Plan.
- A Plan without `fail` is refused at load, so no meter reaches production with an unconsidered outage behaviour.
- A host loads a Plan from whatever carries it (a value in code, a file of its configuration) and passes the bytes to `ParsePlan`.

## Roads not taken

- **A default fail mode.** Open is safe for a free allowance and wrong for a vendor that charges per call. Closed is the opposite. A default would pick for the author without a thought.
- **Limits in code or environment.** Not a document of its own, with no kind and no validation at load, changed by a deploy.
- **A signed Plan (a JWS under atoom's `signed` package, with a pinned publisher key and a sequence).** It would add a key to hold and rotate, a publisher to run and a reload path, to protect one file whose neighbours (the customers' limits, the product's code and its role) are not signed. Wide write rights to a project's configuration are a platform permission question, and a signature on one file does not fix them. Not taken (owner decision, 2026-12-10).
- **Prices in the Plan.** Price belongs to the product that sells ([0001](0001-purpose-scope-and-neighbours.md)).
- **A scope that is both.** Two counters for one meter, and a decision about which wins. A product that wants both declares two meters.
- **Anchored periods (from the day a subscription began).** They need a stored anchor per customer, which is a product table. Calendar periods in UTC need nothing. Open for a later record if a product needs them.
