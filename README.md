# quota

quota answers one question before a piece of work: may this customer still do it, today or this month? Your program asks, and quota admits and counts the work in one step, or refuses it at the limit; the same id asked twice counts once.

![Your program asks quota-service, which reads the customer's limit and adds one to the count in your database, then answers yes or no.](docs/architecture/front.svg)

## State

**v0.9.0: released, and early.** The normal way is `quota-service`, one for each product, beside that product, with its count in your PostgreSQL and a small Go client. It has **not run in a Kubernetes cluster yet**. Before 1.0 a release may change the API. The library and the sidecar are [older ways](docs/guides/older-ways.md).

## When it fits

- You limit what each customer may do in a day or a month, such as 100 `exports` a month for a customer of `example-shop`.
- You run Kubernetes and PostgreSQL.

It is not a rate limiter, billing or a ledger, and it does not fit a limit that must never be passed while something is down. [When not to use quota](docs/when-not.md).

## Start

The documentation is also [a site](https://truvity.github.io/quota/).

- [Install quota-service](docs/guides/install.md).
- [Connect your program](docs/guides/connect.md).
- [How it works](docs/how-it-works/the-idea.md), and [all the documentation](docs/README.md).

## Checking a release

Releases have build attestations, from v0.8.0 also for the service's image and its chart. [Check what you install](docs/guides/check-a-release.md) has the commands.

## Develop

Run the recipes inside the devbox shell (`devbox shell`, or `devbox run -- just <recipe>`).

```sh
just build    # go build and go vet
just test     # go test -race
just lint     # gofmt and golangci-lint
just generate # buf generate: gen/ from proto/
just check    # all of them, the generated code, and govulncheck
```

The working rules are in [AGENTS.md](AGENTS.md), the reasons in the [decision records](docs/decisions/README.md), the next steps in [the plan](docs/plan.md), and the changes in the [changelog](CHANGELOG.md).

## Security

Report a vulnerability privately, as the [security policy](https://github.com/truvity/quota/security/policy) says. Do not open a public issue.

## Licence

MIT. See [LICENSE](LICENSE).
