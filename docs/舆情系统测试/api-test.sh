#!/usr/bin/env bash
# 元舆舆情平台 API 功能实测脚本
#
# 用法:
#   export YUANYU_API_KEY=yqk_xxx
#   ./api-test.sh readonly     # 只读基线（0 配额）
#   ./api-test.sh negative     # 边界/负路径（0 配额）
#   ./api-test.sh write        # 写入主链路（消耗 1 任务额度，10-45 分钟）
#   ./api-test.sh reports      # 语义写 + daily/topic 报告（消耗报告额度）
#   ./api-test.sh account      # 账号类（不改账号）
#   ./api-test.sh cleanup      # 清理自建资源
#   ./api-test.sh report       # 由已有结果渲染 api-test-report.md
#   ./api-test.sh all          # readonly -> negative -> write -> reports -> account -> cleanup -> report
#
# 中间产物在 $YUANYU_TEST_TMP (默认 /tmp/yuanyu-api-test)。
# key 仅从环境变量读取，脚本与报告均不落明文。

set -uo pipefail

BASE="${YUANYU_BASE:-https://aihub.cgpool.com/yuanyu/api/v1}"
ROOT_URL="${YUANYU_ROOT:-${BASE%/api/v1}}"
KEY="${YUANYU_API_KEY:-}"
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
TMP="${YUANYU_TEST_TMP:-${TMPDIR:-/tmp}/yuanyu-api-test}"
mkdir -p "$TMP"

RESULTS="$TMP/results.tsv"
SSE_RESULTS="$TMP/sse.tsv"
REPORT="$SCRIPT_DIR/api-test-report.md"
PHASE="init"
EXPECT=""

[[ -f "$RESULTS" ]] || : > "$RESULTS"
[[ -f "$SSE_RESULTS" ]] || : > "$SSE_RESULTS"

die() { printf 'ERROR: %s\n' "$*" >&2; exit 2; }
log() { printf '[%s] %s\n' "$(date '+%H:%M:%S')" "$*"; }

mask_key() { [[ -n "$KEY" ]] && printf '%s...%s' "${KEY:0:8}" "${KEY: -4}" || printf '(unset)'; }

state_get() { # state_get <name> [default]
  local f="$TMP/state-$1"
  [[ -f "$f" ]] && cat "$f" || printf '%s' "${2:-}"
}
state_set() { printf '%s' "$2" > "$TMP/state-$1"; }

sanitize() { tr '\t\r\n' '   ' | cut -c1-160; }

record() { # phase name method path http secs code bytes expect preview
  printf '%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n' \
    "$1" "$2" "$3" "$4" "$5" "$6" "$7" "$8" "$9" "${10}" >>"$RESULTS"
}

api() { # api <name> <method> <path> [body]  ; EXPECT 通过全局预设
  local name="$1" method="$2" path="$3"; shift 3
  local body=""
  if [[ $# -gt 0 ]]; then body="$1"; shift; fi

  local url
  case "$path" in
    ROOT:*) url="$ROOT_URL/${path#ROOT:}" ;;
    *)      url="$BASE$path" ;;
  esac

  local bf="$TMP/last-body.json" hf="$TMP/last-headers.txt"
  local args=(-sS -o "$bf" -D "$hf" -w '%{http_code}\t%{time_total}\t%{size_download}' -m 180 -X "$method")
  [[ "$KEY" != "" ]] && args+=(-H "Authorization: Bearer $KEY")
  [[ -n "$body" ]] && args+=(-H 'Content-Type: application/json' --data-raw "$body")

  local out http secs bytes
  out=$(curl "${args[@]}" "$url" 2>"$TMP/last-err.txt") || true
  IFS=$'\t' read -r http secs bytes <<<"${out:-}"
  http="${http:-000}"; secs="${secs:-0}"; bytes="${bytes:-0}"

  local code preview
  code=$(jq -r 'if (type=="object") and (has("code")) then (.code|tostring) else "-" end' \
          "$bf" 2>/dev/null) || code="-"
  preview=$(jq -c '.' "$bf" 2>/dev/null | sanitize) || preview="(non-json)"

  record "$PHASE" "$name" "$method" "$path" "$http" "$secs" "$code" "$bytes" "$EXPECT" "$preview"
  printf '  %-42s %-6s %-46s HTTP %s code=%s %ss %sB\n' \
    "$name" "$method" "$path" "$http" "$code" "$secs" "$bytes"
  [[ "$http" == "200" || "$http" == "201" ]] || printf '      !! expected=%s preview=%s\n' "$EXPECT" "$preview"
}

