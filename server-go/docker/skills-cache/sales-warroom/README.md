# sales-warroom — 新译科技销售作战室（mock 数据通路版）

每周一 agenda：汇总（线索分层 + 续约高危 + 未闭环跟进）→ 管线周报 → 卡片分派（人工指派 owner）→ 回顾。
**零新 mock**：只依赖 `customer_mock`（:8894）与 `crm_mock`（:8893）既有端点。

## 环境变量

| 变量 | 默认 | 说明 |
|---|---|---|
| `CUSTOMER_MOCK_URL` | `http://host.docker.internal:8894` | customer_mock（/leads、/customers、/customers/{id}/health） |
| `CRM_MOCK_URL` | `http://host.docker.internal:8893` | crm_mock（timeline，需 `-fixtures ./fixtures-newtranx` 启动） |

## 启动与自检

```bash
cd customer_mock && go run . && cd ../crm_mock && go run . -fixtures ./fixtures-newtranx
export CUSTOMER_MOCK_URL=http://localhost:8894 CRM_MOCK_URL=http://localhost:8893
bash scripts/fetch.sh "/customers" | jq '.data.items[].renew_date'
bash scripts/crm.sh "/customers/KH2025031/timeline" | jq '.data.open_follow_ups'
```

## 免责声明

全部管线数据为虚构演示；周报不构成业绩承诺或考核依据，分派动作以人工指派为准。
