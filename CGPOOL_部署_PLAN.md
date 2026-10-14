# 单台 Linux 服务器部署 cgpool（Go 后端 + Docker Compose + k3s 云端 agent）

目标：在一台 Linux 服务器上把本仓库跑成一个可用的私有部署——浏览器打开域名即可登录/聊天/用 agent，
agent 跑在**同一台机器上的 k3s** 里的 per-agent pod。

---

## Context

仓库现状（本轮实读确认）：

- **后端有两套**。Go（`server-go/cmd/server`，默认 `:8787`）是当前开发主路径；Node（`server/src/index.ts`，默认 `:5181`）是仓库里唯一被生产 manifest 使用的（`server/k8s/cgpool-server.gke.yaml`）。**用户选定 Go 作为线上服务。**
- **Go 不提供前端静态文件服务**。全仓库无 `http.FileServer`/`embed`/`dist` 挂载；只有 Node `server/src/index.ts:180-214` 会发 `dist/`。Go 需要 nginx 托管 `dist/` 并反代 `/api` `/runtime` `/ws` `/uploads`。
- **仓库没有任何 Go 的部署产物**：无 Go Dockerfile、无 compose、无 systemd unit。（`server/docker/cgpool-server.Dockerfile` 是 Node 的；`server/docker/agent-computer.Dockerfile` 是 agent pod 镜像；`server/docker/skills-cache/**` 里的 Dockerfile/compose 是 vendored 的 GoFrame 教程，与本项目无关。）
- **agent 的大脑在 pod 内跑，不是 Go 进程内**。`server/go` 只在测试里实例化 turn loop；生产的 agent 执行路径只有两条：k8s pod 镜像里的 Node bundle（`server/src/agents/runtime/pod-agent.ts` → `runAgentTurn`），或用户自己机器上的 BYOA daemon。pod 镜像构建时会打包 `dist/agent/agent-computer.cjs`。
- **Go 启动时不会建表**。`server-go/cmd/migrate`（goose）是唯一入口，且 migrations 目录不 embed，是相对路径 `-dir migrations`。
- **agent pod 需要 Postgres 与 Redis**：`pod-agent.ts:31` 在模块顶层 `import { pool } from '../../db/pool.js'`，`turn.ts:23` import `redis`；两者在 import 期即实例化。orchestrator **不注入** `DATABASE_URL`（实测 pod env 只有 `REDIS_URL`/`OPENAI_*`/`CGPOOL_AGENT_*`），pod 的 pool 因此回落到 `env.ts:35` 默认值 → 必须让 pod env 里出现正确的 `DATABASE_URL`（见步骤 5 的 `user_pod_configs.env`）。
- **pod 连接地址是硬编码的 `host.docker.internal`**：`orchestrator.go:107` 写死 `REDIS_URL=redis://host.docker.internal:6380`（**无法用 env 覆盖**）；`main.go:197` 默认 `CGPOOL_AGENT_RUNTIME_SERVER_URL=http://host.docker.internal:8787/runtime`。在 Linux 上 k3s pod 默认解析不到 `host.docker.internal`，必须在集群侧（CoreDNS hosts）把它指向宿主机 IP，见步骤 5。

**用户已确认的选择**：Go 后端；agent 用 k3s 云端 pod；部署方式 Docker Compose；sub2api 走一次 Setup Wizard 初始化；sub2api 只绑本机不对外；**以当前提交（`82aadab`）新建分支 `deploy_test`、推送到 `origin`、并在该分支上执行本计划**。

**本方案范围**：在 `deploy_test` 分支上新增部署文件（Go 镜像、SPA 镜像、nginx、compose）+ 一份 `.env` 模板 + 一份 pod env 覆盖 + 一份 CoreDNS 解析 + 一次 sub2api 向导 + 一次技能补提交。不改任何应用源码逻辑。

**依赖镜像（全部由 compose 提供，见步骤 4）**：`pgvector/pgvector:pg16`（Postgres）、`redis:7-alpine`、`weishaw/sub2api:latest`（LLM 网关）、自建 Go 镜像、自建 SPA 镜像、`nginx:1.27-alpine`。其中 sub2api 需要**自己的库** `sub2api`（同实例，它自建 105 张表）与共享 Redis；`SUB2API_*` 未配时 Go 回落到全局 `OPENAI_*` 且不报错。

**技能有三个来源，只有第一个随镜像走**（详见步骤 10）：镜像内置（两棵 `skills-cache`，运行中 pod 合并出 82 个）、每 agent 存在 DB `agent_workspace` 的技能（`luzhiyuan` 18 / `agent-62f6` 11 / `fangjie` 95）、以及仓库根的 `insurance_finance_skills/`（实测无任何构建引用）。其中 `server-go/docker/skills-cache/dafang-patent-skill/` **未被 git 跟踪**，新服务器 `git clone` 后会缺这个技能，必须在部署前补提交。

---

## Approach

### 步骤 0 — 建分支 `deploy_test`、发布、并在其上执行

**为什么需要**：所有部署改动要落在独立分支上，不污染当前开发分支。

**已核实的起点**（实测）：当前分支 `public-opinion`，`HEAD = 82aadab2948e764463c9374980d122640039fc95`，
且 `origin/public-opinion` 已在同一提交。远端 `origin = git@github.com:cuczhangyi/go-cumora.git`，
SSH 走 `~/.ssh/config` 里的 `ssh.github.com:443` + 本机 7890 代理（`ssh -T git@github.com` 已验证返回
`Hi cuczhangyi!`）。`deploy_test` 在远端不存在。

```bash
cd <repo root>
git fetch origin
git rev-parse HEAD          # 必须等于 82aadab2948e764463c9374980d122640039fc95
git checkout -b deploy_test
```

**先把未跟踪的技能补进来**（步骤 10 的 GIT GAP 1；这是唯一必须提交的技能改动）：

```bash
git add server-go/docker/skills-cache/dafang-patent-skill
git commit -m "chore(deploy): track dafang-patent-skill so the agent image ships it"
```

**严禁 `git add -A` / `git add .`**：工作区里还有与本任务无关、且不应提交的东西（实测）：
`finance_mock/finance_mock`、`insurance_mock/insurance_mock`（被修改的二进制）、
`crm_mock/crm_mock`（未跟踪）、`server-go/cmd/server/__debug_bin432678254`（调试期构建产物）。
只按**具体路径** add，逐个 `git status --short` 复核后再提交。

推送分支（此后每完成一个部署步骤就推一次）：

```bash
git push -u origin deploy_test
```

**边界**：若 `git push` 报 `Connection closed ... port 65535`，是本机代理抖动（实测出现过一次），
重试一次即可；仍失败则确认 7890 代理在运行（`nc -z 127.0.0.1 7890`）。

