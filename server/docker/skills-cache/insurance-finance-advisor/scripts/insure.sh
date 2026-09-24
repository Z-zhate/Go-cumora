#!/usr/bin/env bash
# insure.sh <endpoint-path> — call the insurance_mock service.
#   bash insure.sh "/products?query=重疾&page_size=10"
#   bash insure.sh "/products/compare?ids=P-CI-001,P-ME-001"
#   bash insure.sh "/products/P-SL-001/illustration?age=38&annual_premium=50000&payment_years=10"
# Env: INSURANCE_MOCK_URL (default http://host.docker.internal:8892)
# Failure modes (distinct, do NOT conflate):
#   - network unreachable / connection refused → MOCK_SERVICE_UNREACHABLE (exit 2)
#   - HTTP 4xx/5xx → MOCK_HTTP_<code>: <server error body> (exit 3), so the
#     caller can tell "wrong params" apart from "service down" and self-correct.
set -u

BASE="${INSURANCE_MOCK_URL:-http://host.docker.internal:8892}"
path="${1:-}"
if [ -z "$path" ]; then
  echo "usage: insure.sh <endpoint-path>" >&2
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
