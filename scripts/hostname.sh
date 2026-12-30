#!/usr/bin/env bash
# Prints the host tag for this machine: OZY_HOSTNAME, else OZY_AGENT_HOSTNAME, else a name that does
# not change with the network. The Makefile, dev.sh and smoke.sh all use it.
#
# Not `hostname -s`: on macOS that can come from DHCP and change between networks, and each change
# starts a new copy of every series. LocalHostName stays put.
set -euo pipefail
if [[ -n ${OZY_HOSTNAME:-} ]]; then
  echo "$OZY_HOSTNAME"
elif [[ -n ${OZY_AGENT_HOSTNAME:-} ]]; then
  echo "$OZY_AGENT_HOSTNAME"
elif [[ $(uname) == Darwin ]] && name=$(scutil --get LocalHostName 2>/dev/null) && [[ -n $name ]]; then
  echo "$name"
else
  hostname -s
fi