### 步骤 1 — 新增 Go 后端镜像 `deploy/Dockerfile.server-go`

**为什么需要**：仓库无 Go 镜像。新建多阶段构建，产物是静态二进制。

`deploy/Dockerfile.server-go`：

```dockerfile
FROM golang:1.24-bookworm AS build
WORKDIR /src
ENV GOTOOLCHAIN=auto
COPY server-go/go.mod server-go/go.sum ./
RUN go mod download
COPY server-go/ ./
RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-s -w" -o /out/cgpool-server ./cmd/server \
 && CGO_ENABLED=0 GOOS=linux go build -ldflags="-s -w" -o /out/cgpool-migrate ./cmd/migrate

FROM debian:bookworm-slim
# kubectl 必需：Go orchestrator 用 exec.Command("kubectl") 建/删 agent pod
# （server-go/internal/computer/orchestrator.go NewExecKubectlRunner）。
RUN apt-get update \
 && apt-get install -y --no-install-recommends ca-certificates curl tini \
 && curl -fsSL -o /usr/local/bin/kubectl \
      "https://dl.k8s.io/release/$(curl -fsSL https://dl.k8s.io/release/stable.txt)/bin/linux/$(dpkg --print-architecture)/kubectl" \
 && chmod +x /usr/local/bin/kubectl \
 && rm -rf /var/lib/apt/lists/*
WORKDIR /app
COPY --from=build /out/cgpool-server /out/cgpool-migrate /usr/local/bin/
# migrations 目录不 embed，必须随镜像带上，且 cwd 要能相对找到它
COPY server-go/migrations ./migrations
COPY server-go/config.yaml ./config.yaml
ENTRYPOINT ["/usr/bin/tini", "--"]
CMD ["cgpool-server"]
```

关键点：`CGO_ENABLED=0` 得到纯静态二进制（pgx/redis 都是纯 Go）；`migrations/` 与 `config.yaml` 放在 `/app`，因为 `cmd/migrate` 的 `-dir` 默认 `"migrations"` 是相对 cwd（`server-go/cmd/migrate/main.go:24`）。

**边界**：`kubectl` 版本用 upstream stable；离线环境改为预下载 kubectl 并 `COPY` 进去。

### 步骤 2 — 新增 SPA 镜像 `deploy/Dockerfile.spa`

**为什么需要**：Go 不发静态文件，nginx 需要一个装着 `dist/` 的卷/镜像。

```dockerfile
FROM node:20-bookworm-slim AS build
WORKDIR /app
COPY package.json package-lock.json ./
RUN npm ci --no-audit --no-fund --prefer-offline --ignore-scripts
COPY src ./src
COPY public ./public
COPY index.html ./
COPY vite.config.ts ./
COPY tsconfig.json tsconfig.node.json ./
COPY postcss.config.js tailwind.config.ts ./
# VITE_CGPOOL_API_BASE 留空 → 前端用相对 URL（/api、/ws），同源由 nginx 反代。
RUN npm run build

FROM busybox:1.36
COPY --from=build /app/dist /dist
# one-shot：把 dist 拷进共享卷后退出。compose 用 service_completed_successfully
# 让 nginx 等它跑完（见步骤 4），所以这里**不能** sleep infinity，否则该服务
# 永远是 running，V1 的 "spa exited(0)" 断言不成立。
CMD ["sh", "-c", "cp -r /dist/. /srv/"]
```

用 `--ignore-scripts` 与 `npm run build`（= `tsc -b && vite build`）照抄 `server/docker/cgpool-server.Dockerfile:48-73` 的既有做法，理由相同（`electron-icon-builder` 的 `phantomjs-prebuilt` postinstall 在 slim 镜像里没有 `bzip2` 会失败）。

**边界**：`init` 容器把 `dist/` 拷进共享卷，nginx 只读挂载。

### 步骤 3 — 新增 nginx 配置 `deploy/nginx.conf`

**为什么需要**：Go 不含静态托管；前端与 API 必须同源（前端走相对 URL）。

```nginx
server {
  listen 80;
  server_name _;
  root /srv;
  index index.html;

  # 上传体积：agent 会传图片/文件
  client_max_body_size 64m;

  # Go 后端（compose 服务名 server）
  location /api/     { proxy_pass http://server:8787; proxy_set_header Host $host;
                       proxy_set_header X-Real-IP $remote_addr; proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
                       proxy_set_header X-Forwarded-Proto $scheme; }
  location /runtime/ { proxy_pass http://server:8787; proxy_set_header Host $host;
                       proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
                       # SSE 长连：关缓冲、放宽超时（wake-stream 是 SSE）
                       proxy_buffering off; proxy_cache off; proxy_read_timeout 3600s; proxy_send_timeout 3600s; }
  location /uploads/ { proxy_pass http://server:8787; proxy_set_header Host $host; }
  location /health   { proxy_pass http://server:8787; }
  location /livez    { proxy_pass http://server:8787; }
  location /ws       { proxy_pass http://server:8787; proxy_http_version 1.1;
                       proxy_set_header Upgrade $http_upgrade; proxy_set_header Connection "upgrade";
                       proxy_set_header Host $host; proxy_read_timeout 3600s; }

  # SPA 回退（/invite/<token>、/#token=... 等客户端路由）
  location / { try_files $uri $uri/ /index.html; }
}
```

**必须包含 `/runtime/` 的 SSE 与 `/ws` 的 Upgrade 头**：`/runtime/wake-stream` 是 agent pod 的 SSE 通道（`server-go/internal/runtime/server.go:360`），`/ws` 是主 WS（`server-go/internal/api/server.go:123`，客户端连 `/ws?t=<ticket>`，`src/api/client.ts:1506`）。少了这两段，agent 永不唤醒、前端不实时。

**边界**：TLS 由外层（Caddy/Cloudflare/证书挂载）终止；本文件只监听 80。若要本机终止 TLS，在 compose 里加挂 443 与证书路径。

### 步骤 4 — 新增 `deploy/docker-compose.yml`

**为什么需要**：编排 Postgres + Redis + sub2api + Go + nginx + SPA。

**本步骤新增的文件**：`deploy/docker-compose.yml`、`deploy/initdb/01-create-sub2api.sql`（一行 `CREATE DATABASE sub2api;`，供 Postgres 首次初始化时自动建库）、`deploy/kubeconfig.yaml`（由下方命令生成）。

服务清单。`restart` 分两类，**不能统一**：`postgres`/`redis`/`server`/`nginx` 用 `unless-stopped`；
`migrate` 与 `spa` 是一次性任务，用 `restart: "no"`（否则它们跑完会立刻被重启、循环执行）：

