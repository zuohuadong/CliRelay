# Devin / Cognition 通道

本行从上游 CLIProxyAPI v8 移植了 Devin 通道，但**按协议重写**，不是整包搬运：
上游的 devin executor 长在 v8 的 `FormatInteractions` translator、`helps`、`signature`
和 `ojson` 文档模型上（46 个文件、约 9800 行非测试代码），直接拷贝等于把 v8 搬进来。

## 1. 两条完全不同的"Devin API"，先分清

| | OAuth 会话通道（本行支持） | REST 会话 API（本行不支持） |
|---|---|---|
| 凭证 | `-devin-login` 走 PKCE，得到 `devin-session-token$…` | `cog_…` 个人/服务账号 key |
| 端点 | `server.codeium.com`（Connect-RPC，聊天式） | `api.devin.ai/v3/organizations/{org}/sessions`（异步 agent 会话） |
| 形态 | 一次请求一次回答，可流式 | 建会话 → 轮询 messages → 分钟级、按 ACU 计费 |
| 能否当模型通道 | 可以（这就是本行实现的） | 不能（语义不同，需另写会话适配器） |

后台里 `Devin API Key`（`cog_`）**不能**用于本通道的登录。

## 2. 登录

三种方式，产物都是 `auths/devin-<user>.json`：

```bash
# 1. 命令行，浏览器或手工粘贴回调 URL / 授权码 / 现成 session token
CLIProxyAPI -devin-login [--no-browser]

# 2. 面板：GET /v0/management/devin-auth-url → 返回要打开的 URL（flow=code，
#    页面直接显示授权码，把码粘回面板即可；见下文"为什么不是重定向"）

# 3. 面板：POST /v0/management/devin-oauth-import
#    {"session_token": "devin-session-token$..."}
```

PKCE verifier 只存在服务端（登录流程持有，回调时使用一次），不随 URL 外泄。

**为什么不是重定向**：app.devin.ai 的 CLI 登录只把浏览器往回送到 `127.0.0.1`，
远端部署时运维者的浏览器根本到不了那台机器的回环地址；而且实际用下来，
带自定义 `redirect_uri` 的 URL 会被 Devin 拒掉（页面直接报错）。所以面板这条链路
走的是官方 CLI 的 headless 形态：URL 里不带 `redirect_uri`，只带 `cli_pkce_marker=1`，
页面把 code 显示出来，运维者粘回面板，面板 `POST /oauth-callback` 交给同一份待完成会话。
`/devin-auth-url` 因此返回 `flow: "code"`，面板据此显示粘贴框而不是"等待跳转"。

同机部署（浏览器和网关在同一台机器）仍可用重定向：回调地址是
`/v0/management/public/devin/oauth-callback`，挂在公开路由组下：浏览器从
app.devin.ai 跳回来时带的是 code 和 state，而不是管理密钥，若挂在需要鉴权的路由上，
浏览器只会拿到 401。公开不代表可被冒用——code 必须配上发起登录时才生成、且从未离开
服务端的 PKCE verifier 才能换取 token，state 也必须是本机仍挂着的会话。

两条入口最终都汇到同一个已登记的登录会话：面板 `POST /oauth-callback`（面板把粘贴框 /
回调 URL 里的 code 提出来）或浏览器直接命中上面的 GET。换码由发起登录的流程完成，面板再通过
`/get-auth-status` 轮询结果——与 codex/claude/antigravity 的节奏一致。

## 3. 请求路径

```
客户端协议 --(已有 translator)--> Gemini body
Gemini body --(devin_payload.go)--> DevinPrompt + tools
DevinPrompt --(devin_wire.go, protobuf)--> Connect 帧 --> server.codeium.com
上游帧 --(devin_executor.go)--> Gemini chunks --(已有 translator)--> 客户端
```

用 Gemini body 当中间层是关键取舍：省的是一次性重写四种客户端协议，代价是
Gemini 协议表达不了的东西（例如 reasoning signature 跨轮回放）本行不支持。

