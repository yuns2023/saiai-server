# Hosted sharing market (P3a: owners sell their hosted accounts in price tiers)

An owner of a hosted Anthropic **setup-token carpool** account switches it
between two exclusive modes: **共享 (shared)** — listed in a **price tier**
(a group the admin marked with `market_tier`) and used by buyers only — and
**自用 (self-use)** — not on the market. Buyers use API keys bound to the
tier group and pay the tier's ordinary price. The admin gives each tier and
each account a **plan** (套餐, e.g. `pro` / `max` / `ultra`); an account
may be shared only in tiers of its own plan. There are no owner
reservations: a shared account serves buyers with its whole capacity, and
the owner's own hosted Key does not use it until the owner switches back.
For each sale the owner earns

```text
owner_earning = trunc(charged_amount × (1 − market_platform_cut_rate), 10)
platform_amount = charged_amount − owner_earning
```

where `charged_amount` is the buyer's actual balance change (balance before
minus balance after, read in the row lock of the deduction). The default cut
is 20 % (`market_platform_cut_rate` = 0.2). Earnings stay **frozen** for
`market_earning_freeze_days` (default 7), then become **available** and the
owner can convert them into their ordinary balance. Converted earnings are
ordinary balance in every respect: they pay for usage and can buy redeem
codes for other people ([USER_REDEEM_CODE_PURCHASE.md](USER_REDEEM_CODE_PURCHASE.md));
the site accepts that this works as an indirect payout. There is no
withdrawal.

