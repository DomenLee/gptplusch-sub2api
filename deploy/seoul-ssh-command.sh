#!/bin/bash
# Forced command for the dedicated Seoul key; never evaluate client input.
set -euo pipefail
if [[ ! ${SSH_ORIGINAL_COMMAND:-} =~ ^deploy\ ([0-9a-f]{40})\ sha256:([0-9a-f]{64})$ ]]; then
  echo 'Expected deploy <main SHA> sha256:<image digest>' >&2
  exit 64
fi
unit="sub2api-seoul-release@${BASH_REMATCH[1]}-${BASH_REMATCH[2]}.service"
exec /usr/bin/sudo -n /usr/bin/systemctl start "$unit"
