# 舆情系统接口速查（内部用，不得出现在对外文本）

本文件只给你自己看：端点、参数、字段、错误码。**对外一律说「舆情系统」**，
不得把这里的端路径、字段名、错误码写进群回复、私聊或文档。

## 调用方式

所有请求都走 `scripts/pr.sh`，**不要手工 `curl`**（token 由脚本自动保存与续登）：

```bash
cd /workspace/skills/pr-opinion-watch
bash scripts/pr.sh GET  "<path>[?query]"
bash scripts/pr.sh POST "<path>" '<json-body>'
bash scripts/pr.sh DELETE "<path>"
```

退出码与 stdout：

| 退出码 | stdout | 含义 | 你该怎么做 |
|---|---|---|---|
| 0 | 响应体原样 | 成功（HTTP 200/201） | 正常解析 |
| 1 | `usage: ...` | 参数写错 | 改调用方式 |
| 2 | `MOCK_SERVICE_UNREACHABLE` | 连不上 | 停段，如实说取不到数据 |
| 3 | `MOCK_HTTP_<code>: <body>` | 业务错误（4xx/5xx） | 400 自查参数重试一次；401 停段；404 当业务结果 |
| 4 | `AUTH_FAILED:<body>` | 登录失败 | 停段，报登录失败，**不循环重试** |

包络：`{"data": <payload>, "mock": true, "generated_at": "...", "disclaimer": "..."}`。
错误：`{"error":"..."}`。

## 端点

### GET /api/opinions

| 参数 | 取值 | 说明 |
|---|---|---|
| `keywords` | 逗号分隔 | 任一命中 `matched_keywords` 即算；空=不过滤 |
| `sentiment` | `negative\|neutral\|positive` | |
| `platform` | `weibo\|wechat\|zhihu\|douyin\|tieba\|xiaohongshu\|heimao\|news` | |
| `risk_level` | `high\|medium\|low` | |
| `company_related` | `true\|false` | 是否与我司相关 |
| `since` / `until` | RFC3339 或 `YYYY-MM-DD` | 按 `published_at`，闭区间 |
| `sort` | `heat`（默认）/ `time` | `heat` 降序 / `published_at` 降序 |
| `page` | 默认 1 | `<1` → 400 |
| `page_size` | 默认 10，上限 50 | `<1` → 400 |

返回 `{total, page, page_size, items}`。非法枚举值 → 400 `invalid <param>`。

### GET /api/opinions/{id}

单条全字段 + `related`（同 `topics` 交叠度最高的 3 条，去除自身，按交叠数降序、`heat` 降序）。
不存在 → 404 `opinion not found`。

### GET /api/alerts

`risk_level ∈ {high, medium}` 且 `company_related = true`，按 `spread.trend == "rising"` 优先、
再按 `heat` 降序。返回 `{total, items}`，元素与 `/api/opinions` 列表元素同构。**顺序即优先级。**

### GET /api/keywords

返回 `{total, items}`，元素 `{word, level, platforms, enabled}`。

### POST /api/keywords

请求体 `{word, level, platforms, enabled}`。新建 **201** / 覆盖 **200**，均返回整条。

- `level ∈ critical|high|medium`（缺省 `medium`）→ 否则 400 `invalid level`
- `word` 空或 >64 字 → 400 `word required`
- `platforms` 含未知平台 → 400 `invalid platform`

### DELETE /api/keywords/{word}

成功 200 `{"ok":true,"word":"..."}`；不存在 404 `keyword not found`。
词含中文/空格时用百分号编码（`jq -rn --arg w "词" '$w|@uri'`）。

### GET /api/stats

`{total, company_related, by_sentiment, by_platform, by_risk, by_day, top_keywords, window}`。
`by_sentiment`/`by_platform`/`by_risk` 恒含全部枚举键（0 也出现）。
`top_keywords` 词频降序前 5。`window.{since,until}` 为 RFC3339。

### GET /api/me · POST /api/logout · GET /healthz

`/api/me` 返回当前会话；`/api/logout` 撤销 token（幂等）；`/healthz` 免鉴权，
返回 `{ok, company, opinions, keywords, auth}`。

## 记录字段

| 字段 | 取值 | 可引用性 |
|---|---|---|
| `id` | `op-YYYYMMDD-NNN` | ✅ 引用必带 |
| `title` / `summary` / `content` | 文本 | ✅ `content` 含可直接引用的原句 |
| `source` | `{platform, site, account, url, followers}` | ✅ |
| `author` | `{name, type, influence}`；`type ∈ koc\|kol\|media\|user`；`influence ∈ low\|medium\|high` | ✅ |
| `published_at` | RFC3339 | ✅ |
| `sentiment` | `negative\|neutral\|positive` | ✅ |
| `risk_level` | `high\|medium\|low`（`high` 的 `heat` 恒 ≥3000） | ✅ |
| `heat` | 非负整数 | ✅ 排序依据 |
| `spread` | `{reposts, comments, likes, trend}`；`trend ∈ rising\|falling\|stable` | ✅ |
| `topics` | ≥2 个 | ✅ 用于成组归纳 |
| `matched_keywords` | 派生：`(topics ∪ company_tags) ∩ 启用关键词` | 仅内部判断，对外说"命中监控词" |
| `company_tags` | 数组 | 内部用 |
| `company_relation` | `direct\|industry\|competitor\|none` | 内部用，对外说"与我司相关/行业/竞品" |
| `company_related` | 派生布尔 | 仅内部过滤用 |
| `links` | `[{platform,url,title}]`，可为 `[]` | ✅ 关联报道 |

**`matched_keywords` 与 `company_related` 都是派生字段**，由服务端算好；
`?keywords=<词>` 与 `matched_keywords` 恒一致（例：`?keywords=新译科技` 返回全部相关记录）。

## 环境变量（脚本自己读，你不用传）

| 变量 | 默认 |
|---|---|
| `PR_MOCK_URL` | `http://host.docker.internal:8897` |
| `PR_MOCK_USER` | `zy` |
| `PR_MOCK_PASSWORD` | `prdemo123` |
| `PR_TOKEN_FILE` | `$HOME/.cgpool-pr/token.json` |

token 文件权限 `600`、所在目录 `700`；**凭据不落库**，只存在 pod 本地家目录。
