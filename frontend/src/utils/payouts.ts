/**
 * Owner payouts (号主提现), admin side: labels, explorer links, the settings
 * check the server applies, and error codes → message keys.
 */

const NETWORK_LABELS: Record<string, string> = {
  'arbitrum-one': 'Arbitrum One',
  'solana-mainnet': 'Solana'
}

export function payoutNetworkLabel(network: string | null | undefined): string {
  if (!network) return '—'
  return NETWORK_LABELS[network] ?? network
}

/** "0x12ab…cdef" (first 6, last 4); the full value goes in the title / copy. */
export function shortPayoutAddress(v: string | null | undefined): string {
  if (!v) return '—'
  return v.length <= 14 ? v : `${v.slice(0, 6)}…${v.slice(-4)}`
}

const EVM_TX_RE = /^0x[0-9a-fA-F]{64}$/
const SOLANA_SIG_RE = /^[1-9A-HJ-NP-Za-km-z]{64,90}$/

/** arbiscan.io/tx/<hash> or solscan.io/tx/<sig>; null when the id or network is not one we can link. */
export function payoutTxUrl(network: string | null | undefined, txId: string | null | undefined): string | null {
  if (!txId) return null
  if (network === 'arbitrum-one' && EVM_TX_RE.test(txId)) return `https://arbiscan.io/tx/${txId}`
  if (network === 'solana-mainnet' && SOLANA_SIG_RE.test(txId)) return `https://solscan.io/tx/${txId}`
  return null
}

/* ---------- Settings ---------- */

const AMOUNT_RE = /^\d{1,6}(\.\d{1,2})?$/

/** Cents of a settings amount, or null when it is not 0.01–100000 with at most 2 decimals (the server rule). */
export function payoutSettingCents(v: string): number | null {
  const s = v.trim()
  if (!AMOUNT_RE.test(s)) return null
  const [int, frac = ''] = s.split('.')
  const cents = Number(int) * 100 + Number(frac.padEnd(2, '0'))
  return cents >= 1 && cents <= 10_000_000 ? cents : null
}

export type PayoutSettingsProblem = 'min' | 'threshold' | 'order' | null

/** Mirrors service.OwnerPayoutSettings.Validate: each amount valid, min ≤ approval threshold. */
export function payoutSettingsProblem(form: { min: string; threshold: string }): PayoutSettingsProblem {
  const min = payoutSettingCents(form.min)
  if (min === null) return 'min'
  const threshold = payoutSettingCents(form.threshold)
  if (threshold === null) return 'threshold'
  return min <= threshold ? null : 'order'
}

/* ---------- Errors ---------- */

export const PAYOUT_ADMIN_ERROR_CODES = [
  'OWNER_PAYOUT_INVALID_SETTINGS',
  'OWNER_PAYOUT_INVALID_QUERY',
  'OWNER_PAYOUT_UNAVAILABLE',
  'OWNER_PAYOUT_NOT_FOUND',
  'OWNER_PAYOUT_NOT_PENDING_APPROVAL',
  'OWNER_PAYOUT_DECISION_CONFLICT',
  'OWNER_PAYOUT_NETWORK_FROZEN',
  'OWNER_PAYOUT_INVALID_DECISION'
] as const

/** A decision answered with one of these was not applied (nothing changed by this click). */
const DEFINITE_DECISION: ReadonlySet<string> = new Set([
  'OWNER_PAYOUT_NOT_FOUND',
  'OWNER_PAYOUT_NOT_PENDING_APPROVAL',
  'OWNER_PAYOUT_DECISION_CONFLICT',
  'OWNER_PAYOUT_NETWORK_FROZEN',
  'OWNER_PAYOUT_INVALID_DECISION'
])

/** An approve / reject answer that says for sure nothing was applied (a 4xx with a known reason). */
export function definiteDecisionError(err: unknown): boolean {
  const status = (err as { status?: unknown } | null)?.status
  return typeof status === 'number' && status >= 400 && status < 500 && DEFINITE_DECISION.has(payoutAdminErrorCode(err))
}

export function payoutAdminErrorCode(err: unknown): string {
  const e = (err ?? {}) as { reason?: unknown; code?: unknown }
  for (const v of [e.reason, e.code]) {
    if (typeof v === 'string' && (PAYOUT_ADMIN_ERROR_CODES as readonly string[]).includes(v)) return v
  }
  return ''
}

/** Message for a failed payout admin call: a known code, else the server message, else the fallback. */
export function payoutAdminErrorText(err: unknown, t: (key: string) => string, fallback: string): string {
  const code = payoutAdminErrorCode(err)
  if (code) return t(`market.payouts.errors.${code}`)
  // A reply the page could not read has no server wording worth showing.
  if ((err as { code?: unknown } | null)?.code === 'MALFORMED') return fallback
  const message = (err as { message?: unknown } | null)?.message
  return typeof message === 'string' && message.trim() ? message.trim() : fallback
}
