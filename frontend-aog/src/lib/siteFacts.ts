/**
 * Site facts stated once, in one place, and referenced from the Terms and FAQ
 * pages so a figure never drifts between pages.
 *
 * These mirror the backend market settings (`market_platform_cut_rate`,
 * `market_earning_freeze_days`); they are NOT in the public settings endpoint,
 * so they are pinned here to their production defaults. If those settings
 * change on the server, update these to match (do not add a backend endpoint
 * just for the Terms copy).
 */

/** Platform cut of each market sale, as a percentage (`market_platform_cut_rate` 0.2). */
export const PLATFORM_CUT_PERCENT = 20

/** Owner's share of each market sale, as a percentage (100 - platform cut). */
export const OWNER_SHARE_PERCENT = 100 - PLATFORM_CUT_PERCENT

/** Days owner earnings are held before they can move to balance (`market_earning_freeze_days`). */
export const EARNING_FREEZE_DAYS = 7

/**
 * Owner ask range on the multi-platform sharing market buyer tiers (across
 * Claude, Codex, and other enabled sharing-market tiers), as a percentage of
 * the official list price. Mirrors the groups' market_ask_min / market_ask_max
 * (0.03 / 0.30 on ccyou since 2026-11-29). Not in the public settings; the
 * logged-in key form reads the live range from each group.
 */
export const ASK_MIN_PERCENT = 3
export const ASK_MAX_PERCENT = 30

/** List-price amount used in the landing price example (USD). */
export const PRICE_EXAMPLE_LIST_USD = 100

/**
 * Model multiplier for Claude Fable models (groups' model_rate_multipliers
 * {"claude-fable-*": 2.5} across the Claude sharing market buyer tiers,
 * checked in the production database 2026-12-08). No public endpoint the
 * signed-out landing page reads carries per-plan multipliers, so this is the
 * single source there, and the landing text names no plan: a plan list typed
 * into the copy would drift from the groups. Logged-in pages show the live
 * per-group multipliers across all platforms.
 */
export const FABLE_RATE_MULTIPLIER = 2.5

/**
 * Smallest owner payout in USD (`owner_payout_min_usd`, default and production
 * value 10). Payouts go out as USDT on Solana only. The logged-in payout card
 * reads the live limits; this is for the public pages.
 */
export const PAYOUT_MIN_USD = 10

/** Date the public Terms were last revised (ISO, shown as-is). */
export const TERMS_LAST_UPDATED = '2027-01-02'
