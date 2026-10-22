# 大屏展示接口对接计划书

对接对象：大屏展示前端（六块屏）。
平台侧提供：六个固定屏入口、三个控制接口、六个数据接口。本文档是所有对接内容的唯一说明，
照此调通即可，无需了解平台内部实现。

服务地址：`https://aihub.cgpool.com/yuanyu`——本文所有接口与屏入口都基于这个开头，
例如 `/api/v1/screens` 的完整地址就是 `https://aihub.cgpool.com/yuanyu/api/v1/screens`。
鉴权方式：所有接口统一请求头 `Authorization: Bearer <密钥>`（六块屏共用一个展示专用密钥，找平台方开通）。
响应包络统一为 `{code, data, message}`，`code=200` 表示成功，其余为错误码。

## 一、对接方式总览

六块屏各开一个固定入口网址，内容完全由控制接口遥控：

| 屏 | 固定入口网址 |
|---|---|
| 屏 1 | `https://aihub.cgpool.com/yuanyu/screen/1` |
| 屏 2 | `https://aihub.cgpool.com/yuanyu/screen/2` |
| 屏 3 | `https://aihub.cgpool.com/yuanyu/screen/3` |
| 屏 4 | `https://aihub.cgpool.com/yuanyu/screen/4` |
| 屏 5 | `https://aihub.cgpool.com/yuanyu/screen/5` |
| 屏 6 | `https://aihub.cgpool.com/yuanyu/screen/6` |

网址里没有内容信息：大屏前端每 2 秒自动查询本屏状态，收到新指令就切换显示内容
（切换时带过渡动画），网址始终不变。未收到指令时显示等待画面，不会空白。
同一块屏可以显示任意内容，同一内容也可以同时上多块屏。

## 二、控制接口（三个）

下指令后立即返回结果与预检信息。预检提醒「暂无数据 / 未在运行」时任务照常绑定
（展示画面由平台兜底，你能提前知道屏上将出现什么）；**任务不存在或不属于该账号时
只切页面、不绑任务**，返回里明说「未绑定任务」。

### 1. 查询六屏状态
```
GET /api/v1/screens
```
返回六屏各自的当前显示内容。

### 2. 查询单屏状态
```
GET /api/v1/screens/{屏编号}
```
返回该屏当前显示内容。大屏前端即轮询此接口接收指令。

### 3. 下达显示指令
```
POST /api/v1/screens/{屏编号}/show
Content-Type: application/json

{"page": "页面名", "task_id": 任务编号}
```
- `page` 页面名（六选一）：`crawl-live`（爬虫实时）/ `sentiment-live`（情感实时）/
  `search-live`（语义搜索）/ `report-live`（报告生成）/ `alert-live`（预警分析）/ `dashboard-live`（数据分析）。
- `task_id` 任务编号，可选（任务列表用 `GET /api/v1/monitoring/tasks` 获取）。

返回示例：
```json
{
  "code": 200,
  "message": "已切换：crawl-live · 任务1，预检正常",
  "data": {
    "state": {"screen_id": 1, "page": "crawl-live", "task_id": 1, "seq": 3,
               "updated_at": "2026-10-15T08:30:00+00:00"},
    "precheck": {"task_exists": true, "has_data": true, "running": true, "warnings": []}
  }
}
```
预检有提醒时 `warnings` 为中文文案列表（如 `["该任务暂无数据，屏将显示垫底内容"]`），
`message` 同步带上，便于直接展示给操作者。

## 三、数据接口（六个，按页面名对照）

以下六个数据接口当前全部可用，可直接联调（其中爬虫实时、情感实时两个接口为本周新上线，
已部署生产环境，无需等待）。

### crawl-live 爬虫实时
```
GET /api/v1/monitoring/tasks/{任务编号}/crawl-live
```
返回按平台分组的最新 30 条抓取条目（作者 / 正文 / 互动数）。任务运行期间每 2~3 秒调一次，
增量数据做上屏动画。任务不属于该密钥账号时返回 code=404。

### sentiment-live 情感实时（改造中，接口形态以最终交付为准）
```
GET /api/v1/monitoring/tasks/{任务编号}/sentiment-live        （轮询，建设中）
```
目标形态：情感分析每出一条结果（不等任务结束、不等谁触发），先入旁路队列、屏上即可播；
自动分析与手动触发的结果走同一通道。改造完成前，临时可用手动触发通道：
```
POST /api/v1/monitoring/tasks/{任务编号}/analyze        （SSE 流，可选 ?limit=500）
```
事件流：`analysis.created`（分析开始）→ `analysis.item`（逐条分析结果）→
`analysis.progress`（进度计数）。只推送成功条目。注意：流式接口请用 fetch 读取响应流，
EventSource 无法携带鉴权头。

### search-live 语义搜索
```
POST /api/v1/vector/search        {"query": "关键词", "top_k": 20}
```
返回相似内容列表（标题 / 摘要 / 平台 / 相似度得分，0-1 越高越相关），只含该密钥账号
任务的数据。可选过滤：`task_id`（限定任务）、`platforms`（平台数组）、
`score_threshold`（最低相似度）。

