#!/usr/bin/env bash
# Fetch the two programs that `just test-rqlite` runs, for linux/amd64: rqlited, and atoom's store-rqlite driver. This file is the one
# place of their versions, addresses and sha256 sums. Each archive is checked against its sum before anything of it is unpacked.
#
#   rqlitecontract/fetch.sh DIR
#
# Writes the two programs into DIR and prints, on stdout, the two variables of the recipe (QUOTA_RQLITED, QUOTA_STORE_RQLITE), in the
# form of GitHub's $GITHUB_ENV.
set -euo pipefail

# The driver is of the atoom release that go.mod requires (atoom.id/store). Change the version and the sum together with go.mod.
driver_version=0.45.0
driver_sha256=b86d5a25db60ae5057383540d7ea4a56ed9ec52d6b626b3a3ac84b6e51b6bbbe
driver_url="https://atoom.id/download/v${driver_version}/atoom-store-rqlite_${driver_version}_linux_amd64.tar.gz"

rqlite_version=10.6.6
rqlite_sha256=b0fdc2d526b03c0d933e27bf84f53d447791d1a6e331e74fa2013750bf621aba
rqlite_url="https://github.com/rqlite/rqlite/releases/download/v${rqlite_version}/rqlite-v${rqlite_version}-linux-amd64.tar.gz"

die() {
    echo "rqlitecontract/fetch.sh: $*" >&2
    exit 1
}

[ $# -eq 1 ] || die "give the directory to write the programs into"
[ "$(uname -s)-$(uname -m)" = Linux-x86_64 ] || die "the pinned programs are for linux/amd64 only"

gomod="$(dirname "$0")/../go.mod"
required=$(awk '$1 == "atoom.id/store" { print $2 }' "$gomod")
[ "$required" = "v${driver_version}" ] ||
    die "go.mod requires atoom.id/store ${required:-(none found)}, but the pinned rqlite driver is v${driver_version}: pin the driver of the same release in this file, with its sum"

mkdir -p "$1"
dir=$(cd "$1" && pwd)

# fetch URL SUM FILE: the archive at URL, kept only if its sum is SUM.
fetch() {
    curl --fail --silent --show-error --location --proto '=https' --proto-redir '=https' --retry 3 --output "$3" "$1"
    echo "$2  $3" | sha256sum --check --status || die "$1 does not have the pinned sha256 $2"
}

fetch "$driver_url" "$driver_sha256" "$dir/driver.tar.gz"
fetch "$rqlite_url" "$rqlite_sha256" "$dir/rqlite.tar.gz"
tar -xzf "$dir/driver.tar.gz" -C "$dir" atoom-store-rqlite
tar -xzf "$dir/rqlite.tar.gz" -C "$dir" --strip-components=1 "rqlite-v${rqlite_version}-linux-amd64/rqlited"

echo "QUOTA_RQLITED=$dir/rqlited"
echo "QUOTA_STORE_RQLITE=$dir/atoom-store-rqlite"
