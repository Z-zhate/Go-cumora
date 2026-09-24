# intel-weekly — 新译科技科技情报周报助手（mock 数据通路版，dogfood Mosslib 情报流程）

定题 → `/intel` 拉条目（竞品/评测/政策，12 条虚构演示）→ 逐条研判三行表 → 周报落盘 → 人工放行卡。
数据通路接 `product_mock`（:8895）。

## 环境变量

| 变量 | 默认 | 说明 |
|---|---|---|
| `PRODUCT_MOCK_URL` | `http://host.docker.internal:8895` | product_mock（/intel） |

## 启动与自检

```bash
cd product_mock && go run .    # :8895
export PRODUCT_MOCK_URL=http://localhost:8895
bash scripts/products.sh "/intel?topic=%E7%AB%9E%E5%93%81" | jq '.data.total'   # 4
```

## 定时触发（平台侧）

每周一由 `cgpool calendar create` 定时节触发 agent（确切参数以 `cgpool help` 为准）：

```bash
cgpool calendar create "情报周报（竞品/评测/政策）" --at <每周一 09:00 ISO时间> \
  --kind agent_task --assignee <ownerId> --prompt "按 intel-weekly SKILL 跑本周情报周报并提放行卡"
```

## 免责声明

全部情报条目为「示例-」虚构来源；周报不构成战略决策依据。