### report-live 报告生成
```
POST /api/v1/reports/stream?type=daily&date_from=起始日期&date_to=结束日期&task_id=任务编号
```
SSE 事件序列：`report.created`（报告建立）→ `report.progress`（生成步骤）→
`report.output_text.delta`（正文增量，逐段推送）→ `report.completed`（完整叙述+引用）。
用 fetch 读流，每收到一个 delta 事件就把内容追加到页面，即逐字上屏效果。
报告类型 `type`：`daily`（日报）/ `weekly`（周报）/ `monthly`（月报，需 comma 分隔的
`task_ids` 参数）。日期格式 `YYYY-MM-DD`。

### alert-live 预警分析
```
GET /api/v1/alerts?page=1&page_size=20
```
返回该账号任务的预警条目（级别 / 内容 / 时间 / 关联数据），轮询拉取即可。

### dashboard-live 数据分析
```
GET /api/v1/dashboard/overview      总量 / 情感分布 / 风险分布
GET /api/v1/dashboard/trends        时间趋势
GET /api/v1/dashboard/insights      洞察摘要
GET /api/v1/dashboard/realtime      实时概览
```
可加 `?task_id=` 限定单个任务；屏上按需要的频率轮询刷新。

## 四、数据通道说明（实时画面为什么快）

屏 1（爬虫实时）的数据不经过常规查询库表：爬虫每抓到一条，同时写两处——正常入库
（供查询分析）和旁路队列（供大屏即时上屏），数据落地与画面显示互不影响。旁路只覆盖
社媒四平台；权威媒体内容走常规入库，不经旁路。

下图实线 = 现状已在跑的链路；虚线 = 随大屏改造建设的链路（尚未接通）。

```mermaid
flowchart LR
    MC[爬虫进程<br/>微博 / 小红书 / 知乎 / 贴吧] -- 正常入库 --> DB[(数据存储)]
    DB --> API[数据接口<br/>搜索 / 预警 / 看板 / 报告]
    API --> WEB[平台现有网页<br/>数据详情 / 预警中心 / 看板 / 报告中心]
    MC -- 逐条写入 --> BP[(旁路队列<br/>每平台最新 30 条)]
    BP --> CL[crawl-live 接口<br/>只读轮询]
    CL --> S1[屏 1 · 爬虫实时]
    API -. 规划中：屏 3~6 的大屏组件 .-> S36[屏 3~6<br/>语义搜索 / 报告 / 预警 / 数据分析]
```

屏 2（情感实时）的链路比上面几条都长，单独画全。数据库是数据的永久归宿，
旁路只是「写回数据库之前」的一道取货岔路：

```mermaid
flowchart TD
    A[爬虫数据落库<br/>状态 = 待分析] --> B{待分析 ≥10 条?}
    B -- 是 --> C[认领一批 ≤50 条<br/>置分析中 · 写批次归属]
    C --> D[AI 分析<br/>16 路并发 · 单条 60 秒超时]
    D --> E[写回结果<br/>成功=已分析 / 失败=失败留痕]
    E --> F[(提交入库<br/>数据的永久归宿)]
    E -. 提交前抽显 .-> G[(情感旁路队列<br/>Redis · 每任务滚动保留最新 100 条<br/>只是显示窗口不是仓库)]
    G --> H[sentiment-live 接口<br/>屏每 2 秒只读轮询]
    H --> I[屏 2 · 情感实时<br/>打字机逐字播]
    B -- 否 --> J{本轮已终结?}
    J -- 否 --> K[空转等待几秒<br/>心跳照刷] --> B
    J -- 是 --> L[残余 1~9 条全部捞走<br/>分析并提交] --> M[批次收尾<br/>收集中/进行中 → 完成/失败]
```

读法（五步）：

1. 爬虫把数据落库（待分析）；本轮开局时已建好 RB 批次（一轮一卡）；
2. 批次拿到运行位后盯着待分析数量：够 10 条就认领一批（封顶 50）发给 AI，不够就等几秒再看——边爬边分析，不等本轮爬完；
3. AI 结果写回数据库行、批次末提交——**这才是数据的家**；
4. 在写回与提交之间抽一份展示副本进旁路队列（每任务滚动保留最新 100 条，只够屏回看
   一两分钟，播过即弃）；
5. 屏 2 每 2 秒轮询 sentiment-live 接口取增量，逐字播卡。屏不触发分析，自动与手动
   触发的结果都走这条道。

要点：屏 2 与屏 1 同构——「执行侧写旁路、屏侧只读轮询」。爬虫旁路为现状；
情感旁路为本次改造目标（spec 2026-10-15-sentiment-streaming-round-batch，实现中）。

## 五、平台行为说明（两点预期管理）

1. 大屏读数据——所有读接口并行无上限，六块屏同时刷新没有问题。
2. 情感分析全自动：每轮爬取完成后平台自动批量打分，无需任何触发；大屏只负责播放结果。

## 六、对接步骤建议

1. **第 1 步（现在就能开始）**：拿到展示密钥后，先调控制接口——`POST /api/v1/screens/1/show`
   下发一条指令并核对返回，确认鉴权与包络格式调通。
2. **第 2 步**：六块屏挂上固定入口网址，观察指令驱动的切换效果。
3. **第 3 步**：按第三节逐个接数据接口，联调各屏的展示动画。
4. 联调中任何问题找平台方，接口变更会提前在本文档同步版本。
