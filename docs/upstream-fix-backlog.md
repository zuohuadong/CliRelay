# Upstream fix backlog (v7/v8 → this line)

This file records what we decided to take from the upstream `router-for-me/CLIProxyAPI`
(v8) line, why, and what we deliberately left alone. It exists so the next person
does not have to re-derive it from 348 fix commits.

## Method

```sh
git fetch upstream main
git log --oneline --no-merges upstream/main --since="4 weeks ago" -i --grep="fix" | wc -l      # 348
git log --oneline --no-merges upstream/main --since="4 weeks ago" -i --grep="fix" \
  | grep -iE "xai|grok|codex|reasoning|encrypted|ciphertext|signature|retry|overload|capacity|stream|incomplete|terminal|compact|thinking"
```

Each candidate is judged on two things only:

1. **Does it explain a failure we can see in production?** (see the taxonomy below)
2. **Can it be taken as a self-contained change?** A fix that depends on v8's
   `ojson` document model, `homekv`, or the `signature` package is a rewrite here,
   not a port, and is listed as such.

Porting the whole v8 line is not on the table: `fork/main..upstream/main` is
5352 files, +953k/−650k lines, and v8 reintroduces Redis (`go-redis`,
`internal/redisqueue`, `internal/home`) which this line deliberately removed.

## Production failure taxonomy (24h snapshot, 2026-11-24)

| model | requests | failed attempts | note |
| --- | --- | --- | --- |
| gpt-6.2-sol | 11856 | 2368 (20.0%) | ChatGPT fleet overload (`server_is_overloaded`) |
| gpt-6.1-sol | 2052 | 395 (19.2%) | same |
| gpt-6.1-terra | 611 | 207 (33.9%) | same |
| grok-4.7 | 63 | 32 (50.8%) | reasoning replay (`content: null`) |

`failed` counts attempts, not client-visible failures: a retried-then-successful
turn leaves a failed attempt row behind. It is still the right ranking signal.

## Already fixed here

| Commit | What | Evidence |
| --- | --- | --- |
| `1881f47c0` | Codex `response.done` accepted as terminal | upstream had it (`4203cfa1e`) |
| `323909ea8` | failed streams end with `response.failed` | client no longer reports "stream closed before response.completed" |
| `4f82a88f8` | Grok replayed reasoning keeps `content: null` out of the item | the exact failing body now returns 200, 3/3 |
| `d41b6c9ea` | overload → 503 + the event's own retry-after, bounded credential park, `Retry-After` to the client | `server_is_overloaded` events carry `headers.retry-after` (~370s) |
| `cd5b3c751` | `compaction*` items are replayed byte for byte | — |
| `73e19f15b` | `clirelay-replay` reproduces a recorded request | turns a flaky report into a settled reproduction |

## Backlog, in the order worth doing

| Upstream | What it fixes | This line | Outcome |
| --- | --- | --- | --- |
| `ae3d80f70` | antigravity: honour retry hints on capacity errors | 503 capacity answers now carry the wait | **Done** `16c11f94f` |
| `84b838e1c` | honor HTTP `Retry-After` fallback on 429/503 | `parseRetryDelayWithHeaders`, body first then header | **Done** `16c11f94f` |
| `c71aa824e` | Claude: keep adjacent same-response thinking blocks | ids give the origin, trailing run collapses otherwise | **Done** `698a58311` |
| `d2b7dbbdb` | codex: default missing Claude tool input arguments | omitted `input` becomes `{}` | **Done** `18c73ed32` |
| `85225381d` | antigravity: isolate signature cache by credential | **Blocked**: scoping needs the credential on both sides, but request translators here are `func(model, body, stream)` with no context. Needs a translator-registry change first. |
| `892fc4864` | harden SSE JSON reassembly + mid-stream error bookkeeping | **N/A**: patches v8's `helps/sse_json_assembler.go` and `antigravity_executor_stream.go`; this line has no such modules. Revisit only with evidence of truncated frames. |
| `aeed97157` | gemini: suppress pending filter frames on stream errors | **N/A**: v8 buffers policy text in `gemini_executor.go`; this line has no pending-frame buffer. |
| `f5ef0c0f8` | auth: preserve stream bootstrap attempt identity | **N/A**: `conductor_stream.go` and `streamBootstrapError` do not exist here. |
| `538f96110` | auth: cancel abandoned stream attempts before draining | **N/A**: same v8-only file; this line settles attempts through `wrapStreamResult`. |
| `679166b87` | xai: evict idle websocket ID states | **N/A**: xAI chat here is HTTP only. |

## Deliberately not ported

