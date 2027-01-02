# Changelog

Notable changes, newest first.

## v1.0.0

A program asks over the network. The limits are kept by the service.

### Changed

- The sidecar. Plans are not signed.
- No Rust twin (design only).
- A driver without counters is refused (decided on 2026-12-10: N stays).
- Decided on 2026-12-11: the limits are the product's data.
- **The decision records and [the plan](https://github.com/truvity/quota/blob/v1.0.0/docs/plan.md).**
- Everything in steps 2 to 4.
- Limits: a default limit is `ceiling` in the Plan. See [the guide](https://github.com/truvity/quota/blob/v1.0.0/docs/integrating.md#a) and [audit](https://github.com/truvity/audit).
