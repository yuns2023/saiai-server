/**
 * Sharing market, owner side. Each owned account is either 自用 (not on the
 * market) or 共享 (sold on a market tier of its 套餐 to other users; my own
 * hosted key then no longer uses it). An administrator assigns the 套餐 once;
 * I switch between the two, at most once per `cooldown_hours`. Sales earn me a
 * share that is frozen for a while, then can be converted into ordinary
 * balance. Nothing here ever names a buyer.
 *
 * Free pricing (自由价): an ask tier has no fixed price. Listing there needs
 * my sell price (ask_rate, a multiple of the standard price on the tier's
 * grid); buyers pay the sell price of the account that served them. Changing
 * the price while listed is not a 共享 / 自用 switch, but has its own minimum
 * interval (next_ask_change_at).
 *
 * Field names follow the server DTOs exactly:
 * - /hosted/owned-accounts/:id/market → service.OwnerMarketView
 * - /hosted/earnings[/entries|/convert|/daily] → service.OwnerEarningsView,
 *   OwnerEarningEntriesPage, OwnerEarningConvertView, the per-day table
 * Amounts are exact decimal strings; never parse them into floats for math.
 */
import { api } from './client'
import type { HostedWindow } from './hosted'

export type MarketListingStatus = 'not_configured' | 'unlisted' | 'listed' | 'revoked'

/** fixed: the tier's own rate; ask (自由价): the owner sets a sell price within the tier's range. */
export type MarketPricing = 'fixed' | 'ask'

export interface MarketTierOption {
  group_id: number
  name: string
  /** The fixed price of a fixed tier; not used for an ask tier. */
  rate_multiplier: number
  /** Still a live, active tier. */
  available: boolean
  /** The account is already in this tier through the administrator: it cannot be listed there. */
  admin_member: boolean
  /** Absent on older servers = fixed. */
  pricing?: MarketPricing | string
  /** Ask tiers: the allowed sell price range and grid (decimal strings, multiples of the standard price); null for fixed. */
  ask_min?: string | null
  ask_max?: string | null
  ask_step?: string | null
}

/** shared ⇔ status "listed". */
export type MarketMode = 'self_use' | 'shared'

export interface OwnerPlanKindOption {
  kind: string
  market_plan: string
}

export interface OwnerMarketView {
  account_id: number
  market_enabled: boolean
  status: MarketListingStatus | string
  selected_group_id: number | null
  version: number
  /** 套餐 slug set by an administrator (e.g. "max"); null: the account cannot be shared. */
  plan: string | null
  mode: MarketMode | string
  /** At most one switch per this many hours; 0 = no limit. */
  cooldown_hours: number
  /** RFC3339 (database time); null = may switch now. */
  next_switch_at: string | null
  /** Tiers of the account's 套餐. */
  allowed_tiers: MarketTierOption[]
  /** Reason codes why it cannot switch now (see lib/market reasonKey). */
  unavailable_reasons: string[]
  /** May switch to 共享 now. */
  can_list: boolean
  /** May switch back to 自用 now. */
  can_unlist: boolean
  /** Upstream limit windows, same shape as the owned-accounts list (five_hour / seven_day); missing = unknown. */
  upstream_windows: HostedWindow[]
  /** My sell price (decimal string) while listed in an ask tier; null otherwise. */
  ask_rate?: string | null
  /** RFC3339: the sell price may not change before this; null = may change now. */
  next_ask_change_at?: string | null
  /** The site lets owners list in ask tiers and change their sell price (unlisting is always possible). */
  free_pricing_enabled?: boolean
  /**
   * My share of what buyers pay at the current platform cut (1 − cut, "0.8000"): display only, the cut at
   * settlement decides. Absent (older server) or unreadable: null.
   */
  owner_share_rate?: string | null
  /**
   * 同档报价排名: 1 + listed accounts in my tier with a strictly lower sell price (ties share a rank), out of
   * ask_rank_total (me included). Both null unless I am listed at a free price; never anyone else's price.
   */
  ask_rank?: number | null
  ask_rank_total?: number | null
  /** Administrator locked the account's plan against owner self-service changes. */
  plan_locked?: boolean
  /** Anti-arbitrage cooldown (hours) between owner self-service plan changes. */
  plan_change_cooldown_hours?: number
  /** RFC3339 (database time): plan may not be changed by the owner before this; null = allowed now. */
  next_plan_change_at?: string | null
  /** True when the owner may change the plan now (self-use, unlocked, outside cooldown). */
  can_change_plan?: boolean
  /** Selectable plan kinds for this account's platform that currently have active compatible tiers. */
  available_plan_kinds?: OwnerPlanKindOption[]
}

