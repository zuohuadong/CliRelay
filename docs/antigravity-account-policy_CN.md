# Antigravity 账号策略与封号处置（运维手册）

本文覆盖 Antigravity 通道的账号治理：线路身份怎么对齐、为什么不再做某些"伪装"、
一号一租户与并发/限额落在哪个开关上、以及 Google 判定 `TOS_VIOLATION` 之后怎么处置。

适用对象：运营 Antigravity 通道的管理员。代码位置以本仓库路径为准。

## 1. 线路身份：现在已经对齐的部分

| 项 | 现状 | 代码 |
|---|---|---|
| OAuth 客户端 | Antigravity 官方 client + 官方 scopes（含 `aicode`、`cclog`、`experimentsandconfigs`） | `internal/auth/antigravity/constants.go`、`internal/config/oauth_clients.go` |
| User-Agent | `antigravity/hub/<release> (aidev_client; os_type=darwin; arch=arm64; cl=<changelist>)`，release 每 6 小时从 Hub 官方 auto-updater manifest 刷新，`cl=` 按 release 固定映射 | `internal/antigravityversion/` |
| 上游主机 | 先 daily（`daily-cloudcode-pa`），sandbox 作为定位门 fallback | `internal/runtime/executor/antigravity_request.go` |
| 会话 | `request.sessionId` 由凭证作用域推导、按有符号 int64 十进制表示；`requestId` 为 `agent-<uuid>` | `antigravity_payload.go` |
| 报文形状 | camelCase/snake_case 去重、thought-only 尾轮裁剪、`maxOutputTokens` 按 registry 上限裁剪、Claude thinking budget 低于 1024 直接移除 | `antigravity_canonical.go`、`antigravity_output_tokens.go` |

未固定 `cl=` 的新 release 不会被"借"一个旧 changelist：广告身份会退回最高已固定
的那一对（版本号与 changelist 必须成对，落后一个版本是一致，拼错一对不是），
日志里会写明 `hub manifest moved X -> Y, advertising Z until Y is pinned`。

UA 由代码自动跟踪，**不需要也不应该**在 `identity-fingerprint.antigravity.user-agent`
里写死一个版本号：写死会覆盖跟踪值，Hub 升版后就会退回"被上游按旧客户端对待"
（模型变少、额度视图变粗）。

## 2. 明确**不**做的两件事

### 2.1 不给 Google 侧套 uTLS 指纹

仓库有 `internal/tlsfingerprint`（uTLS，Chrome/Firefox/... profile），但目前只挂在
Codex 通道（`internal/runtime/executor/tls_fingerprint_transport.go` 只匹配
`provider == "codex"`）。

Antigravity 没有接，原因不是遗漏：

- 参考实现里，upstream CLIProxyAPI v8 的 uTLS 也只按 host 覆盖 Anthropic 域和
  `chatgpt.com`，`cloudcode-pa.googleapis.com` 走标准 transport；
  sub2api 的 uTLS 只接在 Claude/Codex/Responses/count_tokens 路径，
  antigravity 网关走普通 `Do`。
- 两家都没有"Google 侧按 JA3/JA4 拦人"的证据；在拿到真机 Hub 的 ClientHello 基线前，
  改成任何 profile 都是猜。
- uTLS 的 round tripper 每个请求新建连接（`helps/utls_client.go` 的注释也这么写），
  对流式请求是实打实的握手开销。

要重开这个议题，前置条件是：抓一份真机 Hub 的 ClientHello（JA3/JA4 + ALPN + 扩展顺序），
再按它做 profile，而不是套浏览器 profile。

### 2.2 不盲加 `X-Goog-Api-Client` / `Client-Metadata`

- upstream CLIProxyAPI v8 的 antigravity 生成请求只设 `Content-Type`、
  `Authorization`、`User-Agent` 三个头。
- sub2api 同样"只设这 3 个"（`internal/pkg/antigravity/client.go` 注释写明
  与 Antigravity-Manager 保持一致），`X-Goog-Api-Client: gl-node/22.21.1`
  只出现在控制面（`fetchAvailableModels` 等）。

生成路径加一个真机未必会发的头，反而是新的不一致信号。要加同样需要抓包基准。

## 3. 零宽混淆：默认关闭

`antigravity.sensitive-words` 之前默认内置三条（`Claude Agent SDK`、`Hermes Agent`、
`Nous Research`），会在系统提示里插入 U+200B。现默认空列表
（`DefaultAntigravitySensitiveWords()` 返回 nil）：

- 收益是一次关键词触发的 429；
- 代价是**一旦被抽样检查，插入零宽字符本身就是规避证据**。

需要旧行为就在配置里显式列出：

```yaml
antigravity:
  sensitive-words:
    - "Claude Agent SDK"
```

## 4. TOS 封禁：暂停而不是永久禁用

Google 对违规账号回 `403 PERMISSION_DENIED` + `reason=TOS_VIOLATION`，消息形如
"This service has been disabled in this account for violation of Terms of Service"，
`details[].metadata.appeal_url` 带申诉链接。

处置逻辑（`sdk/cliproxy/auth/antigravity_terminal.go`）：

