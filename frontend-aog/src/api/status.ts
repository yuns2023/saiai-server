/**
 * Public status read (GET /api/v1/status).
 *
 * Deliberately not the shared axios client: that one adds the bearer token, a
 * `timezone` query on GET and runs the session refresh on 401. The status page
 * must read the same for everyone, signed in or not, so this is a bare,
 * credential-less fetch that unwraps the { code, message, data } envelope.
 */
import { API_BASE_URL } from './client'
import { rateUnits } from '@/lib/market'
import { isSupportedPlatform, type SupportedPlatform } from '@/lib/platforms'

export type TierState = 'available' | 'busy' | 'closed' | 'unknown'

/** A price-ladder step's state: ≥ 3 accounts could take a new device / 1–2 / none / not verified. */
export type StepState = 'ample' | 'tight' | 'none' | 'unknown'

/** One step of a plan's price ladder: a 最高价 from the plan's configuration (never an owner's price). */
export interface PriceStep {
  /** Decimal multiple of the official price, e.g. "0.1500". */
  max_rate: string
  /** Unrecognised server values are already mapped to "unknown". */
  state: StepState
}

export interface StatusTier {
  id: number
  platform: SupportedPlatform
  name: string
  /** Unrecognised server values are already mapped to "unknown". */
  state: TierState
  /**
   * The plan's price ladder, ascending; absent = no data (maintenance, an older server, a plan without a valid
   * price range, or a ladder this client cannot read). Never an empty array.
   */
  price_steps?: PriceStep[]
}

export interface StatusNotice {
  text: string
  starts_at: string | null
  ends_at: string | null
}

export interface StatusSnapshot {
  /** RFC 3339, the real sample time of the supply check. */
  generated_at: string
  maintenance: { active: boolean; message: string }
  notice: StatusNotice | null
  tiers: StatusTier[]
}

/** ok: a verified snapshot; disabled: the site has no status page (404); error: anything else. */
export type StatusResult = { kind: 'ok'; data: StatusSnapshot } | { kind: 'disabled' } | { kind: 'error' }

const STATES: readonly string[] = ['available', 'busy', 'closed', 'unknown']
const STEP_STATES: readonly string[] = ['ample', 'tight', 'none', 'unknown']
const TIMEOUT_MS = 15_000

const isObj = (v: unknown): v is Record<string, unknown> => !!v && typeof v === 'object' && !Array.isArray(v)
/** RFC 3339 date-time with an explicit offset; a bare date or zone-less time is not a sample time. */
const RFC3339 = /^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2}):(\d{2})(\.\d+)?(Z|[+-](\d{2}):(\d{2}))$/i
/** Well-formed and a real moment: no 24:00:00, Feb 30 or +25:00 offsets (round-trip of the components). */
function isTime(v: unknown): v is string {
  if (typeof v !== 'string') return false
  const m = RFC3339.exec(v)
  if (!m) return false
  const [y, mo, d, h, mi, s] = m.slice(1, 7).map(Number)
  if (h > 23 || mi > 59 || s > 59) return false
  if (m[9] !== undefined && (Number(m[9]) > 23 || Number(m[10]) > 59)) return false
  const day = new Date(Date.UTC(y, mo - 1, d))
  if (day.getUTCFullYear() !== y || day.getUTCMonth() !== mo - 1 || day.getUTCDate() !== d) return false
  return !Number.isNaN(Date.parse(v))
}
/** Present and either null or a time (the contract always sends both window ends). */
const timeOrNull = (v: unknown): v is string | null => v === null || isTime(v)

/**
 * A tier's ladder, or undefined (no data). The ladder is optional: a malformed one is dropped on its own (the
 * plan shows "—"), it never takes the rest of the page down. Steps must be strictly ascending positive rates.
 */
function parseSteps(raw: unknown): PriceStep[] | undefined {
  if (!Array.isArray(raw) || raw.length === 0) return undefined
  const out: PriceStep[] = []
  let last = -1
  for (const st of raw) {
    if (!isObj(st) || typeof st.max_rate !== 'string' || typeof st.state !== 'string') return undefined
    // A market rate as the server writes it (≤ 6 integer digits, ≤ 4 decimals), positive and ascending.
    const u = rateUnits(st.max_rate)
    if (u === null || u <= 0 || u <= last) return undefined
    last = u
    out.push({ max_rate: st.max_rate, state: (STEP_STATES.includes(st.state) ? st.state : 'unknown') as StepState })
  }
  return out
}

