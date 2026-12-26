#!/usr/bin/env bash
# Runs every Go fuzz target for FUZZTIME each (docs/plan/testing.md L4).
# CI uses 10s; `make fuzz-long` uses 10m. `go test -fuzz` accepts exactly one
# target per invocation, hence the loop.
#
# Usage: FUZZTIME=30s [FUZZ_SHARD=1/2] [FUZZ_LIST=1] scripts/run-fuzz.sh
#   FUZZ_SHARD=k/n  only every n-th target, starting at the k-th: shards 1/n to n/n
#                   together run each target exactly once
#   FUZZ_LIST=1     print the targets and run nothing
set -euo pipefail
cd "$(dirname "$0")/.."

fuzztime=${FUZZTIME:-30s}
shard=${FUZZ_SHARD:-1/1}
# A shard that matches nothing would pass without running anything.
[[ $shard =~ ^([1-9][0-9]*)/([1-9][0-9]*)$ ]] && ((BASH_REMATCH[1] <= BASH_REMATCH[2])) ||
  { echo "FUZZ_SHARD must be k/n with 1 <= k <= n, not '$shard'" >&2; exit 2; }
k=${BASH_REMATCH[1]} n=${BASH_REMATCH[2]}
found=0 i=0
while IFS=: read -r file name; do
  i=$((i + 1))
  (((i - k) % n == 0)) || continue
  found=1
  pkg="./$(dirname "$file")"
  echo "── $pkg $name ($fuzztime)"
  [[ -z ${FUZZ_LIST:-} ]] || continue
  go test "$pkg" -run '^$' -fuzz "^${name}\$" -fuzztime "$fuzztime"
# --exclude-dir=.claude: agent worktrees live under .claude/worktrees, and each is a whole
# checkout. Without this their copies of every target are found too, and `go test ./.claude/...`
# fails because they are not packages of this module.
done < <(grep -rEo '^func (Fuzz[A-Za-z0-9_]*)' --include='*_test.go' --exclude-dir=.claude . |
  sed -E 's/^\.\/(.*):func (Fuzz[A-Za-z0-9_]*)$/\1:\2/' | sort)

[[ $found -eq 1 ]] || { echo "no fuzz targets found" >&2; exit 1; }
