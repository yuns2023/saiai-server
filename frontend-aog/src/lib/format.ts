/** Formatting helpers. Amounts are USD balance units unless a currency is given. */

export function money(value: number | null | undefined, digits = 2): string {
  if (value == null || Number.isNaN(value)) return '—'
  const sign = value < 0 ? '-' : ''
  return `${sign}$${Math.abs(value).toFixed(digits)}`
}

/** A short rule amount: "$0.5", "$1", "$1.25" (at most 2 decimals, no trailing zeros); "—" when unreadable. */
export function usdShort(value: number | null | undefined): string {
  if (typeof value !== 'number' || !Number.isFinite(value)) return '—'
  return `${value < 0 ? '-' : ''}$${Number(Math.abs(value).toFixed(2))}`
}

/** Per-request costs are often sub-cent; keep enough digits to stay honest. */
export function cost(value: number | null | undefined): string {
  if (value == null || Number.isNaN(value)) return '—'
  if (value === 0) return '$0'
  const abs = Math.abs(value)
  const digits = abs >= 1 ? 2 : abs >= 0.01 ? 4 : 6
  const minDigits = abs >= 1 ? 2 : 4
  // Up to `digits` places, trailing zeros trimmed back to `minDigits` ($0.004500 → $0.0045).
  const [int, frac = ''] = abs.toFixed(digits).split('.')
  const trimmed = frac.replace(/0+$/, '').padEnd(minDigits, '0')
  return `${value < 0 ? '-' : ''}$${int}.${trimmed}`
}

const DECIMAL_RE = /^(-)?(\d+)(?:\.(\d+))?$/
const EXP_RE = /^(-)?(\d+)(?:\.(\d+))?e([+-]?\d+)$/i
const TEN = BigInt(10)
const ZERO = BigInt(0)

/** A plain decimal: sign + all digits as an integer at `scale` decimals (any number of decimals). */
export interface Decimal {
  neg: boolean
  digits: bigint
  scale: number
}

/** The shortest decimal text of a finite number, exponent spelled out (1e-13 → "0.0000000000001"). */
function numberText(v: number): string {
  const s = String(v)
  const m = EXP_RE.exec(s)
  if (!m) return s
  const digits = m[2] + (m[3] ?? '')
  const point = m[2].length + Number(m[4])
  const body = point <= 0 ? `0.${'0'.repeat(-point)}${digits}` : point >= digits.length ? digits + '0'.repeat(point - digits.length) : `${digits.slice(0, point)}.${digits.slice(point)}`
  return `${m[1] ?? ''}${body}`
}

/** A number or plain decimal string as a Decimal; null when unreadable (not finite, exponent strings, text). */
export function parseDecimal(value: number | string | null | undefined): Decimal | null {
  if (value == null) return null
  let text: string
  if (typeof value === 'number') {
    if (!Number.isFinite(value)) return null
    text = numberText(value)
  } else text = value.trim()
  const m = DECIMAL_RE.exec(text)
  if (!m) return null
  const frac = m[3] ?? ''
  return { neg: m[1] === '-', digits: BigInt(m[2] + frac), scale: frac.length }
}

/** Exact sum of decimal strings of any scale, as a plain decimal string; null when any is unreadable. */
export function sumDecimals(values: readonly (string | null | undefined)[]): string | null {
  let scale = 0
  const parsed: Decimal[] = []
  for (const v of values) {
    const d = parseDecimal(v)
    if (!d) return null
    parsed.push(d)
    scale = Math.max(scale, d.scale)
  }
  let total = ZERO
  for (const d of parsed) {
    const at = d.digits * TEN ** BigInt(scale - d.scale)
    total += d.neg ? -at : at
  }
  const neg = total < ZERO
  const raw = (neg ? -total : total).toString().padStart(scale + 1, '0')
  const int = raw.slice(0, raw.length - scale)
  const frac = raw.slice(raw.length - scale).replace(/0+$/, '')
  return `${neg ? '-' : ''}${int}${frac ? `.${frac}` : ''}`
}

/** Whether a readable decimal is exactly zero. */
export function isZeroDecimal(value: string | null | undefined): boolean {
  const d = parseDecimal(value)
  return d !== null && d.digits === ZERO
}

/** digits / 10^drop rounded half away from zero (digits ≥ 0). */
function roundDrop(digits: bigint, drop: number): bigint {
  if (drop <= 0) return digits
  const div = TEN ** BigInt(drop)
  const q = digits / div
  return (digits % div) * BigInt(2) >= div ? q + BigInt(1) : q
}

/** "$int.frac" for a Decimal rounded to `places` (half away from zero); the sign only when the result is not zero. */
function fixed(d: Decimal, places: number, trimTo: number | null): string {
  const rounded = roundDrop(d.digits, d.scale - places)
  const scaled = places > d.scale ? rounded * TEN ** BigInt(places - d.scale) : rounded
  const raw = scaled.toString().padStart(places + 1, '0')
  const int = raw.slice(0, raw.length - places)
  let frac = raw.slice(raw.length - places)
  if (trimTo !== null) frac = frac.replace(/0+$/, '').padEnd(trimTo, '0')
  return `${d.neg && scaled !== ZERO ? '-' : ''}$${int}${frac ? `.${frac}` : ''}`
}

