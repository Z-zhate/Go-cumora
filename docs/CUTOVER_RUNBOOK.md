# Go 迁移 — 切流 Runbook(阶段 5)

> 目标:将生产流量从 Node `server/` 平滑切换到 Go `server-go/cmd/server`,
> 期间零 agent 静默、零消息丢失、可随时回退。
> 前置:P0/P1 全部落地、`go test ./... -count=1` 12 包全绿、`go vet` 干净。

## 0. 前置检查(每个环境)

```bash
cd /home/cuczhangyi/workspace/go-cumora-dev_go/server-go
GOTOOLCHAIN=auto go build ./... && GOTOOLCHAIN=auto go test ./... -count=1
GOTOOLCHAIN=auto go vet ./...
# 冒烟:启动后 curl 关键端点
GOTOOLCHAIN=auto go run ./cmd/server -addr :8787 &
curl -s localhost:8787/livez          # {"ok":true}
curl -s localhost:8787/health         # {"ok":true}
curl -s localhost:8787/public/signup-config
curl -s "localhost:8787/og?url=https://example.com"   # title/description 提取
```

## 1. 环境变量(Go server)

| 变量 | 默认 | 说明 |
|---|---|---|
| `ADDR` | `:8787` | 监听地址 |
| `MIGRATE_DATABASE_URL` | `postgres://root:root@192.168.10.241:5432/cumora_poc` | 生产 DSN |
| `REDIS_URL` | `redis://:redis6379@192.168.10.241:6379/0` | Redis |
| `RUNTIME_JWT_SECRET` | — | agent runtime JWT 密钥(必须与 BYOA/pod 一致) |
| `EMAIL_INBOUND_HMAC_SECRET` | — | 入站邮件 webhook HMAC |
| `GOOGLE_CLIENT_ID/SECRET`、`GITHUB_CLIENT_ID/SECRET` | — | OAuth |
| `R2_ACCOUNT_ID/ACCESS_KEY_ID/SECRET_ACCESS_KEY/BUCKET` | — | R2 presign(未设→local 模式 501) |
| `RESEND_API_KEY` | — | 邮件出站(未设→mock sent) |

## 2. 双跑(shadow)

1. 起 Go server 指向**同一** DB/Redis,监听不同端口(如 `:8788`)。
2. Node 版照常服务;Go 版只读验证:
   - `/livez` `/health` 探活
   - 手动 API 冒烟(登录、会话列表、发消息、看板、日历、轮询)
   - 观察 worker 日志(rollup/email-retry/poll-expiry/db-gc)无错误
3. 对比 `llm_calls` / `messages` 关键表行数与 Node 侧一致(双跑对比 §8.2)。

## 3. 灰度(内部公司)

1. 前端/网关按 `x-company-id` 白名单把内部公司流量指向 Go 端口。
2. 观察 24-48h:
   - 无 agent 静默(observability 页面 `runs`/`triage`/`llm-spend` 有数据)
   - 无消息重复(会话消息序列连续)
   - 入站邮件 webhook 正常(重放同一 Message-ID 去重)
   - shipping/calendar/poll worker 正常
3. 异常即回退(见 §5)。

## 4. 全量切流

1. 网关切全部流量到 Go server。
2. Node 版保留为 standby(不启 scheduler/worker,只留 API 兜底)。
3. 观察 7 天:
   - `llm_calls` rollup 持续
   - `/metrics`(带 token)指标正常
   - BYOA daemon 真机配对 → wake → 回合闭环(`TestBYOADaemonClosedLoop` 生产等价)
   - 性能:p99 不劣于 Node(对比 wrk 基线)

## 5. 回退

- **异常出现时**:网关切回 Node 端口;Go 版停。
- 回退条件:任何 agent 静默 > 30min、消息重复落库、webhook 401 风暴、
  worker 连环错误。
- 双版共用 DB/Redis 保证回退无数据迁移;Go 写的数据 Node 可读(零 schema 变更)。

## 6. 完成后

- Node 版退役;CLI 协议冻结存档(`GO_MIGRATION.md` §6.3)。
- 更新 `GO_HANDOFF_FINAL.md` 标记阶段 5 完成。
