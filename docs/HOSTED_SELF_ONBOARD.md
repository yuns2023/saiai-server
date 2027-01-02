# Hosted self-onboarding (multi-platform)

A signed-in user can submit their own subscription account to the site for
hosting across four supported platforms: **Anthropic (Claude setup-token)**,
**OpenAI (Codex OAuth PKCE)**, **Antigravity (Google OAuth PKCE)**, and
**Grok (xAI RFC 8628 Device Code)**. On approval (manual by an admin, or
automatic when `hosted_self_onboard_auto_approve_enabled` is enabled and the
applicant supplies their own proxy), the site creates the account, binds it to
the owner's per-platform exclusive hosted group, and grants the owner that
group. The owner then uses it through their API keys and pays the hosted
service fee (P2a: the hosted group's `rate_multiplier` × standard price) and
may optionally list it into the sharing market (P3).

The feature is generic for every site and **off by default**. Antigravity and
Grok are additionally gated by their respective `*_user_visible_enabled`
(which require `*_platform_enabled`) runtime switches.

Code: Server #224/#225 (Anthropic P2c, migration 133), #345 (plan kinds &
auto-approve, migration 144), Stage 3 multi-platform backend (migration 154).
Design: `merry-rolling-ladybug-p2c-design.md` (sections R2/R3 override the
body).

## Rules that never change

