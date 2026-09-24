#!/usr/bin/env bash
# products.sh <endpoint-path> — call the product_mock service.
#   bash products.sh "/products?query=%E7%BC%96%E8%BE%91&page_size=10"
#   bash products.sh "/products/compare?ids=AG-ED-001,AG-TR-001"
#   bash products.sh "/cases?industry=%E5%87%BA%E7%89%88%E4%BC%A0%E5%AA%92"
#   bash products.sh "/kb?product_id=AG-TR-001"
# Env: PRODUCT_MOCK_URL (default http://host.docker.internal:8895)
# Failure: prints MOCK_SERVICE_UNREACHABLE to stdout and exits 2.
set -u

BASE="${PRODUCT_MOCK_URL:-http://host.docker.internal:8895}"
path="${1:-}"
if [ -z "$path" ]; then
  echo "usage: products.sh <endpoint-path>" >&2
  exit 1
fi

resp="$(curl -sf "${BASE}${path}")"
if [ $? -ne 0 ]; then
  echo "MOCK_SERVICE_UNREACHABLE"
  exit 2
fi
printf '%s' "$resp"
