# 个人 Agent 团队：技能目录与使用说明

这份文档说明当前保留了哪些技能、如何在手机或 PC 的聊天中使用，以及技能指导与真实工具执行的区别。

## 1. 当前保留范围

当前技能库有 **58 个顶层技能包、28 个 Seedance 子技能，共 86 项技能说明**。它们集中在仓库根目录 `skills/`。

已排除以下内容：

- 财务与保险：`financial-analyst`、`financial-deep-research`、`financial-reporter`、`insurance-finance-advisor`、`personal-finance-insurance-cn`。
- 专利：`patent`、`patents-search`、`patent-search-cn-us`、`patent-claims-analyzer`、`patent-pipeline`，以及 `dafang-patent-skill` 子模块。
- 全部 17 个行业业务技能：客户经营、售前、续约、销售、展会、翻译项目、投标、科技情报、合规保密、历史写作和舆情公关。

保留的技能包包含原有 `SKILL.md`、脚本、参考资料、许可证、字体、图片与示例。原文件合计约 **85 MB**，主要是 Kami 和 Seedance 的资源。没有恢复旧后端、行业服务或旧技能压缩包。

## 2. 先理解技能的作用

一个技能包通常由三部分组成：

| 内容 | 作用 |
|---|---|
| `SKILL.md` | 告诉 Agent 应采用的流程、规范、输出格式和检查方法 |
| `references/` | 更详细的参考资料、模板和技术说明 |
| `scripts/`、`assets/` | 实际工具脚本、字体、图表和示例资源 |

**当前个人版已支持按需读取 `SKILL.md`，把它作为任务指导传给团队。** 恢复 PDF、浏览器、图片或视频技能，并不会自动给模型增加对应工具。生成真实 PDF/PPTX、操控浏览器、运行脚本或调用视频服务，需要相应执行环境和工具接入。

现阶段，团队可以依据技能分析材料、编写代码、设计方案、生成 Markdown、SVG、HTML、图表代码和操作步骤。结果仍由协调员汇总。

## 3. 在聊天中怎么用

### 方法一：使用输入框中的“技能 ＋”

1. 打开聊天页面，在输入框底部选择“技能 ＋”。
2. 按分类选择一个技能，输入框会自动加入 `@skill:技能ID`。
3. 写清楚目标，必要时附加代码或文本资料。
4. 简单问题用“聊天”；需要分工、检查和汇总时用“团队协作”。

手机和 PC 使用同一套方式，每次最多指定 **3 个不同技能**。

### 方法二：直接输入技能标记

```text
@skill:go 帮我分析下面这段 Go 代码，指出并发问题并给出修正版本。
```

组合使用：

```text
@skill:fullstack-developer @skill:frontend-design
帮我设计一个个人待办网页，先明确数据结构，再给出 React 页面和 API 方案。
```

子技能也可直接使用：

```text
@skill:seedance-prompt-short
把我的视频想法整理成 Seedance 提示词，并列出需要补充的参考素材。
```

这里的 **技能 ID 使用目录名**，不是 `SKILL.md` 内可能不同的显示名称。匹配不区分大小写，例如 `@skill:Kami` 与 `@skill:kami` 都有效。同一技能重复指定只读取一次。已排除或不存在的技能会返回明确提示。

不指定技能时，继续使用普通的协调员和团队职责，不会自动加载全部技能。

### 按需读取规则

- 每次只读取指定技能的说明，不加载全部 86 项正文。
- 单个说明最多读取约 2.4 万字符，合计最多 4.8 万字符；长说明会明确标记截取。
- `references/`、脚本和图片不会自动塞入模型上下文。
- 团队成员会获得相同的指定技能指导，再按各自职责完成工作。
- 演示模式只展示流程，不调用真实模型，也不执行技能。

## 4. 推荐先用的技能组合

| 你的目标 | 建议选择 | 示例 |
|---|---|---|
| 编程与技术学习 | `fullstack-developer` 或 `go` | 分析错误、写接口、解释架构 |
| Go 并发问题 | `golang-pro` | 检查 goroutine、channel、错误处理 |
| Go 性能问题 | `golang-performance` | 基于已有 pprof/基准结果提出优化 |
| 做网页或小工具 | `fullstack-developer` + `frontend-design` | 数据结构、API、页面一起规划 |
| 改进现有界面 | `redesign-skill` 或 `impeccable` | 审查布局、文案、交互并给出修改 |
| 整理表格资料 | `excel-analysis` + `data-analyzer` | 分析导出的 CSV，设计统计与图表 |
| 准备演示稿 | `ppt-creator` | 整理讲述结构、页内容和讲者备注 |
| 整理笔记和知识 | `obsidian-markdown` | 生成可放入 Obsidian 的笔记 |
| 画流程图 | `excalidraw-diagram` | 生成流程图结构和 Excalidraw 文件内容 |
| 视频创意 | `seedance-2.0` 或 `seedance-prompt-short` | 故事、镜头、提示词与素材清单 |

