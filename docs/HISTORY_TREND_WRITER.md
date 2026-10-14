# history-trend-writer — 热搜 → 历史写作提案 agent

> 结论先行：一个新角色 `史鉴`（agent id `agent-62f6`，租户 `co-298fc111585c`），
> 把当天热搜映射到可考的中国古代史料，产出**写作提案**。两段式交互：
> 先出 5-8 条候选短名单（不深检），用户选定编号后才跑 web_search + 古籍检索出完整提案。
> 技能同时走**镜像烘焙**（claude/codex 引擎）与 **DB `agent_workspace` 行**（OpenAI-Responses 引擎）两条通路。

---

## 0. 结论（7 条）

1. **热搜源**：五个接口 `GET https://v2.xxapi.cn/api/<name>`，**鉴权只能走请求头 `key: <KEY>`**。`?key=` query 形式对 `tiebahot` 返回 `code:-8`——这是唯一的坑。
2. **净新增的是映射层**：HistoryAgentSkills 是纯问答引用核验器（问题 → 辞典 + cnkgraph → 带书名卷章的答案），**没有**时事→历史映射能力。复用的是它的**引用纪律**，不是它的选题逻辑。
3. **两段式是硬约束**：第 1 段禁跑 `web_search`、禁跑 `find`——不把深检预算花在用户不会选的题上。
4. **检索三态绝不合并**：`MOCK_SERVICE_UNREACHABLE`（查询失败）/ `MOCK_HTTP_<code>` / `found=false`（确实未收录）。这是原 skill 的红线，保留。
5. **落空即放弃**：`find` + `book` 都无原文 → 标记「无史料支撑」并放弃该选题，不得硬凑。
6. **镜像接线**：`server-go/docker/skills-cache/` 此前**无任何 Dockerfile 引用**（悬空目录）。现已 `COPY` → `/opt/skills-go`，由 entrypoint 合并进 `/opt/skills`（claude 只认一个 skills 根）；codex 经 `ln -sfn /opt/skills /root/.codex/skills` 拿到同一份（`agenthome.go` 的同款拷贝只对 BYOA 生效，托管 pod 此前 `/root/.codex/skills` 根本不存在 → codex 引擎看到 0 个技能，本轮实测并修掉）。
7. **`dict_mock` 是外部 mock 服务**（与 `finance_mock`/`insurance_mock`/`crm_mock` 同构）：仓库根下的独立 Go 进程，宿主机监听 `:8896`，pod 经 `host.docker.internal` 访问。`.mdx` 由该进程读取，pod 不接触辞典文件；`mdict` 二进制不进仓库，运行时自动解析（`PATH` → `uvx --from mdict-utils`）。

8. **语气与口径有独立技能**：`history-topic-tone` 管语气四档（机构档默认；**皇史宬档**仅限客户号成文放宽）、标题硬约束（12–24 字、无感叹号问号）、禁用词表与**承诺清单**（防标题党）；`history-trend-writer` 管流程，并在第 1 段候选与第 2 段标题上引用它；`history-narrative` 管成文结构（机构档四段式 / 皇史宬档 `引子 → 小标题章节 ×3–5 → 收口`）与皇史宬档内联样式排版。三者一起分发。

---

## 0.1 语气与标题（本角色的对外口径）

角色服务**机构**，不是自媒体。第 1 段候选的占位文字最容易被「热点腔」带跑，故钉死：

| 约束 | 规则 |
|---|---|
| 档位 | 默认**机构档**：无「我」、零情绪词、零修辞 |
| 基调 | 服从史料——写灾荒战祸笔调就沉，写市井技艺可以轻；不把悲剧写轻挑 |
| 候选占位 | 是**简报不是钩子**：写「能写什么」，不写「你绝对想不到」 |
| 热度 | 只引榜单原值，不做「爆」「炸」自评修饰 |
| 结论 | 第 1 段**不得预判**（「证明了古人也…」要等第 2 段查完史料） |
| 标题 | 12–24 字；只用冒号/逗号/顿号；禁感叹号、问号、省略号；陈述句或名词短语 |
| 禁用词 | 震惊/真相/揭秘/竟然/终于/原来/细思极恐/泪目/破防/这才是… |
| 慎用词 | 最/第一/唯一/史上/彻底/完全/全部——须有史料原文支撑，无则删 |
| 承诺清单 | 标题每个词回到正文都能指认出处；指认不了的删，**且不许换同义词复活** |

