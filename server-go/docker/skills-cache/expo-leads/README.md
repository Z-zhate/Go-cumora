# expo-leads — 新译科技展会线索助手（mock 数据通路版）

名片/口述线索 → 结构化 → 查重（/lookup + /leads）→ 建档或挂靠（不静默建档）→ 24h 跟进卡 + 3 天邮件草稿 → 合规复核。
数据通路接 `customer_mock`（:8894）。

## 环境变量

| 变量 | 默认 | 说明 |
|---|---|---|
| `CUSTOMER_MOCK_URL` | `http://host.docker.internal:8894` | customer_mock（/lookup、/leads） |

## 启动与自检

```bash
cd customer_mock && go run .    # :8894
export CUSTOMER_MOCK_URL=http://localhost:8894
bash scripts/fetch.sh "/lookup?contact=2284"    # XL2026090603 邵一鸣（展会线索查重示例）
bash scripts/fetch.sh "/leads"
```

## 演示路径

录入（口述示例："语博会遇到的捷买跨境的邵经理，关心 Listing 翻译和客服会议"）
→ 查重命中 XL2026090603（展会来源，B 档）→ 合并处理 + 24h 卡 → 邮件草稿 → 合规。

## 免责声明

demo 线索均为虚构；真实名片个人信息须先脱敏，遵守最小收集与不出网约束。
