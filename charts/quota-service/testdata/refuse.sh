#!/usr/bin/env bash
# Every line of refusals.txt must make `helm template` fail with the words it names. Each case is the minimal values file with the
# line's overrides on top. A chart that renders a manifest the programs reject moves the failure to a crash loop in a cluster.
set -uo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
chart="$here/.."
fail=0
count=0
while IFS=$'\t' read -r overrides want; do
    case "$overrides" in '' | '#'*) continue ;; esac
    read -r -a extra <<<"$overrides"
    count=$((count + 1))
    if out=$(helm template t "$chart" -f "$here/values/minimal.yaml" "${extra[@]}" 2>&1); then
        echo "NOT REFUSED: $overrides"
        fail=1
    elif ! grep -qF -- "$want" <<<"$out"; then
        echo "REFUSED WITHOUT SAYING WHY: $overrides"
        echo "  wanted the words: $want"
        echo "  said: $(tail -3 <<<"$out" | tr '\n' ' ')"
        fail=1
    fi
done <"$here/refusals.txt"
[ "$count" -gt 0 ] || { echo "no refusal was read"; exit 1; }
[ "$fail" -ne 0 ] || echo "all $count refusals hold"
exit "$fail"
