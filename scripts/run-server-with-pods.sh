#!/bin/bash
# Local dev launcher for the Go server WITH agent pods enabled.
#
# Mirrors the VS Code "Go: server (local :8787 + pods)" launch profile: the
# model keys and k8s knobs come from .vscode/launch.json, so this script
# extracts them at run time rather than duplicating secrets in a second place.
#
# Two name mappings are required: launch.json still uses the CUMORA-era
# PERSONAL_ENTERPRISE_ASSISTANT_* keys, while the Go server reads
# CGPOOL_AGENT_*.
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

# CUMORA-era names → the CGPOOL_* names the Go server actually reads.
export CGPOOL_AGENT_NAMESPACE="${PERSONAL_ENTERPRISE_ASSISTANT_AGENT_NAMESPACE:-default}"
export CGPOOL_AGENT_COMPUTER_IMAGE="${CGPOOL_AGENT_COMPUTER_IMAGE:-${PERSONAL_ENTERPRISE_ASSISTANT_AGENT_COMPUTER_IMAGE:-quay.io/yetoneful/cgpool-agent-computer:dev}}"
export CGPOOL_KUBECTL_CONTEXT="${CGPOOL_KUBECTL_CONTEXT:-orbstack}"

exec /tmp/cgpool-server -addr :8787
