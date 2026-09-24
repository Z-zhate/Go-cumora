#!/usr/bin/env bash
# crm.sh <endpoint-path> — call the crm_mock service.
#   bash crm.sh "/interactions?id_card=110101198801011234"
#   bash crm.sh "/interactions?member=赵和平"
#   bash crm.sh "/interactions?household_id=H-001&q=意外险"
#   bash crm.sh "/customers/H-001/timeline"
# Env: CRM_MOCK_URL (default http://host.docker.internal:8893)
# Failure modes (distinct, do NOT conflate):
#   - network unreachable / connection refused → MOCK_SERVICE_UNREACHABLE (exit 2)
#   - HTTP 4xx/5xx → MOCK_HTTP_<code>: <server error body> (exit 3), so the
#     caller can tell "wrong params" apart from "service down" and self-correct.
set -u

BASE="${CRM_MOCK_URL:-http://host.docker.internal:8893}"
path="${1:-}"
if [ -z "$path" ]; then
  echo "usage: crm.sh <endpoint-path>" >&2
  exit 1
fi

tmp="$(mktemp)"
code="$(curl -s -o "$tmp" -w '%{http_code}' --connect-timeout 5 -m 15 "${BASE}${path}")"
curl_exit=$?
if [ $curl_exit -ne 0 ]; then
  rm -f "$tmp"
  echo "MOCK_SERVICE_UNREACHABLE"
  exit 2
fi
if [ "$code" != "200" ]; then
  err="$(head -c 500 "$tmp")"
  rm -f "$tmp"
  echo "MOCK_HTTP_${code}: ${err}"
  exit 3
fi
cat "$tmp"
rm -f "$tmp"
