#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""报告 JSON → 共享的解析与校验层。

三个生成器（docx / md / xlsx）都吃同一份 JSON，所以解析与校验只写一遍：
结构不对时**在生成前**就报错退出，而不是产出一个半成品文件。

输入结构（也见 ../SKILL.md §4 与 pr-opinion-monitor/references/report-template.md）：

    {
      "title": "中国第一历史档案馆舆情日报",
      "date": "2026-10-10",
      "sections": [
        {"heading": "一、舆情综述",
         "paras": ["本期共 182 条。"],
         "tables": [{"columns": ["序号", "热词", "词频"], "rows": [["1", "中国", "35564"]]}]}
      ],
      "footer": "数据来源：舆情系统"
    }

`sections[].tables[].columns` 的长度必须与每一行的长度一致 —— 不校验的话，
docx 里会静默丢列、md 里会排版错乱，报表数字对不上比报错更糟。
"""

import json
import re
import sys


class ReportError(ValueError):
    """Structure problem the caller must fix before rendering."""


def load(stream=None):
    """Read + validate one report object from a stream (default stdin)."""
    stream = stream if stream is not None else sys.stdin
    raw = stream.read()
    if not raw.strip():
        raise ReportError("stdin is empty: expected a report JSON object")
    try:
        data = json.loads(raw)
    except json.JSONDecodeError as e:
        raise ReportError(f"invalid JSON: {e}") from e
    if not isinstance(data, dict):
        raise ReportError(f"top level must be an object, got {type(data).__name__}")
    return _validate(data)


def _validate(data):
    title = data.get("title")
    if not isinstance(title, str) or not title.strip():
        raise ReportError("`title` is required and must be a non-empty string")
    data["title"] = title.strip()

    date = data.get("date", "")
    if date is not None and not isinstance(date, str):
        raise ReportError("`date` must be a string when present")
    data["date"] = (date or "").strip()

    footer = data.get("footer", "")
    if footer is not None and not isinstance(footer, str):
        raise ReportError("`footer` must be a string when present")
    data["footer"] = (footer or "").strip()

    sections = data.get("sections")
    if sections is None:
        sections = []
    if not isinstance(sections, list):
        raise ReportError("`sections` must be a list")
    sections = [_validate_section(i, s) for i, s in enumerate(sections)]

    # A report with no sections is legal but useless — the caller almost
    # certainly meant to pass data, so say so instead of emitting an empty file.
    if not sections:
        raise ReportError("`sections` is empty: nothing to render")
    data["sections"] = sections
    return data


def _validate_section(i, section):
    where = f"sections[{i}]"
    if not isinstance(section, dict):
        raise ReportError(f"{where} must be an object")

    heading = section.get("heading")
    if not isinstance(heading, str) or not heading.strip():
        raise ReportError(f"{where}.heading is required and must be a non-empty string")

    paras = section.get("paras", [])
    if paras is None:
        paras = []
    if not isinstance(paras, list):
        raise ReportError(f"{where}.paras must be a list")
    clean_paras = []
    for j, p in enumerate(paras):
        if isinstance(p, (int, float)):
            p = str(p)
        if not isinstance(p, str):
            raise ReportError(f"{where}.paras[{j}] must be a string")
        if p.strip():
            clean_paras.append(p.strip())

    tables = section.get("tables", [])
    if tables is None:
        tables = []
    if not isinstance(tables, list):
        raise ReportError(f"{where}.tables must be a list")

    return {
        "heading": heading.strip(),
        "paras": clean_paras,
        "tables": [_validate_table(f"{where}.tables[{k}]", t) for k, t in enumerate(tables)],
    }


def _validate_table(where, table):
    if not isinstance(table, dict):
        raise ReportError(f"{where} must be an object")
    columns = table.get("columns")
    if not isinstance(columns, list) or not columns:
        raise ReportError(f"{where}.columns must be a non-empty list")
    columns = [str(c).strip() for c in columns]

    rows = table.get("rows", [])
    if rows is None:
        rows = []
    if not isinstance(rows, list):
        raise ReportError(f"{where}.rows must be a list")

    out_rows = []
    for r, row in enumerate(rows):
        if not isinstance(row, list):
            raise ReportError(f"{where}.rows[{r}] must be a list")
        if len(row) != len(columns):
            raise ReportError(
                f"{where}.rows[{r}] has {len(row)} cells but columns has {len(columns)}: "
                f"every row must match the header exactly"
            )
        out_rows.append([_cell(v) for v in row])
    return {"columns": columns, "rows": out_rows}


def _cell(value):
    """Cells arrive as strings in practice; numbers/None are coerced so a caller
    that passed a raw API field doesn't have to stringify everything."""
    if value is None:
        return ""
    if isinstance(value, bool):
        return "是" if value else "否"
    return str(value)


_SAFE = re.compile(r"[^\w\u4e00-\u9fff.-]+")


def safe_name(text, fallback="report"):
    """Filename-safe slug; keeps CJK, drops path separators and shell noise."""
    s = _SAFE.sub("-", text or "").strip("-._")
    return s[:80] or fallback
