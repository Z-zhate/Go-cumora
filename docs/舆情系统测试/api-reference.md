# 元舆舆情分析平台 API 接口文档

**版本**: v1.0（2026-10-09） **受众**: 技术对接方（自行编排调用，不依赖平台 CLI/skill）
**机器可读契约**: 生产环境自带 Swagger UI 与 openapi.json（见 §1.3），本文件是人读版说明与流程指南，两者口径一致。

---

## 1. 接入方式

### 1.1 Base URL 与认证

```
Base URL:  https://aihub.cgpool.com/yuanyu/api/v1
认证头:    Authorization: Bearer <token>
```

两种凭证，任选其一：

| 方式 | 获取 | 适用 |
|---|---|---|
| **API Key**（推荐对接编排） | 平台「Settings → API Keys」创建，`yqk_` 前缀，**明文只显示一次**，继承创建者账号权限，可吊销 | 服务间长期调用 |
| **JWT** | `POST /auth/login` 用账号密码换（24h 有效，可 refresh） | 临时调试 |

限流 120 次/分，超限 429（退避重试）。写操作（建任务、跑报告）消耗订单额度，额度=有效订单求和，耗尽 403。

### 1.2 响应包络与错误

所有业务端点统一包络：

```json
{ "code": 200, "message": "success", "data": { ... } }
```

- `code=200` 成功，`data` 为业务数据；**判成败看 HTTP 状态码 + code，勿只看 message**。
- 错误：HTTP 4xx/5xx，body `{"detail": "..."}`（422 参数校验时 `detail` 是数组）。
- 关键错误码：`403` 配额/权限不足 · `404` 资源不存在（含无权限访问他人资源，防探测）· `409` 重复提交（报告已有同参数 pending/running，附 `existing_id`）· `422` 参数非法（如平台枚举传错、`douyin` 已下线）· `429` 限流。

### 1.3 交互式文档（推荐日常查契约用）

| 资源 | 地址 |
|---|---|
| Swagger UI（浏览器打开，可在线带凭证试调） | `https://aihub.cgpool.com/yuanyu/docs` |
| openapi.json 本体（57 个公开端点完整契约+示例） | `https://aihub.cgpool.com/yuanyu/openapi.json` |

> openapi 挂在**网关根**上，不是 `/api/v1/openapi.json`。规范顶部 `x-agent-guide` 扩展字段含全部平台约定（平台枚举、配额口径、SSE 协议、字段填写公式）。

---

## 2. 模块地图：这些接口都是干什么的

平台 pipeline：**建任务（监测什么）→ 爬虫采集（多平台）→ 语义过滤（内容跟主题相不相关）→ 情感分析（正负面+风险）→ 预警（负面检出）→ 报告（日报/周报/月报/专题）**。

| 模块 | 端点组 | 用途一句话 |
|---|---|---|
| 认证 | `/auth/*` | 账号密码换 JWT、查当前用户 |
| 任务管理 | `/monitoring/tasks*` | 增删改查监测任务、启停、查运行状态与历史轮次日志 |
| 关键词 AI | `/keyword-ai/generate` | 用大白话描述监测目标，AI 生成关键词/排除词 |
| 数据查询 | `/monitoring/data*` | 按任务/平台/日期/情感翻数据条目，看单条详情与评论，人工纠偏 |
| **语义检索** | `/vector/*` | **两条内容语义相不相关、跨任务语义搜索、相似内容推荐、话题聚类** |
| 情感分析 | `/monitoring/tasks/{id}/analyze` + 数据字段 | 触发/查看逐条情感结果（正面/负面/中性+风险等级+AI 摘要） |
| 预警 | `/alerts*` | 负面/风险内容检出列表，确认/忽略处理 |
| 报告 | `/reports*` | 日/周/月/专题报告生成（异步或 SSE 流式）、导出、质检 |
| 通知 | `/notifications` | 站内信（报告就绪、Cookie 失效、爬取异常等） |
| 导出 | `/export/csv`、`/monitoring/export` | 数据/任务结果落 CSV |

