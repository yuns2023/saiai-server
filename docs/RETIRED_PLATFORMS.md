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

The platform string values, existing database columns, Ent fields, migrations,
pricing fields, and historical response fields are intentionally retained. They
are data-compatibility artifacts, not supported runtime capabilities. Removing
them requires a separate data-retention review, backup plan, and schema migration.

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
