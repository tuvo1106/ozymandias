# ADR-0068: Comments say why, briefly, and a check enforces it

- **Status:** Accepted
- **Date:** 2026-12-26

## Context

The owner's project template adopted a policy of minimal comments (its ADR-0002): much of the code is written by AI agents, comments drift from the code, and an agent can write a comment that justifies a
workaround instead of fixing it. The template allows a non-obvious *why*, public API docs and license headers, and prefers an enforced rule to a written one.

This repository is there to teach, and asked for more: every package and exported name documented, "code teaches the why". Its non-test Go has about 14,500 comment lines, of which 6,800 are package and
exported docs and 2,000 are inside functions. There are no unlinked TODOs or hacks. The faults it does have are comments that tell the code's history ("this used to…", "a review found…") and essays of up to
18 lines in the middle of a function.

## Decision

Take the template's policy inside functions, and keep the documentation standard for packages and exported names.

- Inside a function the default is no comment. A short *why* for a non-obvious constraint is allowed, up to five lines. Longer reasoning goes in the doc comment or an ADR.
- A comment describes the present. History goes in the commit message, the milestone notes or an ADR.
- A workaround is fixed, or has an issue and a link to it.
- `scripts/check-comments.py` checks those three, in pre-commit and in CI, on **the comment blocks a change touches**. Narration cannot be recognised reliably, so it is left to review.

## Alternatives considered

| Option | Why not |
|---|---|
| The template's policy as it is | It would drop docs on unexported names and shorten package docs, which are what a reader comes here to learn from. |
| Keep the old standard | It had no limit and nothing enforced, and the history comments and essays are the result. |
| Check every file | About 140 blocks fail today. Fixing them all in one change risks losing reasoning about locks and crash safety that was expensive to find. |
| Check only added lines, not the whole block | A comment could grow past the limit one line at a time. |
| `go/analysis`, an ESLint rule and a Python one | Exact, but three checks to keep the same. One small scanner covers them all. Against Go's parser, the TypeScript compiler and Python's `ast` it finds every comment in this repository and places all but 2 of about 23,700 the same way. |

## Consequences

- Editing an old long comment means shortening it or moving it, in that change.
- The history wording is a list of phrases. It misses some and can catch an innocent sentence; rewording is always possible, so there is no way to switch it off for a line.
- Shell and YAML comments have no length limit: the config files are references, and scripts have no other place for docs.
