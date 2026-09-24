#!/usr/bin/env bash
# fetch.sh <endpoint-path> — call the finance_mock service.
#   bash fetch.sh "/households/H-001"
#   bash fetch.sh "/lookup?id_card=110101198801011234"
#   bash fetch.sh "/lookup?name=赵和平"
# Env: FINANCE_MOCK_URL (default http://host.docker.internal:8891)
# Failure modes (distinct, do NOT conflate):
#   - network unreachable / connection refused → MOCK_SERVICE_UNREACHABLE (exit 2)
#   - HTTP 4xx/5xx → MOCK_HTTP_<code>: <server error body> (exit 3), so the
#     caller can tell "wrong params" apart from "service down" and self-correct
#     (e.g. retry /lookup with ?name= instead of assuming the service is dead).
set -u

BASE="${FINANCE_MOCK_URL:-http://host.docker.internal:8891}"
path="${1:-}"
if [ -z "$path" ]; then
  echo "usage: fetch.sh <endpoint-path>" >&2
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
