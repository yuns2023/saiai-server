# Product

<!-- impeccable:product-schema 1 -->

## Platform

web

## Stack

Vue 3 + TypeScript + Vite + vue-router + Pinia + vue-i18n + Tailwind CSS 4, matching the incumbent `frontend/` toolchain so CI and the Go embed pipeline can treat both apps the same. This app is a separate project (`frontend-aog/`) that shares only the backend API (`/api/v1`) and the auth storage contract with the classic frontend; it reuses no classic components or styles.

## Users

- Individual developers who buy credit and use it across supported coding tools (Claude Code, Codex, and switch-enabled Antigravity / Grok) every working day.
- Small teams and studios: one person tops up, then issues separate API keys to members and watches usage per key.
- Resellers and channel partners who hand out redeem codes to their own customers.
- Owners of their own subscriptions across enabled platforms (Claude, Codex, and switch-enabled Antigravity / Grok) who host them on the site: they use them through their keys, or share them on the market at a price they set and earn from them (80% of each sale, platform cut setting `market_platform_cut_rate`), then move earnings to balance or withdraw them.

Typical visit: open the site to grab or rotate a key, check balance and what recent calls cost, top up, then leave. Most time is spent in the coding tool, not on this site.

## Product Purpose

CCYou.dev is a multi-tool AI coding relay built on one account balance: Claude Code (`anthropic`) and Codex (`openai`) are always offered, while Antigravity (`antigravity`) and Grok (`grok`) are strictly fail-closed behind their public-settings visibility switches (`antigravity_user_visible_enabled`, `grok_user_visible_enabled` in `src/lib/platforms.ts`). Retired or unknown platforms (such as `gemini`) are never offered. Hosted accounts (`/hosted`), self-onboarding, and the sharing market support multiple enabled platforms (always Claude and Codex; Antigravity and Grok only when their visibility switches are on), alongside fixed-rate pay-as-you-go plans where configured. Success means the user configures each tool once with AITP without overwriting the others, it keeps working, and they always know what they spent and why.

## Positioning

- Stable and compatible with the official clients: official client features keep working through the relay, and the AITP client sets each tool up in one step without overwriting other tools.
- Transparent billing: every call shows what it cost and which rate it was billed at.

## Operating Context

- Access is invite-only: a new user needs an invitation code. Existing users can generate their own codes once they have topped up at least once: a credited stablecoin transfer, a completed online payment, or a redeemed code that was not bought by a user with balance (weekly cap set by the operator).
- Users arrive with their coding tool installed and use a one-line AITP install command or one-time install code from https://aitp.lol (AITP one-line / install-code setup is the only supported flow; never add manual environment-variable or manual base URL fallbacks).
- Usage review happens per key and per model, often by a team lead checking members' spend.
- Top-up is by stablecoin transfer (USDT on Arbitrum or Solana, 1 coin = $1 of balance; USDC sent to the same address is still credited but no longer offered, credited once the block is final: about 1 minute on Solana, about 20 minutes on Arbitrum) or by entering a redeem code on `/billing`. Users can also spend balance on a balance redeem code at `/billing` to give away or to top up someone else (operator switch `redeem_purchase_enabled`, not in the public settings); such codes never count toward invitation eligibility, whoever redeems them. Online fiat payment is switched off on this site; the externally hosted payment flow and its `/purchase` return URL stay in the code and must keep working if the operator turns it back on.
- Hosted accounts: an administrator assigns a user's own subscription account (or the user submits one on an enabled platform) to that user; the owner then sees its quota windows and per-request usage at `/hosted`. A hosting service fee may apply, shown as a multiple of the standard price on keys and key lookup. When the operator turns on self-onboarding, any signed-in user can also submit their own subscription account on an enabled platform (OAuth authorization or device code depending on platform, optionally with their own proxy) at `/hosted`; it activates automatically with a user proxy or waits for administrator approval, and the owner can pause it, change its subscription type, or ask for it to be taken down.
- Help: the console's help line links Status (when on), FAQ and the Telegram group (`community_url`). A message that only an administrator can resolve ends with a link to that group, or with the site contact (`contact_info`) when no group is set.
- The site operator administers everything through the classic admin console at `/admin`; this app is the customer-facing surface only.

