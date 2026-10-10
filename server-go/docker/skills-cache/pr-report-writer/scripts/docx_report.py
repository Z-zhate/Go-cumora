#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""报告 JSON（stdin）→ .docx 附件，路径打印到 stdout。

    cat report.json | python3 scripts/docx_report.py [输出目录]

用 python-docx 生成带页眉、页脚、章节标题与表格的 Word 文档。
结构由 report_model 统一校验——结构不对时**不产出文件**，直接报错退出。

退出码：0 成功（stdout 是 .docx 的绝对路径）/ 2 输入结构或读取错误 / 3 生成失败。
"""

import os
import sys
import tempfile

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import report_model as rm  # noqa: E402

try:
    from docx import Document
    from docx.enum.text import WD_ALIGN_PARAGRAPH
    from docx.shared import Pt
except ImportError as e:  # pragma: no cover - environment problem, not logic
    print(f"python-docx is required: {e}", file=sys.stderr)
    sys.exit(3)


# 表格样式名。中文 Word 模板里的 "Table Grid" 是内置的，一定存在；
# 用样式名而不是手画边框，是为了让 Word 里能正常改表格外观。
TABLE_STYLE = "Table Grid"


def _fresh_paragraph(container):
    """Reuse the container's first paragraph but drop any pre-existing runs.

    `p.text = ""` would leave behind one empty run, which Word renders as a
    stray blank in the header/footer paragraph.
    """
    p = container.paragraphs[0] if container.paragraphs else container.add_paragraph()
    for run in list(p.runs):
        run._element.getparent().remove(run._element)
    return p


def build(data, out_dir):
    doc = Document()

    # ── 页眉：报告标题（右对齐）
    section = doc.sections[0]
    hp = _fresh_paragraph(section.header)
    hrun = hp.add_run(data["title"])
    hrun.font.size = Pt(9)
    hp.alignment = WD_ALIGN_PARAGRAPH.RIGHT

    # ── 页脚：来源说明 + 页码
    footer = section.footer
    fp = _fresh_paragraph(footer)
    frun = fp.add_run(data.get("footer") or "")
    frun.font.size = Pt(9)
    fp.alignment = WD_ALIGN_PARAGRAPH.CENTER

    # ── 标题
    title = doc.add_heading(data["title"], level=0)
    title.alignment = WD_ALIGN_PARAGRAPH.CENTER
    if data.get("date"):
        sub = doc.add_paragraph(data["date"])
        sub.alignment = WD_ALIGN_PARAGRAPH.CENTER

    # ── 章节
    for sec in data["sections"]:
        doc.add_heading(sec["heading"], level=1)
        for para in sec["paras"]:
            doc.add_paragraph(para)
        for table in sec["tables"]:
            _add_table(doc, table["columns"], table["rows"])

    # ── 页脚再补一行页码（在来源说明之后另起一段，避免覆盖它）
    cp = footer.add_paragraph()
    cp.alignment = WD_ALIGN_PARAGRAPH.CENTER
    crun = cp.add_run("第 ")
    crun.font.size = Pt(9)
    _add_page_field(cp, "PAGE")
    mid = cp.add_run(" 页 / 共 ")
    mid.font.size = Pt(9)
    _add_page_field(cp, "NUMPAGES")
    tail = cp.add_run(" 页")
    tail.font.size = Pt(9)

    os.makedirs(out_dir, exist_ok=True)
    name = f"{rm.safe_name(data['title'], 'report')}"
    if data.get("date"):
        name = f"{name}-{rm.safe_name(data['date'], '')}"
    path = os.path.join(out_dir, f"{name}.docx")
    doc.save(path)
    return os.path.abspath(path)


def _add_table(doc, columns, rows):
    table = doc.add_table(rows=1, cols=len(columns))
    table.style = TABLE_STYLE
    hdr = table.rows[0].cells
    for i, col in enumerate(columns):
        hdr[i].text = ""
        run = hdr[i].paragraphs[0].add_run(col)
        run.bold = True
    for row in rows:
        cells = table.add_row().cells
        for i, value in enumerate(row):
            cells[i].text = value
    # 表头行在跨页时重复，长条目表在 Word 里才读得下去
    _repeat_header(table)
    return table


def _repeat_header(table):
    """Mark row 0 as a repeating header row (tblHeader)."""
    from docx.oxml.ns import qn
    from docx.oxml import OxmlElement

    tr = table.rows[0]._tr
    trPr = tr.get_or_add_trPr()
    tblHeader = OxmlElement("w:tblHeader")
    tblHeader.set(qn("w:val"), "true")
    trPr.append(tblHeader)


def _add_page_field(paragraph, field):
    """Insert a Word field code (PAGE / NUMPAGES) as a run."""
    from docx.oxml.ns import qn
    from docx.oxml import OxmlElement

    run = paragraph.add_run()
    begin = OxmlElement("w:fldChar")
    begin.set(qn("w:fldCharType"), "begin")
    instr = OxmlElement("w:instrText")
    instr.set(qn("xml:space"), "preserve")
    instr.text = f" {field} "
    end = OxmlElement("w:fldChar")
    end.set(qn("w:fldCharType"), "end")
    run._r.append(begin)
    run._r.append(instr)
    run._r.append(end)
    run.font.size = Pt(9)
    return run


def main():
    out_dir = sys.argv[1] if len(sys.argv) > 1 else os.path.join(tempfile.gettempdir(), "cgpool-reports")
    try:
        data = rm.load()
    except rm.ReportError as e:
        print(f"invalid report: {e}", file=sys.stderr)
        return 2
    try:
        path = build(data, out_dir)
    except Exception as e:  # noqa: BLE001 - surface any renderer failure verbatim
        print(f"render failed: {e}", file=sys.stderr)
        return 3
    print(path)
    return 0


if __name__ == "__main__":
    sys.exit(main())