/**
 * Money with smart precision, by absolute value: at least $0.01 → 2 decimals; above 0 but below
 * $0.01 → 4 significant digits (trailing zeros trimmed); 0 → $0.00. The sign is put back after
 * rounding ("-$0.0012"). Decimals are rounded exactly; "—" when unreadable.
 */
export function moneySmart(value: number | string | null | undefined): string {
  const d = parseDecimal(value)
  if (!d) return '—'
  if (d.digits === ZERO) return '$0.00'
  // First significant digit at position (scale − number of digits + 1) after the point; keep 4.
  const places = d.digits * BigInt(100) >= TEN ** BigInt(d.scale) ? 2 : d.scale - d.digits.toString().length + 4
  return fixed(d, places, places > 2 ? 2 : null)
}

/** Money rounded to cents ("$2.82"; a tiny negative rounds to "$0.00"); "—" when unreadable. */
export function moneyCents(value: number | string | null | undefined): string {
  const d = parseDecimal(value)
  return d ? fixed(d, 2, null) : '—'
}

/** Money in full, every significant digit, at least 2 decimals ("$1.00000000001", "-$0.25"); "—" when unreadable. */
export function moneyExact(value: number | string | null | undefined): string {
  const d = parseDecimal(value)
  return d ? fixed(d, Math.max(d.scale, 2), 2) : '—'
}

/** Price per million tokens: at least 2 decimals, up to 4, no trailing zeros beyond 2. */
export function unitPrice(value: number): string {
  if (!Number.isFinite(value)) return '—'
  const [int, frac = ''] = value.toFixed(4).split('.')
  return `$${int}.${frac.replace(/0+$/, '').padEnd(2, '0')}`
}

export function currency(value: number, code: string, locale: string): string {
  try {
    return new Intl.NumberFormat(locale, { style: 'currency', currency: code }).format(value)
  } catch {
    return `${code} ${value.toFixed(2)}`
  }
}

export function count(value: number | null | undefined, locale: string): string {
  if (value == null) return '—'
  return new Intl.NumberFormat(locale).format(value)
}

export function compact(value: number | null | undefined, locale: string): string {
  if (value == null) return '—'
  return new Intl.NumberFormat(locale, { notation: 'compact', maximumFractionDigits: 1 }).format(value)
}

export function rate(value: number | null | undefined): string {
  if (value == null) return '—'
  return `×${Number(value.toFixed(4))}`
}

export function dateTime(iso: string | null | undefined, locale: string): string {
  if (!iso) return '—'
  return new Intl.DateTimeFormat(locale, {
    year: 'numeric', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', second: '2-digit', hour12: false
  }).format(new Date(iso))
}

/** Statement time: "HH:mm" today, "MM/DD HH:mm" otherwise (full time in the title). */
export function shortTime(iso: string | null | undefined, locale: string): string {
  if (!iso) return '—'
  const d = new Date(iso)
  const sameDay = d.toDateString() === new Date().toDateString()
  return new Intl.DateTimeFormat(locale, sameDay
    ? { hour: '2-digit', minute: '2-digit', hour12: false }
    : { month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', hour12: false }
  ).format(d)
}

type Translate = (key: string, values?: Record<string, unknown>) => string

/**
 * A moment shown without seconds, with how far away it is: "12/02 09:16（约 23 小时后）". The year is
 * added when it is not this year; a time already passed (or unreadable) has no relative part.
 * `full`: the whole moment with year and seconds ("2026/12/02 09:16:38（约 23 小时后）").
 */
export function whenWithRelative(iso: string | null | undefined, locale: string, t: Translate, now = Date.now(), full = false): string {
  if (!iso) return '—'
  const at = Date.parse(iso)
  if (Number.isNaN(at)) return '—'
  const d = new Date(at)
  const sameYear = d.getFullYear() === new Date(now).getFullYear()
  const abs = full
    ? dateTime(iso, locale)
    : new Intl.DateTimeFormat(locale, {
        ...(sameYear ? {} : { year: 'numeric' }),
        month: '2-digit',
        day: '2-digit',
        hour: '2-digit',
        minute: '2-digit',
        hour12: false
      }).format(d)
  const ms = at - now
  if (ms <= 0) return abs
  const minutes = Math.ceil(ms / 60_000)
  let rel: string
  if (minutes < 60) rel = t('time.inMinutes', { n: minutes })
  else if (ms < 48 * 3600_000) rel = t('time.inHours', { n: Math.round(ms / 3600_000) })
  else rel = t('time.inDays', { n: Math.round(ms / 86_400_000) })
  return t('time.withRelative', { time: abs, rel })
}

export function dateOnly(iso: string | null | undefined, locale: string): string {
  if (!iso) return '—'
  return new Intl.DateTimeFormat(locale, { year: 'numeric', month: '2-digit', day: '2-digit' }).format(new Date(iso))
}

/** Local calendar date as YYYY-MM-DD (the format the usage API expects). */
export function ymd(d: Date): string {
  const y = d.getFullYear()
  const m = String(d.getMonth() + 1).padStart(2, '0')
  const day = String(d.getDate()).padStart(2, '0')
  return `${y}-${m}-${day}`
}

export function daysAgo(n: number, from = new Date()): Date {
  const d = new Date(from)
  d.setDate(d.getDate() - n)
  return d
}

export function maskKey(key: string): string {
  if (key.length <= 12) return key
  return `${key.slice(0, 7)}…${key.slice(-4)}`
}

export function timezone(): string {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone
  } catch {
    return 'UTC'
  }
}
