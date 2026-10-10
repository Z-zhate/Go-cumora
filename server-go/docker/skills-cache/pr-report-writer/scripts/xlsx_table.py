#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""报告 JSON（stdin）→ .xlsx 数据表，路径打印到 stdout。

    cat report.json | python3 scripts/xlsx_table.py [输出目录]

同一份报告 JSON 里的**每个表格各占一个 sheet**（sheet 名取章节标题），
供交付时附原始数据表用（报告正文给人看，xlsx 给人算）。
章节只有正文没有表格时跳过——不产出空 sheet。

退出码：0 成功 / 2 输入结构或读取错误 / 3 生成失败。
"""

import os
import re
import sys
import tempfile

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import report_model as rm  # noqa: E402

try:
    from openpyxl import Workbook
    from openpyxl.styles import Font, Alignment
except ImportError as e:  # pragma: no cover - environment problem, not logic
    print(f"openpyxl is required: {e}", file=sys.stderr)
    sys.exit(3)

# Excel 的 sheet 名限制：≤31 字符，且不能含 : \ / ? * [ ]
_SHEET_BAD = re.compile(r"[:\\/?*\[\]]")


def sheet_name(heading, index):
    s = _SHEET_BAD.sub("-", heading or "").strip()
    return (s or f"表{index}")[:31]


def build(data, out_dir):
    wb = Workbook()
    # 默认第一个 sheet 是空的；有数据时删掉，全无数据时留着并提示。
    default = wb.active
    added = 0
    for i, sec in enumerate(data["sections"], 1):
        for t, table in enumerate(sec["tables"], 1):
            name = sheet_name(sec["heading"], i) if t == 1 else sheet_name(f"{sec['heading']}-{t}", i)
            ws = wb.create_sheet(title=name)
            ws.append(table["columns"])
            for cell in ws[1]:
                cell.font = Font(bold=True)
                cell.alignment = Alignment(vertical="center")
            for row in table["rows"]:
                ws.append(row)
            _autosize(ws)
            added += 1

    if added == 0:
        default.title = "无表格"
        default["A1"] = "本报告不含表格数据。"
    else:
        wb.remove(default)

    os.makedirs(out_dir, exist_ok=True)
    name = rm.safe_name(data["title"], "report")
    if data.get("date"):
        name = f"{name}-{rm.safe_name(data['date'], '')}"
    path = os.path.join(out_dir, f"{name}.xlsx")
    wb.save(path)
    return os.path.abspath(path)


def _autosize(ws):
    """Column width from the longest cell, capped so one long URL can't blow it up."""
    for col in ws.columns:
        longest = 0
        letter = col[0].column_letter
        for cell in col:
            value = "" if cell.value is None else str(cell.value)
            # CJK counts roughly double in Excel's width unit
            width = sum(2 if ord(ch) > 0x2E80 else 1 for ch in value)
            longest = max(longest, width)
        ws.column_dimensions[letter].width = min(max(longest + 2, 8), 60)


def main():
    out_dir = sys.argv[1] if len(sys.argv) > 1 else os.path.join(tempfile.gettempdir(), "cgpool-reports")
    try:
        data = rm.load()
    except rm.ReportError as e:
        print(f"invalid report: {e}", file=sys.stderr)
        return 2
    try:
        path = build(data, out_dir)
    except Exception as e:  # noqa: BLE001 - surface any writer failure verbatim
        print(f"render failed: {e}", file=sys.stderr)
        return 3
    print(path)
    return 0


if __name__ == "__main__":
    sys.exit(main())
