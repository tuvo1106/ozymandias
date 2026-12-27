#!/usr/bin/env bash
# Recreates ../golden from the current OpenTelemetry SDKs. See README.md.
set -euo pipefail
cd "$(dirname "$0")"
out=$(cd .. && pwd)/golden
net=ozy-otlp-capture
cleanup() { docker rm -f "$net" >/dev/null 2>&1 || true; docker network rm "$net" >/dev/null 2>&1 || true; }
trap cleanup EXIT
cleanup
rm -rf "$out" && mkdir -p "$out"
docker network create "$net" >/dev/null
docker run -d --name "$net" --network "$net" --network-alias capture -v "$PWD:/src:ro" -v "$out:/out" python:3.12-slim python /src/server.py >/dev/null

docker run --rm --network "$net" -v "$PWD:/src:ro" -v "$out:/out" python:3.12-slim sh -c \
  'pip install -q --root-user-action=ignore opentelemetry-sdk==1.38.0 opentelemetry-exporter-otlp-proto-http==1.38.0 && python /src/app.py && python /src/metrics.py' & py=$!
docker run --rm --network "$net" -v "$PWD:/src:ro" node:22-slim sh -c \
  'mkdir /app && cd /app && cp /src/*.mjs . && npm install --silent --no-fund --no-audit @opentelemetry/api@1.9.0 @opentelemetry/api-logs@0.208.0 @opentelemetry/resources@2.2.0 @opentelemetry/sdk-logs@0.208.0 @opentelemetry/sdk-trace-node@2.2.0 @opentelemetry/exporter-logs-otlp-http@0.208.0 @opentelemetry/exporter-trace-otlp-http@0.208.0 @opentelemetry/sdk-metrics@2.2.0 @opentelemetry/exporter-metrics-otlp-http@0.208.0 && node app.mjs && node metrics.mjs' & js=$!
docker run --rm --network "$net" -v "$PWD:/src:ro" ruby:3.4.10-slim sh -c \
  'apt-get -qq update >/dev/null && apt-get -qq install -y build-essential >/dev/null 2>&1; gem install --silent --no-document opentelemetry-sdk:1.14.0 opentelemetry-exporter-otlp:0.37.1 && ruby /src/app.rb' & rb=$!
failed=0
for p in $py $js $rb; do wait "$p" || failed=1; done
ls -l "$out"
exit $failed
