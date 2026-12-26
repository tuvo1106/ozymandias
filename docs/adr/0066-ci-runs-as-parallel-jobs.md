# ADR-0066: CI runs as parallel jobs behind one required check

- **Status:** Accepted
- **Date:** 2026-12-25

## Context

The workflow was one job, by choice: ADR-0013 noted that jobs are billed rounded up to the minute, and
`ci.yml` kept that habit after the repo went public and the minutes became free. The gate has since grown from
about 5 minutes to 16 (mean of six green runs, December 2026): fuzzing 6.4 (27 targets now), Go tests 3.5, chaos drills
1.8, the SDKs 1.4, web 1.0, the rest 1.5. None of these needs another's result, and every review round waits for all of them.

## Decision

Five jobs run side by side: `test`, `checks` (lint, docs, queued-mode server tests), `fuzz` (split over two machines),
`sdks-and-web` and `drills`. A last job, **`ci`, stays the only required check**, so the ruleset on `main` is unchanged. It runs whatever
happened (`always()`) and passes only if every other job ended in `success`.

Two ways this could stop checking something without a sign are closed:

- A job left out of `ci`'s `needs` would run and block nothing. `make docs-check` fails on one.
- `run-fuzz.sh` deals the targets it finds out by `FUZZ_SHARD=k/n`, so no list has to be kept, and a new target is always in exactly one
  shard. A shard that is malformed or finds no target fails.

## Alternatives considered

| Option | Why not |
|---|---|
| Keep one job | Its reason was billing, and the minutes are free. |
| Fuzz for 5 s a target | Saves 2 minutes by testing less. Running side by side saves more and drops nothing. |
| Require each job in the ruleset | The list would live in GitHub's settings, away from the workflow, and renaming a job would block every pull request. |
| Run only the jobs whose files changed | A skipped job is a check that did not run, and which files matter to which job is one more thing to get wrong. |

## Consequences

The gate takes about 4.5 minutes instead of 16 (one run, 269 s; the longest jobs were fuzzing at 240 s and `test` at 215 s). In that run
`drills` was broken on purpose: every other job passed and `ci` failed. Each job repeats the checkout and the Go setup, so it uses somewhat more machine time in total. If
the repo ever goes private again the minutes count, and this is the decision to revisit. The next saving is a third fuzz shard together with
`make test`'s slowest packages (`logstore`, `monitor`, `tsdb/db`): one without the other gains little.
