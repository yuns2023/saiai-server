/**
 * Owner payout helpers: labels, explorer links, the amount check, 提取全部,
 * status groups and error codes → message keys. Amounts are exact decimal
 * strings handled with the BigInt helpers of lib/market (never Number).
 */
import type { PayoutRequest } from '@/api/payouts'
import { floorToCents, fromUnits, units } from '@/lib/market'

const NETWORK_LABELS: Record<string, string> = {
  'arbitrum-one': 'Arbitrum One',
  'solana-mainnet': 'Solana'
}

/** "Arbitrum One" / "Solana"; an unknown network shows as sent. */
export function networkLabel(network: string | null | undefined): string {
  if (!network) return '—'
  return NETWORK_LABELS[network] ?? network
}

export function isSolana(network: string | null | undefined): boolean {
  return network === 'solana-mainnet'
}

/** "0x12ab…cdef": first 6 and last 4 characters (the full address is in the title / copy). */
export function shortAddress(address: string | null | undefined): string {
  if (!address) return '—'
  return address.length <= 14 ? address : `${address.slice(0, 6)}…${address.slice(-4)}`
}

const EVM_TX_RE = /^0x[0-9a-fA-F]{64}$/
const SOLANA_SIG_RE = /^[1-9A-HJ-NP-Za-km-z]{64,90}$/

/** The block explorer page of a final transaction; null when the network or the id is not one we can link. */
export function explorerTxUrl(network: string | null | undefined, txId: string | null | undefined): string | null {
  if (!txId) return null
  if (network === 'arbitrum-one' && EVM_TX_RE.test(txId)) return `https://arbiscan.io/tx/${txId}`
  if (network === 'solana-mainnet' && SOLANA_SIG_RE.test(txId)) return `https://solscan.io/tx/${txId}`
  return null
}

/* ---------- Status ---------- */

/**
 * What the owner sees: queued, processing, review, paid, returned to available, or unknown. The server shows a request
 * that waits for its turn beyond the queue as "processing" (it may still be cancellable: see canCancel), and one it
 * did not send as "refunded"; the page never names a reason or a limit for either.
 */
export type PayoutStatusGroup = 'queued' | 'processing' | 'review' | 'paid' | 'refunded' | 'cancelled' | 'unknown'

export function statusGroup(status: string | null | undefined): PayoutStatusGroup {
  switch (status) {
    case 'queued':
      return 'queued'
    case 'processing':
    case 'pending_approval':
    case 'reserved':
    case 'signed':
    case 'confirming':
      return 'processing'
    case 'review':
      return 'review'
    case 'paid':
      return 'paid'
    case 'refunded':
      return 'refunded'
    case 'cancelled':
      return 'cancelled'
    default:
      return 'unknown'
  }
}

/** Final: nothing changes any more (paid, or the money is back in available earnings). */
export function isFinal(status: string | null | undefined): boolean {
  const g = statusGroup(status)
  return g === 'paid' || g === 'refunded' || g === 'cancelled'
}

/**
 * The owner's request still in progress (the server allows one): any status that is not final, an
 * unknown one included — the form stays closed rather than invite a request the server would refuse.
 */
export function openRequest(items: readonly PayoutRequest[]): PayoutRequest | null {
  return items.find((r) => !isFinal(r.status)) ?? null
}

/**
 * The owner may cancel it now: the server's can_cancel when it sent one; from an older server (no can_cancel) only a
 * queued request.
 */
export function canCancel(r: Pick<PayoutRequest, 'status' | 'can_cancel'> | null | undefined): boolean {
  if (!r) return false
  if (typeof r.can_cancel === 'boolean') return r.can_cancel
  return r.status === 'queued'
}

/* ---------- Amount ---------- */

const ZERO = BigInt(0)

/** Longest amount text the server parses (service.maxRedeemPurchaseAmountChars). */
export const MAX_AMOUNT_CHARS = 32

export type PayoutAmountProblem = 'invalid' | 'decimals' | 'belowMin' | 'aboveAvailable' | 'unknown'

