# 本地测试身份登录（跳过 Google / Apple）

> 适用：本地 Go 后端 `http://localhost:8787` + 前端 `http://localhost:5180` 联调，`migrate -fresh` 后的空库快速进入工作区。
> 原理：前端 `src/components/AuthGate.tsx` 会消费 URL `/#token=...&companyId=...`，写入 `localStorage[cgpool.auth.token]` 并以 `Authorization: Bearer <token>` 探测 `GET /api/auth/me`，无需 OAuth。
> 安全：仅本地 `cgpool` 库（`postgres://postgres:postgres@localhost:5432/cgpool`），生产库不受影响。Token 有效期 7 天，`migrate -fresh` 后需重建。

## 0. 用户名/密码登录（新流程，与 OAuth 并存）

前端登录页（`http://localhost:5180`）已提供「登录 / 注册 / 忘记密码」表单，
与原有 Google/Apple 按钮并存：

- **注册**：用户名（3-32 位小写字母/数字/_/-）+ 邮箱 + 密码（≥8 位）→ 自动创建
  personal 工作区并登录
- **登录**：用户名或邮箱 + 密码（`POST /auth/login` → `{token, companyId}`）
- **忘记密码**：填邮箱 → 重置邮件走 Resend（`RESEND_API_KEY`）；未配置时
  mock 模式，重置链接打印在 Go 服务日志（`[auth] password reset link ...`）
  ——本地直接复制该链接即可（形如 `http://localhost:5180/#resetToken=...`）
- **重置**：打开链接 → 设新密码 → 所有旧会话失效，重新登录
- **老 OAuth 用户补设密码**：登录后 `POST /me/password`（无需当前密码）
- **合并**：密码用户之后用同邮箱走 Google/Apple 登录会自动关联到同一账号
  （`user_identities` 邮箱自动链接，后端 OAuth 路径不变）

## 1. 当前可用的测试身份

| 字段 | 值 |
|---|---|
| userId | `local-test-user` |
| 邮箱 | `local-test@cgpool.local` |
| 显示名 | `Local Test User` |
| companyId | `personal`（`Personal`） |
| 角色 | `owner` / `isAdmin: true` |
| Token | 运行 `node scripts/seed-local-test-user.mjs` 后输出（7 天有效，每次重建会使旧 Token 失效） |
| 一键登录 URL | 运行脚本后输出的 `url`，形如 `http://localhost:5180/#token=...&companyId=personal` |

> 示例（已失效，仅示格式，勿直接使用）：`http://localhost:5180/#token=XWyBT-aqF8P_lhtSjfmJ_6Pj9P24xPya0ma4PHDfBjE&companyId=personal`
> 若该 URL 打开后仍停留在登录页，说明 Token 已过期或库已被 `migrate -fresh` 清空，执行 §3 重建即可。

## 2. 最快登录（推荐）

1. 确保服务已起：
   ```bash
   curl -s http://127.0.0.1:8787/livez        # {"ok":true}
   curl -s http://127.0.0.1:5180/ -o /dev/null -w "%{http_code}\n"  # 200
   ```
   或 VS Code `Run and Debug` → `Go: server (local :8787)` + `Frontend: Vite + Chrome — 一键启动` / `Fullstack: Go + Frontend`。

2. 浏览器直接打开：

   ```
   http://localhost:5180/#token=XWyBT-aqF8P_lhtSjfmJ_6Pj9P24xPya0ma4PHDfBjE&companyId=personal
   ```

3. 自动进入工作区（`Everyone` 群组 + Atlas/Iris/Bram/Nova 四个默认 Agent 已就绪）。刷新后保持登录。

### 备用：控制台写入

若 URL hash 被拦截，在 `http://localhost:5180` 打开 DevTools Console 执行：

```js
localStorage.setItem('cgpool.auth.token', 'XWyBT-aqF8P_lhtSjfmJ_6Pj9P24xPya0ma4PHDfBjE')
localStorage.setItem('cgpool.auth.company', 'personal')
location.reload()
```

## 3. Token 过期或库已清空时的重建

### 一键重建（幂等）

```bash
node scripts/seed-local-test-user.mjs
# 输出新的 url / token，自行复制打开
```

该脚本会：
- `INSERT ... ON CONFLICT DO UPDATE` 用户、成员、参与者
- `DELETE FROM sessions WHERE user_id='local-test-user'` 后插入新 `sessions`（`token_hash = sha256 base64url`）
- 若 `personal` 的默认 Agent 未就绪，会提示需执行 `OnboardStarterAgents`

### 手动验证

```bash
curl -s -H 'Authorization: Bearer <新token>' -H 'x-company-id: personal' http://127.0.0.1:8787/api/auth/me | jq
curl -s -H 'Authorization: Bearer <新token>' -H 'x-company-id: personal' http://127.0.0.1:8787/api/participants | jq 'map(.name)'
curl -s -H 'Authorization: Bearer <新token>' -H 'x-company-id: personal' http://127.0.0.1:8787/api/conversations | jq 'map(.title)'
```

## 4. 默认 Agent

首次 `migrate -fresh` 后 `personal` 为空。项目已提供幂等初始化（`server-go/internal/agent/onboard.go:OnboardStarterAgents`）：

- Atlas / Iris / Bram / Nova 绑定到当前在线的本地 computer（`comp-*`），并生成各自 DM + `Everyone` 群组。
- 若登录后侧边栏无 Agent，说明 onboarding 未执行，运行：

```bash
GOTOOLCHAIN=auto go run ./cmd/local-seed  # 临时命令，已在上次验证后移除；改用下述 Go 片段或重新配对 computer
```

或重新执行一次 computer 配对（`npx cgpool@latest agent computer --pair <code> --server http://localhost:8787`），Go 配对成功后会自动触发 free-tier onboarding。

## 5. 常见问题

- **仍跳登录页**：`localStorage` 残留旧 token，先 `localStorage.clear()` 再用新 URL。
- **403 not a member of this company**：`x-company-id` 与 `company_members` 不一致，重建脚本已将 `personal` 的 `owner` 设为 `local-test-user`。
- **库已 fresh 但前端仍显示旧数据**：`localStorage` + Zustand 缓存未清，`Cmd+Shift+R` 硬刷新。

## 6. 相关代码

- 前端消费：`src/components/AuthGate.tsx:consumeOAuthFragment` / `src/stores/auth.ts:setSession`
- 后端校验：`server-go/internal/api/auth.go:ResolveSession`（`sessions.token_hash = sha256 base64url`，14 天 idle + 30 天硬过期）
- 默认 Agent：`server-go/internal/agent/onboard.go:OnboardStarterAgents` / `server/src/onboardCompany.ts`
- 调试启动：`.vscode/launch.json` (`Go: server (local :8787)` / `Frontend: Vite + Chrome`)