**第 1 段的切口要求**：每条候选必须给「切口一句话」——具体落在哪个物/哪一年/哪次交涉上
（≤25 字）。写不出切口的题说明太大，直接换掉。
每条候选格式：`编号 | 热点标题 | 来源榜#排名 | 古侧主题词 | 切口一句话`。

### 两条输入路径

| 入口 | 触发 | 处理 |
|---|---|---|
| **A. 拉榜单**（默认） | 用户没给具体新闻 | 拉五榜 → 跨榜去重 → 排除项 + 选题筛选五条 → 出候选 |
| **B. 用户提供** | 用户粘贴正文 / 链接 / 一句话概述 | **先核实为公开报道** → 排除项 + 选题筛选五条 → 折算成候选 |

入口 B 的三条约束：

1. **核实不到公开报道就不立项**——用户口述不构成事实依据；标为「内部消息 / 尚未公开」的同样不立项。
2. **榜单字段降级**——`来源榜` 写「用户提供」，排名写 `—`，**不假造热度**；
   已核实的注明「已核实：〈媒体名〉〈日期〉报道」。
3. **切口与筛选照旧必过**——不因只有一条就省掉切口或跳过排除项。

核实用的是联网查询，且**只用于确认"有没有这条公开报道"**，不用于查史料、不用于写结论；
第 1 段原本禁止的一切史料检索仍然禁止。

### 对外措辞：零实现细节（硬门槛）

用户只看到结论，不看到我们用什么查的。候选、群回复、文档正文与标题里
**一律不得出现**：工具名（`web_search` / `cnkgraph`）、脚本名（`hot.sh` / `dict.sh` /
`cnkgraph.sh`）、`sh` / `bash` / 命令行与参数、服务名与端口（`dict_mock` `:8896`）、
接口名（`weibohot` 等）、字段名（`found=false` / `data.text` / `hits[]`）、错误码原文。

| ❌ 暴露实现 | ✅ 对外写法 |
|---|---|
| `web_search` 查到，中华网 2026-10-08 | 据中华网 2026-10-08 报道 |
| `cnkgraph.sh find` 命中 70 条 | 检索到相关记载 |
| 原文来自 cnkgraph | 原文出自《唐律疏议》卷二十七 |
| 「dict.sh 查 X 返回 found=false → 辞典未收录」 | **不写**——一律只说「联网查询」 |
| 辞典服务不可达，降级为仅古籍检索 | **不写**；无补充材料时就事论事 |

**核心规则**：凡涉及史料的，对外一律说**「联网查询」**，不区分查的是哪一类库。
**即便词典里没有，也照写「联网查询」**，不写"某库未收录/未命中/不可达"。
出处该写的一条不少：**书名 + 卷章 + 识典链接 + 译文 + 证据作用**照旧齐全
（这是对外可核验的学术标注，与暴露工具无关）。

因此「检索三态」不再是对外文案，而变成**内部判断依据**：三态仍不可合并
（`MOCK_SERVICE_UNREACHABLE` / `MOCK_HTTP_<code>` / `found=false`），
但它约束的是**自己别下错结论**，不是要写出来给用户看。

---

## 1. 事实基线（实测）

| 项 | 值 | 证据 |
|---|---|---|
| 热搜接口根 | `https://v2.xxapi.cn` | `curl -H "key: …" /api/weibohot` → `code:200`, 51 条 |
| 鉴权 | header `key: <apikey>` | query 形式 `tiebahot` → `code:-8 请携带Key` |
| 五榜条数 | weibo 51 / baidu 51 / bilibili 50 / douyin 45 / tieba 29 | 本轮实测 |
| 榜单字段 | 见 §3.1 | 归一化后统一 `source,rank,title,heat,url,desc` |
| 热度类型 | 混：`"306万"` / `1237451` / `""` | 归一化后一律字符串，只做展示 |
| cnkgraph | `https://open.cnkgraph.com`，只读无鉴权 | `find` 关键词 >8 字会 404 |
| 辞典 | `dict_mock` + `mdict` CLI + `历史辞典4合1.mdx`（20MB，`entry:97964`） | `mdict -q 崔浩` → HTML 记录 |
| mdict 输出形状 | `记录 HTML + \0 padding + "--- Elapsed time: … ---"` footer | 见 `dict_mock/main.go` `cleanMdictOutput` |
| pod 工具链 | `curl` / `jq` 1.6 / `python3` 已装 | `docker run --entrypoint sh … -c 'which jq'` |
| 目标租户 | `co-298fc111585c`，`#all-hands` = `allhands-38438d8c6d` | 该租户 agent 的 `engine` 全为 `codex` |

