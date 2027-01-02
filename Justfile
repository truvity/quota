# Recipes for quota: what CI and people run. Run them inside the devbox shell (`devbox shell`, or `devbox run -- just <recipe>`).

set shell := ["bash", "-euo", "pipefail", "-c"]

default:
    @just --list

# Everything CI runs, in one go: build, format and lint, test, the generated code, the contract against the last release, advisories.
check: build lint test test-chart test-postgres test-service-postgres test-rqlite generate-check proto-breaking check-advisories

# The Helm chart of quota-service (charts/quota-service): lint, every refusal of testdata/refusals.txt, the committed renders of
# testdata/values/ (a template change shows as a diff that a reviewer reads), and those renders held to the Kubernetes API's
# schemas. kubeconform fetches the schemas, so it needs the network.
test-chart:
    helm lint charts/quota-service -f charts/quota-service/testdata/values/minimal.yaml
    bash charts/quota-service/testdata/refuse.sh
    for shape in minimal everything; do helm template quota charts/quota-service --namespace shop -f "charts/quota-service/testdata/values/$shape.yaml" > "charts/quota-service/testdata/golden/$shape.yaml"; done
    git diff --exit-code -- charts/quota-service/testdata/golden
    test -z "$(git ls-files --others --exclude-standard -- charts/quota-service/testdata/golden)" || { echo "test-chart: untracked golden renders: add them" >&2; exit 1; }
    kubeconform -strict -summary -kubernetes-version 1.36.0 -schema-location default -schema-location 'https://raw.githubusercontent.com/datreeio/CRDs-catalog/main/{{{{.Group}}/{{{{.ResourceKind}}_{{{{.ResourceAPIVersion}}.json' charts/quota-service/testdata/golden/*.yaml

# The changelog page of the documentation site, made from CHANGELOG.md.
site-changelog:
    go run ./hack/sitedocs -out dist/changelog.md

# The documentation site (site/ and docs/) into dist/site: the tests of the site's scripts, the build, and the checks of the built
# pages (site/family/README.md). The packages are those of site/package-lock.json, and none runs an install script. Nothing is
# published.
site: site-changelog
    cd site && npm ci --ignore-scripts --no-audit --no-fund
    cd site && npm test
    cd site && ASTRO_TELEMETRY_DISABLED=1 npm run build

# The built pages in a real browser (Chrome: CHROME_PATH, else /usr/bin/google-chrome). Run `just site` first.
site-browser-check:
    cd site && node family/scripts/check-browser.mjs

# The site on this machine. A change in docs/ shows after `node family/scripts/prepare.mjs` in site/.
site-serve address="127.0.0.1" port="4321": site-changelog
    cd site && npm ci --ignore-scripts --no-audit --no-fund
    cd site && node family/scripts/prepare.mjs && ASTRO_TELEMETRY_DISABLED=1 npx --no-install astro dev --host "{{ address }}" --port "{{ port }}"

# Build the module and vet it.
build:
    go build ./...
    go vet ./...
    cd postgrescontract && go build ./... && go vet ./...
    cd client && go build ./... && go vet ./...
    cd clientcontract && go vet ./...

# Test the module, the thin client and its contract with the module, with the race detector, uncached.
test:
    go test -race -count=1 ./...
    cd client && go test -race -count=1 ./...
    cd clientcontract && go test -race -count=1 ./...

# The adapter's contract (countertest.Run) against atoom's store/postgres on a real PostgreSQL. It is a module of its own (postgrescontract/),
# so the driver and pgx are not dependencies of quota. QUOTA_POSTGRES_DSN names the database (a libpq connection string of a role that may create schemas and roles; the driver runs as a role of its own with exactly the documented grants); without it the
# test skips and says so, and QUOTA_REQUIRE_POSTGRES=1, which CI sets, makes a missing database a failure.
test-postgres:
    cd postgrescontract && go test -race -count=1 .

# quota-service as it is installed (postgrescontract/service/): two copies of it, and a process of atom's store/postgres driver for the
# counters and another for the limits, on a real PostgreSQL. The database and the two variables are those of test-postgres. The test
# builds both programs and stops what it starts.
test-service-postgres:
    cd postgrescontract && go test -race -count=1 ./service/

# The adapter's contracts (countertest, and limitstest over ItemLimits) against atoom's rqlite driver. QUOTA_RQLITED names an rqlited and
# QUOTA_STORE_RQLITE atoom's store-rqlite of the release that go.mod requires: the recipe starts both on this machine and stops them. Or
# QUOTA_RQLITE_STORE_SOCKET names the socket of a driver that runs already. With none of these the test skips and says so, and
# QUOTA_REQUIRE_RQLITE=1 makes that a failure. CI sets it, and takes the two programs from rqlitecontract/fetch.sh, which on linux/amd64
# does the same here: export what it prints.
test-rqlite:
    #!/usr/bin/env bash
    set -euo pipefail
    if [ -z "${QUOTA_RQLITE_STORE_SOCKET:-}" ] && [ -n "${QUOTA_RQLITED:-}${QUOTA_STORE_RQLITE:-}" ]; then
        : "${QUOTA_RQLITED:?set it together with QUOTA_STORE_RQLITE}" "${QUOTA_STORE_RQLITE:?set it together with QUOTA_RQLITED}"
        dir=$(mktemp -d "${TMPDIR:-/tmp}/quota-rqlite.XXXXXX")
        pids=()
        trap 'for p in "${pids[@]}"; do kill "$p" 2>/dev/null || true; done; wait; rm -rf "$dir"' EXIT
        http=$((20000 + RANDOM % 10000))
        "$QUOTA_RQLITED" -http-addr "127.0.0.1:$http" -raft-addr "127.0.0.1:$((http + 10000))" "$dir/data" >"$dir/rqlited.log" 2>&1 &
        pids+=($!)
        export QUOTA_RQLITE_STORE_SOCKET="$dir/store.sock"
        "$QUOTA_STORE_RQLITE" serve --socket "$QUOTA_RQLITE_STORE_SOCKET" --rqlite-url "http://127.0.0.1:$http" --namespace durable >"$dir/store.log" 2>&1 &
        pids+=($!)
        for _ in $(seq 600); do [ -S "$QUOTA_RQLITE_STORE_SOCKET" ] && break; sleep 0.1; done
        # A busy port ends rqlited: the driver would then be talking to another program's server.
        if ! [ -S "$QUOTA_RQLITE_STORE_SOCKET" ] || ! kill -0 "${pids[0]}" 2>/dev/null; then
            tail -n 20 "$dir/rqlited.log" "$dir/store.log" >&2
            echo "test-rqlite: rqlited and store-rqlite did not start" >&2
            exit 1
        fi
    fi
    go test -race -count=1 -v ./rqlitecontract/

# Format check and lint, with the one configuration of the root, buf lint over the contract, and actionlint over the workflows.
lint:
    #!/usr/bin/env bash
    set -euo pipefail
    unformatted=$(gofmt -l .)
    [ -z "$unformatted" ] || { echo "gofmt: these files are not formatted:" >&2; echo "$unformatted" >&2; exit 1; }
    golangci-lint run --config .golangci.yaml ./...
    (cd postgrescontract && golangci-lint run --config ../.golangci.yaml ./...)
    (cd client && golangci-lint run --config ../.golangci.yaml ./...)
    (cd clientcontract && golangci-lint run --config ../.golangci.yaml ./...)
    buf lint
    actionlint

# Generate the Go code of the contract: buf.gen.yaml makes gen/ from proto/ (protoc-gen-go from devbox, protoc-gen-connect-go as the Go tool
# that go.mod pins).
#
# The thin client (client/) is a module of its own and does not import gen/, which is in the root module and would bring atoom with it.
# It has its own messages, made from the same file with another proto package (quotaclient.v1alpha1): the Go protobuf registry refuses two
# copies of one proto name in one program, and a product may link both modules. The package name of a message is not on the wire; the
# service's name, which is, is written in the client. clientcontract/ holds the two to each other.
generate:
    #!/usr/bin/env bash
    set -euo pipefail
    buf generate
    tmp=$(mktemp -d "${TMPDIR:-/tmp}/quota-client-proto.XXXXXX")
    trap 'rm -rf "$tmp"' EXIT
    mkdir -p "$tmp/quotaclient/v1alpha1"
    sed 's/^package quota\.v1alpha1;$/package quotaclient.v1alpha1;/' proto/quota/v1alpha1/quota.proto >"$tmp/quotaclient/v1alpha1/quota.proto"
    grep -q '^package quotaclient\.v1alpha1;$' "$tmp/quotaclient/v1alpha1/quota.proto" || { echo "generate: the package line of the proto was not found" >&2; exit 1; }
    buf generate "$tmp" --template client/buf.gen.yaml

# generate must leave no difference: the committed gen/ and client/gen/ are what the generators make, and no generated file is untracked.
# CI runs it.
generate-check: generate
    #!/usr/bin/env bash
    set -euo pipefail
    git diff --exit-code -- gen proto client/gen || { echo "generate-check: the generated code is not current: run just generate" >&2; exit 1; }
    test -z "$(git ls-files --others --exclude-standard -- gen client/gen)" || { echo "generate-check: untracked generated files: run just generate and add them" >&2; exit 1; }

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
    cd client && govulncheck ./...
    cd clientcontract && govulncheck ./...

# What `check` and check.yaml's supply job run; the same as `vuln`.
check-advisories: vuln