function parseTierPlatform(raw: unknown): SupportedPlatform | null {
  if (raw === undefined) return 'anthropic'
  return isSupportedPlatform(raw as string) ? (raw as SupportedPlatform) : null
}

/** Validates the `data` payload; null when anything required is missing or mistyped. */
export function parseSnapshot(raw: unknown): StatusSnapshot | null {
  if (!isObj(raw) || !isTime(raw.generated_at) || !Array.isArray(raw.tiers)) return null
  const m = raw.maintenance
  // Every field the contract sends is required; a missing one means this is not the response we know.
  if (!isObj(m) || typeof m.active !== 'boolean' || typeof m.message !== 'string') return null
  if (!('notice' in raw)) return null

  let notice: StatusNotice | null = null
  if (raw.notice !== null) {
    const n = raw.notice
    if (!isObj(n) || typeof n.text !== 'string' || !timeOrNull(n.starts_at) || !timeOrNull(n.ends_at)) return null
    notice = { text: n.text, starts_at: n.starts_at, ends_at: n.ends_at }
  }

  const tiers: StatusTier[] = []
  for (const t of raw.tiers) {
    if (!isObj(t) || typeof t.id !== 'number' || typeof t.name !== 'string' || typeof t.state !== 'string') return null
    const platform = parseTierPlatform(t.platform)
    if (!platform) return null
    // Contract: during maintenance every tier is closed; anything else is a response we cannot trust.
    if (m.active && t.state !== 'closed') return null
    const tier: StatusTier = { id: t.id, platform, name: t.name, state: (STATES.includes(t.state) ? t.state : 'unknown') as TierState }
    // No supply check runs in maintenance: a ladder sent with it is ignored.
    const steps = m.active ? undefined : parseSteps(t.price_steps)
    if (steps) tier.price_steps = steps
    tiers.push(tier)
  }

  return {
    generated_at: raw.generated_at,
    maintenance: { active: m.active, message: m.message },
    notice,
    tiers
  }
}

export async function fetchStatus(): Promise<StatusResult> {
  const ctrl = new AbortController()
  const timer = setTimeout(() => ctrl.abort(), TIMEOUT_MS)
  try {
    const res = await fetch(`${API_BASE_URL.replace(/\/+$/, '')}/status`, {
      method: 'GET',
      credentials: 'omit',
      cache: 'no-store',
      headers: { Accept: 'application/json' },
      signal: ctrl.signal
    })
    if (res.status === 404) return { kind: 'disabled' }
    if (res.status !== 200) return { kind: 'error' }
    const body: unknown = await res.json()
    if (!isObj(body) || body.code !== 0) return { kind: 'error' }
    const data = parseSnapshot(body.data)
    return data ? { kind: 'ok', data } : { kind: 'error' }
  } catch {
    return { kind: 'error' }
  } finally {
    clearTimeout(timer)
  }
}

/* ---------------------------------------------------------------------------
 * Availability section (GET /api/v1/status/availability): per public tier, 24
 * UTC hourly and 30 UTC daily buckets, oldest first. Same bare fetch as above.
 * ------------------------------------------------------------------------- */

export type AvailabilityState = 'ok' | 'degraded' | 'major' | 'no_data'

export interface AvailabilityBucket {
  /** RFC 3339 UTC start of the hour / day. */
  start: string
  /** The current hour / today: the state only, every number null. */
  partial: boolean
  /** Unrecognised server values are already mapped to "no_data". */
  state: AvailabilityState
  success_pct: number | null
  capacity_pct: number | null
  error_pct: number | null
  latency_p50_ms: number | null
  latency_p95_ms: number | null
}

export interface AvailabilityTier {
  id: number
  platform: SupportedPlatform
  name: string
  hours: AvailabilityBucket[]
  days: AvailabilityBucket[]
}

export interface AvailabilitySnapshot {
  generated_at: string
  /** The site's collection start; null = no data collected yet. */
  coverage_start: string | null
  tiers: AvailabilityTier[]
}

export type AvailabilityResult = { kind: 'ok'; data: AvailabilitySnapshot } | { kind: 'disabled' } | { kind: 'error' }

export const AVAILABILITY_HOURS = 24
export const AVAILABILITY_DAYS = 30
const AVAILABILITY_STATES: readonly string[] = ['ok', 'degraded', 'major', 'no_data']

