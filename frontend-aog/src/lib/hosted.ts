import type { ClaudePlanKind, HostedUsageSummary, HostedWindow, OwnedAccount, PlanKind } from '@/api/hosted'
import { isZeroDecimal, parseDecimal, rate, sumDecimals } from './format'
import { fromUnits, groupAskRange, isAskGroup, listPercent, rateUnits } from './market'
import { platformMeta, type SupportedPlatform } from './platforms'

/**
 * Date range for the hosted-account usage API: local calendar days in the UI,
 * a half-open UTC window [start of first day, start of the day after the last
 * day) on the wire, at most 31 days long (the server rejects longer spans).
 */

export const MAX_SPAN_DAYS = 31
const DAY_MS = 86_400_000

export type RangeProblem = 'invalid' | 'inverted' | 'tooLong'

/** Local midnight of a YYYY-MM-DD date, or null when the string is not a real date. */
export function localMidnight(ymd: string): Date | null {
  const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(ymd)
  if (!m) return null
  const [y, mo, d] = [Number(m[1]), Number(m[2]) - 1, Number(m[3])]
  const date = new Date(y, mo, d)
  // Rejects 2026-02-30 and the like, which Date would roll over.
  if (date.getFullYear() !== y || date.getMonth() !== mo || date.getDate() !== d) return null
  return date
}

/** RFC3339 in UTC without fractional seconds. */
export function rfc3339(d: Date): string {
  return d.toISOString().replace(/\.\d{3}Z$/, 'Z')
}

/** Why a from/to pair cannot be sent, or null when it can. */
export function rangeProblem(from: string, to: string): RangeProblem | null {
  const start = localMidnight(from)
  const last = localMidnight(to)
  if (!start || !last) return 'invalid'
  if (last < start) return 'inverted'
  const end = new Date(last.getFullYear(), last.getMonth(), last.getDate() + 1)
  // Both the calendar days and the real length must fit (a DST change can add an hour).
  const days = Math.round((end.getTime() - start.getTime()) / DAY_MS)
  if (days > MAX_SPAN_DAYS || end.getTime() - start.getTime() > MAX_SPAN_DAYS * DAY_MS) return 'tooLong'
  return null
}

/** Inclusive local days from..to as the API's half-open UTC window; null when invalid. */
export function utcWindow(from: string, to: string): { start: string; end: string } | null {
  if (rangeProblem(from, to)) return null
  const start = localMidnight(from) as Date
  const last = localMidnight(to) as Date
  const end = new Date(last.getFullYear(), last.getMonth(), last.getDate() + 1)
  return { start: rfc3339(start), end: rfc3339(end) }
}

/* ---------- Hosted groups (own-account hosting) ---------- */

interface RatedGroup {
  id: number
  rate_multiplier: number
  hosted_usage_enabled?: boolean
  market_pricing?: string | null
  market_ask_min?: string | null
  market_ask_max?: string | null
  market_ask_step?: string | null
}

export function isHostedGroup(g: { hosted_usage_enabled?: boolean } | null | undefined): boolean {
  return g?.hosted_usage_enabled === true
}

/**
 * The rate a key on this group is billed at. A hosted group's rate is its
 * service fee (standard price × rate); user overrides never apply to it.
 */
export function groupRate(g: RatedGroup, overrides: Record<number, number>): number {
  return isHostedGroup(g) ? g.rate_multiplier : overrides[g.id] ?? g.rate_multiplier
}

/** A fee rate as "1.2" (no trailing zeros, at most 4 decimals). */
export function feeRate(value: number): string {
  return String(Number(value.toFixed(4)))
}

/** A fee rate as a percentage of the standard price: 0.01 → "1", 0.0125 → "1.25". */
export function feePercent(value: number): string {
  return String(Number((value * 100).toFixed(2)))
}

type Translate = (key: string, named: Record<string, unknown>) => string

/**
 * The name a signed-in user sees for a group. An owner's hosting group gets a
 * fixed label ("我的托管号"): its real name has to be unique site-wide, so it is
 * an admin identifier (it carries the owner's e-mail local part), not a name to
 * show the owner.
 */
export function groupLabel(g: { name?: string; hosted_usage_enabled?: boolean } | null | undefined, t: Translate): string {
  if (isHostedGroup(g)) return t('keys.myHosted', {})
  return g?.name ?? ''
}

/**
 * What a group costs, for key lists and pickers: "×0.8", the hosting fee / "not charged" for hosted
 * groups, or the sellers' price range of a free-price (ask) tier as percents of the official price
 * ("号主定价：官方价的 3%–30%"): there the price is the seller's, so neither the group rate nor a user
 * override applies.
 */
