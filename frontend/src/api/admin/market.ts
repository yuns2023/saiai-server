/**
 * Sharing market, admin side.
 * - /admin/accounts/:id/market-listing: the 套餐 (plan) of an owned account;
 *   its tiers are the live market tiers of that plan, and the owner switches
 *   between 自用 and 共享 (service.AdminMarketListingView).
 * - /admin/market/earnings[/entries|/reverse]: per-owner earnings, the ledger
 *   and the reverse of frozen earnings (service.AdminOwnerEarningsPage …).
 * - /admin/market/payouts[/destinations|/settings]: owner payouts (号主提现),
 *   lists of requests and receiving addresses, the payout settings
 *   (service.AdminOwnerPayoutRequestsPage, AdminOwnerPayoutDestinationsPage,
 *   handler payoutSettingsBody), and approve / reject of a request above the
 *   approval threshold. There is no pay / refund / other status endpoint.
 * Field names follow the server DTO json tags; amounts are exact decimal strings.
 */
import { apiClient } from '../client'

export type MarketListingStatus = 'unlisted' | 'listed' | 'revoked'

export interface MarketListing {
  account_id: number
  owner_user_id: number
  /** 套餐 slug; null = none (the owner cannot share). */
  plan: string | null
  /** Derived from the plan (read-only). */
  allowed_group_ids: number[]
  selected_group_id: number | null
  status: MarketListingStatus | string
  version: number
  listed_at: string | null
  created_at: string
  updated_at: string
}

export interface MarketTierOption {
  group_id: number
  name: string
  /** The price of a fixed tier; not used for an ask tier. */
  rate_multiplier: number
  available: boolean
  admin_member: boolean
  /** fixed (absent on older servers) or ask: a free-price tier with the sell price range below. */
  pricing?: 'fixed' | 'ask' | string
  ask_min?: string | null
  ask_max?: string | null
  ask_step?: string | null
}

export interface AdminMarketListingView {
  account_id: number
  owner_user_id: number | null
  /** null: never configured. */
  listing: MarketListing | null
  /** Tiers derived from the plan. */
  allowed_tiers: MarketTierOption[]
  /** "" when the account type/config can be shared; else a reason code. */
  ineligible_reason: string
  market_enabled: boolean
  /** Administrator locked the account's plan against owner self-service changes. */
  plan_locked?: boolean
}

/** PUT body: the 套餐 slug (required), plus optional plan_locked toggle. Creates the listing (自用) or changes its plan; re-grants a revoked one. */
export interface AdminMarketListingUpdate {
  plan: string
  plan_locked?: boolean
}

export interface AdminOwnerEarningSummary {
  owner_user_id: number
  email: string
  frozen: string
  available: string
  converted_total: string
  reversed_total: string
  accrued_total: string
  /** Net amount sent out by payouts (in progress + paid). Absent from older servers: unknown. */
  payout_total?: string
}

export interface AdminOwnerEarningsPage {
  items: AdminOwnerEarningSummary[]
  total: number
  page: number
  page_size: number
  as_of: string
}

export interface AdminOwnerEarningEntry {
  id: number
  kind: 'accrue' | 'reverse' | 'convert' | string
  amount: string
  status: 'frozen' | 'available' | 'reversed' | 'converted' | string
  available_at: string | null
  created_at: string
  account_id: number | null
  model: string | null
  owner_user_id: number
  settlement_event_id: number | null
  reverses_entry_id: number | null
  convert_request_id: string | null
  admin_user_id: number | null
  note: string | null
  /** The payout request of a payout / payout_refund row; null otherwise. */
  payout_request_id?: number | null
}

export interface AdminOwnerEarningEntriesPage {
  items: AdminOwnerEarningEntry[]
  next_cursor: number | null
}

/**
 * Server contract: at least one of account_id / owner_user_id (both = that
 * owner's earnings on that account); as_of (required) is the cutoff — only
 * earnings recorded at or before it are reversed (pass the overview's as_of);
 * note is optional for the server (the admin page requires one, a UI rule).
 */
export type ReverseEarningsRequest = (
  | { owner_user_id: number; account_id?: number }
  | { account_id: number; owner_user_id?: number }
) & {
  as_of: string
  note?: string
}

