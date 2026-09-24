#!/usr/bin/env bash
# fetch.sh <endpoint-path> — call the customer_mock service.
#   bash fetch.sh "/customers/KH2025031"
#   bash fetch.sh "/lookup?contact=6021"
#   bash fetch.sh "/customers/KH2025031/health"
# Env: CUSTOMER_MOCK_URL (default http://host.docker.internal:8894)
# Failure: prints MOCK_SERVICE_UNREACHABLE to stdout and exits 2.
set -u

BASE="${CUSTOMER_MOCK_URL:-http://host.docker.internal:8894}"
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
