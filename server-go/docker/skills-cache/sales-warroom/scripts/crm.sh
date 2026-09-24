#!/usr/bin/env bash
# crm.sh <endpoint-path> — call the crm_mock service.
#   bash crm.sh "/interactions?household_id=KH2025031"
#   bash crm.sh "/interactions?household_id=KH2025031&q=%E7%BB%AD%E7%BA%A6"
#   bash crm.sh "/customers/KH2025031/timeline"
# Note: in the NewTranx dataset household_id ≡ customer_id (KH2025xxx);
# start crm_mock with: go run . -fixtures ./fixtures-newtranx
# Env: CRM_MOCK_URL (default http://host.docker.internal:8893)
# Failure: prints MOCK_SERVICE_UNREACHABLE to stdout and exits 2.
set -u

BASE="${CRM_MOCK_URL:-http://host.docker.internal:8893}"
path="${1:-}"
if [ -z "$path" ]; then
  echo "usage: crm.sh <endpoint-path>" >&2
  exit 1
fi

resp="$(curl -sf "${BASE}${path}")"
if [ $? -ne 0 ]; then
  echo "MOCK_SERVICE_UNREACHABLE"
  exit 2
fi
printf '%s' "$resp"
