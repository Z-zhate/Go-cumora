#!/usr/bin/env python3
import argparse
import json
import re
import sys
from pathlib import Path


TEXT_EXTENSIONS = {".vue", ".scss", ".css", ".js", ".ts"}
ALLOWED_BREAKPOINTS = {1440, 1599, 1600, 1919, 1920, 2559, 2560, 3199, 3200, 3839, 3840}
PLATFORM_CASE_RULES = {
    "table": [".platform-toolbar", ".platform-table", ".platform-pagination"],
    "form": [".platform-form", ".platform-form__actions"],
    "detail": [".platform-detail-rail", ".platform-detail-rail__side"],
    "tabs-empty": [".platform-tabs", ".platform-empty", ".platform-empty__actions"],
}


def iter_target_files(paths):
    seen = set()
    for raw_path in paths:
        path = Path(raw_path)
        if not path.exists():
            yield {"path": path, "missing": True}
            continue
        if path.is_file():
            if path.suffix in TEXT_EXTENSIONS:
                resolved = path.resolve()
                if resolved not in seen:
                    seen.add(resolved)
                    yield {"path": path, "missing": False}
            continue
        for child in sorted(path.rglob("*")):
            if child.is_file() and child.suffix in TEXT_EXTENSIONS:
                resolved = child.resolve()
                if resolved not in seen:
                    seen.add(resolved)
                    yield {"path": child, "missing": False}


def read_text(path):
    try:
        return path.read_text(encoding="utf-8")
    except UnicodeDecodeError:
        return path.read_text(encoding="utf-8", errors="ignore")


def line_number(text, offset):
    return text.count("\n", 0, offset) + 1


def add_issue(issues, path, rule, message, lineno=None):
    issues.append(
        {
            "path": str(path),
            "rule": rule,
            "message": message,
            "line": lineno,
        }
    )


def is_page_vue(path, explicit_targets):
    lower = str(path).replace("\\", "/").lower()
    name = path.name.lower()
    if str(path) in explicit_targets and path.suffix == ".vue":
        return True
    return "/pages/" in lower or name.endswith("page.vue") or name.endswith("showcase.vue")


def check_pc_shell(path, text, issues):
    if "pc-page" not in text:
        add_issue(issues, path, "missing-pc-page", "Missing `.pc-page` page root class.")
    if "pc-container" not in text:
        add_issue(issues, path, "missing-pc-container", "Missing `.pc-container` constrained content wrapper.")


def check_forbidden_units(path, text, issues):
    for match in re.finditer(r"(?<![a-zA-Z0-9_-])([0-9]*\.?[0-9]+)vw\b", text):
        value = match.group(1)
        line = text.splitlines()[line_number(text, match.start()) - 1]
        if value == "100" and "min(100vw" in line.replace(" ", ""):
            continue
        add_issue(
            issues,
            path,
            "forbidden-vw",
            f"Found `vw` unit `{value}vw`; avoid `vw` as the primary PC adaptive unit.",
            line_number(text, match.start()),
        )

    for match in re.finditer(r"(?<![a-zA-Z0-9_-])([0-9]*\.?[0-9]+)rem\b", text):
        add_issue(
            issues,
            path,
            "forbidden-rem",
            f"Found `rem` unit `{match.group(1)}rem`; avoid `rem` as the primary PC adaptive unit.",
            line_number(text, match.start()),
        )


def check_resize_logic(path, text, issues):
    patterns = [
        r"window\.resize",
        r"addEventListener\(\s*['\"]resize['\"]",
        r"\.onresize\s*=",
    ]
    for pattern in patterns:
        for match in re.finditer(pattern, text):
            add_issue(
                issues,
                path,
                "forbidden-resize-logic",
                "Found runtime resize logic; layout switching must stay in CSS tokens and breakpoint rules.",
                line_number(text, match.start()),
            )


def check_private_breakpoints(path, text, issues):
    for match in re.finditer(r"@media[^{]*(min-width|max-width)\s*:\s*(\d+)px", text):
        value = int(match.group(2))
        if value not in ALLOWED_BREAKPOINTS:
            add_issue(
                issues,
                path,
                "private-breakpoint",
                f"Found private breakpoint `{value}px`; use only the spec breakpoint edges.",
                line_number(text, match.start()),
            )


def check_platform_case(path, text, issues, platform_case):
    required = PLATFORM_CASE_RULES[platform_case]
    missing = [item for item in required if item not in text]
    for item in missing:
        add_issue(
            issues,
            path,
            "missing-platform-shell",
            f"Missing required platform shell selector `{item}` for `{platform_case}` case.",
        )


def main():
    parser = argparse.ArgumentParser(
        description="Check PC adaptive compliance for new PC pages under the YuanShuCloud spec."
    )
    parser.add_argument("paths", nargs="+", help="Page file or directory to scan.")
    parser.add_argument(
        "--platform-case",
        choices=sorted(PLATFORM_CASE_RULES.keys()),
        help="Require one specific platform shell case.",
    )
    parser.add_argument("--json", action="store_true", help="Output findings as JSON.")
    args = parser.parse_args()

    issues = []
    explicit_targets = {str(Path(item)) for item in args.paths}
    scanned_files = []

    for item in iter_target_files(args.paths):
        path = item["path"]
        if item["missing"]:
            add_issue(issues, path, "missing-path", "Target path does not exist.")
            continue
        scanned_files.append(str(path))
        text = read_text(path)

        if is_page_vue(path, explicit_targets):
            check_pc_shell(path, text, issues)
            if args.platform_case:
                check_platform_case(path, text, issues, args.platform_case)

        check_forbidden_units(path, text, issues)
        check_resize_logic(path, text, issues)
        check_private_breakpoints(path, text, issues)

    result = {
        "scanned_files": scanned_files,
        "issue_count": len(issues),
        "issues": issues,
    }

    if args.json:
        print(json.dumps(result, ensure_ascii=False, indent=2))
    else:
        print(f"Scanned {len(scanned_files)} file(s).")
        if not issues:
            print("No violations found.")
        else:
            for issue in issues:
                suffix = f":{issue['line']}" if issue["line"] else ""
                print(f"- {issue['path']}{suffix} [{issue['rule']}] {issue['message']}")

    sys.exit(1 if issues else 0)


if __name__ == "__main__":
    main()