/**
 * group_id only when the 套餐 has more than one tier (else the server picks the only one); an ask
 * tier always names its group and carries the sell price (also for a price change while listed).
 */
export type OwnerMarketUpdate = { listed: true; group_id?: number; ask_rate?: string } | { listed: false }

export interface OwnerEarnings {
  frozen: string
  available: string
  converted_total: string
  min_convert: string
  as_of: string
  /**
   * Net amount sent out by payouts to my wallet (in progress + paid; refunds and cancellations
   * subtracted). Absent from older servers: unknown, never 0.
   */
  payout_total?: string
}

/** payout: money sent (or being sent) to my wallet (< 0); payout_refund: a payout that came back (> 0). */
export type EarningKind = 'accrue' | 'reverse' | 'convert' | 'payout' | 'payout_refund'
/** Payout rows: payout_pending / paid / refunded; a payout_refund row: refund. */
export type EarningStatus = 'frozen' | 'available' | 'reversed' | 'converted' | 'payout_pending' | 'paid' | 'refunded' | 'refund'

export interface OwnerEarningEntry {
  id: number
  kind: EarningKind | string
  /** Signed: accrue > 0, reverse / convert < 0. */
  amount: string
  status: EarningStatus | string
  available_at: string | null
  created_at: string
  account_id: number | null
  model: string | null
  /** The sell price this sale was made at (ask tiers); null / absent for fixed tiers. */
  ask_rate?: string | null
  /** The payout request of a payout / payout_refund row; null otherwise. */
  payout_request_id?: number | null
}

/** One local day × one account of my sales (accrue + reverse; conversions are not per account). */
export interface OwnerEarningDay {
  /** Local date (the timezone sent), YYYY-MM-DD. */
  date: string
  account_id: number
  /** Number of sales (positive accruals); null when the server sent none readable (unknown, never 0). */
  sales: number | null
  /** Standard price of those sales (decimal string). */
  standard_cost: string
  /** Signed: accruals + reversals = frozen_amount + available_amount. */
  amount: string
  frozen_amount: string
  /** Past its freeze at as_of (not the same as convertible: the summary decides that). */
  available_amount: string
}

export interface OwnerEarningsDaily {
  as_of: string
  items: OwnerEarningDay[]
}

export interface OwnerEarningEntriesPage {
  items: OwnerEarningEntry[]
  next_cursor: number | null
}

export interface ConvertResult {
  entry_id: number
  request_id: string
  amount: string
  created_at: string
  /** The same request id was already converted: nothing new happened. */
  replayed: boolean
}

function accountPath(accountId: number): string {
  return `/hosted/owned-accounts/${encodeURIComponent(String(accountId))}/market`
}

/** A rank pair is shown only when both are whole numbers with 1 ≤ rank ≤ total; anything else is "no rank". */
function rankPair(v: OwnerMarketView): { ask_rank: number | null; ask_rank_total: number | null } {
  const r = v.ask_rank
  const n = v.ask_rank_total
  const whole = (x: unknown): x is number => typeof x === 'number' && Number.isInteger(x) && x >= 1
  return whole(r) && whole(n) && r <= n ? { ask_rank: r, ask_rank_total: n } : { ask_rank: null, ask_rank_total: null }
}

function normalisePlanKindOptions(raw: unknown): OwnerPlanKindOption[] {
  if (!Array.isArray(raw)) return []
  return raw.filter(
    (x): x is OwnerPlanKindOption =>
      !!x && typeof x === 'object' && typeof (x as OwnerPlanKindOption).kind === 'string' && !!(x as OwnerPlanKindOption).kind && typeof (x as OwnerPlanKindOption).market_plan === 'string' && !!(x as OwnerPlanKindOption).market_plan
  )
}

