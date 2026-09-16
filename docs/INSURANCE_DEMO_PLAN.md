# 保险/财务规划助手 Demo 实施计划（v3 · server-go 基准）

> 基准分支：`new_protcol`（协议已由 cumora 更名为 cgpool：CLI、环境变量、redis channel、镜像名全部是 `CGPOOL` 前缀；`CUMORA_*` 在 server-go 已零残留）。
> 证据规则：Go 侧锚点均在本分支实读；外部仓库结论为实抓（未抓到处显式标注）。

---

## 0. 结论（9 条）

1. **Go 后端拥有 agent 的完整控制面**：pod 编排（`internal/computer/orchestrator.go`）、`/runtime/*`（`internal/runtime/server.go:358`）、CLI 分发（`internal/agent/climain.go:94 RunCLI`）、技能存储（`internal/agent/skills.go:49-53`）、BYOA daemon（`internal/computer/daemon.go:106`，仅库）。
2. **唯一不在 Go 里的环节**：cloud pod 的大脑容器是 Node bundle（`server/docker/agent-computer.Dockerfile:156-157` + `entrypoint:240` 跑 `node /app/agent-computer.cjs`，源码 `server/src/agents/runtime/pod-agent.ts:64-67,180-184`）。它是既定架构——但决定了「pod 内 codex」必须改 Node，而「Go 内 codex」走 BYOA。
3. **数据通道**：`server-go/internal/demo/`（fixtures + 纯函数 + 规则库）为唯一真源；对外两态——
   - **主用**：`cgpool demo …` CLI 子命令，Go 进程内直接调 `internal/demo`。pod agent（镜像 curl shim → `POST /runtime/cli`）与 BYOA agent（`agenthome.go:109 ShellShim`）**走同一实现、同一数据、同一权限模型**，零网络、零 env 注入、零 curl/jq/python。
   - **备用**：`server-go/cmd/demoapi/`（同 package 的薄 HTTP 壳，给人/前端/其它系统；第二个二进制的现成范式见 `cmd/documents`）。
4. **零 schema 变更**：fixtures 用 `//go:embed` 进二进制；`migrations/` 仍是 2 个文件（`00001_schema.sql`、`00002_username_password.sql`），不建表。
5. **codex（Go-native 路径 C1′）**：`CodexEngine` 已完整实现（`internal/computer/codex_engine.go:63 NewCodexEngine`；`Send/Close/Alive/SessionID` 与 Claude 引擎对齐；`StandingPrompt → developerInstructions` 在 `:410-412`），**只差三处接线**：daemon 引擎选择、BYOA 的 CLI 入口、standing prompt。约 200-300 行 Go，且顺带补上 README 的迁移缺口（Go 侧 BYOA 只有库、无 pair/run 入口）。
6. **备选 C2′（最省）**：不碰 codex，agent 跑 cloud pod + `engine='claude'`（`cmd/server/main.go:269-281` 注入 `CGPOOL_AGENT_ENGINE=claude`），技能烘进镜像。0 代码。
7. **agent 形态**：先建 **1 个专业 agent**（4 个技能），`engine` 按 §3 选；P5 再拆 4 角色。
8. **合规人工放行已具备**：`cgpool card add --assign <持牌人>` 唤醒人、人评论 `@agent` 唤醒 agent（`internal/agent/card.go:144`、`internal/agent/agenda.go:177`），零改动。
9. **算力归 Go**：缺口/IRR/现金流/流动性/教育金/养老金由 `internal/demo/compute.go` 纯函数算，LLM 只做选择与叙述；响应 `source` 为契约字段。

---

## 1. 事实基线：Go 后端负责什么、不负责什么

