#!/usr/bin/env bash
# Claude CLI → MiniMax (Anthropic-compatible) smoke test on the local
# k8s/k3s cluster (OrbStack by default).
#
# Usage:
#   bash scripts/test-k8s-claude-minimax.sh
# Env overrides:
#   CGPOOL_KUBECTL_CONTEXT  kubectl context   (default: orbstack)
#   MINIMAX_BASE_URL        anthropic base    (default: https://api.minimaxi.com/anthropic)
#   MINIMAX_MODEL           model id          (default: minimax-m2.5)
#   MINIMAX_API_KEY         subscription key  (default: built-in dev key)
set -euo pipefail

CTX="${CGPOOL_KUBECTL_CONTEXT:-orbstack}"
BASE_URL="${MINIMAX_BASE_URL:-https://api.minimaxi.com/anthropic}"
MODEL="${MINIMAX_MODEL:-minimax-m2.5}"
KEY="${MINIMAX_API_KEY:-sk-cp-Mz0jxDjT1gi94SPryWfBHTZYx332-h9eBGoY_jis8K8blvsCWpg8iRoQLh0EqnfIJm2ooBZHOUAVEkn-3h-ufvYIicVjAcVFUMBP00eVW7QQ012S5t9bEN4}"
NS="default"
POD="claude-minimax-smoke"
MANIFEST="$(dirname "$0")/../server/k8s/claude-minimax-smoke.yaml"

masked() { echo "sk-cp-****${KEY: -6}"; }
echo "[smoke] context=$CTX base=$BASE_URL model=$MODEL key=$(masked)"

# 0) cluster reachable
kubectl --context "$CTX" -n "$NS" get nodes >/dev/null

# 1) pre-flight: direct Anthropic-protocol probe (fails fast on bad key /
#    wrong region / wrong model id before paying pod startup cost).
HTTP_CODE=$(curl -sS -m 20 -o /tmp/minimax-preflight.json -w '%{http_code}' \
  "$BASE_URL/v1/messages" \
  -H "x-api-key: $KEY" \
  -H "anthropic-version: 2023-06-01" \
  -H "content-type: application/json" \
  -d "{\"model\":\"$MODEL\",\"max_tokens\":32,\"messages\":[{\"role\":\"user\",\"content\":\"ping\"}]}" || echo "000")
if [ "$HTTP_CODE" != "200" ]; then
  echo "[smoke] pre-flight FAILED http=$HTTP_CODE body:"; cat /tmp/minimax-preflight.json; echo
  echo "[smoke] hints: 404/域名不通 → MINIMAX_BASE_URL=https://api.minimax.io/anthropic 重试；"
  echo "               model not found → MINIMAX_MODEL='MiniMax-M2.5' 重试。"
  exit 1
fi
echo "[smoke] pre-flight OK"

# 2) idempotent secret (values never echoed)
kubectl --context "$CTX" -n "$NS" create secret generic claude-minimax \
  --from-literal="ANTHROPIC_BASE_URL=$BASE_URL" \
  --from-literal="ANTHROPIC_AUTH_TOKEN=$KEY" \
  --from-literal="ANTHROPIC_API_KEY=$KEY" \
  --from-literal="ANTHROPIC_MODEL=$MODEL" \
  --from-literal="ANTHROPIC_SMALL_FAST_MODEL=$MODEL" \
  --dry-run=client -o yaml | kubectl apply -f - >/dev/null

# 3) fresh pod
kubectl --context "$CTX" -n "$NS" delete pod "$POD" --ignore-not-found >/dev/null
kubectl --context "$CTX" -n "$NS" apply -f "$MANIFEST" >/dev/null

# 4) wait terminal phase (300s cap)
for _ in $(seq 1 60); do
  PHASE=$(kubectl --context "$CTX" -n "$NS" get pod "$POD" -o jsonpath='{.status.phase}' 2>/dev/null || echo Pending)
  case "$PHASE" in
    Succeeded|Failed) break ;;
  esac
  sleep 5
done
echo "[smoke] pod phase=$PHASE"
kubectl --context "$CTX" -n "$NS" logs "$POD" 2>/dev/null | tail -40

if [ "$PHASE" = "Succeeded" ] && kubectl --context "$CTX" -n "$NS" logs "$POD" 2>/dev/null | grep -q SMOKE_PASS; then
  echo "PASS"
else
  echo "[smoke] FAILED — inspect: kubectl --context $CTX -n $NS describe pod $POD"
  exit 1
fi
