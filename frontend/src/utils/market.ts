/**
 * Sharing market helpers for the admin console: tier eligibility of a group
 * form, the 套餐 (plan) of tiers and accounts, error-code → message keys, and
 * exact checks of the market settings the server validates (so 0 is a value,
 * never "empty").
 *
 * Free pricing (自由价): an ask tier (market_pricing "ask", chosen at
 * creation only) has a sell price range min / max / step instead of a fixed
 * price; keys on it need a 最高价 (market_max_rate). All prices are decimal
 * strings with at most 4 decimals, multiples of the standard price.
 */
import type { AdminGroup } from '@/types'

/* ---------- Group tier ---------- */

export interface MarketTierForm {
  platform?: string
  subscription_type: string
  hosted_usage_enabled?: boolean
  rate_multiplier: number | string | null | undefined
  fallback_group_id?: number | null
}

/**
 * Mirrors backend Group.ValidateMarketTier: a standard (balance) anthropic
 * group without hosted metering, a rate > 0 at 4 decimals, and no
 * claude_code_only fallback of its own.
 */
export function isMarketTierEligible(form: MarketTierForm): boolean {
  const rate = form.rate_multiplier
  const n = rate === '' || rate === null || rate === undefined ? NaN : Number(rate)
  return (
    form.platform === 'anthropic' &&
    form.subscription_type === 'standard' &&
    !form.hosted_usage_enabled &&
    Number.isFinite(n) &&
    Math.round(n * 10000) > 0 &&
    (form.fallback_group_id === null || form.fallback_group_id === undefined || form.fallback_group_id === 0)
  )
}

/* ---------- 套餐 (plan) ---------- */

/** Server slug rule for a 套餐 (groups.market_plan, approval and listing plan). */
export const MARKET_PLAN_RE = /^[a-z0-9][a-z0-9_-]{0,31}$/

export function validMarketPlan(v: unknown): v is string {
  return typeof v === 'string' && MARKET_PLAN_RE.test(v)
}

type PlanGroup = Pick<AdminGroup, 'id' | 'name' | 'platform' | 'status' | 'rate_multiplier' | 'market_tier' | 'market_plan'>

/** Active market tiers that carry a 套餐 (optionally of one platform): the tiers an account can be sold in. */
export function planTiers<G extends PlanGroup>(groups: readonly G[], platform?: string): G[] {
  return groups.filter((g) => g.market_tier === true && g.status === 'active' && !!g.market_plan && (!platform || g.platform === platform))
}

/** Distinct 套餐 of those tiers, sorted: the choices offered to an administrator. */
export function marketPlanOptions(groups: readonly PlanGroup[], platform?: string): string[] {
  return [...new Set(planTiers(groups, platform).map((g) => g.market_plan as string))].sort()
}

/* ---------- Free pricing (自由价) ---------- */

interface PricedGroup {
  market_pricing?: string | null
  market_ask_min?: string | null
  market_ask_max?: string | null
  market_ask_step?: string | null
}

/** An ask (free-price) tier; older servers send no market_pricing: fixed. */
export function isAskGroup(g: PricedGroup | null | undefined): boolean {
  return g?.market_pricing === 'ask'
}

export interface AskRange {
  min: string
  max: string
  step: string
}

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

/** A price for display: trailing zeros trimmed down to 2 places ("0.2000" → "0.20"); unreadable as it came, empty "—". */
export function priceText(s: string | null | undefined): string {
  const u = rateUnits(s)
  if (u === null) return typeof s === 'string' && s.trim() ? s.trim() : '—'
  return unitsText(u, 2)
}

/** The sell price range of an ask tier group, when all three bounds are readable. */
export function groupAskRange(g: PricedGroup | null | undefined): AskRange | null {
  if (!isAskGroup(g)) return null
  const r = { min: g?.market_ask_min ?? '', max: g?.market_ask_max ?? '', step: g?.market_ask_step ?? '' }
  return rateUnits(r.min) !== null && rateUnits(r.max) !== null && rateUnits(r.step) !== null ? r : null
}

export type PriceProblem = 'empty' | 'invalid' | 'decimals'

function readPrice(input: string | null | undefined): { units: number } | { problem: PriceProblem } {
  const s = (input ?? '').trim()
  if (!s) return { problem: 'empty' }
  if (/^\d+\.\d{5,}$/.test(s)) return { problem: 'decimals' }
  const u = rateUnits(s)
  if (u === null || u <= 0) return { problem: 'invalid' }
  return { units: u }
}

/** A typed price normalised ("0.3500" → "0.35"), or null when it is not a positive decimal with ≤ 4 places. */
export function normalisePrice(input: string | null | undefined): string | null {
  const r = readPrice(input)
  return 'units' in r ? unitsText(r.units, 0) : null
}