export function groupRateText(g: RatedGroup, overrides: Record<number, number>, t: Translate): string {
  if (isAskGroup(g)) {
    const r = groupAskRange(g)
    const lo = r && listPercent(r.min)
    const hi = r && listPercent(r.max)
    return lo && hi ? t('keys.market.askGroupRate', { min: lo, max: hi }) : t('keys.market.askGroupRateNoRange', {})
  }
  const r = groupRate(g, overrides)
  if (!isHostedGroup(g)) return rate(r)
  return r > 0 ? t('keys.hostedFee', { rate: feeRate(r) }) : t('keys.hostedFree', {})
}

/* ---------- Owned accounts (我的托管号) ---------- */

type OwnedLabelFields = Pick<OwnedAccount, 'account_id' | 'application_name' | 'upstream_email'>

function clean(s: string | null | undefined): string {
  return typeof s === 'string' ? s.trim() : ''
}

/**
 * What an account is called: the name I gave it when submitting it, else its upstream login, else
 * 托管号 #id in the page's language (the server's display_name is that same fixed label, in Chinese).
 */
export function accountTitle(a: OwnedLabelFields, t: Translate): string {
  return clean(a.application_name) || clean(a.upstream_email) || t('hosted.accountRef', { id: a.account_id })
}

/** The upstream login when it is not already the title (shown under it). */
export function accountEmailLine(a: OwnedLabelFields, t: Translate): string {
  const email = clean(a.upstream_email)
  return email && email !== accountTitle(a, t) ? email : ''
}

/** An account by id, also one not (or no longer) in my list: 托管号 #id. */
export function accountLabelById(list: readonly OwnedLabelFields[], id: number, t: Translate): string {
  const a = list.find((x) => x.account_id === id)
  return a ? accountTitle(a, t) : t('hosted.accountRef', { id })
}

const PLAN_NAMES: Record<string, string> = { pro: 'Pro', max: 'Max', ultra: 'Ultra' }

/** A 套餐 slug for people: pro → Pro, max → Max, ultra → Ultra; others get a capital first letter. */
export function planName(slug: string | null | undefined): string {
  const s = clean(slug)
  if (!s) return ''
  return PLAN_NAMES[s.toLowerCase()] ?? s.charAt(0).toUpperCase() + s.slice(1)
}

/** The five real Claude plans, in the order the owner picks from: the individual plans first, then the Team seats. */
export const PLAN_KINDS: readonly ClaudePlanKind[] = ['pro', 'max', 'ultra', 'team_standard', 'team_premium']

/** Per-platform selectable plan kinds for self-onboarding. */
export const PLAN_KINDS_BY_PLATFORM: Record<SupportedPlatform, readonly PlanKind[]> = {
  anthropic: PLAN_KINDS,
  openai: ['codex_plus', 'codex_pro', 'codex_team'],
  antigravity: ['agy_standard', 'agy_pro', 'agy_ultra'],
  grok: ['grok_pro', 'grok_heavy']
}

/** Plan kinds available for one platform (defaults to Claude kinds for unknown platforms). */
export function planKindsForPlatform(platform: string | null | undefined): readonly PlanKind[] {
  if (platform === 'anthropic' || platform === 'openai' || platform === 'antigravity' || platform === 'grok') {
    return PLAN_KINDS_BY_PLATFORM[platform]
  }
  return PLAN_KINDS
}

const PLAN_KIND_NAMES = new Map<string, string>([
  ['pro', 'Pro'],
  ['team_standard', 'Team Standard'],
  ['max', 'Max'],
  ['team_premium', 'Team Premium'],
  ['ultra', 'Ultra'],
  ['codex_plus', 'Codex Plus'],
  ['codex_pro', 'Codex Pro'],
  ['codex_team', 'Codex Team'],
  ['agy_standard', 'Antigravity Standard'],
  ['agy_pro', 'Antigravity Pro'],
  ['agy_ultra', 'Antigravity Ultra'],
  ['grok_pro', 'Grok Pro'],
  ['grok_heavy', 'Grok Heavy']
])

/** A declared kind for people ("Team Standard", "Codex Plus"); '' when absent or unknown (the caller shows 未标注). */
export function planKindName(kind: string | null | undefined): string {
  return (typeof kind === 'string' && PLAN_KIND_NAMES.get(kind)) || ''
}

const SELL_PLAN_NAMES = new Map<string, string>([
  ['pro', 'Pro/Standard'],
  ['max', 'Max/Premium'],
  ['ultra', 'Ultra'],
  ['codex_plus', 'Codex Plus'],
  ['codex_pro', 'Codex Pro'],
  ['codex_team', 'Codex Team'],
  ['agy_standard', 'Antigravity Standard'],
  ['agy_pro', 'Antigravity Pro'],
  ['agy_ultra', 'Antigravity Ultra'],
  ['grok_pro', 'Grok Pro'],
  ['grok_heavy', 'Grok Heavy']
])