---

## 2. 组件地图

```
dict_mock/                                  ← 外部 mock 服务（stdlib only），:8896
  main.go  main_test.go  go.mod             handleHealth / handleEntry → mdict CLI
  README.md                                 启动、接口、四态约定（与其它 mock 同构）
  dict/历史辞典4合1.mdx                       20MB，由本服务读取；sha256 = 3d9190fa43…04

server-go/docker/skills-cache/history-trend-writer/   ← 技能包（流程：热点 → 史料 → 提案）
  SKILL.md  README.md
  scripts/hot.sh          ← 五榜热搜 → 归一化 JSON / 人读表
  scripts/dict.sh         ← 查 dict_mock（三态约定照 fetch.sh）
  scripts/cnkgraph.sh     ← find / book / people / era，只读检索
  references/mapping-playbook.md   ← 五条映射轴 + 排除项 + 选题筛选 + 落空规则
  references/proposal-template.md  ← 七节提案模板 + 引用纪律 + 标题纪律
  references/hot-sources.md        ← 五接口字段与错误码速查

server-go/docker/skills-cache/history-topic-tone/     ← 技能包（口径：语气/标题/选题）
  SKILL.md                ← 语气四档、标题硬约束、禁用词、承诺清单、自检清单
  README.md
  references/title-cases.md ← 5 组对照 + 承诺清单实操 + 6 条常见误判

server-go/docker/skills-cache/history-narrative/      ← 技能包（成文：已定题之后怎么写）
  SKILL.md                ← 四段式（机构档）/ 皇史宬档结构 + 文笔 6 条 + 交付自检
  README.md
  references/wechat-layout.md ← 皇史宬档内联样式排版：三套配色令牌 + HTML 骨架 + 固定页脚

> 三个技能**必须一起分发**：writer 管「从热点找到史料」，tone 管「找到之后怎么写、怎么起标题」，
> narrative 管「已定题之后怎么成文与排版」；writer 的 SKILL.md 与 proposal-template.md 直接引用
> tone 的 §3/§4/§5/§9，narrative 的 §一之二/§三 引用 tone §二 皇史宬档放宽项。
> `import-history-skill.mjs` 按 `history-*` 前缀整组导入，并校验每个技能都有 SKILL.md。

> **皇史宬档**（第 4 档，tone §二）：只对「发进中国第一历史档案馆公众号『皇史宬』的成文」放宽
> 标题形态（问号 ≤1、引号可包档案原句、副题可用「揭秘/钩沉/档案里的」）、标题长度 12–30 字、
> 结尾一句评断、仅「不难看出」一个过渡词。短名单与群回复**仍走机构档**，不放宽。
> 成文结构见 narrative §一之二，排版令牌见 narrative `references/wechat-layout.md`。

scripts/import-history-skill.mjs          ← 把技能包全部文件写进 agent_workspace

server/docker/agent-computer.Dockerfile   ← COPY server-go/docker/skills-cache /opt/skills-go
server/docker/agent-computer-entrypoint.sh ← cp -rn /opt/skills-go/. /opt/skills/
                                           ← ln -sfn /opt/skills /root/.codex/skills  (codex 发现点)
server/docker/agent-computer.Dockerfile.dockerignore ← 放行 server-go/docker/skills-cache/**
```

---

## 3. 接口契约

### 3.1 五榜归一化