| 能力 | 归属 | 证据 |
|---|---|---|
| REST/WS 人类面 | Go | `internal/api/server.go:56 Handler()`（平铺 `mux.HandleFunc`） |
| 运行时面 + agent JWT | Go | `internal/runtime/server.go:358 Handler()`；`handleCli` 在 `internal/runtime/endpoints.go:133`；`buildRuntimeArgv` 剥 `--as`（身份钉死） |
| CLI 分发 | Go（服务端执行） | `internal/agent/climain.go:94 RunCLI`；扩展点 `case "tasks"` 在 `:365`，`cliHelp()` 在 `:394`，`CliResult` 在 `:44-50` |
| 技能存储/读写 | Go | `internal/agent/skills.go:49-53`（`agent_workspace` 行 `skills/<name>/SKILL.md`）、`:133 SkillRead` |
| pod manifest 与 env | Go | `internal/computer/orchestrator.go:71-157`（env `:103-108`，`ExtraEnv` 合并，`CGPOOL_AGENT_NAMESPACE` 在 `:150`） |
| per-user pod env（免改码） | Go | `internal/api/adminusers.go:125-176`（`user_pod_configs` 读写）→ `cmd/server/main.go:205-216` → manifest |
| 引擎分支 | Go | `cmd/server/main.go:264-281`（`participants.engine='claude'` → `CGPOOL_AGENT_ENGINE=claude`，否则删除该 env）；`user_pod_configs.service` 可预设（`:527-529`） |
| BYOA daemon | Go（仅库） | `internal/computer/daemon.go:106 NewBYOADaemon`；`handleTurn` 在 `:279-403`，引擎创建 `:341`（**只调 `NewClaudeEngine`**） |
| agent home 预处理 | Go | `internal/computer/agenthome.go:28-87`（skills 拷贝 `:79-85`）、`:91 EnsureGitRepoForCodex`、`:109 ShellShim`、`:129 WriteRuntimeToken` |
| 卡片/mention 唤醒 | Go | `internal/agent/card.go:144 CardAdd`、`:187-193`（指派唤醒）、`internal/api/cardmutate.go`（评论解析）、`internal/agent/agenda.go:177` |
| pod 大脑（turn loop） | **Node** | 见 §0.2 |
| pod 内 codex CLI | 已装、未接线 | `agent-computer.Dockerfile:122`（0.153.4）、`entrypoint:205-232`（只播种 config.toml + MCP） |

---

## 2. 数据接口：Go-native 三层设计

```
internal/demo/            ← 唯一真源（fixtures embed + 纯函数 + 规则库）
   ├── cgpool demo …      ← 主用：Go 进程内调用（RunCLI case），pod / BYOA 通吃
   └── cmd/demoapi        ← 备用：薄 HTTP 壳，给人/前端/其它系统
```

### 2.1 `internal/demo`（新增 Go 包）

```
server-go/internal/demo/
  fixtures/                 household.json accounts.json liabilities.json policies.json
                            cashflow.json goals.json interactions.json
                            insurance-products.json wealth-products.json
                            compliance-rules.json sources.json
  fixtures.go               //go:embed fixtures/*.json + 加载与按 id 索引
  model.go                  Household / Member / Account / Liability / Policy / Cashflow /
                            Goal / Interaction / InsuranceProduct / WealthProduct / Rule / SourceRef
  compute.go                Gap / Benefit(IRR, 现金流) / Liquidity / Allocation / Education / Retirement
  compliance.go             规则加载 + 命中计算（正则/关键词 + span）+ verdict + missing_citation
  audit.go                  source 注入与断言（缺 source 直接报错，保证契约）
  http.go                   （可选）http.Handler，供 cmd/demoapi 与主服务复用
  demo_test.go              纯函数单测 + 2 个已知算例
```

要点：无 DB、无网络依赖，`go test ./internal/demo/...` 离线可跑。

### 2.2 主用通道：`cgpool demo`（CLI 子命令）

