# insurance-finance-advisor

中国家庭财务体检 + 保险分析 + 产品推荐的 Agent Skill（Claude Code / Codex 通用），
数据通路接本仓库的 `finance_mock`（:8891）与 `insurance_mock`（:8892）两个 mock 服务。

- 输入：客户身份证号、姓名或家庭 ID（`/lookup?id_card=` 首选，`/lookup?name=` 亦可，返回自带 id_card）
- 流程：数据获取 → 财务体检（含五险一金/个税）→ 保障缺口 → 产品九维对比与推荐 → 利益测算 → 长期经营计划与跟进节点
- 输出：六节 Markdown 报告 + cgpool 日历/看板跟进项

## 出处声明

`references/`（01-financial-health-check … 04-china-social-insurance-calibration）、
`scripts/`（social_insurance_tax.py、insurance_gap.py、financial_health.py）、
`assets/`（cities.json、report_template.md）
来自 MIT 许可的开源技能 **personal-finance-insurance-cn**（本仓库 `insurance_finance_skills/` 目录，未修改原件）。

技能自建文件：`SKILL.md`、`scripts/fetch.sh`、`scripts/insure.sh`、
`references/report-template.md`、`references/field-dictionary.md`、`references/suitability-rules.md`、本 README。

## 环境变量

| 变量 | 默认 | 说明 |
|---|---|---|
| `FINANCE_MOCK_URL` | `http://host.docker.internal:8891` | finance_mock 服务地址（pod 外本机调试用 `http://localhost:8891`） |
| `INSURANCE_MOCK_URL` | `http://host.docker.internal:8892` | insurance_mock 服务地址 |
| `CRM_MOCK_URL` | `http://host.docker.internal:8893` | crm_mock 沟通记录服务地址 |

脚本失败三态：`MOCK_SERVICE_UNREACHABLE`（exit 2，真断网才停段）/ `MOCK_HTTP_400/404: <body>`（exit 3，参数错、照 body 纠正重试）。技能会明确报错而不编造数据。

## 安装（本机）

```bash
# Claude Code
cp -r server/docker/skills-cache/insurance-finance-advisor ~/.claude/skills/

# Codex
cp -r server/docker/skills-cache/insurance-finance-advisor ~/.agents/skills/
```

Pod 内无需安装：镜像构建时 `server/docker/skills-cache` 整体 COPY 到 `/opt/skills`，
entrypoint 将 `/root/.claude/skills` 软链到 `/opt/skills`（见 `server/docker/agent-computer.Dockerfile`）。

## 快速自检

```bash
export FINANCE_MOCK_URL=http://localhost:8891 INSURANCE_MOCK_URL=http://localhost:8892
bash scripts/fetch.sh "/lookup?id_card=110101198801011234"
python3 scripts/social_insurance_tax.py --city 天津 --salary 37500 --bonus 80000 --children 1 --elderly-only-child
bash scripts/insure.sh "/products?query=重疾&page_size=5"
bash scripts/crm.sh "/customers/H-001/timeline"
```

## 免责声明

Mock 产品均为「示例-」虚构条目；家庭数据为虚构演示数据。全部输出不构成投资、税务或保险建议。