| 服务 | 镜像 | restart | 说明 |
|---|---|---|---|
| `postgres` | `pgvector/pgvector:pg16` | `unless-stopped` | pgvector 是加分项（migration 里 `CREATE EXTENSION vector` 是 best-effort，缺失只降级 embedding） |
| `redis` | `redis:7-alpine` | `unless-stopped` | pubsub/wake 总线 |
| `sub2api` | `weishaw/sub2api:latest`（官方；本地实测 ✔） | `unless-stopped` | LLM 网关：per-user key + 额度记账。需要**自己的库** `sub2api`（同实例）+ 共享的 Redis |
| `migrate` | 步骤 1 的 Go 镜像 | `"no"` | `entrypoint: ["cgpool-migrate"]`，`depends_on: postgres healthy`，跑完退出(0) |
| `server` | 步骤 1 的 Go 镜像 | `unless-stopped` | 依赖 `migrate: service_completed_successfully` |
| `spa` | 步骤 2 的镜像 | `"no"` | 一次性：拷 `dist/` 进卷 `webroot` 后退出(0) |
| `nginx` | `nginx:1.27-alpine` | `unless-stopped` | 挂 `webroot:ro`；依赖 `spa: service_completed_successfully` |

**sub2api 的两个硬要求**（本地实测得来）：

1. **独立数据库 `sub2api`**。它的 `config.yaml` 里 `dbname: sub2api`，与 cgpool 共用一个 Postgres 实例但不同库；它**自己建表**（实测 105 张，`atlas_schema_revisions` 说明用 atlas 迁移），所以 `migrate` 服务只跑 cgpool 的 goose，不要管它。
   建库：`postgres` 服务启动后执行一次

   ```bash
   docker compose exec postgres psql -U postgres -c 'CREATE DATABASE sub2api'
   ```

   或放进 `postgres` 服务的 `docker-entrypoint-initdb.d/`（新建 `deploy/initdb/01-create-sub2api.sql`，内容即上面这句 SQL；Postgres 官方镜像会在**首次**初始化数据卷时自动执行）。

2. **Redis 与 Postgres 都要能被它解析**：`config.yaml` 里写的是 `host: cumora-postgres` / `host: cumora-redis`（本地容器名）。compose 里要让它指向 `postgres` / `redis` 两个服务名 —— 通过向导填写，见步骤 9。

**端口**：`sub2api` 只绑本机，不对外 —— `ports: ["127.0.0.1:8300:8080"]`。注意是 `8080`（容器内端口），不是 8300。

`server` 需要这些额外项（缺一即坏）：

```yaml
    volumes:
      # kubeconfig：不要直接挂 /etc/rancher/k3s/k3s.yaml —— 它里面的
      # server 是 https://127.0.0.1:6443，在容器内指向容器自身，kubectl 连不上；
      # 且该文件是 0600 root:root。改为先由运维生成 deploy/kubeconfig.yaml
      #（见下方命令），只读挂载，无需改权限。
      - ./kubeconfig.yaml:/kubeconfig.yaml:ro
      # uploads 本地盘模式（UPLOAD_DIR 默认 os.TempDir()/cgpool-uploads，必须持久化）
      - uploads:/var/lib/cgpool/uploads
    extra_hosts:
      # 让容器里的 "host.docker.internal" 指向宿主机（Go 默认值里用到；见步骤 5）
      - "host.docker.internal:host-gateway"
    environment:
      KUBECONFIG: /kubeconfig.yaml
      CGPOOL_AGENT_NAMESPACE: "default"   # 见步骤 6：走 privileged 路径，无需 device plugin
```

生成 `deploy/kubeconfig.yaml`（把 API server 指到宿主机 IP，权限给到可读）：

```bash
HOST_IP=<步骤 5 里选出的宿主机内网 IP>
sudo sed "s#server: https://127.0.0.1:6443#server: https://${HOST_IP}:6443#" \
  /etc/rancher/k3s/k3s.yaml > deploy/kubeconfig.yaml
sudo chown "$(id -u):$(id -g)" deploy/kubeconfig.yaml && chmod 600 deploy/kubeconfig.yaml
# 验证（在宿主机上直接试，确认该 IP 可达且证书 SAN 覆盖它）
KUBECONFIG=$PWD/deploy/kubeconfig.yaml kubectl get nodes
```

断言：`kubectl get nodes` 返回 `Ready` 且没有 TLS 证书错误。若报 `x509: certificate is valid for ...`，说明该 IP 不在 k3s 证书 SAN 里——此时改用 k3s 启动参数里的 `--tls-san` 已覆盖的主机名（`sudo cat /etc/rancher/k3s/k3s.yaml` 里 `server:` 的主机名往往就是可用的那个），或直接用节点 IP。

`server` 的环境变量（`env_file: .env` + 覆盖）：

```
ADDR=:8787
MIGRATE_DATABASE_URL=postgres://cgpool:<pg_pw>@postgres:5432/cgpool?sslmode=disable
REDIS_URL=redis://redis:6379/0
UPLOAD_DIR=/var/lib/cgpool/uploads
RUNTIME_JWT_SECRET=<openssl rand -hex 32>
CGPOOL_AGENT_RUNTIME_SERVER_URL=http://host.docker.internal:8787/runtime   # pod 经 CoreDNS hosts 回到本机
OPENAI_API_KEY / OPENAI_BASE_URL / OPENAI_MODEL / OPENAI_MODEL_SUPPORT     # 全局回落 key（sub2api 未配时用）
ENABLE_AGENT_PODS=true                     # 默认即 true；显式写出来避免歧义

# ── sub2api 网关接入（Sub2apiConfigured() = 两者都非空；sub2api.go:59）──
SUB2API_INTERNAL_URL=http://sub2api:8080        # compose 服务名 + 容器内端口
SUB2API_POD_OPENAI_BASE=http://host.docker.internal:8300/v1   # 注入 pod 的 base（pod 走宿主机端口）
SUB2API_ADMIN_KEY=<步骤 9 从 sub2api 后台生成的 admin key>
SUB2API_TIER_FREE_GROUP_ID=2
SUB2API_TIER_PRO_GROUP_ID=3
SUB2API_TIER_MAX_GROUP_ID=4
```

`SUB2API_*` 两个 key 必填才启用网关（`Sub2apiConfigured()` 要求 `SUB2API_INTERNAL_URL` 与 `SUB2API_ADMIN_KEY` 都非空）；不填则回落到全局 `OPENAI_*`，**不会报错**，但失去 per-user key 与额度记账。

分组 ID 映射（`sub2api.go:34 tierToGroupId`）：`free=2 / pro=3 / max=4`。**这三个分组必须在 sub2api 后台手工建好**（步骤 9），且 `subscription_type` 必须是 `subscription`（`standard` 会在 assign 订阅时返回 `GROUP_NOT_SUBSCRIPTION_TYPE`）。

