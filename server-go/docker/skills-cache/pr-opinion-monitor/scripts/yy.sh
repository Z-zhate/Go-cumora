#!/usr/bin/env bash
# yy.sh <METHOD> <path> [json-body] — call the 舆情系统 mirror (pr_mock) for the
# real 元舆 platform API.
#
#   bash scripts/yy.sh GET  "/monitoring/data?task_id=16&keyword=%E4%B8%80%E5%8F%B2%E9%A6%86"
#   bash scripts/yy.sh POST "/alerts/347/acknowledge"
#   bash scripts/yy.sh POST "/vector/hybrid-search" '{"query":"一史馆 排队","task_id":16,"top_k":20}'
#
# No local auth: the mirror holds the platform key server-side. A caller token is
# forwarded only when the mirror was started in relay mode.
#
# Retry policy mirrors the service's: a GET that comes back 429 is replayed ONCE
# after a short backoff. Writes are NEVER replayed — start/建任务/出报告 all spend
# order quota and a double-send is a real loss.
#
# Env: YUANYU_URL     default http://host.docker.internal:8897
#      YUANYU_API_KEY optional; forwarded as a bearer token when set
# Exit: 0  success (upstream body verbatim on stdout)
#       1  usage error
#       2  MOCK_SERVICE_UNREACHABLE       cannot connect (network / connection refused)
#       3  MOCK_HTTP_<code>: <body>       business error (4xx/5xx from upstream)
#       4  AUTH_FAILED:<body>             mirror refused: upstream api key not configured
set -u

BASE="${YUANYU_URL:-http://host.docker.internal:8897}"
KEY="${YUANYU_API_KEY:-}"

# request <method> <path> <body> — sets RESP_CODE / RESP_BODY.
# Exit 2 when the mirror is unreachable (curl could not complete the call).
request() {
  local method="$1" path="$2" body="$3" tmp code rc
  tmp="$(mktemp)"
  local args=(-sS -o "$tmp" -w '%{http_code}' --connect-timeout 5 -m 60 -X "$method" "${BASE}${path}")
  if [ -n "$KEY" ]; then
    args+=(-H "Authorization: Bearer ${KEY}")
  fi
  if [ -n "$body" ]; then
    args+=(-H 'Content-Type: application/json' -d "$body")
  fi
  code="$(curl "${args[@]}")"
  rc=$?
  if [ "$rc" -ne 0 ]; then
    rm -f "$tmp"
    echo "MOCK_SERVICE_UNREACHABLE"
    exit 2
  fi
  RESP_CODE="$code"
  RESP_BODY="$(cat "$tmp")"
  rm -f "$tmp"
}

run() {
  local method="$1" path="$2" body="${3:-}"
  local RESP_CODE="" RESP_BODY=""

  request "$method" "$path" "$body"

  # One backoff-and-replay for reads only. 429 means the mirror's own upstream
  # pacing hit the platform limit (120/min).
  if [ "$RESP_CODE" = "429" ] && [ "$method" = "GET" ]; then
    sleep 1
    request "$method" "$path" "$body"
  fi

  case "$RESP_CODE" in
    200|201|202|204) printf '%s' "$RESP_BODY"; exit 0 ;;
    401) echo "AUTH_FAILED:${RESP_BODY}"; exit 4 ;;
    *) echo "MOCK_HTTP_${RESP_CODE}: ${RESP_BODY}"; exit 3 ;;
  esac
}

METHOD="${1:-}"
PATH_ARG="${2:-}"
BODY="${3:-}"
if [ -z "$METHOD" ] || [ -z "$PATH_ARG" ]; then
  echo "usage: yy.sh <METHOD> <path> [json-body]" >&2
  exit 1
fi
run "$METHOD" "$PATH_ARG" "$BODY"