export interface ReverseEarningsResult {
  /** Echo of the request's as_of. */
  cutoff: string
  /** Database time of the frozen check; null when nothing was in scope. */
  as_of: string | null
  reversed_count: number
  reversed_amount: string
  owners: Array<{ owner_user_id: number; count: number; amount: string }>
}

/* ---------- Owner payouts ---------- */

/** owner_payout_requests.status (migrations 141, 145: pending_approval waits for an administrator). */
export const OWNER_PAYOUT_STATUSES = ['pending_approval', 'queued', 'reserved', 'signed', 'confirming', 'review', 'paid', 'refunded', 'cancelled'] as const

/** An administrator's decision on a request above the approval threshold. */
export type OwnerPayoutDecision = 'approved' | 'rejected'


/** One payout request (service.OwnerPayoutRequest, admin shape). Unreadable / absent values are null (shown "—"). */
export interface AdminOwnerPayoutRequest {
  id: number
  /** null = absent or unreadable (shown "—"). */
  owner_user_id: number | null
  /** Omitted by the server when empty. */
  owner_email: string | null
  request_id: string
  network: string
  asset: string
  address: string
  token_account: string | null
  /** Exact amount ("12.50"). */
  amount: string | null
  status: string
  /** The approval threshold in force when it was created ("200.00"); null = before approvals existed (or unreadable). */
  approval_threshold_at_create: string | null
  /** null = no decision (or unreadable). */
  approval_decision: OwnerPayoutDecision | null
  decided_by_admin_id: number | null
  /** The deciding administrator's email; null when none or the user is gone. */
  decided_by_admin_email: string | null
  decided_at: string | null
  decision_note: string | null
  final_tx_id: string | null
  created_at: string | null
  updated_at: string | null
  paid_at: string | null
  refunded_at: string | null
  cancelled_at: string | null
}

export interface AdminOwnerPayoutRequestsPage {
  items: AdminOwnerPayoutRequest[]
  next_cursor: number | null
}

/** One receiving address version (revoked ones included). */
export interface AdminOwnerPayoutDestination {
  id: number
  /** null = absent or unreadable (shown "—"). */
  user_id: number | null
  /** Omitted by the server when empty: null (shown "—"). */
  owner_email: string | null
  network: string
  asset: string
  address: string
  token_account: string | null
  created_at: string | null
  usable_at: string | null
  /** null = not removed; undefined = the server did not say (unknown). */
  revoked_at?: string | null
}

export interface AdminOwnerPayoutDestinationsPage {
  items: AdminOwnerPayoutDestination[]
  next_cursor: number | null
}

/**
 * Amounts are decimal strings with at most 2 decimals; every field is required on PUT (and nothing else: the
 * former max_usd / daily_cap_usd are refused). A request strictly above approval_threshold_usd waits for an
 * administrator; owners never see the threshold.
 */
export interface OwnerPayoutSettings {
  enabled: boolean
  min_usd: string
  approval_threshold_usd: string
}

function optString(v: unknown): string | null {
  return typeof v === 'string' && v ? v : null
}
function optAmount(v: unknown): string | null {
  return typeof v === 'string' && /^\d+(\.\d+)?$/.test(v.trim()) ? v.trim() : null
}
function optId(v: unknown): number | null {
  return typeof v === 'number' && Number.isSafeInteger(v) && v > 0 ? v : null
}
function nextCursor(v: unknown): number | null {
  return typeof v === 'number' && Number.isSafeInteger(v) && v > 0 ? v : null
}

/** A list answer must be an array of rows with numeric ids: anything else is unreadable, never "empty". */
function readRows(items: unknown, what: string): Record<string, unknown>[] {
  if (!Array.isArray(items) || items.some((r) => !r || typeof r !== 'object' || typeof (r as { id?: unknown }).id !== 'number')) {
    throw { status: 0, code: 'MALFORMED', message: `unreadable ${what}` }
  }
  return items as Record<string, unknown>[]
}