注意 `MIGRATE_DATABASE_URL` 与 `REDIS_URL` 用的是 **compose 服务名**（`postgres`/`redis`），因为 Go **不读 `DATABASE_URL`**（`config.go:195` 只读 `MIGRATE_DATABASE_URL`）。

**Redis 必须同时发布到宿主机 `6380`**（`ports: ["6380:6379"]`）。原因：pod 侧 `REDIS_URL` 被 orchestrator 写死为 `redis://host.docker.internal:6380`（`orchestrator.go:107`），pod 走宿主机 `6380` 才能到 Redis。同理 Postgres 发布 `5432:5432`，供 pod 的 `DATABASE_URL` 使用（步骤 5）。

端口分配（避免与宿主机已有服务冲突）：
- `nginx`: `80:80`（若外层已有反代，改为 `8080:80`）
- `server`: `8787:8787`（pod 经 `host.docker.internal:8787` 回连，必须发布到宿主机）
- `postgres`: `5432:5432`
- `redis`: `6380:6379`（**宿主机端口必须是 6380**，pod 的 `REDIS_URL` 写死指向它）
- `sub2api`: `127.0.0.1:8300:8080`（仅本机；pod 经 `host.docker.internal:8300` 用它）

**边界**：`postgres` 用 `healthcheck: pg_isready`；`migrate` 用 `service_completed_successfully` 保证顺序。若 `migrate` 因 pgvector 缺失告警，不是失败（migration 里是 `EXCEPTION WHEN OTHERS`）。

### 步骤 5 — 新增 `deploy/env.example` 与 `deploy/README.md`

`deploy/env.example`（照抄 `.env.example` 的注释风格，只留 Go 路径实际读取的键）：

```
# ── 必填 ──
POSTGRES_PASSWORD=<强口令>
RUNTIME_JWT_SECRET=<openssl rand -hex 32>
OPENAI_API_KEY=<...>
OPENAI_BASE_URL=<OpenAI 兼容端点>
OPENAI_MODEL=gpt-5.5
OPENAI_MODEL_SUPPORT=gpt-5.4-mini

# ── 域名/前端 ──
CGPOOL_PUBLIC_ORIGIN=https://你的域名
CGPOOL_AUTH_DONE_URL=https://你的域名/
CGPOOL_WEB_BASE_URL=https://你的域名
ALLOWLISTED_ADMIN_EMAILS=<你的邮箱>      # 注册后自动提权为 admin（server-go/internal/api/oauth.go:511）

# ── sub2api 网关（步骤 9 跑完向导后再填这两项；不填则回落全局 OPENAI_*）──
SUB2API_ADMIN_KEY=
SUB2API_TIER_FREE_GROUP_ID=2
SUB2API_TIER_PRO_GROUP_ID=3
SUB2API_TIER_MAX_GROUP_ID=4

# ── 可选：OAuth / 邮件 / R2 ──
# GOOGLE_CLIENT_ID / GOOGLE_CLIENT_SECRET / GITHUB_CLIENT_ID / GITHUB_CLIENT_SECRET
# RESEND_API_KEY  （不填=mock，重置链接打印在服务日志）
# R2_ENDPOINT / R2_BUCKET / R2_ACCESS_KEY_ID / R2_SECRET_ACCESS_KEY / R2_PUBLIC_BASE
```

（`SUB2API_INTERNAL_URL`、`SUB2API_POD_OPENAI_BASE` 是固定值，直接写在 compose 文件里，不进 `.env`。）

`deploy/README.md` 写清：前置（docker、docker compose、k3s、`kubectl`）、四条命令（见 Verification）、以及下面两个必须手做的 pod 侧配置。

**必须手做的 pod 侧配置（否则 agent pod 起不来/连不上）**：

1. **pod 的 `DATABASE_URL`**：`user_pod_configs.env` 是注入 pod 的扩展开关（`main.go:207-215`）。写入：

   ```sql
   UPDATE user_pod_configs
      SET env = env::jsonb || '{"DATABASE_URL":"postgres://cgpool:<pg_pw>@<宿主机内网IP>:5432/cgpool"}'::jsonb;
   ```

   注意 pod 在 k3s 里，解析不到 compose 服务名 `postgres`，必须用**宿主机 IP**（compose 已把 5432 发布到宿主机）或 k3s 能解析的地址。

2. **pod 的 `host.docker.internal`（硬前提）**：pod 侧 `REDIS_URL` 被 orchestrator 写死为 `redis://host.docker.internal:6380`（`orchestrator.go:107`），**无法用 env 覆盖**；`CGPOOL_AGENT_RUNTIME_SERVER_URL` 默认也是该主机名。k3s 的 pod 默认解析不到它，必须在集群侧提供解析：

```bash
# 1) 取宿主机在 k3s 节点网段里的 IP（不是 127.0.0.1）
ip -4 addr show | grep -oP 'inet \K[\d.]+' | grep -v '^127\.'
HOST_IP=<上面选出的 IP>

# 2) 让 CoreDNS 解析 host.docker.internal → 宿主机
kubectl -n kube-system get configmap coredns -o yaml > /tmp/coredns.yaml
# 在 Corefile 的 .:53 块内加 hosts 插件（放在 kubernetes 之前）：
#     hosts {
#         $HOST_IP host.docker.internal
#         fallthrough
#     }
kubectl -n kube-system apply -f /tmp/coredns.yaml
kubectl -n kube-system rollout restart deployment coredns

# 3) 验证（起一个临时 pod 解析）
kubectl run dnstest --rm -it --restart=Never --image=busybox:1.36 -- \
  sh -c 'nslookup host.docker.internal; nc -zv host.docker.internal 6380'
```

断言：`nslookup` 返回该 IP，且 `nc` 对 `6380` 报 `open`（说明 pod 能到宿主机 Redis）。

同时 compose 的 `server` 服务自己也要能解析 `host.docker.internal`（步骤 4 的 `extra_hosts`），否则 Go 生成的 manifest 里给的地址在 pod 侧与 server 侧指向不同主机。

`deploy/README.md` 必须写清 `$HOST_IP` 是「宿主机在 k3s 节点网段里的 IP」，并给出上面的取法。

### 步骤 6 — pod 命名空间与 FUSE

**为什么需要**：Go 的 manifest 生成器按 `CGPOOL_AGENT_NAMESPACE` 分支：值等于空或 `"default"` 时走 `privileged: true` + hostPath `/dev/fuse`（`orchestrator.go:150-156`）；其它命名空间走 `SYS_ADMIN` + `devic.es/fuse` 资源申领（需要 generic-device-plugin，见 `server/k8s/generic-device-plugin.note`）。