| 命令 | 说明 |
|---|---|
| `cgpool demo household [H-001] [--json]` | 家庭概况 + 成员 + 资产负债汇总 + KPI |
| `cgpool demo accounts\|liabilities\|policies [--json]` | 存款/理财/基金；房贷/分期；已投保险 |
| `cgpool demo cashflow\|goals\|interactions [--json]` | 现金流 / 目标 / 沟通记录（含未决事项） |
| `cgpool demo products --type=insurance\|wealth [--category=] [--json]` | 产品库（字段化 + `clause_id`） |
| `cgpool demo gap\|liquidity\|allocation\|education\|retirement [--json]` | 计算端点（回显公式与假设） |
| `cgpool demo benefit <productId> [--age=] [--sum=] [--years=] [--json]` | 利益测算（保证/演示分列 + IRR） |
| `cgpool demo check --text "<草稿>" [--channel=wechat] [--json]` | 合规扫描（命中 + 依据 + 改写建议 + missing_citation） |
| `cgpool demo rules [--severity=] [--json]` | 规则库 |

实现锚点：`climain.go:365` 附近加 `case "demo": return cliDemo(ctx, env, args)`；`climisc.go` 加 `func cliDemo(...)`（范式见同文件 `:849 cliTasks`）；`climain.go:394 cliHelp()` 命令表补 `demo`。`--json` 输出已有先例（`skills list --json`、`calendar dispatches --json`）。身份由 JWT 钉死；数据按 `env.CompanyID` 选 fixture（多租户隔离点）。

**为什么这样最好**：pod 的 `cgpool` shim（镜像 `/usr/local/bin/cgpool`）与 BYOA 的 `ShellShim` 本来就都打 `/runtime/cli`；加子命令不需要注入任何 env、不需要重打镜像、不需要 curl。模型只需调一个命令拿结构化结果。

### 2.3 备用通道：`cmd/demoapi`（可选，P1b）

`server-go/cmd/demoapi/main.go`：`internal/demo/http.go` 路由 + bearer token；`go run ./cmd/demoapi -addr :8899 -token $X`。用途：人/前端/其他系统读数据、未来换真实数据源的替换点。**demo 主线不依赖它**。

---

## 3. 引擎：Go 后端下的 codex 路径

**Go 侧现有事实**（决定性）：`CodexEngine` 与 Claude 引擎接口对齐（`Send/Close/Alive/SessionID`、`OnHopUsage`、`Model`、`Resume`），`BYOADaemon.engine` 类型就是 `*ClaudeEngine`（`daemon.go`），`cmd/` 无 computer 入口（只有 server/documents/migrate/schemacheck）。

### C1′（推荐，若 codex 是硬指标）：Go BYOA daemon 接 codex + 补 `cmd/computer`

| 步骤 | 文件 | 改动 |
|---|---|---|
| 1 | `internal/computer/daemon.go` | 定义 `type EngineSession interface { Send(ctx, string) (EngineRunResult, error); Close() error; Alive() bool; SessionID() string }`；`BYOADaemonConfig` 加 `Engine string`（`claude`\|`codex`）、`CodexBin`、`StandingPrompt`；`engine` 字段改类型；`handleTurn`（`:341` 附近）按 `cfg.Engine` 调 `NewClaudeEngine` 或 `NewCodexEngine` |
| 2 | `internal/computer/agenthome.go` | 加 `SkillsSrc string`（默认 `/opt/skills`；macOS 本机指向仓库 `demo/skills`），把 `:79-85` 硬编码路径参数化；codex 分支调 `EnsureGitRepoForCodex` |
| 3 | `cmd/computer/main.go`（新） | `pair --code <码> --server <url>`（用 `internal/computer/registry.go` 的 `Registry.Pair`/`MintRuntimeToken`）、`run`（`PrepareAgentHome` + `WriteRuntimeToken` + 写 PATH shim + `NewBYOADaemon(...).Run(ctx)`）、`doctor` |
| 4 | 测试 | `daemon_test.go` 新增 `TestBYOADaemonCodexTurn`（复用 `codex_engine_test.go` 的 fake app-server 模式：握手→thread/start→turn/start→回帖） |

