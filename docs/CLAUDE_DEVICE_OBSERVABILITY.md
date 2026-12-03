# Claude Code device information

The admin user's Claude Code device list returns `client_hints` with the last
non-empty inbound `user_agent`, `os`, `arch`, `runtime`, `runtime_version`, and
`sdk_version` values. These come from User-Agent and the corresponding
X-Stainless headers before account-specific rewriting. Missing headers preserve
previously observed values. They are client-reported display information, not
verified hardware identifiers, and do not affect device identity or admission.

Migration 099 adds a JSONB column to the existing SQL-managed device table;
there is no Ent schema for this table. Historical rows start with empty hints
and are populated when the device is next seen. Reactivation preserves captured
fields and merges newly reported values. The admin UI shows missing values as
an em dash.

Bounded carpool recorded and overflow devices return `last_owner`, an
authenticated request snapshot containing user ID, username, email, Key ID and
Key name. The UI labels it “Last user” / “Last Key”: a device can use different
Keys or users, and the latest known identity replaces the entire snapshot.
Names describe the request-time identity; later renames are reflected on a
subsequent request after authentication cache refresh. Raw Keys and authorization
headers are never copied into these display records. Authentication cache
snapshots preserve Key name and user email so cached authentication retains the
same display information as uncached authentication.

Existing Redis records remain readable without an owner. Their ownership is
populated on a subsequent authenticated request. Unlimited carpool retains its
existing behavior of not collecting new device registry entries.

## Device platform observation (observe-only, Server #243)