- 识别到该签名后把**凭证**置为不可用，`NextRetryAfter = now + tos-pause-window`，
  并在 `Metadata` 里写 `tos_violation=true`、`tos_pause_until`、`appeal_url`；
- **不再**写 `disabled=true`：账号本身没坏，token 还能刷新，上游只是拒绝服务；
  硬禁用会让"申诉成功"也必须人工改文件才能恢复；
- 窗口过后凭证自动重新参与调度，若仍被封会再次被暂停（每窗口一次探测，不是每请求一次）；
- 窗口由 `antigravity.tos-pause-window` 控制：空值 = 30m，`off` = 不做暂停，
  退回普通 403 冷却（模型级）。

日志会各打一条：

```
antigravity executor: credential suspended for TOS_VIOLATION; submit appeal: https://forms.gle/...
antigravity auth <id> suspended for TOS_VIOLATION, paused 30m0s; appeal: https://forms.gle/...
```

### 4.1 处置 runbook

1. **发现**：面板凭证列表状态不是 active，或日志里出现上面两条之一；
   数据库侧可查 `request_logs` 中该账号的 403：
   ```sql
   select timestamp, model, failed from request_logs
   where channel_name = '<account-email>' and timestamp > now() - interval '2 hours'
   order by timestamp desc limit 20;
   ```
2. **取证**：从凭证文件的 `appeal_url` 或 `tos_pause_until` 字段（或日志）拿到申诉链接；
   记录 `tos_pause_until` 与账号邮箱。
3. **申诉**：用账号所有者身份提交申诉（`forms.gle/hGzM9MEUv2azZsrb9` 一类链接），
   说明用途；不要用他人的身份信息代填。
4. **等待**：窗口内不要反复启停容器去"重试"，那只会把探测次数变成滥用证据；
   窗口到期后系统自动探测一次。
5. **恢复确认**：日志出现该账号的模型注册行，且真实请求返回 200：
   ```sh
   docker logs --since 10m cli-proxy-api | grep '<account-email>'
   ```
   凭证 `disabled` 仍为 `false` 即为正常（暂停不改这个字段）。
6. **替换**：申诉失败就把该凭证从池里删除并补充新账号；一个账号被封不应影响
   其它租户——见下一节。

## 5. 一号一租户

租户隔离是结构性保证，不是约定：

- 每个凭证属于一个租户（`Auth.TenantID`），选择器按请求元数据里的 tenant 过滤
  （`newSelectionScope` → `tenantIDFromMetadata`）；
- 跨租户只能通过**显式授权**共享（`sdk/cliproxy/auth/shared_grants.go`），
  共享凭证始终跑在属主的 executor 上（同一出口 IP、同一指纹），避免"一个账号两个出口"；
- 管理操作（下载/编辑/删除）永远只对属主可见（`ListForTenant`）。

运营要求：**Antigravity 消费级账号不要授权给其它租户**。共享一个 Google 消费账号
= 把"个人订阅"变成"多人共用"，这正是 `TOS_VIOLATION` 的判定依据；技术上能做，
不代表可以做。

## 6. 并发与限额：现有开关

| 目标 | 开关 | 说明 |
|---|---|---|
| 单账号同时在飞请求 | 凭证 `concurrency`（`Auth.ConcurrencyLimit()`，`account_concurrency.go`） | 0 = 不限；集群模式按 `account_concurrency_cluster.go` 跨进程计数 |
| 单 API key 每日/总量 | `api_keys.daily_limit` / `total_quota` | 见 `internal/quota`；面板可改 |
| 单 key 花费 | `api_keys.spending_limit` / `daily_spending_limit` | 同上 |
| 单 key 速率 | `api_keys.rpm_limit` / `tpm_limit` | 同上 |
| 通道/模型分流 | Channel Groups（`routing.channel-groups`） | 把 Antigravity 限制在特定组，避免与主力通道混跑 |

建议基线（消费级账号、人手规模）：单账号 `concurrency` 不超过 2–4，
每账号服务一个租户，日请求量按该账号的真人使用量级设定上限；
批量/后台任务走 Vertex/AI Studio 等付费通道，不要压在 Antigravity 上。

### 6.1 已知缺口

**凭证级日请求上限**目前没有：`api_keys` 的限额是"按 key"，不是"按上游账号"。
要做的话需要在选择器里读 `ai_account_subject_usage_buckets` 的当日计数并设阈值，
再在面板暴露配置项。当前替代手段：单账号 concurrency + 分散到多个租户+多账号。

## 7. 变更记录

| 日期 | 变更 |
|---|---|
| 2026-12-01 | UA 改为跟踪 Hub release + `cl=` changelist；零宽混淆改默认关闭；TOS 由硬禁用改为 `tos-pause-window` 暂停（上游同款语义）；本文建立 |

## 8. 参考

- upstream CLIProxyAPI v8：`internal/misc/antigravity_version.go`（UA/`cl=` 跟踪）、
  `internal/runtime/executor/antigravity_executor_credits.go`（`tos-pause` 实现位置）、
  `internal/runtime/executor/helps/utls_client.go`（host 级 uTLS 覆盖范围）
- sub2api：`backend/internal/pkg/antigravity/client.go`（三个头的注释）、
  `backend/internal/pkg/tlsfingerprint/`（uTLS dialer 的接入面）