- **`internal/signature` (23 files).** It is the v8 answer to foreign reasoning
  ciphertext, but it is a cross-cutting subsystem with its own provider taxonomy.
  This line already has the equivalents where they matter: `gAAAA` filtering for
  the Codex backend (`codex_reasoning_ciphertext.go`), a Claude envelope check
  (`claude_openai-responses_reasoning.go`), and, as of `4f82a88f8`, Grok's
  transport shape. Take individual validators only if a real refusal appears.
- **`xai reasoning replay cache` (`internal/cache`, `internal/home`).** It repairs
  stateless replay continuity; xAI traffic here is ~63 requests/day, so it does
  not pay for a KV-backed cache yet. Revisit if grok volume grows 100×.
- **Codex websocket dirty-disconnect replay (`29a9fb229`).** This line already
  retries a lost send/first event and falls back to a full request, then to HTTP
  (`codex_incremental_transport.go`). Six hours of production logs after
  `84be85d1b` contain **zero** "closed without a terminal event" warnings, so
  there is nothing to fix. Watch that counter; if it starts moving, port it.
- **Whole-line switch to v8.** Not a fix, a migration: Redis returns, and every
  business customisation (billing, cluster state, sticky affinity, date-tagged
  releases) is redone.

## Reproducing a failure

```sh
# on the server, with the image's tool
docker exec -i cli-proxy-api /CLIProxyAPI/clirelay-replay \
  -dsn "$CLIRELAY_POSTGRES_DSN" -log-id 3419814 -api-key "$KEY" -repeat 3

# locally, from a body dumped out of the database
go run ./cmd/clirelay-replay -in body.json -base https://cliapi.example -api-key "$KEY"
```

It prints every event, the upstream error text, whether the stream ended on a
terminal event, and the stored upstream log for comparison. Exit status is
non-zero when an attempt ended without a terminal event, so it can gate a fix.
## "Selected model is at capacity. Please try a different model."

That sentence is not the upstream's message — it is Codex's own wording for one
error code. Codex classifies a Responses failure against a closed set of codes
and treats `server_is_overloaded` and `slow_down` as **fatal**: it prints that
line and ends the session instead of backing off. Codes outside the set, such as
`server_error`, go through the client's built-in retry with delay.

ChatGPT reports its own overload as `response.failed` with
`response.error.code = server_is_overloaded`, and the relay used to forward that
verbatim, so every capacity refusal killed the turn even after the retries were
spent. `rate_limit_exceeded` is different: the client parses it for its own
delay, so it must not be rewritten.

Fix (`16833ef0f`): keep the message, rewrite the code to `server_error` whenever a
capacity refusal has to reach the client — streamed events, the terminal failure
the handler synthesizes, non-streaming error bodies, and the websocket transport.
Both references agree: sub2api documents the same rule for its gateway
(`sanitizeOpenAICapacityShedErrorCodeForClient`), and the v8 line classifies the
same two codes as its capacity-shed signal.

## Fleet overload has to be retried, not reported (2026-12-01)

`server_is_overloaded` reaches the relay in two shapes and only one of them was
retried. The 429 "selected model is at capacity" shape was already classified as
retryable; ChatGPT's fleet-wide refusal arrives as **503/502** with

```json
{"error":{"message":"Our servers are currently overloaded. Please try again later.",
          "type":"service_unavailable_error","code":"server_is_overloaded"}}
```

`isCodexCapacityStatusErr` matched only 429 and only the capacity wording, so
this shape failed the attempt immediately — measured on this deployment at 3 of
10 probes, and behind most of the 20% `failed` rows for `gpt-6.2-sol` /
`gpt-6.1-sol` / `gpt-6.1-terra` in the 24h taxonomy above.

Three places now agree on the same set:

- `internal/runtime/executor/codex_capacity.go` — `codexRetryableStatuses`
  (429/502/503) plus `isCodexTransientOverloadError`, so the same-account retry
  and the bootstrap buffering treat overload exactly like capacity.
- `sdk/api/handlers/handlers_stream.go` — `modelCapacityStreamErr` accepts the
  same statuses and wordings, so the model-capacity marker is set for overload
  too and the next turn starts with a member that can serve.
- `sdk/cliproxy/retryhint/classify.go` — `overloaded`,
  `server_is_overloaded`, `service_unavailable_error` join the throttling
  phrases. Without them the message fell through to "exhausted allowance", and
  the scheduler suspends the model on the account for a backoff that outlives
  the spike.

`retry-after` from the body or the header still wins when the refusal carries
one (`parseRetryDelayWithHeaders`); the classification only decides *whether* the
attempt is retried.

Classification alone was not enough for a streamed turn. The upstream announces
the output item before it writes anything into it —

    response.created -> response.output_item.added -> error