Purpose: surface a Claude Code device id (`metadata.user_id.device_id`, a random
64-hex value stored in the client's `~/.claude.json` and therefore copyable)
that shows up on different platforms or under different SAIAI users. It never
blocks, alerts, rewrites, or delays a request; queue-full, cap and Redis errors
only increment per-process counters (returned as `stats` by the admin API).

Where: every Anthropic OAuth / setup-token request in `prepareOAuthRequestIdentity`
(all four modes, Messages and count_tokens) after the original user id parses,
plus the count_tokens auxiliary early return when a valid device id is present.
Observed once per inbound request (failover does not double count). Admin
account tests, scheduled tests and the models catalog are out of scope.

Platform sample:
- family + arch from `X-Stainless-Os` / `X-Stainless-Arch` (every request);
  `Platform:` in the `# Environment` section cross-checks the family, and a
  conflict makes that dimension unknown.
- major version from the `# Environment` section's `OS Version:` line, present
  only on main-conversation requests (not subagent, background Haiku or
  count_tokens).
- Where the section is (Server #283): Claude Code ≥ 2.1.321 (captured
  2026-12-02 with `tools/cc-request-capture`) no longer puts it in top-level
  `system`; it is a `messages` entry `{"role":"system","content": string |
  [{type:"text",text}]}` appended after every user turn. The parser reads the
  LAST complete section in `messages` first and the top-level `system` only
  when `messages` has none (older releases). Before #283 only `system` was
  read, so almost no majors were recorded (2 devices on saiai.top 12-02).
- A section is a sample only when Platform and OS Version are both present,
  non-empty, not repeated with another value, and agree with each other;
  fields are never combined across texts or messages. A section that was
  found but is unusable (conflict, partial, empty value, over-long line, line
  cap) is never skipped in favour of an older one. Captured shapes (2026-11-20): `Darwin 24.3.0` (macOS 15.3.1),
  `Windows 11 Pro 10.0.26200`, `Linux 7.0.0-43-generic`.
  - macOS: Darwin 19→10.15, 20–24→11–15; from Darwin 25 the macOS major is Darwin + 1 (25→26, 27→28) up to Darwin 60; other values unknown.
  - Windows: NT build from `10.0.<build>`, ≥22000→11, 10240–21999→10; the
    product-name text is ignored (older runtimes report Win11 as "Windows 10").
  - Linux: no major (the line is the kernel, not the distribution version).
- One scan budget per request shared by `messages` and `system`: 1,024
  message slots (from the end), 64 text blocks, 512 KiB of text, 64 lines per
  section, 512 B per line; blocks are not concatenated. Parsed once per
  inbound request and shared by observation, grouping and every failover
  attempt. Owner = authenticated API key; only user id and key id are
  stored, usernames and emails are resolved when an admin reads the list.

Reasons (all listed; the UI shows the first three by default):
`cross_family` (two known families within 24 h), `version_alternation`
(an older major reappears after a newer one; same-millisecond ties count),
`cross_user` (≥2 user ids in 30 days), `arch_only` (same family, several
arches — Rosetta / ARM emulation), `sequential_upgrade` (old major's last seen
before the new one's first seen). Unknown values never create a difference.
Docker mounting the same `~/.claude`, Rosetta and OS upgrades are legitimate
causes.

Storage (per site Redis, prefix `claude_device_platform_v1:`; one Lua script per
observation, Redis `TIME` for pruning, caps, the daily-counter day and TTLs):
- `dev:<sha256>` hash: display prefix (first 8 hex), per family|arch and
  family|major first/last (ms event time, min/max merge), up to 20 users with
  `ut` truncation flag, per-reason last_matched. TTL 30 days.
- `tracked` / `flagged` zsets with key TTL 31 days refreshed per write.
- Caps: 20,000 tracked devices per site, ≤50 new devices per user per UTC day,
  requests without an API key owner cannot add new devices. When a cap is hit
  only new devices are dropped; existing ones keep updating.
- Measured size: ~250 B (one user) to ~2 KB (max platforms, 20 users) per device.
- Retention promise: the list shows devices flagged in the last 30 days; every
  key expires. After a site stops observing entirely, index members can linger
  up to ~61 days (bounded by the cap).
- Local dedupe (5 min, per process) applies only to samples without a known
  major, so alternations seen through different replicas are not lost; the
  request path uses `TryLock` and never waits.

Admin: `GET /api/v1/admin/claude-device-platform/flagged?limit=&cursor=&reasons=`
(limit ≤100, cursor paging over a live view), UI `/admin/claude-devices`.
Data is per site; the three sites do not share it. Repository Redis tests run
only with `SAIAI_TEST_CARPOOL_REDIS_SOCKET` set (CI skips them, like the carpool
tests).

## Carpool upstream device grouping (opt-in, Server #283)

Switch: `account.extra.claude_oauth_carpool_group_device_ids` (default off).
Only for carpool accounts with a finite device limit (create/update/bulk
reject it with `CARPOOL_GROUP_DEVICE_IDS_REQUIRE_DEVICE_LIMIT`; at runtime
unlimited always wins). Account edit dialog → carpool section.

Effect: the `device_id` inside upstream `metadata.user_id` becomes
`HMAC(secret, account, family|major|arch)` instead of the per-device
`HMAC(secret, account, original device id)`. Per account, never shared across
accounts. Device slots, cycle admissions, market owner/buyer classes, session
id derivation and all headers (UA, X-Stainless-*, anthropic-beta) and the body
`cc_version`/`cch` are unchanged and still per request. Accepted cost: one
group id carries several Claude Code versions across requests (user decision:
version is not a group key).

Group key: macOS = major (14/15/26) + arch, Windows = 10/11 + arch, Linux =
arch only. Platform state per real device lives in its carpool record
(`claude_carpool_recorded_v1:<account>`, fields `platform_family/arch/major/
source/self_at`), written only inside the admission WATCH transaction:
- writes need both X-Stainless headers valid and no unusable section; anything
  else leaves the state untouched ("undecided" is not "decided empty");
- `self`: a complete self-report (Redis `TIME` ms in `platform_self_at`);
- first decision without a self-report: borrow the major of the same
  account's admitted `self` record of the same family|arch with the latest
  `platform_self_at` (tie: smallest device key) → `borrowed`, else `none`
  (empty major). Borrowed/none stay fixed until the device self-reports;
  borrowed/none records are never candidates; a full reject never scans;
- an explicit family/arch change (both headers) re-decides once;
- a device with no decided state falls back to the per-device id (one WARN per
  hour per process counts these).

Admin device list shows the group key, source and the derived upstream id
(derived from the current config, not observed). Switching the switch clears
no cache; off → per-device ids again.

Pilot check: Redis read-only `HVALS claude_carpool_recorded_v1:<account>` and
count `platform_source` / group keys (values contain `last_owner` emails —
aggregate locally, print counts only).

Environment rewrite (group `claude_environment_mode`) was extended to the same
`messages` system entries in #283: every history copy is rewritten the same
way (turn N and N+1 share a byte-identical prefix), only `type=="text"` blocks
change, and `remove` never deletes a whole message (falls back to `rewrite`
when the message would be left without text). No group enabled it on any site
as of 2026-12-02.
