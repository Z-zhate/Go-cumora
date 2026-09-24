# compliance-guard — 新译科技合规保密审查助手（mock 数据通路版）

落盘待审文本 → 机器扫描 + 逐条改写建议 → 法务复核卡（**不替代法务**）。
词库 = 销售话术词库 + 保密追加：`数据出境|境外服务器|用于模型训练`（high，越权承诺）、
`保密期 N 年` 无 NDA/合同/法务依据（medium）。

## 启动与自检

```bash
python3 scripts/compliance_check.py assets/sample-contract-clause.md   # 期望 exit 1（埋入 5 类命中）
python3 scripts/compliance_check.py - <<'EOF'
未经书面同意不披露甲方文档内容，数据存储于客户指定境内环境（以合同数据条款与法务意见为准）。
EOF
# 期望 exit 0
```

（本 skill 不依赖 mock 服务；承诺边界改写引用的 KB-007/008/009 条目在 `product_mock`（:8895）
`/kb?type=交付边界`，如需原文可用 `PRODUCT_MOCK_URL=http://localhost:8895` 拉取。）

## 演示路径（P2 彩排第 8 条链）

1. 扫描 `assets/sample-contract-clause.md` → exit 1（越权承诺/质量承诺/保密期缺依据/绝对化）
2. 按改写建议产出修订稿（落 `/tmp/`）→ 复跑 exit 0
3. 提法务复核卡（边界声明：不替代法务）

## 免责声明

词库为演示口径，机器扫描不构成法律意见；涉数据出境、模型训练用途、保密期限的条款一律以法务意见为准。
