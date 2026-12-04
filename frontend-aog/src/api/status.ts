/**
 * Public status read (GET /api/v1/status).
 *
 * Deliberately not the shared axios client: that one adds the bearer token, a
 * `timezone` query on GET and runs the session refresh on 401. The status page
 * must read the same for everyone, signed in or not, so this is a bare,
 * credential-less fetch that unwraps the { code, message, data } envelope.
 */
import { API_BASE_URL } from './client'

export type TierState = 'available' | 'busy' | 'closed' | 'unknown'

export interface StatusTier {
  id: number
  name: string
  /** Unrecognised server values are already mapped to "unknown". */
  state: TierState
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
    // Contract: during maintenance every tier is closed; anything else is a response we cannot trust.
    if (m.active && t.state !== 'closed') return null
    tiers.push({ id: t.id, name: t.name, state: (STATES.includes(t.state) ? t.state : 'unknown') as TierState })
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
