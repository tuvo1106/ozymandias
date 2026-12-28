# ozymandias — developer entry points. `make help` lists them.
#
# CI runs the same checks (.github/workflows/ci.yml) — lint through
# golangci-lint-action rather than `make lint`, and a web production build on
# top — so "green locally" and "green in CI" mean the same thing, bar that
# build.

SHELL := /bin/bash
.DEFAULT_GOAL := help

MODULE   := $(shell go list -m 2>/dev/null)
VERSION  ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS  := -s -w -X $(MODULE)/internal/buildinfo.Version=$(VERSION)
# The host tag for both services, from scripts/hostname.sh like dev.sh and
# smoke.sh. Not `?=`: the script already honours an exported OZY_HOSTNAME,
# and `?=` would pass an exported *empty* one through, which compose turns
# into ozymandias-host while smoke expects the machine's name. Recursive
# (`=`), so the script runs only for the targets that use it, not for
# `make help`. `make OZY_HOSTNAME=x up` still overrides it.
OZY_HOSTNAME = $(shell scripts/hostname.sh)
# The Docker socket's group inside the Docker VM, for the agent's group_add
# (ADR-0028); see the script. Recursive, and passed only to `up`, so no other
# target starts the probe container.
OZY_DOCKER_GID = $(shell scripts/docker-gid.sh)
COMPOSE  = OZY_VERSION=$(VERSION) OZY_HOSTNAME=$(OZY_HOSTNAME) docker compose -f deploy/docker-compose.yml \
  $(if $(wildcard deploy/docker-compose.override.yml),-f deploy/docker-compose.override.yml)
FUZZTIME ?= 30s
CI_FUZZTIME ?= 10s

# `make ci` on a laptop runs at background priority: on macOS, `taskpolicy -c
# background` keeps it (and every process it starts) on the efficiency cores.
# Every tool in the gate sizes itself to all the cores — `go test -p`, each
# race binary's GOMAXPROCS, the fuzz workers, vitest's pool — so at full
# priority a run pinned all ten and heated the machine for two and a half
# minutes; it used to do that on every push, until ADR-0024 took it off the
# pre-push hook. Measured: internal/tsdb/db, the slowest package, 32s at full
# priority and 75s in the background; the whole gate about 140s and 207s.
# Fuzzing is time-boxed and takes as long either way. CI_PRIORITY=full
# restores the fast, hot run — and is the first thing to try if a timing-
# sensitive test (an Eventually with a 2s deadline) fails only here: then the
# deadline, not the priority, is what to fix. Where taskpolicy
# does not exist (Linux, GitHub Actions — which runs the targets one by one
# anyway) this is a no-op.
CI_PRIORITY ?= background
ifeq ($(filter background full,$(CI_PRIORITY)),)
$(error CI_PRIORITY must be background or full, not "$(CI_PRIORITY)")
endif
# Recursive (=), so the taskpolicy probe runs only when the ci recipe uses it.
CI_NICE = $(if $(and $(filter background,$(CI_PRIORITY)),$(shell command -v taskpolicy 2>/dev/null)),taskpolicy -c background,)

.PHONY: help
help: ## List targets
	@grep -hE '^[a-zA-Z_-]+:.*## ' $(MAKEFILE_LIST) | awk -F':.*## ' '{ printf "  \033[36m%-14s\033[0m %s\n", $$1, $$2 }'

# --- build -------------------------------------------------------------------
.PHONY: build
build: ## Build ozyd + agent into ./bin (embeds whatever UI is in internal/api/ui/dist)
	go build -trimpath -ldflags '$(LDFLAGS)' -o bin/ ./cmd/...

.PHONY: web
web: ## Build the web UI into the Go embed dir
	cd web && npm ci && npm run build

# --- quality gates -----------------------------------------------------------
.PHONY: test
test: ## go test -race + coverage gates, and the slow-disk fault hook's own tests (build tag faultinject)
	scripts/check-coverage.sh
	go vet -tags faultinject ./internal/tsdb/wal
	go test -race -count=1 -tags faultinject ./internal/tsdb/wal

.PHONY: test-queued
test-queued: ## The server end-to-end suite again with intake in front of the queue (M7)
	OZY_TEST_PIPELINE=queued go test -race -count=1 ./internal/server

.PHONY: test-short
test-short: ## go test without race/coverage (fast inner loop)
	go test ./...

.PHONY: lint
lint: ## golangci-lint + no-app-coupling check
	@want=$$(cat .golangci-lint-version); got=v$$(golangci-lint version --short 2>/dev/null); \
		if [ "$$got" != "$$want" ]; then \
			echo "warning: linting with golangci-lint $$got; CI uses $$want (.golangci-lint-version)"; \
		fi
	golangci-lint run ./...
	golangci-lint run --build-tags faultinject ./internal/tsdb/wal/... # the slow-disk fault hook is compiled only with the tag
	scripts/check-no-app-coupling.sh

