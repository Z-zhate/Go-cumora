#!/usr/bin/env bash
# hot.sh [source|all] [--limit N] [--json] — 拉取中文热搜榜并归一化。
#
#   bash scripts/hot.sh all --limit 3
#   bash scripts/hot.sh weibo --json
#   bash scripts/hot.sh tieba
#
# Env: XXAPI_KEY (required，请求头 key: <KEY>)，XXAPI_BASE（默认 https://v2.xxapi.cn）
#
# 归一化字段（每源一致）：source,rank,title,heat,url,desc
# 热度一律字符串（微博/百度是「306万」这类，抖音是整数），只用于展示排序，
# 不做数值比较。
#
# 失败约定（逐源失败不致命，不吞错）：
#   HOT_SOURCE_ERROR <source> <code|http_N|unreachable> <msg>  → stderr，继续跑其它源
#   全部源失败 → exit 2；至少一个成功 → exit 0
#
# ⚠️ 鉴权必须走请求头 `key: <KEY>`；query 形式（?key=）对 tiebahot 会返回 code -8。
#    错误码 -11 = 该接口需绑定手机号后才可使用（账号档位不足，如实上报，不是「无结果」）。
set -uo pipefail

BASE="${XXAPI_BASE:-https://v2.xxapi.cn}"
: "${XXAPI_KEY:?XXAPI_KEY not set}"

SOURCE="all"
LIMIT=0
JSON=0

usage() {
  cat >&2 <<'EOF'
usage: hot.sh [weibo|baidu|bilibili|douyin|tieba|all] [--limit N] [--json]
  env: XXAPI_KEY (required), XXAPI_BASE (default https://v2.xxapi.cn)
EOF
}

while [ $# -gt 0 ]; do
  case "$1" in
    --json) JSON=1; shift ;;
    --limit) LIMIT="${2:-0}"; shift 2 ;;
    --limit=*) LIMIT="${1#--limit=}"; shift ;;
    -h|--help) usage; exit 0 ;;
    -*) echo "unknown flag: $1" >&2; usage; exit 1 ;;
    *) SOURCE="$1"; shift ;;
  esac
done

case "$SOURCE" in
  weibo|baidu|bilibili|douyin|tieba|all) ;;
  *) echo "unknown source: $SOURCE" >&2; usage; exit 1 ;;
esac

case "$LIMIT" in
  ''|*[!0-9]*) echo "invalid --limit: $LIMIT" >&2; exit 1 ;;
esac

endpoint_of() {
  case "$1" in
    weibo) echo weibohot ;;
    baidu) echo baiduhot ;;
    bilibili) echo bilibilihot ;;
    douyin) echo douyinhot ;;
    tieba) echo tiebahot ;;
  esac
}

# normalize <source> <raw json> → normalized JSON array on stdout
normalize() {
  case "$1" in
    weibo)
      jq -c '[.data[] | {source:"weibo", rank:.index, title:.title,
                          heat:(.hot // "" | tostring), url:(.url // ""), desc:""}]' ;;
    baidu)
      jq -c '[.data[] | {source:"baidu", rank:.index, title:.title,
                          heat:(.hot // "" | tostring), url:(.url // ""), desc:(.desc // "")}]' ;;
    bilibili)
      jq -c '[.data | to_entries[] | {source:"bilibili", rank:(.key + 1), title:.value,
                                      heat:"", url:"", desc:""}]' ;;
    douyin)
      jq -c '[.data[] | {source:"douyin", rank:.position, title:.word,
                          heat:(.hot_value // "" | tostring), url:"", desc:""}]' ;;
    tieba)
      jq -c '[.data[] | {source:"tieba", rank:.idx_num, title:.topic_name,
                          heat:(.discuss_num // "" | tostring), url:(.topic_url // ""),
                          desc:((.topic_desc // "") as $d | if $d == "" then (.abstract // "") else $d end)}]' ;;
  esac
}

# fetch <source> <outfile> — 0 on success, 1 on failure (stderr carries the reason)
fetch() {
  local src="$1" out="$2" ep code rc rest
  ep="$(endpoint_of "$src")"
  local tmp
  tmp="$(mktemp)"

  code="$(curl -s -o "$tmp" -w '%{http_code}' --connect-timeout 5 -m 20 \
    -H "key: ${XXAPI_KEY}" "${BASE}/api/${ep}")"
  rc=$?
  if [ "$rc" -ne 0 ]; then
    rm -f "$tmp"
    echo "HOT_SOURCE_ERROR ${src} unreachable curl_exit=${rc}" >&2
    return 1
  fi
  if [ "$code" != "200" ]; then
    echo "HOT_SOURCE_ERROR ${src} http_${code} $(head -c 200 "$tmp")" >&2
    rm -f "$tmp"
    return 1
  fi

  # 信封层错误码：-8 缺 Key / -11 档位不足。必须如实上报，不能伪装成「无结果」。
  rest="$(jq -r 'if (.code|type) == "number" then .code else 200 end' "$tmp" 2>/dev/null)"
  if [ "${rest:-200}" != "200" ]; then
    echo "HOT_SOURCE_ERROR ${src} ${rest} $(jq -r '.msg // ""' "$tmp" 2>/dev/null)" >&2
    rm -f "$tmp"
    return 1
  fi

  if ! normalize "$src" <"$tmp" >"$out" 2>/dev/null; then
    echo "HOT_SOURCE_ERROR ${src} bad_payload $(head -c 200 "$tmp")" >&2
    rm -f "$tmp"
    return 1
  fi
  rm -f "$tmp"
  return 0
}

outdir="$(mktemp -d)"
trap 'rm -rf "$outdir"' EXIT

if [ "$SOURCE" = "all" ]; then
  sources="weibo baidu bilibili douyin tieba"
else
  sources="$SOURCE"
fi

ok=0
total=0
for src in $sources; do
  total=$((total + 1))
  if fetch "$src" "$outdir/$src.json"; then ok=$((ok + 1)); fi
done

if [ "$ok" -eq 0 ]; then
  echo "HOT_ALL_SOURCES_FAILED (${total} attempted)" >&2
  exit 2
fi

files=""
for src in $sources; do
  [ -f "$outdir/$src.json" ] && files="$files $outdir/$src.json"
done

# --limit 是**每源**上限（不是合并后总数），否则 all 会把后四个源整段吃掉。
if [ "$JSON" -eq 1 ]; then
  # shellcheck disable=SC2086
  jq -cs --argjson lim "$LIMIT" 'add // [] | group_by(.source)
    | map(if $lim > 0 then .[0:$lim] else . end) | add // []' $files
else
  # shellcheck disable=SC2086
  jq -crs --argjson lim "$LIMIT" 'add // [] | group_by(.source)
    | map(if $lim > 0 then .[0:$lim] else . end) | add // []
    | .[] | "\(.source) \(.rank) \(.title) [\(.heat)]"' $files
fi
