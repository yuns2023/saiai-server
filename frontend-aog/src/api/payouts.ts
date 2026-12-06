/**
 * Owner payouts (提现到钱包, /api/v1/hosted/payouts). The owner sends
 * available earnings to a receiving address of their own (networks and
 * coins offered come only from config.networks / config.assets — Solana
 * USDT only since 2026-12-06; PAYOUT_NETWORKS is every known network, for
 * labels and existing rows). Field names follow the server DTOs exactly:
 * - /payouts/config            → service.OwnerPayoutConfigView
 * - /payouts/destinations      → service.OwnerPayoutDestinationsView (PUT: one OwnerPayoutDestinationView)
 * - /payouts/destinations/revoke → service.OwnerPayoutDestination
 * - /payouts, /payouts/:id/cancel → service.OwnerPayoutRequestsPage / OwnerPayoutRequestView
 *
 * Amounts are exact decimal strings; never parse them into floats for math.
 * A key the server did not send (or sent unreadable) is unknown: null here,
 * shown as "—" — never 0, never hidden.
 */
import { api } from './client'

export const PAYOUT_NETWORKS = ['arbitrum-one', 'solana-mainnet'] as const
export type PayoutNetwork = (typeof PAYOUT_NETWORKS)[number]

/** owner_payout_requests.status (migration 141). */
export const PAYOUT_STATUSES = ['queued', 'reserved', 'signed', 'confirming', 'review', 'paid', 'refunded', 'cancelled'] as const
export type PayoutStatus = (typeof PAYOUT_STATUSES)[number]

export interface PayoutConfig {
  /** Payout requests can be created now; null = the server did not say (unknown, never "closed" or "open"). */
  requests_open: boolean | null
  /** Decimal strings; null = unknown. */
  min_usd: string | null
  max_usd: string | null
  /** Site-wide total per UTC day (all networks and assets). */
  daily_cap_usd: string | null
  /** null = not sent or unreadable (unknown): no option is offered then. */
  networks: string[] | null
  assets: string[] | null
}

/** One current (unrevoked) receiving address of a network × asset. */
export interface PayoutDestination {
  id: number
  network: string
  asset: string
  address: string
  /** Solana: the token account (ATA) the server checked; null on Arbitrum. */
  token_account: string | null
  created_at: string | null
  /** RFC3339: from then on it can be used for payouts (database clock). */
  usable_at: string | null
  /** usable_at ≤ the server time of the read; null = unknown. */
  usable: boolean | null
}

export interface PayoutDestinations {
  items: PayoutDestination[]
  as_of: string | null
}

export interface PayoutRequest {
  id: number
  /** The idempotency key the request was created with. */
  request_id: string
  network: string
  asset: string
  address: string
  /** Exact amount sent ("12.50"); null = unknown. */
  amount: string | null
  status: PayoutStatus | string
  /** The final transaction (EVM hash / Solana signature) once paid. */
  final_tx_id: string | null
  created_at: string | null
  updated_at: string | null
  paid_at: string | null
  refunded_at: string | null
  cancelled_at: string | null
  /** UTC day (YYYY-MM-DD) whose site-wide quota the request reserved when created; null = absent. */
  quota_day: string | null
  /** UTC day (YYYY-MM-DD) the payer moved the quota to when it claimed the request; null = not claimed (or absent). */
  claimed_quota_day: string | null
  /** The same request id was already used: the original is returned, nothing new happened. */
  replayed: boolean
}

export interface PayoutRequestsPage {
  items: PayoutRequest[]
  next_cursor: number | null
}

export interface SetPayoutDestination {
  network: string
  asset: string
  address: string
  password: string
  totp_code: string
}

export interface RevokePayoutDestination {
  network: string
  asset: string
  /** The address version shown: the server removes it only while it is still the current one (else DESTINATION_CHANGED). */
  destination_id: number
  password: string
  totp_code: string
}

export interface CreatePayout {
  /** UUID, one per submission; reuse it when retrying the same submission. */
  request_id: string
  network: string
  asset: string
  /** Plain decimal with at most 2 places (at most 32 characters). */
  amount: string
  /** The address version confirmed with this submission; part of the payload a retry must repeat. */
  destination_id: number
}

const DECIMAL_RE = /^\d+(\.\d+)?$/

function str(v: unknown): string {
  return typeof v === 'string' ? v : ''
}
function optStr(v: unknown): string | null {
  return typeof v === 'string' && v ? v : null
}
function amount(v: unknown): string | null {
  return typeof v === 'string' && DECIMAL_RE.test(v.trim()) ? v.trim() : null
}
function time(v: unknown): string | null {
  return typeof v === 'string' && v && !Number.isNaN(Date.parse(v)) ? v : null
}
const DAY_RE = /^\d{4}-\d{2}-\d{2}$/
/** A YYYY-MM-DD day; anything else is unknown (null). */
function day(v: unknown): string | null {
  if (typeof v !== 'string' || !DAY_RE.test(v)) return null
  // Date.parse rolls impossible days over (2027-02-30 → 03-02): the day must survive the round trip.
  const t = Date.parse(`${v}T00:00:00Z`)
  return !Number.isNaN(t) && new Date(t).toISOString().slice(0, 10) === v ? v : null
}

