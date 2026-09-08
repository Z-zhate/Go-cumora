---
name: ysc-pc-adaptive-spec
description: Use when designing, implementing, reviewing, or handing off new desktop PC pages that must follow the YuanShuCloud 1440-3840 adaptive specification. Covers responsive layout decisions, Figma handoff, breakpoint and token usage, page templates, media rules, and the required platform-page shells for new PC UI design and frontend development.
---

# YSC PC Adaptive Spec

## Overview

Apply one shared specification to UI design and frontend implementation for new PC pages. Keep design稿, code structure, and review criteria aligned instead of letting each page invent its own breakpoints or shell patterns.

## Workflow

### 1. Pick the right reference first

- For UI design, Figma structure, visual decisions, and acceptance criteria, read `references/design-guide.md`.
- For frontend implementation, layout structure, CSS patterns, and code review checks, read `references/development-guide.md`.
- For exact frame sizes, token baselines, and exported board structure, read `references/figma-frame-spec.json`.

### 2. Apply the non-negotiables

- Scope is only future new PC pages.
- Main adaptive range is `1440-3840`.
- `<1440`: allow horizontal scroll; do not keep compressing the layout.
- `>3840`: stop scaling business content; center on the `3840` terminal state.
- Do not introduce private breakpoints.
- Do not use whole-page scaling as a responsive strategy.

### 3. For UI design tasks

- Start from the closest page template: homepage/topic, list, detail, or form.
- Keep the six anchor widths visible in the handoff logic: `1440 / 1600 / 1920 / 2560 / 3200 / 3840`.
- Make every adaptive change explainable as one of: column count, spacing, type size, or structure.
- Use the media rules from `references/design-guide.md` for `cover`, `contain`, and `contain + background`.
- For platform pages, always use the four required row-based cases in this order:
  - `资源审核列表页`
  - `专题发布表单页`
  - `资源详情双栏页`
  - `任务中心空状态页`

### 4. For frontend tasks

- Use `.pc-page` as the page root and `.pc-container` as the constrained content wrapper.
- Drive layout through page-level CSS variables and shared grid/container classes.
- Keep responsive logic in CSS tokens and breakpoint rules, not runtime JavaScript.
- Do not use `vw` or `rem` as the primary PC adaptive unit.
- Do not use `window.resize`, Vuex state, or ad hoc JS measurement to switch columns, shell layout, or type scale.
- Match the platform shell structures and class patterns in `references/development-guide.md`.

### 5. Resolve conflicts explicitly

- If a request conflicts with this specification, say so directly.
- Prefer the compliant version unless the user explicitly wants an exception.
- When making an exception, state which rule is being broken and what risk it creates.

## Output Rules

- When producing design guidance, name the target page type and the anchor widths that matter.
- When producing code, keep the implementation scoped to the minimum layout classes and tokens needed.
- When reviewing work, check both spec compliance and whether design and code still map one-to-one.

