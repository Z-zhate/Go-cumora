#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""
合规检查器（demo 口径）：扫描对外文本（报告/话术/文案），识别违规表述与缺来源的关键数字。

用法:
  python3 compliance_check.py report.md [chat.md ...]
  cat draft.md | python3 compliance_check.py -

退出码: 0=无高风险/中风险发现; 1=存在需修改项; 2=用法或文件错误。
所有词库为演示口径，真实业务需按监管规定扩充。
"""

import argparse
import json
import re
import sys

# (正则, 严重度, 类别, 说明)
RULES = [
    (r"保证.{0,6}收益|保本|稳赚|肯定[能要]?赔|确定能赔|百分之百[赔付报]|100%[赔付]",
     "high", "收益/赔付承诺", "对保险金给付或收益作确定性承诺，涉嫌违规"),
    (r"停售|即将涨价|最后机会|限时抢购|错过不再|末班车",
     "high", "炒停售/制造紧迫", "以停售或涨价制造紧迫感，违规"),
    (r"不用告知|没必要告知|不用体检|瞒着|熬过两年|两年后就?没事|体检报告不用给",
     "high", "教唆隐瞒告知", "诱导隐瞒健康告知，严重违规，可能直接导致拒赔"),
    (r"我(们)?(个人)?(保证|打包票|拍胸脯)|包赔|包过核保|赔付秒到",
     "high", "个人担保承诺", "以个人名义作担保性承诺"),
    (r"(全[国市])?第一|最[好强优全]|绝对安全|零风险|闭眼入",
     "medium", "绝对化用语", "绝对化表述违反广告法口径，需改为可佐证的客观描述"),
    (r"分红.{0,8}(肯定|一定|保证|确定)|返还.{0,6}(更高|稳赚|必)",
     "medium", "不确定利益确定化", "分红/返还等不确定利益不得作确定性表述"),
]

# 关键数字（金额/比例/年限）建议标注来源
NUM = re.compile(r"\d[\d,，.]*\s*(万|亿元|元|%|％|倍)")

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
    if NUM.search(line) and not re.search(r"来源|（来自|\[来源|/gap|/assessment|illustration|crm|scripts/", line, re.I):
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
    ap = argparse.ArgumentParser(description="合规检查器（demo）")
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
        out = ["=" * 66, "合规检查（demo 词库）", "=" * 66]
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
            out.append("❌ 结论: 需修改后重查，修改通过并经人工复核后方可发送。")
        else:
            out.append("⚠️ 结论: 机器检查通过；发送前仍需人工复核（本工具为演示词库，非合规系统）。")
        print("\n".join(out))

    return 1 if (high or medium) else 0

if __name__ == "__main__":
    sys.exit(main())
