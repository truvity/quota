# Changelog

Notable changes, newest first.

## Unreleased

- A thing that no reader has yet.

## v1.0.0

A program asks over the network ([0011](docs/decisions/0011-quota-service.md)). The limits are kept by the service ([0006](docs/decisions/0006-x.md), amended; [0004](docs/decisions/0004-y.md)).

### Changed

- The sidecar, decided in [0008](docs/decisions/0008-z.md). Plans are not signed; see [decisions/0003](docs/decisions/0003-p.md).
- No Rust twin (design only: [0005](docs/decisions/0005-q.md)).
- A driver without counters is refused ([0004](docs/decisions/0004-y.md), which also records the owner's decisions of 2026-12-10: N stays).
- Decided by the owner on 2026-12-11: the limits are the product's data.
- **The decision records 0001 to 0007 and [the plan](docs/plan.md).**
- Everything in steps 2 to 4. Step 2 was built afterwards, in a product.
- Ceilings: a default ceiling is `ceiling` in the Plan. See [the guide](docs/integrating.md#a) and [audit](https://github.com/truvity/audit).