设计风格技能往往有不同的字体、色彩和布局要求，通常先选一个主风格；不建议同时启用多套相互冲突的风格。

## 5. 全部顶层技能目录

下面的名称既是目录名，也是聊天中可用的技能 ID。点击名称可打开本地原始技能说明。

### 编程开发（6）

| 技能 | 用途 |
|---|---|
| [fullstack-developer](../skills/fullstack-developer/SKILL.md) | React、Node、API、数据库和全栈架构 |
| [go](../skills/go/SKILL.md) | Go 开发、接口和服务架构 |
| [golang-pro](../skills/golang-pro/SKILL.md) | Go 并发、微服务、泛型、接口与错误处理 |
| [golang-performance](../skills/golang-performance/SKILL.md) | Go 性能、内存、CPU、GC 和热点优化 |
| [goframe-v2](../skills/goframe-v2/SKILL.md) | GoFrame v2 服务、API 与数据库开发 |
| [vue-best-practices](../skills/vue-best-practices/SKILL.md) | Vue 3、Composition API、TypeScript 和工具链 |

### AI 与 Agent（5）

| 技能 | 用途 |
|---|---|
| [eino-guide](../skills/eino-guide/SKILL.md) | Eino 概念、入门和架构导航 |
| [eino-agent](../skills/eino-agent/SKILL.md) | Eino Agent、ADK、中间件与 Runner |
| [eino-component](../skills/eino-component/SKILL.md) | 模型、检索器、Embedding、工具和文档组件 |
| [eino-compose](../skills/eino-compose/SKILL.md) | Graph、Chain、Workflow、分支与并行编排 |
| [rag-engineer](../skills/rag-engineer/SKILL.md) | 知识库、切块、向量检索和 RAG 系统设计 |

### 浏览器与性能（2）

| 技能 | 用途 |
|---|---|
| [playwright](../skills/playwright/SKILL.md) | 浏览器导航、表单、截图、提取与流程验证 |
| [web-perf](../skills/web-perf/SKILL.md) | 网页性能、Core Web Vitals 和资源分析 |

### 文档与数据（6）

| 技能 | 用途 |
|---|---|
| [Kami](../skills/Kami/SKILL.md) | 简历、信件、白皮书、演示和页面的专业排版 |
| [pdf](../skills/pdf/SKILL.md) | PDF 阅读、生成、提取与视觉检查 |
| [ppt-creator](../skills/ppt-creator/SKILL.md) | 演示结构、图表、讲者备注和 PPTX 流程 |
| [excel-analysis](../skills/excel-analysis/SKILL.md) | Excel 分析、透视表、图表和表格统计 |
| [data-analyzer](../skills/data-analyzer/SKILL.md) | 结构化或非结构化资料分析、模式和结论 |
| [output-skill](../skills/output-skill/SKILL.md) | 完整代码输出、减少占位内容和截断 |

### 产品与界面（5）

| 技能 | 用途 |
|---|---|
| [frontend-design](../skills/frontend-design/SKILL.md) | 网页、组件、应用页面和前端视觉设计 |
| [product-designer](../skills/product-designer/SKILL.md) | 用户流程、原型、设计系统与可用性 |
| [product-manager-toolkit](../skills/product-manager-toolkit/SKILL.md) | 产品发现、需求、规划和交付框架 |
| [ui-ux-pro-max](../skills/ui-ux-pro-max/SKILL.md) | 多风格、多技术栈的 UI/UX 指导 |
| [impeccable](../skills/impeccable/SKILL.md) | 设计、审查、文案、适配、优化和界面打磨 |

### 设计风格（8）

| 技能 | 用途 |
|---|---|
| [taste-skill](../skills/taste-skill/SKILL.md) | 有明确设计方向的页面与改造流程 |
| [taste-skill-v1](../skills/taste-skill-v1/SKILL.md) | 原 v1 风格与行为，适合兼容旧作品 |
| [gpt-tasteskill](../skills/gpt-tasteskill/SKILL.md) | 编辑式布局、GSAP 动效和视觉层级 |
| [minimalist-skill](../skills/minimalist-skill/SKILL.md) | 简洁、温和、偏编辑式的界面 |
| [brutalist-skill](../skills/brutalist-skill/SKILL.md) | 工业、机械、瑞士排版和终端式视觉 |
| [soft-skill](../skills/soft-skill/SKILL.md) | 字体、间距、阴影、卡片和高品质视觉 |
| [redesign-skill](../skills/redesign-skill/SKILL.md) | 审查并升级现有网站或应用 |
| [stitch-skill](../skills/stitch-skill/SKILL.md) | Google Stitch 设计系统与 DESIGN.md |

