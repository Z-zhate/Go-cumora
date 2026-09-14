# Cumora 新旧版本对比 → Go 移植清单

> 对比基线：旧 `go-cumora/server + src`（品牌 cgpool，Redis直发，members JSONB，2引擎）
> 新 `cumora/server + src`（品牌 cumora，PG事务+outbox，conversation_members规范化，10引擎）
> 生成：2026-09-14；用途：逐项打勾移植 server-go。`[ ]` 未做，`[x]` 已做。

## 0. 总览与可忽略项

- server 相关文件（排除 skills-cache）：旧185，新360；共同172（42完全一致跳过），改动130，新增188，删除13。
- src 前端：旧137，新161；新增25，删除1（PasswordAuth.tsx），共同136。
- 最大diff：`computer/engine.ts +4732`，`computer/daemon.ts +2293`，`api/router.ts +2079`，`agents/cli.ts +1426`，`ws.ts +1074`，`db/migrate.ts +980`，`computer/registry.ts +864`。
- 42个一致文件直接跳过：`auth.ts, tenant.ts, tier.ts, fcm.ts, api/admin-router.ts, api/shipping-router.ts, alert.ts, alerting.ts, concurrency.ts, email-gc.ts` 等。
- 纯改名 `cgpool→cumora`（零语义，不要计入）：`agent-computer-cgpool.sh→cumora.sh`、`-web.sh`、`cgpool-server.Dockerfile→cumora-`、`r2-cors.mjs`、`run-integration-tests.mjs`、`invitation-email.ts`、`personas.ts`、`tools-shared.ts`、`CGPOOL_*→CUMORA_*`、`x-cgpool-dev-mode`、`cgpool:`前缀→`cumora:`、`~/.cgpool→~/.cumora`、`api.cgpool.ai`、`window.cgpool→cumora`、`cgpool://→cumora://`、localStorage `cgpool.*→cumora.*`。

---

## 1. DB / 迁移 [最优先，不先做后面全卡]

### 1.1 框架
- [ ] `[db/migrations/manifest.ts] 新增`：9条不可变清单 sha256，MIN=MAX=9，`validateMigrationHistory` 精确前缀校验。Go goose `goose_db_version` 与 Node `schema_migrations` 不兼容，需对账或只读校验。
- [ ] `[db/schema-version.ts] 新增`：副本只读 `verifySchemaWithBootRetry`（9次退避，只重试传输错）。`cmd/schemacheck` 从数表改版本区间+checksum。
- [ ] `[db/migrate.ts] 重写为owner`：`schema_migrations`账本+advisory lock 7643178926104+逐版本事务+baseline逐语句重试(40P01/55P03/40001,6次)+`ensureConcurrentIndex`(查pg_index,残留DROP重建,lock_timeout=0)+`verifyRequiredIndexes`晋升门+`releaseMigrationClient`先RESET ALL。goose需补晋升门+INVALID修复+RESET ALL。
- [ ] `applyPendingMigration`：transactional=false时不包事务（0005/0006 CONCURRENTLY）。Go保持同语义可重跑。
- [ ] 0002预检/repair API：`checkConversationMembersResolvable`只读统计+15条脱敏样本+23503抛错；`MIGRATION_0002_REPAIR=off|archive-detach`；`repairConversationMembers`先archive后detach，重跑预检。
- [ ] `[migrate-bin.ts]`：initContainer→pre-deploy Job，重试加40001。Go部署去掉per-replica migrate。
- [ ] `[index.ts启动]`：`ensureSchemaWithBootRetry→verifySchemaWithBootRetry`；删全局`express.json(34mb)`；新增`startRealtimeOutboxWorker+startWorkspaceCleanupWorker`+shutdown stop。Gin按路由限流。
- [ ] `[seed.ts]`：conversations INSERT必须带`company_id='personal'`（0002 NOT NULL）。
- [ ] `[db-gc.ts]`：导出`SweepTarget/targets()`，逻辑不变；保证裸时间索引存在（agent_log/events/runs/llm_calls/ws_tickets）。

