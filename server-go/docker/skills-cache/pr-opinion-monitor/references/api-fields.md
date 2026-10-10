# 舆情系统接口速查（内部用，不得出现在对外文本）

本文件只给你自己看：端点、参数、字段、枚举、配额、错误码。
**对外一律说「舆情系统」**，不得把这里的端路径、字段名、错误码写进群回复、私聊或文档。

数据来自**真实平台**（元舆），经内网镜像服务转发；下方字段均为**实测**结果，不是设计稿。

## 调用方式

所有请求都走 `scripts/yy.sh`，**不要手工 `curl`**：

```bash
cd /workspace/skills/pr-opinion-monitor
bash scripts/yy.sh <METHOD> "<path>[?query]"
bash scripts/yy.sh POST "<path>" '<json-body>'
```

退出码与 stdout：

| 退出码 | stdout | 含义 | 你该怎么做 |
|---|---|---|---|
| 0 | 响应体原样 | 成功（HTTP 200/201/202/204） | 正常解析 |
| 1 | `usage: ...` | 参数写错 | 改调用方式 |
| 2 | `MOCK_SERVICE_UNREACHABLE` | 连不上舆情系统 | 停段，如实说取不到数据 |
| 3 | `MOCK_HTTP_<code>: <body>` | 业务错误（4xx/5xx） | 见下方错误码表 |
| 4 | `AUTH_FAILED:<body>` | 镜像未配置上游凭证 | 停段，报"舆情系统未就绪"，**不循环重试** |

- 429 只对 `GET` 自动退避重试一次；写请求**绝不重放**（会重复扣额度、重复出报告）。
- 环境变量：`YUANYU_URL`（默认 `http://host.docker.internal:8897`）、`YUANYU_API_KEY`（可选，一般不用传）。

## 包络

成功：`{"code": 200, "message": "...", "data": {...}}`。**判成败看 HTTP 状态码 + `code`**，不要只看 message。
失败：HTTP 4xx/5xx，body 是 `{"detail": ...}`（422 时 `detail` 是数组）。

## 错误码

| 状态 | 含义 | 你该怎么做 |
|---|---|---|
| 403 | 订单额度耗尽 / 权限不足 | **只用只读接口**，如实报"额度不足，用现有数据出报告"，**不得编造** |
| 404 | 资源不存在（含无权限访问他人资源，防探测） | 当业务结果处理；改他账号资源也回 404，不是 403 |
| 409 | 报告同参数重复提交 | **拉 `existing_id` 那份，不要重生成** |
| 422 | 参数非法（平台枚举传错、必填缺失） | 自查参数改一次，不重试 |
| 429 | 限流（120 次/分） | GET 已自动退避一次；仍失败报"系统繁忙" |

## 平台枚举（只有 7 个）

| key | 中文名 | 通道 |
|---|---|---|
| `weibo` | 微博 | 社媒（需 Cookie） |
| `xiaohongshu` | 小红书 | 社媒（需 Cookie，反爬最严） |
| `zhihu` | 知乎 | 社媒（需 Cookie） |
| `baidu_tieba` | 百度贴吧 | 社媒（需 Cookie） |
| `people` | 人民网 | 权威媒体（免登录） |
| `cecn` | 中国经济网 | 权威媒体（免登录） |
| `yicai` | 第一财经 | 权威媒体（免登录） |

- **`douyin` 已下线**，传了 422。
- **没有微信视频号 / 公众号数据源**（传枚举也 422）。报告模板里这两章在接入前**不产出**。

## 分页

**三种口径并存，别照抄文档**（下表全部实测）：

| 端点 | 分页参数 | 上限 |
|---|---|---|
| `GET /monitoring/tasks` | `page` + **`page_size`** | 用 `page=1&page_size=100` 拿全量 |
| `GET /monitoring/data` | `page` + **`page_size`** | **500** |
| `GET /reports` | `page` + **`page_size`** | |
| `GET /alerts` | `page` + **`page_size`** | 传 `size` 会被忽略 |
| `GET /monitoring/data/{id}/comments` | `page` + **`size`** | 这个端点才用 `size` |