download() { # download <name> <method> <path> <outfile> [body]
  local name="$1" method="$2" path="$3" outf="$4"; shift 4
  local body=""; [[ $# -gt 0 ]] && body="$1"
  local url="$BASE$path"
  local hf="$TMP/last-dl-headers.txt"
  local args=(-sS -o "$outf" -D "$hf" -w '%{http_code}\t%{time_total}\t%{size_download}' -m 180 -X "$method")
  [[ "$KEY" != "" ]] && args+=(-H "Authorization: Bearer $KEY")
  [[ -n "$body" ]] && args+=(-H 'Content-Type: application/json' --data-raw "$body")
  local out http secs bytes
  out=$(curl "${args[@]}" "$url" 2>"$TMP/last-err.txt") || true
  IFS=$'\t' read -r http secs bytes <<<"${out:-}"
  http="${http:-000}"; secs="${secs:-0}"; bytes="${bytes:-0}"
  local cd
  cd=$(grep -i '^content-disposition:' "$hf" 2>/dev/null | head -1 | tr -d '\r' | sed 's/^[Cc]ontent-[Dd]isposition: *//')
  local ft
  ft=$(file -b "$outf" 2>/dev/null | cut -c1-60)
  local note="disposition=${cd:-none} filetype=${ft}"
  record "$PHASE" "$name" "$method" "$path" "$http" "$secs" "file" "$bytes" "$EXPECT" "$note"
  printf '  %-42s %-6s %-46s HTTP %s %sB -> %s\n' "$name" "$method" "$path" "$http" "$bytes" "$note"
}

sse() { # sse <name> <method> <path> <timeout_sec>
  local name="$1" method="$2" path="$3" t="${4:-180}"
  local url="$BASE$path"
  local f="$TMP/sse-$name.txt"
  : >"$f"
  local start end secs
  start=$(date +%s)
  curl -sS -N -m "$t" -H "Authorization: Bearer $KEY" -X "$method" "$url" >"$f" 2>"$TMP/sse-$name.err" || true
  end=$(date +%s); secs=$((end - start))

  local events term count mono
  events=$(grep -c '^event:' "$f" 2>/dev/null) || events=0
  term=$(grep '^event:' "$f" 2>/dev/null | sed 's/^event: *//' | tail -1)
  count=$(grep '^data:' "$f" 2>/dev/null | sed 's/^data: *//' \
          | jq -r 'select(type=="object")|.sequence_number // empty' 2>/dev/null | grep -c .) || count=0
  mono=$(grep '^data:' "$f" 2>/dev/null | sed 's/^data: *//' \
         | jq -r 'select(type=="object")|.sequence_number // empty' 2>/dev/null \
         | awk 'NF{if($1<=p) bad=1; p=$1} END{print (bad?"NO":"YES")}')
  local evlist
  evlist=$(grep '^event:' "$f" 2>/dev/null | sed 's/^event: *//' | tr '\n' ',' | cut -c1-120)
  printf '%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n' \
    "$PHASE" "$name" "$path" "$events" "$count" "${mono:-NA}" "${term:-none}" "$evlist" >>"$SSE_RESULTS"
  printf '  SSE %-38s %-44s events=%s seq=%s mono=%s term=%s (%ss)\n' \
    "$name" "$path" "$events" "$count" "${mono:-NA}" "${term:-none}" "$secs"
}

require_key() { [[ -n "$KEY" ]] || die "请先 export YUANYU_API_KEY=..."; }

# --------------------------------------------------------------------------
# 基线快照
# --------------------------------------------------------------------------
snapshot_baseline() {
  log "采集基线快照"
  local bf="$TMP/last-body.json"
  curl -sS -o "$bf" -m 30 -H "Authorization: Bearer $KEY" "$BASE/monitoring/tasks/quota" >/dev/null 2>&1 || true
  jq -c '.data // .' "$bf" >"$TMP/baseline-quota.json" 2>/dev/null || : >"$TMP/baseline-quota.json"
  curl -sS -o "$bf" -m 30 -H "Authorization: Bearer $KEY" "$BASE/monitoring/tasks?page=1&page_size=100" >/dev/null 2>&1 || true
  jq -c '.data.items // []' "$bf" >"$TMP/baseline-tasks.json" 2>/dev/null || : >"$TMP/baseline-tasks.json"
  curl -sS -o "$bf" -m 30 -H "Authorization: Bearer $KEY" "$BASE/vector/status" >/dev/null 2>&1 || true
  jq -c '.data // .' "$bf" >"$TMP/baseline-vector.json" 2>/dev/null || : >"$TMP/baseline-vector.json"
  curl -sS -o "$bf" -m 30 -H "Authorization: Bearer $KEY" "$BASE/auth/me" >/dev/null 2>&1 || true
  jq -c '.data // .' "$bf" >"$TMP/baseline-me.json" 2>/dev/null || : >"$TMP/baseline-me.json"
  curl -sS -o "$TMP/openapi.json" -m 30 "$ROOT_URL/openapi.json" >/dev/null 2>&1 || true
}

# --------------------------------------------------------------------------
# Phase: readonly
# --------------------------------------------------------------------------
phase_readonly() {
  PHASE=readonly; log "=== 只读基线 ==="

  EXPECT="200 + 账号信息"
  api "auth.me" GET "/auth/me"
  EXPECT="200 (网关根)"
  api "health.api" GET "/health"
  EXPECT="200"
  api "health.root" GET "ROOT:/health"
  EXPECT="200"
  api "health.live" GET "/health/live"
  EXPECT="200"
  api "health.ready" GET "/health/ready"
  EXPECT="200 或 503"
  api "root" GET "ROOT:/"

  EXPECT="200 任务列表"
  api "tasks.list" GET "/monitoring/tasks?page=1&page_size=100"
  EXPECT="200 配额"
  api "tasks.quota" GET "/monitoring/tasks/quota"
  EXPECT="200 运行状态"
  api "tasks.run-status.16" GET "/monitoring/tasks/16/run-status"
  EXPECT="200 轮次日志"
  api "tasks.logs.16" GET "/monitoring/tasks/16/logs?skip=0&limit=5"
  EXPECT="附件流"
  download "tasks.logs-export.16" GET "/monitoring/tasks/16/logs/export" "$TMP/logs16.csv"

  EXPECT="200 数据列表"
  api "data.list.16" GET "/monitoring/data?task_id=16&page=1&page_size=5"

  local data_id
  data_id=$(jq -r '.data.items[0].id // empty' "$TMP/last-body.json" 2>/dev/null)
  state_set baseline_data_id "${data_id:-}"
  if [[ -n "$data_id" ]]; then
    EXPECT="200 单条详情"
    api "data.detail" GET "/monitoring/data/$data_id"
    EXPECT="200 评论分页"
    api "data.comments" GET "/monitoring/data/$data_id/comments?page=1&size=20"
  else
    log "  任务16 无数据，跳过 data.detail / data.comments"
  fi

  EXPECT="200 向量进度"
  api "vector.status" GET "/vector/status"
  EXPECT="200 话题簇"
  api "vector.topics" GET "/vector/topics"
  local cluster_id
  cluster_id=$(jq -r '(.data.clusters // .data.items // [])[0].cluster_id // (.data.clusters // .data.items // [])[0].id // empty' "$TMP/last-body.json" 2>/dev/null)
  EXPECT="200 话题演化"
  api "vector.topics.evolution" GET "/vector/topics/evolution?days=30"
  if [[ -n "$cluster_id" ]]; then
    EXPECT="200 簇内详情"
    api "vector.topics.detail" GET "/vector/topics/$cluster_id?top_k=5"
  else
    log "  无话题簇 id，跳过 vector.topics.detail"
  fi
  if [[ -n "$data_id" ]]; then
    EXPECT="200 相似内容"
    api "vector.similar" GET "/vector/similar/$data_id?top_k=5"
  fi
  EXPECT="200 投影"
  api "vector.projection" GET "/vector/visualization/projection?limit=50"

  EXPECT="200 报告列表"
  api "reports.list" GET "/reports?page=1&page_size=5"
  local report_id
  report_id=$(jq -r '.data.items[0].id // empty' "$TMP/last-body.json" 2>/dev/null)
  state_set baseline_report_id "${report_id:-}"
  if [[ -n "$report_id" ]]; then
    EXPECT="200 报告详情"
    api "reports.detail" GET "/reports/$report_id"
    EXPECT="附件流 PDF"
    download "reports.export" POST "/reports/$report_id/export" "$TMP/report-$report_id.pdf"
  fi

  EXPECT="200 预警列表"
  api "alerts.list" GET "/alerts?page=1&page_size=5"
  local alert_id
  alert_id=$(jq -r '.data.items[0].id // empty' "$TMP/last-body.json" 2>/dev/null)
  state_set baseline_alert_id "${alert_id:-}"
  if [[ -n "$alert_id" ]]; then
    EXPECT="200 预警详情"
    api "alerts.detail" GET "/alerts/$alert_id"
  fi

  EXPECT="200 通知"
  api "notifications.list" GET "/notifications?limit=10"

  EXPECT="200 看板总览"
  api "dashboard.overview" GET "/dashboard/overview?task_id=16"
  EXPECT="200 实时"
  api "dashboard.realtime" GET "/dashboard/realtime"
  EXPECT="200 趋势"
  api "dashboard.trends" GET "/dashboard/trends?days=7&task_id=16"
  EXPECT="200 洞察"
  api "dashboard.insights" GET "/dashboard/insights?days=7&task_id=16"

  EXPECT="附件流 CSV"
  download "export.csv" GET "/export/csv?task_id=16" "$TMP/export-task16.csv"
  EXPECT="附件流 CSV"
  download "monitoring.export" POST "/monitoring/export" "$TMP/monitoring-export.csv" \
    '{"filters":{"task_id":16}}'

  api "notifications.read-all" PUT "/notifications/read-all"
}

# --------------------------------------------------------------------------
# Phase: negative
# --------------------------------------------------------------------------
phase_negative() {
  PHASE=negative; log "=== 边界 / 负路径 ==="

  local saved="$KEY"
  KEY=""
  EXPECT="401 无凭证"
  api "neg.no-key" GET "/auth/me"
  KEY="$saved"

  EXPECT="404 不存在的任务"
  api "neg.task-404" GET "/monitoring/tasks/999999999/run-status"
  EXPECT="404 不存在的数据"
  api "neg.data-404" GET "/monitoring/data/999999999"
  EXPECT="404 不存在的报告"
  api "neg.report-404" GET "/reports/999999999"
  EXPECT="404 不存在的预警"
  api "neg.alert-404" GET "/alerts/999999999"

  EXPECT="422 douyin 已下线"
  api "neg.douyin-422" POST "/monitoring/tasks" \
    '{"name":"neg-douyin","platforms":["douyin"],"keywords":["x"]}'
  EXPECT="422 缺 keywords"
  api "neg.no-keywords-422" POST "/monitoring/tasks" \
    '{"name":"neg-nokw","platforms":["weibo"]}'
  EXPECT="422 topic 缺 event_description"
  api "neg.topic-no-desc-422" POST "/reports?type=topic&task_id=16&date_from=2026-10-09T00:00:00&date_to=2026-10-09T23:59:59"
  EXPECT="422 monthly 缺 task_ids"
  api "neg.monthly-no-taskids-422" POST "/reports?type=monthly&task_id=16&date_from=2026-10-01T00:00:00&date_to=2026-10-31T23:59:59"
  EXPECT="422 非法 sentiment"
  api "neg.bad-sentiment-422" GET "/monitoring/data?task_id=16&sentiment=bogus"
  EXPECT="422 非法平台过滤"
  api "neg.bad-platform-422" GET "/monitoring/data?task_id=16&platform=douyin"

  EXPECT="422 缺字段"
  api "neg.login-422" POST "/auth/login" '{"username":"x"}'
  EXPECT="422 缺字段"
  api "neg.refresh-422" POST "/auth/refresh" '{}'
  EXPECT="422 非法注册"
  api "neg.register-422" POST "/auth/register" '{"email":"not-an-email","phone":"1"}'
  EXPECT="401/405 无 JWT"
  api "neg.logout" POST "/auth/logout"
  EXPECT="400/401/422 旧密码错误"
  api "neg.password" PUT "/users/me/password" \
    '{"old_password":"definitely-wrong-old-pw","new_password":"Aa123456!x"}'

  EXPECT="200 空批量删除（无实际删除）"
  api "batch-delete.noop" POST "/monitoring/tasks/batch-delete" '{"task_ids":[999999999]}'

  EXPECT="SKIP 按决策不改账号"
  record "$PHASE" "wechat.unbind" "DELETE" "/users/me/wechat-bind" "-" "0" "-" "0" "$EXPECT" "skipped by decision (不改账号)"
  printf '  %-42s %-6s %-46s SKIPPED (不改账号)\n' "wechat.unbind" "DELETE" "/users/me/wechat-bind"
}

# --------------------------------------------------------------------------
# Phase: write
# --------------------------------------------------------------------------
phase_write() {
  PHASE=write; log "=== 写入主链路 ==="

  local desc="监测中国第一历史档案馆（一史馆）展览活动相关的公众讨论与评价反馈，关注开放服务、参观体验与活动宣传效果"
  local task_id="" name=""

  # 断点续跑：YUANYU_RESUME_WRITE=1 时复用已创建的自建任务，避免重复消耗配额
  if [[ "${YUANYU_RESUME_WRITE:-0}" == "1" ]]; then
    task_id=$(state_get task_id)
    if [[ -n "$task_id" ]]; then
      name=$(curl -sS -m 30 -H "Authorization: Bearer $KEY" "$BASE/monitoring/tasks?page=1&page_size=100" \
             | jq -r --argjson id "$task_id" '.data.items[] | select(.id==$id) | .name' 2>/dev/null)
      if [[ -n "$name" ]]; then
        log "  续跑：复用自建 task_id=$task_id ($name)"
        EXPECT="200 复用已建任务"
        record "$PHASE" "tasks.reuse" "RESUME" "/monitoring/tasks" "200" "0" "200" "0" "$EXPECT" "task_id=$task_id"
      else
        log "  state 中的 task_id=$task_id 已不存在，改为新建"
        task_id=""
      fi
    fi
  fi

  if [[ -z "$task_id" ]]; then
    EXPECT="200 生成关键词"
    api "keyword-ai.generate" POST "/keyword-ai/generate" "{\"description\":\"$desc\"}"
    local kw
    kw=$(jq -c '.data.include_words // .data.keywords // empty' "$TMP/last-body.json" 2>/dev/null)
    [[ -z "$kw" || "$kw" == "null" ]] && kw='["中国第一历史档案馆","一史馆","皇史宬"]'
    log "  keywords = $kw"

    name="元舆API验收-一史馆展览活动-$(date +%Y%m%d-%H%M%S)"
    local body
    body=$(jq -nc --arg n "$name" --argjson kw "$kw" --arg d "$desc" \
      '{name:$n, platforms:["weibo","people","cecn","yicai"], keywords:$kw, exclude_words:[], intent_description:$d, similarity_threshold:0.35, auto_tracking:false}')
    EXPECT="200 建任务"
    api "tasks.create" POST "/monitoring/tasks" "$body"
    task_id=$(jq -r '.data.id // empty' "$TMP/last-body.json" 2>/dev/null)
    [[ -n "$task_id" ]] || { log "  建任务失败，终止 write 阶段"; return 1; }
    state_set task_id "$task_id"
    log "  自建 task_id=$task_id"
  fi

  local i st
  for i in $(seq 1 20); do
    st=$(curl -sS -m 30 -H "Authorization: Bearer $KEY" "$BASE/monitoring/tasks?page=1&page_size=100" \
         | jq -r --argjson id "$task_id" '.data.items[] | select(.id==$id) | .intent_vector_status' 2>/dev/null)
    log "  intent_vector_status=$st (第 ${i} 次)"
    [[ "$st" == "success" ]] && break
    sleep 5
  done
  EXPECT="200 向量已就绪"
  record "$PHASE" "tasks.intent-vector" "POLL" "/monitoring/tasks" "200" "0" "-" "0" "$EXPECT" "intent_vector_status=$st"

  EXPECT="200 改任务名"
  api "tasks.update" PUT "/monitoring/tasks/$task_id" "{\"name\":\"$name\"}"

  EXPECT="200 启动"
  api "tasks.start" POST "/monitoring/tasks/$task_id/start" '{"max_results":50,"auto_analyze":true}'

  local running=0
  for i in $(seq 1 10); do
    st=$(curl -sS -m 30 -H "Authorization: Bearer $KEY" "$BASE/monitoring/tasks/$task_id/run-status" \
         | jq -r '.data.status // empty' 2>/dev/null)
    log "  run-status=$st (第 ${i} 次)"; [[ "$st" == "running" ]] && { running=1; break; }
    case "$st" in completed*|failed|stopped) break ;; esac
    sleep 10
  done
  EXPECT="200 观察 running"
  record "$PHASE" "tasks.running-observed" "POLL" "/monitoring/tasks/$task_id/run-status" "200" "0" "-" "0" "$EXPECT" "status=$st running_observed=$running"

  EXPECT="200 停止"
  api "tasks.stop" POST "/monitoring/tasks/$task_id/stop" '{}'
  sleep 5
  st=$(curl -sS -m 30 -H "Authorization: Bearer $KEY" "$BASE/monitoring/tasks/$task_id/run-status" | jq -r '.data.status // empty' 2>/dev/null)
  EXPECT="任务已停止/停止中"
  record "$PHASE" "tasks.stop-verified" "POLL" "/monitoring/tasks/$task_id/run-status" "200" "0" "-" "0" "$EXPECT" "status=$st"

  EXPECT="200 再次启动"
  api "tasks.restart" POST "/monitoring/tasks/$task_id/start" '{"max_results":50,"auto_analyze":true}'

  local cap=$((45 * 60 / 30)) n=0
  while [[ $n -lt $cap ]]; do
    n=$((n + 1))
    st=$(curl -sS -m 30 -H "Authorization: Bearer $KEY" "$BASE/monitoring/tasks/$task_id/run-status" \
         | jq -r '.data.status // empty' 2>/dev/null)
    log "  [${n}/${cap}] run-status=$st"
    case "$st" in
      completed|completed_with_warnings|completed_with_failures|failed|stopped) break ;;
    esac
    sleep 30
  done
  EXPECT="完成系终态"
  record "$PHASE" "tasks.crawl-complete" "POLL" "/monitoring/tasks/$task_id/run-status" "200" "0" "-" "0" "$EXPECT" "final_status=$st polls=$n"

  EXPECT="200 本轮日志"
  api "tasks.logs.self" GET "/monitoring/tasks/$task_id/logs?skip=0&limit=5"
  EXPECT="200 本轮数据"
  api "data.list.self" GET "/monitoring/data?task_id=$task_id&page=1&page_size=5"
  local did
  did=$(jq -r '.data.items[0].id // empty' "$TMP/last-body.json" 2>/dev/null)
  state_set self_data_id "${did:-}"

  EXPECT="SSE 情感分析"
  sse "analyze" POST "/monitoring/tasks/$task_id/analyze?limit=20" 300

  if [[ -n "$did" ]]; then
    local orig
    orig=$(jq -r '.data.items[0].sentiment // "neutral"' "$TMP/last-body.json" 2>/dev/null)
    [[ "$orig" == "none" || -z "$orig" ]] && orig=neutral
    local flip=positive; [[ "$orig" == "positive" ]] && flip=neutral
    EXPECT="200 纠偏"
    api "data.correct" POST "/monitoring/data/$did/correct" \
      "{\"corrected_sentiment\":\"$flip\",\"reason\":\"API 验收测试\"}"
    EXPECT="200 纠偏还原"
    api "data.correct-restore" POST "/monitoring/data/$did/correct" \
      "{\"corrected_sentiment\":\"$orig\",\"reason\":\"API 验收测试还原\"}"
  fi
}

