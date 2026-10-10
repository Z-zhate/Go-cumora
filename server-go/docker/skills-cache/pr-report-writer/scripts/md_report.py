#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""报告 JSON（stdin）→ GFM Markdown，路径打印到 stdout。

    cat report.json | python3 scripts/md_report.py [输出目录]

产出可直接喂 `cgpool doc create "<标题>" --body "<全文>"`，或写到文件存档。
结构与校验同 docx_report.py（共用 report_model）。

退出码：0 成功 / 2 输入结构或读取错误 / 3 写入失败。
"""

import os
import sys
import tempfile

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import report_model as rm  # noqa: E402


def render(data):
    lines = [f"# {data['title']}"]
    if data.get("date"):
        lines.append("")
        lines.append(data["date"])
    lines.append("")

    for sec in data["sections"]:
        lines.append(f"## {sec['heading']}")
        lines.append("")
        for para in sec["paras"]:
            lines.append(para)
            lines.append("")
        for table in sec["tables"]:
            lines.extend(_render_table(table["columns"], table["rows"]))
            lines.append("")

    if data.get("footer"):
        lines.append("---")
        lines.append("")
        lines.append(f"> {data['footer']}")
        lines.append("")

    # 结尾只保留一个换行，避免 `cgpool doc create` 里出现多余空行
    return "\n".join(lines).rstrip() + "\n"


def _render_table(columns, rows):
    out = ["| " + " | ".join(_escape(c) for c in columns) + " |"]
    out.append("| " + " | ".join("---" for _ in columns) + " |")
    for row in rows:
        out.append("| " + " | ".join(_escape(c) for c in row) + " |")
    return out


def _escape(text):
    """Escape the only character that can break a GFM table cell."""
    return str(text).replace("|", "\\|").replace("\n", " ")


def main():
    out_dir = sys.argv[1] if len(sys.argv) > 1 else os.path.join(tempfile.gettempdir(), "cgpool-reports")
    try:
        data = rm.load()
    except rm.ReportError as e:
        print(f"invalid report: {e}", file=sys.stderr)
        return 2
    body = render(data)
    try:
        os.makedirs(out_dir, exist_ok=True)
        name = rm.safe_name(data["title"], "report")
        if data.get("date"):
            name = f"{name}-{rm.safe_name(data['date'], '')}"
        path = os.path.join(out_dir, f"{name}.md")
        with open(path, "w", encoding="utf-8") as f:
            f.write(body)
    except OSError as e:
        print(f"write failed: {e}", file=sys.stderr)
        return 3
    print(os.path.abspath(path))
    return 0


if __name__ == "__main__":
    sys.exit(main())