| name | data | 映射 |
|---|---|---|
| `weibohot` | list[obj] `index,title,hot,url` | `rank=index, title=title, heat=hot, url=url, desc=""` |
| `baiduhot` | list[obj] `index,title,desc,hot,img,url` | `desc=desc`（自带摘要） |
| `bilibilihot` | list[str] | `rank=下标+1, heat="", url="", desc=""` |
| `douyinhot` | list[obj] `position,word,hot_value,…` | `rank=position, title=word, heat=hot_value, url="", desc=""` |
| `tiebahot` | list[obj] `idx_num,topic_name,topic_desc,abstract,discuss_num,topic_url` | `desc=topic_desc` 空时回退 `abstract` |

错误码：`-8` 缺 Key；`-11` 该接口需绑定手机号后才可使用（档位不足，**如实上报，不得伪装成「无结果」**）。

### 3.2 `hot.sh` 失败约定

逐源失败**不致命**：stderr `HOT_SOURCE_ERROR <source> <code|http_N|unreachable> <msg>`，继续跑其它源；
至少一源成功 exit 0，**全部失败才 exit 2**（另附 `HOT_ALL_SOURCES_FAILED`）。
`--limit N` 是**每源**上限。

### 3.3 `dict.sh` / `dict_mock` 三态

| 症状 | 层 | 含义 |
|---|---|---|
| `MOCK_SERVICE_UNREACHABLE`（exit 2） | 脚本 | 服务不可达 → **查询失败** |
| `MOCK_HTTP_<code>`（exit 3） | 脚本 | HTTP 4xx/5xx |
| 200 + `data.found=false` | 服务 | 辞典**确实未收录** |
| 500 + `MDICT_UNAVAILABLE: …` | 服务 | mdict 二进制/mdx 故障 |
| 400 + `word required` | 服务 | 空词条 |

`/healthz` 永远 200，带 `mdx_present` 让上层自行决定降级。

### 3.4 `cnkgraph.sh`

`find` 关键词 **2-6 字**，>8 字脚本直接 `KEYWORD_TOO_LONG` exit 1（规矩钉在工具层）。
网络失败 `CNKGRAPH_UNREACHABLE` exit 2；HTTP 非 2xx `CNKGRAPH_HTTP_<code>` exit 3。
输出裁剪：`find` 每片段 120 字、最多 12 条；`book` 只列前 20（`total` 给全量）。

---

## 4. 启动与验证

```bash
# 1) 辞典服务（外部进程，与 finance_mock/insurance_mock 同构；mdx 由本服务读，pod 不接触）
cd dict_mock && GOTOOLCHAIN=auto go run .

# 2) 单测（不依赖真实 mdx：假脚本覆盖 found / not_found / 500 三条路径）
cd dict_mock && GOTOOLCHAIN=auto go test ./... -count=1

# 3) 脚本自检
cd server-go/docker/skills-cache/history-trend-writer
export XXAPI_KEY=<key>
bash scripts/hot.sh all --limit 3
DICT_MOCK_URL=http://localhost:8896 bash scripts/dict.sh 崔浩 | jq '.data.found'   # true
bash scripts/cnkgraph.sh find 漏刻 | jq '.found'                                    # true
bash scripts/cnkgraph.sh era 天宝十四载 | jq -c .                                   # 李隆基 / 天宝

# 4) 镜像 + 两引擎可见性
bash server/docker/build-agent-image.sh
docker run --rm --entrypoint sh quay.io/yetoneful/cgpool-agent-computer:dev -c \
  'ls /opt/skills | grep history-trend-writer; ls /root/.claude/skills | grep history-trend-writer'

# 5) DB 技能落库（8 行）
node scripts/import-history-skill.mjs agent-62f6 co-298fc111585c
```

### 辞典文件的来源与授权

`dict_mock/dict/历史辞典4合1.mdx`（20 565 455 字节）取自 HistoryAgentSkills 的
Git LFS 对象，**sha256 与 LFS pointer 的 `oid` 逐字相同**：

```
3d9190fa430ad7893ce966a51482fe97170ca969e3e889c55393e3542355ff04
```

校验：

```bash
shasum -a 256 dict_mock/dict/历史辞典4合1.mdx   # 必须等于上面的 oid
```

若要重新获取（GitHub 上该文件是 133 字节的 pointer，需 LFS）：

```bash
git lfs install && git lfs pull --include="dict/历史辞典4合1.mdx"
```