— and the bootstrap buffering that makes a rejection retryable treated the
announcement as real output, releasing the handshake and committing the attempt.
Release now requires content: a text, reasoning or tool-argument delta with a
non-empty value, a finished item, or a terminal success. Measured on this
deployment, same ten-minute window, `gpt-6.2-sol`:

| probes | before | after |
| --- | --- | --- |
| streamed, 20 | 9 of 15 succeeded (the six failures returned the error frame mid-stream) | 20 of 20 |
| non-stream, 20 | 7 of 10 | 19 of 20 |

Non-streamed turns still surface the last refusal once the retries are spent;
those retries are the scheduler's, so `request-retry` / `max-retry-interval`
decide how many. `server_error` is the code the client gets in that case, which
Codex retries on its own.

## Codex client identity: 0.172.0, and Version must pair with User-Agent

Upstream ChatGPT rejects a request whose `Version` header and `User-Agent` do not
name the same client, and sub2api pairs them explicitly (`PairCodexClientIdentity`).
Two defects here:

1. The compiled floor was `0.159.1` and the default UA still said `0.149.1`, so a
   fresh install presented a 15-release-old client until the first manifest
   refresh. `emergencyFloor` is now `0.172.0` — the current stable CLI — and
   `DefaultCodexFingerprintUserAgent` says the same.
2. `raiseCodexPresentedClientVersion` returned early when the UA was already new
   enough and left `Version` unset, which is its own rejection. It now always
   sets `Version` to whatever the presented UA says, raises both when the model's
   `minimal_client_version` is higher, and keeps a pre-release suffix (`-alpha.N`)
   intact while replacing the base version.

The release lookup also has a fallback chain now
(`codexclientver.releaseSources`): GitHub latest → npm registry latest → jsDelivr.
A blocked or rate-limited GitHub used to pin the advertised version at the
compiled floor for as long as it stayed blocked.

## "Reconnecting 5/5" and a burst of hard 500s (2026-12-02)

A Codex client looped `Reconnecting 5/5` under "We're currently experiencing high
demand", while the relay's access log showed bursts of `500` on `POST
/v1/responses` from two client IPs, successes interleaved (09:55–10:14, 10:04–10:14).

Two error classes reached the client as 500 because nothing classified them:

1. **Selection failed.** Every credential serving the model was cooling down,
   disabled or at its concurrency limit, so the selector answered
   `auth_not_found: no auth available` — in milliseconds, because nothing was
   ever sent upstream. That is a busy pool, not a defect, and 500 made Codex
   treat the attempt as fatal. It is now **503**, which the client retries.
2. **The upstream connection broke mid-turn** — HTTP/2 `RST_STREAM`
   (`stream error: stream ID 601; INTERNAL_ERROR; received from peer`), a
   truncated body, a reset. That is a gateway fault: now **502**.

Both are logged at warn with the error text, and the selector now names the model
in its own warning, because the access log carries neither.

`unknown provider for model X` was also a 502 with `internal_server_error`; it is
now **404 `model_not_found`**, which is what every OpenAI-shaped client
understands as "this deployment does not serve that model".

Measured after the change: 30 selection failures in 25 minutes, all answered 503
and all logged with the model, while 85 requests in the same window succeeded.
The underlying cause of the empty pool is capacity, so the relay still answers
that model unavailable — but retryably, and the operator can now see which model
and why.

The knob that decides whether the relay waits for a parked credential instead of
answering at once is `request-retry` / `max-retry-interval` (runtime settings,
stored in the database, not in config.yaml). This deployment runs `6` / `5s`:
a pool parked for longer than five seconds answers immediately.

### A lone credential is not parked

Follow-up to the 503 fix: with one credential serving the Codex models, every
overload refusal parked that credential and the pool was then empty, so the
relay answered "no credential available" for a model whose account would have
answered a second later — the client's `Reconnecting 5/5`.

A cooldown exists to route the next attempt somewhere else. When nothing else
serves the model there is nowhere to route, and the park is a self-inflicted
outage. `applyModelFailureLocked` now asks `soleCandidateForModel` first: a lone
credential backs off for one second (`soleCandidateTransientCooldown`) instead of
the overload tier, so the retry that follows actually reaches it.

`max-retry-interval` was raised from 5s to 20s (runtime setting, database-owned)
so the relay also waits out a throttle shorter than that instead of answering at
once. `request-retry` stays 6.

`max-retry-interval` is 60s now, which covers the one-minute capacity tier — but
it bounds each wait, not the chain of them: six retries of a minute each would
hold one turn for six minutes. `maxRequestWaitTotal` (150s) caps what a request
spends waiting across all retries, so one 60s wait and a second shorter one fit,
a third does not, and the answer after that is the retryable 503.
