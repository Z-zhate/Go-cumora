# presales-advisor — 新译科技售前方案顾问（mock 数据通路版）

线索分层 → 需求解析 → 能力选型 → 硬件九维 → 报价测算 → 方案建议书 → 合规复核。
数据通路接 `customer_mock`（:8894，线索）与 `product_mock`（:8895，产品/案例/KB/报价）。

## 环境变量

| 变量 | 默认 | 说明 |
|---|---|---|
| `CUSTOMER_MOCK_URL` | `http://host.docker.internal:8894` | customer_mock（/leads、/leads/{id}/score） |
| `PRODUCT_MOCK_URL` | `http://host.docker.internal:8895` | product_mock（/products、/compare、/cases、/kb、/quote） |

服务不可达时脚本输出 `MOCK_SERVICE_UNREACHABLE`（exit 2），技能明确报错而不编造数据。

## 启动 mock 服务

```bash
cd customer_mock && go run .    # :8894
cd product_mock  && go run .    # :8895
```

## 快速自检

```bash
export CUSTOMER_MOCK_URL=http://localhost:8894 PRODUCT_MOCK_URL=http://localhost:8895
bash scripts/fetch.sh "/leads/XL2026091401/score"
bash scripts/products.sh "/quote?pairs=zh-en&words=100000&domain=专利&tier=ai_review&rush=false"
bash scripts/products.sh "/products/compare?ids=HW-MT-001,HW-ME-001,HW-MV-001"
```

## 安装（pod 内 / 本机）

```bash
cp -r newtranx_skills/presales-advisor ~/.claude/skills/    # 或 ~/.agents/skills/（Codex）
```

## 免责声明

全部线索、产品、案例、价目均为「示例-」虚构演示数据；报价为区间估算（ValidDays 30 天），最终以商务确认为准。