**决策（已定，不留选择）**：`CGPOOL_AGENT_NAMESPACE=default`，即走 `privileged: true` 路径。理由：单机自用，不需要 device plugin 这一整条额外依赖；`privileged` 的代价在单租户自有服务器上可接受。步骤 4 的 compose 已写死该值。

配套动作（否则 pod 到不了 Running）：

```bash
# FUSE 需要宿主机的 /dev/fuse（orchestrator 会以 hostPath CharDevice 挂入）
ls -l /dev/fuse        # 必须存在；不存在则 sudo modprobe fuse
```

**边界**：`CGPOOL_AGENT_NAMESPACE` 同时决定 kubectl 的 namespace，`default` 在 k3s 里必然存在，无需 `create ns`。

若要改成更严的隔离（本方案不采用，仅备查）：设 `CGPOOL_AGENT_NAMESPACE=cgpool-agents`、
`kubectl create ns cgpool-agents`、并安装 `squat/generic-device-plugin`
（`kubectl apply -f https://raw.githubusercontent.com/squat/generic-device-plugin/main/manifests/generic-device-plugin.yaml`
+ `generic-device-plugin.note` 里的 patch），同时步骤 2 的 V4 命令里 `-n default` 改为 `-n cgpool-agents`。

### 步骤 7 — 构建并加载 agent-computer 镜像到 k3s

**为什么需要**：云端 pod 用 `CGPOOL_AGENT_COMPUTER_IMAGE`（默认 `quay.io/yetoneful/cgpool-agent-computer:dev`）。单机要么能拉公网镜像，要么本地构建。

本地构建（必须在**仓库根**，因为要 COPY 多棵树）：

```bash
bash server/docker/build-agent-image.sh cgpool-agent-computer:local
```

该脚本先跑 `node server/src/scripts/build-agent-bundle.mjs` 生成 `dist/agent/agent-computer.cjs`，再 `docker build`——**必须先跑脚本**，否则镜像里是旧 bundle（脚本头部注释记录了 2026-09-14 因此 CrashLoop）。

镜像进入 k3s（任选）：
- `docker save cgpool-agent-computer:local | sudo k3s ctr images import -`（k3s 内含 containerd），或
- 推到私有 registry 并设 `CGPOOL_AGENT_COMPUTER_IMAGE`。

同时把 `server` 容器的 `CGPOOL_AGENT_COMPUTER_IMAGE` 指向该 tag。

### 步骤 8 — 域名与首发账号

1. DNS A 记录指向服务器。
2. 首次打开域名 → 注册（`POST /auth/register` 自建用户 + personal 工作区 + all-hands，**无需 seed**；`server-go/internal/api/password.go:236`）。
3. 若要 admin 权限：注册邮箱写进 `ALLOWLISTED_ADMIN_EMAILS` 后重启，或直接 `UPDATE users SET is_admin=TRUE WHERE email=...`。

**边界**：`app_settings.waitlist_enabled` 为 `true` 时会挡住注册（`infra.go:33`）；新库无此行 → 不挡。

### 步骤 9 — sub2api 网关初始化（跑一次向导）

**为什么需要**：`server` 要用 `SUB2API_ADMIN_KEY` 走管理 API（建镜像用户、assign 订阅），该 key 只能从 sub2api 后台生成。sub2api 的 `config.yaml` **不是由环境变量驱动的**（实测镜像 entrypoint 只做 chown，无 env 模板；字符串里也没有 `DATABASE_URL`/`REDIS_URL` 这类键），首次进 web 会走 **Installation Wizard**。

在服务器上（浏览器需能到 `127.0.0.1:8300`，用 SSH 端口转发 `ssh -L 8300:127.0.0.1:8300 user@server`）：

1. 打开 `http://127.0.0.1:8300` → 向导里填：
   - Database host `postgres`、port `5432`、user `postgres`、password `<POSTGRES_PASSWORD>`、dbname `sub2api`、sslmode `disable`
   - Redis host `redis`、port `6379`、db `0`、无密码
   - 管理员账号（邮箱 + 强口令）
   > 这里必须填 **compose 服务名**（`postgres`/`redis`），不是 `localhost` —— sub2api 在同一个 compose 网络里。
2. 向导完成后，进入后台 → **Compliance**：admin 的全部写操作在确认合规声明前会被 `ADMIN_COMPLIANCE_ACK_REQUIRED` 挡住。填入确认短语：
   `I have read, understood, and agree to the Sub2API Deployment and Operation Compliance Commitment`
3. 建 **3 个分组**，`subscription_type` 必须选 `subscription`（不是 `standard`）：
   `free`(id 2) / `pro`(id 3) / `max`(id 4)。ID 必须与 `.env` 里 `SUB2API_TIER_*_GROUP_ID` 一致；
   若向导生成的 ID 不同，**以实际 ID 为准去改 `.env`**（`tierToGroupId` 只是读 env，不认名字）。
4. 建 **channel + account**：platform `openai`，base_url 填你真实上游（如 `https://api.deepseek.com/v1`），
   填入真实上游 key，绑定到上面 3 个分组；并配 `model_mapping` 让请求的模型名映射到上游真实模型名。
5. 生成 **admin key**：后台 → Settings → `POST /api/v1/admin/settings/admin-api-key/regenerate`（或界面上对应按钮），
   把结果填进 `.env` 的 `SUB2API_ADMIN_KEY`，然后 `docker compose up -d server` 重启 Go。
6. 断言网关真的可用（用真实上游 key 之外的最小验证）：

```bash
# 管理 API 能通（admin key 生效）
curl -s -H 'x-api-key: <SUB2API_ADMIN_KEY>' http://127.0.0.1:8300/api/v1/admin/groups | head -c 200
# 从宿主机侧验证 pod 会用的那个地址
curl -s -o /dev/null -w '%{http_code}\n' http://127.0.0.1:8300/health
```

**已知限制（官方镜像，实测）**：官方 `weishaw/sub2api` **缺少 Cumora fork 的 `POST /api/v1/admin/users/:id/api-keys`（mint）端点**（`docs/GO_NODE_PARITY_REPORT_2026-08-27.md:647` 记录）。后果是 `ProvisionUser` 的 mint 步 404，随后走 best-effort legacy fallback —— 登录/配额/agent 仍可用，但**新用户的 per-user key 不会自动签发**，系统会回落到全局 `OPENAI_API_KEY` 记账。若要完整的 per-user key，需要 fork 版镜像；本方案按官方镜像执行，不影响可用性。

**边界**：向导只在**首次**（数据卷里没有 `.installed`）出现。若中途想重跑，删卷 `docker compose down -v` 会连 cgpool 数据一起清掉——只删 sub2api 卷：`docker volume rm deploy_sub2api-data`。

### 步骤 10 — 技能（三层来源，全部随部署带走）