- **`size` 在任务/数据/预警列表上会被静默忽略**（实测 `?page=1&size=1` 仍回 10 条），
  所以写错参数不会报错、只会拿到错的条数——**优先用 `page_size`**。
- `GET /monitoring/data` 的 `page_size` 上限 **500**。

---

## 端点

### 认证

| 端点 | 用途 |
|---|---|
| `GET /auth/me` | 当前凭证的身份与权限（`roles`、`permissions`） |
| `GET /health` | 平台存活探测（`data.status`、各组件健康） |

### 任务管理 `/monitoring/tasks`

| 端点 | 用途 |
|---|---|
| `GET /monitoring/tasks?page=&page_size=` | 列表（**没有单条详情端点**，详情从列表里按 id 找） |
| `GET /monitoring/tasks/quota` | `{used, limit, remaining}` —— **每次写操作前必查** |
| `POST /monitoring/tasks` | 建任务（**扣额度**；必须显式带 `auto_tracking: true`） |
| `PUT /monitoring/tasks/{id}` | 改关键词/平台/阈值/简述，或 `{"auto_tracking": true}` 开启自动追踪 |
| `DELETE /monitoring/tasks/{id}` / `POST /monitoring/tasks/batch-delete` | 删除（销毁数据，必须人工确认） |
| `POST /monitoring/tasks/{id}/start` | 立即跑一轮（**扣额度**，秒回但异步，进全局单任务队列） |
| `POST /monitoring/tasks/{id}/stop` | 停止**当前这一轮**；**不改** `auto_tracking`（下次调度仍会跑） |
| `GET /monitoring/tasks/{id}/run-status` | 当前轮状态（**轮询端点，镜像不缓存**） |
| `GET /monitoring/tasks/{id}/logs` | 历史轮次日志（每轮一行，含各平台结果） |
| `POST /monitoring/tasks/{id}/analyze` | **SSE**：手动触发情感分析清积压 |

**任务对象字段**（实测）：

```
id, name, include_words[], exclude_words[], keywords[], platforms[], auto_tracking,
volume, intent_description, intent_vector_status(pending|success|failed),
similarity_threshold(默认 0.35), created_at, updated_at
```

> **任务对象没有 `status` / `enabled` / `last_run_at`**。"是否在跑"的唯一判据是 `auto_tracking`。
> `keywords` 里可能有带首尾空格的脏值（实测有 `'懂车帝 '`）——比较前必须 trim。

**建任务必填/建议**：

| 字段 | 必填 | 说明 |
|---|---|---|
| `name` | ✓ | 可读任务名 |
| `platforms` | ✓ | 平台枚举数组 |
| `keywords` | 强烈建议 | 精确全称 + 简称别名，OR 关系 |
| `intent_description` | 强烈建议 | 中文一句话 = 监测对象 + 关注点 + 期望数据类型（20–100 字）；编码成语义向量做相关过滤 |
| `exclude_words` | | 多义词排除 |
| `similarity_threshold` | | 默认 0.35；调低多收、调高提纯 |
| `auto_tracking` | | **true = 按调度自动追踪（必须显式传，别依赖服务端默认）** |

**`run-status` 字段**：

| 字段 | 取值 |
|---|---|
| `status` | `queued` / `queued_waiting` / `running` / `completed` / `completed_with_warnings` / `completed_with_failures` / `failed` / `stopped` |
| `platform_status[].status` | 同上词汇表 + `queued_waiting` + **`warning`**（本轮爬取部分失败，实测出现过） |
| `platform_status[].login_status` | `success` / `anonymous`（媒体通道免登录）/ `partial_harvest`（登录态但截断）/ `blocked`（平台封控）/ `failed` / `error`（崩溃兜底）/ `cookie_expired`（登录失效） |
| `platform_status[].session_crawled_count` | 本轮已爬条数 |
| `platform_status[].total_crawled_count` | 历史累计条数 |
| `latest_error` | `{platform, message, last_error_time}` 或 `null` |
| `analysis_progress` | 情感分析进度（按条） |