### 1.2 迁移 0002-0009（Go migrations/ 00001-00003 全缺，必须新增）
- [ ] `0002 conversation_members`：表(conversation_id,company_id,participant_id,ordinal,joined_at,PK(conversation,participant))+UNIQUE(conversation,ordinal)+IDX(company,participant,conversation)+`conversations_id_company_key(id,company_id)`+company_id NOT NULL+FK双向+3函数(refresh/seed/sync)+2触发器+JSONB回填+23503 fail-closed。
- [ ] `0003 workspace_cleanup_jobs`：表(id,company_id,agent_ids[],storage_keys[],attempts,available_at,locked_by,locked_until,last_error,completed_at)+2 partial索引。无company FK。
- [ ] `0004 participants.runtime_assignment_id TEXT NOT NULL DEFAULT gen_random_uuid()`+轮换函数/触发器(company/computer/kind/departed任变即换)。
- [ ] `0005 pg_trgm + idx_messages_body_trgm GIN(body gin_trgm_ops) WHERE kind='text'` CONCURRENTLY，NO TRANSACTION。
- [ ] `0006 uniq_email_messages_company_smtp_id(company,lower(smtp_id)) WHERE NOT NULL` CONCURRENTLY + DROP旧全局唯一。
- [ ] `0007 computers.engine_defaults JSONB NOT NULL DEFAULT '{}'`。
- [ ] `0008 participants.provider_profile CHECK(^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}$)`+重写轮换函数（含provider_profile）+触发器重建。
- [ ] `0009 agent_routing_claims(message_id PK,company_id,conversation_id,candidates[],cursor,cursor_advanced_at,status,lease_expires_at)+idx_sweep(status,lease)`。

### 1.3 baseline增量（00001_schema.sql也缺）
- [ ] `realtime_outbox(id,channel,payload,available_at,attempts,locked_by,locked_until,published_at,discarded_at,last_error)+idx_pending(available_at,created_at) WHERE未发布+idx_published`。
- [ ] `messages.client_id/delivery_recipient_id+uniq_messages_client_id(conversation,author,client) WHERE NOT NULL+idx_delivery_recipient`。
- [ ] `board_columns.kind+todo/doing/done回填`。
- [ ] `creation_request_id/hash`四表(calendar/boards/documents/participants)+4唯一索引(company,created_by,request_id)。
- [ ] `schema.ts`同步加clientId/deliveryRecipientId。
- [ ] `schemacheck`按名称+indisvalid/ready/live断言，表数61→65（+outbox/members/cleanup/claims）。

---

## 2. API / 实时 [第二优先]

- [ ] `[realtime-outbox.ts] 新增`：`enqueueBroadcast`(事务内INSERT+deliveryId)+`withOutboxTransaction`+后台1s drain(SKIP LOCKED,lease15s,batch32,12次/24h丢弃,emoji代理项清洗)。禁止提交后裸publish。
- [ ] `[idempotent-create.ts] 新增`：requestId(1-128 URL-safe)+sha256+`pg_advisory_xact_lock`重放查，命中200+replayed，新建201，冲突409。对接POST /documents|/boards|/calendar/events。
- [ ] `[ws.ts] 重构659→1454`：company广播→`resolveWsEventRecipientUserIds`实时DB鉴权定向；新增CH_WORKSPACES；routeKey串行保序；docCompanyFor收紧(active human)；每socket doc帧FIFO(128帧/4MB,Semaphore4,FOR SHARE NOWAIT批量授权,bufferedAmount 2MB停发/8MB踢)；mention全事务化(outbox)；连接early-close 1011。
- [ ] `[api/router.ts] 新增端点`：GET /auth/providers；GET/PATCH/DELETE /companies/:id/members；DELETE /companies/:id{confirmation}→{nextCompanyId}；POST /computers/:id/detect|/default-engine；GET/PUT /computers/:id/engine-defaults；POST /computers/me/engines；GET /computers/me/control-stream；GET /agents/observability/wakes。
- [ ] `[router] 行为变更`：OAuth加gitlab+`publicSignInError`白名单；/computers/pair加engines[0]/detected/blocked/version+free迁移+onboard后announce；heartbeat回detectRequested；/direct用advisory lock+members表；pin/mute/convene走withLockedConversationMember；typing fail-open；/messages附件服务端`storage.publicUrl`重签+clientId唯一幂等+事务锁+push改dispatchMessagePush；documents DELETE联动cleanup+evict；`cgpool:→cumora:`。
- [ ] `[auth-errors.ts/body-parser-errors.ts] 新增`：SignInError白名单；body 4xx归一(413/415/parse failed)。小函数直接抄。
- [ ] `[inbound-email.ts]`：header改名；raw收字节先验签后JSON.parse；新增envelopeTo；按公司分组dedup+jsonb集合echo去重+ghost清理；唯一索引改company作用域。
- [ ] `[documents/persistence.ts] 新增+rooms.ts`：单语句snapshot+updates读取；`pg_try_advisory_xact_lock`串行compact；room compacting锁；新增collectDocumentStorageKeys/evictDocumentRoom。
- [ ] `[documents/markdown.ts]`：下划线CommonMark规则（user_id不吞）。Go解析器同步。

