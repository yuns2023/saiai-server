# Per-site client brand

One Gateway binary serves several sites, and each site has its own settings
table. A few client-facing error texts name SAIAI or tell the user to re-run
the SAIAI client setup. A site that ships another client (ccyou.dev uses AITP,
re-initialized with `aitp init`) sets two admin-only settings to reword them:

| Setting | Meaning | Limit |
|---|---|---|
| `client_brand_name` | Replaces SAIAI in the texts below | 32 characters |
| `client_setup_command` | The command named where a text says to re-run the client setup | 64 characters |

Example values for ccyou.dev: brand `CCYou.dev`, command `aitp init`.

## Semantics

| `client_brand_name` | `client_setup_command` | Result |
|---|---|---|
| empty | empty | Every text is byte-identical to the original SAIAI constant (default) |
| set | empty | The brand replaces SAIAI; the setup step is worded neutrally |
| empty | set | The setup step names the command; the brand is dropped or replaced by a neutral word |
| set | set | Both |

- Empty means absent, empty or whitespace only. Leaving both empty is the only
  way to keep the SAIAI wording.
- Once either is set, none of the texts below names SAIAI. Each text keeps its
  language: English texts say ``run `aitp init` ``, Chinese texts say
  `重新运行 aitp init`.
- HTTP status, error `type`/`code` and every other response field stay the
  same. Only the message (or WebSocket close reason) changes.
- There is no fallback to `site_name`.

## Validation

The admin API validates a field only when the request contains it:

- Surrounding white space is trimmed. Length is counted in characters
  (Unicode code points) after trimming.
- The value must be valid UTF-8, and every character must be printable
  (Go `unicode.IsPrint`). Control characters, line breaks, tabs, zero-width
  characters and spaces other than the ASCII space are rejected.
- The value must not contain the restricted upstream identity that the
  client-safe scrubber removes, and must not contain `saiai` in any letter
  case.
- A rejected value returns 400 `INVALID_CLIENT_BRAND_NAME` or
  `INVALID_CLIENT_SETUP_COMMAND`, and nothing is saved.

A stored value that fails these rules can only come from a direct database
write. It is ignored on read (a warning is logged), so the site uses the
other field alone or the original texts. It does not make a PUT that omits the
field fail.

## Admin API and UI

- `GET /api/v1/admin/settings` returns `client_brand_name` and
  `client_setup_command`. They are not public settings.
- `PUT /api/v1/admin/settings` keeps the previous value of a field that is
  absent from the request or `null`, so admin pages and scripts that predate
  the fields do not wipe them. `""` clears a field. A change is listed in the
  settings audit log line (`AUDIT: settings updated … changed=[…]`).
- Classic admin console: 系统设置 → 通用设置 → 站点设置, the two inputs
  客户端品牌名 / 客户端初始化命令 below the site name and subtitle.

## Reading: cache and per-request snapshot

- `SettingService.ClientBrand` keeps a per-instance cache with a 60 s TTL.
  Refreshes are driven by requests: the first request after expiry starts one
  background refresh (5 s timeout) and still gets the old value, so requests
  do not wait on the settings store. Only requests that arrive before the
  first load of a process has finished wait for it (they share one read, at
  most 1 s).
- A failed refresh keeps the last value read successfully and retries after
  5 s. If no value was ever read, the original texts are used and the read is
  retried after 5 s.
- An admin save publishes the new value at once on the instance that handled
  the PUT; a load that was already in flight cannot overwrite it. Another
  instance using the same database picks the value up after its cache expires
  and a request has triggered a successful refresh, normally within about a
  minute of traffic; there is no fixed bound.
- The global middleware `middleware.ClientBrand` (registered right after
  `MaintenanceMode` in `backend/internal/server/router.go`) reads the value
  once per request
  and puts it in the request context. An unbranded site attaches nothing; the
  zero value means the original texts.
- SSE streams and WebSocket sessions take the snapshot once, at stream or
  session start, and per-frame code never reads settings. A change therefore
  applies to new requests and new connections only; an open WebSocket session
  keeps the wording of its upgrade request.