**为什么需要**：pod 里的技能来自**三处**，只有第一层是镜像自带的；第二、三层在数据库里，`git clone` 拿不到。

**① 镜像内置技能（两层树，镜像构建时 COPY）**

`server/docker/agent-computer.Dockerfile:152,159` 把两棵树打进镜像：

| 源 | 目标 | 目录数 | **git 跟踪的目录数** |
|---|---|---|---|
| `server/docker/skills-cache` | `/opt/skills` | 67 个技能目录（+1 个 `skills.zip` 文件，非技能） | **67（全跟踪）** |
| `server-go/docker/skills-cache` | `/opt/skills-go` | 17 | **14** |

entrypoint 把 `/opt/skills-go` 以 no-clobber 方式合并进 `/opt/skills`，所以运行中的 pod 里
`/opt/skills` 共 **82** 个（67 + 17 − 2 个同名重叠：`Kami`、`ui-ux-pro-max`）。
实测量得 82，与算式一致。

**必须处理的两个 git 缺口**（否则新服务器上 `git clone` 后构建出的镜像会缺技能）：

1. **`server-go/docker/skills-cache/dafang-patent-skill/` 未被跟踪**（实测 `git status` 显示为 `??`）。它有真实内容（`SKILL.md`/`references`/`tools`/`tests` 等）。
   → 部署前在开发机上执行 `git add server-go/docker/skills-cache/dafang-patent-skill && git commit`，推到部署用的分支/远端；否则该技能在新服务器上不存在。

2. **`server-go/docker/skills-cache/Kami/` 与 `ui-ux-pro-max/` 是空壳**：目录里只有 `.claude/` 与 `dist/kami.zip`，而 `.gitignore:20` 的 `.claude/` 规则让它们全部文件被忽略（`git check-ignore` 命中 `.gitignore:20`），所以**跟踪文件数为 0**。
   → 这两个技能在 `server/docker/skills-cache/` 里已有**被跟踪的同名版本**（68 棵全跟踪那棵），镜像里的同名技能来自那一棵。因此**无需为它们补 git**；但要在 `deploy/README.md` 里写明「`server-go/docker/skills-cache/Kami|ui-ux-pro-max` 是本地残留，可删」。若想彻底干净，执行 `rm -rf` 这两个目录（它们是空壳，删掉不影响镜像 —— `COPY server-go/docker/skills-cache /opt/skills-go` 仍会成功）。

**② 每 agent 的技能（存在数据库 `agent_workspace`，`clone` 拿不到）**

实测各 agent 的技能数量与来源：

| agent | 技能数 | 来源 |
|---|---|---|
| `luzhiyuan` | 18 | `scripts/provision-pr-agent.mjs` —— 从 `server-go/docker/skills-cache/pr-*` 三个技能树导入 |
| `agent-62f6` | 11 | `scripts/import-history-skill.mjs` —— `history-topic-tone` / `history-trend-writer` |
| `fangjie` | 95 | `scripts/import-local-skills.mjs` —— 从**开发机的 `~/.claude/skills`** 导入，该目录有 69 个技能 |

→ 部署时按需重放这三条链路（它们都只是写 `agent_workspace`）：

```bash
# 陆知远（pr-* 三技能）—— 脚本内 AGENT_ID/COMPANY 默认值需按需覆盖
node scripts/provision-pr-agent.mjs <agentId> <companyId>

# 史鉴（history-* 三技能：trend-writer / topic-tone / narrative）
node scripts/import-history-skill.mjs <agentId>

# fangjie 的 95 个里，只有 account-advisor / compliance-guard / expo-leads / intel-weekly /
# presales-advisor / project-pm / renewal-cs / sales-warroom / tender-responder 这 9 个在
# server-go/docker/skills-cache 里有可跟踪的源；其余（delivery-advisor / legal-review /
# overseas-channel / voice-of-customer / talent-scout 等）**既不在两棵 skills-cache 里，
# 也不在开发机 ~/.claude/skills 里**——它们是运行时由 agent 自己经 `cgpool skills create`
# 写进 DB 的，无法从仓库复现。
```

→ **决策**：新部署**不尝试复现 fangjie 的运行时自建技能**；改为：
1. 用 `scripts/provision-pr-agent.mjs` 建 `luzhiyuan`（pr-* 三技能，仓库可复现）。
2. 用 `scripts/import-local-skills.mjs` 在**新服务器**上跑一次，把该机 `~/.claude/skills` 里的技能导入指定 agent。
   在服务器上准备技能源：`cp -r server/docker/skills-cache/* ~/.claude/skills/`（68 棵，仓库全跟踪）。
   这样新机上任何 agent 都能通过同一条脚本拿到与镜像一致的那批技能。
3. fangjie 这类"自建"技能靠 agent 在运行期自己 `cgpool skills create` 重建——这是原生用法，不在部署范围内。

**③ `insurance_finance_skills/`（仓库根，2 个技能）**

实测：**没有任何镜像构建或脚本引用它**（`grep` 无命中）。它是独立目录，不进 pod 镜像。
→ 若你需要它进 pod，必须显式加进步骤 7 的镜像构建（在 `agent-computer.Dockerfile` 里加一行 `COPY insurance_finance_skills /opt/skills-go/`）；本方案**不改该 Dockerfile**，仅在 `deploy/README.md` 记一句"该目录当前不进镜像"。

**验证技能到位（步骤 7 之后、V4 之前）**：

```bash
# 镜像里的技能数（期望 85 = 68 + 17；若 dafang 未提交则为 84）
sudo k3s kubectl exec -n default agent-<id> -- sh -c 'ls /opt/skills | wc -l; ls /opt/skills-go | wc -l'

# 某 agent 在 DB 里的技能（对上表：luzhiyuan=18 / agent-62f6=11）
docker compose exec postgres psql -U postgres -d cgpool -Atc \
  "select agent_id, count(*) from agent_workspace where path like 'skills/%/SKILL.md' group by 1"
```

---

## Critical files & anchors

