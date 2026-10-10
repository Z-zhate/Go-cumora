#!/usr/bin/env bash
# match_task.sh <keyword> — 关键词 → 监测任务匹配（纯本地判定，零 API 写成本）。
#
# The platform has NO "find task by keyword" endpoint, but every task object in
# GET /monitoring/tasks already carries its own keywords[]. So the match is done
# client-side: one read, no writes, no quota.
#
# 归一化：两边都 trim + 转小写（实测任务 keywords 里有 '懂车帝 ' 这种带尾空格的脏值）。
# 命中判定：keyword 与任务的任一 keywords 项**互为子串**即命中；任务 name 也参与同样的判定。
#           互为子串让「一史馆」能命中 '一史馆 展览'，也让 '一史馆 展览' 能命中「一史馆」。
# 排序：按 volume 降序（数据多的任务优先），同 volume 按 id 降序。
#
# 输出：<id><TAB><name><TAB><volume>，每行一个命中任务。
#       零命中 → 无输出、exit 0（由调用方决定是否建议建任务）。
#
# Env: YUANYU_URL (default http://host.docker.internal:8897), YUANYU_API_KEY (optional)
# Exit: 0 正常（含零命中）；1 用法错误；2 舆情系统不可达；3 上游业务错误
set -uo pipefail

KEYWORD="${1:-}"
if [ -z "$KEYWORD" ]; then
  echo "usage: match_task.sh <keyword>" >&2
  exit 1
fi

BASE="${YUANYU_URL:-http://host.docker.internal:8897}"
KEY="${YUANYU_API_KEY:-}"

tmp="$(mktemp)"
trap 'rm -f "$tmp"' EXIT

args=(-sS -o "$tmp" -w '%{http_code}' --connect-timeout 5 -m 60
      "${BASE}/monitoring/tasks?page=1&page_size=100")
[ -n "$KEY" ] && args+=(-H "Authorization: Bearer ${KEY}")
code="$(curl "${args[@]}")"
rc=$?
if [ "$rc" -ne 0 ]; then echo "MOCK_SERVICE_UNREACHABLE" >&2; exit 2; fi
if [ "$code" != "200" ]; then
  echo "MOCK_HTTP_${code}: $(cat "$tmp")" >&2
  exit 3
fi

jq -r --arg kw "$KEYWORD" '
  def norm: tostring | gsub("^\\s+|\\s+$"; "") | ascii_downcase;
  # mutual substring: the field contains the keyword, or the keyword contains the
  # field (so 「一史馆」 matches the task keyword "一史馆 展览").
  def related($q): . as $f | ($f | contains($q)) or ($q | contains($f));
  def task_hits($q):
    ([.keywords[]?, .name] | map(norm) | map(select(. != "" and related($q)))) | length > 0;

  ($kw | norm) as $q
  | if $q == "" then empty
    else
      [.data.items[]? | select(task_hits($q)) | {id: .id, name: .name, volume: (.volume // 0)}]
      | sort_by(-.volume, -.id)
      | .[]
      | "\(.id)\t\(.name)\t\(.volume)"
    end
' "$tmp"

exit 0
