#!/usr/bin/env bash
# cnkgraph.sh — 古籍文献知识图谱（cnkgraph.com）只读检索。
#
#   bash scripts/cnkgraph.sh find "漏刻"          # 原文片段（书名+卷+上下文）
#   bash scripts/cnkgraph.sh book "宋史"          # 书目命中数
#   bash scripts/cnkgraph.sh people "崔浩"        # 人物生卒/朝代/别名
#   bash scripts/cnkgraph.sh era "天宝十四载"      # 年号 → 公元纪年
#
# 只读、无鉴权；BASE 可用 CNKGRAPH_BASE 覆盖（默认 https://open.cnkgraph.com）。
#
# find 的关键词必须 2-6 字（本脚本硬拦 >8 字：KEYWORD_TOO_LONG exit 1，
# 因为超长关键词会 404，把规矩钉在工具层而不是靠提示词）。
#
# 失败约定：网络失败 → CNKGRAPH_UNREACHABLE（exit 2）；
#           HTTP 非 2xx → CNKGRAPH_HTTP_<code>（exit 3，附 body 前 500 字）。
# 注意三态：CNKGRAPH_* 是查询失败，结果为空（found=false）是未命中；
#          未命中不等于不存在，也不构成矛盾。
set -uo pipefail

BASE="${CNKGRAPH_BASE:-https://open.cnkgraph.com}"

usage() {
  cat >&2 <<'EOF'
usage:
  cnkgraph.sh find   "<2-6字关键词>"   # 原文片段（PreviousText/MatchedText/LaterText）
  cnkgraph.sh book   "<书名>"          # 书目命中数
  cnkgraph.sh people "<人名>"          # 人物档案
  cnkgraph.sh era    "<年号纪年>"       # 年号换算
EOF
}

# post <path> <json-body>
post() {
  local path="$1" body="$2" tmp code rc
  tmp="$(mktemp)"
  code="$(curl -s -o "$tmp" -w '%{http_code}' --connect-timeout 5 -m 30 \
    -X POST "${BASE}${path}" \
    -H 'Content-Type: application/json; charset=utf-8' \
    -d "$body")"
  rc=$?
  if [ "$rc" -ne 0 ]; then rm -f "$tmp"; echo "CNKGRAPH_UNREACHABLE curl_exit=${rc}" >&2; return 2; fi
  if [ "${code:0:1}" != "2" ]; then
    echo "CNKGRAPH_HTTP_${code}: $(head -c 500 "$tmp")" >&2
    rm -f "$tmp"
    return 3
  fi
  cat "$tmp"
  rm -f "$tmp"
}

# get <path>
get() {
  local path="$1" tmp code rc
  tmp="$(mktemp)"
  code="$(curl -s -o "$tmp" -w '%{http_code}' --connect-timeout 5 -m 30 "${BASE}${path}")"
  rc=$?
  if [ "$rc" -ne 0 ]; then rm -f "$tmp"; echo "CNKGRAPH_UNREACHABLE curl_exit=${rc}" >&2; return 2; fi
  if [ "${code:0:1}" != "2" ]; then
    echo "CNKGRAPH_HTTP_${code}: $(head -c 500 "$tmp")" >&2
    rm -f "$tmp"
    return 3
  fi
  cat "$tmp"
  rm -f "$tmp"
}

cmd="${1:-}"
shift || true
case "$cmd" in
  find)
    kw="${1:-}"
    [ -z "$kw" ] && { usage; exit 1; }
    n="$(jq -rn --arg k "$kw" '$k|length')"
    if [ "$n" -gt 8 ]; then
      echo "KEYWORD_TOO_LONG: ${kw} (${n} 字 > 8)；请拆成 2-6 字的短关键词分别查" >&2
      exit 1
    fi
    # 裁剪每个片段到 120 字、最多 12 条命中，避免撑爆上下文；书名+卷原样保留。
    post /api/Book/Find "$(jq -cn --arg k "$kw" '{Key:$k,PageNo:0}')" \
      | jq -c --arg k "$kw" '{
          key: $k,
          found: (((.Result // []) | length) > 0),
          hits: [ (.Result // [])[] as $r | ($r.Books // [])[] as $b
                  | ($b.Volumes // [])[] as $v
                  | ($v.Pages // [])[] as $p
                  | {book: $b.Book, volume: $v.Volume,
                     previous: (($p.PreviousText // "")[0:120]),
                     matched: (($p.MatchedText // "")[0:120]),
                     later: (($p.LaterText // "")[0:120])} ],
          shown: ([ (.Result // [])[] as $r | ($r.Books // [])[] as $b
                    | ($b.Volumes // [])[] as $v | ($v.Pages // [])[] ] | length)
        }
      | .hits = .hits[0:12]'
    ;;
  book)
    name="${1:-}"
    [ -z "$name" ] && { usage; exit 1; }
    # 书目命中常上千条：只列前 20，其余用 total 表达，避免撑爆上下文。
    post /api/Book/Search "$(jq -cn --arg n "$name" '$n')" \
      | jq -c --arg n "$name" '{
          key: $n,
          total: (.Count // 0),
          books: [ (.Summary // [])[] as $c | ($c.Books // [])[]
                   | {category: $c.Category, id: .Id, name: .Name, count: .Count} ][0:20]
        }'
    ;;
  people)
    name="${1:-}"
    [ -z "$name" ] && { usage; exit 1; }
    get "/api/People/$(jq -rn --arg n "$name" '$n|@uri')" \
      | jq -c '{
          person: {id: .Person.Profile.Id, name: .Person.Profile.Name,
                   dynasty: .Person.Profile.Dynasty,
                   birth: .Person.Profile.BirthYear, death: .Person.Profile.DeathYear,
                   aliases: [ (.Person.Profile.Aliases // [])[] | .Name ]}
        }'
    ;;
  era)
    era="${1:-}"
    [ -z "$era" ] && { usage; exit 1; }
    get "/api/Calendar/EraYear/$(jq -rn --arg e "$era" '$e|@uri')" \
      | jq -c '{
          ruler: .Name,
          reign: {begin: .GovernBeginTime, end: .GovernEndTime},
          eras: [ (.EraYears // [])[]
                  | {name: .Name, begin: .BeginYear, end: .EndYear, comment: .Comment} ]
        }'
    ;;
  *)
    usage
    exit 1
    ;;
esac