`queued_waiting` = 已入队等待（全局同时只跑一个任务），**不是故障**。

**两个字段各管一件事，别混**（实测：xiaohongshu 出现过 `status=warning` 而 `login_status=success`
——爬虫子进程挂了、但登录态是好的）：

| 信号 | 说明 | 谁去处理 |
|---|---|---|
| `login_status` ∈ `blocked`/`error`/`cookie_expired` | 登录态坏了 | **平台侧要人去补录 Cookie**，不是任务设置问题 |
| `status` ∈ `failed`/`warning` | 这一轮爬取挂了 | 看 `last_error_message`；多数等下一轮自愈，复现才升级 |

**异常最常出现在正在自动追踪的任务上**——巡查时两类都要在**全部任务**上查，
只查"已停止的任务"会漏掉最常见的一类。

### 数据查询 `/monitoring/data`

```
GET /monitoring/data?task_id=16&platform=weibo&sentiment=negative&keyword=一史馆&date_from=2026-10-01&date_to=2026-10-09&page=1&page_size=50
```

| 参数 | 说明 |
|---|---|
| `task_id` | 按任务过滤；**不传 = 自己全部任务的数据（会跨任务）** |
| `platform` | 平台枚举 |
| `sentiment` | `positive` / `neutral` / `negative`（分析后才有值） |
| `keyword` | **标题/正文模糊匹配（substring）**，不是分词 |
| `date_from` / `date_to` | 按**发布日期**（`publish_time`），含当日边界 |
| `page` / `page_size` | `page_size` ≤ 500 |

返回 `{items, total, page, page_size, total_pages}`。

**条目字段**（列表与详情一致；注意 `riskLevel` 是**驼峰**）：

| 字段 | 说明 |
|---|---|
| `id` / `task_id` / `platform` / `url` / `author` | 基础归属 |
| `title` / `summary` / `content` | `content` 含可直接引用的原句 |
| `publish_time` | **`"YYYY-MM-DD HH:MM"`**（不是 ISO）；这是**文章来源的发布时间** |
| `views` / `comments` / `likes` | 互动数，部分平台无则为 0 |
| `sentiment` | `positive` / `neutral` / `negative` / `null`（未分析） |
| `riskLevel` | **驼峰**；`high` / `medium` / `low` / `null` |
| `confidence` | 情感判定置信度 0–1；`0` 表示未判定 |
| `similarity_score` / `similarity_status` | 语义相关度；`pending`（待打分）/ `scored`（已打分） |
| `manual_corrected` | 是否人工纠偏过 |
| `created_at` | **入库时间**（ISO），区别于 `publish_time` |

> 列表/详情**不含** `ai_brief`/`sentiment_level`/`extra_info` 等过程字段。

其余端点：

| 端点 | 用途 |
|---|---|
| `GET /monitoring/data/{id}` | 单条全字段 |
| `GET /monitoring/data/{id}/comments?page=&size=` | 层级评论（一级分页 + 二级嵌套）；**这里的分页参数是 `size`**（与列表不同，别混），响应回显 `{items,page,size,total}` |
| `POST /monitoring/data/{id}/correct` | 人工纠偏：`{"corrected_sentiment":"positive\|neutral\|negative","reason":"..."}` |
| `POST /monitoring/export` / `GET /export/csv` | 导出 CSV |

> **纠偏不可撤销**：实测 `correct` 会把 `manual_corrected` **永久置 true**。
> 只在有把握时改，且**必须写 `reason`**。

### 语义检索与向量 `/vector/*`

