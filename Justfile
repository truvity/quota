# Recipes for quota: what CI and people run. Run them inside the devbox shell (`devbox shell`, or `devbox run -- just <recipe>`).

set shell := ["bash", "-euo", "pipefail", "-c"]

default:
    @just --list

# Everything CI runs, in one go: build, format and lint, test, the generated code, the contract against the last release, advisories.
check: build lint test test-postgres generate-check proto-breaking check-advisories

# Build the module and vet it.
build:
    go build ./...
    go vet ./...
    cd postgrescontract && go build ./... && go vet ./...

# Test the module with the race detector, uncached.
test:
    go test -race -count=1 ./...

# The adapter's contract (countertest.Run) against atoom's store/postgres on a real PostgreSQL. It is a module of its own (postgrescontract/),
# so the driver and pgx are not dependencies of quota. QUOTA_POSTGRES_DSN names the database (a libpq connection string of a role that may create schemas and roles; the driver runs as a role of its own with exactly the documented grants); without it the
# test skips and says so, and QUOTA_REQUIRE_POSTGRES=1, which CI sets, makes a missing database a failure.
test-postgres:
    cd postgrescontract && go test -race -count=1 ./...

# Format check and lint, with the one configuration of the root, buf lint over the contract, and actionlint over the workflows.
lint:
    #!/usr/bin/env bash
    set -euo pipefail
    unformatted=$(gofmt -l .)
    [ -z "$unformatted" ] || { echo "gofmt: these files are not formatted:" >&2; echo "$unformatted" >&2; exit 1; }
    golangci-lint run --config .golangci.yaml ./...
    (cd postgrescontract && golangci-lint run --config ../.golangci.yaml ./...)
    buf lint
    actionlint

# Generate the Go code of the contract: buf.gen.yaml makes gen/ from proto/ (protoc-gen-go from devbox, protoc-gen-connect-go as the Go tool
# that go.mod pins).
generate:
    buf generate

# generate must leave no difference: the committed gen/ is what the generators make, and no generated file is untracked. CI runs it.
generate-check: generate
    #!/usr/bin/env bash
    set -euo pipefail
    git diff --exit-code -- gen proto || { echo "generate-check: the generated code is not current: run just generate" >&2; exit 1; }
    test -z "$(git ls-files --others --exclude-standard -- gen)" || { echo "generate-check: untracked generated files: run just generate and add them" >&2; exit 1; }

# Compare the contract with the last release (`buf breaking`). Before the first release there is nothing to compare with, and it says so.
# While the contract is v1alpha1 a break is allowed, and the changelog says so.
proto-breaking:
    #!/usr/bin/env bash
    set -euo pipefail
    prev=$(git tag --list 'v[0-9]*' --sort=-v:refname | head -n 1)
    if [ -z "$prev" ]; then
        echo "proto-breaking: SKIP: there is no release yet, nothing to compare with"
        exit 0
    fi
    buf breaking --against ".git#tag=$prev"

# Known advisories in the Go standard library and the module's dependencies. Needs the network (vuln.go.dev).
vuln:
    govulncheck ./...
    cd postgrescontract && govulncheck ./...

# What `check` and check.yaml's supply job run; the same as `vuln`.
check-advisories: vuln
