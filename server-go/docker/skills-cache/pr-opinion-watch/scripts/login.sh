#!/usr/bin/env bash
# login.sh — authenticate against the 舆情系统 and save the session token.
#
# Useful for an explicit login step and for troubleshooting: it performs the
# login only (no business request) and reports where the token was written.
# Normal request flow does not need it — pr.sh logs in by itself when needed.
#
# Env: PR_MOCK_URL, PR_MOCK_USER, PR_MOCK_PASSWORD, PR_TOKEN_FILE
# Exit: 0 ok / 2 MOCK_SERVICE_UNREACHABLE / 4 AUTH_FAILED:<body>
set -euo pipefail

here="$(cd "$(dirname "$0")" && pwd)"
PR_LIB=1
export PR_LIB
# shellcheck source=./pr.sh
. "$here/pr.sh"

login
printf 'token saved: %s\n' "$TOKEN_FILE"
printf 'expires_at:  %s\n' "$(jq -r '.expires_at // "?"' "$TOKEN_FILE")"
printf 'username:    %s\n' "$(jq -r '.username // "?"' "$TOKEN_FILE")"
