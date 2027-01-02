/**
 * Sharing market helpers: plain-language status / reason / error keys and
 * exact decimal arithmetic for earnings (the ledger keeps 10 decimals, more
 * than lib/decimal handles).
 */
import type { MarketTierOption, OwnerEarnings, OwnerMarketView } from '@/api/market'

/* ---------- Status and reasons ---------- */

/**
 * What the owner sees for one account: 未开通 (no 套餐 / revoked / never
 * set up), 自用 (not on the market) or 共享中. A shared account is always
 * 共享中, so it can be switched back even if its 套餐 went away meanwhile.
 */
export type ShareState = 'notGranted' | 'selfUse' | 'shared'

/**
 * Reason codes with their own message (under market.reason_<code>); others fall back to a generic text.
 * Account-configuration reasons (device / session limits, protection) say only that the configuration
 * does not support sharing: owners never see device limits, concurrency or reservations.
 */
export const KNOWN_REASONS = [
  'market_disabled',
  'not_configured',
  'no_plan',
  'switch_cooldown',
  'no_allowed_tier',
  'protection_invalid',
  'platform_not_anthropic',
  'platform_not_available',
  'not_setup_token',
  'not_oauth',
  'missing_platform_marker',
  'not_carpool',
  'unlimited_devices',
  'max_sessions_enabled',
  'no_owner',
  'owner_paused',
  'withdraw_requested',
  'proxy_unavailable',
  'account_inactive'
] as const

/**
 * Account settings only an administrator can change (and owners never see the details of): one text that sends
 * the owner to an administrator.
 */
const SETTINGS_REASONS: readonly string[] = ['protection_invalid', 'not_setup_token', 'not_carpool', 'unlimited_devices', 'max_sessions_enabled']

/** i18n key for a reason code; unknown codes get the generic text (never the raw code alone). */
export function reasonKey(code: string): string {
  if (SETTINGS_REASONS.includes(code)) return 'market.reason_settings'
  return (KNOWN_REASONS as readonly string[]).includes(code) ? `market.reason_${code}` : 'market.reason_other'
}

/**
 * An owner's sell price or a max price as a percent of the official price ("0.14" → "14%"). Both must be above 0,
 * so 0 ("0", "0.0000"), absent and unreadable values read "—", never "0%".
 */
export function askPercent(ask: string | null | undefined): string {
  return listPercent(ask) ?? '—'
}

/** A tier's fixed rate (a multiple of the official price, a number from the server) as a percent; null when unreadable. */
export function ratePercent(rate: number | null | undefined): string | null {
  return typeof rate === 'number' && Number.isFinite(rate) && rate >= 0 ? listPercent(rate.toFixed(4)) : null
}

/**
 * What a shared listing sells at, as a percent of the official price ("14%", "160%"): my own price on an own-price
 * tier (or whenever the server sends one), else the fixed rate of the selected tier. "—" when it cannot be read
 * (never hidden, never "0%"). One formatter for the folded line and the open card.
 */
export function sharedPricePercent(v: OwnerMarketView): string {
  const tier = v.allowed_tiers.find((x) => x.group_id === v.selected_group_id) ?? null
  if (v.ask_rate || !tier || isAskTier(tier)) return askPercent(v.ask_rate)
  return ratePercent(tier.rate_multiplier) ?? '—'
}

export function shareState(v: OwnerMarketView): ShareState {
  if (v.mode === 'shared' || v.status === 'listed') return 'shared'
  if (v.status !== 'unlisted' || !v.plan || v.unavailable_reasons.includes('no_plan') || v.unavailable_reasons.includes('not_configured')) return 'notGranted'
  return 'selfUse'
}

/** The site-wide market switch is off (said on a line of its own, apart from 未开通). */
export function marketClosed(v: OwnerMarketView): boolean {
  return !v.market_enabled || v.unavailable_reasons.includes('market_disabled')
}

/** The account is shared now or may be shared right away: the 共享收益 section is relevant. */
export function sharesOrCanShare(v: OwnerMarketView | null | undefined): boolean {
  if (!v) return false
  const s = shareState(v)
  return s === 'shared' || (s === 'selfUse' && v.can_list)
}

