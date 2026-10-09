# pr_mock — 舆情 Mock 服务

模拟舆情系统：舆情记录检索、态势统计、预警清单、监控关键词增删。**带登录流程与
会话 token**，供公关助手 agent（陆知远）的 `pr-*` 技能调用，后期整体替换为真实舆情系统。
Go 标准库实现，**无第三方依赖**。

> ⚠️ **模拟数据，非真实舆情，不构成公关建议。** 30 条记录与全部公司名均为虚构。
> 关键词改动与会话**仅存内存**，进程重启即回到 fixture 初始值（不做持久化）。

## 启动

```bash
cd pr_mock
go run .                          # 默认 -addr :8897
go run . -addr :9000              # 换端口
go run . -token debug-token       # 额外开一个静态调试 token（可选）
go run . -user ops -pass 'newpw'  # 覆盖 demo 账号（明文直比，优先于 users.json）
go run . -company 某某科技        # 换监控公司名（派生 company_related）
go run . -session-ttl 1h          # 会话有效期
```

**demo 账号（明文，仅演示用）**：用户名 `zy`，口令 `prdemo123`。

## 数据概况

- 30 条舆情记录，`op-20260920-001` ~ `op-20261008-012`，时间跨度 2026-09-20 ~ 2026-10-08
- 平台分布：微博 7 / 新闻 6 / 知乎 3 / 抖音 3 / 贴吧 3 / 小红书 3 / 黑猫 3 / 公众号 2
- 情感分布：负面 15 / 中性 9 / 正面 6；风险分布：高 5 / 中 10 / 低 15
- 与本公司（默认 `新译科技`）相关 15 条，其中预警口径（高危/中危且与本司相关）12 条
- 初始监控关键词 6 个（其中「竞品」`enabled:false`，不参与匹配）

## 响应包络

```json
{"data": <payload>, "mock": true, "generated_at": "...", "disclaimer": "模拟数据，非真实舆情，不构成公关建议"}
```

失败：`{"error":"..."}` + 400 / 401 / 404 / 405。

## 鉴权

除 `/healthz` 与 `/api/login` 外，所有端点都需要 `Authorization: Bearer <token>`。
会话由 `/api/login` 签发；`/api/logout` 本身**不鉴权**（撤销动作幂等，未知 token 也返回 `{"ok":true}`）。

```bash
TOK=$(curl -s -X POST localhost:8897/api/login -H 'Content-Type: application/json' \
  -d '{"username":"zy","password":"prdemo123"}' | jq -r .data.token)
curl -s localhost:8897/api/opinions -H "Authorization: Bearer $TOK" | jq '.data.total'   # 30
```

口令错误返回 **401** `{"error":"invalid credentials"}`；token 无效/过期返回 **401** `{"error":"unauthorized"}`。

`-user` / `-pass` 覆盖时先做**明文直比**，未命中再查 `fixtures/users.json` 的 `password_sha256`
（`sha256("prdemo123") = 4c07d857a023b430079a52a6e3ac3dbd74a2a07401d6602bb4ad06c32ceae0bc`）——
运维改口令不必改 fixture 文件。

## 字段说明（舆情记录）

| 字段 | 含义 |
|---|---|
| `id` / `title` / `summary` / `content` | 编号 / 标题 / 摘要 / 正文（含可直接引用的原句） |
| `source` | `{platform, site, account, url, followers}` 来源 |
| `author` | `{name, type, influence}`，`type ∈ koc\|kol\|media\|user`，`influence ∈ low\|medium\|high` |
| `published_at` | RFC3339 发布时间 |
| `sentiment` | `negative\|neutral\|positive` |
| `risk_level` | `high\|medium\|low`（`high` 记录 `heat` 恒 ≥ 3000） |
| `heat` | 热度（非负整数，用于排序） |
| `spread` | `{reposts, comments, likes, trend}`，`trend ∈ rising\|falling\|stable` |
| `topics` | 话题标签（≥2 个，跨记录复用；`related` 靠交叠度计算） |
| `matched_keywords` | **派生字段**（见下），不可手写 |
| `company_tags` | 公司标签数组 |
| `company_relation` | `direct\|industry\|competitor\|none` |
| `company_related` | **派生字段**：`company_tags` 是否含 `-company` 值 |
| `links` | 关联报道 `[{platform, url, title}]`，可为 `[]` |

**派生规则（唯一口径）**：

- `company_related` = `company_tags` 中存在与 `-company` 全等的一项。
- `matched_keywords` = `(topics ∪ company_tags) ∩ {enabled:true 的关键词}`，按 `keywords.json` 数组顺序输出。
  `company_tags` 必须参与，否则公司名（只出现在 `company_tags`）永远命中不了。
  因此 `?keywords=<词>` 与 `matched_keywords` 恒一致：`?keywords=新译科技` 返回该公司相关的全部 15 条。

## 端点

|方法 + 路径|说明|
|---|---|
|`GET /healthz`|不需要鉴权，返回 `{ok,company,opinions,keywords,auth}`|
|`POST /api/login`|登录签发会话|
|`GET /api/me`|当前会话 `{username,expires_at,role}`|
|`POST /api/logout`|撤销 token，幂等|
|`GET /api/opinions`|筛选 + 分页|
|`GET /api/opinions/{id}`|单条全字段 + `related`（同 `topics` 交叠最高的 3 条）|
|`GET /api/keywords`|监控关键词列表|
|`POST /api/keywords`|upsert，新建 **201** / 覆盖 **200**|
|`DELETE /api/keywords/{word}`|删除，不存在 **404**|
|`GET /api/alerts`|预警清单|
|`GET /api/stats`|态势统计|