function normalisePayoutRequest(r: Record<string, unknown>): AdminOwnerPayoutRequest {
  return {
    id: Number(r.id),
    owner_user_id: optId(r.owner_user_id),
    owner_email: optString(r.owner_email),
    request_id: typeof r.request_id === 'string' ? r.request_id : '',
    network: typeof r.network === 'string' ? r.network : '',
    asset: typeof r.asset === 'string' ? r.asset : '',
    address: typeof r.address === 'string' ? r.address : '',
    token_account: optString(r.token_account),
    amount: optAmount(r.amount),
    status: typeof r.status === 'string' ? r.status : '',
    approval_threshold_at_create: optAmount(r.approval_threshold_at_create),
    approval_decision: r.approval_decision === 'approved' || r.approval_decision === 'rejected' ? r.approval_decision : null,
    decided_by_admin_id: optId(r.decided_by_admin_id),
    decided_by_admin_email: optString(r.decided_by_admin_email),
    decided_at: optString(r.decided_at),
    decision_note: optString(r.decision_note),
    final_tx_id: optString(r.final_tx_id),
    created_at: optString(r.created_at),
    updated_at: optString(r.updated_at),
    paid_at: optString(r.paid_at),
    refunded_at: optString(r.refunded_at),
    cancelled_at: optString(r.cancelled_at)
  }
}

function normalisePayoutDestination(d: Record<string, unknown>): AdminOwnerPayoutDestination {
  return {
    id: Number(d.id),
    user_id: optId(d.user_id),
    owner_email: optString(d.owner_email),
    network: typeof d.network === 'string' ? d.network : '',
    asset: typeof d.asset === 'string' ? d.asset : '',
    address: typeof d.address === 'string' ? d.address : '',
    token_account: optString(d.token_account),
    created_at: optString(d.created_at),
    usable_at: optString(d.usable_at),
    // Absent (unknown) is not "not removed": undefined here, shown as unknown.
    revoked_at: 'revoked_at' in d ? optString(d.revoked_at) : undefined
  }
}

/** A settings answer must carry every field: an unreadable one is an error, never a default. */
function normalisePayoutSettings(d: Record<string, unknown> | null | undefined): OwnerPayoutSettings {
  const amount = (v: unknown) => optAmount(v)
  const out = { enabled: d?.enabled, min_usd: amount(d?.min_usd), approval_threshold_usd: amount(d?.approval_threshold_usd) }
  if (typeof out.enabled !== 'boolean' || out.min_usd === null || out.approval_threshold_usd === null) {
    throw { status: 0, code: 'MALFORMED', message: 'unreadable payout settings' }
  }
  return out as OwnerPayoutSettings
}

/** Longest note the server keeps (characters). */
export const MARKET_REVERSE_NOTE_MAX = 500

function listingPath(accountId: number): string {
  return `/admin/accounts/${encodeURIComponent(String(accountId))}/market-listing`
}

function normaliseListingView(v: AdminMarketListingView): AdminMarketListingView {
  return {
    ...v,
    listing: v.listing ? { ...v.listing, plan: v.listing.plan || null, allowed_group_ids: v.listing.allowed_group_ids ?? [] } : null,
    allowed_tiers: v.allowed_tiers ?? [],
    ineligible_reason: v.ineligible_reason ?? ''
  }
}