The feature is generic and **off by default** (`market_enabled` = false).
The pilot site is ccyou.dev: the owner UI is on frontend-aog `/hosted`; the
classic console has the admin pages (tier switch, 共享设置, 共享收益,
settings section 共享市场). OpenAI accounts and saiai.top user pages are not
part of P3a. Free pricing (B, ask tiers: owners set their ask, buyers set a
cap) has its schema and rules since migration 139
([BE1](#free-pricing-b--schema-and-adminownerkey-rules-be1)) and its
selection, locked-price admission and billing since BE2
([BE2](#free-pricing-b--selection-locked-quote-and-billing-be2)); it sells
only while `market_free_pricing_enabled` is on.

Code: Server #230 (schema, listing lifecycle, migration 134), #232
(selection, reservations, final admission), #233 (atomic settlement, earnings
wallet, reconcile, migration 135), #234 (UI), #246 (removed the
share caps, allows zero user rate overrides on tiers, migration 136; see
Quota and Price under [Buyer and dispatch](#buyer-and-dispatch)), and the
共享/自用 revision (plans, owner toggle with cooldown, no reservations, no
owner path on shared accounts, migration 138). Design:
`merry-rolling-ladybug-p3-design.md` (sections R1/R2 override the body) and
`zippy-popping-dolphin.md` (part A).
Builds on [HOSTED_SELF_ONBOARD.md](HOSTED_SELF_ONBOARD.md) (P2c owner groups)
and the P2b settlement events (migration 131).

## Rules that never change

- **Settlement is atomic with the charge.** A buyer-path sale writes its
  `shared_sale` settlement event and the owner's accrue entry in the same
  transaction as the balance deduction. If that cannot be written, the whole
  charge rolls back; there is no best-effort or shadow fallback.
- **Earnings follow the admission, not the current account row.** Every
  buyer-path request records an immutable `market_admissions` row (owner,
  owner version, listing version, buyer, key, request id) before the first
  upstream send. Settlement pays the owner named by that row, even if the
  owner was cleared or the account was deleted afterwards.
- **No buyer identity reaches the owner.** The owner ledger shows amount,
  status, account, model and (ask tiers) the sale's locked ask, never the
  buyer, key, request id, the buyer's cap or the charged amount.
- **Self purchase earns nothing.** An owner buying from their own listing is
  charged normally; the event records `earning_zero_reason = self_purchase`.
- **Shared and self-use are exclusive.** A listed account never serves its
  owner's hosted group (no owner path, no reservations); a self-use account
  is not on the market. A stale "listed" view never blocks self-use: the
  database decides.
- **The switch stops new sales only.** With `market_enabled` off no new
  buyer admission passes and owners cannot list; requests already admitted
  settle normally, and earnings stay visible and convertible.

## Roles and flows

### Admin

1. **Mark a tier and its plan.** Group form → 共享档位 + 套餐 (`market_tier`
   and `market_plan` on `POST /api/v1/admin/groups` /
   `PUT /api/v1/admin/groups/:id`). A tier must
   be a standard (balance-charged) anthropic group, not hosted, with
   `rate_multiplier` > 0. It may not have its own `claude_code_only` or
   invalid-request fallback, and no other group's fallback may point into it
   (saving, promoting and every runtime hop are checked). Smart switch may
   enter a tier; the sale is then priced at the tier. A user rate override
   on a tier may be 0 (free self-use, for example the admin's own key): that
   user's price is then zero, so their requests never use a listed account
   and only the tier's platform accounts serve them (see Price under
   [Buyer and dispatch](#buyer-and-dispatch)).
   Negative overrides on a tier are refused (`MARKET_TIER_RATE_OVERRIDE`).
   Tiers may be exclusive or public, like any group; buyers bind keys to
   them as usual.
   `market_plan` is a slug `^[a-z0-9][a-z0-9_-]{0,31}$` (`MARKET_PLAN_INVALID`
   otherwise; never trimmed, whitespace is invalid), only on a tier
   (`MARKET_PLAN_REQUIRES_TIER`). On update the field is optional: absent
   keeps the stored plan (the save does not write the column at all, so a
   save from a stale form never reverts another admin's plan change),
   `null` or `""` clears it.
   Demoting a tier clears its plan (and unlists, see below). A tier without a
   plan sells nothing. Changing a tier's plan unlists every listing selected
   there whose plan no longer matches (event `group_replanned`, same
   semantics as a demotion). The plan is shown to admins only.
2. **Give an account its plan.** Either when approving a self-onboard
   application (`market_plan` on `POST /api/v1/admin/hosted-applications/:id/approve`;
   the approval transaction then creates the listing in 自用 state) or later
   with 共享设置 (`PUT /api/v1/admin/accounts/:id/market-listing`
   `{"plan":"max"}`). The plan must be a slug (`MARKET_PLAN_INVALID`) that
   names at least one live, active tier (`MARKET_PLAN_UNKNOWN`). The account
   needs an owner
   (`MARKET_ACCOUNT_NO_OWNER`) and must be eligible: anthropic setup-token,
   carpool mode with a finite device limit, no account-level `max_sessions`
   (and, to be listed, a finite concurrency and for a self-onboarded account
   a live, active proxy). The allowed tiers are always derived from the plan:
   the live, active tiers of that plan (`allowed_group_ids` is no longer a
   permission; the column only mirrors the selected tier). If the selected
   tier no longer matches a new plan, the account is unlisted at once like a
   deleted tier (an inactive tier of the same plan still matches). On a
   revoked listing the PUT re-grants. Legacy fields (`allowed_group_ids`,
   `reserved_*`) in the body are ignored. Existing accounts are not
   backfilled automatically: an admin sets their plan. An account that is
   already an admin member of a tier cannot be listed there
   (`MARKET_ADMIN_MEMBERSHIP_CONFLICT`), and admin binding paths never
   overwrite a market membership (`MARKET_MEMBERSHIP_CONFLICT`).
3. **Revoke.** 撤销共享 (`DELETE …/market-listing`): status `revoked`,
   plan and selection removed, market membership removed, history kept.
   Only an explicit admin PUT grants sharing again.
4. **Reverse frozen earnings.** `/admin/market-earnings` → 冲正冻结收益
   (`POST /api/v1/admin/market/earnings/reverse`), by owner and/or account,
   with the overview's `as_of` as cutoff. Only still-frozen, unreversed
   accrues are reversed; available earnings are never clawed back. See
   [Money semantics](#money-semantics).

Every listing change (owner or admin) runs in one transaction under the
account row lock, increments the listing `version`, appends a row to
`account_market_listing_events` (time = `clock_timestamp()` after the
locks) and writes the scheduler outbox. These also unlist (status
`unlisted`, plan kept): clearing the owner, the owner's withdrawal request
(action `owner_withdraw`), deleting, demoting or re-planning the tier the
account sells into. **Pause keeps the mode**: a paused account serves nobody
(scheduling, the final admission and sticky bindings all check the pause)
and resume only clears the pause, so whatever happened meanwhile (revoke,
deleted or re-planned tier, owner switch) stays as it is. Assigning an owner
never lists. Deleting the account revokes.

### Owner (ccyou.dev `/hosted` → 共享 / 自用)

- `GET /api/v1/hosted/owned-accounts/:id/market` shows `status`
  (`not_configured`, `unlisted`, `listed`, `revoked`), `mode` (`shared` ⇔
  status listed, else `self_use`), `plan`, the tiers of the plan
  (name, rate, `plan`, `available`, `admin_member`), `cooldown_hours`,
  `next_switch_at` (database time, rounded up to the second; null = may switch
  now; also null while the market is off and the account is shared, because
  the take-back is allowed then), `upstream_windows` (the account's upstream
  windows, the same objects as the owned-accounts list: `five_hour`,
  `seven_day` and, when sampled, the per-model weekly windows, which the UI
  ignores; empty without a sample),
  `unavailable_reasons`, `can_list` (may switch to 共享 now) and `can_unlist`
  (may switch back to 自用 now). Only the current owner of a live account sees
  it; anyone else gets 404 `HOSTED_ACCOUNT_NOT_FOUND`.
- `PUT … {"listed": true}` switches to 共享 (without `group_id` the plan's
  only listable tier is used — tiers the account is an admin member of do
  not count; with several, 400 `MARKET_TIER_REQUIRED`; with none,
  `MARKET_ADMIN_MEMBERSHIP_CONFLICT`), `{"listed": false}` back to 自用.
  Listing needs the switch on.
- **Cooldown.** At most one effective switch per
  `market_mode_switch_cooldown_hours` (default 24), measured in database
  time from the last `owner_list` / `owner_unlist` / `owner_switch` event.
  A request for the current state (same tier) is an idempotent 200 and uses
  no cooldown. Admin revoke / re-grant, owner cleared, tier deleted, demoted
  or re-planned and the withdrawal unlist neither count nor reset it. A
  smaller setting (or 0) applies at once (it is read after the account
  lock); reaching the boundary exactly is allowed. A request for the state
  the account is already shared in is answered 200 before any other check
  (also with the switch off or the tier inactive). While `market_enabled` is
  off, switching back to 自用 is always allowed (it still counts as a
  switch). Inside the cooldown:
  429 `MARKET_SWITCH_COOLDOWN`, `Retry-After: <seconds>`,
  `metadata.next_switch_at` (RFC3339).
- Reason codes: `market_disabled`, `not_configured`, `no_plan`,
  `no_allowed_tier`, `switch_cooldown`, `protection_invalid` (the account has
  no finite concurrency), `platform_not_anthropic`, `not_setup_token`,
  `not_carpool`, `unlimited_devices`, `max_sessions_enabled`, `no_owner`,
  `owner_paused`, `withdraw_requested`, `proxy_unavailable`,
  `account_inactive`. The UI maps each to plain text, with a generic text for
  unknown codes.
- **Using a shared account through the owner's hosted Key.** When every
  account of the Key's own exclusive hosted group is shared by that user, the
  gateway answers **403 `HOSTED_ACCOUNT_SHARED`** with `x-should-retry:
  false` and no `Retry-After`: 该托管号正在共享中，请在托管页切回「自用」后再使用。
  (A site with client brand settings answers in English; see
  `CLIENT_BRAND_SETTINGS.md`.)
  Normally this is decided before the request waits for anything (user slot,
  queue, account slot), so the HTTP status and header come first even for a
  streaming request: when the last registry poll found every live admin
  account of the Key's group listed and owned by this user (local evidence,
  refreshed with the registry every ~2 s), one database read confirms it and
  that the group still is an owner group of this user. Without that local
  evidence (a group with a self-use account, or a registry that has not
  caught up) nothing is read early. The same read runs where the selection
  is exhausted, only after this owner request saw a candidate refused as
  shared or a listing in progress and no other failure, also if the local
  registry has not caught up. Ops records it as a client-side business
  limit; one WARN line `gateway.hosted_account_shared` per account per hour.
  Device-full, quota exhaustion and database errors keep their existing
  errors. Only when the listing committed while the request waited, or the
  local index was not refreshed yet, and an SSE ping was already flushed,
  the same error arrives as an SSE `error` event (status and headers are
  committed by then).
- Earnings: summary (`frozen`, `available`, `converted_total`, `min_convert`,
  `as_of`), a keyset-paged ledger and 转入余额. Amounts are exact decimal
  strings (up to 10 decimals); the UI never converts them to floats. The cut
  rate and freeze days are not shown to owners.

### Buyer and dispatch

Every candidate account is classified against the group actually scheduled
on (after `claude_code_only` / smart switch) and the authenticated key:

| Class | When | Capacity | Admission row / earnings |
|---|---|---|---|
| **buyer** | the group is a tier and the account is listed in that tier | buyer share (below) | yes / owner earns |
| **owner** | self-use candidate whose "listed" view may be stale: the local view says listed (registry, cached copy, first load missing) but no listing write of this process is in progress, the group is an **owner group** of the user (below), the user is the current owner, the account is an admin member, and the billed key is the user's key of that group. The database must confirm it is **not listed** (else `shared`) | the account's own capacity, owner device class | no / none (owner pays the hosted fee) |
| **platform** | the group is a tier and the account is an admin member with no owner and not listed | the account's own capacity | no / platform keeps all |
| **excluded** | any other combination involving a listed account: other groups, ungrouped, Simple mode, unresolvable group, pinned-mode accounts in a tier, any path without a final admission (count_tokens, Ops retries, other handlers) | never selected | — |

An account that is neither on the market nor in a tier takes exactly the old
code path (self-use accounts the registry knows as unlisted included). An
owner buying through a tier key is a buyer (`self_purchase`), not the owner
path. A listing write still running in this process (before its commit the
database still says unlisted) makes the owner path avoid the account, at
selection and again in the owner admission and at every send. Every
selection path (load-aware layers, direct sticky hit, fresh-copy re-check,
wait plan after an initial-serial release) carries the owner class; when
the bucket copy looked listed and the fresh copy does not, the request keeps
the owner check for the fresh copy. A plain attempt that meets a listed view
at the dispatch boundary is upgraded to an owner attempt in the owner's
group (elsewhere it reselects). A same-account resend of an owner attempt
(retry after an upstream error) confirms the owner admission in the database
again.

**Owner group.** Checked in the database on the admission snapshot: the
group is live, active, Anthropic, standard, hosted usage on, exclusive, not
a tier, with a finite fee rate ≥ 0; the owner has a `user_allowed_groups`
row and no other user has one; `hosted_owner_groups` does not map it to
another user; every live member account (any source) is owned by the owner
(an ownerless platform account fails). P2c groups (mapped by self-onboard
approval) qualify, and so does an exclusive hosted group an admin builds for
an admin-assigned (P1) owner: allow only the owner, put only that owner's
accounts in it, and the owner's key of that group uses the listed account
through the owner path. An owner may have several such groups, each with its own fee rate. The check
runs before the owner device registration (a refused candidate registers
no device and uses no cycle admission) and again before the first send,
together with "not listed"; a refusal or DB error fails over and is never
downgraded to another path. A refusal because the sharing mode or listing
changed (owner path `shared`, buyer `not_listed`, `listing_changed`,
`plan_mismatch`, …) reselects without the account and never switches a
bound session to cache-read billing (the cache is rebuilt at the normal
price), does not count as an account switch (each such account is excluded
for the rest of the request, also across the 503 same-account backoff), and
never replaces an earlier real failure as the error the client gets. The
invalidating reasons are `shared`, `listing_pending`, `not_listed`,
`not_market_member`, `listing_changed`, `plan_mismatch`, `owner_changed`,
`owner_version`, `market_disabled`, `not_priced` (also the repricing just
before the admission) and `group_inactive` (tier gone or inactive); every
other refusal (account health, allowlists, capacity, device policy) and
database errors keep the generic failover. After a 503 backoff, a second
exhausted selection without any new attempt ends the request with the last
real error. A plain attempt that sees a listed view later in Forward (at the
identity step or right before a send) gets the same treatment as at the
gate: an owner attempt checked in the database in the owner's group, a
reselect elsewhere.

**Final admission.** After the device check and pricing, before the first
upstream send, a buyer attempt runs one REPEATABLE READ transaction that
share-locks the listing row and re-checks everything on one snapshot: switch
on, market membership, listing still listed in this tier with the same
version, same owner and owner version, owner user active, account eligible
and schedulable (status, expiry, rate limit, overload, pause/withdraw,
proxy), the tier's plan equal to the listing's plan, same concurrency and
device policy, the trusted-user
and key allowlists, the billed key group = the tier, and a positive
effective rate (the buyer's user rate override on the tier if there is one,
else the tier rate) and model rate factor. It then inserts the
`market_admissions` row. Owner and platform attempts run the same reads
without writing a row. Any refusal fails over before upstream work; a DB
error or unknown commit is confirmed by attempt id or the candidate is
dropped. A cancelled request never sends after its admission.

**Concurrency (no reservations).** `concurrency:account:{id}` stays the
total set; buyer leases are also members of `concurrency:account_buyer:{id}`
(bookkeeping for the final admission's "lease still held" check). A buyer
gets a slot while `total < C` (the buyer cap is C itself; stored
`reserved_*` values are never read, also not from old rows or snapshots).
Buyer leases are renewed in both sets and must still be held right before
the first send.

**Device registry (unchanged rules, one limit for the whole account).**
Inside the existing device-registry WATCH transaction a new device needs
`devices < L` (the admin's device limit) and, with a cycle budget, an unused
cycle admission; idle eviction is unchanged. Records carry a class (owner /
buyer; records from before the market have none) for bookkeeping only. An
existing record is reused by either class without a new admission — for
example the owner buying from the machine registered while the account was
self-use. An unidentified device or a registry error makes the buyer
candidate fail over; on the owner path a registry error fails open (see
limitations). Acceptance case: L = 1, the cycle admission used, an existing
owner record → after listing the same device passes on the buyer path, a new
device is refused.

**Quota (no share caps).** No usage quota is reserved for the owner: a
listed, otherwise eligible account sells as soon as it is listed, and its
5h/7d quota is shared by the owner and the buyers. When the quota is used
up, upstream answers 429 and the ordinary rate-limit handling takes the
account out of scheduling until the reset, for buyers and owner alike, like
any platform account. (P3a first shipped 5h/7d share caps and a usage-sample freshness gate;
they were removed. The columns `cap_5h_pct`, `cap_7d_pct` and
`sample_max_age_minutes` of `account_market_listings` and
`account_market_listing_events` stay in the schema, unused, so the previous
binary still works after a rollback; the server no longer reads or sets
them: new listings take the column defaults, history rows copy the row.
The old Redis keys `market:usage_obs:{account}` are no longer written and
expire on their own, at most 8 days after their last write.)

**Price.** Before dispatch the buyer candidate needs a positive price: model
as the setup-token account sends it, positive input/output price, effective
group rate (user override included), model factor and user discount of the
billed key ([BILLING_FACTORS.md](BILLING_FACTORS.md)). A zero or missing price
excludes buyer candidates; platform candidates remain. The final admission
re-reads the buyer's user rate override and the tier's rates in its own
snapshot, so an override set to 0 while the request waited (or hidden by the
gateway's user-rate cache) refuses the sale before any upstream send. This
is why a zero override on a tier is safe: a request whose override is 0 in
the admission snapshot is never sent to a listed account, writes no
admission and no `shared_sale` event, and the owner earns nothing from it;
the tier's platform accounts serve it. Admins do not need to unlist anything
before setting a zero override (optional). See the limitation on the cache
window below.

**count_tokens in a tier** uses platform accounts only (anthropic, not
Bedrock, not pinned), each re-checked in the database, with no Messages
sticky read or write. No such account configured → `404 not_found_error`;
configured but none available now → `503 api_error` ("Service temporarily
unavailable"). A listed account never serves count_tokens, not even for its
owner. Measured with Claude Code 2.1.326: on 404 or 503 `/context` falls back
to a local estimate with no error shown; 404 is not retried, 503 is retried
once per call.

### Admin account list and the hosted-group owner prompt

Server #278 / #280 (12-01).

- **Listing tag.** Admin account payloads carry `market_listing`:
  `{group_id, status: "listed", ask_rate: string | null}` while the account
  is listed, else null (no owner or version fields; admin projections
  only). The classic 账号管理 groups column shows it as a read-only tag
  (例 `Pro/Standard · 共享 0.04`; a fixed tier shows `· 共享`) next to the
  admin bindings, which are still the only groups in `group_ids` and in the
  edit / copy / bulk forms — a listing is managed in 共享设置 only. After a
  共享设置 save the row is re-read (the whole page when a group filter is
  set), and list polls issued before the save are dropped.
- **Owner prompt.** When the final admin bindings of a saved account that
  has no owner contain exactly one user's hosted group (the group projection
  carries `hosted_owner_user_id` / `hosted_owner_email` from
  `hosted_owner_groups`, `hosted_owner_loaded=false` when that lookup
  failed), the create / edit form asks 设为号主 / 只绑定分组. Two owners'
  groups, an existing other owner, an unloaded group list or mapping, or
  unknown default bindings only warn. Each submit carries its own snapshot
  (groups, platform, type, choice) through the channel check, OAuth step 2
  and every create of a batch; a check whose snapshot no longer matches the
  form is dropped. The account is saved first; then
  `PUT /admin/accounts/:id/owner` with `expect_hosted_group_id` runs per
  created id; a failure keeps the saved account and only the owner step can
  be retried; a timeout / 408 / 5xx re-reads (already that owner =
  success).
- **Guard.** With `expect_hosted_group_id`, after the account row lock
  (`FOR NO KEY UPDATE`) the mapping of ALL the account's live
  (`groups.deleted_at IS NULL`) `source='admin'` bindings must be exactly
  `{(G, X)}` (ordinary groups may coexist), locked `FOR SHARE` in the order
  mapping → group → binding; otherwise 409 `HOSTED_GROUP_OWNER_MISMATCH`
  with no owner change and no event. Then the usual ownership-history
  rules apply. Without the parameter the endpoint behaves as before.
- **Binding writers lock the account first.** `BindGroups`, `AddToGroup`
  and `BindAccountsToGroup` (group copy; account rows in id order) take the
  account row lock before writing `account_groups`, so the guard's verdict
  cannot change before it commits.
- **Release condition.** Old and new Server binaries must not serve admin
  traffic at the same time (an old binary ignores `expect_hosted_group_id`
  and does not take these locks). ccyou.dev swaps a single container; after
  a rollback, reload open admin pages.
- **Known limitations.** Group copy's id-ordered account locks can deadlock
  with the existing multi-row `UPDATE … WHERE id = ANY(...)` writers
  (last-used flush, bulk edit); Postgres aborts one side and the operation
  can be retried. `AddToGroup`'s lock is a no-op for an id that does not
  exist yet. With the owner filter set, the admin list matches the group
  filter only against admin bindings (pre-existing).

## Settings (系统设置 → 共享市场)

`GET/PUT /api/v1/admin/settings` (flat keys). A PUT writes only the market
keys present in the request, so a stale tab cannot write old market values
back. An out-of-range value returns 400; a missing or invalid stored value
reads as its default; an explicit 0 is kept wherever 0 is in range.

| Setting | Default | Allowed | Meaning |
|---|---|---|---|
| `market_enabled` | `false` | boolean | Master switch: listing and new buyer admissions (taking an account back is always allowed) |
| `market_platform_cut_rate` | 0.2 | 0–1, ≤ 4 decimals | Platform share of `charged_amount`; read inside the billing transaction |
| `market_earning_freeze_days` | 7 | 0–90 | Frozen period; snapshotted per sale as `earning_available_at` (changing it does not move existing entries) |
| `market_min_convert_usd` | 1 | 0.01–10000, ≤ 2 decimals | Smallest conversion; checked at conversion time |
| `market_mode_switch_cooldown_hours` | 24 | 0–168 | Minimum time between two effective owner switches 共享 ↔ 自用 (0 = none) |
| `market_free_pricing_enabled` | `false` | boolean | Free pricing (B): owners may list into ask tiers and change their ask, and new ask-tier admissions pass (re-read in every admission snapshot). Turn on only after the go-live checks of [BE2](#free-pricing-b--selection-locked-quote-and-billing-be2) |
| `market_ask_change_min_interval_minutes` | 60 | 0–1440 | Minimum time between two ask changes of a listing, from the event that set the current ask (0 = none) |

The reservation defaults `market_default_reserved_concurrency`,
`market_default_reserved_devices` and `market_default_reserved_admissions`
were removed (reservations are always 0), like the earlier
`market_default_cap_5h_pct`, `market_default_cap_7d_pct` and
`market_default_sample_max_age_minutes`: stored values are ignored, and a
request that still sends them is not an error.

## API

All under the standard `{code, message, data}` envelope. Owner endpoints
require a signed-in user and act only on that user; admin endpoints require
an admin.

| Method | Path | Auth | Purpose |
|---|---|---|---|
| GET | `/api/v1/hosted/owned-accounts/:id/market` | owner | Mode, plan, tiers, cooldown, upstream windows, reasons |
| PUT | `/api/v1/hosted/owned-accounts/:id/market` | owner | `{listed:true, group_id?}` 共享; `{listed:false}` 自用 |
| GET | `/api/v1/hosted/earnings` | owner | Frozen / available / converted, `min_convert`, `as_of` |
| GET | `/api/v1/hosted/earnings/entries?cursor=&limit=` | owner | Own ledger, keyset by entry id, limit 1–100 (default 20) |
| GET | `/api/v1/hosted/earnings/daily?days=&timezone=` | owner | Own accrue + reverse per local day × account (`days` 1–31, default 30; unknown timezone → server's) |
| POST | `/api/v1/hosted/earnings/convert` | owner | `{amount, request_id (UUID)}` → balance |
| POST / PUT | `/api/v1/admin/groups`, `/api/v1/admin/groups/:id` | admin | `market_tier`, `market_plan` on group create / update |
| POST | `/api/v1/admin/hosted-applications/:id/approve` | admin | optional `market_plan`: the approval creates the listing (自用) |
| GET | `/api/v1/admin/accounts/:id/market-listing` | admin | Listing (`plan`), tiers of the plan, `ineligible_reason` |
| PUT | `/api/v1/admin/accounts/:id/market-listing` | admin | `{plan}` (required); creates, changes the plan or re-grants |
| DELETE | `/api/v1/admin/accounts/:id/market-listing` | admin | Revoke (404 `MARKET_LISTING_NOT_FOUND` if never configured) |
| GET | `/api/v1/admin/market/earnings?owner_user_id=&page=&page_size=` | admin | Per-owner summary + `as_of` |
| GET | `/api/v1/admin/market/earnings/entries?owner_user_id=&cursor=&limit=` | admin | Ledger with settlement / reverse / convert refs and notes |
| POST | `/api/v1/admin/market/earnings/reverse` | admin | `{account_id?, owner_user_id?, as_of, note?}` (≥ 1 scope, note ≤ 500) |
| GET | `/api/v1/admin/market/admissions/:id` | admin | Sale audit by admission id |
| GET | `/api/v1/admin/settlement/reconcile` | admin | Now includes a `market` section |
| GET / PUT | `/api/v1/admin/settings` | admin | `market_*` settings |
| GET | `/api/v1/admin/accounts` (list / detail) | admin | Each account adds `market_listing` (see [Admin account list and the hosted-group owner prompt](#admin-account-list-and-the-hosted-group-owner-prompt)) |
| GET | `/api/v1/admin/groups` | admin | Each group adds `hosted_owner_user_id`, `hosted_owner_email`, `hosted_owner_loaded` |
| PUT | `/api/v1/admin/accounts/:id/owner` | admin | `{owner_user_id, expect_hosted_group_id?}`; with `expect_hosted_group_id` the assignment is guarded (409 `HOSTED_GROUP_OWNER_MISMATCH`) |

The **sale audit** returns the admission row (with `pricing_mode`,
`ask_rate`, `cap_rate`: the locked quote, admins only), the admission-time
price snapshot (`admission_price`: model, price version, group rate, model
rate, user discount, unit prices and, for ask tiers, `pricing_mode`,
`ask_rate`, `cap_rate`; null if the admission was never billed) and the
settlement (`charged_amount`, `owner_earning`, `platform_amount`,
`platform_cut_rate`, `earning_zero_reason`, `earning_available_at`,
`split_conserved`, and from the usage log `model`, `billing_model`,
`final_price`). The usage-log fields are null when the log is missing or
purged by retention; the event columns are always present.

## Error codes (`reason` in the error body)

| Code | HTTP | Meaning |
|---|---|---|
| `MARKET_DISABLED` | 409 | Listing while `market_enabled` is off |
| `MARKET_ACCOUNT_NO_OWNER` | 409 | Admin allows tiers for an account without an owner |
| `MARKET_ACCOUNT_NOT_ELIGIBLE` | 409 | Account cannot be shared; `metadata.reason` = reason code (`no_plan` included) |
| `MARKET_GROUP_NOT_ALLOWED` | 400 | Owner picked a tier that is not a live, active tier of the account's plan |
| `MARKET_TIER_REQUIRED` | 400 | Owner omitted `group_id` while several tiers match the plan |
| `MARKET_SWITCH_COOLDOWN` | 429 | Owner switch inside the cooldown; `Retry-After`, `metadata.next_switch_at` |
| `HOSTED_GROUP_OWNER_MISMATCH` | 409 | Guarded owner assignment: the account's live admin bindings no longer map to exactly that hosted group of that owner; nothing written |
| `INVALID_EXPECT_HOSTED_GROUP_ID` | 400 | `expect_hosted_group_id` present but not a positive integer, or sent with `owner_user_id: null` |
| `MARKET_PLAN_UNKNOWN` | 400 | Approval / admin sharing settings: a well-formed plan no live, active tier has |
| `MARKET_PLAN_INVALID` | 400 | Group save, approval, admin sharing settings: the plan is not a slug (whitespace included) |
| `MARKET_PLAN_REQUIRES_TIER` | 400 | Group save: a plan on a group that is not a tier |
| `HOSTED_ACCOUNT_SHARED` | 403 | Gateway (Anthropic error `type`): every account of the owner's hosted Key is shared; `x-should-retry: false` |
| `MARKET_ADMIN_MEMBERSHIP_CONFLICT` | 409 | Account is already an admin member of that tier |
| `MARKET_MEMBERSHIP_CONFLICT` | 409 | Admin binding hits a pair the owner listed; revoke first |
| `MARKET_LISTING_REVOKED` | 409 | Owner action on a revoked listing |
| `MARKET_LISTING_NOT_FOUND` | 404 | Admin revoke of a never-configured listing |
| `HOSTED_ACCOUNT_NOT_FOUND` | 404 | Owner endpoint on an account the user does not currently own |
| `INVALID_MARKET_TIER` | 400 | Group cannot be a tier (not standard / hosted / rate ≤ 0 / not anthropic) |
| `MARKET_TIER_FALLBACK` | 400 | A fallback chain would enter or leave a tier |
| `MARKET_TIER_RATE_OVERRIDE` | 400 | Negative user rate override on a tier (0 is allowed) |
| `MARKET_TIER_GUARD_UNAVAILABLE` | 503 | Tier checks could not run |
| `MARKET_EARNING_INVALID_AMOUNT` | 400 | Convert amount not positive or > 2 decimals |
| `MARKET_EARNING_INVALID_REQUEST_ID` | 400 | `request_id` is not a non-nil UUID |
| `MARKET_EARNING_BELOW_MINIMUM` | 400 | Below `market_min_convert_usd` (`metadata.min_convert`) |
| `MARKET_EARNING_INSUFFICIENT` | 409 | More than available (`metadata.available`) |
| `MARKET_EARNING_CONVERT_CONFLICT` | 409 | `request_id` reused with a different amount |
| `BALANCE_OUT_OF_RANGE` | 400 | Resulting balance would overflow |
| `MARKET_EARNING_INVALID_QUERY` | 400 | Bad cursor, limit, owner or admission id |
| `MARKET_EARNING_REVERSE_SCOPE_REQUIRED` | 400 | Reverse without `account_id` or `owner_user_id` |
| `MARKET_EARNING_REVERSE_AS_OF_INVALID` | 400 | `as_of` missing, not RFC3339, or later than server time |
| `MARKET_EARNING_NOTE_TOO_LONG` | 400 | Reverse note over 500 characters |
| `MARKET_EARNING_UNAVAILABLE` | 503 | Earnings service not available |
| `MARKET_EARNING_RECORD_IMMUTABLE` | 400 | Admin tried to delete or expire a `market_earning` balance record |
| `MARKET_ADMISSION_NOT_FOUND` | 404 | Sale audit for an unknown admission id |
| `MARKET_PRICING_IMMUTABLE` | 400 | Group update changes `market_pricing`, demotes an ask tier or clears its plan |
| `MARKET_ASK_RANGE_INVALID` | 400 | Group ask config: not a tier with a plan, a bound missing / not a decimal string / > 4 decimals / ≤ 0, min > max; a range on a fixed group; unknown `market_pricing` |
| `MARKET_ASK_ROUTING_FORBIDDEN` | 400 | Model routing on an ask tier |
| `MARKET_ASK_OVERRIDE_FORBIDDEN` | 400 | Any user rate override (0 included, batch too) on an ask tier |
| `MARKET_ASK_ADMIN_MEMBER_FORBIDDEN` | 400 | Admin binding (account create/update/bulk, copy accounts, group bind) into an ask tier |
| `MARKET_ASK_INVALID` | 400 | Owner ask outside `[min, max]` or off the grid (`metadata.min/max/step`, decimal strings); an ask sent for a fixed tier (no metadata) |
| `MARKET_ASK_CHANGE_TOO_SOON` | 429 | Ask change inside the interval; `Retry-After`, `metadata.next_ask_change_at` (RFC3339) |
| `MARKET_FREE_PRICING_DISABLED` | 400 | Listing into an ask tier or changing the ask while `market_free_pricing_enabled` is off |
| `MARKET_CAP_REQUIRED` | 400 | Key finally bound to an ask tier without `market_max_rate` (user create/update, admin key group change, `ReplaceUserGroup`) |
| `MARKET_CAP_REQUIRED` | 403 | Gateway (Anthropic error `type`): the key is on an ask tier without a cap; before any queue, `x-should-retry: false` |
| `MARKET_NO_SELLER_UNDER_CAP` | 503 | Gateway (Anthropic error `type`): no seller of the ask tier quotes at or below the key's cap; `x-should-retry: false`, no `Retry-After` |
| `MARKET_CAP_BELOW_MIN` | 400 | Cap below the tier's minimum ask (`metadata.min`) |
| `MARKET_CAP_INVALID` | 400 | `market_max_rate` not a positive decimal string with ≤ 4 decimals |
| `MARKET_ASK_SMART_SWITCH_FORBIDDEN` | 400 | Smart switching policy (enabled, or disabled but naming groups) with an ask tier as base or candidate |

## Money semantics

**Atomic `shared_sale` settlement.** The billing command of the served
attempt carries `MarketPath` plus a proof (admission id, attempt id,
request ref, account, group, buyer, key), frozen before the async enqueue.
The usage billing repository picks the market branch before anything else
(also before the shadow event's 3 s low-budget skip) and runs one
transaction: dedup claim → load the admission and compare every proof field
→ balance deduction → `shared_sale` event → guarded accrue. A missing proof,
a field mismatch, an unknown admission or a subscription charge is an
integrity error: the whole charge rolls back with an `ALERT` log and
`market_integrity_errors` is counted. Replays use the unchanged
`(request_id, api_key_id)` dedup: the same command is a no-op; another
admission under the same identity is a conflict. The admission is bound to
its request and key, so it cannot settle twice. The billing transaction
never locks the seller's wallet or user row, so mutual buying cannot
deadlock. Zero-earning reasons: `self_purchase`, `zero_charge`,
`owner_mismatch` (owner version no longer names that owner), `other` (cut
= 1 or an earning below 1e-10); the event is committed without an accrue.
Overdraft: earnings use the full charged amount, so the platform bears the
bad debt of concurrent requests the same balance admitted.

**Pricing promise (accepted pilot limitation, fixed tiers).** In a fixed
tier the admission-time price snapshot decides only whether the account is
sellable and is stored for audit in `usage_settlement_events.admission_price`.
It is not a buyer quote (ask tiers lock their quote, see
[BE2](#free-pricing-b--selection-locked-quote-and-billing-be2)).
The charge follows ordinary pricing at billing time, so a price change
between admission and billing (long streams, worker queue) applies; a change
to 0 settles as `zero_charge`. The split is always conserved on
`charged_amount`.

**Reconcile rule.** `GET /api/v1/admin/settlement/reconcile` → `market`:
summary (sales, charged, earning, platform; accrued, reversed, converted)
and issues `accrue_missing`, `accrue_mismatch`, `accrue_unexpected`,
`split_mismatch`, `reverse_mismatch`, `convert_history_missing`,
`convert_history_orphan`, `admission_without_event`. A snapshot price
different from the final price is **normal**; only
`charged_amount ≠ owner_earning + platform_amount` is a split anomaly. An
admission without an event is `pending` for 10 minutes, then
`undetermined`; it is never paid out automatically (failed candidate
attempts land here too). Only owner-backed sales are covered; platform
sales in a tier write no event.

**Convert.** Idempotent by `(owner, request_id)`: the same id and amount
return the original result (`replayed: true`) even if the money was spent
or the minimum changed since; a different amount is a 409. Then the minimum,
≤ 2 decimals and ≤ available are checked, and one transaction writes the
convert entry, adds the amount to `users.balance` and writes a `redeem_codes`
history row (`type = market_earning`, `status = used`,
`code = MKTEARN-<entry id>`). That row appears in the user's balance history
but is not counted as a real top-up (balance history totals, invite
eligibility). The balance trigger may raise the user's auto level like any
top-up. Available = accrues and reverses with `available_at ≤ t` plus
converts, with `t` taken after the wallet lock.
The frontend stores the pending conversion `{request_id, amount}` in
localStorage per user before sending and replays it unchanged on timeout,
network error or 5xx until a definite answer, also after the dialog closes
or the page is reloaded. Its local read/check/write steps run under a
per-user Web Lock (`ccyou-market-convert-<userId>`), never across the HTTP
call, so two tabs cannot start two conversions. An unreadable record blocks
new conversions until the user clears it.

**Reverse.** `as_of` is a required cutoff, not an idempotency key. A reverse
acts on the scope's earnings that are committed when it runs, recorded at or
before `as_of`, and still frozen and unreversed at its lock time. Every call,
retries included, selects its scope again; a retry does not replay the first
attempt's entry set. Take `as_of` from `GET /api/v1/admin/market/earnings`,
not from the browser clock. By owner affects only that owner; by account can
affect several past owners of the account; give both to touch one owner's
earnings on one account. Each accrue can be reversed once.

## Deployment

**Migrations.**
- `134_market_listings.sql` (one transaction): `groups.market_tier` + CHECK,
  `account_groups.source`, `account_market_listings` + events,
  `market_admissions`, the `shared_sale` columns and four CHECKs on
  `usage_settlement_events` (one ALTER, one scan), `owner_earning_wallets`,
  `owner_earning_entries`, insert-only and tier-guard triggers.
- `135_market_admission_price.sql`: `usage_settlement_events.admission_price`
  JSONB, catalog-only (no default, no CHECK).
- `136_market_tier_allow_zero_override.sql`: `CREATE OR REPLACE FUNCTION`
  of the two tier-guard trigger functions from 134 so that only negative or
  NaN user rate overrides are refused on a tier (0 is allowed). Function
  bodies only: no table, trigger, lock on user tables or scan; safe on the
  large sites.
- `138_market_share_toggle.sql`: nullable `groups.market_plan`,
  `account_market_listings.plan`, `account_market_listing_events.plan`
  (catalog-only), two slug-format CHECKs (one scan each of `groups` and
  `account_market_listings`, both small), `reserved_*` defaults set to 0 and
  existing rows normalized to 0 (no CHECK forcing 0, rollback stays
  possible), `allowed_group_ids` normalized to mirror the selected tier, and
  a partial index on the events for the cooldown lookup.
  Pre-check: `SELECT count(*) FROM groups; SELECT count(*), count(*) FILTER
  (WHERE reserved_concurrency + reserved_devices + reserved_admissions > 0)
  FROM account_market_listings; SELECT count(*) FROM
  account_market_listing_events;` (expect tens to hundreds, a handful and a
  handful); locks: ACCESS EXCLUSIVE on `groups` for the ADD COLUMN / ADD
  CONSTRAINT (lock_timeout 5 s, scan of a small table), ROW EXCLUSIVE on the
  listings for the UPDATE. The previous binary runs against it unchanged (it
  never reads the new columns; its reservation reads see 0).
- `139_market_free_pricing.sql` (free pricing, BE1): see
  [Free pricing](#free-pricing-b--schema-and-adminownerkey-rules-be1) for
  the columns, CHECKs, triggers, pre-check and locks.
- A site still on 131 (ccyou.dev at the time of writing) also applies
  `132_redeem_code_purchases.sql` and `133_hosted_self_onboard.sql` in the
  same upgrade; 133 aborts on duplicate upstream UUIDs, run its pre-check
  from [HOSTED_SELF_ONBOARD.md](HOSTED_SELF_ONBOARD.md) first. A site older
  than 131 creates `usage_settlement_events` in the same run (empty).

Every file sets `lock_timeout = '5s'` and `statement_timeout = '60s'` and
runs in its own transaction. If a lock is not granted within 5 s, that file
rolls back completely, earlier files stay applied, and the server fails to
start; clear the blocker and start again.

**Pre-deploy checks (read-only).**

```sql
SELECT to_regclass('public.usage_settlement_events') IS NOT NULL AS has_events;
SELECT 'usage_settlement_events' AS t, count(*) FROM usage_settlement_events
UNION ALL SELECT 'groups', count(*) FROM groups
UNION ALL SELECT 'account_groups', count(*) FROM account_groups;

-- long transactions and lock waits
SELECT pid, usename, state, now() - xact_start AS xact_age,
       pg_blocking_pids(pid) AS blocked_by, left(query, 80) AS query
  FROM pg_stat_activity
 WHERE datname = current_database()
   AND xact_start IS NOT NULL
   AND (now() - xact_start > interval '30 seconds'
        OR cardinality(pg_blocking_pids(pid)) > 0)
 ORDER BY xact_start;
```

Skip the first count if `has_events` is false. Groups and account groups are
expected in the tens to hundreds; a large `usage_settlement_events` makes
the CHECK scan longer than usual. Do not deploy while a long transaction
touches these tables.

**Single-container drain deploy.** At startup a process removes every slot
member of other processes from the concurrency sets (total and buyer) and
deletes the wait counters. If an old and a new process overlap, the new one
wipes the old one's live leases and the slot limits no longer hold. Deploy
with the switch off: drain and stop the old process, start the new one
(migrations run at its startup), and only then create tiers and listings and
turn the switch on.

**Rollback order.**
1. Set `market_enabled` = false (new buyer admissions stop; the registry
   polls every 2 s). Let in-flight requests finish and settle.
2. Set `market_tier` = false on every tier group. Demotion removes the
   market memberships and unlists the listings; an old binary would treat
   leftover market rows as ordinary memberships.
3. Drain and deploy the old binary. The additive schema, the ledger and the
   admission history stay.

The binary before migration 136 runs against the 136 schema unchanged: it
still reads and writes the kept share-cap columns (with the values stored
there, so its share caps and sample gate apply again: listed accounts sell
only after a fresh observation) and its own save-time check refuses new
zero overrides on a tier. Zero overrides stored on tiers meanwhile need
attention before rolling back: the old binary refuses every save of a tier
group that has one (`MARKET_TIER_RATE_OVERRIDE`), and its final admission
does not re-read the buyer's override, so a stale cached positive rate
could admit such a user to a listed account. Before deploying the old
binary, delete or raise the zero overrides on tiers (or demote the tiers,
step 2, or keep `market_enabled` off). Right after the rollback the old
binary may briefly refuse all sales: the scheduler snapshots in Redis
(`sched:acc:*`) written by the new binary carry listings without
`sample_max_age_minutes`, which the old binary reads as 0 (sample gate
refuses) until it rebuilds the snapshots from the database.

The binary before migration 138 runs against the 138 schema unchanged, with
these differences (keep the switch off when rolling back past it): it reads
`allowed_group_ids` as the permission (new writes keep only the selected
tier there, so owners can re-list only into that tier), it reads the
reservations (all 0 after the migration, so nothing is reserved), pause
unlists again, there is no cooldown, and a listed account again serves its
owner's hosted group through the owner path. Scheduler snapshots written by
this binary carry no `protection` object; the old binary reads that as 0
(no reservation).

**Pre-launch acceptance gates (on the target site, switch on, test
accounts).**
- Stale snapshot write-back: write back an old cached copy of a listed
  account without market fields (as a whole-row `UpdateLastUsed` does) and
  confirm it is never dispatched through an ungrouped or plain group request.
- Ops client retry: with an account bound to a plain group by the admin and
  listed in a tier, an Ops client-mode retry must skip it, and a pinned retry
  must refuse it.
- Also from the plan (共享/自用): with the owner's account shared, buyers
  are served and the owner's hosted Key gets 403 `HOSTED_ACCOUNT_SHARED`;
  a switch back inside the cooldown is refused with the next switch time;
  with the cooldown set to 0 the switch back works at once and the owner's
  registered device is usable immediately;
  a user with a 0 override on the tier is served by a platform account
  only; settlement to the original owner after the owner is cleared; convert/reverse across the maturity instant; count_tokens
  200/404/503 with the pilot's Claude Code version.

## Free pricing (B) — schema and admin/owner/key rules (BE1)

BE1 ships the schema, the admin, owner and key rules; BE2 (next section)
the trading. `market_free_pricing_enabled` defaults to false: owners cannot
list into ask tiers or change asks and no ask-tier admission passes. The
authoritative final admission admits only the buyer class in an ask tier,
judged on the group row of its database snapshot (a platform candidate is
refused with `ask_buyer_only`; none can exist, see below). count_tokens on
an ask tier answers 404 right after the group is resolved. Design:
`zippy-popping-dolphin-b-design.md` (D0, then D1, then D2), contract
`zippy-popping-dolphin-b-contract.md`.

Prices (ask, cap, range bounds) are multipliers of the standard price,
fixed-point `NUMERIC(10,4)`, exchanged as **decimal strings** with at most
4 decimals (`"0.35"`), never floats. Over-precision is refused, never
rounded; a JSON number is refused as malformed.

**Groups.** `market_pricing` is `fixed` (every existing group, the tier's
rate) or `ask`, chosen on create only, for example:

```json
POST /api/v1/admin/groups
{"name": "T1-Pro-Ask", "platform": "anthropic", "rate_multiplier": 1,
 "subscription_type": "standard", "market_tier": true, "market_plan": "pro",
 "market_pricing": "ask", "market_ask_min": "0.3", "market_ask_max": "0.6",
 "market_ask_step": "0.05"}
```

(`rate_multiplier` must be > 0 like on every tier; it is not the price of
an ask tier.) An
ask group is a market tier with a plan and a complete range (min > 0, step
> 0, min ≤ max); a fixed group has no range. The width need not be a
multiple of the step; the allowed asks are min, min + step, … up to max
(max itself only when it lies on that grid). An ask tier cannot be demoted,
lose its plan, change its pricing (delete it and create a new one
instead), use model routing (the internal Claude environment marker in
`model_routing` is not routing), take user rate overrides (any value, 0
and batch writes included; deleting an existing one is allowed) or have
admin-bound accounts (`source = 'admin'`; copy-accounts on create/update is
refused). All of these are database rules (CHECK / triggers) and are
checked by the server first for clear errors. The group DTO (admin and the
base DTO of `/groups/available` and the key's embedded group) carries
`market_pricing` and `market_ask_min/max/step`.

**Range update.** A group update may change any bound; a bound absent from
the request keeps the stored value (a stale form never reverts another
admin's change; the CHECK validates the combination on the locked row).
In the same transaction, with the group row locked, exactly the listings
listed in the tier whose ask is no longer allowed under the full new
predicate (in range and on the grid; a missing ask counts as not allowed)
are unlisted: selection and ask cleared, only their `source='market'`
membership removed, version + 1, event `group_ask_range_changed`, scheduler
outbox. Listings still on the grid keep their version. The demotion
function (which removes every market member) is never used for this.

**Owner.** `PUT /api/v1/hosted/owned-accounts/:id/market`
`{"listed":true,"group_id":3,"ask_rate":"0.35"}`:
- Into an ask tier: needs free pricing on (`MARKET_FREE_PRICING_DISABLED`)
  and a valid ask (`MARKET_ASK_INVALID` with the range). An ask for a fixed
  tier is refused; `"ask_rate": null` or `""` means "no ask". Without
  `group_id`, ask tiers do not count as listable while free pricing is off
  (only ask tiers → `MARKET_FREE_PRICING_DISABLED`).
- Same tier and same ask, or no ask: idempotent 200, answered before any
  limit or switch check.
- Same tier, another ask: an **ask change** — event `owner_set_ask`,
  version + 1, scheduler outbox; membership and devices untouched; it does
  not count toward the 共享/自用 cooldown. At most one per
  `market_ask_change_min_interval_minutes`, measured in database time from
  the event that set the current ask (the listing into the tier, a switch
  into it, or the last ask change): 429 `MARKET_ASK_CHANGE_TOO_SOON`.
- fixed ↔ ask tier: an ordinary switch (`owner_switch`, cooldown applies).
- Taking the account back from an ask tier is always allowed while free
  pricing is off (no cooldown), like a take-back while the market is off.
- Lock order everywhere: account row, then the tier group `FOR SHARE`
  (its range is read under that lock), then the listing row `FOR UPDATE`;
  the range update holds the group `FOR UPDATE`, so an ask change waits for
  it and is judged on the new range.
- The ask is cleared whenever a listing leaves its tier (unlist, revoke,
  tier deleted / demoted / re-planned / re-ranged).

The owner view adds per tier `pricing`, `ask_min`, `ask_max`, `ask_step`
(strings, null for fixed tiers) and `ask_rate` (string, the current ask while
listed in an ask tier), `next_ask_change_at` (database time rounded up, null
= may change now) and `free_pricing_enabled`. Ask tiers stay in
`allowed_tiers` while free pricing is off but do not count as listable
(`no_allowed_tier` when nothing else is). The admin listing view adds
`listing.ask_rate`.

The owner view also carries `owner_share_rate` (1 − the current
`market_platform_cut_rate`, 4 decimals; display only, a sale splits with the
rate read when it settles) and `ask_rank` / `ask_rank_total`: 1 + the
candidates of the same tier with a strictly lower ask (equal asks share a
place) and the candidate count including itself. A candidate is listed with
an ask on a live, active, schedulable account its owner has not paused; both
fields are null unless the owner's own listing is one. No other seller's
price, account or owner is returned, and the rank is not a dispatch order.

The owned-accounts list (`GET /api/v1/hosted/owned-accounts`) labels
current accounts with `application_name` (the owner's own approved
application; for an administrator owner without one, the admin account
name — never for other owners), `upstream_email` (`extra.email_address`) and `market_status`
(the owner's listing status; null = never configured) — always null on past
accounts — and gives every card `last_24h.owner_earning` /
`last_7d.owner_earning`: the owner's accrue + reverse ledger entries of the
account created in the window (decimal string, may be negative).

**Keys.** `market_max_rate` (the cap) on user key create / update
(absent = keep, null or `""` = clear, a value = set) is validated against
the group the key is finally bound to: an ask tier needs a cap
(`MARKET_CAP_REQUIRED`) ≥ the tier's minimum (`MARKET_CAP_BELOW_MIN`); the
cap need not lie on the grid; other groups may store a cap (ignored).
Every save of a key on an ask tier is checked (a raised minimum makes a
stale cap fail with `MARKET_CAP_BELOW_MIN`). Promise: the check uses the
group as read at save time; `ReplaceUserGroup` share-locks the target group
for the move. A range change racing a single key save may leave a cap
below the new minimum, which only means no seller qualifies for that key
(the ask ≤ cap rule of the final admission is the hard guarantee). The
admin key group change (`PUT /api/v1/admin/api-keys/:id`, no cap input)
and `ReplaceUserGroup` check the stored cap and the smart switching policy
against the new group. `ReplaceUserGroup` locks exactly the keys to move,
checks that set, moves that set and bumps each moved key's smart switching
version, in one transaction; one invalid key rolls the whole replacement
back. Smart switching never uses an ask tier: at save (also for a disabled
policy that still names groups; a disabled empty policy passes) and at
runtime (candidates skipped as `incompatible_group`; the base is the key's
binding read fresh from the database, an ask base refuses the policy). The
cap is in the auth projection and the auth snapshot (schema version 9, so
older snapshots are rebuilt); key and group saves invalidate the auth
caches as before.

**Schema (migration 139).** `groups.market_pricing` (`NOT NULL DEFAULT
'fixed'`) + `market_ask_min/max/step` with CHECK
`groups_market_pricing_check` and trigger `groups_market_pricing_guard`
(immutable pricing, no demotion, no routing); `account_market_listings.ask_rate`
and `account_market_listing_events.ask_rate` (> 0, not NaN);
`api_keys.market_max_rate` (> 0, not NaN, `NOT VALID`); on
`market_admissions` `pricing_mode` (`fixed`/`ask`, default fixed),
`ask_rate`, `cap_rate` with CHECK (ask ⇒ both set, > 0, not NaN, ask ≤
cap; fixed ⇒ both NULL) and the INSERT trigger
`market_admissions_pricing_guard`: an admission into an ask tier without a
complete ask quote is refused (a previous binary inserts without the new
columns, i.e. `fixed` with NULLs, and fails there; its fixed-tier inserts
pass), as is an ask quote into a fixed tier; `account_groups` trigger
`account_groups_market_ask_member_guard` (no admin member in an ask tier,
on insert and on a source/group change); the override guards of 136
extended (any override on an ask tier refused, checked before the
non-negative early return, no new lock); `usage_logs.market_pricing_mode`
(`fixed`/`ask`/NULL, catalog-only, CHECK `NOT VALID`; BE2 writes it).

Pre-check (read-only): `SELECT count(*) FROM groups; SELECT count(*) FROM
account_market_listings; SELECT count(*) FROM account_market_listing_events;
SELECT count(*) FROM market_admissions;` (tens to hundreds; the CHECKs scan
these once) plus the long-transaction query above. Locks: ACCESS EXCLUSIVE
briefly on `groups`, `account_market_listings`, the listing events,
`market_admissions`, `api_keys` and `usage_logs` (ADD COLUMN catalog-only;
the CHECKs scan only the small tables, `api_keys` and `usage_logs` are not
scanned), SHARE ROW EXCLUSIVE on `groups`, `market_admissions` and
`account_groups` for the CREATE TRIGGER; `user_group_rate_multipliers` only
gets new function bodies. `lock_timeout` 5 s: a blocked lock rolls the
whole file back and the server does not start (clear the blocker, start
again). The previous binary runs against the 139 schema for fixed groups
unchanged; it cannot sell in an ask tier (INSERT trigger), serve platform
accounts there (none can exist) or demote one (trigger).

**Rollback past 139.** Before deploying a binary older than 139: set
`market_free_pricing_enabled` = false, unlist every ask listing (owners
switch back, or an admin revokes) and set every ask tier inactive (or
delete it): the old binary does not know ask tiers and would let owners
list into an active one of their plan without an ask (no sale happens —
the admission trigger refuses it — but the owner loses self-use). Keys
bound to ask tiers keep their cap column (the old binary ignores it); move
them if their users must keep working. The old binary cannot demote an ask
tier (trigger).

Production verification signal (after deploy): `SELECT market_pricing,
count(*) FROM groups GROUP BY 1` shows only `fixed` until an admin creates an
ask tier; `SELECT tgenabled FROM pg_trigger WHERE tgname =
'market_admissions_pricing_guard'` is `O`; no `market_admissions` row
references an ask tier before `market_free_pricing_enabled` is first turned on
(afterwards admitted rows stay, and a request admitted on an earlier snapshot
may still commit after the switch goes off).

## Free pricing (B) — selection, locked quote and billing (BE2)

An ask tier sells only owner-listed setup-token accounts (no platform
accounts), to keys that carry a cap. The buyer pays the **locked ask** of
the seller that served the request; the cap is the hard guarantee: no
request is ever admitted, sent or billed above the cap read in its final
admission snapshot. No migration (139 has every column).

**Selection order (ask tiers only).** The load-aware selection branches to
the ask selection once the real group is resolved, the market context set
and the selection's market bookkeeping registered, before the batch /
non-batch split: `LoadBatchEnabled=false`, a failed load read and the
legacy order never bring an ask tier back to the generic layers (model
routing, sticky layer, load layer, fallback queue). A trading caller of the
account-only entry (`SelectAccountForModelWithExclusions` with a market
dispatch) is refused; read-only callers (count_tokens, Ops retries, other
handlers) take no slot and see no listed account.
1. Gates, each with its own reason, decided before any candidate is judged:
   a final-admission path (Messages), market on, free pricing on, the billed
   key on this tier with a cap (otherwise 403, see errors), a priced model
   with a model rate > 0.
2. Candidates: buyer class only, a listing snapshot with an ask (a copy
   without one drops only that candidate), ask ≤ cap (the latest cap the
   request read in the database, else the key's cap at request start), and
   every eligibility check of the generic layers (schedulable, platform,
   model support and model rate limit, allowlists, quota, window cost, RPM;
   the new-session 5h gate on the fresh copy).
3. One comparator: ask ascending; priority, device affinity (a registered
   carpool device), load and a random draw only order sellers of the same
   ask.
4. Sticky: when the session's baseline (below) belongs to this buyer key,
   the current ownership generation and the bound account, and the bound
   account's current ask is ≤ the baseline and ≤ cap, its slot is tried
   first. Otherwise (no slot, a raised ask, no / expired / other-generation
   baseline, read error) the bound account is an ordinary candidate priced
   like a new session; its wait plan is never returned directly.
5. An immediate slot (both slot sets) is tried on **every** candidate in that
   order before any wait plan; an old `LoadRate ≥ 100` never skips a try.
   Example: seller A at 0.30 is full, seller B at 0.40 is free → B serves at
   once.
6. Wait plan: by (ask, queue length); a full queue is skipped, so a pricier
   queue with room is used. An enqueue race (the queue filled after the
   read) removes that account from the wait plans of the request and selects
   again (never a direct 429). The wait plan and the result share one
   market selection, so the lease taken when the wait ends (dequeue,
   initial-serial re-acquire) is the one the final admission checks.
7. After a wait: the fresh copy must still be a buyer of the same listing
   version and ask, and the ask ≤ the latest cap (the key row read by id);
   otherwise the lease is released and the selection runs again without the
   account (a cleared cap or a moved key ends the request).

Device registration stays in Forward (after the request identity); the
final admission requires the buyer device admission and renews the lease in
both slot sets right before the first send.

**Locked quote (final admission).** In the same REPEATABLE READ transaction
as the A checks, an ask tier also reads the listing's ask and version, the
tier's range, `market_free_pricing_enabled` and the billed key row by
`api_key_id` (not deleted, active, not expired, `user_id` = the
authenticated user, real `group_id` = the tier, its cap). It admits only
when the ask is in the range and on the grid, ask ≤ cap, the switches are
on and the final billing model's model rate > 0, and inserts
`market_admissions(pricing_mode='ask', ask_rate, cap_rate, group_id = the
tier)`. The mode follows the database group row, never the request.
- Terminal (the request ends, no seller is excluded), judged before any
  seller-specific check: key moved, inactive or expired, cap missing (403),
  market or free pricing off, model rate 0. The request-time re-pricing
  just before the transaction is request-wide too (every seller shares the
  price inputs): a configured model rate ≤ 0 or non-finite ends it as
  `MARKET_MODEL_NOT_PRICED`, any other failure (no price entry, a lookup
  failure, the buyer's discount) as the retryable `price_unavailable` —
  never by trying the next seller.
- Reselect (`market_quote_invalid`, a market invalidation: the account is
  excluded for the request, no cache-read billing, the exclusion set is not
  cleared): ask above the cap — also a cap lowered while the listing version
  stayed the same; the snapshot's cap is used by every later selection of
  the request, so a cheaper seller is still found — ask off the range or
  grid, ask changed since the selection. A changed listing version keeps its
  own reason (`listing_changed`, reselect).
- The first insert (`INSERT … RETURNING` mode/ask/cap), the 40001 rerun and
  the unknown-commit lookup by attempt id all build the attempt's quote from
  the committed row through one decoder with an identity check; the quote
  must be complete before the first upstream send.
- Promise: the conditions hold at the snapshot of the finally successful
  admission transaction. A cap lowered, a key moved or a switch turned off
  after that snapshot is in flight: the request settles normally at its
  locked quote. Nothing locks the key or the settings rows.

**Billing.** The immutable admission row is the only quote source. The
handler freezes the quote of the served attempt with its proof. Before any
amount, fingerprint or dedupe claim the worker reloads the priced group by
the proof's group id when its copy lacks it (or carries another one; a
failed reload is a failed recovery), and classifies its quote copy: an
explicit fixed quote or a complete ask quote is used (normalized); anything
else (nil, an empty mode, an incomplete quote) is recovered from the
admission row by proof — except a nil copy on the proof's group confirmed
fixed (`market_pricing = 'fixed'`, immutable), which is billed as before
without a read (the settlement still requires its row to be fixed). For an ask sale the group rate factor
is the locked ask; token classes, long context, model rate, user discount
and the account cost (`TotalCost`) are unchanged, and the same ask drives
the balance charge, the key quota, the rate-limit counters,
`usage_logs.rate_multiplier` (the ask, 4 decimals) and the split:

```text
charged_amount = standard_cost × ask × model_rate × user_discount
owner_earning  = trunc(charged_amount × (1 − market_platform_cut_rate), 10)
platform_amount = charged_amount − owner_earning
```

Reconciliation sample (a unit and an integration test): standard cost 10
(cache tokens and the long-context unit price included), ask = cap = 0.30,
model rate 2, discount 0.80 → charged 4.80 = the balance delta; cut 0.20 →
owner 3.84, platform 0.96; a self purchase → owner 0, platform 4.80;
`rate_multiplier` 0.3 with the model rate (2) and the discount (0.8) in
their own columns. The settlement transaction compares the billed quote
with the admission row (same decoder): another quote, or an ask admission
billed without one, is an integrity error and rolls the whole charge back.
A replay is deduplicated as before. `usage_logs.market_pricing_mode` is
`ask` / `fixed` for market rows and NULL otherwise; the request-level price
cache never holds an ask (it is per account and listing version); the
`admission_price` audit carries `pricing_mode`, `ask_rate`, `cap_rate`.
Gemini's long-context recording entry and OpenAI WebSocket are not ask
entries (an ask sale reaching them fails the quote check). If the worker
cannot recover the quote (database read failed, admission missing, proof
identity mismatch) the sale is treated like a failed billing write: ERROR
log `market usage quote recovery failed`, counter
`market_quote_recovery_failed` (settlement reconcile `process_metrics`),
no usage row, no charge, no baseline; there is no persistent retry.

**Sticky baseline (best effort).** After the settlement committed, one
Redis Lua writes `market_ask_baseline:{group}:{session}:{api_key_id}` =
{account, ownership token, admission id, ask} only when the frozen
ownership token is non-empty and still the session owner, the confirmed
binding points to the served account and its `PTTL > 0` (−1 / −2 or a
pending-only binding skip the write), and — only against a stored baseline
of the same account and token — the admission id is newer. The TTL is the
confirmed binding's remaining `PTTL` (Redis time only); every key expires;
no in-process state (replicas share Redis). Requests without a sticky
ownership (non–Claude Code clients) write none and are priced like new
sessions. The cap is the only hard guarantee: a late callback may write an
older price within one token (one extra re-pricing, or one missed), never a
price above the cap.

**Gateway answers.**
- Key on an ask tier without a cap: 403, type `MARKET_CAP_REQUIRED`,
  `x-should-retry: false`, decided before any user or key queue (whose wait
  could flush an SSE ping); also when a later check finds the cap cleared.
- No seller at or below the cap: 503, type `MARKET_NO_SELLER_UNDER_CAP`,
  "No account is available at or below this key's max price right now. Retry in a minute, or raise the max price on the API keys page.", `x-should-retry:
  false`, no `Retry-After`, at the first selection and after a reselection
  whose failures were all market invalidations. Only "confirmed": every gate
  passed, no candidate copy and no listing in a fresh registry poll (which
  also sees sellers the scheduler does not list right now: rate limited,
  paused) quotes ≤ cap; an account whose ask this request read in the
  database (the final admission snapshot) counts by that ask; a scheduler
  cache copy read after a wait never overrides the database or the
  registry, it can only keep "no seller" from being confirmed; a quote that
  is unknown (a snapshot without an ask) never confirms "no seller".
- Confirmed, deterministic refusals (selection gate or final admission):
  503 with their own type — `MARKET_DISABLED`, `MARKET_FREE_PRICING_DISABLED`,
  `MARKET_MODEL_NOT_PRICED` (the tier configures a model rate ≤ 0 or a
  non-finite one; a lookup failure is never this), `MARKET_KEY_INACTIVE`
  — and `x-should-retry: false`; `MARKET_KEY_MOVED` the same without the
  header (a retry uses the key's new group). Never
  `MARKET_NO_SELLER_UNDER_CAP` (raising the cap would not help).
- Unconfirmed: a switch the registry never read successfully (each switch
  is read on its own and never fails the poll; for the ask tiers a failed
  read keeps the last value read, while fixed tiers keep treating a failed
  `market_enabled` read as off for that poll, as before) or a price that
  could not be evaluated (no price entry, a lookup failure): the generic
  retryable 503 (`api_error`).
- The model's price entry disappears while the request waits (pre-existing
  rule): HTTP 400 before the send; if a wait already flushed an SSE ping, an
  ask-tier request ends with the same error as an SSE `error` event.
- Sellers ≤ cap exist but none can be used (device full, every queue full,
  Redis or database error, rate limits): each keeps its existing answer
  (429 `Too many pending requests` only when every such seller's queue is
  full); a real upstream failure keeps its own error.
- After an SSE ping the same error arrives as an SSE `error` event.
Ops records the 403 and the 503 as the buyer's own business limit.

**Usage and earnings DTOs.** Usage log items of the user and admin usage
APIs (list and single record) carry `market_pricing_mode` (`"ask"` |
`"fixed"` | null); on an ask row `rate_multiplier` is the locked ask. The
key's own `GET /v1/usage` records (recent usage and the records view) add
`market_pricing_mode: "ask"` and `rate_multiplier` (the locked ask) on ask
rows only; every other row keeps its previous shape. Owner
(and admin) earnings ledger rows carry `ask_rate` (decimal string | null).
The cap and the audit JSON are never shown to owners.

**Switch semantics.** `market_free_pricing_enabled` is checked at listing
(BE1), polled by the selection and re-read in every ask admission snapshot:
turning it off stops new admissions at once (terminal), requests already
admitted settle at their locked quote. count_tokens on ask tiers stays 404.

**Unchanged on purpose.** Fixed tiers (T1/T2/T3) and every non-market group
keep their selection, admission and billing exactly (a fixed market sale is
billed at the ordinary price and its rows get `market_pricing_mode =
'fixed'`); Ops client and pinned retries have no buyer path.

**Accepted limitations (BE2).**
- Baseline best effort (above); the cap is the only hard guarantee.
- In-flight boundary: the snapshot promise above.
- Quote recovery failure = failed billing write (no persistent retry).
- An account whose listing changed (version) during the request is excluded
  for the rest of that request, even if its new ask is still ≤ cap (the
  answer is then the generic one, not `MARKET_NO_SELLER_UNDER_CAP`).
- A stale scheduler bucket whose copies all fail against their fresh
  snapshots (before the bucket is rebuilt) gives the generic answer instead
  of `MARKET_NO_SELLER_UNDER_CAP` (conservative; the rebuilt bucket restores
  it).
- The baseline Lua compares admission ids with `tonumber` (exact below
  2^53).
- The "no seller" confirmation uses the registry poll (about 2 s old); a
  listing created within that window may not be counted yet. Without a
  successful poll in the last 10 s "no seller" is never confirmed (the
  generic answer instead).

**Production verification signal (after the switch is on).**
`SELECT count(*) FROM market_admissions WHERE pricing_mode = 'ask' AND
ask_rate > cap_rate` is 0 (also guaranteed by the CHECK); every ask row of
`usage_logs` (`market_pricing_mode = 'ask'`) has `rate_multiplier` equal to
its admission's `ask_rate` (join through the settlement event's
`admission_id`); `GET /api/v1/admin/settlement/reconcile` reports 0 market
issues and `market_quote_recovery_failed` = 0; 403 `MARKET_CAP_REQUIRED` and
503 `MARKET_NO_SELLER_UNDER_CAP` counts are visible in Ops errors.

**Go-live gate (E2E on the test stack, two sellers and one buyer, before
turning `market_free_pricing_enabled` on in production).**
1. Seller A ask 0.3 full (no slot), seller B ask 0.4 free → a new session is
   served by B immediately (no waiting on A).
2. While queued, the buyer lowers the cap or the seller raises the ask →
   never sent above the cap.
3. The upstream completes, then the seller unlists → billed exactly once at
   the original locked ask.
4. Per request: balance delta = `charged_amount` = `owner_earning` +
   `platform_amount`; a replay does not charge twice; reconcile 0 issues.

## Known limitations (accepted)

Listing and tiers
- Deleting or demoting a tier unlists the listings that sell into it and
  removes it from every allowed set; the rest of the permission stays (it is
  not a revoke).
- The admin group form sends `market_tier` only when the toggle was changed,
  but the group PUT itself has no version check: an API client that sends a
  stale `market_tier = false` demotes the tier.
- Admin share-settings modal: the UI re-reads the listing right before
  saving and reloads if the owner, version or status changed, but the
  server PUT has no version check, so a change between that read and the
  save is not detected.
- When an admin save returns `MARKET_TIER_RATE_OVERRIDE` or
  `MARKET_MEMBERSHIP_CONFLICT`, fields saved before that step may already be
  committed. Those pre-existing save paths show the server's English
  message.
- Tier groups with `show_account_quota` also show listed accounts in the
  hosted quota view.

共享 / 自用 (migration 138)
- A switch keeps the device registry as it is: devices registered in the
  other mode stay and are reused; when the limit is full, a new device waits
  for the existing idle eviction (`EvictIdleHours`, next maintenance round).
  Admins can raise the limit or delete a device. A cycle admission is
  consumed when a device registers, also if that request then is refused
  (for example the account was switched at that moment).
- The cooldown is a rolling 24 h by default: an owner who shares at night
  and takes the account back in the morning waits until the next night to
  share again (accepted trade-off of "once a day").
- The owner's hosted Key gets 403 `HOSTED_ACCOUNT_SHARED` only when every
  account of its group is shared; with another self-use account of the
  group the request simply uses that one.
- A listed row without a plan (rows from before migration 138) sells
  nothing (`plan_mismatch` at the final admission) until an admin sets the
  plan; the owner can still switch it back to 自用.
- An owner's request on a shared account costs one database read before it
  is answered (the early all-shared check, or the owner check).
- A buyer whose model price entry disappears while the request waits gets
  the existing HTTP 400 of the generic price check before the send (every
  account of the tier shares the model price, so reselecting cannot help).
- 单副本：账号保持共享期间，上架事务提交后才开始最终准入判定的号主请求不得转发；提交前已按自用状态通过最终判定的请求视为在途，可以完成。
  (Single replica: while the account stays shared, an owner request whose
  final admission check starts after the listing transaction committed is
  never forwarded; a request that passed the final check as self-use before
  the commit is in flight and may complete.)
- 多副本：挂牌状态最终一致。其他副本通常在后续成功刷新注册表后识别新挂牌（轮询间隔约 2 秒），没有硬性传播上限；收敛前，持有旧状态的副本可能继续按原分组放行请求（不会产生市场成交）。扩容到多副本前需要跨进程互斥。
  (Several replicas: the listing state is eventually consistent. Other
  replicas usually see a new listing after their next successful registry
  refresh (poll interval about 2 s); there is no hard propagation bound.
  Until they converge, a replica with the old state may keep admitting
  requests through the original group (no market sale results). Scaling to
  several replicas needs a cross-process exclusion first.)

Dispatch
- Cold-start registry window (user decision): if the listing registry never
  loads at startup (database unavailable for about 20 s), a listed account
  whose cached copy predates both the listing and the owner assignment could
  be dispatched as an ordinary account until the first successful poll.
  Until then accounts with an owner are treated as possibly listed: in their
  owner's hosted group they are checked in the database (self-use works if
  the database answers), elsewhere they are not used.
- No usage quota is reserved for the owner (user decision): buyers can use
  up the account's 5h/7d quota, after which the owner waits for the reset
  like the buyers.
- Owner count_tokens is never served by a listed account; if the owner's
  hosted group has no other account, the owner's count_tokens returns 503
  and Claude Code uses its local estimate.
- Zero-override cache window: the gateway caches user rate overrides
  (default TTL 30 s, configurable; a lookup failure falls back to the group
  rate). For that long after an override is changed to 0, candidate
  selection may still use the old positive rate: a listed account can be
  picked, take a buyer lease, register a buyer device and use a cycle
  admission before the final admission re-reads the database value and
  refuses (no sale, no upstream send, no owner earning; the request fails
  over to a platform account). These side effects happen per candidate
  attempt and can accumulate across concurrent requests and candidates; the
  refusal does not give back registered devices or used cycle admissions.
  In the same window a platform account may still bill that user at the old
  positive rate (the general override cache, as on any group).
- On the owner path a device-registry error fails open (logged, dispatched
  without a recorded device), like plain carpool.
- A refusal after the device admission leaves that device and its cycle
  admission recorded on the refused account; the initial-serial permit is
  consumed even when the attempt sends nothing.
- Simple run mode never selects listed accounts and never bills a market
  command; the market is not offered there.

Money
- Price lock downgraded (fixed tiers): the charge follows the price at
  billing time, not the admission snapshot (see
  [Money semantics](#money-semantics)); ask tiers bill the locked ask.
- A reverse retry re-scopes; it is not idempotent.
- Overdraft bad debt of concurrent requests is borne by the platform.
- No Web Locks on old browsers: the conversion steps then run unlocked, and
  two tabs racing at the same moment could both start a conversion (each
  with its own request id, still limited by the available amount).
- The reverse note is required by the UI only; the API accepts none.
- Reconcile window queries on `owner_earning_entries.created_at` and
  `market_admissions.admitted_at` have no time-leading index (follow-up
  before the market grows). The orphan check reads convert codes with up to
  18-digit entry ids.

Not implemented
- Free pricing (B): no cross matching (fixed-tier keys ↔ ask-tier accounts),
  no platform-owned accounts in ask tiers, no price comparison across tiers
  for smart switching, no OpenAI; the session price is not locked beyond the
  best-effort baseline.
