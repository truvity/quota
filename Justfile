# Recipes for quota: what CI and people run. Run them inside the devbox shell (`devbox shell`, or `devbox run -- just <recipe>`).

set shell := ["bash", "-euo", "pipefail", "-c"]

default:
    @just --list

# Everything CI runs, in one go: build, format and lint, test, advisories.
check: build lint test check-advisories

# Build the module and vet it.
build:
    go build ./...
    go vet ./...

# Test the module with the race detector, uncached.
test:
    go test -race -count=1 ./...

# Format check and lint, with the one configuration of the root, and actionlint over the workflows.
lint:
    #!/usr/bin/env bash
    set -euo pipefail
    unformatted=$(gofmt -l .)
    [ -z "$unformatted" ] || { echo "gofmt: these files are not formatted:" >&2; echo "$unformatted" >&2; exit 1; }
    golangci-lint run --config .golangci.yaml ./...
    actionlint

# Known advisories in the Go standard library and the module's dependencies. Needs the network (vuln.go.dev).
vuln:
    govulncheck ./...

# What `check` and check.yaml's supply job run; the same as `vuln`.
check-advisories: vuln
