# account-advisor — 新译科技客户经营助手（mock 数据通路版）

面向政企客户经理的一体化客户经营技能：数据获取 → 客户体检 → 风险与缺口 → 方案切入 → 经营节奏 → 合规产出。
数据通路接本仓库三个 mock 服务：`customer_mock`（:8894）、`product_mock`（:8895）、`crm_mock`（:8893，新译数据集）。

- 输入：客户 ID（KH2025xxx）或联系人手机尾号/姓名
- 输出：画像卡 + 风险 Top3 + 方案切入理由卡 + 经营节奏（cgpool 日历/卡片）+ 六节报告（过合规检查）

## 环境变量

| 变量 | 默认 | 说明 |
|---|---|---|
| `CUSTOMER_MOCK_URL` | `http://host.docker.internal:8894` | customer_mock 客户档案服务（pod 外本机调试用 `http://localhost:8894`） |
| `PRODUCT_MOCK_URL` | `http://host.docker.internal:8895` | product_mock 产品/案例/知识库服务 |
| `CRM_MOCK_URL` | `http://host.docker.internal:8893` | crm_mock 沟通记录服务（新译数据集） |

服务不可达时脚本输出 `MOCK_SERVICE_UNREACHABLE`（exit 2），技能会明确报错而不编造数据。

## 启动 mock 服务（三个终端）

```bash
cd customer_mock && go run .                                   # :8894
cd product_mock  && go run .                                   # :8895
cd crm_mock      && go run . -fixtures ./fixtures-newtranx     # :8893，新译数据集
```

`crm_mock` 不带 `-fixtures` 时回退内嵌保险数据（原 demo 不受影响）。

## 快速自检

```bash
export CUSTOMER_MOCK_URL=http://localhost:8894 PRODUCT_MOCK_URL=http://localhost:8895 CRM_MOCK_URL=http://localhost:8893
bash scripts/fetch.sh "/lookup?contact=6021"
bash scripts/fetch.sh "/customers/KH2025031/health"
bash scripts/products.sh "/products/compare?ids=AG-ED-001,AG-TR-001"
bash scripts/crm.sh "/customers/KH2025031/timeline"
echo "翻译准确率达到99%" > /tmp/t.md && python3 scripts/compliance_check.py /tmp/t.md   # 期望 exit 1
```

## 安装（pod 内 / 本机）

```bash
# Claude Code
cp -r newtranx_skills/account-advisor ~/.claude/skills/
# Codex
cp -r newtranx_skills/account-advisor ~/.agents/skills/
```

pod 内批量导入走 `import-local-skills.mjs`（镜像构建时把技能目录 COPY 到 `/opt/skills`，
entrypoint 软链到 `/root/.claude/skills`，机制同 `insurance-finance-advisor`）。

## 免责声明

全部客户、产品、案例、资质条目均为「示例-」虚构演示数据；全部输出不构成真实商务承诺，报价以商务确认为准。