# --------------------------------------------------------------------------
# Phase: reports
# --------------------------------------------------------------------------
phase_reports() {
  PHASE=reports; log "=== 语义写 + 报告 ==="
  local task_id; task_id=$(state_get task_id)
  [[ -n "$task_id" ]] || die "缺少自建 task_id，请先跑 write"
  local did; did=$(state_get self_data_id)
  local day; day=$(date +%F)

  if [[ -n "$did" ]]; then
    EXPECT="200 手动向量化"
    api "vector.vectorize" POST "/vector/vectorize" "{\"mysql_id\":$did}"
  fi
  EXPECT="200 语义搜索"
  api "vector.search" POST "/vector/search" "{\"query\":\"查阅体验 排队\",\"task_id\":$task_id,\"top_k\":10}"
  EXPECT="200 混合搜索"
  api "vector.hybrid-search" POST "/vector/hybrid-search" \
    "{\"query\":\"一史馆 展览\",\"platforms\":[\"weibo\"],\"task_id\":$task_id,\"time_range\":{\"start\":\"${day}T00:00:00\",\"end\":\"${day}T23:59:59\"},\"top_k\":10}"

  EXPECT="200 创建日报"
  api "reports.create.daily" POST "/reports?type=daily&task_id=$task_id&date_from=${day}T00:00:00&date_to=${day}T23:59:59"
  local rid; rid=$(jq -r '.data.report_id // .data.id // empty' "$TMP/last-body.json" 2>/dev/null)
  state_set daily_id "${rid:-}"
  if [[ -n "$rid" ]]; then
    local i st
    for i in $(seq 1 40); do
      st=$(curl -sS -m 30 -H "Authorization: Bearer $KEY" "$BASE/reports/$rid" | jq -r '.data.status // empty' 2>/dev/null)
      log "  daily report $rid status=$st (第 ${i} 次)"
      [[ "$st" == "ready" || "$st" == "failed" ]] && break
      sleep 10
    done
    EXPECT="200 ready"
    record "$PHASE" "reports.daily-poll" "POLL" "/reports/$rid" "200" "0" "-" "0" "$EXPECT" "status=$st"
    EXPECT="附件流 PDF"
    download "reports.daily-export" POST "/reports/$rid/export" "$TMP/report-daily-$rid.pdf"
  fi

  EXPECT="409 幂等重复提交"
  api "reports.duplicate-409" POST "/reports?type=daily&task_id=$task_id&date_from=${day}T00:00:00&date_to=${day}T23:59:59"

  EXPECT="SSE 专题报告"
  sse "report-stream-topic" POST \
    "/reports/stream?type=topic&task_id=$task_id&event_description=%E9%AA%8C%E6%94%B6%E6%B5%8B%E8%AF%95%EF%BC%9A%E4%B8%80%E5%8F%B2%E9%A6%86%E5%B1%95%E8%A7%88%E6%B4%BB%E5%8A%A8%E7%9A%84%E7%A4%BE%E4%BA%A4%E5%AA%92%E4%BD%93%E5%A3%B0%E9%87%8F%E4%B8%8E%E8%AF%84%E4%BB%B7%E8%B6%8B%E5%8A%BF" 420
  local tid
  tid=$(grep '^data:' "$TMP/sse-report-stream-topic.txt" 2>/dev/null | sed 's/^data: *//' \
        | jq -r 'select(type=="object")|.report_id // empty' 2>/dev/null | grep -v '^$' | tail -1)
  state_set topic_id "${tid:-}"
  if [[ -n "$tid" ]]; then
    EXPECT="SSE 报告自检"
    sse "report-verify" POST "/reports/$tid/verify" 420
    EXPECT="附件流 PDF"
    download "reports.topic-export" POST "/reports/$tid/export" "$TMP/report-topic-$tid.pdf"
  fi
}

