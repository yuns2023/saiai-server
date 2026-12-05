/**
 * Resale keys: a key the owner hands to someone else. Whoever holds it sees amounts at
 * site standard price × model multiple × the key's resale multiple (never the owner's balance or own price).
 *
 * The multiple is checked here as the server checks it (KEY_RESALE_RATE_INVALID): a plain decimal of up to
 * 6 integer digits and at most 4 decimals, from 0.0001 to 10. Surrounding spaces are trimmed before the check
 * and the trimmed, normalised value is what gets sent, so the server never sees them.
 */
import { rateUnits } from './market'
import { modelRateItems } from './modelRates'

/** The allowed multiples, as the server checks them (api_keys.resale_rate CHECK 0.0001–10, KEY_RESALE_RATE_INVALID). */
export const RESALE_RATE_MIN = '0.0001'
export const RESALE_RATE_MAX = '10'
/** The same bounds in 0.0001 units. */
const MIN_UNITS = 1
const MAX_UNITS = 10 * 10 ** 4

export type ResaleProblem = 'empty' | 'invalid' | 'decimals' | 'range'

function unitsText(u: number): string {
  const int = Math.floor(u / 10 ** 4)
  const frac = String(u % 10 ** 4).padStart(4, '0').replace(/0+$/, '')
  return frac ? `${int}.${frac}` : String(int)
}

/** Checks a typed multiple; returns the normalised value ("0.3", "1.25") or the problem. */
export function checkResaleRate(input: string | null | undefined): { rate: string } | { problem: ResaleProblem } {
  const s = typeof input === 'string' ? input.trim() : ''
  if (!s) return { problem: 'empty' }
  if (/^\d+\.\d{5,}$/.test(s)) return { problem: 'decimals' }
  const u = rateUnits(s)
  if (u === null) return { problem: 'invalid' }
  if (u < MIN_UNITS || u > MAX_UNITS) return { problem: 'range' }
  return { rate: unitsText(u) }
}

/** A stored multiple as shown ("0.3000" → "0.3"); unreadable text as it came, empty as "—". */
export function resaleRateText(s: string | null | undefined): string {
  const u = typeof s === 'string' ? rateUnits(s) : null
  if (u === null) return typeof s === 'string' && s.trim() ? s.trim() : '—'
  return unitsText(u)
}

/** A key created for resale (a non-empty resale_rate); null and absent (older server) are normal keys. */
export function isResaleKey(k: { resale_rate?: string | null } | null | undefined): boolean {
  return typeof k?.resale_rate === 'string' && k.resale_rate.trim() !== ''
}

/** A group that cannot carry resale keys: subscription plans (the server refuses them too). */
export function resaleGroupUnsupported(g: { subscription_type?: string } | null | undefined): boolean {
  return g?.subscription_type === 'subscription'
}

/** "$30", "$87.50", "$0.01", "$0.025": whole dollars as is, else at least cents, up to 6 decimals (trailing zeros trimmed). */
function dollars(v: number): string {
  const [int, frac = ''] = String(Number(v.toFixed(6))).split('.')
  return frac ? `$${int}.${frac.padEnd(2, '0')}` : `$${int}`
}

/**
 * The worked example under the multiple: what $100 at standard price comes to, and for each model the plan
 * counts at another multiple ("Fable": 2.5×) what it comes to there. null while the multiple is not valid.
 */
export function resaleExample(
  input: string,
  modelRates: Record<string, unknown> | null | undefined
): { base: string; amount: string; models: { label: string; amount: string }[] } | null {
  const c = checkResaleRate(input)
  if (!('rate' in c)) return null
  const u = rateUnits(c.rate) as number
  // $100 × u / 10^4 = u / 100 dollars, exactly.
  const at = u / 100
  const models = modelRateItems(modelRates)
    .filter((i) => i.rate !== 1)
    .map((i) => ({ label: i.label, amount: dollars(at * i.rate) }))
  return { base: '$100', amount: dollars(at), models }
}
