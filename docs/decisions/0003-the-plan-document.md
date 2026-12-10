# 0003. The Plan document

Status: accepted, 2026-12-10. Partly superseded by [0006](0006-a-customers-limit-is-stored-beside-its-counters.md): the ceiling of a line is the default ceiling, and a customer's own limit is stored beside its counters.

## Context

A ceiling is a decision of the product, changed by a reviewed change and not by a deploy of code. audit already has the shape: its configuration kinds are signed documents, verified by atoom's signed-document verifier, read through atoom's source port, with the last good set kept ([audit 0015](https://github.com/truvity/audit/blob/master/docs/decisions/0015-configuration-kinds.md)). Its `Meter` document names a meter, its unit and its kind. A limit needs the rest: how much, in which span, for whom, and what to do when the store is down.

## Decision

- **A Plan is a signed document of the kind `QuotaPlan`,** one per product. It follows the format of atoom's signed document: a JWS in the general JSON serialisation, ES384, whose protected header names the key id, the sequence and the kind, under the keys the host pins. The kind carries the prefix of the repository, as audit's kinds carry theirs.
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
- **TODO, signature verification.** The host verifies the document with atoom's `signed` package (`VerifyDocument` with the kind `QuotaPlan` and the pinned publishers, `Compare` for the sequence, `ParseObject` for the payload, which refuses a duplicate member and a nesting deeper than 64). `ParsePlan` today takes a payload that something else has verified.
- **Planned:** a check that every `meter` is declared by an audit `Meter` document in force; a check at publication that a change keeps every meter's period and scope.

### Open

- **Decided in [0006](0006-a-customers-limit-is-stored-beside-its-counters.md): a customer with a ceiling of its own.** The ceiling of a line is the default. A customer's own limit is an item in the product's table, beside its counters, set through the library. Neither one Plan per tier nor overrides in the signed Plan.

## Consequences

- A default ceiling is a reviewed, signed change, with a sequence, so a replayed old Plan is refused by the verifier. A customer's own limit is not: it is the product's data, pushed into the table ([0006](0006-a-customers-limit-is-stored-beside-its-counters.md)).
- A Plan without `fail` is refused at load, so no meter reaches production with an unconsidered outage behaviour.
- A host that loads documents already (audit's writer, a product on atoom's source port) loads a Plan the same way.

## Roads not taken

- **A default fail mode.** Open is safe for a free allowance and wrong for a vendor that charges per call. Closed is the opposite. A default would pick for the author without a thought.
- **Limits in code or environment.** Not reviewed, not signed, changed by a deploy.
- **Prices in the Plan.** Price belongs to the product that sells ([0001](0001-purpose-scope-and-neighbours.md)).
- **A scope that is both.** Two counters for one meter, and a decision about which wins. A product that wants both declares two meters.
- **Anchored periods (from the day a subscription began).** They need a stored anchor per customer, which is a product table. Calendar periods in UTC need nothing. Open for a later record if a product needs them.