/**
 * Reasons worth listing: those already said by a line of their own (未开通,
 * market closed, the next-switch time) are dropped, and duplicates.
 */
export function visibleReasons(v: OwnerMarketView): string[] {
  const own = ['not_configured', 'no_plan', 'market_disabled']
  if (v.next_switch_at) own.push('switch_cooldown')
  const out: string[] = []
  for (const r of v.unavailable_reasons) if (!own.includes(r) && !out.includes(r)) out.push(r)
  return out
}

/** Tiers the owner can pick: live, not already an admin binding, and (an ask tier) while free pricing is open. */
export function pickableTiers(v: OwnerMarketView) {
  return v.allowed_tiers.filter((t) => t.available && !t.admin_member && (!isAskTier(t) || v.free_pricing_enabled === true))
}

/* ---------- Free pricing (自由价) ---------- */

/** An ask tier: the owner sets the sell price (older servers send no pricing: fixed). */
export function isAskTier(t: Pick<MarketTierOption, 'pricing'> | null | undefined): boolean {
  return t?.pricing === 'ask'
}

/** The plan offers both fixed and ask tiers (moving between them is a 共享 / 自用 switch). */
export function mixedPricing(v: OwnerMarketView): boolean {
  return v.allowed_tiers.some(isAskTier) && v.allowed_tiers.some((t) => !isAskTier(t))
}

/** The ask range of a tier, when all three bounds are readable. */
export interface AskRange {
  min: string
  max: string
  step: string
}

/** Null also when the bounds make no range: min or step not above 0, or max below min (never shown or prefilled). */
export function tierAskRange(t: Pick<MarketTierOption, 'ask_min' | 'ask_max' | 'ask_step'> | null | undefined): AskRange | null {
  if (!t) return null
  const r = { min: t.ask_min ?? '', max: t.ask_max ?? '', step: t.ask_step ?? '' }
  const min = rateUnits(r.min)
  const max = rateUnits(r.max)
  const step = rateUnits(r.step)
  if (min === null || max === null || step === null) return null
  return min > 0 && step > 0 && max >= min ? r : null
}

/** Prices are multiples of the standard price with at most 4 decimals, counted here in units of 0.0001. */
const RATE_SCALE = 4
const RATE_RE = /^(\d{1,6})(?:\.(\d{1,4}))?$/

/** 0.0001 units of a plain non-negative decimal string with at most 4 decimals; null otherwise. */
export function rateUnits(s: string | null | undefined): number | null {
  if (typeof s !== 'string') return null
  const m = RATE_RE.exec(s.trim())
  if (!m) return null
  return Number(m[1]) * 10 ** RATE_SCALE + Number((m[2] ?? '').padEnd(RATE_SCALE, '0'))
}

function unitsText(u: number, minDigits: number): string {
  const int = Math.floor(u / 10 ** RATE_SCALE)
  const frac = String(u % 10 ** RATE_SCALE).padStart(RATE_SCALE, '0').replace(/0+$/, '').padEnd(minDigits, '0')
  return frac ? `${int}.${frac}` : String(int)
}

/**
 * A price for display: trailing zeros trimmed down to 2 places ("0.2000" → "0.20", "0.125" → "0.125",
 * "1" → "1.00"); unreadable text is shown as it came, empty as "—".
 */
export function priceText(s: string | null | undefined): string {
  const u = rateUnits(s)
  if (u === null) return typeof s === 'string' && s.trim() ? s.trim() : '—'
  return unitsText(u, 2)
}

/** "1234" hundredths of a percent → "12.34"; trailing zeros trimmed ("700" → "7"). */
function hundredthsText(h: bigint): string {
  const int = h / BigInt(100)
  const frac = (h % BigInt(100)).toString().padStart(2, '0').replace(/0+$/, '')
  return frac ? `${int}.${frac}` : String(int)
}

/**
 * A multiple of the list price as a percent of it, exactly (decimal units, never floats): "0.07" / "0.0700" →
 * "7%", "0.1234" → "12.34%", "0.0001" → "0.01%", "1.5" → "150%". Null (no percent shown) for anything that is
 * not a plain non-negative decimal with at most 4 places ("", "abc", "1e3", "-0.1", "0.12345"), and for 0 unless
 * `allowZero` (a 0 price is not valid for a 最高价, so it never reads "0%").
 */
