#!/usr/bin/env bash
# patrol.sh — 任务巡查（纯只读，零额度成本）。
#
# 判据只有一条：任务对象里的 auto_tracking。
#   auto_tracking=true   平台按调度自己跑（正常）
#   auto_tracking=false  已停止自动追踪（这就是"任务停了"的唯一判据）
#
# 输出（只输出有问题的任务；全部正常时无输出、exit 0）：
#   STOPPED<TAB><id><TAB><name>                          任务停止自动追踪
#   STOPPED<TAB><id><TAB>platform=<p> login_status=<ls>  该任务平台登录态异常
#
# 登录态异常 = blocked / error / cookie_expired —— 那是平台侧要人去补 Cookie
# （或平台风控），不是任务设置问题，所以要单独报出来。
# success / anonymous 正常（anonymous 是权威媒体源的免登录通道）。
#
# Env: YUANYU_URL (default http://host.docker.internal:8897), YUANYU_API_KEY (optional)
# Exit: 0 正常（含"无异常"）；2 舆情系统不可达；3 上游返回业务错误
set -uo pipefail

BASE="${YUANYU_URL:-http://host.docker.internal:8897}"
KEY="${YUANYU_API_KEY:-}"

fetch() {
  local path="$1" tmp code rc
  tmp="$(mktemp)"
  local args=(-sS -o "$tmp" -w '%{http_code}' --connect-timeout 5 -m 60 "${BASE}${path}")
  [ -n "$KEY" ] && args+=(-H "Authorization: Bearer ${KEY}")
  code="$(curl "${args[@]}")"
  rc=$?
  if [ "$rc" -ne 0 ]; then rm -f "$tmp"; echo "MOCK_SERVICE_UNREACHABLE" >&2; exit 2; fi
  if [ "$code" != "200" ]; then
    echo "MOCK_HTTP_${code}: $(cat "$tmp")" >&2
    rm -f "$tmp"
    exit 3
  fi
  cat "$tmp"
  rm -f "$tmp"
}

tasks="$(fetch "/monitoring/tasks?page=1&page_size=100")"

# Normalise the flag through tostring: a JSON bool is expected, but a string
# "true"/"false" must never be read as truthy by accident.
stopped="$(printf '%s' "$tasks" \
  | jq -r '.data.items[]? | select((.auto_tracking | tostring | ascii_downcase) != "true") | [.id, .name] | @tsv')"

[ -z "$stopped" ] && exit 0

while IFS=$'\t' read -r id name; do
  [ -z "$id" ] && continue
  printf 'STOPPED\t%s\t%s\n' "$id" "$name"
  status="$(fetch "/monitoring/tasks/${id}/run-status")"
  printf '%s' "$status" | jq -r --arg id "$id" '
    .data.platform_status[]?
    | select((.login_status // "") | test("^(blocked|error|cookie_expired)$"))
    | "STOPPED\t\($id)\tplatform=\(.platform) login_status=\(.login_status)"'
done <<< "$stopped"

exit 0
