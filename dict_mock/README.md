# dict_mock — 本地历史辞典查询服务

把 `mdict` 工具与 `.mdx` 辞典文件包成一个独立 HTTP 服务，供 agent 技能（`history-trend-writer`
的 `scripts/dict.sh`）查询词条。Go 标准库实现（`net/http`），无第三方依赖。

与 `finance_mock` / `insurance_mock` / `crm_mock` 同构：**仓库根下的独立进程，宿主机监听，
pod 内通过 `host.docker.internal` 访问**。辞典文件由本服务读取，pod 不接触 `.mdx`。

> ⚠️ **与其它 mock 的差别**：本服务返回的是**真实**历史辞典内容（《历史辞典4合1》，
> 含中国历史大辞典 / 台湾历史辞典 / 欧洲历史大辞典 / 美国历史百科辞典），
> 不是虚构演示数据。故响应带 `mock: true` 只是沿用本仓库 mock 服务的包络约定，
> 内容本身**不可**当作虚构数据对待。
> 该辞典自带 `NOTE: This material is for academic and personal use only` ——
> 随仓库分发（尤其商业用途）前需单独评估授权。

## 启动

```bash
cd dict_mock
go run .                          # 默认 -addr :8896 -mdx ./dict/历史辞典4合1.mdx
go run . -addr :8897              # 端口被占时换端口
go run . -token secret123         # 开启 Bearer 鉴权（默认不鉴权）
go run . -bin ~/dictv/v/bin/mdict # 指定 mdict 可执行文件（默认自动解析）
```

- `-addr`：监听地址，默认 `:8896`
- `-mdx`：辞典文件，默认 `./dict/历史辞典4合1.mdx`
- `-bin`：`mdict` 可执行文件；**留空则自动解析** —— 先找 `PATH` 上的 `mdict`，
  再退回 `uvx --from mdict-utils mdict`（无需预装）
- `-token`：非空时要求 `Authorization: Bearer <token>`

### 辞典文件

`dict/历史辞典4合1.mdx`（20 565 455 字节）取自 HistoryAgentSkills 的 Git LFS 对象，
sha256 与 LFS pointer 的 `oid` 逐字相同：

```
3d9190fa430ad7893ce966a51482fe97170ca969e3e889c55393e3542355ff04
```

```bash
shasum -a 256 dict/历史辞典4合1.mdx   # 必须等于上面的 oid
```

重新获取（GitHub 上该文件是 133 字节的 pointer，需 LFS）：

```bash
git lfs install && git lfs pull --include="dict/历史辞典4合1.mdx"
```

## 接口

### GET /healthz

永远返回 200。`mdx_present=false` 时服务仍起得来，让调用方自行决定降级。

```bash
curl -s localhost:8896/healthz | jq '.data'
# {"mdict":".../uvx --from mdict-utils mdict","mdx":"./dict/历史辞典4合1.mdx","mdx_present":true,"ok":true}
```

### GET /entry?word=&lt;词条&gt;

```bash
curl -s "localhost:8896/entry?word=$(jq -rn --arg w '崔浩' '$w|@uri')" | jq '.data | {found, entries, head: .text[0:40]}'
# {"found":true,"entries":["崔浩"],"head":"崔浩\n381—450\n\n北魏清河东武城(今山东武城西北)人，字伯渊。"}
```

响应 `data` 字段：

| 字段 | 说明 |
|---|---|
| `word` | 查询词（原样回显） |
| `found` | `true`=收录，`false`=未收录 |
| `html` | `mdict` 原始 HTML 记录（**权威**，前缀匹配可能返回多条，不切分） |
| `text` | 去标签纯文本：正则剥标签、还原 5 个实体（`nbsp amp lt gt quot`）、压连续空行 |
| `entries` | HTML 里 `<div id="titleText">` 的标题列表 |

**四种状态必须区分，不可合并**（原 HistoryAgentSkills 的硬规矩）：

| 症状 | HTTP | 含义 |
|---|---|---|
| `data.found=true` | 200 | 收录 |
| `data.found=false`，`html=""` | **200** | 未收录（不是 404） |
| `{"error":"MDICT_UNAVAILABLE: …"}` | 500 | `mdict` 二进制/mdx 故障、超时（≠ 未收录） |
| `{"error":"word required"}` | 400 | 空词条 |

`mdict` 输出尾部的 `--- Elapsed time: … ---` footer 与 NUL 填充由服务剥掉，
不会漏进 `html`/`text`；每请求 15s 超时。

## 测试

```bash
cd dict_mock && go test ./...
```

用假 `mdict` 脚本覆盖 found / not_found / 500 / 缺二进制 / 400 / Bearer 鉴权 / 去标签
七组，**不依赖真实 `.mdx`**，CI 可跑。

## pod 侧接线

技能脚本 `history-trend-writer/scripts/dict.sh` 读 `DICT_MOCK_URL`（默认
`http://host.docker.internal:8896`），失败三态与 `insurance-finance-advisor/scripts/fetch.sh`
同一套：`MOCK_SERVICE_UNREACHABLE`（exit 2）/ `MOCK_HTTP_<code>`（exit 3）/ 200 原样输出。