export function listPercent(s: string | null | undefined, opts: { allowZero?: boolean } = {}): string | null {
  const u = rateUnits(s)
  if (u === null || (u === 0 && !opts.allowZero)) return null
  // 1 unit = 0.0001 = 0.01%: units are hundredths of a percent.
  return `${hundredthsText(BigInt(u))}%`
}

/**
 * The percent of the list price a request on a model with this multiple costs at `price` (both decimal, ≤ 4
 * places): "0.14" × "2.5" → "35%". Exact (BigInt); trailing zeros trimmed. Null when either is unreadable or
 * the price or the multiple is 0.
 */
export function listPercentTimes(price: string | null | undefined, multiple: string | null | undefined): string | null {
  const p = rateUnits(price)
  const m = rateUnits(multiple)
  // A multiple of 0 (a free model) gets no example either: never "→ 0%".
  if (p === null || m === null || p === 0 || m === 0) return null
  // p·m is in 1e-8 of the list price; 1% = 1e6 of those. Keep every digit (at most 6 places of a percent).
  const prod = BigInt(p) * BigInt(m)
  const UNIT_PCT = BigInt(1_000_000)
  const int = prod / UNIT_PCT
  const frac = (prod % UNIT_PCT).toString().padStart(6, '0').replace(/0+$/, '')
  return `${int}${frac ? `.${frac}` : ''}%`
}

export type AskProblem = 'empty' | 'invalid' | 'decimals' | 'range' | 'grid'

function readPrice(input: string): { units: number } | { problem: 'empty' | 'invalid' | 'decimals' } {
  const s = input.trim()
  if (!s) return { problem: 'empty' }
  if (/^\d+\.\d{5,}$/.test(s)) return { problem: 'decimals' }
  const u = rateUnits(s)
  if (u === null || u <= 0) return { problem: 'invalid' }
  return { units: u }
}

/**
 * Checks a typed sell price against the tier's range: > 0, at most 4 decimals, min ≤ ask ≤ max and
 * on the grid counted from min ((ask − min) a multiple of step). Returns the normalised price ("0.35")
 * or the problem. Without a readable range only the number itself is checked (the server decides).
 */
export function checkAsk(input: string, range: AskRange | null): { ask: string } | { problem: AskProblem } {
  const read = readPrice(input)
  if ('problem' in read) return read
  if (range) {
    const min = rateUnits(range.min) as number
    const max = rateUnits(range.max) as number
    const step = rateUnits(range.step) as number
    if (read.units < min || read.units > max) return { problem: 'range' }
    if (step > 0 && (read.units - min) % step !== 0) return { problem: 'grid' }
  }
  return { ask: unitsText(read.units, 0) }
}

/** Same price, compared exactly ("0.35" = "0.3500"); false when either is unreadable. */
export function samePrice(a: string | null | undefined, b: string | null | undefined): boolean {
  const x = rateUnits(a)
  return x !== null && x === rateUnits(b)
}

/* ---------- Buyer side: the 最高价 of a key on an ask tier ---------- */

interface PricedGroup {
  market_pricing?: string | null
  market_ask_min?: string | null
  market_ask_max?: string | null
  market_ask_step?: string | null
}

/** A group (as offered to buyers) that is an ask tier: keys bound to it need a 最高价. */
export function isAskGroup(g: PricedGroup | null | undefined): boolean {
  return g?.market_pricing === 'ask'
}

/** The sell price range of an ask tier group, when readable. */
export function groupAskRange(g: PricedGroup | null | undefined): AskRange | null {
  if (!isAskGroup(g)) return null
  return tierAskRange({ ask_min: g?.market_ask_min, ask_max: g?.market_ask_max, ask_step: g?.market_ask_step })
}

export type CapProblem = 'empty' | 'invalid' | 'decimals' | 'belowMin'

/**
 * Checks a typed 最高价: > 0, at most 4 decimals and not below the tier's lowest sell price (it may be
 * above the highest one, and need not be on the grid). Returns the normalised price or the problem.
 */
