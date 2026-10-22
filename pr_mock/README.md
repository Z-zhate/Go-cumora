# pr_mock — 舆情系统镜像服务

**真实舆情分析平台（元舆）HTTP API 的镜像（反向代理）**，不是 mock：
路径、包络（`{code,message,data}`）与错误体（`{"detail":...}`）**1:1 透传**，
不做任何数据伪造。上游不可达时返回 `502`，**不会**回退到假数据。

Go 标准库实现，**无第三方依赖**。

## 为什么需要一层镜像

| 约束 | 镜像如何解决 |
|---|---|
| pod 在 k3s 内需要一个固定 base URL | 镜像给一个内网地址，上游地址只在服务端配 |
| 不该让每个 pod 各持一把真实 key | key 只配在镜像的 `YUANYU_API_KEY`，调用方**不需要**带凭证 |
| 真实平台限流 120 次/分 | GET 结果按 TTL 缓存；读请求遇 429 退避重试一次 |
| 写操作吃订单额度（建任务/启动爬取） | 写请求**不重试**（避免重复扣额度），并原样回 429 |
| 报告是 SSE 长流 | 三个流式端点**逐帧透传**，不缓冲、不缓存 |

## 启动

```bash
cd pr_mock
YUANYU_API_KEY=yqk_... go run .                       # 默认 -addr :8897
YUANYU_API_KEY=yqk_... go run . -addr :9000            # 换端口
YUANYU_API_KEY=yqk_... go run . -cache-ttl 0           # 关缓存
YUANYU_API_KEY=yqk_... go run . -cache-ttl 3.0         # 全部 TTL ×3
YUANYU_API_KEY=yqk_... go run . -timeout 60            # 普通请求上游超时 60s
YUANYU_API_KEY=yqk_... go run . -stream-wait 300       # SSE 首字节预算 300s（冷启动出报告要几十秒）
go run . -allow-caller-key                             # 无服务端 key 时转发调用方 token（仅本地调试）
```

未配 `YUANYU_API_KEY` 且未显式 `-allow-caller-key` / `YUANYU_ALLOW_CALLER_KEY=1` 时**启动即失败**
——镜像的存在意义就是持有 key，静默启动只会在生产里变成一片 401。

### 环境变量（flag 优先）

| 变量 | 默认 | 说明 |
|---|---|---|
| `YUANYU_BASE` | `https://aihub.cgpool.com/yuanyu/api/v1` | 上游 base URL |
| `YUANYU_API_KEY` | 空（**必填**） | 上游 API key，`yqk_` 前缀；**不落日志** |
| `YUANYU_CACHE_SCALE` | `1.0` | 全局 TTL 倍数；`0` 关闭缓存 |
| `YUANYU_TIMEOUT_SEC` | `30` | 普通请求上游超时（秒） |
| `YUANYU_STREAM_WAIT_SEC` | `180` | **SSE 首字节预算**（秒）。报告冷启动要在聚合与 LLM 上花几十秒才发第一帧（实测 TTFB≈29s），所以这里比普通超时宽得多；SSE **无总超时**（长报告可以跑几分钟） |
| `YUANYU_ALLOW_CALLER_KEY` | `0` | `1` 时允许转发调用方 `Authorization`（仅在服务端无 key 时生效） |

## 鉴权模型

**镜像自己不鉴权**，也不校验调用方 token；调用方**无需**带 `Authorization`。
带了的也会被忽略（有服务端 key 时），因为转发调用方 token 会把 pod 手里的凭证
用出去、也会把该 header 泄进上游日志。

## 端点

| 方法 + 路径 | 行为 |
|---|---|
| `GET /healthz` | **本地**（不打上游）：`{ok, upstream_base, cache_ttl_sec, cache_scale, cache_entries}` |
| `GET /auth/me` | 缓存 60s |
| `GET /monitoring/tasks` | 缓存 30s |
| `POST /monitoring/tasks` / `PUT|DELETE /monitoring/tasks/{id}` / `POST /monitoring/tasks/batch-delete` | 透传；成功后失效 `/monitoring/tasks` 缓存 |
| `GET /monitoring/tasks/quota` | 缓存 30s |
| `POST /monitoring/tasks/{id}/start` | 透传；**失效 tasks 缓存**（start 扣额度，缓存的 quota 读数必须作废） |
| `POST /monitoring/tasks/{id}/stop` | 透传 |
| `GET /monitoring/tasks/{id}/run-status` | **不缓存**（轮询端点，必须反映当前轮次） |
| `GET /monitoring/tasks/{id}/logs` | 缓存 60s |
| `POST /monitoring/tasks/{id}/analyze` | **SSE 透传** |
| `GET /monitoring/data` | 缓存 30s（按完整 query 串做 key） |
| `GET /monitoring/data/{id}` | 缓存 120s |
| `GET /monitoring/data/{id}/comments` | 缓存 120s |
| `POST /monitoring/data/{id}/correct` | 透传；失效 `/monitoring/data` |
| `POST /monitoring/export` / `GET /export/csv` | 透传（流/二进制，不缓存） |
| `POST /vector/search`、`/vector/hybrid-search` | 缓存 60s（按 body 做 key） |
| `GET /vector/similar/{id}`、`/vector/topics`、`/vector/topics/evolution`、`/vector/topics/{cluster_id}`、`/vector/status` | 缓存 60s |
| `POST /vector/vectorize` | 透传 |
| `GET /alerts` | 缓存 30s |
| `POST /alerts/{id}/acknowledge`、`/alerts/{id}/ignore` | 透传；失效 `/alerts` |
| `GET /reports`、`/reports/{id}` | 缓存 60s |
| `POST /reports`、`DELETE /reports/{id}`、`POST /reports/{id}/export` | 透传；失效 `/reports` |
| `POST /reports/stream`、`POST /reports/{id}/verify` | **SSE 透传** |
| `GET /dashboard/overview\|realtime\|trends\|insights` | 缓存 60s |
| `GET /screens`、`GET /screens/{id}` | **不缓存**（大屏前端 2s 轮询，必须反映当前指令） |
| `POST /screens/{id}/show` | 透传；**失效 `/screens` 缓存**（读无缓存，失效保两个读口径一致） |
| `GET /monitoring/tasks/{id}/crawl-live`、`GET /monitoring/tasks/{id}/sentiment-live` | **不缓存**（任务 live 轮询） |
| `POST /keyword-ai/generate` | 缓存 300s（同 body） |

