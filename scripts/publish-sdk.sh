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

# delivers <command...>: run a program that uses the installed SDK, and require its metric and
# its span to arrive at a listener. Without one the check would prove nothing: with no agent
# the SDK does nothing, and it never raises its own errors.
delivers() {
  rm -f "$WORK/ports"
  python3 -I - "$WORK/ports" <<'PY' &
import http.server, json, os, socket, sys, threading
got = {}
udp = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
udp.bind(("127.0.0.1", 0))
udp.settimeout(20)
class Traces(http.server.BaseHTTPRequestHandler):
    def do_POST(self):
        got["span"] = json.loads(self.rfile.read(int(self.headers["Content-Length"])))["traces"][0][0]["name"]
        self.send_response(200); self.end_headers(); self.wfile.write(b"{}")
    def log_message(self, *args): pass
web = http.server.HTTPServer(("127.0.0.1", 0), Traces)
web.timeout = 20
with open(sys.argv[1] + ".new", "w") as f: f.write(f"{udp.getsockname()[1]} {web.server_port}")
os.rename(sys.argv[1] + ".new", sys.argv[1])
t = threading.Thread(target=web.handle_request); t.start()
try:
    got["metric"] = udp.recv(4096).decode().split(":")[0]
except TimeoutError: pass
t.join()
if got != {"span": "check.span", "metric": "check.metric"}: sys.exit(f"arrived: {got}")
PY
  local listener=$! udp http
  until [[ -f $WORK/ports ]]; do sleep 0.1; done
  read -r udp http <"$WORK/ports" || true
  env -u OZY_TRACE_ENABLED -u OZY_TRACE_SAMPLE_RATE OZY_AGENT_HOST=127.0.0.1 OZY_STATSD_PORT="$udp" OZY_TRACE_PORT="$http" "$@" || { kill "$listener"; return 1; }
  wait "$listener"
}

if [[ $sdk == python ]]; then
  uv build --quiet --out-dir "$WORK/dist" sdk/python
  wheel=$WORK/dist/ozy-$version-py3-none-any.whl; sdist=$WORK/dist/ozy-$version.tar.gz
  [[ -f $wheel && -f $sdist ]] || fail "expected a wheel and an sdist, got: $(ls "$WORK/dist")"
  ok "built $(basename "$wheel") and $(basename "$sdist")"
  # PyPI refuses a license classifier beside a license expression (PEP 639); twine does not look.
  if grep -q '"License ::' sdk/python/pyproject.toml; then fail "pyproject.toml: drop the License classifier, \"license\" says it"; fi
  uvx --quiet twine==7.0.0 check --strict "$wheel" "$sdist" || fail "twine refuses it"
  ok "twine finds the metadata readable and the README renders"
  python=$(cat sdk/python/.python-version)
  cat >"$WORK/use.py" <<'PY'
import importlib.metadata as metadata, pathlib, sys
import ozy
from ozy.integrations.logging import JSONFormatter
assert metadata.version("ozy") == sys.argv[1], metadata.version("ozy")
assert ozy.__version__ == sys.argv[1], ozy.__version__
assert not metadata.requires("ozy"), "the SDK must have no dependencies"
assert (pathlib.Path(ozy.__file__).parent / "py.typed").exists(), "py.typed is missing"
ozy.init(service="check")
with ozy.tracer.trace("check.span"):
    ozy.statsd.increment("check.metric")
ozy.statsd.flush()
ozy.tracer.flush()
PY
  for artifact in "$wheel" "$sdist"; do
    # -I and a directory of its own, so that the checkout cannot be what is imported.
    (cd "$WORK" && delivers uv run --quiet --no-project --isolated --python "$python" --with "$artifact" python -I use.py "$version") ||
      fail "$(basename "$artifact") does not work once installed"
    ok "$(basename "$artifact") installs into a clean environment and delivers a metric and a span"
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
tracer.trace("check.span", {}, () => statsd.increment("check.metric"));
statsd.flush();
await tracer.flush();
JS
  echo 'import { init, tracer } from "@tuvo1106/ozy"; init({ service: "check" }); const n: number = tracer.trace("x", {}, () => 1); void n;' >"$WORK/app/use.mts"
  (cd "$WORK/app" && delivers node use.mjs "$version") || fail "the package does not work once installed"
  (cd "$WORK/app" && npx --no-install tsc --noEmit --strict --module nodenext --moduleResolution nodenext --types node use.mts) || fail "the types do not work once installed"
  ok "installs into a clean app and delivers a metric and a span; CommonJS and types work"
  (cd "$WORK" && npm publish --dry-run --access public "$tgz" >"$WORK/npm.log" 2>&1) || { cat "$WORK/npm.log" >&2; fail "npm would refuse it"; }
  ok "npm accepts it ($(grep -oE 'total files: *[0-9]+' "$WORK/npm.log" | grep -oE '[0-9]+') files)"
  echo "dry run: would publish $name $version to npm"
fi