**「语义检测」具体指什么**（平台里三个层面的语义能力）：

1. **相关性过滤**（建任务时编码）：`intent_description`（中文一句话监测意图）被编码成语义向量 `intent_vector`，每条爬回来的内容打分 `similarity_score`（0-1），低于任务阈值 `similarity_threshold`（默认 0.35）的内容标记 `is_relevant=false`、不进情感分析——这是防"苹果水果 vs 苹果公司"这类噪音的第二关（第一关是关键词）。
2. **语义搜索**（查数据时用）：`POST /vector/search` 纯向量检索、`POST /vector/hybrid-search` 关键词+向量混合检索（RRF 融合），支持跨任务、跨平台、时间范围。
3. **相似内容/话题聚类**：`GET /vector/similar/{id}` 找与某条相似的内容；`GET /vector/topics` 看全库话题簇与演化——用于发现"大家在讨论什么子话题"。

---

## 3. 任务管理

### 3.1 建任务 `POST /monitoring/tasks`

```bash
curl -X POST "$BASE/monitoring/tasks" -H "Authorization: Bearer $KEY" \
  -H "Content-Type: application/json" -d '{
    "name": "一史馆舆情监测",
    "platforms": ["weibo", "zhihu", "baidu_tieba", "people", "cecn", "yicai"],
    "keywords": ["一史馆", "一史館"],
    "exclude_words": [],
    "intent_description": "监测公众对一史馆（第一历史档案馆）的讨论，重点关注开放服务、查阅体验、展览活动相关的评价与反馈",
    "similarity_threshold": 0.35,
    "auto_tracking": true
  }'
```

| 字段 | 必填 | 说明 |
|---|---|---|
| `name` | ✓ | 可读的任务名 |
| `platforms` | ✓ | 平台枚举数组：`weibo`/`xiaohongshu`/`zhihu`/`baidu_tieba`（社媒）+ `people`/`cecn`/`yicai`（权威媒体）。`douyin` 已下线，传了 422 |
| `keywords` | 强烈建议 | 精确全称+简称别名，OR 关系；可用 `POST /keyword-ai/generate` 生成 |
| `exclude_words` | | 多义词排除（如"苹果 水果"） |
| `intent_description` | 强烈建议 | **中文一句话 = 监测对象+关注点+期望数据类型**（20-100 字）。写给系统看不是下指令；它编码成语义向量做相关过滤+情感背景，直接决定语义关的精度 |
| `similarity_threshold` | | 相关度阈值 0-1，默认 0.35；调低多收数据、调高提纯 |
| `auto_tracking` | | true=按调度自动追踪（默认行为） |

成功 `data`：`{"id": 12, "name": ..., "platforms": [...], "keywords": [...], "intent_description": ..., "similarity_threshold": 0.35, "intent_vector_status": "pending", ...}`。
`intent_vector_status`: `pending`（待编码）→ `success`/`failed`——向量编码完成后语义过滤才生效。

> `include_words` 是已废弃别名，不要新用（只传它时后端自动映射为 keywords）。

### 3.2 任务列表/详情/改/删

| 端点 | 用途 |
|---|---|
| `GET /monitoring/tasks?page=&size=` | 列表（自己账号的；**无单独的 GET /tasks/{id}，详情从列表取**） |
| `PUT /monitoring/tasks/{id}` | 改关键词/平台/阈值/简述（任务级编辑） |
| `DELETE /monitoring/tasks/{id}` | 删除任务及其数据 |
| `POST /monitoring/tasks/batch-delete` | 批量删 |
| `GET /monitoring/tasks/quota` | 剩余额度/今日已用 |

### 3.3 启动与停止

```bash
POST /monitoring/tasks/{id}/start   # 秒回，任务进队列（全局同时只跑一个任务）
POST /monitoring/tasks/{id}/stop    # 停止当前轮
```

start 响应：`{"task_id":12, "status":"queued", "started_at":"..."}`。**启动是异步的**，立即返回不代表在跑。