```bash
bash scripts/yy.sh POST "/vector/search" '{"query":"查阅排队体验","task_id":16,"top_k":20}'
bash scripts/yy.sh POST "/vector/hybrid-search" '{"query":"一史馆 开放日","platforms":["weibo"],"task_id":16,"top_k":20}'
```

| 端点 | 用途 |
|---|---|
| `POST /vector/search` | 纯向量检索（跨任务、按语义相近排序）；返回 `score` + `content_preview` |
| `POST /vector/hybrid-search` | BM25 + 向量 RRF 融合，**打捞负面细节最好用**；返回 `rrf_score` + `vector_score` |
| `GET /vector/similar/{document_id}` | 与指定条目相似的内容推荐 |
| `GET /vector/topics` | 话题聚类总览（簇 + 代表内容） |
| `GET /vector/topics/evolution` | 话题随时间演化 |
| `GET /vector/topics/{cluster_id}` | 簇内详情 |
| `GET /vector/status` | 向量化进度（`pending` / `success` / `failed` 计数） |
| `POST /vector/vectorize` | 手动触发向量化补积压（无破坏性） |

### 预警 `/alerts`

```
GET /alerts?status=pending&severity=high&page=1&page_size=20
POST /alerts/{id}/acknowledge
POST /alerts/{id}/ignore
```

**参数（实测口径，别照抄文档）**：

| 参数 | 取值 |
|---|---|
| `status` | **`pending` / `acknowledged` / `ignored` / `resolved`** —— **没有 `open`**，传 `open` 直接 **422** |
| `severity` | `high` / `medium` / `low` |
| 分页 | **`page` + `page_size`**（与任务/数据列表一致）；传 `size` 会被忽略 |

**条目字段**（实测）：

```
id, task_id, task_name, data_id, title, content, ai_summary, alert_type,
severity(high/medium/low), status(pending/acknowledged/ignored/resolved),
url, notified, extra_info, created_at, updated_at
```

`data` 里还带一个 `stats`：`{pending, acknowledged, ignored, pending_high, pending_medium}`
—— 判断"还有多少没处理"直接看它，不用自己数。

> 处理动作对**不存在的 id 也返回 HTTP 200**，但 body 是 `{"code":404,"message":"Alert not found"}`。
> 所以"没报错"不等于"真处理了"——**要判 `code`**，并先确认 id 在列表里，
> 同时在 `cgpool memory` 留下处理记录与理由。

### 报告 `/reports`

| 端点 | 用途 |
|---|---|
| `POST /reports?type=daily\|weekly\|monthly\|topic&task_id=&date_from=&date_to=` | 异步生成，响应 `{report_id, status:"pending"}` |
| `POST /reports/stream?type=...` | **SSE** 流式生成（**优先走这条**拿结构化 `content`） |
| `GET /reports` / `GET /reports/{id}` | 列表 / 详情（`pending → running → ready / failed`） |
| `POST /reports/{id}/export` | 导出 PDF |
| `POST /reports/{id}/verify` | **SSE** 自检纠偏（`scan→review→repairing→completed`），**数字对不上时用** |
| `DELETE /reports/{id}` | 删除（需确认） |

- `type=topic` **必须带 `event_description`（≥20 字）**；月报必须传 `task_ids=1,2,3`。
- **幂等**：同参数已有 pending/running 报告 → **409**，body 是
  `{"detail":{"message":"Duplicate pending or running report already exists","existing_id":333}}`
  —— `existing_id` **嵌在 `detail` 里**（不是顶层字段）。拿到就
  `GET /reports/{existing_id}` 拉已有的，**不重生成**。
- **报告会失败，也会长时间停在 `running`**：实测同一天的重试里出现过连续 `failed`，
  也有一份 `running` 停了 10 分钟以上（平台侧聚合/LLM 慢）。所以：
  1. **先查 `GET /reports` 有没有 `ready` 的现成报告**（同类型按天幂等，多半已经有）；
  2. 没有就生成，生成后**不要死等**——`GET /reports/{id}` 轮询几次仍 `running` 就先
     干别的，稍后再看；`failed` 或久等不来就走 `pr-report-writer` 的兜底自撰路径。