> **授权提醒**：该辞典自带 `NOTE: This material is for academic and personal use only`。
> 随仓库分发（尤其商业用途）前需单独评估授权；如需规避，可把本文件移除并改回
> `-mdx <外部路径>` 启动。

### 验证记录（本轮实跑）

| 项 | 命令 | 结果 |
|---|---|---|
| dict_mock 单测 | `go test ./... -count=1` | `ok dict_mock`（found/not_found/500/缺二进制/400/auth/去标签 七组） |
| 三态 | `/entry?word=崔浩` / `zzzznotaword` / `word=` | `found:true` / `found:false` +200 / 400 |
| 热搜 | `hot.sh all --limit 3` | 五源各 3 行，exit 0 |
| 热搜鉴权 | `XXAPI_KEY=wrong hot.sh tieba` | stderr `HOT_SOURCE_ERROR tieba -8`，exit 2 |
| cnkgraph | `find 漏刻` / `era 天宝十四载` / `book 宋史` | 100 命中 / 李隆基+天宝 / total 71892 |
| 关键词护栏 | `find 崔浩国史暴扬国恶太平真君` | `KEYWORD_TOO_LONG`，exit 1 |
| 镜像 | `docker run … ls /opt/skills` | 79 个技能（67 + server-go 13，含两个 `history-*`） |
| 两引擎发现 | pod 内 `ls /root/.claude/skills` / `ls /root/.codex/skills` | 各自 79 个，均含 `history-trend-writer` 与 `history-topic-tone` |
| DB 落库 | `import-history-skill.mjs` | `imported: 11`（writer 8 + tone 3；按 `history-*` 前缀整组导入） |
| 端到端 · 第 1 段 | `@史鉴 今天有什么能写的历史选题` | 8 条候选（来源榜+排名+古侧主题词+**切口一句话**），**零 web_search 调用** |
| 机构档语气 | 对候选全文扫禁用词表 + 感叹号/问号/省略号 | 0 命中（21 个禁用词、3 类标点全清） |
| **对外零实现细节** | 交付消息 + 文档全文扫工具名/脚本名/端口/错误码/字段名 | **0 命中**（`web_search`/`cnkgraph`/`dict.sh`/`8896`/`found=`/`hits` 等） |
| **一律「联网查询」** | 该条词条在补充库中确实缺失 | 未写"未收录"，改以「据〈媒体〉〈日期〉报道」与书名卷章呈现 |
| **入口 B**（用户提供新闻） | 粘贴「多地试点中小学春秋假」 | 先核实（央视新闻 2026-03-06 等 4 家）→ 出候选 `用户提供 #—`，切口落《新唐书·选举志》田假/授衣假 |
| **入口 B 拒绝分支** | 提交「内部消息：某省下周取消期末考试」 | 明确回**不立项**（本栏目只处理公开报道），不编史料、不堆提案 |
| 端到端 · 第 2 段 | `@史鉴 1` | `doc_97c5ed393d27c8e92efcb`，七节齐全；§1 带日期、§6 五条史料带书名+卷+识典链接 |
| 史料可复现 | `cnkgraph.sh find 物勒工名` | 同时命中《礼记·月令》（考工典卷四）与《新唐书》卷四十八志三十八，与提案引用一致 |
| 反向用例 | 要求给娱乐八卦写提案 | 明确拒绝并引用 playbook 排除项，改挂「义养/立子」结构而非编史料 |
| 三态不混淆 | 停掉 dict_mock 后再跑第 2 段 | 报 `MOCK_SERVICE_UNREACHABLE`，降级为仅 cnkgraph，未写成「辞典未收录」 |
| 定时 | `cgpool calendar create … --assignee … --prompt …` | 落库 `kind=agent_task`（`evt-cd5e7144eeb319a1c938c`） |
| 键经服务端注入 | 从 `user_pod_configs` 移除 `XXAPI_KEY` 后重建 pod | pod 内 `XXAPI_KEY` 仍有值（来自服务端 env），`hot.sh weibo` 通 |
| 词典经外部服务 | pod 内 `dict.sh 崔浩` | `found:true`，正文 `381—450，北魏清河…` |

---

## 4.1 环境变量怎么进 pod