### 3.4 查运行状态 `GET /monitoring/tasks/{id}/run-status`（核心轮询端点）

```json
{
  "task_id": 12, "task_name": "一史馆舆情监测", "status": "running",
  "platforms": ["weibo", ...],
  "platform_status": [
    {
      "platform": "weibo", "status": "running",
      "is_logged_in": true, "login_status": "success",
      "session_crawled_count": 120, "total_crawled_count": 5300,
      "started_at": "...", "finished_at": null, "last_error_message": null
    },
    { "platform": "zhihu", "status": "completed", "login_status": "success", ... }
  ],
  "analysis_progress": {"analyzed": 300, "pending": 40},
  "latest_error": { "platform": "xiaohongshu", "message": "...", "last_error_time": "..." }
}
```

| 字段 | 说明 |
|---|---|
| `status` | 任务级：`queued`（排队）/`running`/`completed`/`completed_with_warnings`/`completed_with_failures`/`failed`/`stopped` |
| `platform_status[].status` | 每平台实时：同上词汇表 + `queued_waiting` |
| `login_status` | 该平台登录态：`success`/`anonymous`（媒体通道免登录）/`partial_harvest`（登录态但截断）/`blocked`（平台封控）/`failed`/`error`（崩溃兜底）/`cookie_expired`（登录失效） |
| `session_crawled_count` | 本轮已爬条数（实时） |
| `analysis_progress` | 情感分析进度（按条） |

### 3.5 历史轮次日志 `GET /monitoring/tasks/{id}/logs`

每次运行一行（含按平台的 `platform_results`：每平台 status/登录态/条数/错误/stderr 路径）。看"昨天那轮各平台表现"用这个。

---

## 4. 数据查询（监测结果）

### 4.1 列表 `GET /monitoring/data`

```bash
GET /monitoring/data?task_id=12&platform=weibo&sentiment=negative&date_from=2026-10-01&date_to=2026-10-09&keyword=排队&page=1&page_size=50
```

| 参数 | 说明 |
|---|---|
| `task_id` | 按任务过滤（不传=自己全部任务的数据） |
| `platform` | 平台枚举 |
| `sentiment` | `positive`/`neutral`/`negative`（分析后才有值） |
| `keyword` | 标题/正文模糊 |
| `date_from`/`date_to` | **发布日期**（publish_time，含当日边界） |
| `page`/`page_size` | 分页，page_size ≤ 500 |

`data`：`{"items": [...], "total": 1234, "page": 1, "page_size": 50, "total_pages": 25}`。
**列表与详情的条目字段一致**（服务层精选字典，snake_case 为主；注意 `riskLevel` 是驼峰、`publish_time` 是 `YYYY-MM-DD HH:MM` 格式）：

| 字段 | 说明 |
|---|---|
| `id` / `task_id` / `platform` / `url` / `author` | 基础归属 |
| `title` / `summary` / `content` | 标题/摘要/正文（title 为空时后端用正文兜底） |
| `publish_time` | 发布时间，`"2026-10-09 15:32"` 格式 |
| `views`/`comments`/`likes` | 互动数（部分平台无则 0） |
| **`similarity_score`** / **`similarity_status`** | 语义关结果：`similarity_status` = `pending`（待向量打分）/`scored`（已打分）；≥ 任务阈值才进情感分析 |
| **`sentiment`** | `positive`/`neutral`/`negative`/`none`（未分析） |
| **`riskLevel`** | 风险等级（⚠️ 驼峰命名，与相邻字段不同） |
| **`confidence`** | 情感判定置信度 0-1 |
| `manual_corrected` | 是否人工纠偏过 |
| `created_at` | 入库时间，ISO 格式 |

> 列表/详情**不含** `ai_brief`/`sentiment_level`/`sentiment_status`/`extra_info` 等过程字段（AI 摘要、评论摘引在报告与导出里呈现）。

### 4.2 详情/评论/纠偏/导出