export function checkCap(input: string, min: string | null | undefined): { cap: string } | { problem: CapProblem } {
  const read = readPrice(input)
  if ('problem' in read) return read
  const lo = rateUnits(min)
  if (lo !== null && read.units < lo) return { problem: 'belowMin' }
  return { cap: unitsText(read.units, 0) }
}

/** The key error codes of free pricing with their own text (under keys.market.errors). */
export const KEY_MARKET_ERROR_CODES = ['MARKET_CAP_REQUIRED', 'MARKET_CAP_BELOW_MIN', 'MARKET_CAP_INVALID', 'MARKET_ASK_SMART_SWITCH_FORBIDDEN'] as const

/** A stored 最高价 below the tier's lowest sell price (the tier minimum was raised): every save of the key is refused until it is raised. */
export function capBelowMin(cap: string | null | undefined, g: PricedGroup | null | undefined): boolean {
  const c = rateUnits(cap)
  const lo = rateUnits(groupAskRange(g)?.min)
  return isAskGroup(g) && c !== null && lo !== null && c < lo
}

/** Plain text for a refused key save on an ask tier, or '' when the error is not one of those. */
export function keyMarketErrorText(err: unknown, t: (key: string, values?: Record<string, unknown>) => string): string {
  const code = errorCode(err)
  if (!(KEY_MARKET_ERROR_CODES as readonly string[]).includes(code)) return ''
  const min = ((err ?? {}) as ErrLike).metadata?.min
  if (code === 'MARKET_CAP_BELOW_MIN' && rateUnits(min) !== null) return t('keys.market.errors.MARKET_CAP_BELOW_MIN', { min: priceText(min) })
  return t(code === 'MARKET_CAP_BELOW_MIN' ? 'keys.market.errors.MARKET_CAP_BELOW_MIN_NO_MIN' : `keys.market.errors.${code}`)
}

/** metadata.next_ask_change_at of MARKET_ASK_CHANGE_TOO_SOON, when it is a readable time. */
export function errorNextAskChangeAt(err: unknown): string | null {
  const at = ((err ?? {}) as ErrLike).metadata?.next_ask_change_at
  return typeof at === 'string' && at && !Number.isNaN(Date.parse(at)) ? at : null
}

/** metadata.next_plan_change_at of MARKET_PLAN_CHANGE_COOLDOWN, when it is a readable time. */
export function errorNextPlanChangeAt(err: unknown): string | null {
  const at = ((err ?? {}) as ErrLike).metadata?.next_plan_change_at
  return typeof at === 'string' && at && !Number.isNaN(Date.parse(at)) ? at : null
}

/** The valid range a MARKET_ASK_INVALID refusal names (metadata min / max / step), when readable. */
export function errorAskRange(err: unknown): AskRange | null {
  const m = ((err ?? {}) as ErrLike).metadata
  return m ? tierAskRange({ ask_min: m.min, ask_max: m.max, ask_step: m.step }) : null
}

/** Upstream 5h / 7d utilization in percent; null = unknown (no sample). */
export function upstreamUsage(v: OwnerMarketView): { fiveHour: number | null; sevenDay: number | null } {
  const pick = (key: string) => {
    const u = v.upstream_windows.find((w) => w.key === key)?.utilization
    return typeof u === 'number' && Number.isFinite(u) ? u : null
  }
  return { fiveHour: pick('five_hour'), sevenDay: pick('seven_day') }
}

/* ---------- Errors ---------- */

export const MARKET_ERROR_CODES = [
  'MARKET_DISABLED',
  'GROUP_PLATFORM_NOT_AVAILABLE',
  'MARKET_SWITCH_COOLDOWN',
  'MARKET_TIER_REQUIRED',
  'MARKET_GROUP_NOT_ALLOWED',
  'MARKET_ADMIN_MEMBERSHIP_CONFLICT',
  'MARKET_LISTING_REVOKED',
  'MARKET_ACCOUNT_NOT_ELIGIBLE',
  'MARKET_INVALID_PARAMS',
  'MARKET_ASK_INVALID',
  'MARKET_ASK_CHANGE_TOO_SOON',
  'MARKET_FREE_PRICING_DISABLED',
  'MARKET_PLAN_LOCKED',
  'MARKET_PLAN_CHANGE_REQUIRES_UNLISTED',
  'MARKET_PLAN_CHANGE_COOLDOWN',
  'MARKET_PLAN_UNKNOWN',
  'SELF_ONBOARD_INVALID_INPUT',
  'HOSTED_ACCOUNT_NOT_FOUND',
  'MARKET_EARNING_INVALID_AMOUNT',
  'MARKET_EARNING_INVALID_REQUEST_ID',
  'MARKET_EARNING_BELOW_MINIMUM',
  'MARKET_EARNING_INSUFFICIENT',
  'MARKET_EARNING_CONVERT_CONFLICT',
  'BALANCE_OUT_OF_RANGE',
  'MARKET_EARNING_UNAVAILABLE',
  'MARKET_EARNING_INVALID_QUERY'
] as const