/** The 套餐 a listing sells under, named like its tiers: pro → Pro/Standard, codex_plus → Codex Plus, etc.; trimmed slug for custom plans; '' when none. */
export function sellPlanName(slug: string | null | undefined): string {
  const s = clean(slug)
  if (!s) return ''
  return SELL_PLAN_NAMES.get(s.toLowerCase()) ?? s
}

const ACCOUNT_TYPE_LABELS: Record<string, string> = {
  oauth: 'OAuth',
  'setup-token': 'Setup Token',
  apikey: 'API Key',
  upstream: 'Upstream'
}

/** Platform + auth type label for non-Anthropic hosted accounts (e.g. "Codex OAuth", "Antigravity OAuth", "Grok OAuth"). */
export function nonAnthropicKindLabel(platform: string | null | undefined, type: string | null | undefined): string {
  const p = clean(platform)
  if (!p) return ''
  const name = platformMeta(p)?.displayName ?? p
  const t = clean(type).toLowerCase()
  const typeLabel = t ? ACCOUNT_TYPE_LABELS[t] ?? '' : ''
  return typeLabel ? `${name} ${typeLabel}` : name
}

const AGY_WINDOW_KEYS = ['agy_gemini_5h', 'agy_gemini_weekly', 'agy_3p_5h', 'agy_3p_weekly'] as const
const AGY_FALLBACK_KEYS = ['agy_gemini_weekly', 'agy_3p_weekly'] as const
const GROK_WINDOW_KEYS = ['grok_daily', 'grok_weekly', 'grok_monthly', 'grok_quota'] as const

/** Main window keys shown in a folded hosted-account statement line, chosen by platform. */
export function rowLimitWindowKeys(platform: string | null | undefined, windows: readonly Pick<HostedWindow, 'key'>[]): readonly string[] {
  if (platform === 'antigravity') {
    const present = AGY_WINDOW_KEYS.filter((k) => windows.some((w) => w.key === k))
    return present.length ? present : AGY_FALLBACK_KEYS
  }
  if (platform === 'grok') {
    const present = GROK_WINDOW_KEYS.filter((k) => windows.some((w) => w.key === k))
    return present.length ? present : ['grok_quota']
  }
  return ['five_hour', 'seven_day']
}

const DEC_RE = /^(\d+)(?:\.(\d+))?$/

/** A share rate as a percentage: "0.8000" → "80%", "0.755" → "75.5%", "1" → "100%"; '' when unreadable. */
export function sharePercent(rate: string | null | undefined): string {
  const m = DEC_RE.exec(clean(rate))
  if (!m) return ''
  const frac = (m[2] ?? '').padEnd(2, '0')
  const int = `${m[1]}${frac.slice(0, 2)}`.replace(/^0+(?=\d)/, '')
  const rest = frac.slice(2).replace(/0+$/, '')
  return `${int}${rest ? `.${rest}` : ''}%`
}

/**
 * What I get for $1 of standard usage at sell price `ask` and share `share` ("0.04" × "0.8" → "0.032"),
 * exact; '' when either is unreadable.
 */
export function ownerPerDollar(ask: string | null | undefined, share: string | null | undefined): string {
  const a = rateUnits(ask)
  const m = DEC_RE.exec(clean(share))
  if (a === null || !m) return ''
  const frac = m[2] ?? ''
  // ask in 1e-4 units × share at its own scale = product at (4 + scale) decimals, brought to 10 for fromUnits.
  const product = BigInt(a) * BigInt(m[1] + frac)
  const scale = 4 + frac.length
  const ten = BigInt(10)
  const at10 = scale <= 10 ? product * ten ** BigInt(10 - scale) : product / ten ** BigInt(scale - 10)
  return fromUnits(at10, 2)
}

/** A window's sale earning when the server sent a readable one (older servers: none). */
export function windowEarning(s: HostedUsageSummary | null | undefined): string | null {
  const e = s?.owner_earning
  return typeof e === 'string' && parseDecimal(e) !== null ? e : null
}

/**
 * Whether a card shows its earning line. Only a known zero on a current account that was never given
 * sharing (market_status null) hides it. A zero on an account back to self use or revoked, or on a past
 * account (null there cannot prove it never sold), shows as $0.00. No readable earning (an older server,
 * or a field missing) always shows the line as unknown ("—") — never hidden as if it were $0.
 */
export function showsEarning(a: Pick<OwnedAccount, 'current' | 'market_status'>, s: HostedUsageSummary | null | undefined): boolean {
  const e = windowEarning(s)
  if (e === null) return true
  return !(isZeroDecimal(e) && a.current && a.market_status === null)
}

