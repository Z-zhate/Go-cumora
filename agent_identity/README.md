# agent_identity

主 workspace（`co-298fc111585c`）全部 9 个 agent 的身份快照，导出自 `participants` 表（`kind='agent' AND departed_at IS NULL`）。

- 每个子目录以 `participants.id` 命名，内含 `identity.json`（行记录全字段：`id/kind/name/role/initial/avatar/status/bio/tools/system_prompt/model/company_id/engine/...`）。
- 导出时间：2026-10-12。`system_prompt` 即各 agent 的完整 persona（style/职责/边界）。
- 测试/PoC 公司（`c-poc-*`、`c-rtclient-*`、`cv-*`）的临时 agent 未收录；离职（`departed_at` 非空）未收录。