function normaliseConfig(d: Partial<Record<keyof PayoutConfig, unknown>> | null | undefined): PayoutConfig {
  const list = (v: unknown) => (Array.isArray(v) ? v.filter((x): x is string => typeof x === 'string') : null)
  return {
    requests_open: typeof d?.requests_open === 'boolean' ? d.requests_open : null,
    min_usd: amount(d?.min_usd),
    max_usd: amount(d?.max_usd),
    daily_cap_usd: amount(d?.daily_cap_usd),
    networks: list(d?.networks),
    assets: list(d?.assets)
  }
}

export function normaliseDestination(d: Record<string, unknown> | null | undefined): PayoutDestination | null {
  if (!d || typeof d.id !== 'number' || typeof d.network !== 'string' || typeof d.asset !== 'string') return null
  return {
    id: d.id,
    network: d.network,
    asset: d.asset,
    address: str(d.address),
    token_account: optStr(d.token_account),
    created_at: time(d.created_at),
    usable_at: time(d.usable_at),
    usable: typeof d.usable === 'boolean' ? d.usable : null
  }
}

export function normaliseRequest(r: Record<string, unknown> | null | undefined): PayoutRequest | null {
  if (!r || typeof r.id !== 'number') return null
  return {
    id: r.id,
    request_id: str(r.request_id),
    network: str(r.network),
    asset: str(r.asset),
    address: str(r.address),
    amount: amount(r.amount),
    status: str(r.status),
    final_tx_id: optStr(r.final_tx_id),
    created_at: time(r.created_at),
    updated_at: time(r.updated_at),
    paid_at: time(r.paid_at),
    refunded_at: time(r.refunded_at),
    cancelled_at: time(r.cancelled_at),
    quota_day: day(r.quota_day),
    claimed_quota_day: day(r.claimed_quota_day),
    replayed: r.replayed === true
  }
}

/** A read the client cannot place (no items array, or a row without an id) is unreadable, never "none". */
function malformed(what: string): never {
  throw { status: 0, code: 'MALFORMED', message: `unreadable ${what}` }
}

export const payoutsApi = {
  async config(): Promise<PayoutConfig> {
    const { data } = await api.get<PayoutConfig>('/hosted/payouts/config')
    return normaliseConfig(data as Partial<Record<keyof PayoutConfig, unknown>>)
  },
  async destinations(): Promise<PayoutDestinations> {
    const { data } = await api.get<{ items?: unknown; as_of?: unknown }>('/hosted/payouts/destinations')
    if (!Array.isArray(data?.items)) malformed('payout addresses')
    const items = (data.items as Record<string, unknown>[]).map(normaliseDestination)
    if (items.some((x) => x === null)) malformed('payout address')
    return { items: items as PayoutDestination[], as_of: time(data?.as_of) }
  },
  /** Stores a new address version (re-authenticated); the answer carries usable_at. */
  async setDestination(body: SetPayoutDestination): Promise<PayoutDestination | null> {
    const { data } = await api.put<Record<string, unknown>>('/hosted/payouts/destinations', body)
    return normaliseDestination(data)
  },
  async revokeDestination(body: RevokePayoutDestination): Promise<void> {
    await api.post('/hosted/payouts/destinations/revoke', body)
  },
  async list(cursor: number | null, limit = 20): Promise<PayoutRequestsPage> {
    const params: Record<string, number> = { limit }
    if (cursor != null) params.cursor = cursor
    const { data } = await api.get<{ items?: unknown; next_cursor?: unknown }>('/hosted/payouts', { params })
    if (!Array.isArray(data?.items)) malformed('payout requests')
    const items = (data.items as Record<string, unknown>[]).map(normaliseRequest)
    if (items.some((x) => x === null)) malformed('payout request')
    const next = data?.next_cursor
    return { items: items as PayoutRequest[], next_cursor: typeof next === 'number' && Number.isSafeInteger(next) && next > 0 ? next : null }
  },
  /** `request_id` is the idempotency key: reuse it when retrying the same submission. */
  async create(body: CreatePayout): Promise<PayoutRequest | null> {
    const { data } = await api.post<Record<string, unknown>>('/hosted/payouts', body)
    return normaliseRequest(data)
  },
  async cancel(id: number): Promise<PayoutRequest | null> {
    const { data } = await api.post<Record<string, unknown>>(`/hosted/payouts/${encodeURIComponent(String(id))}/cancel`)
    return normaliseRequest(data)
  }
}