/** Same price, compared exactly ("0.35" = "0.3500"); false when either is unreadable. */
export function samePrice(a: string | null | undefined, b: string | null | undefined): boolean {
  const x = rateUnits(a)
  return x !== null && x === rateUnits(b)
}

export type RangeProblem = PriceProblem | 'order'

/**
 * Checks an ask range as the server does: each bound > 0 with at most 4 decimals and min ≤ max (the
 * width need not be a multiple of the step). Returns the normalised bounds, or the first problem and
 * which field has it.
 */
export function checkAskRange(min: string, max: string, step: string): { range: AskRange } | { problem: RangeProblem; field: keyof AskRange } {
  const fields: Array<[keyof AskRange, string]> = [['min', min], ['max', max], ['step', step]]
  const units: Partial<Record<keyof AskRange, number>> = {}
  for (const [field, value] of fields) {
    const r = readPrice(value)
    if ('problem' in r) return { problem: r.problem, field }
    units[field] = r.units
  }
  if ((units.min as number) > (units.max as number)) return { problem: 'order', field: 'max' }
  return { range: { min: unitsText(units.min as number, 0), max: unitsText(units.max as number, 0), step: unitsText(units.step as number, 0) } }
}

export type CapProblem = PriceProblem | 'belowMin'

/** Checks a typed 最高价: > 0, ≤ 4 decimals, not below the tier's lowest sell price (above max and off-grid are fine). */
export function checkCap(input: string | null | undefined, min: string | null | undefined): { cap: string } | { problem: CapProblem } {
  const r = readPrice(input)
  if ('problem' in r) return r
  const lo = rateUnits(min)
  if (lo !== null && r.units < lo) return { problem: 'belowMin' }
  return { cap: unitsText(r.units, 0) }
}

/**
 * The group factor of a usage line: on a line sold on a free-price tier (market_pricing_mode "ask")
 * it is the locked 成交价, shown with exactly 4 decimals; other lines keep the usual 2.
 */
export function usageRateText(log: { rate_multiplier?: number | null; market_pricing_mode?: string | null } | null | undefined): { ask: boolean; text: string } {
  const ask = log?.market_pricing_mode === 'ask'
  const v = log?.rate_multiplier
  // An ask line without its 成交价 shows no made-up 1.0000x.
  if (ask && (v == null || !Number.isFinite(v))) return { ask, text: '—' }
  return { ask, text: `${(v ?? 1).toFixed(ask ? 4 : 2)}x` }
}

/** A stored 最高价 below the tier's lowest sell price (the tier minimum was raised): every save of the key is refused until it is raised. */
export function capBelowMin(cap: string | null | undefined, g: PricedGroup | null | undefined): boolean {
  const c = rateUnits(cap)
  const lo = rateUnits(groupAskRange(g)?.min)
  return isAskGroup(g) && c !== null && lo !== null && c < lo
}

/**
 * A smart switching policy the server refuses with an ask tier as the key's group: enabled, or
 * disabled but still listing groups (only a disabled, empty policy passes).
 */
export function policyBlocksAsk(policy: { enabled?: boolean; group_ids?: number[] } | null | undefined): boolean {
  return !!policy && (policy.enabled === true || (policy.group_ids?.length ?? 0) > 0)
}

type PricedUsage = { rate_multiplier?: number | null; market_pricing_mode?: string | null } | null | undefined

/** CSV rate cell of an ask line (4 decimals, empty when the 成交价 is missing); null for other lines (the caller keeps its own format). */
export function askRateCsv(log: PricedUsage): string | null {
  if (log?.market_pricing_mode !== 'ask') return null
  const v = log.rate_multiplier
  return v == null || !Number.isFinite(v) ? '' : v.toFixed(4)
}

/** CSV pricing cell: ask → the deal-price label, fixed → fixed price, missing → empty. */
export function usagePricingCsv(log: PricedUsage, t: (key: string) => string): string {
  if (log?.market_pricing_mode === 'ask') return t('usage.pricingAsk')
  if (log?.market_pricing_mode === 'fixed') return t('usage.pricingFixed')
  return ''
}

/** Key save refusals of free pricing with their own text under keys.market.errors. */
export const KEY_MARKET_ERROR_CODES = ['MARKET_CAP_REQUIRED', 'MARKET_CAP_BELOW_MIN', 'MARKET_CAP_INVALID', 'MARKET_ASK_SMART_SWITCH_FORBIDDEN'] as const

/**
 * Plain text for a key save refused by free pricing ('' when it is not one of those codes); the
 * lowest sell price comes from metadata.min when readable.
 */
