#!/usr/bin/env bash
# pr.sh <METHOD> <path> [json-body] — call the 舆情系统 (public-opinion service).
#
#   bash scripts/pr.sh GET  "/api/opinions?company_related=true&page_size=20"
#   bash scripts/pr.sh POST "/api/keywords" '{"word":"数据出境","level":"critical","platforms":["weibo"]}'
#   bash scripts/pr.sh DELETE "/api/keywords/%E7%AB%9E%E5%93%81"
#
# Handles the whole auth lifecycle so callers never think about tokens:
#   - reuses the saved session token,
#   - logs in on first use (no token file yet),
#   - on HTTP 401 logs in again and replays the request ONCE (stale/expired token),
#   - never retries more than once, so a wrong password fails fast instead of looping.
#
# Env: PR_MOCK_URL       default http://host.docker.internal:8897
#      PR_MOCK_USER      default zy
#      PR_MOCK_PASSWORD  default prdemo123
#      PR_TOKEN_FILE     default $HOME/.cgpool-pr/token.json
# Exit: 0  success (response body verbatim on stdout)
#       1  usage error
#       2  MOCK_SERVICE_UNREACHABLE       cannot connect (network / connection refused)
#       3  MOCK_HTTP_<code>: <body>       business error (4xx/5xx, including after re-login)
#       4  AUTH_FAILED:<body>             login itself failed (bad password / unknown account)
# PR_LIB=1 sources only the functions (used by login.sh); no request is made.
set -u

BASE="${PR_MOCK_URL:-http://host.docker.internal:8897}"
USER="${PR_MOCK_USER:-zy}"
PASS="${PR_MOCK_PASSWORD:-prdemo123}"
TOKEN_FILE="${PR_TOKEN_FILE:-$HOME/.cgpool-pr/token.json}"

# token_of — current saved token, or empty string if there is none.
token_of() {
  [ -f "$TOKEN_FILE" ] || return 0
  jq -r '.token // empty' "$TOKEN_FILE" 2>/dev/null || true
}

# login — POST /api/login, save {token,expires_at,username} to TOKEN_FILE.
# Exits 2 (unreachable) or 4 (bad credentials) on failure; never returns quietly
# with an unusable token.
login() {
  local tmp code rc dir
  tmp="$(mktemp)"
  code="$(curl -s -o "$tmp" -w '%{http_code}' --connect-timeout 5 -m 15 \
      -X POST "${BASE}/api/login" -H 'Content-Type: application/json' \
      -d "{\"username\":\"${USER}\",\"password\":\"${PASS}\"}")"
  rc=$?
  if [ "$rc" -ne 0 ]; then
    rm -f "$tmp"
    echo "MOCK_SERVICE_UNREACHABLE"
    exit 2
  fi
  if [ "$code" != "200" ]; then
    echo "AUTH_FAILED:$(cat "$tmp")"
    rm -f "$tmp"
    exit 4
  fi
  dir="$(dirname "$TOKEN_FILE")"
  mkdir -p "$dir"
  chmod 700 "$dir" 2>/dev/null || true
  jq -c '.data | {token, expires_at, username: (.user.username // "")}' "$tmp" > "$TOKEN_FILE"
  chmod 600 "$TOKEN_FILE" 2>/dev/null || true
  rm -f "$tmp"
}

# request <token> — sets RESP_CODE / RESP_BODY. Exits 2 when the service is down.
request() {
  local tok="$1" tmp code rc
  tmp="$(mktemp)"
  local args=(-sS -o "$tmp" -w '%{http_code}' --connect-timeout 5 -m 30 -X "$METHOD" "${BASE}${PATH_ARG}")
  if [ -n "$tok" ]; then
    args+=(-H "Authorization: Bearer ${tok}")
  fi
  if [ -n "$BODY" ]; then
    args+=(-H 'Content-Type: application/json' -d "$BODY")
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
  local METHOD="$1" PATH_ARG="$2" BODY="${3:-}" tok
  local RESP_CODE="" RESP_BODY=""

  tok="$(token_of)"
  if [ -z "$tok" ]; then
    login
    tok="$(token_of)"
  fi
  request "$tok"

  # Stale/expired session → log in again and replay exactly once.
  if [ "$RESP_CODE" = "401" ]; then
    login
    tok="$(token_of)"
    request "$tok"
  fi

  case "$RESP_CODE" in
    200|201) printf '%s' "$RESP_BODY"; exit 0 ;;
    *) echo "MOCK_HTTP_${RESP_CODE}: ${RESP_BODY}"; exit 3 ;;
  esac
}

if [ "${PR_LIB:-0}" != "1" ]; then
  METHOD="${1:-}"
  PATH_ARG="${2:-}"
  BODY="${3:-}"
  if [ -z "$METHOD" ] || [ -z "$PATH_ARG" ]; then
    echo "usage: pr.sh <METHOD> <path> [json-body]" >&2
    exit 1
  fi
  run "$METHOD" "$PATH_ARG" "$BODY"
fi