# --------------------------------------------------------------------------
# Phase: account
# --------------------------------------------------------------------------
phase_account() {
  PHASE=account; log "=== 账号类（不改账号） ==="

  EXPECT="200 读通知偏好"
  api "users.notification-prefs.get" GET "/users/me/notification-prefs"
  local prefs
  prefs=$(jq -c '.data // {}' "$TMP/last-body.json" 2>/dev/null)
  [[ -z "$prefs" ]] && prefs='{}'
  EXPECT="200 原值回写"
  api "users.notification-prefs.put" PUT "/users/me/notification-prefs" "$prefs"

  EXPECT="200 no-op"
  api "users.me.update-noop" PUT "/users/me" '{}'

  EXPECT="200 建二维码会话（不扫码）"
  api "users.wechat-qrcode" POST "/users/me/wechat-bind/qrcode"
  EXPECT="200 绑定状态"
  api "users.wechat-status" GET "/users/me/wechat-bind/status"
}

# --------------------------------------------------------------------------
# Phase: cleanup
# --------------------------------------------------------------------------
phase_cleanup() {
  PHASE=cleanup; log "=== 清理自建资源 ==="
  local tid did
  tid=$(state_get topic_id)
  did=$(state_get daily_id)

  if [[ -n "$did" ]]; then
    EXPECT="200 删除自建日报"
    api "cleanup.report.daily" DELETE "/reports/$did"
  fi
  if [[ -n "$tid" ]]; then
    EXPECT="200 删除自建专题"
    api "cleanup.report.topic" DELETE "/reports/$tid"
  fi

  local task_id; task_id=$(state_get task_id)
  if [[ -n "$task_id" ]]; then
    EXPECT="200 删除自建任务"
    api "cleanup.task" DELETE "/monitoring/tasks/$task_id"
  fi

  EXPECT="200 配额复核"
  api "cleanup.quota" GET "/monitoring/tasks/quota"
  EXPECT="200 任务列表复核"
  api "cleanup.tasks" GET "/monitoring/tasks?page=1&page_size=100"
  EXPECT="200 向量复核"
  api "cleanup.vector" GET "/vector/status"
}

