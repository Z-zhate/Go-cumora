#!/usr/bin/env bash
# dict.sh <词条> — 查本地历史辞典（dict_mock /entry）。
#
#   bash scripts/dict.sh "崔浩"
#   bash scripts/dict.sh "魏书"
#
# Env: DICT_MOCK_URL（默认 http://host.docker.internal:8896），
#      DICT_MOCK_TOKEN（非空则带 Authorization: Bearer <token>）
#
# 失败约定（与 insurance-finance-advisor/scripts/fetch.sh 同一套，三态不可合并）：
#   - 连接失败/拒绝 → MOCK_SERVICE_UNREACHABLE（exit 2）
#   - HTTP 4xx/5xx → MOCK_HTTP_<code>: <body 前 500 字>（exit 3）
#   - 200 → 原样输出 body（body 内 data.found=true|false 才是「收录/未收录」）
#
# 调用方纪律：MOCK_SERVICE_UNREACHABLE/MOCK_HTTP_* 是**查询失败**，
# 不等于「辞典未收录」（found=false）。两者绝不能混写成一件事。
set -u

BASE="${DICT_MOCK_URL:-http://host.docker.internal:8896}"
word="${1:-}"
if [ -z "$word" ]; then
  echo "usage: dict.sh <词条>" >&2
  exit 1
fi

hdr=()
if [ -n "${DICT_MOCK_TOKEN:-}" ]; then
  hdr=(-H "Authorization: Bearer ${DICT_MOCK_TOKEN}")
fi

tmp="$(mktemp)"
code="$(curl -s -o "$tmp" -w '%{http_code}' --connect-timeout 5 -m 20 \
  "${hdr[@]+"${hdr[@]}"}" \
  "${BASE}/entry?word=$(jq -rn --arg w "$word" '$w|@uri')")"
curl_exit=$?

if [ "$curl_exit" -ne 0 ]; then
  rm -f "$tmp"
  echo "MOCK_SERVICE_UNREACHABLE"
  exit 2
fi
if [ "$code" != "200" ]; then
  err="$(head -c 500 "$tmp")"
  rm -f "$tmp"
  echo "MOCK_HTTP_${code}: ${err}"
  exit 3
fi
cat "$tmp"
rm -f "$tmp"
