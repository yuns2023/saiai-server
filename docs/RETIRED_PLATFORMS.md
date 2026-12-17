# Retired platforms

Gemini, Antigravity and Sora are retired product integrations. Only `anthropic`
and `openai` are supported (`domain.IsSupportedPlatform`): every other platform
string, retired or unknown, is rejected by write APIs (400), skipped by
scheduling, token refresh, connection tests, usage refresh and ops retries, and
never falls through to the Claude path. Their runtime code, routes, settings
and configuration keys have been removed.

Historical rules keep loading but never widen: an error-passthrough rule whose
platforms are all retired never matches (it is never treated as `[]`, which
means every platform), a log filter or alert rule scoped to a retired platform
never matches, and saving such a rule back unchanged is allowed while clearing
its platform scope (which would widen it to every platform) is rejected.

The application no longer exposes their gateway, OAuth, client, generation,
media, quota, or storage-management routes. New groups and accounts cannot use
either platform, and existing accounts are excluded from scheduling, connection
tests, usage refreshes, credential refreshes, and operational retries. Historical
accounts remain visible and deletable so operators can inspect old billing and
usage records.

The platform string values, migrations and historical usage data (including
`usage_logs.platform`, `image_count` / `image_size` / `media_type`, which OpenAI
image billing still writes) are intentionally retained.

Database fields that only served the retired platforms are no longer part of the
Ent schema, the admin/user API or the API-key auth snapshot:

- `groups`: `image_price_1k/2k/4k` (Gemini/Antigravity per-image prices; OpenAI
  and ChatGPT image billing never read them), `sora_image_price_360/540`,
  `sora_video_price_per_request(_hd)`, `sora_storage_quota_bytes`,
  `mcp_xml_inject`, `supported_model_scopes`;
- `users`: `sora_storage_quota_bytes`, `sora_storage_used_bytes`;
- the `sora_accounts` and `sora_generations` tables (never had an Ent schema).

The columns and tables stay in the database until migration 149 drops them (a
later release). Every one of them is nullable or has a default, so inserts that
omit them succeed before 149; nothing reads them, so the same binary also runs
after 149 (`TestRetiredPlatformColumnsDualSchema`). An older admin page that
still posts these fields gets a normal response; the fields are ignored.

Settings and configuration:

- The admin settings API no longer returns or writes `sora_client_enabled`,
  `fallback_model_gemini`, `fallback_model_antigravity`,
  `enable_identity_patch` / `identity_patch_prompt` (Antigravity-only) or any
  `sora_s3_*` / `gemini_quota_policy` key. The public settings no longer carry
  `sora_client_enabled`.
- A save from an older admin page that still posts those fields succeeds; the
  fields are ignored. Rows left in the `settings` table are ignored on read and
  are never rewritten; a later migration deletes them.
- `config.yaml` sections and environment variables of the retired platforms
  (`gemini.*`, `sora.*`, `gateway.sora_*`, `gateway.max_account_switches_gemini`,
  `gateway.antigravity_*`, `gateway.gemini_debug_response_headers`,
  `token_refresh.sync_linked_sora_accounts`, `GEMINI_*`,
  `ANTIGRAVITY_OAUTH_CLIENT_SECRET`) are ignored; startup does not fail on them.
  The default `security.url_allowlist.upstream_hosts` no longer lists
  `generativelanguage.googleapis.com` / `cloudcode-pa.googleapis.com`.

Do not add new behavior behind the retired keys.

Route retirement is intentional: dedicated retired-platform endpoints return
`404`, while a request made through a generic gateway route with a legacy group
returns a retired-platform error before account selection or upstream traffic.

## Antigravity re-introduction switches (PR-G1)

Antigravity is being re-introduced as an OAuth passthrough. Everything is off
by default; with every switch off the platform behaves as described above.
Switches are `settings` rows, on only when the value is exactly `"true"`
(absent / anything else / a failed read = off), managed with
`GET/PUT /api/v1/admin/settings/antigravity` (PUT: a JSON object of the four
names below with literal `true`/`false` values; anything else is 400). Each
replica loads them at start (one synchronous read) and every 10 s
(`AntigravitySwitchService`; a failed read logs
`antigravity_switches.refresh_failed` and runs all off). A failed admin GET
does not change the running switches.

**Operator rule: `antigravity_platform_enabled` must stay OFF until the
release carrying migration 149 is done on all three sites** (the 149 release
precondition counts non-deleted antigravity groups and must stay 0).

| Key | Effect when on |
|---|---|
| `antigravity_platform_enabled` | Antigravity is no longer reported as retired; admins may create antigravity **groups** and edit them. No group can be moved to or from antigravity. Accounts stay closed (the OAuth flow of PR-G2 adds them). |
| `antigravity_user_visible_enabled` | Users see and may bind antigravity groups (API key create/update, available groups, hosted group list); admins may bind keys/users to them (key group change, group replacement). Needs the platform switch. |
| `antigravity_scheduling_enabled` | Antigravity scheduler buckets are built and marked accounts are passed to the background token refresh (needs the platform switch). Turning it on does **not** proactively rebuild buckets: they are built on first read (when the scheduler database fallback is enabled), on the next group or account change event, or by the next full rebuild. PR-G3 adds a proactive rebuild before any traffic. |
| `antigravity_gateway_enabled` | Reserved for the dedicated entry of PR-G3; no effect yet. |

Antigravity groups are owner self-use only: `market_tier` and
`hosted_usage_enabled` (hosted metering) are refused on create and update
with 400 `ANTIGRAVITY_GROUP_SELF_USE_ONLY` (checked first in
`Group.ValidateHostedUsage` / `Group.ValidateMarketTier`, which every group
write path runs). Anthropic/OpenAI groups keep their existing rules.

The repository group guard reads `antigravity_platform_enabled` from the
database right before inserting an antigravity group (no process cache). The
read is not locked against the insert; on this single-admin site that window
is accepted.

Only accounts whose credentials carry `"agy_v2": true` (a JSON boolean, set by
the PR-G2 flow) can ever be scheduled or refreshed. Rows without it are
archived: excluded in SQL from `ListActive` and every platform-filtered
scheduling query, and refused by the snapshot and refresh predicate
(`domain.IsAntigravityAccountUsable`). Existing Claude/OpenAI paths
(`IsSupportedPlatform`, `Account.IsSchedulable`, `SchedulerSnapshotService.GetAccount`,
the gateway routes) never accept antigravity, marked or not, whatever the
switches say: an antigravity group on those routes gets 410 while retired and
400 `platform_unsupported` once the platform switch is on. `/v1/models`
aggregates `model_mapping` only from anthropic/openai accounts. The
owner-facing hosted account list never shows antigravity accounts (excluded
in the query); admin listings still show every row.
