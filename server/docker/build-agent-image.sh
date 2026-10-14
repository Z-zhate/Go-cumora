#!/bin/bash
# Build the cgpool-agent-computer image.
#
# ALWAYS rebuilds the JS agent bundle first: docker build only COPYs
# dist/agent/agent-computer.cjs, so skipping this step silently ships a
# stale bundle with old protocol code (seen 2026-09-14: a CUMORA_-era
# bundle inside a cgpool-tagged image → pod CrashLoop on env names).
#
# Network: this build pulls npm tarballs and three github.com release assets,
# which stall for tens of minutes on a slow link. Two build args fix that and
# are overridable from the environment:
#
#   NPM_REGISTRY  npm registry. Default npmmirror (CN mirror).
#   GITHUB_PROXY  curl proxy for github.com downloads. Default: the host's
#                 local proxy via host.docker.internal:7890 (OrbStack/Docker
#                 Desktop both resolve that name). Export GITHUB_PROXY= to
#                 build direct.
#
# Usage: bash server/docker/build-agent-image.sh [tag]
#   GITHUB_PROXY=http://host.docker.internal:7890 bash server/docker/build-agent-image.sh
set -euo pipefail
cd "$(dirname "$0")/../.." # repo root
node server/src/scripts/build-agent-bundle.mjs
TAG="${1:-quay.io/yetoneful/cgpool-agent-computer:dev}"
NPM_REGISTRY="${NPM_REGISTRY:-https://registry.npmmirror.com}"
GITHUB_PROXY="${GITHUB_PROXY-http://host.docker.internal:7890}"
docker build -f server/docker/agent-computer.Dockerfile -t "$TAG" \
  --build-arg "NPM_REGISTRY=${NPM_REGISTRY}" \
  --build-arg "GITHUB_PROXY=${GITHUB_PROXY}" \
  .
echo "built $TAG (bundle + image; npm=${NPM_REGISTRY} github_proxy=${GITHUB_PROXY:-direct})"