## Capabilities and Constraints

- Public: landing page (one headline and two columns: using supported coding tools, and sharing your own subscription across enabled platforms; English and Chinese copy from the translations, never from `site_subtitle`), login (email + password, Google and GitHub when enabled), email registration (verification code, invitation code, promo code and Turnstile are backend toggles), forgot/reset password, key usage lookup without login (`/key-usage`), Terms (`/terms`) and FAQ (`/faq`).
- Public status page (`/status`, operator switch `status_page_enabled`): reflects the sharing market pools across enabled platforms (Claude, Codex, and switch-enabled Antigravity / Grok) — whether each plan has room for a new device, maintenance and notices, and (switch `status_availability_enabled`) per-plan availability for the last 24 hours and 30 days. Linked from the public footer and the console's help line when it is on. Fixed-rate plans are shown directly in the console.
- Signed in: overview (balance, today's and this month's spend, recent charges, hosted-account and invitation lines when they apply), API keys (create/edit/delete, connection instructions), usage records and stats, hosted accounts (owners, plus everyone while self-onboarding is open: accounts, earnings, withdrawals, requests, adding an account), top-up (USDT, redeem codes, buying redeem codes when the operator allows it; plan purchase and orders when online payment is on), invitations, account (profile, change password, two-step verification when the operator turns it on), announcements.
- Deliberately out of scope: sign out of all devices, custom menu pages, CCS import.
- Live: the sharing market with owner-set (free) prices and owner earnings (frozen for `market_earning_freeze_days`, then convertible to balance or withdrawable).
- Live: owner withdrawals (提现) on `/hosted`: USDT on Solana only, at least `owner_payout_min_usd` ($10) per withdrawal, network fee paid by the platform, one open withdrawal at a time, and a cooling period on a new receiving address. The page reads its limits from the server; public pages state the minimum from `src/lib/siteFacts.ts`.
- Live: public Terms (`/terms`) and FAQ (`/faq`) pages, reachable without login and linked from the public footer; the owner share (80%), platform cut (20%) and earning hold (7 days) are stated once from `src/lib/siteFacts.ts`.
- Not live, so never described on any page until it ships: loyalty levels, public price lists, withdrawals on any network or coin other than USDT on Solana.
- Site name and logo come from the backend public settings (`site_name`, `site_logo`); never hard-code the brand in a way the operator cannot change.
- Languages: Chinese and English. Themes: light and dark.
- Admins sign in through this app and are sent to `/admin` (classic console); both apps share the same browser session.
- The local client is AITP (github.com/2742zdz/AITP); its name and install commands live in one place (`src/lib/connect.ts`) so they can be swapped.

## Brand Commitments

- Name: CCYou.dev; multi-tool official-client relay on one balance (Claude Code, Codex, and switch-gated Antigravity / Grok, including multi-platform hosting, self-onboarding, and the sharing market gated by each platform's fail-closed visibility switch).
- Must look completely different from the incumbent sub2api-derived UI and be minimalist.

## Evidence on Hand

None yet. No customer counts, testimonials, uptime figures, benchmarks or public price lists may be shown or invented; the status page shows measured availability only, with its method. The landing page states only what the site does today; its figures come from `src/lib/siteFacts.ts`: the owner price range (3%–30% of the official price, the buyer tiers' `market_ask_min` / `market_ask_max`), the Fable model multiplier (2.5×), the owner share (80%, from `market_platform_cut_rate`) and the smallest withdrawal ($10).

## Product Principles

1. Get the user back to their coding tool fast: key and setup instructions are never more than one step away.
2. Every number about money is explainable: show the cost and the rate behind it, never a bare total.
3. Say only what is true and current; no marketing claims without data behind them.
4. Switch-gated, fail-closed multi-platform UI: show only currently enabled tools (always Claude Code and Codex; Antigravity and Grok only when their public-settings switches are true), keep AITP one-line / install-code setup as the only setup flow, and apply the same fail-closed platform visibility switches consistently across keys, hosted accounts, self-onboarding, the sharing market, and the public status page.
