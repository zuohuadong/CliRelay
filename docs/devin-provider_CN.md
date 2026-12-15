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

# 2. 面板：GET /v0/management/devin-auth-url → 返回要打开的 URL（flow=redirect，
#    回环转发器接住回调；远端部署时把失败的浏览器地址整条粘回面板）

# 3. 面板：POST /v0/management/devin-oauth-import
#    {"session_token": "devin-session-token$..."}
```

PKCE verifier 只存在服务端（登录流程持有，回调时使用一次），不随 URL 外泄。

**redirect_uri 只有一个合法形状**：app.devin.ai 只接受
`http://127.0.0.1:<端口>/callback`——`localhost` 不行、别的路径不行、不带
`redirect_uri` 也不行（页面会直接说 "This sign-in link is incomplete"）。
所以面板这条链路和其他 provider 一样起一个**回环转发器**：在本机随便挑一个空闲端口
监听 `/callback`，把收到的请求 302 到公开路由
`/v0/management/public/devin/oauth-callback`，再由它把 code 交给发起登录的那份会话。

远端部署时，运维者的浏览器打不开服务器上的 `127.0.0.1:<端口>`——这没关系，失败的
地址栏里就带着 `code` 和 `state`，面板的"粘贴回调地址"框接受整条 URL，效果与转发器
收到回调完全一样。CLI 的 `-devin-login` 走的是 Devin 自己的 headless 形态
（URL 里带 `cli_pkce_marker=1`、页面直接显示授权码），两种形态最终都由同一份
PKCE verifier 换码。

公开路由不代表可被冒用：code 必须配上发起登录时才生成、从未离开服务端的 verifier
才能换取 token，state 也必须是本机仍挂着的会话。

## 2.1 模型开启 / 关闭

面板「模型」页里每个模型的启用开关对 devin 生效：注册时会把租户模型库里
`enabled=false` 的行剔除（`dropModelConfigDisabledModels`），新增的行照旧合并进来。
所以「只留能用的模型」是面板上的操作，不用改配置文件。

剔除按**模型 ID**匹配，不按 `owned_by`：请求路径本来就把关闭的 ID 对所有通道拒绝
（`modelconfigsettings.IsDisabled`），所以行的归属是 OpenRouter 同步写入的
`anthropic` / `openai` / `opencode` 也一样生效。此前按 owner 匹配时，devin 目录里
转售的 Claude / GPT / Gemini 模型行归属在上游厂商名下，开关关掉后模型仍在注册表里、
面板里看起来一直没关掉。

这一点在本项目里尤其重要：Devin 的目录是固定表，而**能用哪些模型取决于账号套餐**。
实测 Free 账号下 60 个 id 里只有 `swe-2-flash` 能出字，其余返回
`not_found / This model is no longer available for your account`（HTTP 200，错误放在
Connect 的 EndStream 帧里）。这种帧以前会被当成"没有内容"，表现为 200 + 空回复；
现在会转成真实错误（`not_found` → 404），不会再假装成功。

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