| 文件 | 作用 |
|---|---|
| `internal/runtime/executor/devin_wire.go` | Connect 帧、`GetChatMessage` protobuf 编解码、设备指纹、Sentry trace、会话轮次 |
| `internal/runtime/executor/devin_payload.go` | Gemini body → prompt/tool/图片；会话 id 由凭证+首轮用户消息推导 |
| `internal/runtime/executor/devin_models.go` | 模型 id → 上游 `chat_model_uid`（档位裁剪、私有别名、swe-1-x 特例） |
| `internal/runtime/executor/devin_executor.go` | 非流式/流式执行、用量上报、配额与错误映射 |
| `internal/auth/devin/` | PKCE、换码、`/v3/self`、`GetUserStatus` 配额探测、凭证记录 |
| `internal/registry/model_definitions_devin.go` | 60 个模型的静态目录 |

## 4. 配置

```yaml
devin:
  sensitive-words: []        # 零宽混淆，默认关闭（同 antigravity 的理由）
  base-url: ""               # 覆盖 reasoning 端点
  client-version: ""         # 覆盖 wire 里的客户端版本（默认跟随代码里的 CLI 构建号）
```

## 4.1 面板

面板（上游是 `kittors/codeProxy`，不在我们的维护范围）需要在 `ACCOUNT_PROVIDERS` 里有
Devin 条目才会出现"添加账号 → Devin"。改动只落在我们自己的 fork
`zuohuadong/codeProxy`（`main` = 上游 `d716d0f` + 两个面板提交，旧历史留在
`legacy/main-ba49553`），**不向上游提 PR**；同样的改动同时以补丁形式保存在本仓库
`patches/codeProxy-devin-add-account.patch`，即使 fork 不可用也能手工打回去：

- `OAuthProvider` 与 web-UI 支持列表加入 `devin`；
- `catalog.ts` 增加 browser 分组的 Devin 条目；
- `KNOWN_AUTH_FILE_PROVIDER_KEYS` 加入 `devin`，列表里显示 "Devin" 而非原始 type；
- en / zh-CN / ru 文案。

构建镜像时把前端指到 fork，而不是默认的上游仓库：

```bash
--build-arg FRONTEND_REPOSITORY=https://github.com/zuohuadong/codeProxy.git \
--build-arg FRONTEND_REF=main \
--build-arg FRONTEND_COMMIT=<fork main 的完整 SHA>
```

在面板改动合并前，仍然可以：CLI `-devin-login` 后由面板上传 `devin-*.json`，或调用
`POST /v0/management/devin-oauth-import`。

镜像构建时若 GitHub codeload 不可达（`git clone` 卡在
`OpenSSL SSL_read: unexpected eof`），可以先把面板源码检出到构建上下文的
`_panel_local/`，用改成 `COPY _panel_local/ /src/frontend/` 的临时 Dockerfile 构建；
产物与常规构建一致，`panel-meta.json` 仍如实记录 `ref` / `commit`。

## 5. 已知取舍（相对上游）

| 上游有 | 本行 | 原因 |
|---|---|---|
| `FormatInteractions` 中间格式 | 用 Gemini 作为中间层 | 避免搬运 15+ 个 interactions translator |
| reasoning signature 跨轮回放 | 不发送 | 依赖 v8 `internal/signature` |
| Devin 专用 `apply_patch` 工具与诊断流 | 不实现 | 上游 coupling 在 helps 包 |
| Sentinel trace 之外的指纹细节（client 版本表） | 单值 + 可配 | 上游从 shipping CLI 里反推，本行留了覆盖开关 |
| `fetch_devin_models` 自动刷新模型目录 | 静态表 | 模型变化按代码变更评审，避免静默漂移 |
| 配额重置时间驱动的冷却 | 只识别 daily/weekly 并记日志 | 本行 `QuotaState` 无 signals 字段 |

这些都可以按需补；补的方式应是把上游**行为**翻译成本行的 idiom，而不是引入 v8 的依赖。

## 6. 风控提示

Devin CLI 通道属于**订阅类**凭证，与 antigravity 同类：把个人/团队订阅转成多租户
API 违反对方条款，封号判定是账号级、跨部署累积的。参考
`docs/antigravity-account-policy_CN.md` 的处置流程（一号一租户、并发压到人类水平、
申诉留档）。`cog_` 那类 REST key 的滥用判定同理。