---

## 3. Agent 路由/成员/调度

- [ ] `[routing.ts] 新增`：命名收窄me/each+未点名each/one-of-us，fail-open，purpose=message-routing记账。
- [ ] `[routing-election.ts] 新增`：`orderCandidates/electLineup`纯函数(available优先+id排序)，BUSY_STATUS_LEASE_MS。
- [ ] `[routing-claims.ts] 新增`：`claimPrimary`(INSERT ON CONFLICT DO NOTHING)+`sweepRoutingClaimsOnce`15s(lease推进/hasRunSince→served/耗尽→exhausted+回退/24h回收)。
- [ ] `[create.ts] 新增`：createAgentRecord(锁company+requestId/hash幂等409+容量+resolveComputerAssignment strictEngine+free禁cloud+slugify重试)。
- [ ] `[turn-wake.ts] 新增`：classifyWake(idle/scan/poll/briefedManual豁免空inbox，修#69)+manual brief渲染。
- [ ] `[kanban-wake.ts] 新增`：resolveKanbanAssigneeChange+buildKanbanWakeBrief+wakeKanbanAgents(manual+backgroundBrief)。wakeAgent加options参数。
- [ ] `[memory-scope.ts/memory-write.ts/thinking-convos.ts] 新增`：记忆project隔离(pinned/无project恒可见)+provenance反查(Redis agent→convos+project_id)+fail-open GLOBAL。
- [ ] `[board-columns.ts] 新增`：kind(todo/doing/done)，claim仅todo→doing前进。
- [ ] `[runtime/authorization.ts/byoa-source.ts/wake-options.ts] 新增`：token对活库核验(assignmentId+revoked)+三行锁包装器；BYOA白名单10引擎；wake信封统一解析16KB。
- [ ] `[membership.ts] 重构`：JSON数组→规范化表+行锁事务+refresh_projection+outbox+delivery_recipient_id。
- [ ] `[scheduler.ts] 重构892→1218`：接入路由/选举/claim；批量participants；members读规范化表；resolveDurableDeliveryAgent；wakeOne→bool+placementTriage；sweeper启动；cgpool→cumora。
- [ ] `[convene.ts] 重构`：显式companyId+事务授权(FOR UPDATE/SHARE)+幂等start+join取author_name。
- [ ] `[turn.ts]`：loadContext/loadFaces加companyId；loadMemory加scope；附件改trustedAttachmentSource；事件记账带companyId。

---

## 4. Computer（2→10引擎，缺口最大）

- [ ] `[engine.ts 1534→6013]`：EngineId 2→10(claude/codex/grok/cursor/opencode/pi/gemini/qwen/antigravity/zcode)；沙箱门禁(SANDBOXED,版本下限claude2.1.248/codex0.138.0,bwrap/socat)；EngineFailure六分类；stop({force})；进程树kill(ps解析)；codex secure workspace-write；claude --restricted；detectEnginesWithStatus/probeBin三态/snapshot/enrich；EnginePersona.systemPrompt；8新adapter；headless/Windows argv；classify回model。
- [ ] `[daemon.ts 2601→4435]`：controlStreamLoop(SSE engine.detect→重扫,退避1s→30s)；心跳engines+detectRequested；5min快照上报(指纹去重)；provider profiles；EngineSessionStore(0600原子写,legacy quarantine)+runWithSessionRecovery(仅resume-not-found重试一次)；classifyTurnOutcome/needsOperatorFix/backoff15min；resolveEngineModel/TriageModel；HTTP_TIMEOUT 20s；prompt-surface双面；MCP桥/IPC；Windows监督；inbox digest/typing；wake用parseWakeData。
- [ ] `[registry.ts 480→1248]`：PAIRABLE 10项+ENGINE_BINS；列+detected/detected_at/detect_requested/defaults/provider_profile/assignment/engine_inherit；pairComputer(detected/blocked清洗,merge保留默认首位)；heartbeat→bool；mintToken加归属/profile/assignment绑定；listAgentsForComputer(model优先级pin>defaults>custom>部署默认)；resolveAgentHost三态tagged union+managedPodPlacement；requestDetect/reportDetected/updateDefaults/getDefaults/setDefault；assign加profile/strictEngine；sanitize展示/可运行隔离。
- [ ] 新增小文件：control-bus.ts(Redis cumora:computer-control:,25s ping,1MiB背压)+control-event.ts(engine.detect校验)+session-store.ts+session-recovery.ts+provider-profiles.ts(providers.json 0600+O_NOFOLLOW)+claude-user-settings.ts+cli-version.ts+model-catalog.ts+prompt-surface.ts(cli/mcp)。
- [ ] `[image-fetcher.ts/scanner.ts]`：fetchImageBytes集中(SSRF/重定向/超时)；扫描PG advisory lock/background.scan门禁/去重/淘汰。

---

## 5. Domain分组

- [ ] 日历：recurrence.ts新增(按索引+月初clamp)+calendar.ts改outbox+member表+catch-up快进。建calendar_dispatches/reminders表。
- [ ] 存储：storage-keys.ts新增严格校验+messageAttachmentStorageKey一致性；storage.ts变薄包装；local-attachment-files.ts新增(O_NOFOLLOW+realpath)。
- [ ] 清理：workspace-cleanup.ts新增(SKIP LOCKED,60s租约,退避1h,引用扫描)+personal-workspace.ts统一SAVEPOINT重试(23505)。
- [ ] 推送/邮件：push.ts新增dispatchMessagePush(统一入口,收件人走member表)；email.ts全事务+Resend Idempotency-Key。
- [ ] LLM：llm.ts按novita/|orcarouter/前缀分流(未配key降级，删OPENAI_BASE_URL)；novita.ts新增Responses→Chat垫片；orcarouter.ts新增纯换base。
- [ ] 身份：oauth.ts加gitlab(WEB_OAUTH_PROVIDERS)+GitHub回落verified+Apple7天试用+统一workspace；apple.ts加resolveTrustedAppleEmail；admin/onboard改统一实现+member表。
- [ ] 部署：deploy/recovery.ts新增(CAS patch+schema-verifier v1协议)。
- [ ] 基建：env.ts required强校验+生产拒默认密钥；redis.ts短超时+禁离线队列+CH_WORKSPACES；og.ts DNS-pin SSRF；skills.ts拒URL/重定向+事务安装；polls/tools事务+授权+outbox；observability加owner维度+10来源。

---

## 6. 运维（orchestrator必看）

- [ ] `[agent-computer-bootstrap.sh] 新增`：root PID1(caps校验→FUSE READY/lifetime FD→mountinfo fuse.cumora-workspace→setpriv65532)。fuse实现--ready-fd/--lifetime-fd(写字节=协议错,EOF=退出)。
- [ ] `[entrypoint/Dockerfile] 重写`：降权supervisor(拒root,监控lifetime FD,kill-tree)；镜像删Claude-Code/Codex/skills/minimax，加用户65532/65533。
- [ ] `[cumora-agent-network-policy.yaml] 新增`：default-deny+egress白名单。创建Pod前只读校验，缺失fail-closed。
- [ ] k8s去initContainer，加netpol RBAC+AGENT_SERVER_NAMESPACE+WORKSPACE_RUNTIME_CLEANUP_ENABLED+startupProbe；device-plugin caps扩5项，admission200→40。
- [ ] 新增scripts/agent-boundary-smoke.mjs+2 fixture；删build-agent-image.sh、claude-minimax-smoke.yaml。
- [ ] 测试+131：单测95(computer矩阵18/daemon22/runtime5/路由9/迁移10/供应商5/前端23)，集成36。按主题抄断言。

---

## 7. 前端

### 7.1 新增lib 15
- [ ] chatLayout.ts(thread/bubble,cumora.chatLayout)；theme.ts(system/light/dark,cumora.appearance)；i18n.ts+locales/en+zh-CN(en类型真相~1000键)；engines.ts(ENGINE_LABEL/BIN/RUNNABLE)；create-idempotency.ts(60s复用,成功/4xx清除)；recurrence.ts(镜像服务端)；conversationRow.ts(列表与message.new共用)；replyCount.ts(±1)；tenant-events.ts(isForActiveWorkspace)；watching.ts；windowAttention.ts；combobox-highlight.ts；markdownUrls.ts(→GET /og)；yjsSession.ts+yjsSync.ts(doc.*帧,4MB)。

### 7.2 新增组件/store 8
- [ ] AppearancePicker/LanguagePicker(纯本地)；NoWorkspaceScreen(POST /companies→authMe)；WorkspaceSessionBridge(workspace.membership→authMe/ws.reconnect)；WorkspaceSettingsModal(4个members端点)；composerDrafts(+Storage,LRU50/256KB,400ms防抖)；contextEpoch(竞态守卫)。

### 7.3 核心改动
- [ ] PasswordAuth删除→纯OAuth(GET /auth/providers门控GitLab)。admin删createUser/pod-config，加suspend/unsuspend。
- [ ] api/client.ts新增端点对齐后端§2；create加requestId/replayed；sendMessage保留clientId；WsEvent加workspace.membership/participants.added.companyId。
- [ ] types.ts EngineId+8，+DetectedEngine/Defaults，Computer/Participant/Message(unconfirmed/key)字段。
- [ ] messages.ts失败分failed/unconfirmed，retry复用clientId，replyCount本地维护。
- [ ] conversations.ts message.new就地patch+watching门控read；participants.ts加workspace过滤。
- [ ] auth.ts加contextEpoch+removeCompany；app.ts草稿结构化；computers映射新字段。
- [ ] AgentEditor加Provider/engineInherit/defaults/requestId；Message区分failed/unconfirmed；Observability加wakes面板；MeView加默认模型编辑；ChatPane恢复Convene。
- [ ] 横切i18n全覆盖；window.cgpool→cumora。

### 7.4 样式/构建
- [ ] globals.css单深色→浅色默认+html.dark(One Dark Pro)，--x-rgb真源，~60 token，首屏防闪；tailwind加darkMode:class；package.json改名0.18.2，ws8.21.3，+js-yaml；electron preload window.cumora+theme IPC，main app://cumora+system主题；新增window-size/cli-path.cjs；capacitor/index/manifest改名。

---

## 8. 建议移植顺序

1. [ ] DB 0002-0009+baseline+ schemacheck晋升门
2. [ ] outbox worker+member表读写（router/ws/membership/scheduler同步切）
3. [ ] idempotent-create+auth/body归一
4. [ ] routing/claims/election+sweeper
5. [ ] computer：registry列→control-stream→session-store→引擎逐个加（先claude/codex secure，再gemini/qwen）
6. [ ] recurrence/日历tick/workspace-cleanup/og+skills SSRF
7. [ ] k8s pre-deploy Job+NetworkPolicy校验+fuse FD契约
8. [ ] 前端：4 members端点+DELETE company+engine-defaults+wakes+providers+requestId/clientId+workspace.membership（其余纯前端可后置）
