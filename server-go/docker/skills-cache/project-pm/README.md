# project-pm — 新译科技翻译项目 PM 助手（mock 数据通路版）

项目概览 → 风险解读 → 调度建议（PM 人工定人）→ 周报落盘 → 卡片/日历。
数据通路接 `project_mock`（:8896）。

## 环境变量

| 变量 | 默认 | 说明 |
|---|---|---|
| `PROJECT_MOCK_URL` | `http://host.docker.internal:8896` | project_mock 项目/译员服务（pod 外本机调试用 `http://localhost:8896`） |

服务不可达时脚本输出 `MOCK_SERVICE_UNREACHABLE`（exit 2），技能明确报错而不编造数据。

## 启动 mock 服务

```bash
cd project_mock && go run .    # :8896
```

## 快速自检

```bash
export PROJECT_MOCK_URL=http://localhost:8896
bash scripts/pm.sh "/projects"
bash scripts/pm.sh "/projects/XM20260114/assessment"
bash scripts/pm.sh "/linguists?pair=zh-en&domain=%E4%B8%93%E5%88%A9"
```

## 安装（pod 内 / 本机）

```bash
cp -r newtranx_skills/project-pm ~/.claude/skills/    # 或 ~/.agents/skills/（Codex）
```

## 免责声明

全部项目与译员均为虚构演示数据（译员名「示例-」前缀）；调度建议不构成指派决定，一切以 PM 确认为准。