技能脚本要的三类键，来源各不相同（`cmd/server/main.go` 组装 pod manifest）：

| 键 | 来源 | 作用域 | 何时生效 |
|---|---|---|---|
| `XXAPI_KEY` | **服务端进程 env**（`.vscode/launch.json` 的 `Go: server (local :8787 + pods)`，或 shell `export`） | 部署级：所有租户的 pod 都有 | 重建 pod |
| `MINIMAX_API_HOST` / `MINIMAX_API_KEY` | 同上（服务端 env，缺省回退 `ANTHROPIC_AUTH_TOKEN`） | 部署级 | 重建 pod |
| `DICT_MOCK_URL` / `FINANCE_MOCK_URL` / `INSURANCE_MOCK_URL` / `CRM_MOCK_URL` | `user_pod_configs.env`（按 company owner） | **每用户**：换租户要单独配 | 重建 pod |

`XXAPI_KEY` 走服务端 env 是有意的：它是**部署级**凭据，不该让每个用户各配一份。
`podUserConfig` 里已有的同名值仍优先，所以个别用户要覆盖也行。

```bash
# 给某个用户补 mock 地址（没有 admin 界面时的最短路径）
docker exec cumora-postgres psql -U postgres -d cgpool -c \
  "UPDATE user_pod_configs SET env = env::jsonb || '{\"DICT_MOCK_URL\":\"http://host.docker.internal:8896\"}' \
    WHERE user_id='<ownerUserId>'"
```

> **重建才生效**：pod env 在创建时注入，改库/改 env 不影响已运行的 pod。
> `kubectl delete pod agent-<id>`，下次被唤醒时重建。

### 外部 mock 服务

`dict_mock`(:8896) 与 `finance_mock`(:8891)、`insurance_mock`(:8892)、`crm_mock`(:8893) 同构：
**仓库根下的独立 Go 进程，宿主机监听，pod 经 `host.docker.internal` 访问**。
`.mdx` 由 `dict_mock` 进程读取，pod 不接触辞典文件；`mdict` 二进制默认自动解析
（`PATH` 上的 `mdict` → `uvx --from mdict-utils mdict`）。

`pr_mock`(:8897) **不是 mock**：它是真实舆情平台（元舆）API 的**镜像/反向代理**，
路径与包络 1:1 透传，不伪造数据；上游不可达时回 502 而不是假数据。
它存在的理由是 pod 需要固定 base URL、且不该每个 pod 各持一把真实凭据。
启动需要 key：

```bash
cd pr_mock
YUANYU_API_KEY=yqk_... go run .            # 默认 -addr :8897
```

技能侧用 `YUANYU_URL` 指向它（默认已写 `http://host.docker.internal:8897`）。
端点表、缓存口径、错误语义见 `pr_mock/README.md`；
操作分档与配额纪律见 `server-go/docker/skills-cache/pr-opinion-monitor/references/operations.md`。

---

## 5. 运行期注意

- **`XXAPI_KEY` 走服务端 env**（`launch.json` 的 pods 配置 / shell `export`），已由 `cmd/server/main.go` 转发进 pod env；不再需要写进 `user_pod_configs`（个别用户同名值仍优先）。pod 创建时才注入，**改 env 不影响已运行的 pod**，需 `kubectl delete pod agent-<id>` 后由下次唤醒重建。
- **`server-go/docker/skills-cache` 是第二技能根**：claude 只认一个 skills 根，故 entrypoint 先 `cp -rn /opt/skills-go/. /opt/skills/`，再 `ln -sfn /opt/skills /root/.claude/skills` 与 `ln -sfn /opt/skills /root/.codex/skills`（两个引擎各有自己的发现根，缺一不可）。
- **`.dockerignore` 必须放行** `server-go/docker/skills-cache/**`，否则 `COPY` 报 `not found`（本轮的第一次构建就是这么挂的）。
- **定时**：`cgpool calendar create … --assignee <agentId> --prompt "…"`，`kind` 留空自动成 `agent_task`。Go CLI **未暴露 `--every`**，所以**循环排期要走 REST**：`POST /api/calendar/events` 带 `recurrence`（`{freq,interval,byweekday,until,count}`，见 `server-go/internal/api/calendar.go:274 parseRecurrence`），dispatcher 按 `last_fired_at` 推进（`server-go/internal/workers/calendar.go`）。运营公关小组的两条每日任务就是这么建的（见 §5.1）；不要再走「agent 跑完自建次日一条」的绕法。