interface ErrLike {
  status?: unknown
  reason?: unknown
  code?: unknown
  metadata?: Record<string, string>
}

/** i18n key (under market.errors) for a failed market call. */
export function marketErrorKey(err: unknown): string {
  const e = (err ?? {}) as ErrLike
  for (const v of [e.reason, e.code]) {
    if (typeof v === 'string' && (MARKET_ERROR_CODES as readonly string[]).includes(v)) return `market.errors.${v}`
  }
  if (e.status === 0) return 'market.errors.network'
  if (e.status === 404) return 'market.errors.HOSTED_ACCOUNT_NOT_FOUND'
  return 'market.errors.generic'
}

/** metadata.reason of MARKET_ACCOUNT_NOT_ELIGIBLE, when it is a plain code. */
export function errorReason(err: unknown): string {
  const r = ((err ?? {}) as ErrLike).metadata?.reason
  return typeof r === 'string' && /^[a-z_]{1,64}$/.test(r) ? r : ''
}

function errorCode(err: unknown): string {
  const e = (err ?? {}) as ErrLike
  for (const v of [e.reason, e.code]) if (typeof v === 'string' && v) return v
  return ''
}

/** A switch refused by the cooldown (429 MARKET_SWITCH_COOLDOWN; a bare 429 from elsewhere is not one). */
export function isCooldownError(err: unknown): boolean {
  return errorCode(err) === 'MARKET_SWITCH_COOLDOWN'
}

/** A plan change refused by its 24h anti-arbitrage cooldown (429 MARKET_PLAN_CHANGE_COOLDOWN). */
export function isPlanChangeCooldownError(err: unknown): boolean {
  return errorCode(err) === 'MARKET_PLAN_CHANGE_COOLDOWN'
}

/** 429 MARKET_ASK_CHANGE_TOO_SOON: the sell price was changed too recently (not a 共享 / 自用 cooldown). */
export function isAskChangeTooSoonError(err: unknown): boolean {
  return errorCode(err) === 'MARKET_ASK_CHANGE_TOO_SOON'
}

/** 400 MARKET_ASK_INVALID: the sell price is outside the tier's range or off its grid. */
export function isAskInvalidError(err: unknown): boolean {
  return errorCode(err) === 'MARKET_ASK_INVALID'
}

/** 400 MARKET_TIER_REQUIRED: the 套餐 has several tiers, one must be picked. */
export function isTierRequiredError(err: unknown): boolean {
  return errorCode(err) === 'MARKET_TIER_REQUIRED'
}

/** metadata.next_switch_at of a cooldown error, when it is a readable time. */
export function errorNextSwitchAt(err: unknown): string | null {
  const at = ((err ?? {}) as ErrLike).metadata?.next_switch_at
  return typeof at === 'string' && at && !Number.isNaN(Date.parse(at)) ? at : null
}

/* ---------- Exact decimals (10 places) ---------- */

const SCALE = 10
const TEN = BigInt(10)
const ZERO = BigInt(0)
const UNIT = TEN ** BigInt(SCALE)
const CENT = TEN ** BigInt(SCALE - 2)
const DECIMAL_RE = /^(-)?(\d+)(?:\.(\d+))?$/

/** Integer units at 10 decimals, or null when `s` is not a plain decimal (extra digits must be zeros). */
export function units(s: string | null | undefined): bigint | null {
  if (typeof s !== 'string') return null
  const m = DECIMAL_RE.exec(s.trim())
  if (!m) return null
  const frac = m[3] ?? ''
  if (frac.length > SCALE && /[^0]/.test(frac.slice(SCALE))) return null
  const v = BigInt(m[2] + frac.slice(0, SCALE).padEnd(SCALE, '0'))
  return m[1] ? -v : v
}