### PC 布局规范（2）

| 技能 | 用途 |
|---|---|
| [ysc-pc-adaptive-spec](../skills/ysc-pc-adaptive-spec/SKILL.md) | 特定平台 1440–3840 PC 页面适配与交付规范 |
| [ysc-pc-adaptive-team](../skills/ysc-pc-adaptive-team/SKILL.md) | 对应平台的设计、前端实现与检查规范 |

这两项带有原平台约束，通用个人页面通常无需启用。

### 图片与艺术（6）

| 技能 | 用途 |
|---|---|
| [brandkit](../skills/brandkit/SKILL.md) | 品牌视觉、Logo 系统和品牌展示板 |
| [algorithmic-art](../skills/algorithmic-art/SKILL.md) | p5.js 生成艺术、粒子和交互参数 |
| [image-to-code-skill](../skills/image-to-code-skill/SKILL.md) | 根据设计图实现网页 |
| [imagegen-frontend-web](../skills/imagegen-frontend-web/SKILL.md) | 网站各分区的设计参考图指导 |
| [imagegen-frontend-mobile](../skills/imagegen-frontend-mobile/SKILL.md) | 手机应用屏幕和多页设计参考 |
| [excalidraw-diagram](../skills/excalidraw-diagram/SKILL.md) | 流程图、思维导图和 Excalidraw 内容 |

### 视频（1）

| 技能 | 用途 |
|---|---|
| [seedance-2.0](../skills/seedance-2.0/SKILL.md) | Seedance 视频创作、提示词、素材与排错总入口 |

### 个人知识管理（6）

| 技能 | 用途 |
|---|---|
| [obsidian](../skills/obsidian/SKILL.md) | Obsidian 笔记、任务和知识组织 |
| [obsidian-automation](../skills/obsidian-automation/SKILL.md) | 笔记链接与知识管理自动化方案 |
| [obsidian-bases](../skills/obsidian-bases/SKILL.md) | `.base` 文件、视图、过滤和公式 |
| [obsidian-canvas-creator](../skills/obsidian-canvas-creator/SKILL.md) | Canvas、思维导图与空间组织 |
| [obsidian-cli](../skills/obsidian-cli/SKILL.md) | 使用 Obsidian CLI 管理资料与插件开发 |
| [obsidian-markdown](../skills/obsidian-markdown/SKILL.md) | 双向链接、嵌入、Callout、属性和 Markdown |

### Cloudflare（10）

| 技能 | 用途 |
|---|---|
| [cloudflare](../skills/cloudflare/SKILL.md) | Workers、Pages、存储、AI、网络与基础设施 |
| [cloudflare-one](../skills/cloudflare-one/SKILL.md) | Access、Gateway、WARP、Tunnel 等 Zero Trust 工作 |
| [cloudflare-one-migrations](../skills/cloudflare-one-migrations/SKILL.md) | VPN、SWG、SASE 向 Cloudflare One 迁移 |
| [cloudflare-email-service](../skills/cloudflare-email-service/SKILL.md) | 邮件发送、路由与应用集成 |
| [agents-sdk](../skills/agents-sdk/SKILL.md) | 在 Workers 上开发有状态 Agent |
| [durable-objects](../skills/durable-objects/SKILL.md) | 有状态协调、RPC、SQLite、Alarm 和 WebSocket |
| [sandbox-sdk](../skills/sandbox-sdk/SKILL.md) | 安全代码执行、文件和交互开发环境 |
| [workers-best-practices](../skills/workers-best-practices/SKILL.md) | Workers 代码和配置的最佳实践 |
| [wrangler](../skills/wrangler/SKILL.md) | Workers 及相关资源的 CLI 管理 |
| [turnstile-spin](../skills/turnstile-spin/SKILL.md) | Turnstile 验证码前后端集成 |

### 技能开发（1）

| 技能 | 用途 |
|---|---|
| [skill-creator](../skills/skill-creator/SKILL.md) | 创建、改进和评估技能 |

## 6. Seedance 的 28 个子技能

每项都可用 `@skill:下表名称` 指定。完整说明位于 `skills/seedance-2.0/skills/对应目录/SKILL.md`。

