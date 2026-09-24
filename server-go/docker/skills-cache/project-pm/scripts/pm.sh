#!/usr/bin/env bash
# pm.sh <endpoint-path> — call the project_mock service.
#   bash pm.sh "/projects"
#   bash pm.sh "/projects/XM20260114/assessment"
#   bash pm.sh "/linguists?pair=zh-en&domain=%E4%B8%93%E5%88%A9&words=30000"
# Env: PROJECT_MOCK_URL (default http://host.docker.internal:8896)
# Failure: prints MOCK_SERVICE_UNREACHABLE to stdout and exits 2.
set -u

BASE="${PROJECT_MOCK_URL:-http://host.docker.internal:8896}"
path="${1:-}"
if [ -z "$path" ]; then
  echo "usage: pm.sh <endpoint-path>" >&2
  exit 1
fi

resp="$(curl -sf "${BASE}${path}")"
if [ $? -ne 0 ]; then
  echo "MOCK_SERVICE_UNREACHABLE"
  exit 2
fi
printf '%s' "$resp"
