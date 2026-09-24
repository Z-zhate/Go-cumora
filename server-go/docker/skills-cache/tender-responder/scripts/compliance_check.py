#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""
合规检查器（投标应答 demo 口径）：在销售话术词库基础上追加标书场景规则，
识别违规表述、缺来源的关键数字与缺知识库佐证的资质表述。

用法:
  python3 compliance_check.py response.md [more.md ...]
  cat draft.md | python3 compliance_check.py -

退出码: 0=无高风险/中风险发现; 1=存在需修改项; 2=用法或文件错误。
词库为演示口径，真实投标需按招标文件与公司合规规定扩充。
"""

import argparse
import json
import re
import sys

# (正则, 严重度, 类别, 说明)
RULES = [
    (r"翻译准确率|准确率.{0,4}(达到|99|100)|零误差|保证交付质量|出版级质量保证",
     "high", "质量承诺", "对翻译/交付质量作确定性承诺，可诉且不可兑现；改为引用 SLA 条目或过程指标"),
    (r"竞品.{0,8}(不行|落后|差)|吊打|碾压|远超同行",
     "high", "贬损竞品", "贬低竞争对手违反广告法与商业道德；只做己方可证事实陈述"),
    (r"客户名单|在用客户包括|我们的客户有",
     "high", "未授权披露", "未经客户书面授权披露其名称/名单涉嫌违反保密义务；引用 /cases 的「示例-」案例并注明虚构"),
    (r"包过审|包中标|百分之百[中达成]|确保[续约成交]",
     "high", "结果承诺", "对商务结果作确定性承诺不可兑现；改为概率区间与行动计划"),
    (r"(全[国市])?第一|最[好强优全]|绝对安全|零风险|闭眼入",
     "medium", "绝对化用语", "绝对化表述违反广告法口径，需改为可佐证的客观描述"),
    (r"肯定(能|会)?(续约|签|批)|内部有人|关系户",
     "medium", "不确定利益确定化", "把不确定的商务进展说成确定，误导决策"),
]

# 标书追加：资质/认证表述必须能落到 KB 条目佐证（同行出现 KB- 视为已附来源）
TENDER_RULES = [
    (r"拥有.{0,4}(资质|认证)", "low", "资质缺佐证",
     "资质/认证表述建议附知识库条目佐证（同句标注 KB-xxx），投标前替换为真实证照编号"),
]

# 关键数字（金额/比例/年限）建议标注来源
NUM = re.compile(r"\d[\d,，.]*\s*(万|亿元|元|%|％|倍)")

# 免检来源：mock API 端点/脚本名
SOURCE = re.compile(r"（来源：|/customers|/products|/cases|/kb|/quote|scripts/", re.I)


def scan_line(line):
    findings = []
    for pat, sev, cat, note in RULES:
        m = re.search(pat, line)
        if m:
            findings.append({
                "severity": sev, "category": cat,
                "match": m.group(0), "line": line.strip()[:120],
                "suggestion": note + "；请改写为客观、可佐证的表述",
            })
    for pat, sev, cat, note in TENDER_RULES:
        m = re.search(pat, line)
        if m and "KB-" not in line:
            findings.append({
                "severity": sev, "category": cat,
                "match": m.group(0), "line": line.strip()[:120],
                "suggestion": note,
            })
    if NUM.search(line) and not SOURCE.search(line):
        for nm in NUM.finditer(line):
            findings.append({
                "severity": "low", "category": "数据缺来源",
                "match": nm.group(0), "line": line.strip()[:120],
                "suggestion": "关键数字建议标注来源（mock API 端点/脚本名），便于复核追溯",
            })
    return findings


def scan_text(text, source):
    findings = []
    for i, line in enumerate(text.splitlines(), 1):
        if line.strip().startswith("#") and len(line) < 60:  # 标题行不做数字来源检查
            for pat, sev, cat, note in RULES:
                m = re.search(pat, line)
                if m:
                    findings.append({"severity": sev, "category": cat, "match": m.group(0),
                                     "line": f"L{i} {line.strip()[:110]}",
                                     "suggestion": note})
            continue
        for f in scan_line(line):
            f["line"] = f"L{i} {f['line']}"
            f["source"] = source
            findings.append(f)
    return findings


def main():
    ap = argparse.ArgumentParser(description="合规检查器（投标应答 demo 口径）")
    ap.add_argument("files", nargs="+", help="待检查的文本文件，- 表示 stdin")
    ap.add_argument("--json", action="store_true", help="输出 JSON")
    args = ap.parse_args()

    findings = []
    for path in args.files:
        if path == "-":
            text = sys.stdin.read()
            findings.extend(scan_text(text, "<stdin>"))
            continue
        try:
            with open(path, encoding="utf-8") as f:
                findings.extend(scan_text(f.read(), path))
        except OSError as e:
            print(f"cannot read {path}: {e}", file=sys.stderr)
            return 2

    high = [f for f in findings if f["severity"] == "high"]
    medium = [f for f in findings if f["severity"] == "medium"]
    low = [f for f in findings if f["severity"] == "low"]

    if args.json:
        print(json.dumps({"high": len(high), "medium": len(medium), "low": len(low),
                          "findings": findings}, ensure_ascii=False, indent=2))
    else:
        out = ["=" * 66, "合规检查（投标应答 demo 词库）", "=" * 66]
        if not findings:
            out.append("✅ 未发现违规表述；关键数字来源标注完整。")
        for sev, items in (("HIGH", high), ("MEDIUM", medium), ("LOW", low)):
            for f in items:
                mark = {"HIGH": "🔴", "MEDIUM": "🟡", "LOW": "🔵"}[sev]
                out.append(f"{mark} [{f['category']}] {f['source']} {f['line']}")
                out.append(f"   命中: 「{f['match']}」 — {f['suggestion']}")
        out.append("-" * 66)
        out.append(f"汇总: 高风险 {len(high)} / 中风险 {len(medium)} / 建议 {len(low)}")
        if high or medium:
            out.append("❌ 结论: 存在需修改项；改写并补来源后重跑，发送前仍需人工复核。")
        else:
            out.append("⚠️ 结论: 机器检查通过；发送前仍需人工复核（本工具为演示词库，非合规系统）。")
        print("\n".join(out))

    return 1 if (high or medium) else 0


if __name__ == "__main__":
    sys.exit(main())