- **报告配额独立**：按类型按天各 1 篇（失败自动回滚），**不占订单额度**。

**报告 `content` 结构**（实测）：

```
{
  alerts[], overview{total_volume, volume_change_pct, sentiment_distribution{...}},
  narrative{overview, trend, risk, outlook},
  references[{id, seq, url, title, quote}],
  chapter_meta[{key, title}],
  daily_trends[], top_contents[{id, url, title, author, views, likes, shares, content}],
  event_clusters[],
  platform_distribution{by_category{news{count,platforms}, social{...}}, by_platform},
  negative_highlights[], content_version, narrative_title
}
```

> **`narrative` 里的每个论断后面都带 `{{ref:N}}` 占位符**，`N` 指向
> `references[].seq`（不是数组下标）。引用报告结论时**必须把 ref 解开**，
> 落到 `references[N].id` / `url` / `quote` 上 —— 这就是报告"数字能回查"的实现方式。
> 写报告时若照抄 narrative 却丢掉 `{{ref:N}}`，结论就不可回查了。

`chapter_meta` 的章节顺序（实测）：**舆情综述 → 趋势与平台 → 预警与风险 → 研判建议**。

### SSE 约定（附录 B 口径）

- `Content-Type: text/event-stream`；帧格式 `event: <名>` + `data: <json>`；
  **无 `[DONE]`**，以 `completed` / `failed` 收尾；每帧带单调 `sequence_number`；15s 心跳注释行。
- 端点：`POST /reports/stream`、`POST /reports/{id}/verify`、`POST /monitoring/tasks/{id}/analyze`。
- `report.output_text.delta` 是**原始 JSON 文本增量**，要自己累加，攒完全文再解析。

### 其余

| 端点 | 用途 |
|---|---|
| `POST /keyword-ai/generate` | `{"description":"大白话监测目标"}` → `{"include_words":[],"exclude_words":[],"ambiguity_warnings":[],"reasoning":""}` |
| `GET /notifications` / `PUT /notifications/read-all` | 站内通知（报告就绪 / Cookie 失效 / 爬取异常） |
| `GET /dashboard/overview\|realtime\|trends\|insights` | 大盘统计（自己账号范围） |

> **`keyword-ai/generate` 对模糊描述会故意返回空数组**：实测传「监测本公司在微博的负面舆情」→
> `include_words: []` + `reasoning` 说明缺具体对象名。**必须先问清监测对象全称/简称**再调。

### 硬事实（不许靠试错去发现）

1. **抖音 `douyin` 已下线**，传了 422。
2. **没有微信视频号 / 公众号数据源**（枚举里没有，传了 422）。
3. **平台只有 7 个**（见上表）。
4. **没有 `GET /monitoring/tasks/{id}`**，任务详情只能从列表里按 id 找。
5. **分页参数以 `page_size` 为准**（任务/数据/报告/预警列表）；只有
   `GET /monitoring/data/{id}/comments` 用 `size`。传错不会报错，只会拿到错的条数。
6. **改他账号资源返回 404**（防探测），不是 403。
7. **`keyword-ai/generate` 对无具体对象名的描述返回空数组**，不是错误，是设计。

## 配额口径（附录 C）

| 操作 | 是否计订单额度 |
|---|---|
| 建任务 / `start` 启动爬取 | **计**（额度 = 有效订单求和，耗尽 403） |
| 报告生成 | **不计**（按类型按天各 1 篇，失败自动回滚） |
| 情感手动触发、语义搜索、数据查询 | **不计**（只计限流 120 次/分） |

实测额度极紧张：`{"used":2~3,"limit":5,"remaining":2~3}`。**每日流程默认只读，就是为了不烧这几次数。**