| 文件 | 符号/区域 | 为什么 |
|---|---|---|
| `server-go/cmd/server/main.go` | `:150` `ENABLE_AGENT_PODS` 门、`:197` runtime URL 默认、`:98-118` kubectl context、`:207` podUserConfig | 决定 pod 子系统是否启动、pod 怎么回连服务器 |
| `server-go/internal/computer/orchestrator.go` | `:107` 硬编码 pod env、`:150-156` namespace 分支与 privileged | pod env 与 FUSE 权限的唯一来源 |
| `server-go/internal/config/config.go` | `:190-201` DSN 解析顺序、`:218-229` listen 解析 | 确认 Go **不读 `DATABASE_URL`**、只读 `MIGRATE_DATABASE_URL` |
| `server/src/agents/runtime/pod-agent.ts` | `:31` `import { pool }`、`:23`(turn.ts) `import { redis }` | 证明 pod 必须有 `DATABASE_URL` 与 `REDIS_URL` |
| `server-go/internal/agent/sub2api.go` | `:59` `Sub2apiConfigured`、`:34` `tierToGroupId`、`:73` `Sub2apiOpenAIBaseURL` | 网关启用条件、分组 ID 映射、pod 注入的 base |
| `docs/GO_NODE_PARITY_REPORT_2026-08-27.md` | `:629`/`:647`/`:651` | sub2api 部署事实：镜像 `weishaw/sub2api`、分组 `subscription_type` 要求、合规确认短语、mint 端点缺失 |
| `server/docker/agent-computer.Dockerfile` | `:152` `COPY server/docker/skills-cache /opt/skills`、`:159` `COPY server-go/docker/skills-cache /opt/skills-go` | 技能进镜像的两条唯一路径；步骤 10 的 git 缺口直接决定它们是否存在 |
| `server/docker/cgpool-server.Dockerfile` | `:48-73` spa-build 阶段 | 步骤 2 照抄的构建方式与 `--ignore-scripts` 理由 |

---

## Verification

前置：服务器已装 docker + compose + k3s；仓库已 `git clone`；`deploy/env.example` 已复制为 `deploy/.env` 并填好。

**分支与推送核对（步骤 0 之后随时可查）**：

```bash
git rev-parse --abbrev-ref HEAD        # 期望 deploy_test
git log --oneline -3                   # 顶部应为步骤 0 的技能提交
git status --short                     # 期望只剩与部署无关的那几项（mock 二进制 / __debug_bin）
git ls-remote --heads origin deploy_test | head -1   # 非空即已发布
```

每个部署步骤完成后 `git push` 一次，保持远端与本地一致（本次实际改动集中在 `deploy/` 目录）。

### V1 — 起栈

```bash
cd deploy
# 首次必须先建 sub2api 的库（步骤 4 的 initdb 会自动做；手工补的话见下）
docker compose --env-file .env up -d --build
docker compose ps          # 期望：postgres/redis/sub2api/nginx/server 为 running；migrate 与 spa 为 exited(0)
```

断言：
- `docker compose logs migrate | tail -3` 输出 `migrations applied`（`server-go/cmd/migrate/main.go:59`）。
- `curl -s localhost/api/health`（经 nginx）返回 `{"ok":true}`。
- `curl -s localhost/health`、`curl -s localhost/livez` 同。
- `curl -s -o /dev/null -w '%{http_code}\n' localhost/` 返回 `200`，且 `curl -s localhost/ | grep -o '<div id="root">'` 命中（SPA 已就位）。
- `curl -s -o /dev/null -w '%{http_code}\n' http://127.0.0.1:8300/health` 返回 `200`（sub2api 已起来；此时还没跑向导，向导页也在 200）。
- `curl -s -o /dev/null -w '%{http_code}\n' http://<服务器公网IP>:8300/` 应**失败**（连接被拒/超时）—— 验证 sub2api 没暴露到公网。

### V2 — 建库正确性（不是靠日志推断）

```bash
docker compose exec postgres psql -U postgres -c '\l' | grep -E 'cgpool|sub2api'
docker compose exec postgres psql -U postgres -d cgpool -c '\dt' | head -20
docker compose exec postgres psql -U postgres -d cgpool -c "select count(*) from goose_db_version"
```

断言：两个库 `cgpool` 与 `sub2api` 都存在；cgpool 里出现 `messages` `conversations` `documents` `agent_runs` 等表；
`goose_db_version` 行数 = migrations 文件数。（`sub2api` 库在跑完步骤 9 向导后才有 105 张表，此时为空属正常。）

### V3 — 注册与登录（端到端）

浏览器打开 `https://<域名>/`：

1. 注册一个账号 → 自动进入工作区。
2. 断言：`docker compose exec postgres psql -U postgres -d cgpool -Atc "select count(*) from users"` 从 0 变 1；
   `select count(*) from companies where owner_user_id is not null` ≥ 1；
   `select count(*) from participants where kind='human'` ≥ 1。
3. 刷新页面 → 仍在登录态（session 持久）。
4. 断言 WS 通：发一条消息，另一个浏览器窗口同会话即时可见（走 nginx `/ws` 升级）。若不通，查 `docker compose logs nginx | grep "101"`。

### V4 — agent pod 真正起来并回话（本任务的核心观测点）

1. 在 UI 创建/唤醒一个 agent（或对 all-hands 发一条会触发 agent 的消息）。
2. 断言 pod 真的被创建：

```bash
sudo k3s kubectl get pods -n default -l app=cgpool-agent
```

期望出现 `agent-<id>` 且 `Running`；若 `Pending`，`kubectl describe pod` 看是 PVC 还是 fuse 设备问题。

3. 断言 pod 连上了服务器（不是只看 Running）：

```bash
sudo k3s kubectl logs -n default agent-<id> | head -40
```

期望出现 wake-stream 已连接、没有 `ECONNREFUSED host.docker.internal`、没有 pg 连接报错。

4. 断言这一轮真的跑完：

```bash
docker compose exec postgres psql -U postgres -d cgpool -c \
 "select agent_id, model, status, left(coalesce(error,''),80) from agent_runs order by started_at desc limit 5"
```

期望 `status='completed'`（或 `skipped`），**不应出现 `failed`**。这一条是本部署是否真的可用的判据。

5. 断言没有模型名错配（本仓库历史故障形态）：

```sql
select left(regexp_replace(coalesce(error,''), E'\n.*','','g'),100) err, count(*)
from agent_runs where status='failed' group by 1 order by 2 desc;
```

理想为空；若有 `Model "..." is not supported`，说明 `OPENAI_MODEL` 与 `OPENAI_BASE_URL` 的端点不匹配（须一起改，见步骤 5 的 env 说明）。

6. 断言 sub2api 真的在链路上（而不是被静默回落）：

```bash
# 配置面：Go 认为网关已配置
docker compose exec server sh -c 'echo "$SUB2API_INTERNAL_URL / ${SUB2API_ADMIN_KEY:0:8}..."'
# 管理面可达
curl -s -H "x-api-key: $(grep '^SUB2API_ADMIN_KEY=' .env | cut -d= -f2)" \
     http://127.0.0.1:8300/api/v1/admin/groups | head -c 200
# 记账面：网关侧有这次调用的记录
docker compose exec postgres psql -U postgres -d sub2api -c \
  "select model, total_cost, created_at from usage_logs order by created_at desc limit 5"
```