**收益不止 demo**：补上 Go 侧 BYOA 只有库的迁移缺口，让 Go 后端拥有 `claude|codex` 双引擎 BYOA。

### 备选

| 路径 | 做法 | 代价 | 适用 |
|---|---|---|---|
| **C2′（最省，先跑通）** | pod + `engine='claude'`（`main.go:269-281`），技能烘进镜像 `/opt/skills` → `/root/.claude/skills` | **0 代码**（只重建镜像；镜像名现为 `quay.io/yetoneful/cgpool-agent-computer:dev`，`main.go:196`） | codex 不是硬指标；最快看见助手在 pod 里跑 |
| C3′ | Node 的 `npx cgpool agent computer` 驱动 codex | 0 代码，但把运行面拉回 Node 工具链 | 一次性验证 |
| C4（不必） | pod 内加 codex 引擎（改 Node `pod-agent.ts`） | 改生产 turn loop + 跨语言 | 硬要求「codex 在 pod 内」 |

**建议**：P3 先 C2′ 跑通端到端，紧随其后做 C1′，两条互为回归对照。

---

## 4. Demo 数据：一个中产三口之家

**家庭**：张伟 38（互联网中层，税前 45 万/年，社保+团险：意外 50 万/住院医疗 2 万）；李娜 36（中学教师，税前 18 万/年，社保+职业年金）；张小雨 8（城乡居民医保 + 学平险）。

| 类别 | 明细 | 金额 |
|---|---|---|
| 活期/货基 | 活期 + 余额宝 | 8.0 万 |
| 定期存款 | 3 年大额存单 30 万（2.60%，2027-06 到期）、1 年定存 15 万（1.85%） | 45.0 万 |
| 银行理财 | R2 固收 20 万（基准 3.1%，2026-12 到期）、R3 混合 10 万（浮亏 −4.2%） | 30.0 万 |
| 公募基金 | 沪深300 指数 12 万（−8.5%）、债基 8 万（+2.1%）、养老目标 2035 5 万（−3.0%） | 25.0 万 |
| 股票 | 券商账户 12 万（1 只深度套牢 −32%） | 12.0 万 |
| 国债 | 储蓄国债 10 万（3 年，2.38%） | 10.0 万 |
| 自住房 | 市值 420 万；贷款余额 180 万（剩 18 年，月供 10,500） | 净值 240 万 |
| 负债 | 房贷 180 万 + 信用卡分期 3.6 万（年化 13.2%） | −183.6 万 |

**现金流**：月收入 4.6 万（税后）、月支出 2.6 万（房贷 1.05 / 教育 0.45 / 生活 0.8 / 保险 0.1 / 其他 0.2）、**月结余 ≈ 2.0 万**；年终奖 8 万。

**已有保险**：张伟 百万医疗 + 30 万重疾 + 100 万定寿（保至 60）；李娜 百万医疗（**无重疾**）；小雨 学平险 + 居民医保。→ 缺口：李娜重疾、夫妻定寿低于「房贷 180 万 + 教育 60 万 + 10 年支出替代」、无意外/失能、养老与教育金未专门规划。

**目标**：小雨 18 岁起本科 4 年（现值 60 万）；夫妻 60 岁退休后月支出 1.2 万（现值）；3 年内换房首付缺口 80 万。

**沟通记录 8 条**，未决 2 条（房贷 vs 信用卡先还哪个；教育金是否买增额终身寿）；待补 1 条（李娜 2024 年甲状腺结节 3 类未告知）。

**刻意留 5 个数据缺口**（演示「无来源不输出」与待问清单）：团险条款未提供、李娜重疾无保单、部分理财无历史收益序列、股票无持仓明细、教育金公立/私立路径未确认。

> 全部合成；`disclaimer` 为契约必备字段；输出带「演示数据」字样。

---

## 5. 技能设计（4 个，先由单 agent 承载）

目录 `demo/skills/<name>/{SKILL.md,references/,scripts/}`，构建时同步进 `server/docker/skills-cache/`（镜像 → `/opt/skills` → Claude 侧软链）。