.PHONY: docs-check
docs-check: ## Documentation drift checks
	scripts/check-docs.sh

COMMENTS_BASE ?= $(shell git merge-base origin/main HEAD)
.PHONY: comments-check
comments-check: ## Comment rules on what differs from main (ADR-0068)
	scripts/check-comments-test.py
	scripts/check-comments.py $(COMMENTS_BASE)

.PHONY: fuzz
fuzz: ## Every fuzz target for FUZZTIME (default 30s); FUZZ_SHARD=1/2 runs half of them
	FUZZTIME=$(FUZZTIME) FUZZ_SHARD=$(FUZZ_SHARD) scripts/run-fuzz.sh

.PHONY: fuzz-long
fuzz-long: ## Every fuzz target for 10 minutes
	FUZZTIME=10m scripts/run-fuzz.sh

.PHONY: soak
soak: ## The storage tests at full scale (OZY_SOAK=1) — nightly, not the PR gate
	OZY_SOAK=1 go test -race -timeout 40m -run 'TestDB_' ./internal/tsdb/db/

.PHONY: web-check
web-check: ## Web typecheck + lint + tests with coverage
	cd web && npm run typecheck && npm run lint && npm run test:coverage

.PHONY: sdk-check
sdk-check: ## Both SDKs: install, typecheck, lint, tests with their 90% gates
	@want=$$(awk '$$1=="uv"{print $$2}' sdk/python/.tool-versions); got=$$(uv --version 2>/dev/null | awk '{print $$2}'); \
		if [ "$$got" != "$$want" ]; then \
			echo "warning: using uv $$got; CI uses $$want (sdk/python/.tool-versions)"; \
		fi
	cd sdk/node && npm ci --silent && npm run typecheck && npm run lint && npm run test:coverage
	cd sdk/python && uv sync --locked -q && uv run ruff check && uv run ruff format --check && uv run mypy && uv run pytest -q

.PHONY: ci
ci: ## The full gate by hand, at background priority (Actions runs it on every PR; CI_PRIORITY=full for speed)
	$(CI_NICE) $(MAKE) ci-gate

.PHONY: ci-gate
ci-gate: lint test test-queued docs-check comments-check web-check sdk-check
	$(MAKE) fuzz FUZZTIME=$(CI_FUZZTIME)

# --- run ---------------------------------------------------------------------
.PHONY: up
up: ## Build the image and start the compose stack (waits until healthy)
	docker network inspect ozymandias >/dev/null 2>&1 || docker network create ozymandias
	OZY_DOCKER_GID=$(OZY_DOCKER_GID) $(COMPOSE) up -d --build --wait

.PHONY: down
down: ## Stop the compose stack (data volume kept; `make down-v` wipes it)
	$(COMPOSE) down

.PHONY: down-v
down-v: ## Stop the compose stack and delete its data volume
	$(COMPOSE) down -v

.PHONY: dev
dev: build ## Run ozyd + agent natively and the Vite dev server
	scripts/dev.sh

.PHONY: chaos
chaos: build ## The chaos drills (scripts/chaos) at quick settings: a few kills, short outages
	scripts/chaos/all.sh

.PHONY: bench-intake
bench-intake: build ## L12: intake latency and throughput, pipeline.mode direct vs queued (scripts/bench/intake.sh)
	scripts/bench/intake.sh
	scripts/bench/group-commit.sh
	scripts/bench/wal-sync.sh

.PHONY: chaos-long
chaos-long: build ## The chaos drills at the acceptance settings of M7 §9 (50 kills, a 15 minute outage, 500k pkt/s): about 40 minutes
	scripts/chaos/all.sh long

.PHONY: e2e
e2e: build ## Browser e2e (Playwright) against a native ozyd + agent + Vite, seeded with synthetic data
	scripts/e2e.sh

.PHONY: smoke
smoke: ## End-to-end checks against the running compose stack
	scripts/smoke.sh

.PHONY: examples
examples: build ## Run every program in examples/ against a private stack and check its metrics, logs and traces arrive
	scripts/examples.sh

.PHONY: smoke-auth
smoke-auth: ## The smoke test with auth on, on a stack of its own (run `make down` first)
	OZY_VERSION=$(VERSION) scripts/smoke-auth.sh

.PHONY: sdk-release
sdk-release: ## Build SDK artifacts and copy them into app vendor dirs
	scripts/release-sdk.sh

.PHONY: clean
clean: ## Remove build output
	rm -rf bin coverage.out
