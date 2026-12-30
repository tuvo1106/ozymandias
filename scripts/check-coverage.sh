#!/usr/bin/env bash
# Runs the Go tests with the race detector, then enforces the coverage gates of docs/plan/testing.md
# §1: the module's total, and minimums for the critical packages in scripts/coverage-thresholds.txt.
# A package without statements is skipped.
#
# Usage: scripts/check-coverage.sh   (env: COVERPROFILE=coverage.out)
set -euo pipefail
cd "$(dirname "$0")/.."

module=$(go list -m)
profile=${COVERPROFILE:-coverage.out}
thresholds=scripts/coverage-thresholds.txt
testlog=$(mktemp)
filtered=$(mktemp)
trap 'rm -f "$testlog" "$filtered"' EXIT

# internal/tsdb/db takes about 5 minutes under -race on a fast SSD, and over 10, go test's default
# limit, on a CI runner. Its size is what finds the bugs: raise this, do not shrink the tests.
go test -race -timeout 25m -covermode=atomic -coverprofile="$profile" ./... | tee "$testlog"

fail=0

# --- total, minus cmd/*/main.go ------------------------------------------------
grep -vE "^${module}/cmd/[^/]+/main\.go:" "$profile" >"$filtered"
total=$(go tool cover -func="$filtered" | awk '/^total:/ { sub(/%/, "", $NF); print $NF }')
total_min=$(awk '$1 == "TOTAL" { print $2 }' "$thresholds")
if awk -v t="$total" -v m="$total_min" 'BEGIN { exit !(t + 0 < m + 0) }'; then
  echo "✗ total coverage ${total}% is below ${total_min}%"
  fail=1
else
  echo "✓ total coverage ${total}% (gate ${total_min}%)"
fi

# --- per-package gates ----------------------------------------------------------
# `go test -cover` prints one line per package, e.g.
#   ok  	github.com/.../internal/clock	0.2s	coverage: 91.3% of statements
#   	github.com/.../internal/foo		coverage: 0.0% of statements   (no tests)
while read -r pattern min; do
  [[ -z "$pattern" || "$pattern" == \#* || "$pattern" == "TOTAL" ]] && continue
  while read -r pkg pct; do
    rel=${pkg#"$module"/}
    # shellcheck disable=SC2053  # the pattern is a deliberate glob
    [[ $rel == $pattern ]] || continue
    if awk -v p="$pct" -v m="$min" 'BEGIN { exit !(p + 0 < m + 0) }'; then
      echo "✗ ${rel}: ${pct}% is below ${min}% (${pattern})"
      fail=1
    else
      echo "✓ ${rel}: ${pct}% (gate ${min}%)"
    fi
  done < <(sed -nE 's/.*[[:space:]]('"${module//\//\\/}"'[^[:space:]]*)[[:space:]].*coverage: ([0-9.]+)% of statements.*/\1 \2/p' "$testlog")
done <"$thresholds"

exit "$fail"
