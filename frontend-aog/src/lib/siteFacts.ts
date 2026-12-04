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

/** Date the public Terms were last revised (ISO, shown as-is). */
export const TERMS_LAST_UPDATED = '2026-12-05'