未列出的路径返回 Go `ServeMux` 的 404 —— 镜像只暴露上面这张表。

### 缓存口径

- key = `method + 转义路径 + 排序后的 query + body 的 sha256 前 8 字节`。
  query 排序意味着 `?b=2&a=1` 与 `?a=1&b=2` 共用一条；不同 query 串**不**共用。
- 只缓存 **HTTP 200 且 body 能解析出 `code == 200`** 的响应。4xx/5xx、
  `{"detail":...}`、以及 HTTP 200 但 `code != 200` 的业务失败，**一律不缓存**。
- 命中时响应头带 `X-Yuanyu-Cache: hit`；未命中（且该路由可缓存）带 `miss`；
  不可缓存的路由（run-status、SSE）不带该头。
- 容量 256 条，精确 LRU；TTL 到期在**读取时**惰性驱逐（无后台清扫）。
- 写操作只在**成功**（2xx）后失效自己那组缓存；422 之类的失败不动缓存。

### 429 / 5xx / 不可达

| 情况 | 行为 |
|---|---|
| 读请求收到 `429` | 按 `Retry-After`（缺省 1s，上限 10s）退避，**重试一次** |
| 写请求收到 `429` | **不重试**，原样回 429 + 上游 body |
| 上游 `4xx`/`5xx` | 状态码与 body **原样透传**（错误细节都在 body 里） |
| 上游不可达 / DNS 失败 | `502 {"detail":"upstream unreachable"}` |
| 上游超时（普通请求或 SSE 首字节） | `504 {"detail":"upstream timeout"}` |
| 无 key 且未开 `-allow-caller-key` | `401 {"detail":"upstream api key not configured"}` |
| 请求体超过 8 MiB | `413 {"detail":"request body too large"}` |

## 调用示例

```bash
S=http://127.0.0.1:8897

curl -s $S/healthz | jq -c .
curl -s "$S/monitoring/tasks?page=1&page_size=3" | jq -c '{code, n: (.data.items|length)}'
curl -s "$S/monitoring/data?page=1&page_size=2" | jq -c '.data.items[0] | keys'
curl -s "$S/monitoring/tasks/quota" | jq -c .data

# 二次请求命中缓存
curl -s -D- -o /dev/null "$S/monitoring/data?page=1&page_size=2" | grep -i x-yuanyu-cache

# SSE 报表流（逐帧到达，不要缓冲）
curl -sN -X POST "$S/reports/stream?type=daily&task_id=16&date_from=2026-10-08T00:00:00&date_to=2026-10-08T23:59:59"
```

**分页参数是 `page_size`，不是 `size`**（上游忽略 `size`）。平台枚举只有 7 个：
`weibo`/`xiaohongshu`/`zhihu`/`baidu_tieba`/`people`/`cecn`/`yicai`；`douyin` 已下线（传 422）。

## 测试

```bash
cd pr_mock && GOTOOLCHAIN=auto go test ./... -count=1
```

用 `httptest` 假上游覆盖：路径/包络/请求体透传、服务端 key 覆盖调用方 header、
GET 缓存 miss→hit 与 query 排序、run-status 不缓存、失败响应不缓存、
读重试一次 / 写不重试 429、502/504/401 错误映射、SSE 逐帧透传与流式错误体、
写成功后失效缓存、失败写不动缓存、LRU 淘汰、惰性过期、前缀失效边界。

## 与真实平台的差异

**只有一处**：`GET /healthz` 是镜像自己的（上游没有这个路径，平台的存活探测是 `GET /health`）。
其余路径与语义完全一致。