| 端点 | 用途 |
|---|---|
| `GET /monitoring/data/{id}` | 单条全字段 |
| `GET /monitoring/data/{id}/comments?page=&size=` | 该条层级评论（一级分页+二级嵌套） |
| `POST /monitoring/data/{id}/correct` | 人工纠偏情感：`{"corrected_sentiment":"positive\|neutral\|negative","reason":"..."}` |
| `POST /monitoring/export` / `GET /export/csv` | 批量导出 CSV |

---

## 5. 语义检索与向量 `/vector/*`

```bash
# 纯语义搜索（跨任务、按语义相近排序）
POST /vector/search        {"query": "查阅排队体验", "task_id": 12, "top_k": 20}

# 混合搜索（BM25 关键词 + 向量，RRF 融合，效果通常最好）
POST /vector/hybrid-search {"query": "一史馆 开放日", "platforms": ["weibo"], "task_id": 12,
                            "time_range": {"start": "...", "end": "..."}, "top_k": 20}
```

hybrid 结果条目：`{id, title, content_preview, platform, author, created_at, rrf_score, vector_score}`。

| 端点 | 用途 |
|---|---|
| `GET /vector/similar/{document_id}` | 与指定条目相似的内容推荐 |
| `GET /vector/topics` | 话题聚类总览（簇+代表内容） |
| `GET /vector/topics/evolution` | 话题随时间演化 |
| `GET /vector/topics/{cluster_id}` | 簇内详情 |
| `GET /vector/status` | 向量化进度（pending/success/failed 计数） |
| `POST /vector/vectorize` | 手动触发向量化（补积压） |

---

## 6. 情感分析

**全自动**：爬取→语义过滤→入情感队列→逐条 AI 分析（后台 worker），无需干预。分析口径：只有 `similarity_status=scored` 且 `similarity_score ≥ 任务阈值` 的条目会进分析（低于阈值是设计上的排除，不是积压）。

**手动同步触发**（立即分析某任务积压的合格条目，SSE 流式返回进度）：

```bash
curl -N -H "Authorization: Bearer $KEY" -X POST "$BASE/monitoring/tasks/12/analyze"
# 事件流：
#   event: analysis.created     data: {"sequence_number":1,"total":300}
#   event: analysis.progress    data: {"sequence_number":2,"done":50,"total":300,"failed":1}
#   event: analysis.completed   data: {"sequence_number":3,"total":300,"analyzed":299,"failed":1}
```

说明：不消耗报告配额（情感成本已计入任务创建）；认领制防与自动队列重复处理；只吃自己任务。

结果字段见 §4.1（`sentiment`/`riskLevel`/`confidence`）。判"要不要处理"的推荐口径：`sentiment=negative 且 riskLevel 偏高 且 confidence ≥ 0.7`。

---

## 7. 预警 `/alerts`

负面/风险内容检出流（规则引擎产出，按账号范围列出，处理动作有留痕）。

```bash
GET /alerts?status=open&severity=high&page=1&size=20
POST /alerts/{id}/acknowledge   # 确认（我已处理）
POST /alerts/{id}/ignore        # 忽略
```

字段：`{id, task_id, task_name, data_id, title, content, description, alert_type, severity(high/medium/low), status(open/acknowledged/ignored), source, url, created_at}`。

---

## 8. 报告 `/reports`

### 8.1 异步生成（平台内查看/PDF，推荐网页用户）

```bash
POST /reports?type=daily&task_id=12&date_from=2026-10-08T00:00:00&date_to=2026-10-08T23:59:59
# 响应 {"report_id": 88, "status": "pending"}
GET /reports/{id}           # status: pending → running → ready / failed
POST /reports/{id}/export   # PDF
```

- `type`: `daily`/`weekly`/`monthly`/`topic`（专题须 `event_description` ≥20 字）；月报 `task_ids=1,2,3` 必传。
- 幂等：同参数有 pending/running 报告 → 409 + `existing_id`。
- 配额：报告按天计（日/周/月各 1 篇/天），失败自动回滚。

### 8.2 SSE 流式（给编排程序消费，免轮询）