## Converted texts

The example column uses brand `CCYou.dev` and command `aitp init`. The last
column gives the wording when only one of the two settings is set. Source
paths are relative to `backend/internal/`.

### Claude (Anthropic) routes

| Text | Original | Example | When one setting is empty |
|---|---|---|---|
| Claude Code required (EN), `claudeOAuthRealClaudeCodeRequiredMessage` | Please use the official Claude Code client. If it is already installed, run SAIAI CLI initialization and try again. Contact your administrator if the issue persists. | … If it is already installed, run `` `aitp init` `` and try again. … | No command: … If it is already installed, re-run your client setup and try again. … (the text never names the brand) |
| Service channel unavailable (ZH original, EN when customized), `DeviceAuthorizationUnavailableClientMessage` | SAIAI 服务通道暂时不可用，请稍后重试；如持续出现，请联系支持。 | CCYou.dev upstream is temporarily unavailable. Retry in a minute; contact support if it persists. | No brand: Upstream is temporarily unavailable. Retry in a minute; contact support if it persists. |
| Carpool device slots full (EN), HTTP 429 `rate_limit_error`, `ClaudeOAuthCarpoolDevicesFullAllAccountsMessage` | No available Claude OAuth carpool account has free device slots. Please retry later or contact your administrator. | No available Claude OAuth carpool account could admit this device right now. Retry in a few minutes. On a free pricing (ask) key it adds: If this persists, raising the max price on the API keys page may make more accounts available. | Same |
| No available accounts, bare reason (EN), HTTP 503 `api_error` | No available accounts: no available accounts | No available accounts: we couldn't find an eligible account for this request. Retry in a minute. If this keeps happening, contact support. | Same. Any other reason is kept: `No available accounts: <reason>` |
| Claude Code device limit (EN), HTTP 403 `permission_error` | Claude Code device limit reached. Redeem a device code or contact your administrator. | Claude Code device limit reached for your account. Keep using a device that already works with this site, or contact support to free a slot. | Same |
| API key expired (ZH original), HTTP 403 `API_KEY_EXPIRED`, `server/middleware/api_key_auth.go` | API key 已过期 | This API key has expired. Create a new key on the API keys page and set up your client with it. | Same |
| API key expired, smart switching (EN), HTTP 403 `API_KEY_EXPIRED`, `server/middleware/key_smart_switch.go` | API key has expired | Same as the row above | Same |
| API key total cap used up (ZH original), HTTP 429 `API_KEY_QUOTA_EXHAUSTED`, `x-should-retry: false` | API key 额度已用完 | This API key has used up its total cap. Use Edit on the API keys page to set a cap above this key's current usage, or use another key. | Same |
| API key 5-hour / daily / 7-day cap (ZH original), HTTP 429 `rate_limit_exceeded` (gateway) or `API_KEY_RATE_LIMIT_EXCEEDED` (smart switching), `x-should-retry: false` | api key 5小时限额已用完，将于 2026-12-05 14:00 +08:00 重置 (日限额 / 7天限额; the time is in the server's configured timezone; without a known reset time the second half is left out) | This API key has used up its 5-hour cap; it resets at 2026-12-05 06:00 UTC (in about 3h 20m). Wait for the reset, or raise the cap with Edit on the API keys page. (`daily` / `7-day`; without a known reset time: … cap. Wait for the window to reset, or raise the cap with Edit on the API keys page.) | Same |
| No available accounts, bare (EN), HTTP 503 `api_error` (account slot unavailable without a wait plan, a failed free pricing recheck after the wait, the count_tokens account guard) | No available accounts | No available accounts: no account could take this request right now. Retry in a minute. If this keeps happening, contact support. | Same |
| count_tokens selection failure (EN), HTTP 503 `api_error` | Service temporarily unavailable | Service temporarily unavailable: token counting is not available for this request right now. Retry in a minute. If this keeps happening, contact support. | Same |
| count_tokens carpool device registry full (EN), HTTP 400 `invalid_request_error` | Claude OAuth carpool devices are full for this account | This Claude OAuth carpool account could not admit this device for token counting right now. Retry in a few minutes. If this keeps happening, contact support. | Same |
| Hosted account shared (ZH original), HTTP 403 `HOSTED_ACCOUNT_SHARED`, `x-should-retry: false` | 该托管号正在共享中，请在托管页切回「自用」后再使用。 | Every hosted account behind this key is being shared right now, so the key cannot use them. Switch one back to Self use on the Hosted accounts page, then retry. | Same |
| Pinned mode, no group (ZH original), HTTP 400 `invalid_request_error` | Claude OAuth pinned 模式要求存在有效的分组上下文。 | Claude OAuth pinned mode could not find a valid group for this key. Contact support. | Same |
| Pinned mode, device slots full (ZH original), HTTP 400 `invalid_request_error` | 当前分组的 Claude OAuth pinned 设备槽已满。 | Claude OAuth pinned device slots of this group are full. Keep using a device that already works with this site, or contact support to free a slot. | Same |
| Pinned mode billing check (ZH original), HTTP 400 `invalid_request_error`, `service/claude_oauth_pinned_billing_validation.go` | Claude OAuth pinned 模式要求使用原生 Claude Code 客户端（客户端版本=…，请求模型=…）：<reasons> | Claude OAuth pinned mode requires the official Claude Code client (client version=…, model=…): <English reasons>. Use the official Claude Code client; if it is already installed, run `` `aitp init` `` and try again. | No command: … if it is already installed, re-run your client setup and try again. The returned error (logs) keeps the original reasons. |
| Invalid API key (EN), HTTP 401 `INVALID_API_KEY`, `x-should-retry: false` (not for a key whose stored data is incomplete), `server/middleware/api_key_auth.go` (every route but the Responses routes; also the `/v1/usage` key lookup page) | Invalid API key | Invalid API key: this site could not validate the key your client sent. Check your keys on the API keys page; if you created a new key, run `` `aitp init` `` to set up your client with it. | No command: … if you created a new key, re-run your client setup to set up your client with it. |
| API key disabled (EN), HTTP 401 `API_KEY_DISABLED`, `x-should-retry: false` (every state but active, expired and quota_exhausted) | API key is disabled | Status `inactive` (what Disable on the API keys page writes): This API key is disabled. Enable it on the API keys page, or use another key. Any other state (`disabled` from older/internal callers, unknown): This API key cannot be used. Use another key from the API keys page, or contact support. | Same |
| API key group not active (EN), HTTP 403 `GROUP_INACTIVE` | API key group is not active | This API key's group is not active. Choose another group with Edit on the API keys page if one is available, or use another key. | Same |
| Model blocked by the key's group (EN), HTTP 403 `permission_error`, Messages and count_tokens (`handler/gateway_handler.go`) | Model <model> is not allowed for this group | Model <model> is not available in this API key's group. Switch models with /model, or choose a group that offers it with Edit on the API keys page. | Same |
| No available accounts for the model (EN), HTTP 503 `api_error` (no account can take the model right now: none in the key's group, fallback group or ungrouped pool, none offering it, or all busy, limited or excluded) | No available accounts: no available accounts supporting model: <model> (total=… eligible=… …) | No available accounts: no account can take model <model> for this request right now. Retry in a minute. If this keeps happening, switch models with /model, or choose another group with Edit on the API keys page. | Same. A reason that wraps it with more context is kept as is. |
| count_tokens account changed state (EN), HTTP 503 `api_error` (the selected account was listed on the market, or the owner check failed, before the count was sent) | count_tokens is temporarily unavailable | count_tokens is temporarily unavailable. Retry in a minute. If this keeps happening, contact support. | Same |
| Insufficient balance (EN), HTTP 403 `INSUFFICIENT_BALANCE` (API key middleware, smart switching) or `billing_error` (gateway billing check), `x-should-retry: false` | Insufficient account balance / Insufficient account balance; no other group in the smart switching policy is available (<reasons>) / insufficient balance | The original, capitalized, plus: . Top up on the Top up page, then retry. | Same |
| Subscription 5-hour / daily / weekly / monthly limit (EN), HTTP 429 `USAGE_LIMIT_EXCEEDED` (middleware), 403 `billing_error` (gateway billing check), the smart switching limit details | weekly usage limit exceeded (subscription group "CC3000"), resets at 2026-12-05 14:00 +08:00 (server's configured timezone) | weekly usage limit exceeded (subscription group "CC3000"), resets at 2026-12-05 06:00 UTC (in about 3h 20m) | Same. Without a reset time still in the future (unknown, already past, or the window ends with the subscription): … (subscription group "CC3000"). If this persists, contact support. (unbranded keeps the plain original, with no support step) |
| Claude OAuth request without metadata.user_id (EN), HTTP 400 `invalid_request_error` | Claude OAuth requests require a valid metadata.user_id | Claude OAuth requests require a valid metadata.user_id, which the official Claude Code client sends. Use the official Claude Code client; if it is already installed, run `` `aitp init` `` and try again. | No command: … re-run your client setup and try again. |
| single_device mode without the OAuth beta (EN), HTTP 400 `invalid_request_error` | Claude OAuth single_device mode requires anthropic-beta to include oauth-2025-04-20 | Same as the original, plus: , which the official Claude Code client sends. Use the official Claude Code client; … | As above |
| single_device incoming device limit (EN), count_tokens HTTP 400 only (the Messages account failover keeps the original, because error passthrough rules match its body) | This single_device account has reached its incoming device limit. | The original plus: Keep using a device that already works with this site, or contact support to free a slot. | Same |
| Claude OAuth account settings incomplete / invalid (EN), HTTP 400 `invalid_request_error` (missing `account.extra.account_uuid`, missing single_device `claude_oauth_fixed_device_id`, or invalid single_device fixed headers; returned as a `ClientRequestError`, so never a failover body matched by passthrough rules) | Claude OAuth requests require account.extra.account_uuid / …requires account.extra.claude_oauth_fixed_device_id / Claude OAuth single_device fixed headers are invalid | original + ". This account is misconfigured on our side. Retry later or contact support." | Same |
| Carpool billing header check failed (EN), HTTP 400 `invalid_request_error` (`service/carpool_billing_validate.go`; the Ops upstream-error fields keep the original) | Claude OAuth carpool billing header integrity check failed | Claude OAuth carpool billing header integrity check failed: the billing header of this request could not be verified. Use the official Claude Code client; if it is already installed, run `` `aitp init` `` and try again. If this keeps happening, contact support. | No command: … re-run your client setup and try again. … |

The gateway refusals above keep the prefixes Ops groups by
(`No available accounts`, `No available Claude OAuth carpool account`,
`Service temporarily unavailable`); a customized text contains one of the
words Ops classifies by (`no available accounts`, `upstream`, `concurrency`,
`pending`, `queue`, `insufficient balance`) only when its original did
(not counting a configured setup command spliced into the text: the
pinned-mode, invalid-key, metadata.user_id, single_device beta and carpool
billing texts name the command, so a command containing such a word would
add it; ccyou's `aitp init` does not).
Status codes, error types and codes, retry headers and framing do not
change. Not converted: the API key expiry check of non-generation lookups
(native chat delivery) and the Responses-route (Codex) total cap text;
`Model <model> is not allowed for the fallback group`; `USER_LEVEL_REQUIRED`;
the Gemini middleware texts. The administrator-only Claude OAuth account
settings refusals (`account.extra.account_uuid`, `claude_oauth_fixed_device_id`,
invalid fixed headers) are branded in round 3 (row above): the English text
keeps the original reason and adds a support step.

Free pricing (ask tier) refusals are reachable only where the sharing market
is on, so they are English on every site. The two unconfirmed, retryable
reasons no longer show an internal name: `market_state_unknown` →
`No available accounts: the free pricing market could not be checked just
now. Retry in a minute.`; `price_unavailable` → `No available accounts: the
price of this request could not be worked out just now. Retry in a minute.
If this keeps happening, contact support.` Any other unknown reason stays
`No available accounts: <reason>`.

Where they reach the client:

- Claude Code required: the Claude OAuth request-identity gate and the pinned
  mode login-state gate (`service/gateway_service.go`) and the group
  request-shape gate (`service/carpool_billing_validate.go`) answer HTTP 400
  `invalid_request_error`, as an Anthropic JSON error or an SSE error event.
  The carpool billing-integrity check in the same file puts the text in the
  body of an account failover error, which reaches the client when no other
  account takes the request.
- Service channel unavailable: `ClientSafeUpstreamErrorMessage` replaces any
  client error message that names the restricted upstream identity with this
  text. That covers the device-authorization account failure after failover
  is exhausted (HTTP 502), a raw upstream 400 naming the identity (HTTP 502),
  Anthropic JSON and SSE errors (`errorResponse`, `handleStreamingAwareError`),
  error passthrough rules, OpenAI `writeError` JSON and SSE, and the WebSocket
  billing rejection frame and close reason.

### Codex (OpenAI) routes

| Text | Original | Example | When one setting is empty |
|---|---|---|---|
| Upstream capacity (EN), code `saiai_upstream_capacity_unavailable` | SAIAI upstream capacity is temporarily unavailable. Please retry later or contact your administrator. This is not your SAIAI balance or quota. | CCYou.dev upstream capacity is temporarily unavailable. … This is not your CCYou.dev balance or quota. | No brand: Upstream capacity is temporarily unavailable. Please retry later or contact your administrator. This is not your account balance or quota. |
| Local proxy identity incomplete (ZH), HTTP 403 `saiai_local_proxy_required` | 本地代理身份信息不完整，请重新运行 SAIAI Codex 初始化并重启代理及 Codex。 | 本地代理身份信息不完整，请重新运行 aitp init 并重启代理及 Codex。 | No command: 本地代理身份信息不完整，请重新运行客户端初始化并重启代理及 Codex。 |
| Local proxy required (ZH), HTTP 403 `saiai_local_proxy_required` | 此分组仅允许通过 SAIAI 本地代理使用官方 Codex 客户端。 | 此分组仅允许通过 CCYou.dev 本地代理使用官方 Codex 客户端。 | No brand: 此分组仅允许通过本地代理使用官方 Codex 客户端。 |
| WebSocket close reason 1008, local proxy required (EN) | SAIAI local proxy with official Codex required | CCYou.dev local proxy with official Codex required | No brand, or the branded reason is over 120 bytes: Local proxy with official Codex required |
| WebSocket close reason 1008, official Codex with incomplete identity (ZH, names no brand) | 本地代理身份信息不完整，请重新初始化并重启代理及 Codex。 | 本地代理身份信息不完整，请重新运行 aitp init 并重启代理及 Codex。 | No command, or the reason is over 120 bytes: unchanged |
| Timezone guard, generic (ZH), code `codex_timezone_reinit_required` | 请求内容或历史中包含中国地区时区信息。请重新运行 saiai cli 初始化（会关闭 Codex 的时区上报），重启 Codex 并新开会话后再使用。 | …请重新运行 aitp init（会关闭 Codex 的时区上报），… | No command: …请重新运行客户端初始化（会关闭 Codex 的时区上报），… |
| Timezone guard, Codex older than 0.163 (ZH) | 当前 Codex 版本过旧，会上报本机时区。请将 Codex 升级到 0.163 或以上，重新运行 saiai cli 初始化，重启 Codex 并新开会话后再使用。 | …升级到 0.163 或以上，重新运行 aitp init，重启 Codex 并新开会话后再使用。 | No command: …重新运行客户端初始化，… |
| Invalid or deleted Key on Responses routes (ZH), HTTP 401 `INVALID_API_KEY` | API key 无效或已删除，请更新 SAIAI Key 后重新初始化 Codex。 | API key 无效或已删除，请更新 CCYou.dev Key 后重新运行 aitp init。 | No brand: …请更新 API Key 后重新运行 aitp init。 No command: …请更新 CCYou.dev Key 后重新初始化 Codex。 |

Notes:

- The capacity message is used on every normalizer branch (plain error,
  `response.failed`, failed `response.done`) over HTTP (503 error body,
  passthrough-rule path, non-streaming bodies), SSE and WebSocket (forwarder
  events, ingress client writes, v2 passthrough frames). Only `message`
  changes.
- The WebSocket close reasons are cut at 120 bytes by `closeOpenAIClientWS`,
  so a longer branded reason falls back as shown. The local-proxy reason
  fits a brand of up to 79 bytes, so every ASCII brand fits; a long CJK brand
  may not. The identity reason fits a command of up to 40 bytes.
- The timezone texts are sent as HTTP 400, an SSE error event, or a WebSocket
  error frame. The Codex Desktop text names no setup step and never changes.
- Sources: `service/openai_codex_capacity_error.go`,
  `handler/openai_gateway_handler.go`, `handler/openai_codex_timezone_guard.go`,
  `server/middleware/api_key_auth.go`.

### Account and payment

| Text | Original | Example | When one setting is empty |
|---|---|---|---|
| TOTP issuer, `service/totp_service.go` | SAiAi | CCYou.dev | No brand: 2FA |
| Balance recharge order subject sent to the payment provider, `service/payment_service.go` | SAIAI Balance Recharge | CCYou.dev Balance Recharge | No brand: Balance Recharge |

The TOTP issuer applies to new enrollments only. An authenticator app keeps
the issuer it stored when the user enrolled.

## Deliberately not changed

- Error codes and types that contain `saiai`: `saiai_upstream_capacity_unavailable`
  and `saiai_local_proxy_required` are codes, not text.
- `X-SAIAI-*` and `X-Saiai-Client-Proof` headers, `SAIAI_*` environment
  variables, log lines and code comments.
- The `/saiai-cli` route and its texts, which serve the SAIAI client itself.
- The experimental native-chat updates route
  (`/chatgpt/backend-api/saiai/chat-updates`) and its `saiai_device` query.
- The `site_name` default `SAiAi`, which is already set per site.
- The setup wizard banner, server start-up logs, and the
  `saiai-cryptopay/1` RPC User-Agent.
- Text written by administrators in error passthrough rules (`CustomMessage`)
  and upstream bodies passed through to the client (passthrough bodies, raw
  upstream 400 bodies). Only the existing restricted-identity scrub applies:
  a message that names the restricted upstream identity is replaced as a
  whole by the branded service-channel text above. Administrators must keep
  SAIAI out of their own rule texts; the admin hint says so.
- Frontend copy. Only backend texts sent to clients are covered.
- Ops records. Ops-only paths (`setOpsLocalFailure`, WebSocket upstream
  failure records, Ops log filter proposals) pass the empty brand, so raw
  upstream text scrubbed for Ops uses the original wording. A message that was
  already worded for the client is recorded as sent. Nothing classifies Ops
  rows by this text.

## Tests

Paths are relative to `backend/internal/`.

- `service/client_brand_test.go` (`-tags unit`): byte-identical originals,
  brand-only / command-only / both texts, validation, cache behaviour, the
  service exit paths, and a non-failover JSON error passthrough rule.
- `handler/client_brand_messages_test.go`: Codex local-proxy, timezone and
  WebSocket texts, close-reason byte limits, Anthropic and OpenAI error
  writers, and a failover SSE error passthrough rule.
- `server/middleware/client_brand_test.go` (`-tags unit`): invalid-Key texts
  and the settings → middleware → API-key middleware path.
- `handler/admin/setting_handler_client_brand_test.go`: admin GET/PUT,
  keep-previous, validation, clearing and the audit diff.
