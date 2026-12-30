#!/usr/bin/env bash
# Prints the Docker socket's group as the Docker VM sees it, for the agent's group_add (ADR-0028),
# read from a throwaway container because the VM's /var/run is not the Mac's.
#
# The container has a fixed name, which deploy/agent.yaml rewrites, since each random one would be a
# new series. A name clash with another `make up` is retried. Any other failure says why on stderr,
# and compose falls back to group 0, which is wrong under Colima.
set -u
err=$(mktemp)
trap 'rm -f "$err"' EXIT
for _ in 1 2 3 4 5; do
  if gid=$(docker run --rm --name ozymandias-gid-probe -v /var/run/docker.sock:/s busybox stat -c %g /s 2>"$err") && [[ -n $gid ]]; then
    echo "$gid"
    exit 0
  fi
  grep -q 'already in use' "$err" || break
  sleep 1
done
echo "warning: could not read the Docker socket's group; the agent gets group 0 and may be refused the socket (ADR-0028): $(tail -1 "$err")" >&2
