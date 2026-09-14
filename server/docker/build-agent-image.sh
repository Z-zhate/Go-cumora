#!/bin/bash
# Build the cgpool-agent-computer image.
#
# ALWAYS rebuilds the JS agent bundle first: docker build only COPYs
# dist/agent/agent-computer.cjs, so skipping this step silently ships a
# stale bundle with old protocol code (seen 2026-09-14: a CUMORA_-era
# bundle inside a cgpool-tagged image → pod CrashLoop on env names).
#
# Usage: bash server/docker/build-agent-image.sh [tag]
set -euo pipefail
cd "$(dirname "$0")/../.." # repo root
node server/src/scripts/build-agent-bundle.mjs
TAG="${1:-quay.io/yetoneful/cgpool-agent-computer:dev}"
docker build -f server/docker/agent-computer.Dockerfile -t "$TAG" .
echo "built $TAG (bundle + image)"
