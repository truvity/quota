# Changelog

Notable changes, newest first. The versions follow [Semantic Versioning](https://semver.org/); nothing is released yet.

## Unreleased

### Added

- **The decision records 0001 to 0005 and [the plan](docs/plan.md):** purpose and neighbours, admission that consumes on attempt, the Plan document, the counter keys and the store, and the polyglot sidecar (design only).
- **The Go package `github.com/truvity/quota`:** `Admit` with the decision it returns (`admitted`, `exhausted`, `unavailable`, and the `flagged` and `replayed` marks), the Plan loader with its validation (signature verification is a TODO), the calendar periods in UTC, the `Counter` interface with its contract tests, and the in-memory `Memory` counter.
- **The tests:** table tests for the plan, the periods and `Admit`, and concurrency tests with `Memory`: a burst of 8 at 99 of 100 admits exactly one, 1,000 callers admit exactly the ceiling, and 50 repeats of one operation count once.

### Changed

- **Ownership:** the usage and quota track owns the repository, as it owns audit (README, AGENTS.md).

- **`Admit` takes the period from the operation id.** `ID` must be a canonical lower-case UUIDv7, and the counter's period is the one of the id's time, so a retry just after midnight UTC counts once. An id that is not a UUIDv7, or whose time is more than `IDSkew` (2 minutes, `WithIDSkew`) ahead of the clock or more than `IDMaxAge` (1 hour by default, at most the counter margin; `WithIDMaxAge`) behind it, is refused as a request error (`ErrInvalid`). A retry inside `IDMaxAge` replays the original decision and counts once, while its key is still among the counter's last N keys (atoom's store port keeps 128 by default and evicts the oldest). A retry whose key has been evicted counts again, which is accepted because counters are approximate. `Memory` models the same eviction (`WithKeyLimit`).

### Not built yet

- The adapter from `Counter` to atoom's store port (it waits for the idempotency key on atoom's `Add`).
- Plan signature verification with atoom's `signed` package.
- Everything in steps 2 to 4 of [the plan](docs/plan.md).
