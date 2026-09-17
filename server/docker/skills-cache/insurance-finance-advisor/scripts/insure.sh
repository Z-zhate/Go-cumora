#!/usr/bin/env bash
# insure.sh <endpoint-path> — call the insurance_mock service.
#   bash insure.sh "/products?query=重疾&page_size=10"
#   bash insure.sh "/products/compare?ids=P-CI-001,P-ME-001"
#   bash insure.sh "/products/P-SL-001/illustration?age=38&annual_premium=50000&payment_years=10"
# Env: INSURANCE_MOCK_URL (default http://host.docker.internal:8892)
# Failure: prints MOCK_SERVICE_UNREACHABLE to stdout and exits 2.
set -u

BASE="${INSURANCE_MOCK_URL:-http://host.docker.internal:8892}"
path="${1:-}"
if [ -z "$path" ]; then
  echo "usage: insure.sh <endpoint-path>" >&2
  exit 1
fi

resp="$(curl -sf "${BASE}${path}")"
if [ $? -ne 0 ]; then
  echo "MOCK_SERVICE_UNREACHABLE"
  exit 2
fi
printf '%s' "$resp"