```bash
curl -N -X POST "$BASE/reports/stream?type=daily&task_id=12&date_from=...&date_to=..." \
  -H "Authorization: Bearer $KEY"
# 事件序列：
#   report.created → report.progress（各聚合步骤）→ report.output_text.delta
#   （LLM 原始 JSON 文本增量）→ report.completed {"report_id","analysis":{...}}
```

**消费约定**：`output_text.delta` 是 JSON 文本的**原始增量**，编排程序应透传/累加，攒完全文再解析；数字类结论建议与源数据核对，发现不符调 `POST /reports/{id}/verify` 让系统自检纠偏（事件：scan→review→repairing→completed）。

### 8.3 其他

`GET /reports`（列表）、`DELETE /reports/{id}`。

---

## 9. 其余端点速览

| 端点 | 用途 |
|---|---|
| `POST /keyword-ai/generate` | `{"description":"大白话监测目标"}` → `{"include_words":[...], "exclude_words":[...], "ambiguity_warnings":[...]}`，建任务前先消歧 |
| `GET /notifications` / `PUT /notifications/read-all` | 站内通知（报告就绪/cookie 失效/爬取异常） |
| `GET /dashboard/overview|realtime|trends|insights` | 大盘统计（自己账号范围） |
| `GET /health` | 存活探测 |

---

## 10. 「我建了任务，怎么验证它活了？」——标准验证序列

```bash
BASE=https://aihub.cgpool.com/yuanyu/api/v1
KEY=yqk_xxx

# 1. 建任务 → 记住返回的 id（假设 12）
curl -s -X POST "$BASE/monitoring/tasks" -H "Authorization: Bearer $KEY" \
  -H "Content-Type: application/json" -d '{"name":"验证任务","platforms":["weibo"],"keywords":["一史馆"],"intent_description":"监测公众对一史馆的讨论与评价"}'

# 2. 看 intent_vector 是否编码完成（语义关生效前提；通常秒级）
#    （没有 GET /tasks/{id}，从列表里按 id 找）
curl -s "$BASE/monitoring/tasks?page=1&size=100" -H "Authorization: Bearer $KEY" \
  | jq '.data.items[] | select(.id==12) | .intent_vector_status'

# 3. 启动（秒回，异步）
curl -s -X POST "$BASE/monitoring/tasks/12/start" -H "Authorization: Bearer $KEY"

# 4. 轮询状态：每 30s 一次，直到 status=completed 系（一轮通常 10-40 分钟）
curl -s "$BASE/monitoring/tasks/12/run-status" -H "Authorization: Bearer $KEY" \
  | jq '{status, platforms: [.platform_status[] | {platform, status, login_status, n: .session_crawled_count}]}'

# 5. 看数据（条目数应 >0；similarity_status 应逐条变 scored）
curl -s "$BASE/monitoring/data?task_id=12&page_size=5" -H "Authorization: Bearer $KEY" \
  | jq '.data.total, [.data.items[] | {title, similarity_score, sentiment}]'

# 6. 等情感分析完成（自动；或 POST /tasks/12/analyze 手动同步触发）
# 7. 出报告验证全链路
curl -s -X POST "$BASE/reports?type=daily&task_id=12&date_from=$(date -d yesterday +%F)T00:00:00&date_to=$(date -d yesterday +%F)T23:59:59" \
  -H "Authorization: Bearer $KEY"
```

健康判读：`platform_status[].login_status` —— `success` 正常；`anonymous` 媒体通道正常（免登录）；`blocked`/`error`/`cookie_expired` 才是异常（对应平台封控/崩溃/登录失效，看 `latest_error`）。

---

## 11. 端到端示例：模拟「一史馆舆情」监测流程

时间线（自动化编排按此顺序驱动即可）：

