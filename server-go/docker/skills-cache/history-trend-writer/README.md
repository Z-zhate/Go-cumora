# history-trend-writer — 热搜 → 历史写作提案

拿到当天热搜（微博/百度/B站/抖音/贴吧）**或用户提供的任意新闻** → 深检 →
映射到可考的中国古代史料 → 产出一篇历史类文章的写作提案
（选题理由、切入角度、标题候选、结构提纲、可用史料原文与出处、风险提示）。

两段式：**先出 5-8 条候选短名单，用户选定后才深检出完整提案**。

## 两条输入路径

| 入口 | 触发 | 处理 |
|---|---|---|
| **A. 拉榜单**（默认） | 用户没给具体新闻 | 拉五榜 → 跨榜去重 → 排除项 + 选题筛选五条 → 出候选 |
| **B. 用户提供** | 用户粘贴正文 / 链接 / 一句话概述 | **先核实为公开报道** → 排除项 + 选题筛选五条 → 折算成候选（`用户提供 #—`） |

入口 B 的硬前置：**核实不到公开报道就不立项**。用户口述不构成事实依据；
标为「内部消息 / 尚未公开」的同样不立项（本栏目只处理公开报道）。
核实通过后，榜单字段降级——`来源榜` 写「用户提供」，排名写 `—`，**不假造热度**。

两个入口之后的环节完全一致：映射轴、深检、七节成文、措辞纪律、自检清单都不变。

## 配套技能

`history-topic-tone`（同目录 `../history-topic-tone/`）是**口径来源**，两者一起分发：

| 技能 | 管什么 |
|---|---|
| `history-trend-writer`（本技能） | **流程**：拉热搜 → 过滤 → 深检 → 成文 |
| `history-topic-tone` | **口径**：语气四档（成文另有皇史宬档）、标题硬约束、禁用词、承诺清单、自检清单 |

本技能的输出默认走**机构档**：事实顶格、情绪压低，候选占位是简报不是钩子，
标题 12–24 字、无感叹号问号、须过承诺清单。写法细则一律以 `history-topic-tone` 为准，
本文件不重复。

## 依赖服务与端口

| 依赖 | 地址 | 说明 |
|---|---|---|
| 本地历史辞典 `dict_mock` | `http://host.docker.internal:8896` | 查 `.mdx`（`mdict` 后端）；`DICT_MOCK_URL` 可覆盖 |
| cnkgraph | `https://open.cnkgraph.com` | 只读、无鉴权；`CNKGRAPH_BASE` 可覆盖 |
| xxapi 热搜 | `https://v2.xxapi.cn` | 需 `XXAPI_KEY`；`XXAPI_BASE` 可覆盖 |
| `web_search` | pod 内 MCP 工具 | LLM 工具，只收 `query` |

## 环境变量

| 变量 | 默认 | 说明 |
|---|---|---|
| `XXAPI_KEY` | 无（必填） | 热搜接口请求头 `key: <KEY>` |
| `XXAPI_BASE` | `https://v2.xxapi.cn` | 热搜接口根 |
| `DICT_MOCK_URL` | `http://host.docker.internal:8896` | 辞典服务根 |
| `DICT_MOCK_TOKEN` | 空 | 非空则带 `Authorization: Bearer` |
| `CNKGRAPH_BASE` | `https://open.cnkgraph.com` | 古籍图谱根 |

## 脚本清单

| 脚本 | 用法 | 失败约定 |
|---|---|---|
| `scripts/hot.sh` | `hot.sh [weibo\|baidu\|bilibili\|douyin\|tieba\|all] [--limit N] [--json]` | 逐源 `HOT_SOURCE_ERROR` 到 stderr 且继续；全失败 exit 2 |
| `scripts/dict.sh` | `dict.sh <词条>` | `MOCK_SERVICE_UNREACHABLE` exit 2；`MOCK_HTTP_<code>` exit 3 |
| `scripts/cnkgraph.sh` | `cnkgraph.sh find\|book\|people\|era <参数>` | `KEYWORD_TOO_LONG` exit 1（>8 字）；`CNKGRAPH_UNREACHABLE` exit 2；`CNKGRAPH_HTTP_<code>` exit 3 |

## 启动与自检

```bash
# 辞典服务（宿主机）
cd dict_mock
GOTOOLCHAIN=auto go run .   # 默认 -mdx ./dict/历史辞典4合1.mdx；mdict 自动解析 PATH → uvx

# 脚本自检
export XXAPI_KEY=<key>
bash scripts/hot.sh all --limit 3
DICT_MOCK_URL=http://localhost:8896 bash scripts/dict.sh 崔浩 | jq '.data.found'   # true
bash scripts/cnkgraph.sh find 漏刻 | jq '.found'                                    # true
bash scripts/cnkgraph.sh era 天宝十四载 | jq -c .                                   # 李隆基 / 天宝
```

## 对外措辞（硬门槛）

用户可见文本（候选短名单、群内回复、文档正文与标题）里**不得出现实现细节**：
工具名、脚本名、命令与参数、接口/服务名、端口、错误码、字段名一律不写。

| ❌ 暴露实现 | ✅ 对外写法 |
|---|---|
| `web_search` 查到，中华网 2026-10-08 | 据中华网 2026-10-08 报道 |
| `cnkgraph.sh find` 命中 70 条 | 检索到相关记载 |
| 原文来自 cnkgraph | 原文出自《唐律疏议》卷二十七 |
| 辞典未收录该词条 / `found=false` | **不写**——一律只说「联网查询」 |
| 辞典服务不可达，降级为仅古籍检索 | **不写**；无补充材料时就事论事 |

**核心**：凡涉及史料的，对外一律说**「联网查询」**，不区分查的是哪一类库。
**不论某条在某个库里有没有，都不提那一层**——即便词典里没有，也照写"联网查询"。
书名 + 卷章 + 识典链接 + 译文照旧齐全（学术标注，不是实现细节）。

## 内部状态约定（自己看，不写进对外文本）

三态**绝不合并**（照 `insurance-finance-advisor/scripts/fetch.sh`），
但这是**判断下一步怎么做**用的，左列字样一个字都不许出现在交付文本里：

- 服务不可达 → `MOCK_SERVICE_UNREACHABLE` / `CNKGRAPH_UNREACHABLE`：跳过该步，用已有原文成文
- HTTP 4xx/5xx → `MOCK_HTTP_<code>` / `CNKGRAPH_HTTP_<code>`：自查参数后重试
- 200 但 `found=false` → 该词条不在这个库里：**无事发生**，对外照旧「联网查询」

「查询失败」不得写成「未收录」；「未命中」不等于「不存在」——这条约束的是**自己别下错结论**，
不是要写出来给用户看。

## 定时触发（可选）

```bash
cgpool calendar create "每日热搜历史选题" --at <明天 09:00 RFC3339> \
  --assignee <agentId> --prompt "跑第 1 段：拉当天热搜出候选短名单"
```

`kind` 留空自动判成 `agent_task`（Go CLI 未暴露 `--every`，无法设 recurrence）；
每日复用靠 agent 跑完后自建次日一条，创建失败如实报告。

## 免责声明

提案为写作素材整理，不构成史学研究结论；史料引用须人工按识典链接复核。