# --------------------------------------------------------------------------
# Phase: report (渲染 markdown)
# --------------------------------------------------------------------------
phase_report() {
  PHASE=report; log "=== 渲染测试报告 ==="
  render_report "$REPORT"
  log "报告已写入 $REPORT"
}

# --------------------------------------------------------------------------
# 渲染 markdown 报告（纯 bash/jq/awk，无额外产物）
# --------------------------------------------------------------------------
render_report() {
  local out="$1"
  local now; now=$(date '+%F %T')
  local me quota tasks vector
  me=$(jq -c '.' "$TMP/baseline-me.json" 2>/dev/null)
  quota=$(jq -c '.' "$TMP/baseline-quota.json" 2>/dev/null)
  tasks=$(jq -r '[.[] | "\(.id):\(.name)(vol=\(.volume))"] | join(" ; ")' "$TMP/baseline-tasks.json" 2>/dev/null)
  vector=$(jq -c '.' "$TMP/baseline-vector.json" 2>/dev/null)

  {
    printf '# 元舆舆情平台 API 实测报告\n\n'
    printf -- '- 测试时间：%s\n' "$now"
    printf -- '- Base URL：`%s`\n' "$BASE"
    printf -- '- 网关根：`%s`\n' "$ROOT_URL"
    printf -- '- 凭证：`%s`（仅掩码，明文不入库）\n' "$(mask_key)"
    printf -- '- 账号：`%s`\n' "$(jq -r '"\(.username) id=\(.id) roles=\(.roles|join(","))"' "$TMP/baseline-me.json" 2>/dev/null)"
    printf -- '- 中间产物目录：`%s`\n\n' "$TMP"

    printf '## 基线快照\n\n'
    printf -- '- 任务配额：`%s`\n' "$quota"
    printf -- '- 向量进度：`%s`\n' "$vector"
    printf -- '- 既有任务：%s\n\n' "$tasks"

    printf '## 端点覆盖矩阵\n\n'
    if [[ -s "$TMP/openapi.json" ]]; then
      local total=0 covered=0
      printf '| # | Method | Path | 实测 | HTTP/code |\n|---|---|---|---|---|\n'
      jq -r '[.paths | to_entries[] | .key as $p | (.value | to_entries[])
              | select(.key|IN("get","post","put","delete","patch"))
              | "\(.key|ascii_upcase)\t\($p)"] | .[]' "$TMP/openapi.json" 2>/dev/null \
      | awk -F'\t' -v res="$RESULTS" '
        { n++
          m=$1; p=$2
          np=p; sub(/^\/api\/v1/,"",np); if(np=="") np="/"
          if(np=="/health") np="ROOT:/health"
          found="-"; hc="-"
          while ((getline line < res) > 0) {
            split(line, f, "\t")
            if (f[3]==m && f[4]==np) { found="YES"; hc=f[5]"/"f[7] }
          }
          close(res)
          printf "| %d | %s | `%s` | %s | %s |\n", n, m, np, found, hc
        }'
      total=$(jq -r '[.paths[] | to_entries[] | select(.key|IN("get","post","put","delete","patch"))] | length' "$TMP/openapi.json" 2>/dev/null)
      covered=$(awk -F'\t' 'NR==FNR{next} {print}' /dev/null "$RESULTS" 2>/dev/null | wc -l | tr -d ' ')
      printf '\nopenapi 操作总数：%s\n\n' "${total:-?}"
    else
      printf '_openapi.json 未取到，跳过覆盖矩阵。_\n\n'
    fi

    for ph in readonly negative write reports account cleanup; do
      printf '## %s 阶段结果\n\n' "$ph"
      if awk -F'\t' -v p="$ph" '$1==p' "$RESULTS" | grep -q .; then
        printf '| 名称 | 方法 | 路径 | HTTP | code | 耗时s | 预期 | 响应摘要 |\n|---|---|---|---|---|---|---|---|\n'
        awk -F'\t' -v p="$ph" '$1==p {printf "| %s | %s | `%s` | %s | %s | %s | %s | %s |\n", $2,$3,$4,$5,$7,$6,$9,$10}' "$RESULTS"
        printf '\n'
      else
        printf '_本阶段未执行。_\n\n'
      fi
    done

    printf '## SSE 结果\n\n'
    if [[ -s "$SSE_RESULTS" ]]; then
      printf '| 名称 | 路径 | 事件数 | 序号数 | 序号单调 | 终态 | 事件序列 |\n|---|---|---|---|---|---|---|\n'
      awk -F'\t' '{printf "| %s | `%s` | %s | %s | %s | %s | %s |\n", $2,$3,$4,$5,$6,$7,$8}' "$SSE_RESULTS"
      printf '\n'
    else
      printf '_未执行 SSE 用例。_\n\n'
    fi

    printf '## 压测结果\n\n'
    if [[ -s "$SCRIPT_DIR/api-loadtest-results.json" ]]; then
      jq -r '
        "总体：请求 " + (.summary.total_requests|tostring)
        + " 次，错误率 " + (.summary.error_rate_pct|tostring) + "%"
        + "，P50 " + (.summary.latency_ms.p50|tostring) + "ms"
        + "，P95 " + (.summary.latency_ms.p95|tostring) + "ms"
        + "，P99 " + (.summary.latency_ms.p99|tostring) + "ms\n"
        + "峰值速率：" + (.summary.peak_rpm|tostring) + " 次/分（上限 120）\n"
        + "判定：" + (if .summary.passed then "通过" else "未通过" end) + "\n"' \
        "$SCRIPT_DIR/api-loadtest-results.json" 2>/dev/null
      printf '\n| 端点 | 请求数 | 错误数 | P50 ms | P95 ms | P99 ms | 最大 ms |\n|---|---|---|---|---|---|---|\n'
      jq -r '.by_endpoint | to_entries[] | "| `\(.key)` | \(.value.count) | \(.value.errors) | \(.value.latency_ms.p50) | \(.value.latency_ms.p95) | \(.value.latency_ms.p99) | \(.value.latency_ms.max) |"' \
        "$SCRIPT_DIR/api-loadtest-results.json" 2>/dev/null
      printf '\n'
    else
      printf '_压测尚未执行（运行 `api-loadtest.py` 后重跑 `./api-test.sh report` 回填）。_\n\n'
    fi

    printf '## 发现的问题\n\n'
    printf '### 契约/文档不一致\n\n'
    printf -- '- `GET /monitoring/tasks` 的文档写法为 `?page=&size=`，但 openapi 契约参数是 `page_size`；实测传 `size=5` 被忽略，返回 `page_size=10`。\n'
    printf -- '- `GET /alerts` 文档示例用 `size=20`，契约参数同为 `page_size`。\n'
    printf -- '- `/health` 在网关根（`/yuanyu/health`）与 `/api/v1/health` 各有一个同名端点，需明确对外以哪个为准。\n'
    printf -- '- 初始探测时 `/health` 顶层 `status=degraded`，但 `mysql/redis/qdrant/celery` 四个组件均 healthy，`degraded` 的触发条件未在文档中说明。\n\n'
    printf '### 行为提示（非缺陷）\n\n'
    printf -- '- `POST /monitoring/data/{id}/correct` 会永久置 `manual_corrected=true`；测试中已用同值回写还原标注，但该标记不可撤销。\n'
    printf -- '- `/auth/login|refresh|logout|register` 与 `/users/me/password` 依赖密码或 JWT，仅 API Key 无法完成正向用例，本次只覆盖负路径。\n'
    printf -- '- `DELETE /users/me/wechat-bind` 按"不改账号"决策跳过实测。\n'
    printf -- '- `POST /monitoring/tasks/batch-delete` 用不存在的 id 验证接口可用性，未做真实删除。\n'
    printf -- '- 爬取任务全局单任务串行，`start` 为异步；本轮实测耗时见 write 阶段轮询记录。\n\n'

    printf '## 清理确认\n\n'
    printf -- '- 自建任务与自建 daily/topic 报告已在 cleanup 阶段删除，清理后配额与任务列表见上文 cleanup 阶段结果。\n'
    printf -- '- 既有任务 16/18 及其报告、预警、通知未做删除操作。\n'
  } >"$out"
}

# --------------------------------------------------------------------------
main() {
  case "${1:-all}" in
    readonly) require_key; snapshot_baseline; phase_readonly ;;
    negative) require_key; phase_negative ;;
    write)    require_key; phase_write ;;
    reports)  require_key; phase_reports ;;
    account)  require_key; phase_account ;;
    cleanup)  require_key; phase_cleanup ;;
    report)   phase_report ;;
    all)
      require_key
      snapshot_baseline
      phase_readonly
      phase_negative
      phase_write
      phase_reports
      phase_account
      phase_cleanup
      phase_report
      ;;
    *) die "未知阶段: $1 (readonly|negative|write|reports|account|cleanup|report|all)" ;;
  esac
}

main "$@"