```
T0   POST /keyword-ai/generate {"description":"监测一史馆（第一历史档案馆）公众口碑，
       重点关注开放服务、查阅体验、展览活动"}            ← 拿关键词+排除词+歧义警告
T0+1 POST /monitoring/tasks  {platforms:[社媒四平台+权威媒体三源], keywords, intent_description}
T0+2 GET /monitoring/tasks/{id}  轮询至 intent_vector_status=success
T0+3 POST /monitoring/tasks/{id}/start                  ← 进入队列（全局单任务串行）
T0+3 ~ +40min  每 60s GET run-status：
       - platform_status 看各平台登录态与条数
       - 某平台 cookie_expired → 通知管理员重录 Cookie（平台内会推送）
T1   status=completed* 后 GET /monitoring/data?task_id=  ← 原始条目+相似度+情感
     GET /vector/topics                                   ← 大家在讨论什么子话题
T1+  POST /vector/hybrid-search {"query":"查阅体验 排队"} ← 定向语义打捞负面细节
T2   （可选）POST /monitoring/tasks/{id}/analyze          ← 立即清情感积压（SSE 看进度）
T3   GET /alerts?status=open&severity=high                ← 高负面检出处理
T4   POST /reports?type=weekly&task_id=...                ← 周报（异步 ready 后导出 PDF，
                                                            或 /reports/stream SSE 直接拿结构化叙述）
```

**没有微信视频号/公众号数据源**：当前可监测的是微博/小红书/知乎/贴吧 + 人民网/中国经济网/第一财经七源；报告模板中视频号/公众号章节在数据接入前不产出（接口侧无对应枚举，传入会 422）。

---

## 12. CLI 命令 ↔ API 端点对照（CLI 只是薄壳，全量逻辑都在 API）

CLI（`yuanyu` 命令）是 API 的同步封装：**每个 CLI 命令 = 一次或多次 HTTP 调用**，无本地逻辑。主管要编排时直接绕开 CLI 调这些端点即可。

| CLI 命令 | 实际调用的 API | 备注 |
|---|---|---|
| `yuanyu auth whoami` | `GET /auth/me` | 验证 key 有效性 |
| `yuanyu task list` | `GET /monitoring/tasks?page=&page_size=` | 列表 |
| `yuanyu task get <id>` | `GET /monitoring/tasks?page=1&page_size=100` | **CLI 在列表内匹配**（无详情端点） |
| `yuanyu task create` | `POST /monitoring/tasks` | 字段一一对应 |
| `yuanyu task update <id>` | `PUT /monitoring/tasks/{id}` | 只更新显式传入字段 |
| `yuanyu task start <id>` | `POST /monitoring/tasks/{id}/start` + body `{max_results, auto_analyze}` | 秒回异步 |
| `yuanyu task stop <id>` | `POST /monitoring/tasks/{id}/stop` | |
| `yuanyu task status <id>` | `GET /monitoring/tasks/{id}/run-status` | 核心轮询端点 |
| `yuanyu data list` | `GET /monitoring/data?...` | 参数透传 |
| `yuanyu data analyze <task_id>` | SSE `POST /monitoring/tasks/{id}/analyze` | 进度写 stderr，终态 JSON 写 stdout |
| `yuanyu vector run <data_id>` | `POST /vector/vectorize` `{mysql_id}` | 单条补向量 |
| `yuanyu vector search <query>` | `POST /vector/search` 或 `POST /vector/hybrid-search`（`--hybrid`） | |
| `yuanyu alert list` | `GET /alerts` | |
| `yuanyu report stream` | SSE `POST /reports/stream` | delta 写 stdout（原始 JSON 文本增量） |
| `yuanyu report verify <id>` | SSE `POST /reports/{id}/verify` | 系统质检纠偏 |
| `yuanyu report get <id>` | `GET /reports/{id}` | |
| `yuanyu overview` | `GET /dashboard/overview` + `/dashboard/trends` + `/dashboard/insights` | 三个端点合一输出 |

CLI 源码位置：`backend/app/cli/`（client.py 是一个 ~130 行的 httpx 同步客户端，可直接当编排参考实现读）。
**独立 pip 包**：`backend/cli/` 是可单独发布的副本（包名 `yuanyu-cli`，只依赖 typer+httpx），
打包命令见该目录 README；产物 wheel 在 `backend/cli/dist/`，`pip install yuanyu_cli-*.whl` 即得 `yuanyu` 命令。

