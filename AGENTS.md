# AGENTS.md

The working rules of this repository, for AI agents. People follow the same rules.

## Every task

- The default branch is `master`. Work on a branch, open a pull request against `master`, and do not push to `master`.
- One change per branch. Use absolute paths in commands: the working directory may reset between calls.
- This repository is public. Write no hostname, account id, email, card serial, person's name, ticket key or private repository name. Use example names.
- Never print a secret or a token, not in output, logs, commits or pull request text.
- The usage and quota track owns this repository, as it owns audit. Ownership is the track's, not a named team's: no team names are written here.
- The maintainer decides. Present options with pros, cons and a recommendation, and do not pick.
- If a safety check or a permission prompt blocks you, stop and report. Do not work around it.
- Do not merge your own pull request. Wait for the `check` job, fix what it reports, and answer review comments: fix what is right, and reply with the reason to what you decline.
- Run `just check` inside the devbox shell before you push: `devbox run -- just check`.

## Records are append-only

- A decision record that is accepted is not rewritten. Write a new record that supersedes it, and move the old one to `docs/decisions/archive/` with a pointer to its successor. A typo or a broken link may be fixed in place. When a new record supersedes only part of an old one, the old record stays in place and its Status line says `Partly superseded by [NNNN](NNNN-slug.md)`.
- A new record has the next free number and the shape of the others: Status and date, Context, Decision, Consequences, Roads not taken.
- State each fact once and link to it. Mark what is built and what is planned. Write `Open:` where a question is open, and never invent an answer.

## Do not

- Put a price, a plan name for a customer, a balance or an invoice here. quota counts units against a ceiling and nothing more.
- Restate atoom's or audit's contracts. Link to the port, block or record.
- Add a default for the fail mode. A line that does not declare it is invalid.
- Meter a refusal, or make `Admit` reserve, refund or retry. [Record 0002](docs/decisions/0002-admission-consumes-on-attempt.md) decides it.
- Hold a limit in a product's code. The Plan is the source of every default ceiling, and `SetLimit` writes a customer's own limit: with the library, through the product's `Limits` ([record 0006](docs/decisions/0006-a-customers-limit-is-stored-beside-its-counters.md)); for a product that uses `quota-service` (released in v0.8.0), into a table that the service keeps ([record 0011](docs/decisions/0011-quota-service.md)).
- Let `quotablock` decide anything. It maps messages to the calls of package `quota` and asks the host's rules first; the rules of admission stay in the core.
- Add a call that scans or queries the table. The product's role has point reads and writes only; `Usage` reads one key per meter.
- Edit a file under `gen/` by hand. The contract is `proto/quota/v1alpha1/quota.proto`: change it, run `just generate`, and commit both. The proto adds no meaning of its own; it is the Go API's, and the kit (`conformance/`) holds both to it ([record 0007](docs/decisions/0007-quota-is-a-block.md)).
- Put a plan name, a tier or a price in a limit. It holds a ceiling and times, and the product's own data says why.
- Give the library's `Limits` a default, or store a limit there beside the counters without being asked. `quota.New` takes `Limits` apart from the `Counter`; `ItemLimits` is the explicit one-store option ([record 0006](docs/decisions/0006-a-customers-limit-is-stored-beside-its-counters.md)). `quota-service` (released in v0.8.0) keeps limits in a table of their own ([record 0011](docs/decisions/0011-quota-service.md#limits-move-to-the-service)).