const pctOrNull = (v: unknown): v is number | null => v === null || (typeof v === 'number' && Number.isFinite(v) && v >= 0 && v <= 100)
const msOrNull = (v: unknown): v is number | null => v === null || (typeof v === 'number' && Number.isFinite(v) && v >= 0)

function parseBucket(raw: unknown): AvailabilityBucket | null {
  if (!isObj(raw) || !isTime(raw.start) || typeof raw.partial !== 'boolean' || typeof raw.state !== 'string') return null
  const { success_pct: s, capacity_pct: c, error_pct: e, latency_p50_ms: p50, latency_p95_ms: p95 } = raw
  // Every number field is part of the contract (null when absent), never omitted.
  if (!pctOrNull(s) || !pctOrNull(c) || !pctOrNull(e) || !msOrNull(p50) || !msOrNull(p95)) return null
  const state = (AVAILABILITY_STATES.includes(raw.state) ? raw.state : 'no_data') as AvailabilityState
  // A partial or no-data bucket never shows a number, whatever was sent.
  const numbers = !raw.partial && state !== 'no_data'
  // A closed colored bucket carries all three rates; latency comes as a pair.
  if (numbers && (s === null || c === null || e === null)) return null
  if ((p50 === null) !== (p95 === null)) return null
  return {
    start: raw.start,
    partial: raw.partial,
    state,
    success_pct: numbers ? s : null,
    capacity_pct: numbers ? c : null,
    error_pct: numbers ? e : null,
    latency_p50_ms: numbers ? p50 : null,
    latency_p95_ms: numbers ? p95 : null
  }
}

const HOUR_MS = 3_600_000
const DAY_MS = 86_400_000

/** The bucket starts the contract implies for generated_at: oldest first, the last one is the current UTC hour / day. */
function expectedStarts(generatedAt: string, n: number, step: number): number[] {
  const last = Math.floor(Date.parse(generatedAt) / step) * step
  return Array.from({ length: n }, (_, i) => last - (n - 1 - i) * step)
}

function parseBuckets(raw: unknown, generatedAt: string, n: number, step: number): AvailabilityBucket[] | null {
  if (!Array.isArray(raw) || raw.length !== n) return null
  const starts = expectedStarts(generatedAt, n, step)
  const out: AvailabilityBucket[] = []
  for (const [i, b] of raw.entries()) {
    const parsed = parseBucket(b)
    if (!parsed) return null
    // Exactly the expected period, and only the current one is partial: a
    // mislabelled current period can never show numbers.
    if (Date.parse(parsed.start) !== starts[i] || parsed.partial !== (i === n - 1)) return null
    out.push(parsed)
  }
  return out
}

/** Validates the `data` payload; null when anything required is missing or mistyped. */
export function parseAvailability(raw: unknown): AvailabilitySnapshot | null {
  if (!isObj(raw) || !isTime(raw.generated_at) || !Array.isArray(raw.tiers)) return null
  if (!('coverage_start' in raw) || !timeOrNull(raw.coverage_start)) return null
  const tiers: AvailabilityTier[] = []
  for (const t of raw.tiers) {
    if (!isObj(t) || typeof t.id !== 'number' || typeof t.name !== 'string') return null
    const platform = parseTierPlatform(t.platform)
    if (!platform) return null
    const hours = parseBuckets(t.hours, raw.generated_at, AVAILABILITY_HOURS, HOUR_MS)
    const days = parseBuckets(t.days, raw.generated_at, AVAILABILITY_DAYS, DAY_MS)
    if (!hours || !days) return null
    tiers.push({ id: t.id, platform, name: t.name, hours, days })
  }
  return { generated_at: raw.generated_at, coverage_start: raw.coverage_start, tiers }
}

export async function fetchAvailability(): Promise<AvailabilityResult> {
  const ctrl = new AbortController()
  const timer = setTimeout(() => ctrl.abort(), TIMEOUT_MS)
  try {
    const res = await fetch(`${API_BASE_URL.replace(/\/+$/, '')}/status/availability`, {
      method: 'GET',
      credentials: 'omit',
      cache: 'no-store',
      headers: { Accept: 'application/json' },
      signal: ctrl.signal
    })
    if (res.status === 404) return { kind: 'disabled' }
    if (res.status !== 200) return { kind: 'error' }
    const body: unknown = await res.json()
    if (!isObj(body) || body.code !== 0) return { kind: 'error' }
    const data = parseAvailability(body.data)
    return data ? { kind: 'ok', data } : { kind: 'error' }
  } catch {
    return { kind: 'error' }
  } finally {
    clearTimeout(timer)
  }
}
