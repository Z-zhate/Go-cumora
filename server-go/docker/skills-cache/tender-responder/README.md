# tender-responder — 新译科技投标应答助手（mock 数据通路版）

标书要求解析 → 逐条应答（引用 KB/case 条目 ID）→ 偏离三态表 → 合规扫描 → 人工复核。
数据通路接 `product_mock`（:8895）的 `/kb` 与 `/cases`。

## 环境变量

| 变量 | 默认 | 说明 |
|---|---|---|
| `PRODUCT_MOCK_URL` | `http://host.docker.internal:8895` | product_mock（/kb、/cases、/products） |

## 启动与自检

```bash
cd product_mock && go run .    # :8895
export PRODUCT_MOCK_URL=http://localhost:8895
bash scripts/products.sh "/kb?type=%E8%B5%84%E8%B4%A8"
python3 scripts/compliance_check.py assets/sample-tender.md   # 演示标书本身可作扫描输入
```

## 演示路径

1. 以 `assets/sample-tender.md`（虚构标书节选：资质/案例/参数/交付期要求各 ≥2 条）为输入
2. 跑五段工作流 → 产出应答表与偏离三态表（落 `/tmp/`，不入库）
3. 合规扫描 exit 0 后提复核卡

## 免责声明

全部资质/SLA/案例条目均为「示例-」演示口径；本技能输出为草稿，**不得直接用于真实投标**，须替换真实证照并经法务与投标负责人复核。
