# 我的 Agent 团队

一个给自己用的 AI 小团队，帮助处理技术工作和日常生活。手机与 PC 使用同一份聊天和任务记录，整个团队共用一个模型 API。

## 开始使用

需要 Node.js 22+ 和 pnpm。首次安装：

```bash
pnpm install --frozen-lockfile
pnpm dev
```

打开 **http://127.0.0.1:5180**，在“团队设置”填写模型地址、模型名称和 API Key，保存后检查连接。

现有依赖已经安装时，直接运行 `pnpm dev`。也可以运行 `node scripts/personal-dev.mjs`。

## 日常只用三个入口

- **聊天**：简单问题直接回答，复杂目标选择“团队协作”。支持附加文本、代码、CSV 和 Markdown。
- **任务**：查看进度和分工，停止、重试任务，下载最终结果。
- **团队设置**：配置共用模型、个人偏好、成员名字与职责。

团队成员是协调员、技术助手、资料助手、生活规划师和检查员。协调员选择必要的成员，工作按依赖关系执行，检查后汇总成一份结果。

普通聊天通常一次模型调用；团队任务通常 4–6 次。未配置模型时可体验明确标记的演示流程。

## 手机访问

在电脑上构建并启动：

```bash
pnpm build
pnpm start:lan
```

同一 Wi-Fi 下，手机打开启动日志里的局域网地址，输入个人访问码。PC 访问 **http://127.0.0.1:5181**。手机可通过浏览器“添加到主屏幕”。Windows 防火墙需允许专用网络访问该端口。

异地使用需要部署到 HTTPS 服务或接入私人网络。当前本地启动不会自动提供公网地址。

## 技能使用

已保留 58 个通用技能包和 28 个 Seedance 子技能，完整目录及示例见 [技能文档和使用说明](docs/SKILLS.md)。财务保险、专利和 17 个行业业务技能已排除。

在聊天输入框选择“技能 ＋”，或直接输入：

```text
@skill:go 帮我分析这段 Go 代码，给出修正版本和检查步骤。
```

每次最多指定 3 个技能，服务按需读取技能说明。脚本、浏览器、媒体生成等仍需要相应工具环境。

## 项目现在只有这些部分

```text
go-cumora/
├── personal/
│   ├── web/                # 手机和 PC 共用的三页界面
│   ├── server/             # API、任务分工、模型接入、记录保存
│   ├── shared/types.ts     # 数据结构和默认团队职责
│   ├── public/             # 应用图标
│   ├── data/               # 聊天、任务、模型配置；运行后生成
│   ├── vite.config.ts      # 前端构建配置
│   └── tsconfig.json       # TypeScript 配置
├── scripts/                # 启动、构建、测试脚本
├── skills/                 # 保留的技能说明、脚本和资源
├── docs/SKILLS.md          # 技能目录与使用说明
├── .github/workflows/      # 个人版构建与测试
├── package.json            # 唯一的依赖和命令配置
├── pnpm-lock.yaml          # 唯一的依赖锁文件
├── .env.personal.example   # 可选环境配置模板
└── README.md
```

读代码从 `personal/server/team.ts`（团队协作）和 `personal/web/App.tsx`（界面）开始。模型接入集中在 `personal/server/model.ts`。

旧 Node/Go 后端、原生客户端、企业业务、行业模拟服务和旧部署脚本已删除。通用技能单独保存在 skills/，运行不需要 PostgreSQL、Redis 或 Kubernetes。

## 模型与个人数据

支持 OpenAI 兼容 Chat Completions 和 Responses。在界面选择服务商支持的协议，填写 API 基地址，例如 `https://api.openai.com/v1`，不包含最后的 `/chat/completions` 或 `/responses`。

也可复制 `.env.personal.example` 为 `.env.personal` 配置。显式设置的 `PERSONAL_LLM_*` 环境变量在启动时优先于本地设置。

聊天和任务保存在 `personal/data/state.json`，模型配置保存在 `personal/data/model.json`。API Key 仅由服务端持有，界面只显示是否已配置。整个 data 目录已排除出 Git，请作为个人数据保管。

当前交付以文本、代码和 Markdown 为主。实时网页查询、电脑命令执行、预订购买、系统提醒和 PDF/Office 解析尚未接入。

## 常用命令

| 命令 | 用途 |
|---|---|
| `pnpm dev` | 开发运行，前端 5180、服务 5181 |
| `pnpm build` | 类型检查并构建界面 |
| `pnpm start` | 运行构建后的个人助手 |
| `pnpm start:lan` | 手机与 PC 局域网访问 |
| `pnpm test` | 验证分工、模型协议、保存、取消和重试 |
| `pnpm skills:index` | 更新保留技能的目录索引 |

`node_modules/` 是安装依赖，`dist/` 是构建产物，均不进入 Git。安装缓存可重新生成。旧项目的版本历史和 MIT 许可证保留。