| 子技能 ID | 用途 |
|---|---|
| `seedance-prompt` | 完整提示词设计 |
| `seedance-prompt-short` | 简短单镜头提示词 |
| `seedance-sequence` | 多镜头与序列规划 |
| `seedance-continuation` | 续接前一个片段 |
| `seedance-characters` | 人物与角色一致性 |
| `seedance-style` | 风格与视觉方向 |
| `seedance-recipes` | 常见场景与制作配方 |
| `seedance-pipeline` | 端到端制作流程 |
| `seedance-camera` | 镜头、构图与运镜 |
| `seedance-lighting` | 光照设计 |
| `seedance-motion` | 动作与运动 |
| `seedance-vfx` | 视觉特效 |
| `seedance-audio` | 声音、对白与音频 |
| `seedance-antislop` | 减少泛化、粗糙和模板式表达 |
| `seedance-filter` | 内容限制与可用表达 |
| `seedance-copyright` | 版权和参考内容边界 |
| `seedance-troubleshoot` | 排错与失败诊断 |
| `seedance-interview` | 访谈视频设计 |
| `seedance-interview-short` | 简短访谈流程 |
| `seedance-examples-zh` | 中文示例 |
| `seedance-examples-ja` | 日文示例 |
| `seedance-examples-ko` | 韩文示例 |
| `seedance-vocab-en` | 英文术语 |
| `seedance-vocab-es` | 西班牙文术语 |
| `seedance-vocab-ja` | 日文术语 |
| `seedance-vocab-ko` | 韩文术语 |
| `seedance-vocab-ru` | 俄文术语 |
| `seedance-vocab-zh` | 中文术语 |

## 7. 需要外部工具的技能怎么使用

| 技能类型 | 常见外部依赖 | 当前个人版中的使用方式 |
|---|---|---|
| PDF、PPT、排版 | Python 库、Marp、浏览器渲染或转换工具 | 先生成结构、文本或脚本；真实文件生成需在工具环境执行 |
| 浏览器与性能 | Playwright CLI、浏览器、Chrome DevTools MCP | 先生成自动化脚本与检查方案，当前服务不会操控浏览器 |
| Obsidian 自动化 | 本机 Obsidian、CLI、Vault 目录 | 生成笔记与流程；直接读写 Vault 需外部接入 |
| 图片、品牌、视频 | 图片生成工具、Seedance 服务和相应凭证 | 生成设计方向、代码或提示词；真实媒体生成需对应服务 |
| Cloudflare | Cloudflare 账户、Wrangler 或相关 API | 生成配置与操作步骤；实际部署需在授权环境执行 |
| 编程和数据分析 | 对应语言运行时与数据文件 | 产出代码、分析和步骤；运行与验证需工具环境 |

使用包内脚本前，先阅读对应 `SKILL.md` 和脚本参数。原文中 `$CODEX_HOME/skills/...` 等路径应换成当前项目的 `skills/...`。Shell 脚本需要 Bash/WSL，不能直接当作 PowerShell 命令运行；Python 与 Node 脚本的额外依赖按各技能说明安装。

当前文件附件支持文本、代码、CSV 和 Markdown，不直接解析 PDF、Excel 或 Office 二进制文件。可先导出为文本或 CSV，再交给团队分析。

## 8. 维护与检查

```bash
pnpm skills:index
pnpm build
pnpm test
```

`skills:index` 根据当前保留清单更新 `skills/catalog.json`。`skills/provenance.json` 记录恢复来源、排除清单和原始文件统计。

API `/api/skills` 返回技能索引，沿用个人服务的访问码鉴权。修改 `SKILL.md` 后，正文在下一次任务中读取；修改名称、简介或目录后应重新生成索引。

当前索引脚本维护这份固定的保留清单。新增或重命名技能目录时，也需同步调整 `scripts/personal-skills.mjs` 中的分组清单。

技能不属于前端静态资源，默认不会把全部字体、图片和说明打进网页，也不会向浏览器公开整个目录。

## 9. 常见问题

**为什么选了 PDF 技能，仍没有生成 PDF？**

技能说明指导方法，文件生成还需要真实工具。可以让团队生成文本和转换脚本，再在相应环境运行。

**为什么显示“未找到技能”？**

使用目录 ID，例如 `minimalist-skill`，而不是其显示名称 `minimalist-ui`。排除的财务保险、专利和行业技能也会显示未找到。

**技能越多是否越好？**

每次选与目标最相关的 1–2 项通常更清楚。额外技能会增加上下文，设计风格之间还可能冲突。

**为什么项目体积增加了？**

恢复了你要求保留的完整资源包，约 85 MB。核心个人应用仍保持轻量，技能按需读取，完整资源不会在启动时全部加载。