function normaliseView(v: OwnerMarketView): OwnerMarketView {
  const hours = v.cooldown_hours
  const planHours = v.plan_change_cooldown_hours
  return {
    ...v,
    selected_group_id: v.selected_group_id ?? null,
    plan: typeof v.plan === 'string' && v.plan ? v.plan : null,
    mode: v.mode ?? (v.status === 'listed' ? 'shared' : 'self_use'),
    cooldown_hours: typeof hours === 'number' && Number.isFinite(hours) && hours > 0 ? hours : 0,
    next_switch_at: v.next_switch_at ?? null,
    allowed_tiers: v.allowed_tiers ?? [],
    unavailable_reasons: v.unavailable_reasons ?? [],
    can_list: v.can_list === true,
    can_unlist: v.can_unlist === true,
    upstream_windows: Array.isArray(v.upstream_windows) ? v.upstream_windows : [],
    ask_rate: typeof v.ask_rate === 'string' && v.ask_rate ? v.ask_rate : null,
    next_ask_change_at: v.next_ask_change_at ?? null,
    free_pricing_enabled: v.free_pricing_enabled === true,
    owner_share_rate: typeof v.owner_share_rate === 'string' && /^\d+(\.\d+)?$/.test(v.owner_share_rate.trim()) ? v.owner_share_rate.trim() : null,
    plan_locked: v.plan_locked === true,
    plan_change_cooldown_hours: typeof planHours === 'number' && Number.isFinite(planHours) && planHours > 0 ? planHours : 0,
    next_plan_change_at: typeof v.next_plan_change_at === 'string' && v.next_plan_change_at ? v.next_plan_change_at : null,
    can_change_plan: v.can_change_plan === true,
    available_plan_kinds: normalisePlanKindOptions(v.available_plan_kinds),
    ...rankPair(v)
  }
}

/** A row is kept even with unreadable fields: they show (and total) as unknown "—", never as 0. */
function normaliseDay(d: OwnerEarningDay): OwnerEarningDay | null {
  if (!d || typeof d.date !== 'string' || !/^\d{4}-\d{2}-\d{2}$/.test(d.date) || typeof d.account_id !== 'number') return null
  const str = (x: unknown) => (typeof x === 'string' ? x : '')
  return {
    date: d.date,
    account_id: d.account_id,
    sales: typeof d.sales === 'number' && Number.isInteger(d.sales) && d.sales >= 0 ? d.sales : null,
    standard_cost: str(d.standard_cost),
    amount: str(d.amount),
    frozen_amount: str(d.frozen_amount),
    available_amount: str(d.available_amount)
  }
}

export const marketApi = {
  async getListing(accountId: number): Promise<OwnerMarketView> {
    const { data } = await api.get<OwnerMarketView>(accountPath(accountId))
    return normaliseView(data)
  },
  async setListing(accountId: number, body: OwnerMarketUpdate): Promise<OwnerMarketView> {
    const { data } = await api.put<OwnerMarketView>(accountPath(accountId), body)
    return normaliseView(data)
  },
  async changePlan(accountId: number, planKind: string): Promise<OwnerMarketView> {
    const { data } = await api.put<OwnerMarketView>(`${accountPath(accountId)}/plan`, { plan_kind: planKind })
    return normaliseView(data)
  },
  async earnings(): Promise<OwnerEarnings> {
    const { data } = await api.get<OwnerEarnings>('/hosted/earnings')
    return data
  },
  /** My sales per local day and account, the last `days` days (1..31) in `timezone` (IANA; the server falls back if invalid). */
  async daily(days: number, timezone: string): Promise<OwnerEarningsDaily> {
    const { data } = await api.get<OwnerEarningsDaily>('/hosted/earnings/daily', { params: { days, timezone } })
    // The server always sends an array (possibly empty): anything else is not "no sales", it is an unreadable answer.
    if (!Array.isArray(data?.items)) throw { status: 0, code: 'MALFORMED', message: 'unreadable daily earnings' }
    const items = data.items.map(normaliseDay)
    // A row that cannot be placed (no date or account) would silently drop out of the totals: unreadable too.
    if (items.some((d) => d === null)) throw { status: 0, code: 'MALFORMED', message: 'unreadable daily earnings row' }
    return { as_of: typeof data?.as_of === 'string' ? data.as_of : '', items: items as OwnerEarningDay[] }
  },
  async entries(cursor: number | null, limit = 20): Promise<OwnerEarningEntriesPage> {
    const params: Record<string, number> = { limit }
    if (cursor != null) params.cursor = cursor
    const { data } = await api.get<OwnerEarningEntriesPage>('/hosted/earnings/entries', { params })
    return { items: data?.items ?? [], next_cursor: data?.next_cursor ?? null }
  },
  /** `requestId` is the idempotency key: reuse it when retrying the same conversion. */
  async convert(amount: string, requestId: string): Promise<ConvertResult> {
    const { data } = await api.post<ConvertResult>('/hosted/earnings/convert', { amount, request_id: requestId })
    return data
  }
}
