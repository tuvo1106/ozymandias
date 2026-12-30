#!/usr/bin/env bash
# Enforces docs/plan/extensibility.md §1: the core never names a specific instrumented app.
#
# The built-in denylist is the role tokens the public docs use. The owner's real app names are in
# docs/private/app-names.txt (gitignored), and are skipped where that file is absent.
set -euo pipefail
cd "$(dirname "$0")/.."

dirs=()
for d in cmd internal pkg sdk web/src; do [[ -d $d ]] && dirs+=("$d"); done

if [[ ${#dirs[@]} -eq 0 ]]; then echo "✓ no core code yet"; exit 0; fi

pattern='app-node|app-python|app-ruby'
private=docs/private/app-names.txt
if [[ -f $private ]]; then
  while IFS= read -r line; do
    [[ -z $line || $line == \#* ]] && continue
    pattern="$pattern|$line"
  done < "$private"
else
  echo "note: $private absent; checking the public role tokens only"
fi

if matches=$(grep -rniE "$pattern" "${dirs[@]}" --exclude-dir=node_modules --exclude-dir=dist); then
  echo "✗ app-specific names found in the core (docs/plan/extensibility.md §1):"
  echo "$matches"
  exit 1
fi
echo "✓ no app coupling in: ${dirs[*]}"