/** Plain decimal string for units, trailing zeros trimmed down to `minDigits` places. */
export function fromUnits(v: bigint, minDigits = 0): string {
  const neg = v < ZERO
  const abs = neg ? -v : v
  const int = abs / UNIT
  const frac = (abs % UNIT).toString().padStart(SCALE, '0').replace(/0+$/, '').padEnd(minDigits, '0')
  return `${neg ? '-' : ''}${int}${frac ? `.${frac}` : ''}`
}

export function isNonZero(s: string | null | undefined): boolean {
  const v = units(s)
  return v !== null && v !== ZERO
}

/** "$1.20", "$0.0000012" (all significant digits, at least 2), "-$0.80"; "—" when unreadable. */
export function usdExact(s: string | null | undefined): string {
  const v = units(s)
  if (v === null) return '—'
  const text = fromUnits(v < ZERO ? -v : v, 2)
  return `${v < ZERO ? '-' : ''}$${text}`
}

/** Available amount rounded DOWN to whole cents ("全部"); "0" when nothing or unreadable. */
export function floorToCents(s: string | null | undefined): string {
  const v = units(s)
  if (v === null || v <= ZERO) return '0'
  return fromUnits((v / CENT) * CENT)
}

export type AmountProblem = 'invalid' | 'decimals' | 'belowMin' | 'aboveAvailable'

/**
 * Checks a typed conversion amount: a positive plain decimal with at most 2
 * places, ≥ min, ≤ available (both exact strings). Returns the normalised
 * amount ("2.5") or the problem.
 */
export function checkConvertAmount(input: string, min: string, available: string): { amount: string } | { problem: AmountProblem } {
  const s = input.trim()
  // Decimal places are judged on the raw input: "1.2300" and "1." are refused, not normalised.
  if (/^\d+\.\d{3,}$/.test(s)) return { problem: 'decimals' }
  const m = /^(\d+)(?:\.(\d{1,2}))?$/.exec(s)
  if (!m) return { problem: 'invalid' }
  const frac = (m[2] ?? '').replace(/0+$/, '')
  const amount = `${m[1].replace(/^0+(?=\d)/, '')}${frac ? `.${frac}` : ''}`
  const v = units(amount) as bigint
  if (v <= ZERO) return { problem: 'invalid' }
  const lo = units(min)
  if (lo !== null && v < lo) return { problem: 'belowMin' }
  const hi = units(available)
  if (hi === null || v > hi) return { problem: 'aboveAvailable' }
  return { amount }
}

/** Whether the owner has anything in the ledger worth showing. */
export function hasEarnings(e: OwnerEarnings | null | undefined): boolean {
  return !!e && (isNonZero(e.frozen) || isNonZero(e.available) || isNonZero(e.converted_total) || isNonZero(e.payout_total))
}

/** Available covers at least the minimum conversion. */
export function canConvert(e: OwnerEarnings | null | undefined): boolean {
  if (!e) return false
  const avail = units(floorToCents(e.available)) ?? ZERO
  const min = units(e.min_convert) ?? ZERO
  return avail > ZERO && avail >= min
}

/* ---------- Idempotency key ---------- */

/** RFC 4122 v4 UUID (crypto.randomUUID when available). */
export function newRequestId(): string {
  const c = globalThis.crypto as Crypto | undefined
  if (c && typeof c.randomUUID === 'function') return c.randomUUID()
  const b = new Uint8Array(16)
  if (c && typeof c.getRandomValues === 'function') c.getRandomValues(b)
  else for (let i = 0; i < 16; i++) b[i] = Math.floor(Math.random() * 256)
  b[6] = (b[6] & 0x0f) | 0x40
  b[8] = (b[8] & 0x3f) | 0x80
  const h = Array.from(b, (x) => x.toString(16).padStart(2, '0')).join('')
  return `${h.slice(0, 8)}-${h.slice(8, 12)}-${h.slice(12, 16)}-${h.slice(16, 20)}-${h.slice(20)}`
}