## 13. API ↔ 网页界面对照（在网页上对着试）

| 网页位置（登录后，左侧菜单名） | 对应 API | 能取到什么 |
|---|---|---|
| 「任务管理」页任务列表/新建/编辑 | `/monitoring/tasks*` | 任务 CRUD、启动停止 |
| 任务卡片上的运行状态/平台进度 | `GET /monitoring/tasks/{id}/run-status` | 实时平台状态、登录态、条数 |
| 「数据详情」页 · 列表模式 | `GET /monitoring/data` | 条目列表+情感+相似度 |
| 「数据详情」页 · 语义搜索模式 | `POST /vector/search`、`/vector/hybrid-search` | 语义检索结果 |
| 「数据详情」页 · 话题/向量区块 | `/vector/topics*`、`/vector/status` | 聚类与进度 |
| 数据详情的情感/AI 摘要/评论 | `/monitoring/data/{id}`、`/data/{id}/comments` | 单条详情 |
| 「预警中心」页 | `/alerts*` | 检出列表与处理 |
| 「报告中心」页 | `/reports*`（异步路径） | 报告列表/查看/PDF |
| 顶栏铃铛 | `/notifications` | 站内通知 |
| 「舆情看板」页 | `/dashboard/*` | 统计总览 |
| **无网页等价** | `POST /reports/stream`、`POST /reports/{id}/verify`、`POST /tasks/{id}/analyze` | 这三个是 CLI/agent 专属通道（SSE 流式）；网页报告走的是异步 `POST /reports` |

## 14. 舆情简报样例（报告长什么样）

样例文件：[`samples/report-sample-weekly.md`](samples/report-sample-weekly.md)（苹果任务真实周报，2026-10-05~10-12）。

**生成方式**：报告**全部由系统 LLM 自动生成，无人工撰写环节**——输入是结构化统计（情感分布、每日走势、平台分布、高热内容、预警）+ 原文引用，LLM 按固定章节（概览/情感分析/风险研判/焦点议题/声量趋势/趋势研判）成文，再经一轮系统自检纠偏（数字核对）后定稿。人工能影响的环节只有：数据纠偏（`correct` 端点，改单条情感标注）和任务配置（关键词/意图/阈值）。

若对接方有自己的报告模板（如客户指定的简报格式），有两种路径：① 走 API 取结构化数据+原文（`GET /monitoring/data`、`/reports` 的 content JSON）自行成文；② 联系平台方定制模板。

---

## 附录 A. 平台枚举与中文名

| key | 中文名 | 通道 |
|---|---|---|
| `weibo` | 微博 | 社媒（需 Cookie） |
| `xiaohongshu` | 小红书 | 社媒（需 Cookie，反爬最严） |
| `zhihu` | 知乎 | 社媒（需 Cookie） |
| `baidu_tieba` | 百度贴吧 | 社媒（需 Cookie） |
| `people` | 人民网 | 权威媒体（免登录） |
| `cecn` | 中国经济网 | 权威媒体（免登录） |
| `yicai` | 第一财经 | 权威媒体（免登录） |

## 附录 B. SSE 协议约定

- 响应 `Content-Type: text/event-stream`，帧格式 `event: <名>` + `data: <json>`（**无** `data: [DONE]`，以 `completed`/`failed` 终态事件收尾），每帧带单调 `sequence_number`。
- 15s 心跳注释行；中断重连请带上次 `sequence_number`。
- 端点：`POST /reports/stream`、`POST /monitoring/tasks/{id}/analyze`。

## 附录 C. 配额口径

- 建任务/启动爬取：消耗订单额度（AI 分析成本已内含）。
- 报告：按类型按天各 1 篇；生成失败自动回滚不计。
- 情感手动触发、语义搜索、数据查询：不计配额，只计限流。
