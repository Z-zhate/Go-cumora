#!/usr/bin/env bash
# fetch.sh <endpoint-path> — call the finance_mock service.
#   bash fetch.sh "/households/H-001"
#   bash fetch.sh "/lookup?id_card=110101198801011234"
# Env: FINANCE_MOCK_URL (default http://host.docker.internal:8891)
# Failure: prints MOCK_SERVICE_UNREACHABLE to stdout and exits 2.
set -u

BASE="${FINANCE_MOCK_URL:-http://host.docker.internal:8891}"
path="${1:-}"
if [ -z "$path" ]; then
  echo "usage: fetch.sh <endpoint-path>" >&2
  exit 1
fi

resp="$(curl -sf "${BASE}${path}")"
if [ $? -ne 0 ]; then
  echo "MOCK_SERVICE_UNREACHABLE"
  exit 2
fi
printf '%s' "$resp"