/**
 * Checks a typed payout amount: a positive plain decimal with at most 2 places (more are refused,
 * never rounded), at least min and ≤ available. There is no maximum. An unknown (null) min or
 * available makes the amount uncheckable ('unknown'). Returns the normalised amount ("12.5") or the
 * problem.
 */
export function checkPayoutAmount(
  input: string,
  limits: { min: string | null; available: string | null }
): { amount: string } | { problem: PayoutAmountProblem } {
  const s = input.trim()
  // The server refuses anything longer than this before parsing it.
  if (s.length > MAX_AMOUNT_CHARS) return { problem: 'invalid' }
  if (/^\d+\.\d{3,}$/.test(s)) return { problem: 'decimals' }
  const m = /^(\d+)(?:\.(\d{1,2}))?$/.exec(s)
  if (!m) return { problem: 'invalid' }
  const frac = (m[2] ?? '').replace(/0+$/, '')
  const amount = `${m[1].replace(/^0+(?=\d)/, '')}${frac ? `.${frac}` : ''}`
  const v = units(amount) as bigint
  if (v <= ZERO) return { problem: 'invalid' }
  const lo = units(limits.min)
  const avail = units(limits.available)
  if (lo === null || avail === null) return { problem: 'unknown' }
  if (v < lo) return { problem: 'belowMin' }
  if (v > avail) return { problem: 'aboveAvailable' }
  return { amount }
}

/** 提取全部: available rounded DOWN to whole cents, at 2 decimals ("250.00"); null when available is unknown. */
export function fillAllAmount(available: string | null): string | null {
  if (units(available) === null) return null
  // floorToCents: whole cents, "0" for nothing (or a negative balance).
  return fromUnits(units(floorToCents(available)) as bigint, 2)
}

/**
 * Available earnings, floored to whole cents, are under the per-withdrawal minimum: no withdrawal is possible now
 * (the form gives way to one sentence). False when either figure is unknown (unknown is never "too little").
 */
export function belowPayoutMin(available: string | null, min: string | null): boolean {
  if (units(available) === null || units(min) === null) return false
  return (units(floorToCents(available)) as bigint) < (units(min) as bigint)
}

/** The 提取全部 amount is a valid payout (≥ min and > 0). False when it or min is unknown. */
export function fillAllAllowed(all: string | null, min: string | null): boolean {
  const v = units(all)
  const lo = units(min)
  return v !== null && lo !== null && v > ZERO && v >= lo
}

/* ---------- Errors ---------- */

/** Every reason code a payout endpoint can answer with (backend service.ErrOwnerPayout*, re-auth and TOTP). */
export const PAYOUT_ERROR_CODES = [
  'OWNER_PAYOUT_UNAVAILABLE',
  'OWNER_PAYOUT_NOT_AVAILABLE',
  'OWNER_PAYOUT_INVALID_ASSET',
  'OWNER_PAYOUT_INVALID_ADDRESS',
  'OWNER_PAYOUT_ADDRESS_CHECKSUM',
  'OWNER_PAYOUT_ADDRESS_FORBIDDEN',
  'OWNER_PAYOUT_ADDRESS_NOT_WALLET',
  'OWNER_PAYOUT_TOKEN_ACCOUNT_MISSING',
  'OWNER_PAYOUT_TOKEN_ACCOUNT_INVALID',
  'OWNER_PAYOUT_TOKEN_ACCOUNT_FROZEN',
  'OWNER_PAYOUT_CHAIN_UNAVAILABLE',
  'OWNER_PAYOUT_PASSWORD_NOT_SET',
  'OWNER_PAYOUT_TOTP_REQUIRED',
  'OWNER_PAYOUT_NO_DESTINATION',
  'OWNER_PAYOUT_DESTINATION_CHANGED',
  'OWNER_PAYOUT_DESTINATION_COOLING',
  'OWNER_PAYOUT_INVALID_AMOUNT',
  'OWNER_PAYOUT_INVALID_REQUEST_ID',
  'OWNER_PAYOUT_BELOW_MINIMUM',
  'OWNER_PAYOUT_INSUFFICIENT',
  'OWNER_PAYOUT_REQUEST_CONFLICT',
  'OWNER_PAYOUT_OPEN_REQUEST',
  'OWNER_PAYOUT_OWNER_DISABLED',
  'OWNER_PAYOUT_NOT_FOUND',
  'OWNER_PAYOUT_NETWORK_FROZEN',
  'OWNER_PAYOUT_NOT_CANCELLABLE',
  'OWNER_PAYOUT_INVALID_QUERY',
  'OWNER_PAYOUT_INVALID_REQUEST',
  'PASSWORD_REQUIRED',
  'PASSWORD_INCORRECT',
  'TOTP_INVALID_CODE',
  'TOTP_TOO_MANY_ATTEMPTS',
  'TOTP_NOT_SETUP'
] as const

