#!/usr/bin/env bash
# screen.sh — 大屏显示指令：查屏 / 下发。薄包装 yy.sh，只收敛"绑定成功"判据。
#
#   bash scripts/screen.sh status [屏编号1-6]
#   bash scripts/screen.sh show <屏编号1-6> <page六选一> [task_id]
#
# page: crawl-live / sentiment-live / search-live / report-live / alert-live / dashboard-live
#
# 判据（权威 state.task_id，解释 precheck.task_exists；warnings 只展示不匹配）：
#   下发带 task_id 但响应 state.task_id=null → 绑定失败（只切页面、未绑任务），exit 3。
#   下发不带 task_id → 只切页面，不判绑定。
#
# Env:  YUANYU_URL（默认 http://host.docker.internal:8897）、YUANYU_API_KEY（可选）
# Exit: 0  成功（上游 body 原样输出）
#       1  用法错误
#       2  SCREEN_SERVICE_UNREACHABLE（镜像不可达）
#       3  SCREEN_HTTP_<code>: <body>（业务失败或绑定失败）
set -u

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
YY="$SCRIPT_DIR/yy.sh"

PAGES="crawl-live sentiment-live search-live report-live alert-live dashboard-live"

usage() {
  echo "usage: screen.sh status [屏编号1-6]" >&2
  echo "       screen.sh show <屏编号1-6> <page: $PAGES> [task_id]" >&2
  exit 1
}

valid_screen() {
  case "$1" in
    1|2|3|4|5|6) return 0 ;;
    *) return 1 ;;
  esac
}

valid_page() {
  case " $PAGES " in
    *" $1 "*) return 0 ;;
    *) return 1 ;;
  esac
}

CALL_YY() {
  # call_yy <method> <path> [body] — yy.sh 口径翻译为 SCREEN_ 前缀后输出。
  local out rc
  out="$(bash "$YY" "$@")"
  rc=$?
  if [ "$rc" -ne 0 ]; then
    case "$out" in
      MOCK_SERVICE_UNREACHABLE*) echo "SCREEN_SERVICE_UNREACHABLE" ;;
      MOCK_HTTP_*) echo "SCREEN_HTTP_${out#MOCK_HTTP_}" ;;
      AUTH_FAILED:*) echo "SCREEN_HTTP_401: ${out#AUTH_FAILED:}" ;;
      *) printf '%s' "$out" ;;
    esac
    exit "$rc"
  fi
  printf '%s' "$out"
}

CMD="${1:-}"
case "$CMD" in
  status)
    SCREEN="${2:-}"
    if [ -n "$SCREEN" ]; then
      valid_screen "$SCREEN" || usage
      CALL_YY GET "/screens/$SCREEN"
    else
      CALL_YY GET "/screens"
    fi
    exit 0
    ;;
  show)
    SCREEN="${2:-}"
    PAGE="${3:-}"
    TASK_ID="${4:-}"
    valid_screen "$SCREEN" || usage
    valid_page "$PAGE" || usage
    if [ -n "$TASK_ID" ]; then
      case "$TASK_ID" in
        *[!0-9]*) usage ;;
      esac
      BODY="{\"page\":\"$PAGE\",\"task_id\":$TASK_ID}"
    else
      BODY="{\"page\":\"$PAGE\"}"
    fi

    RESP="$(CALL_YY POST "/screens/$SCREEN/show" "$BODY")"
    RC=$?
    if [ "$RC" -ne 0 ]; then
      # CALL_YY 已翻译前缀直接输出；此处只透传。
      printf '%s' "$RESP"
      exit "$RC"
    fi

    # 绑定判据：只看 data.state.task_id（权威），precheck 只作解释。
    if [ -n "$TASK_ID" ] && command -v python3 >/dev/null 2>&1; then
      BOUND="$(printf '%s' "$RESP" | python3 -c \
        'import json,sys
try:
  d = json.load(sys.stdin)["data"]
  st = d.get("state") or {}
  tid = st.get("task_id")
  print("BOUND" if tid is not None else "UNBOUND")
except Exception:
  print("UNKNOWN")')"
      if [ "$BOUND" = "UNBOUND" ]; then
        WARN="$(printf '%s' "$RESP" | python3 -c \
          'import json,sys
try:
  d = json.load(sys.stdin)["data"]
  pc = d.get("precheck") or {}
  print("; ".join(pc.get("warnings") or []))
except Exception:
  print("")')"
        echo "SCREEN_HTTP_BIND_FAILED: 只切页面、未绑定任务${WARN:+：$WARN}"
        printf '%s\n' "$RESP" >&2
        exit 3
      fi
    fi
    printf '%s' "$RESP"
    ;;
  *)
    usage
    ;;
esac
