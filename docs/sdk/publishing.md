# Publishing the SDKs

**Nothing is published yet.** The SDKs are pre-1.0, and the first publish is the owner's decision
([ADR-0014](../adr/0014-sdk-distribution-after-going-public.md)). What exists is the whole pipeline except the upload.

| | Python | Node |
|---|---|---|
| Registry and name | PyPI, `ozy` | npm, `@tuvo1106/ozy` (`ozy` is taken) |
| Tag | `sdk-python-vX.Y.Z` | `sdk-node-vX.Y.Z` |

Each SDK has its own version, separate from the server's `vX.Y.Z` tags.

## The dry run

```sh
scripts/publish-sdk.sh python
scripts/publish-sdk.sh node
```

It builds what the registry would get, installs that into an empty environment with nothing else from this repo, checks that a metric and a span
reach a listener (Python: wheel and sdist; Node: ESM, plus CommonJS and types), and has the registry's own client check it (`twine check`, `npm publish --dry-run`). Neither client knows every rule of its registry, so try the first Python
upload on TestPyPI. The
[`sdk-publish`](../../.github/workflows/sdk-publish.yml) workflow runs it on pull requests that touch an SDK, and on a tag.

## A release, up to the upload

1. In one PR: set the version (`pyproject.toml` and `ozy.__version__`, or `package.json` and `SDK_VERSION`), and move the changelog's Unreleased
   entries under `## [X.Y.Z] - date`.
2. Merge, then tag that commit. The workflow refuses a tag that does not match the version and the changelog.

## Turning it on

This takes a new ADR, and then:

1. **Claim the names.** Set up [trusted publishing](https://docs.pypi.org/trusted-publishers/) for `sdk-publish.yml` at each registry, so that no
   token is stored here.
2. In the workflow, add a job that runs only on a tag, after the dry run, with `permissions: id-token: write` and an environment that needs
   your approval. It uploads the files the dry run checked: `uv publish`, `npm publish --access public`.
3. Update the install tables in [python.md](python.md#install) and [node.md](node.md#1-install). Apps that import from `"ozy"` can keep doing so with
   `"ozy": "npm:@tuvo1106/ozy@^X.Y.Z"` in `package.json`.

A published version can never be replaced, only withdrawn. That is why the checks run on the packed files and not on the source.