- **Never direct egress.** Authorization exchanges, Grok device-code calls,
  background OAuth refreshes, and every upstream request of a self-onboarded
  account go through a proxy. Exchange proxy = the user's submitted proxy
  (public IP addresses only; private/loopback/reserved ranges blocked), else
  the site's `hosted_self_onboard_exchange_proxy_id`, else refused with
  `SELF_ONBOARD_PROXY_REQUIRED`. Approval requires a proxy (existing active
  proxy, or a new proxy created from the applicant's submission). At runtime
  a self-onboarded account whose proxy is missing, deleted, or disabled is
  not schedulable and every upstream/refresh path refuses to send. Admins
  cannot clear its proxy (single or bulk edit), cannot delete a proxy that a
  live account uses, and cannot change its platform or type.
- **Tokens and device codes never leave the server.** Users get only explicit
  DTOs (status, platform, display name, plan kind, upstream email,
  `socks5h://host:port`). Grok `device_code` is stored only in Redis and is
  never returned to the client. Credentials, `credentials_extra`, and
  `proxy_password` exist on `hosted_account_applications` only while
  `status = 'pending'`; every terminal transition (`approved`, `rejected`,
  `cancelled`, `expired`) wipes all three (enforced by database CHECK
  `hosted_account_applications_terminal_wiped`).
- **One upstream identity per platform, one live account.**
  - `accounts.upstream_account_uuid` (Anthropic canonical UUID) and
    `accounts.upstream_account_identity` (generic text identity across all 4
    platforms: Anthropic UUID, OpenAI `chatgpt_account_id`, Antigravity
    numeric Google ID, Grok `xai_user_id`) each have partial unique indexes
    for live rows (`deleted_at IS NULL`).
  - `hosted_account_applications` enforces pending uniqueness on both
    `(platform, upstream_account_uuid)` and `(platform, upstream_account_identity)`.
  - Re-authorizing an Anthropic account from identity A to B updates both
    `upstream_account_uuid` and `upstream_account_identity` atomically so
    identity A is immediately freed.
- **Per-platform owner groups.** `hosted_owner_groups` has primary key
  `(user_id, platform)` and `UNIQUE (group_id)`. One owner can host accounts
  on Anthropic, OpenAI, Antigravity, and Grok simultaneously, each in its own
  platform-scoped exclusive hosted group.

## Config endpoint (`GET /api/v1/hosted/self-onboard/config`)

Returns:
- `enabled`: whether `hosted_self_onboard_enabled` is on.
- `exchange_proxy_configured`: whether the site exchange proxy is active.
- `max_pending`: maximum concurrent pending applications per user (3).
- `auto_approve_enabled`: whether user-proxy submissions auto-approve.
- `platforms`: visible platforms — always `["anthropic", "openai"]`, plus
  `"antigravity"` when `IsGroupPlatformUserVisible("antigravity")` is true,
  plus `"grok"` when `IsGroupPlatformUserVisible("grok")` is true.
- `fee_rate`: effective Anthropic hosting service fee (existing live owner
  group rate, else site `hosted_self_fee_rate`; omitted on read error).
- `fee_rates_by_platform`: effective hosting service fee map per visible
  platform (existing live owner group rate for that platform, else site
  default; omitted on read error).

## Authorization & submission flows

### Start session: `POST /api/v1/hosted/self-onboard/auth-url` (and legacy `POST /api/v1/hosted/applications/auth-url`)

Optional JSON body `{ "platform": "anthropic" | "openai" | "antigravity" | "grok", "proxy": { ... } }`.
Empty body or omitted `platform` defaults to `"anthropic"`. Rate limit:
10 links per user per hour. Antigravity and Grok fail closed with
`SELF_ONBOARD_DISABLED` when hidden.

| Platform | Auth Flow | Session Details & Requirements |
|---|---|---|
| `anthropic` | `pkce` | Claude setup-token (`user:inference`), 10 min TTL; user pastes `code#state`. |
| `openai` | `pkce` | OpenAI Codex PKCE S256 (`pkg/openai`), 10 min TTL; user pastes callback URL (`http://localhost:1455/auth/callback?code=...&state=...`, state verified when present) or raw `code`. Extracts `chatgpt_account_id` + `email` from ID token; enables Codex WS v2 passthrough, fixed UA, and platform installation ID. |
| `antigravity` | `pkce` | Google PKCE S256 (`pkg/antigravity`), fails closed (`ANTIGRAVITY_OAUTH_NOT_CONFIGURED`) if `client_secret` is absent; user pastes callback URL (state verified when present) or raw `code`. Exchanges + refreshes for full Cloud Code scopes, fetches Google `userinfo` (non-UUID `google_id` stored in `upstream_account_identity`, `upstream_account_uuid` is `NULL`), best-effort `loadCodeAssist`, marks `agy_v2: true` + `_auth_version`. |
| `grok` | `device_code` | Calls xAI `StartDeviceCode` via validated proxy (never direct; user proxy SSRF-checked). Stores `device_code`, `interval_seconds`, `next_poll_at_ms`, and `proxy_hash` in Redis; returns `verification_uri`, `verification_uri_complete`, `user_code`, `interval_seconds` (never `device_code`). |

### Submit: `POST /api/v1/hosted/applications`

Body: `{ "platform"?: ..., "session_id", "code"?: ..., "display_name", "plan_kind", "proxy"?: ... }`.
Omitted `platform` defaults to `"anthropic"`. At most 3 pending applications
per user and 10 submissions per 24 h.

- **Plan kinds (`plan_kind`, required and validated per platform):**
  - `anthropic`: `pro`, `team_standard` (market `pro`); `max`, `team_premium` (market `max`); `ultra` (market `ultra`)
  - `openai`: `codex_plus`, `codex_pro`, `codex_team` (1:1 market slug)
  - `antigravity`: `agy_standard`, `agy_pro`, `agy_ultra` (1:1 market slug)
  - `grok`: `grok_pro`, `grok_heavy` (1:1 market slug)
  - Cross-platform mismatches (e.g. `platform="grok"` with `plan_kind="max"`) are rejected with `SELF_ONBOARD_INVALID_INPUT` before consuming sessions or quota.
- **Grok Device Code polling (`SELF_ONBOARD_AUTH_PENDING`):**
  - `Submit` verifies the resolved exchange proxy's hash matches the session's `ProxySnapshotHash` (`SELF_ONBOARD_PROXY_INVALID` on mismatch, session kept).
  - Redis Lua atomically enforces `next_poll_at`, cumulative `interval_seconds` (floor 5 s, ceiling 300 s; upstream intervals > 60 s are preserved), and a bounded in-flight poll lease (`max(interval, flowTimeout + 5 s)`) so overlapping polls on slow upstreams return HTTP 409 `SELF_ONBOARD_AUTH_PENDING` without calling upstream.
  - Upstream `authorization_pending` releases the in-flight lease to `now + interval_seconds` and returns `SELF_ONBOARD_AUTH_PENDING` without incrementing the 24 h submission counter (fails closed with `SELF_ONBOARD_UNAVAILABLE` if the store update fails).
  - Upstream `slow_down` atomically increases `interval_seconds` by +5 s (capped at `max(current, 300 s)`) and updates `next_poll_at` in Redis, returning `SELF_ONBOARD_AUTH_PENDING` without consuming the session or 24 h quota (fails closed on store error).
  - Upstream `expired_token` / `access_denied` deletes the session and returns `SELF_ONBOARD_SESSION_INVALID`.
  - On token issuance, the session is deleted, the 24 h `CountSubmit` limit is atomically incremented and enforced (fail closed), and `/v1/user?include=subscription` is verified: blocked accounts (`GROK_ACCOUNT_BLOCKED`) and accounts without Grok Code access (`GROK_SUBSCRIPTION_REQUIRED`) are rejected without creating an application; valid accounts store `grok_v1: true` + `_auth_version` and `xai_user_id` / `email` / `subscription_tier`.

The user sees their applications (`GET /api/v1/hosted/applications`, including
`platform` and `plan_kind`) and can cancel a pending one. Pending applications
expire after 30 days.

Owners can **pause / resume / request withdrawal** of an approved account
(`POST /api/v1/hosted/owned-accounts/:id/pause|resume|withdraw`), and
`GET /api/v1/hosted/owned-accounts` exposes `hosted_plan_kind` (coalescing
`accounts.hosted_plan_kind` and `accounts.claude_plan_kind`) alongside
`claude_plan_kind`.

## Admin flow (classic console → 托管申请)

`GET /api/v1/admin/hosted-applications?status=`, then approve or reject.

Approve (`POST …/:id/approve`) runs in one transaction: lock the application
and platform switches (`FOR SHARE`), lock the applicant (must still be active),
re-check duplicate live identity on `(platform, upstream_account_identity)` /
`(platform, upstream_account_uuid)`, get or create the `(user_id, platform)`
owner group (`托管 · <email>` for Anthropic; `托管 · Codex/Antigravity/Grok · <email>`
for other platforms), create/bind the proxy, create the account (`setup-token`
with carpool template for Anthropic; `oauth` with platform extras for OpenAI /
Antigravity / Grok), record `upstream_account_identity` and `hosted_plan_kind`,
bind the owner group, grant it to the owner, record the owner event, optionally
create the platform-scoped sharing market listing, and wipe `credentials`,
`credentials_extra`, and `proxy_password`. Re-approving returns the stored
result.

Reject (`POST …/:id/reject {reason}`) wipes all three secret columns and shows
the reason to the user.

### Updating an account's declared plan kind label

- `PUT /api/v1/admin/accounts/:id/plan-kind` (with legacy alias
  `PUT /api/v1/admin/accounts/:id/claude-plan-kind`): field-level conditional
  update of the owner-declared plan kind label (never changes the sharing
  listing, group memberships, owner, or switch cooldown).
- Request body requires both keys explicitly (an omitted key is rejected with
  HTTP 400 `SELF_ONBOARD_INVALID_INPUT`, never treated as `null`):
  `{ "kind": "<plan_kind>" | null, "expected": "<plan_kind>" | null }`.
- Platform scope & manageability:
  - `anthropic`: `pro`, `team_standard`, `max`, `team_premium`, `ultra` (keeps
    `accounts.claude_plan_kind` and `accounts.hosted_plan_kind` in sync,
    coalescing legacy `claude_plan_kind`-only rows on read and CAS match).
  - `openai`: `codex_plus`, `codex_pro`, `codex_team` (writes only
    `accounts.hosted_plan_kind`).
  - `antigravity`: `agy_standard`, `agy_pro`, `agy_ultra` (requires
    `antigravity_platform_enabled`, `type = 'oauth'`, and `agy_v2: true`;
    writes only `accounts.hosted_plan_kind`).
  - `grok`: `grok_pro`, `grok_heavy` (requires `grok_platform_enabled`,
    `type = 'oauth'`, and `grok_v1: true`; writes only
    `accounts.hosted_plan_kind`).
  - Cross-platform values are rejected with HTTP 400 `SELF_ONBOARD_INVALID_INPUT`;
    concurrent changes (when stored value differs from `expected`) fail with
    HTTP 409 `ACCOUNT_PLAN_KIND_CONFLICT`; deleted or unsupported-platform
    accounts return HTTP 404 `ACCOUNT_NOT_FOUND`.
- Response: `{ "account_id": <id>, "hosted_plan_kind": <kind|null>, "claude_plan_kind": <kind|null> }`
  (`claude_plan_kind` is populated only for `anthropic` accounts and is `null`
  for non-Anthropic platforms). Admin account read DTOs likewise expose
  `hosted_plan_kind` (coalesced with `claude_plan_kind` for legacy rows)
  alongside `claude_plan_kind`.

### Owner self-service plan change (with guardrails)

- `PUT /api/v1/hosted/owned-accounts/:id/market/plan` with
  `{ "plan_kind": "<plan_kind>" }`: lets the current owner update both the
  declared `hosted_plan_kind` (and `claude_plan_kind` for Anthropic) and the
  derived `account_market_listings.plan` in one transaction, returning the
  updated `OwnerMarketView`.
- Guardrails enforced under the account row lock:
  - Must be in `unlisted` (self-use) state (409 `MARKET_PLAN_CHANGE_REQUIRES_UNLISTED`
    while `listed`; 409 `MARKET_LISTING_REVOKED` / 404 `MARKET_LISTING_NOT_FOUND` otherwise).
  - Requires `market_enabled`, platform user visibility, structural market
    eligibility, and an active compatible market tier for the derived plan.
  - Anti-arbitrage cooldown: at most one owner plan change per 24 hours
    (`owner_plan_change` audit event in `account_market_listing_events`; 429
    `MARKET_PLAN_CHANGE_COOLDOWN` with `Retry-After` and `metadata.next_plan_change_at`).
    Idempotent submissions (unchanged `plan_kind` and `market_plan`) do not
    consume the cooldown.
  - Administrator lock / override: `PUT /api/v1/admin/accounts/:id/market-listing`
    accepts optional `"plan_locked": true|false` (persisted in
    `accounts.extra.market_plan_locked`, protected from stale account edits).
    When locked, owner changes fail with 403 `MARKET_PLAN_LOCKED`, while
    administrators can still override the plan or unlock it at any time.

## Settings (系统设置 → 托管自助上号)

| Setting | Default | Allowed |
|---|---|---|
| `hosted_self_onboard_enabled` | `false` | boolean |
| `hosted_self_onboard_auto_approve_enabled` | `false` | boolean |
| `hosted_self_onboard_exchange_proxy_id` | 0 (none) | existing proxy id |
| `hosted_self_fee_rate` | 0.01 | 0–10, ≤ 4 decimals; only for newly created owner groups |
| `hosted_self_onboard_default_concurrency` | 3 | 1–100 |
| `hosted_self_onboard_default_priority` | 1 | 0–10000 |
| `hosted_self_onboard_default_device_limit` | 5 | 1–32 (Anthropic carpool) |
| `hosted_self_onboard_default_admissions_per_cycle` | 1 | 0–device limit (Anthropic carpool) |
| `hosted_self_onboard_default_interval_hours` | 24 | 1–720 (Anthropic carpool) |

Switch **off**: no new links, submissions or approvals. Users still see and
cancel their applications, owners still pause/resume/withdraw, admins still
reject, and the 30-day expiry keeps running.

## Error reasons (`reason` in the error body)

`SELF_ONBOARD_DISABLED`, `_PROXY_REQUIRED`, `_PROXY_INVALID`,
`_PROXY_UNAVAILABLE` (link still usable), `_SESSION_INVALID`,
`_AUTH_PENDING` (HTTP 409, carries `metadata.retry_after_seconds`),
`_EXCHANGE_FAILED` (carries `metadata.correlation_id` for the server log),
`_IDENTITY_MISSING`, `_ALREADY_HOSTED`, `_PENDING_LIMIT`, `_RATE_LIMITED`,
`_NOT_FOUND`, `_INVALID_STATE`, `_INVALID_INPUT`, `_UNAVAILABLE` (503),
`ANTIGRAVITY_OAUTH_NOT_CONFIGURED`, `GROK_SUBSCRIPTION_REQUIRED`,
`GROK_ACCOUNT_BLOCKED`; admin account writes:
`SELF_ONBOARDED_ACCOUNT_REQUIRES_PROXY`, `SELF_ONBOARDED_ACCOUNT_TYPE_LOCKED`,
`UPSTREAM_ACCOUNT_ALREADY_EXISTS`.

## Deploying migrations 133, 144, and 154

- **Migration 133**: adds `accounts.upstream_account_uuid`, `self_onboarded`,
  `owner_paused_at`, `owner_withdraw_requested_at`, `hosted_account_applications`,
  and `hosted_owner_groups`; backfills Anthropic `extra.account_uuid` and
  aborts on duplicate live Anthropic UUIDs.
- **Migration 144**: adds `hosted_account_applications.plan_kind`,
  `auto_approved`, `accounts.claude_plan_kind`, and seeds
  `hosted_self_onboard_auto_approve_enabled = 'false'`.
- **Migration 154**: transactional (`lock_timeout = '5s'`,
  `statement_timeout = '60s'`), safe on all live sites:
  - widens `hosted_owner_groups` PK to `(user_id, platform)` after backfilling
    `platform` from `groups.platform`;
  - adds `accounts.upstream_account_identity` (backfilled **only** for
    Anthropic rows that already have `upstream_account_uuid`, never
    pre-existing non-Anthropic rows) and `accounts.hosted_plan_kind`;
  - makes `hosted_account_applications.upstream_account_uuid` nullable, adds
    `upstream_account_identity` and `credentials_extra`, widens plan-kind and
    terminal-wipe CHECKs, and creates
    `hosted_account_applications_pending_identity_key`.

## Known limitations (accepted)

- The admin account detail DTO includes credentials (admins already see all
  accounts' tokens).
- A stale scheduler snapshot write (`UpdateLastUsed`) can briefly undo a
  pause in cache until the next refresh; DB candidate lists are correct.
- An admin user edit that saves a stale allowed-groups list can drop a group
  granted by a concurrent approval.
- Proxy rename racing another proxy update can overwrite it; after a proxy
  change the ungrouped candidate bucket is rebuilt at the next full rebuild.
- Admin bulk edit of `extra.account_uuid` does not update the identity
  column.
