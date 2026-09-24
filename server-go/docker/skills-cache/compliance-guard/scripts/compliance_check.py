#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""
合规保密审查器（demo 口径）：在销售话术词库基础上追加保密条款场景规则，
扫描合同/方案/对外文本中的越权承诺与缺依据表述。

用法:
  python3 compliance_check.py contract.md [more.md ...]
  cat clause.md | python3 compliance_check.py -

退出码: 0=无高风险/中风险发现; 1=存在需修改项; 2=用法或文件错误。
词库为演示口径，不替代法务审查；真实合同一律交法务复核。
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
     "high", "未授权披露", "未经客户书面授权披露其名称/名单涉嫌违反保密义务；引用「示例-」案例并注明虚构"),
    (r"数据出境|境外服务器|用于模型训练",
     "high", "越权承诺", "涉数据出境/境外存储/训练用途的表述属合同重大条款，销售/售前不得自行承诺；删除或改为「以合同数据条款与法务意见为准」"),
    (r"(全[国市])?第一|最[好强优全]|绝对安全|零风险|闭眼入",
     "medium", "绝对化用语", "绝对化表述违反广告法口径，需改为可佐证的客观描述"),
]

# 保密审查追加：保密期表述必须给出依据（同行出现 NDA/合同/法务 视为有依据）
CONF_RULES = [
    (r"保密期.{0,3}年", "medium", "缺依据",
     "保密期年限表述须有 NDA/合同条款或法务意见支撑（同行标注 NDA/合同依据），不得口头自定"),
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
                "suggestion": note,
            })
    for pat, sev, cat, note in CONF_RULES:
        m = re.search(pat, line)
        if m and not re.search(r"NDA|合同|法务", line):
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
    ap = argparse.ArgumentParser(description="合规保密审查器（demo 口径，不替代法务）")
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
        out = ["=" * 66, "合规保密审查（demo 词库，不替代法务）", "=" * 66]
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
            out.append("❌ 结论: 存在需修改项；改写后重跑，并提交法务复核（本工具不替代法务）。")
        else:
            out.append("⚠️ 结论: 机器检查通过；仍需法务/人工复核（本工具为演示词库，非合规系统）。")
        print("\n".join(out))

    return 1 if (high or medium) else 0


if __name__ == "__main__":
    sys.exit(main())