断言：`admin/groups` 返回 JSON（含 `free/pro/max` 三个分组）；`usage_logs` 在 agent 跑过之后出现新行。
若 `usage_logs` 一直为空，说明 `SUB2API_ADMIN_KEY` 没配或 mint 端点缺失走了 legacy fallback（见步骤 9 的已知限制），此时 `llm_calls` 里仍会有记录但 `source` 不是 per-user 网关。

7. 断言 pod 真的看得到技能（步骤 10 的三层来源）：

```bash
# ① 镜像内置：/opt/skills 期望 82（67+17−2 重叠），/opt/skills-go 期望 17
sudo k3s kubectl exec -n default agent-<id> -- sh -c 'ls /opt/skills | wc -l; ls /opt/skills-go | wc -l'

# ② 每 agent 的 DB 技能：与预期对上（luzhiyuan=18、agent-62f6=11）
docker compose exec postgres psql -U postgres -d cgpool -Atc \
  "select agent_id, count(*) from agent_workspace where path like 'skills/%/SKILL.md' group by 1 order by 1"

# ③ 让 agent 自己念出它能用的技能名（走 runtime，实证而不是只看文件）
curl -s -H "Authorization: Bearer <agent runtime token>" \
     http://localhost/runtime/system-prompt | grep -A 30 -i 'skill'
```

断言：`/opt/skills` 非 0（若为 0，说明步骤 10 的 git 缺口没补）；被点名 agent 的 DB 技能数与步骤 10 表格一致；`system-prompt` 输出里出现该 agent 的技能索引条目。

### V5 — 持久化与重启存活

```bash
docker compose restart server nginx
curl -s localhost/api/health          # 仍 {"ok":true}
```

断言：重启后仍能登录（session 在 PG 里），历史消息仍在（数据在 PG 卷里），上传的图片仍可访问（`/uploads/<key>`，卷 `uploads` 已挂）。

### V6 — 反向代理的关键路径（易漏）

```bash
# SSE 不被缓冲（应立刻返回响应头，而不是攒到最后）
curl -sN -H "Authorization: Bearer <agent runtime token>" \
     http://localhost/runtime/wake-stream --max-time 3 | head -c 200
# WS 升级
curl -s -o /dev/null -w '%{http_code}\n' -H 'Connection: Upgrade' -H 'Upgrade: websocket' \
     -H 'Sec-WebSocket-Version: 13' -H 'Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==' \
     "http://localhost/ws?t=x"
```

断言：第一条不要挂在 3s 超时无输出（有输出即已升级为流）；第二条返回 `101` 而非 `400`/`502`。

---

## Assumptions & contingencies

1. **Go 作为线上后端**（用户已选）。若发现 Go 侧功能缺档（如某些 API 未移植），回退是让 Node 后端同时跑在 compose 里占用 `/api`——但会与前端相对 URL 同源假设冲突，需要 nginx 分流，代价大。先按 Go 走。
2. **`CGPOOL_AGENT_NAMESPACE` 默认 `default`（privileged pod）**，用户未指明时采用。若要更严的隔离，改 `cgpool-agents` 并装 generic-device-plugin（步骤 6 备选），不改其它步骤。
3. **`host.docker.internal` 靠 CoreDNS hosts 注入**。若该集群不便改 CoreDNS，替代方案是把 `CGPOOL_AGENT_RUNTIME_SERVER_URL` 设成 k3s 能解析的宿主机 IP（`http://<host-ip>:8787/runtime`），**但 `REDIS_URL` 是 orchestrator 里写死的 `host.docker.internal:6380`，无法用 env 覆盖**——所以 CoreDNS hosts 记录这条是本方案的硬前提；若做不到，需改 `orchestrator.go:107` 让 Redis URL 可配置（超出本方案范围，属于要改代码的降级路径）。
4. **TLS 由外层终止**，本方案 nginx 只监听 80。若服务器直接对公网提供 HTTPS，需在步骤 3 的 nginx 里加 443 + 证书挂载，并在步骤 4 的 nginx 服务里挂证书卷；其余步骤不变。
5. **`OPENAI_BASE_URL` 必须与 `OPENAI_MODEL` 匹配**。本仓库历史上有两轮全量 agent 失败（531 次 `passed gpt-5.5` + 294 次 `deepseek-v4-flash not supported`）都源于二者错配。填 `.env` 前先用 `curl -X POST $OPENAI_BASE_URL/chat/completions -d '{"model":"'$OPENAI_MODEL'",...}'` 验证该端点接受该模型名。
6. **agent pod 镜像需与 Go control-plane 版本一致**。`agent-computer.cjs` 里是 Node 侧的 CLI 协议实现，与 Go 的 `/runtime/cli` 契约需匹配。若 agent 回话报协议错，重建 agent 镜像（步骤 7）并与 `server` 同批更新。
7. **sub2api 用官方镜像，mint 端点缺失是已知限制**（`docs/GO_NODE_PARITY_REPORT_2026-08-27.md:647`）。不阻塞登录/配额/agent，只是新用户不自动签发 per-user key。若必须完整 per-user 记账，替换 `sub2api` 服务的 `image:` 为含该端点的 fork，其余步骤不变；`SUB2API_*` 不动。
8. **分组 ID 以实际为准**。步骤 9 假设向导产出 `free=2/pro=3/max=4`。若实际不同，改 `.env` 的 `SUB2API_TIER_*_GROUP_ID`（`tierToGroupId` 只读 env，不认名字），再 `docker compose up -d server`。
9. **`SUB2API_POD_OPENAI_BASE` 用宿主机端口**（`http://host.docker.internal:8300/v1`），因为该值会被写进 pod manifest，pod 走宿主机到达 sub2api；容器内的 `SUB2API_INTERNAL_URL` 才用服务名 `http://sub2api:8080`。两者不能混。
10. **技能的第 ① 层要求先补一次 git 提交**。`server-go/docker/skills-cache/dafang-patent-skill/` 未跟踪（实测 `??`）。若执行者无法提交（只读远端），镜像里少这一个技能，V4 的 `/opt/skills` 计数为 81 而非 82 —— 可接受降级，其余技能不受影响。
11. **技能的第 ② 层（每 agent）不从零复现 `fangjie` 的 95 个**。其中 `delivery-advisor`/`legal-review`/`overseas-channel`/`voice-of-customer`/`talent-scout` 等既不在两棵 `skills-cache`、也不在开发机 `~/.claude/skills`（实测均 missing），是 agent 运行期经 `cgpool skills create` 自建、只存在于 DB 的。若必须保留它们，只能从现有数据库导出（`pg_dump` 该表或逐条 `SELECT path, body`）再导入新库——本方案不含此步；新部署里这些技能由 agent 重新自建。
12. **`insurance_finance_skills/` 不进镜像**（实测无引用）。要让它进 pod 需改 `agent-computer.Dockerfile` 加一行 COPY，属超出本方案的改动。
