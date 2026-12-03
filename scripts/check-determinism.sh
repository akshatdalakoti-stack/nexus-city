#!/usr/bin/env bash
# Determinism check for CI. It builds the headless runner, then:
#   1. runs seeds 42 and 7 for one simulated day, twice each, and fails if
#      the two runs of a seed end in different state hashes;
#   2. compares the final hashes for seeds 42, 7 and 2026 with the golden
#      values in core/testdata/golden-state-hashes.txt, and fails if the
#      simulation's behaviour has changed.
# If you change the simulation on purpose, regenerate the golden file with
#   scripts/check-determinism.sh --update
set -euo pipefail

root="$(cd "$(dirname "$0")/.." && pwd)"
golden="$root/core/testdata/golden-state-hashes.txt"
bin="$(mktemp -d)/headless$(go env GOEXE)"
(cd "$root/core" && go build -o "$bin" ./cmd/headless)

hash_of() { # seed hours
  "$bin" -seed "$1" -hours "$2" -quiet 2>&1 >/dev/null | grep -o 'state [0-9a-f]\{64\}' | cut -d' ' -f2
}

hours=24
if [[ "${1:-}" == "--update" ]]; then
  : >"$golden"
  for seed in 42 7 2026; do
    echo "$seed $hours $(hash_of "$seed" "$hours")" >>"$golden"
  done
  cat "$golden"
  exit 0
fi

fail=0
declare -A first
for seed in 42 7; do
  a="$(hash_of "$seed" "$hours")"
  b="$(hash_of "$seed" "$hours")"
  first[$seed]="$a"
  if [[ -z "$a" || "$a" != "$b" ]]; then
    echo "FAIL: seed $seed gave different hashes on two runs: $a vs $b"
    fail=1
  else
    echo "ok: seed $seed, ${hours} h, two runs -> $a"
  fi
done

while read -r seed h want; do
  [[ -z "$seed" || "$seed" == \#* ]] && continue
  got="${first[$seed]:-}"
  [[ -z "$got" || "$h" != "$hours" ]] && got="$(hash_of "$seed" "$h")"
  if [[ "$got" != "$want" ]]; then
    echo "FAIL: seed $seed, ${h} h: got $got, golden $want"
    fail=1
  else
    echo "ok: seed $seed, ${h} h matches golden"
  fi
done <"$golden"

exit "$fail"