export const marketAPI = {
  async getListing(accountId: number): Promise<AdminMarketListingView> {
    const { data } = await apiClient.get<AdminMarketListingView>(listingPath(accountId))
    return normaliseListingView(data)
  },
  async putListing(accountId: number, body: AdminMarketListingUpdate): Promise<AdminMarketListingView> {
    const { data } = await apiClient.put<AdminMarketListingView>(listingPath(accountId), body)
    return normaliseListingView(data)
  },
  /** Revoke: removes the permission and any market membership (history kept). */
  async revokeListing(accountId: number): Promise<AdminMarketListingView> {
    const { data } = await apiClient.delete<AdminMarketListingView>(listingPath(accountId))
    return normaliseListingView(data)
  },
  async owners(page: number, pageSize: number, ownerUserId?: number): Promise<AdminOwnerEarningsPage> {
    const params: Record<string, number> = { page, page_size: pageSize }
    if (ownerUserId) params.owner_user_id = ownerUserId
    const { data } = await apiClient.get<AdminOwnerEarningsPage>('/admin/market/earnings', { params })
    return { ...data, items: data?.items ?? [] }
  },
  async entries(params: { ownerUserId?: number; cursor?: number | null; limit?: number } = {}): Promise<AdminOwnerEarningEntriesPage> {
    const q: Record<string, number> = {}
    if (params.ownerUserId) q.owner_user_id = params.ownerUserId
    if (params.cursor) q.cursor = params.cursor
    if (params.limit) q.limit = params.limit
    const { data } = await apiClient.get<AdminOwnerEarningEntriesPage>('/admin/market/earnings/entries', { params: q })
    return { items: data?.items ?? [], next_cursor: data?.next_cursor ?? null }
  },
  async reverse(req: ReverseEarningsRequest): Promise<ReverseEarningsResult> {
    const body: Record<string, unknown> = { as_of: req.as_of }
    if (req.note !== undefined) body.note = req.note
    if (req.account_id) body.account_id = req.account_id
    if (req.owner_user_id) body.owner_user_id = req.owner_user_id
    const { data } = await apiClient.post<ReverseEarningsResult>('/admin/market/earnings/reverse', body)
    return { ...data, owners: data?.owners ?? [] }
  },
  /** Payout requests, newest first (keyset by id); status '' = any. */
  async payoutRequests(params: { ownerUserId?: number; status?: string; cursor?: number | null; limit?: number } = {}): Promise<AdminOwnerPayoutRequestsPage> {
    const q: Record<string, string | number> = {}
    if (params.ownerUserId) q.owner_user_id = params.ownerUserId
    if (params.status) q.status = params.status
    if (params.cursor) q.cursor = params.cursor
    if (params.limit) q.limit = params.limit
    const { data } = await apiClient.get<{ items?: unknown; next_cursor?: unknown }>('/admin/market/payouts', { params: q })
    return { items: readRows(data?.items, 'payout requests').map(normalisePayoutRequest), next_cursor: nextCursor(data?.next_cursor) }
  },
  /** Receiving address versions, newest first (revoked included). */
  async payoutDestinations(params: { ownerUserId?: number; cursor?: number | null; limit?: number } = {}): Promise<AdminOwnerPayoutDestinationsPage> {
    const q: Record<string, number> = {}
    if (params.ownerUserId) q.owner_user_id = params.ownerUserId
    if (params.cursor) q.cursor = params.cursor
    if (params.limit) q.limit = params.limit
    const { data } = await apiClient.get<{ items?: unknown; next_cursor?: unknown }>('/admin/market/payouts/destinations', { params: q })
    return { items: readRows(data?.items, 'payout addresses').map(normalisePayoutDestination), next_cursor: nextCursor(data?.next_cursor) }
  },
  async payoutSettings(): Promise<OwnerPayoutSettings> {
    const { data } = await apiClient.get<Record<string, unknown>>('/admin/market/payouts/settings')
    return normalisePayoutSettings(data)
  },
  /** Exactly the three fields are sent (the server requires all of them and refuses any other). */
  async updatePayoutSettings(body: OwnerPayoutSettings): Promise<OwnerPayoutSettings> {
    const { enabled, min_usd, approval_threshold_usd } = body
    const { data } = await apiClient.put<Record<string, unknown>>('/admin/market/payouts/settings', { enabled, min_usd, approval_threshold_usd })
    return normalisePayoutSettings(data)
  },
  /**
   * Approve (→ queued, paid automatically) or reject (→ cancelled, refunded to the owner) a request waiting for
   * approval. The same decision again returns the stored request (replayed); the opposite one, or a request that is
   * no longer waiting, is a 409. The answer is the request as it is now.
   */
  async decidePayout(id: number, decision: OwnerPayoutDecision): Promise<AdminOwnerPayoutRequest & { replayed: boolean }> {
    const path = `/admin/market/payouts/${encodeURIComponent(String(id))}/${decision === 'approved' ? 'approve' : 'reject'}`
    const { data } = await apiClient.post<Record<string, unknown>>(path, {})
    if (!data || typeof data !== 'object' || typeof data.id !== 'number') throw { status: 0, code: 'MALFORMED', message: 'unreadable payout decision' }
    return { ...normalisePayoutRequest(data), replayed: data.replayed === true }
  }
}

export default marketAPI