### GET /api/opinions

查询参数（全部可选、可组合）：

|参数|取值|
|---|---|
|`keywords`|逗号分隔，**任一命中 `matched_keywords`** 即算命中；空=不过滤|
|`sentiment`|`negative\|neutral\|positive`|
|`platform`|`weibo\|wechat\|zhihu\|douyin\|tieba\|xiaohongshu\|heimao\|news`|
|`risk_level`|`high\|medium\|low`|
|`company_related`|`true\|false`|
|`since` / `until`|RFC3339 或 `YYYY-MM-DD`（按 `published_at`，闭区间）|
|`sort`|`heat`（默认，降序）\| `time`（`published_at` 降序）|
|`page`|默认 1，`<1` → 400 `invalid page`|
|`page_size`|默认 10，上限 50，`<1` → 400 `invalid page_size`|

非法枚举值 → 400 `{"error":"invalid <param>"}`。

```bash
curl -s "localhost:8897/api/opinions?company_related=true&page_size=50" -H "Authorization: Bearer $TOK" | jq '.data.total'   # 15
curl -s "localhost:8897/api/opinions?risk_level=high&company_related=true&page_size=50" -H "Authorization: Bearer $TOK" | jq '.data.total'  # 5
curl -s "localhost:8897/api/opinions?keywords=%E6%95%B0%E6%8D%AE%E5%87%BA%E5%A2%83" -H "Authorization: Bearer $TOK" | jq '.data.total'  # 6（数据出境）
curl -s "localhost:8897/api/opinions?platform=news" -H "Authorization: Bearer $TOK" | jq '.data.total'   # 6
curl -s "localhost:8897/api/opinions?since=2026-10-08&page_size=50" -H "Authorization: Bearer $TOK" | jq '.data.total'  # 12
curl -s "localhost:8897/api/opinions?sort=time" -H "Authorization: Bearer $TOK" | jq '.data.items[0].published_at'
```

### GET /api/opinions/{id}

单条完整记录 + `related`（同 `topics` 交叠度最高的 3 条，去除自身，按交叠数降序、`heat` 降序）。

```bash
curl -s localhost:8897/api/opinions/op-20261008-002 -H "Authorization: Bearer $TOK" | jq '.data | {id, risk_level, company_related, matched_keywords, related: [.related[].id]}'
```

### GET /api/keywords / POST /api/keywords / DELETE /api/keywords/{word}

`POST` 请求体 `{word, level, platforms, enabled}`，`level ∈ critical|high|medium`；
`word` 为空或超 64 字 → 400 `{"error":"word required"}`；非法 `level` → 400 `{"error":"invalid level"}`；
非法 `platform` → 400 `{"error":"invalid platform"}`。新建返回 **201**，覆盖返回 **200**，均返回整条。

```bash
curl -s localhost:8897/api/keywords -H "Authorization: Bearer $TOK" | jq '.data.items[].word'
curl -s -X POST localhost:8897/api/keywords -H "Authorization: Bearer $TOK" \
  -H 'Content-Type: application/json' \
  -d '{"word":"数据出境","level":"critical","platforms":["weibo","news"]}' | jq '.data'
curl -s -X DELETE "localhost:8897/api/keywords/%E6%95%B0%E6%8D%AE%E5%87%BA%E5%A2%83" \
  -H "Authorization: Bearer $TOK" | jq '.data.ok'   # true
```

> 关键词改动**不落盘**：进程重启回到 `fixtures/keywords.json` 的初始监控面。

### GET /api/alerts

`risk_level ∈ {high, medium}` 且 `company_related = true`，按 `spread.trend == "rising"` 优先、
再按 `heat` 降序。响应 `{"total":N,"items":[...]}`，`items` 元素与 `/api/opinions` 列表元素同构。

```bash
curl -s localhost:8897/api/alerts -H "Authorization: Bearer $TOK" | jq '{total: .data.total, first: .data.items[0] | {id, risk_level, trend: .spread.trend}}'
```

### GET /api/stats

```bash
curl -s localhost:8897/api/stats -H "Authorization: Bearer $TOK" | jq '.data | {total, company_related, by_risk}'
# {"total":30,"company_related":15,"by_risk":{"high":5,"low":15,"medium":10}}
```

返回 `total` / `company_related` / `by_sentiment` / `by_platform` / `by_risk` / `by_day` / `top_keywords` / `window`。
`by_platform`（8 个平台）、`by_sentiment`（3 类）、`by_risk`（3 级）**恒包含全部枚举键**（计数为 0 也出现）。
`top_keywords` 按 `matched_keywords` 词频降序取前 5（不足 5 个则全给，无命中则 `[]`）。
`window.until` 取当前服务时间，`since` 取最早 `published_at`。

## 测试

```bash
cd pr_mock && GOTOOLCHAIN=auto go test ./... -count=1
```

覆盖：登录成功/失败、受保护端点鉴权、登出失效与幂等、会话过期驱逐、筛选组合
（公司相关/风险/情感/平台/关键词/日期/排序）、分页边界、单条详情与 `related` 交叠、
关键词 CRUD（201/200/404/400）与新词即时参与派生、预警条数与排序、统计口径、
fixture 完整性（平台/情感/风险/关键词计数与派生一致性）。

## 替换为真实舆情系统

本服务只是占位实现。替换点：让真实系统实现同一组
`{login, me, logout, opinions, opinions/{id}, keywords, alerts, stats}` 语义
（含 `data` 包络与 `company_related`/`matched_keywords` 派生口径），然后把
`PR_MOCK_URL` 指向它即可，`pr-*` 技能无需改动。