**公共 Non-negotiables**：无来源不输出（每个数字带 `source`）；**算术只走 `cgpool demo` 计算端点**；不越权（跨角色 `@` 交接）；对外文本先过合规技能；不确定处标 `[VERIFY]`。

| 技能 | 职责 | 关键步骤 | scripts（薄壳，调 CLI） | references |
|---|---|---|---|---|
| `household-financial-profile` | 家庭财务画像与需求诊断 | `demo household/accounts/liabilities/cashflow/goals/interactions` → KPI 表（储蓄率、应急金月数、负债收入比、风险敞口、保障覆盖率）→ `demo gap` → 数据缺口与待问清单 | `profile.sh`（`cgpool demo … --json \| jq` 汇总） | `kpi-definitions.md`、`gap-formulas.md` |
| `insurance-product-advisor` | 产品对比与利益测算 | 读画像 → 硬约束筛除（等待期/健康告知/年龄/预算）→ `demo products --type=insurance` + `demo benefit <id>` → 对比矩阵 + **不推荐理由** + `clause_id` 引用 | `compare.sh`、`benefit.sh` | `product-fields.md`、`cost-index.md`（借 FDU 的成本指数法，换中国产品字段） |
| `family-planning` | 长期经营计划 | `demo gap/liquidity/education/retirement` → 方案分层（基础保障/补强/长期储蓄）→ 3 年配置节奏 → 节点落地 `cgpool calendar create` + `cgpool card add --assign <持牌人>` | `plan.sh` | `rollout-template.md`、`followup-cadence.md` |
| `policy-compliance-review` | 合规审核与来源校验 | `demo check --text …` 确定性命中 → LLM 逐条判误报 → `missing_citation` 校验 → HOLD 时开复核卡（禁止发送）→ 人工 `@approve` 后放行 | `check.sh`、`gate.sh`（开卡成功才 exit 0） | `rules-snapshot.json`、`rewrite-playbook.md` |

**规则库**：以《保险销售行为管理办法》（国家金融监督管理总局令 2023 年第 2 号，2024-03-01 施行）为基准，分 `blocker/high/medium/low`；demo 先 15-25 条样本，**权威文本由法务提供**。

**外部技能可借之处**：`googlarz/finance-assistant`（脚本承担算术 + voice/boundaries 写法 + 多客户目录组织）、`anthropics/financial-services`（财富管理 agent/skill 切分 + human sign-off 表述）、`FDU-INS/Insurance-Skills`（**仅方法论**：成本指数、多情景投影、自付预测；正文为美国口径——UL/IUL/VUL、IRC §7702A、NAIC/HIPAA/ACA）、`aAAaqwq/AGI-Super-Team`（Claude+Codex 双端技能安装做法）。`joellewis/wealth-management-plugins` **不存在（404）**；`jmsktm/claude-settings` 为个人仓库、`insurance-analyst` [待确认]，价值低。

---

## 6. server-go 改动清单（逐文件）