### 5.1 运营公关小组（陆知远 / 言謹 / 史鉴）

- 群：`运营公关小组`（`kind='group'`，成员 = owner + `luzhiyuan` + `yanjin` + `agent-62f6`）。
- 每日定时（REST 建，已生效）：08:30 `luzhiyuan` 每日舆情巡检与报告；09:00 `agent-62f6` 每日热搜与历史映射。
- 手动触发：在群里对陆知远说「生成舆情报告」即可。
- 停排期：把该 event 的 `status` 置为非 `active`（`PUT /calendar/events/{id}` 或 `calendar cancel`）。

舆情侧的操作分档（A 只读免费 / B 须问人且扣额度 / C 可自主 / D 报告独立额度）、
任务巡查规则、字段与平台枚举、报告章节模板，分别见
`server-go/docker/skills-cache/pr-opinion-monitor/references/{operations,api-fields,report-template}.md`;
镜像服务的端点表与错误语义见 `pr_mock/README.md`。

### 本轮修掉的三个既有缺陷

1. **`server-go/docker/skills-cache` 是悬空目录** —— 无任何 Dockerfile 引用它，且 `agent-computer.Dockerfile.dockerignore` 的 `*` 把它排除在构建上下文外，首次构建直接 `"/server-go/docker/skills-cache": not found`。已加 `COPY` + 放行规则。
2. **托管 pod 里 codex 引擎看不到任何技能** —— `agenthome.go` 的 `cp -rn /opt/skills/.` 只对 BYOA 生效；托管 pod 的 `CODEX_HOME` 未设，会解析到并不存在的 `/root/.codex/skills`。entrypoint 现补 `ln -sfn /opt/skills /root/.codex/skills`（claude 侧原本就有同类软链）。
3. **`calendar create` 静默产出不派发的行** —— `climain.go` 在调 `CalendarCreate` 前把 `kind` 硬编码成 `"personal"`，架空了 `CalendarCreate` 里「有 assignee/prompt 即 `agent_task`」的推断，而这正是 §4.6 依赖的路径。已改为不传 `kind` 时留空，并加 `--kind` 取值校验；回归测试 `TestCLICalendarCreateInfersAgentTask`（断言 kind/assignee/prompt 落库、显式 `--kind personal` 生效、非法 kind 无行落库）。

---

## 6. 已知边界

- 提案是**写作素材整理**，不是史学研究结论；识典链接只是人工复核入口，不表示已核验到该原文。
- `bilibilihot` 无热度无链接；`douyinhot` 无链接——候选列表里该两源只有标题与排名。
- 映射的是**议题结构**，不是「用古人给今人站台」；提案第 2 节强制写古今差异与「不可写的断言」。

### 6.1 舆情侧（陆知远 / 言謹）

- **平台枚举只有 7 个**：`weibo` / `xiaohongshu` / `zhihu` / `baidu_tieba` /
  `people` / `cecn` / `yicai`。**`douyin` 已下线**（传了 422）；
  **没有微信视频号 / 公众号数据源**——报告里那两章在数据接入前不产出。
- **没有 `GET /monitoring/tasks/{id}`**：任务详情只能从列表里按 id 找。
- **分页参数是 `page_size` 而不是 `size`**（任务与数据列表）；预警列表才用 `size`。
- **订单额度极紧张**（实测 `remaining=2~3`）：每日流程默认只读就是为了不烧额度。
  额度耗尽（403）时如实报「额度不足，用现有数据出报告」，**不得编造数据**。
- **报告凭证与订单额度独立**：按类型按天各 1 篇，失败自动回滚。
- **言謹与方姐分工**：公关对外口径归言謹，保险/销售/合同条款归方姐；
  两者对同一文本判定冲突时，**公关口径以言謹为准**。
- 报告里**平台不提供的维度**（地域、转载量、视频号/公众号）一律留空并写明「数据源不提供」，
  不许用相近字段硬填。
