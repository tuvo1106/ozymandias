#!/usr/bin/env bash
# Cheap drift checks for the documentation standard
# (docs/plan/documentation.md §5). Each check is a grep, deliberately: they are
# meant to be obviously correct and to fail loudly, not to be clever.
#
#   1. Every Go package under internal/ and pkg/ has a doc.go.
#   2. Every HTTP route pattern registered in Go code appears in docs/api.md.
#   3. Every `yaml:"…"` config key appears in its commented reference YAML.
#   4. Every self-metric name registered in Go code (Counter, Gauge,
#      GaugeFunc) appears in docs/metrics-catalog.md.
#   5. Relative links in tracked Markdown files resolve.
#   6. Every job in ci.yml is in the needs of `ci`, the required check.
set -euo pipefail
cd "$(dirname "$0")/.."

fail=0
err() { echo "✗ $*"; fail=1; }

# --- 1. doc.go per package -------------------------------------------------------
while read -r dir; do
  [[ -f "$dir/doc.go" ]] || err "$dir has Go files but no doc.go"
done < <(find internal pkg -name '*.go' ! -name '*_test.go' -print0 2>/dev/null |
  xargs -0 -n1 dirname | sort -u)

# --- 2. routes documented --------------------------------------------------------
# Go 1.22 mux patterns: "GET /path/{id}". Only the path is required in the doc.
while read -r route; do
  grep -qF -- "$route" docs/api.md || err "route $route is registered but missing from docs/api.md"
done < <(grep -rhoE '"(GET|POST|PUT|PATCH|DELETE) /[^" ]*"' cmd internal --include='*.go' --exclude='*_test.go' 2>/dev/null |
  sed -E 's/"[A-Z]+ ([^"]*)"/\1/' | sort -u)

# --- 3. config keys documented ---------------------------------------------------
check_config() { # <go package dir> <reference yaml>
  local dir=$1 ref=$2 key
  [[ -d $dir ]] || return 0
  while read -r key; do
    grep -qE "^[[:space:]]*#?[[:space:]]*${key}:" "$ref" ||
      err "config key '$key' ($dir) is missing from $ref"
  done < <(find "$dir" -maxdepth 1 -name '*.go' ! -name '*_test.go' -exec grep -hoE 'yaml:"[a-z0-9_]+' {} + |
    sed 's/yaml:"//' | sort -u)
}
check_config internal/config deploy/ozyd.yaml
check_config internal/agent/config deploy/agent.yaml

# --- 4. self-metrics catalogued --------------------------------------------------
# The pattern has to track the metric namespace, and nothing else makes it: a
# rename that outran it (ozymandias.* -> ozy.*) left this check matching
# nothing and still printing ✓, for documented and undocumented metrics
# alike. The emptiness guard is what makes that failure loud.
# Registration calls (Counter, CounterFunc, Gauge, GaugeFunc), and names that are keys of a
# table of gauge functions ("ozy.x": func(...)), the log store's way. A pattern that
# knew only the first form let a CounterFunc metric ship undocumented.
metrics=$( {
  grep -rhoE '(Counter|CounterFunc|Gauge|GaugeFunc)\("ozy\.[a-z0-9_.]+"' cmd internal --include='*.go' --exclude='*_test.go' 2>/dev/null |
    sed -E 's/.*\("([^"]+)"/\1/'
  grep -rhoE '"ozy\.[a-z0-9_.]+":[[:space:]]+func\(' cmd internal --include='*.go' --exclude='*_test.go' 2>/dev/null |
    sed -E 's/^"([^"]+)".*/\1/'
} | sort -u)
if [[ -z "$metrics" ]]; then
  err "no self-metrics matched: this check's pattern has drifted from the code"
else
  while read -r name; do
    grep -qF -- "\`$name\`" docs/metrics-catalog.md || err "metric $name is emitted but missing from docs/metrics-catalog.md"
  done <<<"$metrics"
fi

# --- 5. relative Markdown links resolve -----------------------------------------
root=$(pwd)
while read -r md; do
  mddir=$(dirname "$md")
  while read -r target; do
    target=${target%%#*}
    [[ -z "$target" ]] && continue
    # Lexical normalisation (the target may not exist); BSD realpath has no -m.
    resolved=$(python3 -c 'import os,sys;print(os.path.normpath(os.path.join(sys.argv[1],sys.argv[2])))' "$root/$mddir" "$target")
    # Links that leave the repo (e.g. ../app-node) point at sibling
    # checkouts that don't exist in CI; they are not ours to verify.
    [[ "$resolved" == "$root"/* ]] || continue
    [[ -e "$resolved" ]] || err "$md links to missing $target"
  done < <(grep -oE '\]\([^)[:space:]]+\)' "$md" | sed -E 's/^\]\((.*)\)$/\1/' |
    grep -vE '^(https?:|mailto:|#)' || true)
done < <(git ls-files '*.md')

# --- 6. every CI job is behind the required check (ADR-0066) --------------------
# `ci` is the one check main requires. A job missing from its `needs` still runs, but a pull
# request merges with it red, and nothing else would say so.
ci=.github/workflows/ci.yml
needs=$(awk '/^  [a-z0-9_-]+:/ { job = $1 } job == "ci:" && $1 == "needs:"' "$ci" | tr -c 'a-z0-9_-' ' ')
[[ -n "$needs" ]] || err "$ci: the ci job has no one-line needs: [...]"
while read -r job; do
  [[ $job == ci || " $needs " == *" $job "* ]] || err "$ci: job $job is not in the needs of the ci job"
done < <(awk '/^jobs:/ { on = 1; next } /^[^ #]/ { on = 0 } on && /^  [A-Za-z0-9_-]+:/ { sub(/:.*/, "", $1); print $1 }' "$ci")

if [[ $fail -eq 0 ]]; then echo "✓ docs checks passed"; fi
exit "$fail"
