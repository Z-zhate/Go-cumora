# renewal-cs — 新译科技续约与客服助手（mock 数据通路版）

续约健康检查（usage_pct / 负面工单占比 / NPS / 未闭环 follow_up）→ 续约策略卡 → 报告落盘。
数据通路接 `customer_mock`（:8894）与 `crm_mock`（:8893，新译数据集）。

## 环境变量

| 变量 | 默认 | 说明 |
|---|---|---|
| `CUSTOMER_MOCK_URL` | `http://host.docker.internal:8894` | customer_mock（档案/tickets/health） |
| `CRM_MOCK_URL` | `http://host.docker.internal:8893` | crm_mock（timeline，需 `-fixtures ./fixtures-newtranx` 启动） |

## 启动与自检

```bash
cd customer_mock && go run .                                 # :8894
cd crm_mock && go run . -fixtures ./fixtures-newtranx        # :8893
export CUSTOMER_MOCK_URL=http://localhost:8894 CRM_MOCK_URL=http://localhost:8893
bash scripts/fetch.sh "/customers/KH2025031/tickets" | jq '.data.by_sentiment'
# {"negative":3,"neutral":1,"positive":1}  ← negative 占比 60%，续约高危演示口径
```

## 演示路径

KH2025031（71 天后续约 + 负面票占比 60% + 未闭环 follow_up）→ 高危策略卡：
根因回访（GD20260912003 排队、GD20260828012 术语同步）→ 改进承诺 → 再谈续约。

## 免责声明

全部客户与工单为虚构演示数据；策略卡不构成对客户的承诺，执行前须客户成功负责人确认。
