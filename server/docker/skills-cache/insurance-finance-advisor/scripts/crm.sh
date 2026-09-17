#!/usr/bin/env bash
# crm.sh <endpoint-path> — call the crm_mock service.
#   bash crm.sh "/interactions?id_card=110101198801011234"
#   bash crm.sh "/interactions?household_id=H-001&q=意外险"
#   bash crm.sh "/customers/H-001/timeline"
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