interface ErrLike {
  status?: unknown
  reason?: unknown
  code?: unknown
}

export function payoutErrorCode(err: unknown): string {
  const e = (err ?? {}) as ErrLike
  for (const v of [e.reason, e.code]) {
    if (typeof v === 'string' && (PAYOUT_ERROR_CODES as readonly string[]).includes(v)) return v
  }
  return ''
}

/** i18n key (under payouts.errors) for a failed payout call. */
export function payoutErrorKey(err: unknown): string {
  const code = payoutErrorCode(err)
  if (code) return `payouts.errors.${code}`
  const status = ((err ?? {}) as ErrLike).status
  if (status === 0) return 'payouts.errors.network'
  return 'payouts.errors.generic'
}

/**
 * Answers that decide a create for good: nothing was created under this request id (rejected
 * before any write) or the id was already used for another payload. Everything else — network,
 * timeout, 429, 401/403 without one of these codes, 5xx, CHAIN_UNAVAILABLE — leaves it open: a
 * retry must reuse the same request id and payload.
 */
const DEFINITE_CREATE: ReadonlySet<string> = new Set([
  'OWNER_PAYOUT_NOT_AVAILABLE',
  'OWNER_PAYOUT_INVALID_ASSET',
  'OWNER_PAYOUT_INVALID_AMOUNT',
  'OWNER_PAYOUT_INVALID_REQUEST_ID',
  'OWNER_PAYOUT_INVALID_REQUEST',
  'OWNER_PAYOUT_BELOW_MINIMUM',
  'OWNER_PAYOUT_INSUFFICIENT',
  'OWNER_PAYOUT_REQUEST_CONFLICT',
  'OWNER_PAYOUT_OPEN_REQUEST',
  'OWNER_PAYOUT_OWNER_DISABLED',
  'OWNER_PAYOUT_NO_DESTINATION',
  'OWNER_PAYOUT_DESTINATION_CHANGED',
  'OWNER_PAYOUT_DESTINATION_COOLING',
  'OWNER_PAYOUT_ADDRESS_NOT_WALLET',
  'OWNER_PAYOUT_TOKEN_ACCOUNT_MISSING',
  'OWNER_PAYOUT_TOKEN_ACCOUNT_INVALID',
  'OWNER_PAYOUT_TOKEN_ACCOUNT_FROZEN'
])

export function definiteCreateError(err: unknown): boolean {
  const status = ((err ?? {}) as ErrLike).status
  // A 5xx is never a decision, whatever reason it carries.
  return typeof status === 'number' && status >= 400 && status < 500 && DEFINITE_CREATE.has(payoutErrorCode(err))
}

/**
 * An address change answered with a business error: nothing was stored. Anything else (network,
 * 5xx, 429) may or may not have stored it — the list is read again either way.
 */
export function definiteAddressError(err: unknown): boolean {
  const code = payoutErrorCode(err)
  return code !== '' && code !== 'OWNER_PAYOUT_UNAVAILABLE'
}
