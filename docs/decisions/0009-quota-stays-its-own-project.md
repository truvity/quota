# 0009. quota stays its own project, on atoom's store

Status: accepted, 2026-12-31. Supersedes [0007](0007-quota-is-a-block.md) in part: the move into atoom at the second consumer. Partly superseded by [0011](0011-quota-service.md): a program that calls package `quota` directly may do so only until it has moved.

## Context

[0007](0007-quota-is-a-block.md) made quota a block that lives in this repository until its second consumer, and then moves into atoom as `blocks/quota`. The question came back before a second consumer did: does a part of quota belong in atoom, now or later?

What is general in quota is in atoom already. The one atomic add with a ceiling and an idempotency key is a feature of atoom's store port, and quota calls it ([0004](0004-counter-keys-and-store.md)). What this repository adds is about admission: the Plan, a customer's own limit, the fail mode, the decision and its status, and the sidecar. The rest that another program could use is small: the calendar period, the time in an operation id and the fail switch, about 100 lines in all.

## Decision

- **quota stays its own project on atoom's store (owner, 2026-12-31).** Nothing of it moves into atoom, and the number of its consumers does not change that.
- **It is not split.** The library, the block, the kit and the sidecar stay in this repository and are released together.
- **The rest of 0007 stands:** the contract `quota.v1alpha1.QuotaService`, the kit, the Go core as the one implementation, the rules of the host, and the store port under it.

## Consequences

- **Package `quota` stays public.** 0007 made it internal to the block after the move, and there is no move. A Go host that calls it directly keeps its import path.
- **New Go hosts still call the block** through `(*quotablock.Block).InProcess()`, because a direct call of package `quota` asks no rules.
- A program that needs a counter with a ceiling, and none of quota's rules, uses atoom's store port directly.

## Roads not taken

- **The move at the second consumer,** as 0007 had it. It would tie quota's releases to atoom's and change the import path of every Go host, and no user of quota would gain a feature by it.
- **The small general parts in atoom, the rest here.** About 100 lines, with one user today. It would be a second project to release for each change in them.