/** A current account that stopped taking requests until an administrator fixes it (status needs_attention). */
export function needsAttention(a: Pick<OwnedAccount, 'current' | 'status'>): boolean {
  return a.current && a.status === 'needs_attention'
}

/** The current accounts that need attention, in list order (the first one is where the attention line leads). */
export function attentionAccounts<T extends Pick<OwnedAccount, 'current' | 'status'>>(list: readonly T[]): T[] {
  return list.filter(needsAttention)
}

/**
 * How many accounts need attention, as far as the list on hand can tell: unknown when the last list read failed or a
 * current account came without a status (never read as "none"); none when no current account needs it (past
 * accounts never count); else the count and the first one (where the line leads).
 */
export type AttentionState = { kind: 'unknown' } | { kind: 'none' } | { kind: 'some'; count: number; first: number }
export function attentionState(list: readonly Pick<OwnedAccount, 'account_id' | 'current' | 'status'>[], failed: boolean): AttentionState {
  // A failed read first: the list on hand (even one with only past accounts) cannot say there is nothing to do.
  if (failed) return { kind: 'unknown' }
  const current = list.filter((a) => a.current)
  if (!current.length) return { kind: 'none' }
  if (current.some((a) => typeof a.status !== 'string' || a.status === '')) return { kind: 'unknown' }
  const hit = current.filter(needsAttention)
  return hit.length ? { kind: 'some', count: hit.length, first: hit[0].account_id } : { kind: 'none' }
}

/** Exactly zero as sent (a number 0, or a decimal string of zero); a missing or unreadable value is not zero. */
function knownZero(v: unknown): boolean {
  if (typeof v === 'number') return v === 0
  if (typeof v === 'string') return isZeroDecimal(v)
  return false
}

/** My own use in a period is a known zero: every value the column shows (requests, standard cost, fee) sent as zero; a missing fee is unknown. */
export function selfKnownZero(s: HostedUsageSummary | null | undefined): boolean {
  if (!s) return false
  return knownZero(s.self_requests) && knownZero(s.self_standard_cost) && knownZero(s.self_service_fee)
}

/** Buyers' use in a period is a known zero: no requests, no standard cost, and an earning sent as zero (absent = unknown). */
export function othersKnownZero(s: HostedUsageSummary | null | undefined): boolean {
  if (!s) return false
  return knownZero(s.others_requests) && knownZero(s.others_standard_cost) && knownZero(s.owner_earning)
}

type OwnerFlags = Pick<OwnedAccount, 'current' | 'market_status' | 'owner_paused' | 'withdraw_requested'>

/**
 * Every state the rules need was sent: the listing status (older servers send none) and both owner
 * flags. Without them nothing is claimed about sharing.
 */
function statusKnown(a: OwnerFlags): boolean {
  return a.market_status !== undefined && typeof a.owner_paused === 'boolean' && typeof a.withdraw_requested === 'boolean'
}

/**
 * 「你名下的 N 个托管号都在共享中」: N current accounts, every one of them listed and neither paused
 * nor withdrawn by me. null when it does not hold, there is no current account, or any status is unknown.
 */
export function allCurrentShared(list: readonly OwnerFlags[]): number | null {
  const current = list.filter((a) => a.current)
  if (!current.length || !current.every(statusKnown)) return null
  const shared = current.every((a) => a.market_status === 'listed' && a.owner_paused === false && a.withdraw_requested === false)
  return shared ? current.length : null
}

export interface HostedCounts {
  /** Listed, not paused, not withdrawn. */
  shared: number
  /** Not listed (unlisted, revoked, or never shared), not paused, not withdrawn. */
  selfUse: number
  paused: number
  /** I asked for it to be taken off the platform. */
  stopping: number
}

/** Current accounts by state for the overview; null when any market status is unknown (older server). */
export function hostedCounts(list: readonly OwnerFlags[]): HostedCounts | null {
  const current = list.filter((a) => a.current)
  if (!current.every(statusKnown)) return null
  const out: HostedCounts = { shared: 0, selfUse: 0, paused: 0, stopping: 0 }
  for (const a of current) {
    if (a.withdraw_requested === true) out.stopping++
    else if (a.owner_paused === true) out.paused++
    else if (a.market_status === 'listed') out.shared++
    else if (a.market_status === null || a.market_status === 'unlisted' || a.market_status === 'revoked') out.selfUse++
  }
  return out
}

/**
 * Sale earnings of the last 7 days over every listed account (current and past), reversals included:
 * an exact decimal string, may be negative. null when there is no account or any card lacks it.
 */
export function sevenDayEarnings(list: readonly Pick<OwnedAccount, 'last_7d'>[]): string | null {
  if (!list.length) return null
  const values = list.map((a) => windowEarning(a.last_7d))
  return values.includes(null) ? null : sumDecimals(values)
}
