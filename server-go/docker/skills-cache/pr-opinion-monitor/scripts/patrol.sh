#!/usr/bin/env bash
# patrol.sh — 任务巡查（纯只读，零额度成本）。
#
# 两类信号，都要报（它们来自不同字段，实测 xiaohongshu 出现过
# status=warning 而 login_status=success——爬虫子进程挂了但登录态是好的）：
#
#   A. 任务是否还在自动追踪：auto_tracking
#        true  → 平台按调度自己跑（正常）
#        false → 已停止自动追踪（这就是"任务停了"的唯一判据）
#      ⚠ 任务对象**没有** status / enabled / last_run_at。
#
#   B. 平台侧异常（只在**当前这一轮**看 run-status）：
#        login_status ∈ blocked | error | cookie_expired → 平台侧要人去补 Cookie
#        status       ∈ failed  | warning                → 这一轮爬取挂了
#      running / queued_waiting / completed* 都不是异常；queued_waiting 只是排队等待
#      （全局同时只跑一个任务），报成异常会误导。
#
# **两类都要查全部任务**：异常最常出现在正在自动追踪的任务上，只查停止的任务会漏掉
# 最常见的一类（实测 task 20 auto_tracking=true，却有人民网 failed + 小红书 warning）。
#
# 输出（只输出有问题的；全部正常时无输出、exit 0）：
#   STOPPED<TAB><id><TAB><name>                       任务停止自动追踪
#   PLATFORM<TAB><id><TAB>status=… login_status=… err=…   平台侧异常
#
# Env: YUANYU_URL (default http://host.docker.internal:8897), YUANYU_API_KEY (optional)
# Exit: 0 正常（含"无异常"）；2 舆情系统不可达；3 上游返回业务错误
set -uo pipefail

# 每个任务要额外发一次 run-status，所以设上限，避免任务数很多时把限流打满。
MAX_TASKS="${PATROL_MAX_TASKS:-50}"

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

# id<TAB>name<TAB>auto_tracking（归一化：字符串 "true"/"false" 不能当布尔真值）
rows="$(printf '%s' "$tasks" | jq -r --argjson cap "$MAX_TASKS" '
  .data.items[:$cap][]?
  | [.id, .name, ((.auto_tracking | tostring | ascii_downcase) == "true")] | @tsv')"

[ -z "$rows" ] && exit 0

while IFS=$'\t' read -r id name running; do
  [ -z "$id" ] && continue

  # A. 停止自动追踪 —— 提示用户去开启（脚本不代改：那是写操作）
  if [ "$running" != "true" ]; then
    printf 'STOPPED\t%s\t%s\n' "$id" "$name"
  fi

  # B. 平台侧异常 —— 与是否停止无关，全部任务都看当前这一轮
  status="$(fetch "/monitoring/tasks/${id}/run-status")"
  printf '%s' "$status" | jq -r --arg id "$id" --arg name "$name" '
    .data.platform_status[]?
    | select(
        ((.login_status // "") | test("^(blocked|error|cookie_expired)$"))
        or ((.status // "") | test("^(failed|warning)$"))
      )
    | "PLATFORM\t\($id)\t\($name)\tplatform=\(.platform) status=\(.status) login_status=\(.login_status)\(if (.last_error_message // "") != "" then " err=\(.last_error_message)" else "" end)"'
done <<< "$rows"

exit 0
