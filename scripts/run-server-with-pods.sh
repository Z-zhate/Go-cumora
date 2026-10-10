#!/bin/bash
# Local dev launcher for the Go server WITH agent pods enabled.
#
# Mirrors the VS Code "Go: server (local :8787 + pods)" launch profile: the
# model keys and k8s knobs come from .vscode/launch.json, so this script
# extracts them at run time rather than duplicating secrets in a second place.
#
# The profile already uses the CGPOOL_AGENT_* names the Go server reads, so no
# renaming happens here — the only additions are defaults for the two knobs the
# profile leaves implicit.
set -euo pipefail
cd "$(dirname "$0")/.."

ENV_SRC="$(mktemp)"
trap 'rm -f "$ENV_SRC"' EXIT
node -e '
const cfg = require("./.vscode/launch.json")
const c = cfg.configurations.find(x => x.name.startsWith("Go: server (local :8787 + pods)"))
if (!c) { console.error("launch profile not found"); process.exit(1) }
for (const [k, v] of Object.entries(c.env)) console.log(`${k}=${JSON.stringify(v)}`)
' > "$ENV_SRC"

set -a
# shellcheck disable=SC1090
. "$ENV_SRC"
set +a

# Defaults for knobs the launch profile does not spell out.
export CGPOOL_AGENT_NAMESPACE="${CGPOOL_AGENT_NAMESPACE:-default}"
export CGPOOL_AGENT_COMPUTER_IMAGE="${CGPOOL_AGENT_COMPUTER_IMAGE:-quay.io/yetoneful/cgpool-agent-computer:dev}"
export CGPOOL_KUBECTL_CONTEXT="${CGPOOL_KUBECTL_CONTEXT:-orbstack}"

exec /tmp/cgpool-server -addr :8787
