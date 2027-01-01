# 0010. Names and ids are the ones that audit takes

Status: proposed, 2026-12-31. When accepted it supersedes one line each of [0003](0003-the-plan-document.md) (the form of `meter` and `product`) and [0004](0004-counter-keys-and-store.md) (the form of a part of a key), and their Status lines say so.

## Context

The meters of a Plan are audit's meters, and a counter's customer is the customer of the usage event ([0001](0001-purpose-scope-and-neighbours.md), [0004](0004-counter-keys-and-store.md)). The forms were not the same. quota took capitals, `:` and 128 characters in a meter's name, and an e-mail address as a customer. audit's emitter refuses all of these. A product could limit a meter or a customer for months and learn at its first usage record that the name cannot be recorded. A name never changes once it is released, so that is too late.

## Decision

quota and audit hold the same rule, and it is the stricter of the two:

| What | Form |
|---|---|
| Product | `^[a-z][a-z0-9-]{0,62}$` |
| Meter | `^[a-z][a-z0-9_.-]{0,63}$` |
| Customer id, organization id | `^[A-Za-z0-9._:+=@~*-]{1,128}$`, without an `@` between two non-empty parts, and without a pseudonym of audit's |

- **quota checks at the first moment:** a product and a meter when the Plan is read, an id in every call.
- **The values that must pass and must be refused are in one file,** which the tests read. audit keeps the shared file ([audit 0049](https://github.com/truvity/audit/blob/master/docs/decisions/0049-the-names-in-a-usage-event-have-one-form.md)), and quota a copy of it, `testdata/usage-names.json`, changed only together with it.
- **A slash stays out,** because it separates the parts of a counter's key.

## Consequences

- A name that works with quota works with audit.
- It is a breaking change. An id that is refused now cannot be used to read or delete a limit that was stored under it.
- A test holds the copy to the checksum of audit's file, and puts each of its values to the checks of the audit emitter that quota requires. A change made in audit is seen when quota takes that version.

## Roads not taken

- **A check of the Plan against audit's `Meter` documents alone.** It finds a wrong name only where both files are at hand, and never a wrong customer id.
- **A wider rule in audit.** audit's events are kept for years and read by others, so its rule is the one to follow.