export function keyMarketErrorText(err: unknown, t: (key: string, values?: Record<string, unknown>) => string): string {
  const e = (err ?? {}) as { reason?: unknown; code?: unknown; metadata?: Record<string, string> }
  const code = [e.reason, e.code].find((v): v is string => typeof v === 'string' && (KEY_MARKET_ERROR_CODES as readonly string[]).includes(v))
  if (!code) return ''
  if (code === 'MARKET_CAP_BELOW_MIN') {
    const min = e.metadata?.min
    return rateUnits(min) !== null ? t('keys.market.errors.MARKET_CAP_BELOW_MIN', { min: priceText(min) }) : t('keys.market.errors.MARKET_CAP_BELOW_MIN_NO_MIN')
  }
  return t(`keys.market.errors.${code}`)
}

/* ---------- Errors ---------- */

/** Server error codes with their own message under market.errors. */
export const MARKET_ADMIN_ERROR_CODES = [
  'INVALID_MARKET_TIER',
  'MARKET_TIER_FALLBACK',
  'MARKET_TIER_RATE_OVERRIDE',
  'MARKET_TIER_GUARD_UNAVAILABLE',
  'MARKET_MEMBERSHIP_CONFLICT',
  'MARKET_LISTING_NOT_FOUND',
  'MARKET_ACCOUNT_NO_OWNER',
  'MARKET_INVALID_TIER',
  'MARKET_INVALID_PARAMS',
  'MARKET_ACCOUNT_NOT_ELIGIBLE',
  'MARKET_PLAN_REQUIRES_TIER',
  'MARKET_PLAN_UNKNOWN',
  'MARKET_PLAN_INVALID',
  'MARKET_PRICING_IMMUTABLE',
  'MARKET_ASK_RANGE_INVALID',
  'MARKET_ASK_ROUTING_FORBIDDEN',
  'MARKET_ASK_OVERRIDE_FORBIDDEN',
  'MARKET_ASK_ADMIN_MEMBER_FORBIDDEN',
  'MARKET_CAP_REQUIRED',
  'MARKET_CAP_BELOW_MIN',
  'MARKET_CAP_INVALID',
  'MARKET_ASK_SMART_SWITCH_FORBIDDEN',
  'MARKET_EARNING_REVERSE_SCOPE_REQUIRED',
  'MARKET_EARNING_REVERSE_AS_OF_INVALID',
  'MARKET_EARNING_NOTE_TOO_LONG',
  'MARKET_EARNING_INVALID_QUERY',
  'MARKET_EARNING_UNAVAILABLE'
] as const

/** The market error code of a rejected call, or ''. */
export function marketErrorCode(err: unknown): string {
  const e = (err ?? {}) as { reason?: unknown; code?: unknown }
  for (const v of [e.reason, e.code]) {
    if (typeof v === 'string' && (MARKET_ADMIN_ERROR_CODES as readonly string[]).includes(v)) return v
  }
  return ''
}

/**
 * Message for a failed market-related admin call: a known code gets its
 * plain-language text, plus the server's own wording for the codes whose
 * detail is only there (which parameter, why not eligible); anything else
 * gets the server message, or the fallback.
 */
export function marketErrorText(err: unknown, t: (key: string) => string, fallback: string): string {
  const code = marketErrorCode(err)
  const message = (err as { message?: unknown } | null)?.message
  const server = typeof message === 'string' ? message.trim() : ''
  if (code) {
    const text = t(`market.errors.${code}`)
    // These carry the exact bound / reason only in the server wording.
    return server && (code === 'MARKET_INVALID_PARAMS' || code === 'MARKET_ACCOUNT_NOT_ELIGIBLE') ? `${text}（${server}）` : text
  }
  return server || fallback
}

/* ---------- Settings ---------- */

/** Exact decimal places of a finite number as typed (0.2 → 1, 0.1234 → 4). */
function decimals(n: number): number {
  const s = String(n)
  if (/e-/i.test(s)) {
    const [base, exp] = s.toLowerCase().split('e-')
    return (base.split('.')[1]?.length ?? 0) + Number(exp)
  }
  return s.split('.')[1]?.length ?? 0
}

/** 0 ≤ x ≤ 1 with at most 4 decimals; 0 is valid (no cut). */
export function validCutRate(v: unknown): boolean {
  return typeof v === 'number' && Number.isFinite(v) && v >= 0 && v <= 1 && decimals(v) <= 4
}

/** 0.01 ≤ x ≤ 10000 with at most 2 decimals. */
export function validMinConvert(v: unknown): boolean {
  return typeof v === 'number' && Number.isFinite(v) && v >= 0.01 && v <= 10000 && decimals(v) <= 2
}

export function validIntIn(v: unknown, min: number, max: number): boolean {
  return typeof v === 'number' && Number.isInteger(v) && v >= min && v <= max
}

export const MARKET_FREEZE_DAYS_MAX = 90
/** Owner 自用 / 共享 switch cooldown, hours (0 = no limit). */
export const MARKET_SWITCH_COOLDOWN_MAX = 168
/** Minimum minutes between two sell price changes of one listing (0 = no limit). */
export const MARKET_ASK_CHANGE_INTERVAL_MAX = 1440
