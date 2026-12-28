# Security policy

ozymandias is a learning project. It is not hardened, its authentication is off
by default, and it should not be exposed to a network you do not control. With
that said, a security bug here is still a bug worth knowing about.

## Reporting

Please report privately rather than in a public issue: use
[GitHub's private vulnerability reporting](https://github.com/tuvo1106/ozymandias/security/advisories/new)
on this repository. Expect a first response within a week. There is no bounty.

Include what you did, what happened, and the commit you were on. A failing test
is the most useful possible report.

## Scope

In scope: `ozyd`, the agent, the SDKs under `sdk/`, and the wire protocol in
`pkg/wire` — in particular anything that lets untrusted input crash a process,
escape its data directory, or corrupt a block or the WAL. With `auth.enabled`,
anything that gets past the API keys, the admin login or a key's limits is in
scope too.

Out of scope, because they are known and documented rather than accidental:

- **Authentication is off by default.** Until `auth.enabled` is set, ozyd's HTTP
  API is open to anyone who can reach the port
  ([how to turn it on](docs/operations.md#securing-ozyd)).
- **No TLS**, and no authentication on the agent: its StatsD, trace and
  OpenTelemetry (`:4318`) listeners accept anyone who can reach them.
- **No multi-tenancy.** Anyone who may read can read every series.
- **Resource exhaustion by design.** Series and cardinality limits are
  configurable and default to generous; a determined writer can fill the disk.
- Anything in `docs/plan/` that is not implemented yet.

## Supported versions

Only `main` and the latest release. Fixes go to `main` and into the next release; older ones are not patched.