| # | 文件 | 类型 | 内容 |
|---|---|---|---|
| 1 | `internal/demo/**` | 新增 | §2.1 全包（fixtures embed、model、compute、compliance、audit、单测） |
| 2 | `internal/agent/climisc.go` | 改 | 新增 `cliDemo(ctx, env, args)`（含 `--json`；范式见同文件 `:849 cliTasks`） |
| 3 | `internal/agent/climain.go` | 改 | `:365` 附近加 `case "demo"`；`:394 cliHelp()` 命令表补 `demo` |
| 4 | `internal/agent/clidemo_test.go` | 新增 | `TestCliDemoHousehold/Gap/Check`：直接过 `RunCLI`（服务端语义，不依赖网络） |
| 5 | `cmd/demoapi/main.go`（+ `internal/demo/http.go`） | 新增（可选 P1b） | 薄 HTTP 壳 |
| 6 | `internal/computer/daemon.go` | 改（仅 C1′） | `EngineSession` 接口 + `Engine/CodexBin/StandingPrompt` 配置 + `handleTurn` 分支（`:341` 附近） |
| 7 | `internal/computer/agenthome.go` | 改（仅 C1′） | `SkillsSrc` 参数化（`:79-85`）+ codex 分支 `EnsureGitRepoForCodex` |
| 8 | `cmd/computer/main.go` | 新增（仅 C1′） | `pair` / `run` / `doctor` |
| 9 | `demo/skills/**` → `server/docker/skills-cache/` | 新增 + 镜像 | 4 个技能（Dockerfile COPY 已覆盖，无需改 Dockerfile） |
| 10 | `server/docker/agent-computer-entrypoint.sh` | 改（仅当 pod 也要 codex） | Codex 段（`:205-232`）后加 `[ -e /root/.agents/skills ] \|\| ln -sfn /opt/skills /root/.agents/skills`（0.153.x 发现路径，**[待容器内验证]**） |
| 11 | **不改** | — | `migrations/`、schemacheck（表数不变）、`internal/api/server.go`（HTTP 通道可选挂载时才加一行） |

---

## 7. 人工复核闭环（零改动）

```
合规技能:  cgpool card add <reviewBoard> "复核：张家 2026-09 保障方案话术（1 处 high）" \
             --column <pendingCol> --assign <licensedHumanId> --description "<草稿全文 + 命中项>"
          # 卡片创建失败 → gate.sh exit 1 → 技能禁止 cgpool reply
人:        评论 "@policy-compliance-review approve 采用改写版 2"
合规技能:  cgpool card show <cardId> → cgpool reply "<改写文本>\n\n——\n合规复核：<cardId> 通过（规则库 vX）"
```
依据：指派即唤醒（`internal/agent/card.go:187-193`）、评论 @mention 解析（`internal/api/cardmutate.go`）、被指派/@ 卡片进入 agenda（`internal/agent/agenda.go:177`）。

---

## 8. 阶段与验收（Go 命令级）

前置：`export GOTOOLCHAIN=auto`；PG/Redis 用 `MIGRATE_DATABASE_URL`/`REDIS_URL`（注意 **Go 不读 `.env`**，必须 export 或走 `.vscode/launch.json`）；`RUNTIME_JWT_SECRET` 必设。本分支 dev 命令：`CGPOOL_DEV_API_TARGET=http://localhost:8787 npm run dev`（vite 读的正是 `CGPOOL_` 前缀，`vite.config.ts:12`）。

| 阶段 | 内容 | 验收命令与期望 |
|---|---|---|
| **P0** | 冻结 §4 数据模型 + `cgpool demo` 命令表；法务出规则样本 | 评审通过 `internal/demo/README.md` |
| **P1** | `internal/demo` + fixtures + CLI 子命令 + 单测 | `cd server-go && go test ./internal/demo/... ./internal/agent/ -run 'Demo' -count=1` 全绿；`go run ./cmd/demoapi -addr :8899 & curl …/household/H-001`；**手工对账**：缺口/IRR 用 Excel 复算 3 个数字逐位一致 |
| **P2** | 4 个技能（本机 `~/.claude/skills` 或 `~/.codex/skills` 直接跑） | 「给张伟家做一次全面体检」→ 画像 md，抽查 5 个数字可回溯到 `cgpool demo` 输出；产品对比 3 候选 + 排除理由；规划产出日历事件 + 跟进卡；含「保本保息」草稿必须 HOLD 并开卡 |
| **P3a** | C2′：pod + claude | `go run ./cmd/server` 后触发唤醒；`kubectl exec <pod> -- ls /root/.claude/skills \| grep household` 命中；`kubectl exec <pod> -- cgpool demo household --json` 有输出；群内回复由 pod 产出（`agent_log`/`tool_calls` 可见） |
| **P3b** | C1′：Go BYOA + codex | `go test ./internal/computer -run 'Codex\|BYOA' -count=1` 全绿；`go run ./cmd/computer pair --code X && go run ./cmd/computer run` → 回复由 `codex` 进程产出（`agent_log` 留痕），`cgpool demo gap --json` 在 codex 会话内被调用 |
| **P4** | 端到端 + 反向用例 | 群内一句指令 → 画像/推荐/计划/合规四段产物齐全（workspace 文件 + 日历 + 复核卡）；**反向**：注入「保证年化 5%」→ 命中 blocker → 群内**没有**客户可见回复且复核卡存在 |
| **P5（可选）** | 拆 4 agent / 条款 RAG（`agent_workspace.embedding` 的 pgvector+HNSW 基建）/ 接真实保司条款 / `demoapi` 挂主服务 / MCP 化 | 各自断言 |

