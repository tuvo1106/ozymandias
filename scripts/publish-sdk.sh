#!/usr/bin/env bash
# The SDK publishing pipeline, as a dry run: build the package as a registry would get it,
# install it somewhere clean, use it, and let the registry's own client check it.
#
#   scripts/publish-sdk.sh python|node [tag]
#
# Nothing is uploaded, and there is no flag for it: the first publish is the owner's decision
# (ADR-0014) and gets its own ADR and change (docs/sdk/publishing.md). With a tag
# (sdk-python-v0.3.0) the version, the tag and the changelog must also agree.
set -euo pipefail
cd "$(dirname "$0")/.."

sdk=${1:-}; tag=${2:-}
case $sdk in python | node) ;; *) echo "usage: $0 python|node [tag]" >&2; exit 2 ;; esac
WORK=$(mktemp -d "${TMPDIR:-/tmp}/ozy-publish.XXXXXX")
trap 'rm -rf "$WORK"' EXIT
fail() { echo "✗ $1" >&2; exit 1; }
ok() { echo "✓ $1"; }

if [[ $sdk == python ]]; then
  version=$(sed -nE 's/^version = "(.*)"$/\1/p' sdk/python/pyproject.toml | head -1)
else
  version=$(node -p 'require("./sdk/node/package.json").version')
fi
[[ $version =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || fail "version \"$version\" is not X.Y.Z"

if [[ $sdk == node ]]; then # the version the SDK reports to the agent
  grep -qF "SDK_VERSION = \"$version\"" sdk/node/src/index.ts || fail "SDK_VERSION in src/index.ts is not $version"
fi

if [[ -n $tag ]]; then
  [[ $tag == "sdk-$sdk-v$version" ]] || fail "tag $tag, but the package says $version (want sdk-$sdk-v$version)"
  log=sdk/$sdk/CHANGELOG.md
  grep -qF "## [$version]" "$log" || fail "$log has no section for $version"
  unreleased=$(awk '/^## \[Unreleased\]/ {on = 1; next} /^## / {on = 0} on && NF' "$log")
  [[ -z $unreleased ]] || fail "$log still has entries under Unreleased: move them to $version"
  ok "tag, version and changelog agree on $version"
fi

if [[ $sdk == python ]]; then
  uv build --quiet --out-dir "$WORK/dist" sdk/python
  wheel=$WORK/dist/ozy-$version-py3-none-any.whl; sdist=$WORK/dist/ozy-$version.tar.gz
  [[ -f $wheel && -f $sdist ]] || fail "expected a wheel and an sdist, got: $(ls "$WORK/dist")"
  ok "built $(basename "$wheel") and $(basename "$sdist")"
  uvx --quiet twine==7.0.0 check --strict "$wheel" "$sdist" || fail "PyPI would refuse the metadata"
  ok "the metadata and README are what PyPI accepts"
  for artifact in "$wheel" "$sdist"; do
    # -I and a directory of its own, so that the checkout cannot be what is imported.
    (cd "$WORK" && uv run --quiet --no-project --isolated --with "$artifact" python -I - "$version" <<'PY')
import importlib.metadata as metadata, pathlib, sys
import ozy
assert ozy.__version__ == sys.argv[1], ozy.__version__
from ozy.integrations.logging import JSONFormatter
assert metadata.version("ozy") == sys.argv[1], metadata.version("ozy")
assert not metadata.requires("ozy"), "the SDK must have no dependencies"
assert (pathlib.Path(ozy.__file__).parent / "py.typed").exists(), "py.typed is missing"
ozy.init(service="check")
with ozy.tracer.trace("check"):
    ozy.statsd.increment("check")
PY
    ok "$(basename "$artifact") installs into a clean environment and works"
  done
  echo "dry run: would upload ozy $version to PyPI"
else
  root=$PWD
  pinned() { node -p 'require(process.argv[1]).version' "$root/sdk/node/node_modules/$1/package.json"; }
  name=@tuvo1106/ozy # plain "ozy" is taken on npm (ADR-0014)
  (cd sdk/node && npm ci --silent --no-audit --no-fund && npm run --silent build && npm pack --silent --ignore-scripts --pack-destination "$WORK" >/dev/null)
  mkdir "$WORK/pkg" "$WORK/app"
  tar -xzf "$WORK/ozy-$version.tgz" -C "$WORK/pkg" --strip-components 1
  # The registry name goes on the copy: in this repo, and in the apps that vendor it, it is "ozy".
  (cd "$WORK/pkg" && npm pkg set "name=$name" && npm pkg delete scripts devDependencies && npm pack --silent --pack-destination "$WORK" >/dev/null)
  tgz=$WORK/tuvo1106-ozy-$version.tgz
  [[ -f $tgz ]] || fail "npm pack made no $(basename "$tgz")"
  ok "built $(basename "$tgz")"
  (cd "$WORK/app" && npm init -y >/dev/null && npm install --silent --no-audit --no-fund "$tgz" "typescript@$(pinned typescript)" "@types/node@$(pinned @types/node)")
  cat >"$WORK/app/use.mjs" <<'JS'
import { createRequire } from "node:module";
import { init, statsd, tracer } from "@tuvo1106/ozy";
const require = createRequire(import.meta.url);
const meta = require("@tuvo1106/ozy/package.json");
if (meta.version !== process.argv[2]) throw new Error(meta.version);
if (Object.keys(meta.dependencies ?? {}).length) throw new Error("the SDK must have no dependencies");
if (typeof require("@tuvo1106/ozy").init !== "function") throw new Error("the CommonJS build is broken");
init({ service: "check" });
tracer.trace("check", {}, () => statsd.increment("check"));
JS
  echo 'import { init, tracer } from "@tuvo1106/ozy"; init({ service: "check" }); const n: number = tracer.trace("x", {}, () => 1); void n;' >"$WORK/app/use.mts"
  (cd "$WORK/app" && node use.mjs "$version") || fail "the package does not work once installed"
  (cd "$WORK/app" && npx --no-install tsc --noEmit --strict --module nodenext --moduleResolution nodenext --types node use.mts) || fail "the types do not work once installed"
  ok "installs into a clean app and works: ESM, CommonJS and types"
  (cd "$WORK" && npm publish --dry-run --access public "$tgz" >"$WORK/npm.log" 2>&1) || { cat "$WORK/npm.log" >&2; fail "npm would refuse it"; }
  ok "npm accepts it ($(grep -oE 'total files: *[0-9]+' "$WORK/npm.log" | grep -oE '[0-9]+') files)"
  echo "dry run: would publish $name $version to npm"
fi
