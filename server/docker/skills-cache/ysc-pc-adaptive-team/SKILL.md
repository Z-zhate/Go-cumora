---
name: ysc-pc-adaptive-team
description: Use when designing, implementing, reviewing, or checking new desktop PC pages that must follow the YuanShuCloud 1440-3840 adaptive specification. Covers UI design decisions, Figma handoff, frontend layout implementation, page-shell rules, platform-page shell rules, and static compliance checks from a bundled, portable source of truth that can be used across agents and repositories.
---

# YSC PC Adaptive Team

## Overview

Apply one shared PC adaptive specification to UI design, frontend implementation, and review. This skill is self-contained: use the bundled references as the source of truth and run the checker script before calling a page compliant.

## Source Of Truth

- Read `references/design-guide.md` for UI design, Figma handoff, page templates, media rules, and acceptance rules.
- Read `references/development-guide.md` for implementation structure, CSS patterns, forbidden responsive strategies, and platform shell structure.
- Read `references/figma-frame-spec.json` when exact frame widths, token baselines, or board structure matter.
- Read `references/pcAdaptiveShowcase.vue` when you need the canonical implementation sample.
- Read `references/source-of-truth.md` when you need the role of each bundled artifact.

## Workflow

### 1. Pick the task lane

- For UI design and Figma work, start from `design-guide.md`.
- For code changes and code review, start from `development-guide.md`.
- For page or PR review, read both, then run the checker script.

### 2. Apply the hard rules

- Scope is only future new PC pages.
- Main range is `1440-3840`.
- `<1440`: allow horizontal scrolling; do not continue compressing the layout.
- `>3840`: stop scaling business content; center on the `3840` terminal state.
- Do not introduce private breakpoints.
- Do not use whole-page scaling.
- Do not use runtime resize logic to switch layout, shell, or typography.

### 3. For UI design tasks

- Choose the closest page template first: homepage/topic, list, detail, or form.
- Keep the six anchor widths visible in the design logic: `1440 / 1600 / 1920 / 2560 / 3200 / 3840`.
- Make every adaptive change explainable as one of: column count, spacing, typography, or structure.
- For platform pages, keep the four row-based cases aligned with the spec order:
  - `资源审核列表页`
  - `专题发布表单页`
  - `资源详情双栏页`
  - `任务中心空状态页`

### 4. For frontend tasks

- Use `.pc-page` as the root shell.
- Use `.pc-container` as the constrained content wrapper.
- Drive responsiveness through CSS variables and shared layout classes.
- Keep platform pages aligned with the required shell patterns from `development-guide.md`.
- Treat `references/pcAdaptiveShowcase.vue` as the canonical implementation sample before inventing a new structure.

### 5. For review and self-check

- Run the checker before claiming a page follows the spec:

```bash
python3 scripts/check_pc_adaptive.py path/to/page.vue
```

- For a directory scan:

```bash
python3 scripts/check_pc_adaptive.py src/pages/web_site_front/pc
```

- For a required platform shell:

```bash
python3 scripts/check_pc_adaptive.py path/to/page.vue --platform-case table
```

- If the host agent runs commands from outside the skill folder, call the script by its extracted absolute path instead.

### 6. Resolve conflicts explicitly

- If a request conflicts with the spec, say so directly.
- Prefer the compliant implementation unless the user explicitly wants an exception.
- When allowing an exception, name the broken rule and the risk.