---

## 9. 风险与待决

**风险**
1. **codex 若必须在 pod 内**：只能改 Node bundle（C4），与 Go 叙事冲突且动生产 turn loop。**把 codex 需求落在 BYOA（C1′）**，pod 用 claude（C2′）。
2. **CLI 输出即上下文**：`cgpool demo` 默认紧凑摘要，全量走 `--json` 存 workspace 文件；技能里明确「先摘要后按需取」。
3. **技能可见性全 pod 共享**（`/opt/skills`）：单 agent 阶段无影响；拆 4 角色时用描述做角色门禁，硬隔离走 per-agent `agent_workspace`。
4. **模型指令遵循**：技能 <300 行、算术全在 Go、输出模板强约束。
5. **合规/数据边界**：规则库为演示样本、不构成合规意见；数据全合成，输出带「演示数据」。
6. **C1′ 触达生产路径**：`daemon.go` 是 BYOA 主循环，改动保持 Claude 路径行为不变（现有 `daemon_test.go` + 新增 codex 测试双保险）。

**待决**
- **引擎**：C2′（0 代码，先跑通）还是直接 C1′（~200-300 行）？还是串行都要。
- agent 是否第一天就 4 个？（建议先 1 个）
- 规则库权威文本谁出、放多少条。
- 测算口径：保证/演示是否分列、演示利率上限按哪版（直接决定 `compute.Benefit` 字段）。
- 是否需要 `cmd/demoapi`。

---

## 10. 附录：server-go 锚点（本分支已核对）

| 事实 | 位置 |
|---|---|
| pod env 全 `CGPOOL_` 前缀；`CGPOOL_AGENT_ENGINE` 注入 | `internal/computer/orchestrator.go:107`、`cmd/server/main.go:269-281` |
| per-user pod env（`user_pod_configs`） | `internal/api/adminusers.go:125-176`、`cmd/server/main.go:205-216,497-523` |
| CLI 扩展点与 help | `internal/agent/climain.go:44-50,365,388-395`；`climisc.go:849 cliTasks` |
| 技能存储/读写 | `internal/agent/skills.go:49-53,133-136` |
| Go Claude/codex 引擎 | `internal/computer/engine.go:66`、`codex_engine.go:30-31,63` |
| daemon（Claude-only，库） | `internal/computer/daemon.go:106,279-403,341` |
| home 预处理 | `internal/computer/agenthome.go:28-87,91,109,129` |
| 卡片/mention 唤醒 | `internal/agent/card.go:144,187-193`、`internal/agent/agenda.go:177` |
| 前端代理变量 | `vite.config.ts:12`（`CGPOOL_DEV_API_TARGET`）、`.env:2` |
| 镜像名（已改名） | `cmd/server/main.go:196`（`quay.io/yetoneful/cgpool-agent-computer:dev`） |
| redis channel（已改名） | `cgpool:docs`（`climain.go:914`）、`cgpool:boards`（`climain.go:1455`） |
| pod 大脑在 Node（唯一非 Go 环节） | `server/docker/agent-computer.Dockerfile:156-157`、`entrypoint:240`、`server/src/agents/runtime/pod-agent.ts:64-67,180-184` |
