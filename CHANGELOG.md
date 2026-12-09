# Changelog

Notable changes, newest first. The versions follow [Semantic Versioning](https://semver.org/); nothing is released yet.

## Unreleased

### Added

- **The decision records 0001 to 0005 and [the plan](docs/plan.md):** purpose and neighbours, admission that consumes on attempt, the Plan document, the counter keys and the store, and the polyglot sidecar (design only).
- **The Go package `github.com/truvity/quota`:** `Admit` with the decision it returns (`admitted`, `exhausted`, `unavailable`, and the `flagged` and `replayed` marks), the Plan loader with its validation (signature verification is a TODO), the calendar periods in UTC, the `Counter` interface with its contract tests, and the in-memory `Memory` counter.
- **The tests:** table tests for the plan, the periods and `Admit`, and concurrency tests with `Memory`: a burst of 8 at 99 of 100 admits exactly one, 1,000 callers admit exactly the ceiling, and 50 repeats of one operation count once.

### Not built yet

- The adapter from `Counter` to atoom's store port (it waits for the idempotency key on atoom's `Add`).
- Plan signature verification with atoom's `signed` package.
- Everything in steps 2 to 5 of [the plan](docs/plan.md).
