# pr-opinion-watch — 舆情监测与态势研判

公关三技能组的数据面：拉舆情 → 按四级标准研判 → 出预警 → 三档交付（群回复 / 文档 / 复核卡 + 私聊）。
按需执行，无后台巡查。

## 数据来源

舆情系统（本仓库 `pr_mock`，默认 `http://host.docker.internal:8897`），带登录会话。
mock 数据概况：30 条记录（2026-09-20 ~ 2026-10-08），8 个平台，
负面 15 / 中性 9 / 正面 6，高危 5 / 中危 10 / 低危 15，
与我司（默认 `新译科技`）相关 15 条，预警口径 12 条，初始监控词 6 个。

> ⚠️ 全部数据虚构；关键词改动与会话**仅存内存**，服务重启即回到初始监控面。

## 文件

| 文件 | 说明 |
|---|---|
| `SKILL.md` | 6 段工作流（登录态 → 拉取 → 研判 → 预警 → 关键词 → 交付） |
| `scripts/pr.sh` | 统一 API 入口：自动登录、401 自动重登重放一次、三态失败 |
| `scripts/login.sh` | 显式登录与排障（只登录，不发业务请求） |
| `references/opinion-grading.md` | 四级分级、判定表、成组升级、升级路径、误判自查 |
| `references/api-fields.md` | 端点 / 参数 / 字段 / 错误码速查（内部用） |

## 会话与凭据

- token 自动保存在 `$HOME/.cgpool-pr/token.json`（文件 `600`，目录 `700`）；
  **凭据不落库**，只存在 pod 本地家目录。
- 无 token 时脚本自动登录；遇到 401（会话过期/陈旧）自动重登并**重放一次**；
  **生命周期内最多重登一次**，避免口令错时无限循环。
- 登录失败（exit 4 `AUTH_FAILED`）与连接失败（exit 2 `MOCK_SERVICE_UNREACHABLE`）明确区分，
  调用方据此决定"停段如实报"还是"自查参数重试"。

## 用法

```bash
cd /workspace/skills/pr-opinion-watch

bash scripts/login.sh
bash scripts/pr.sh GET    "/api/opinions?company_related=true&page_size=50"
bash scripts/pr.sh GET    "/api/alerts"
bash scripts/pr.sh GET    "/api/keywords"
bash scripts/pr.sh POST   "/api/keywords" '{"word":"数据出境","level":"critical","platforms":["weibo","news"]}'
bash scripts/pr.sh DELETE "/api/keywords/%E7%AB%9E%E5%93%81"
```

（宿主机上自测时把地址指到本机：`PR_MOCK_URL=http://localhost:8897`。）

## 退出码约定

| 退出码 | 输出 | 含义 |
|---|---|---|
| 0 | 响应体原样 | 成功（HTTP 200/201） |
| 1 | `usage: ...` | 调用方式写错 |
| 2 | `MOCK_SERVICE_UNREACHABLE` | 连不上：网络或连接被拒 |
| 3 | `MOCK_HTTP_<code>: <body>` | 业务错误（含重登后仍 4xx/5xx） |
| 4 | `AUTH_FAILED:<body>` | 登录失败：口令错或账号不存在 |

## 对外措辞

群回复、私聊、文档正文与标题**不得出现**脚本名、命令、端点、服务名、端口、环境变量、
字段名、错误码。一律说「舆情系统」，错误只说业务含义。清单见 `SKILL.md`。

## 替换为真实舆情系统

技能与 mock 之间只有一层 HTTP 契约，替换方式：

1. 真实系统实现同一组语义：
   `POST /api/login`、`GET /api/me`、`POST /api/logout`、`GET /api/opinions`、
   `GET /api/opinions/{id}`、`GET /api/keywords`、`POST /api/keywords`、
   `DELETE /api/keywords/{word}`、`GET /api/alerts`、`GET /api/stats`、`GET /healthz`；
2. 响应保持 `{"data": ...}` 包络，错误保持 `{"error": "..."}` + 4xx/5xx；
3. 记录字段保持 `id/title/summary/content/source/author/published_at/sentiment/risk_level/heat/spread/topics/company_relation/company_tag`；
4. 把 `PR_MOCK_URL` 指向真实系统，需要凭据时改 `PR_MOCK_USER` / `PR_MOCK_PASSWORD`。

**`pr.sh` 与全部 `SKILL.md` 无需改动。** 派生字段（`matched_keywords`、`company_related`）
若真实系统不提供，在服务端补齐即可，技能侧只读结果。
