/**
 * Hosted accounts I own (/api/v1/hosted). Upstream accounts that belong to
 * this user, now (`current`) or in the past (history only). Other users'
 * calls on them are reported as usage only, never with their identity.
 */
import { api } from './client'

/** Every status hosted_account_service.go can send (hostedAccountStatus + quota_exhausted from a fresh full window). */
export type HostedAccountStatus =
  | 'available'
  | 'needs_attention'
  | 'paused'
  | 'expired'
  | 'rate_limited'
  | 'temporarily_unavailable'
  | 'quota_exhausted'

/**
 * One rate-limit window. Keys the server sends: five_hour, seven_day, seven_day_sonnet, seven_day_fable (Claude),
 * five_hour, seven_day (OpenAI). Any other key is shown with a generic label, never raw.
 */
export interface HostedWindow {
  key: string
  /** Percent 0–100, may exceed 100. */
  utilization: number | null
  resets_at: string | null
  expired: boolean
  used_cost_usd: number | null
  estimated_capacity_usd: number | null
  estimate_sampled_at: string | null
}

export interface HostedUsageSummary {
  self_requests: number
  self_standard_cost: number
  /** Hosting service fee charged to me for my own requests (absent from older servers). */
  self_service_fee?: number | null
  others_requests: number
  others_standard_cost: number
  /**
   * What sales on this account earned me in the window (accrue + reverse, by
   * entry time): a decimal string, may be "0" or negative. Absent from older
   * servers (unknown, never shown as $0).
   */
  owner_earning?: string
}

/** The account's sharing listing: null = never given sharing (no listing row) or a past account. */
export type OwnedMarketStatus = 'listed' | 'unlisted' | 'revoked'

export interface OwnedAccount {
  account_id: number
  /** false: it was mine in the past; status/type/windows are then null/empty. */
  current: boolean
  display_name: string
  platform: string | null
  type: string | null
  status: HostedAccountStatus | string | null
  /** Utilization sample time. */
  updated_at: string | null
  stale: boolean
  windows: HostedWindow[]
  last_24h: HostedUsageSummary | null
  last_7d: HostedUsageSummary | null
  /** I paused it (no new requests). Absent from servers without self-onboarding. */
  owner_paused?: boolean
  /** I asked for it to be taken down; an administrator removes it. Not revocable. */
  withdraw_requested?: boolean
  /**
   * The name I gave it when I submitted it (self-onboarding); for an administrator owner without such an application,
   * the admin account name (never for other owners). Null for past accounts or other sources. Absent from older servers.
   */
  application_name?: string | null
  /** The upstream Claude login of this account; null for past accounts or when unknown. Absent from older servers. */
  upstream_email?: string | null
  /** Sharing listing status; null = no listing (never shared) or a past account. Absent (undefined) = older server: unknown. */
  market_status?: OwnedMarketStatus | string | null
  /** The real Claude plan I declared (a label: never shown to buyers); null = not labelled. Absent from older servers (unknown). */
  claude_plan_kind?: PlanKind | string | null
  /** The real plan I declared across all hosted platforms (coalesces hosted_plan_kind and claude_plan_kind); null = not labelled. Absent from older servers (unknown). */
  hosted_plan_kind?: PlanKind | string | null
  /** The 套餐 the listing sells under (e.g. "pro"); null = no listing. Absent from older servers (unknown). */
  market_plan?: string | null
}

/** The real plan of a Claude account, declared by its owner (Team seats: team_standard / team_premium). */
export type ClaudePlanKind = 'pro' | 'team_standard' | 'max' | 'team_premium' | 'ultra'
export type OpenAIPlanKind = 'codex_plus' | 'codex_pro' | 'codex_team'
export type AntigravityPlanKind = 'agy_standard' | 'agy_pro' | 'agy_ultra'
export type GrokPlanKind = 'grok_pro' | 'grok_heavy'
/** The real plan of a hosted account across all supported self-onboarding platforms. */
export type PlanKind = ClaudePlanKind | OpenAIPlanKind | AntigravityPlanKind | GrokPlanKind


/** Self-onboarding: submit my own subscription account for hosting; an administrator approves (or auto-approves). */
export interface SelfOnboardConfig {
  enabled: boolean
  /** false: the site has no exchange proxy, so my own proxy is required. */
  exchange_proxy_configured: boolean
  max_pending: number
  /** Applications with my own proxy are approved automatically right after submission (absent from older servers: false). */
  auto_approve_enabled: boolean
  /** Hosting fee (× standard price) my own use of a new account is billed at; null when unknown (older servers, read failure). */
  fee_rate: number | null
  /** Platforms open for self-onboarding (absent from older servers: anthropic only). */
  platforms?: string[]
  /** Effective hosting fee per visible platform (absent from older servers or read failure). */
  fee_rates_by_platform?: Record<string, number>
}

export type SelfOnboardAuthFlow = 'pkce' | 'device_code'

export interface SelfOnboardAuthUrlRequest {
  platform?: string
  proxy?: SelfOnboardProxy
}

export interface SelfOnboardAuthUrl {
  session_id: string
  /** Present for PKCE flows (anthropic, openai, antigravity); omitted for device_code (grok). */
  auth_url?: string
  /** RFC3339. */
  expires_at: string
  platform?: string
  auth_flow?: SelfOnboardAuthFlow | string
  verification_uri?: string
  verification_uri_complete?: string
  user_code?: string
  interval_seconds?: number
}

export type ProxyProtocol = 'http' | 'https' | 'socks5' | 'socks5h'

export interface SelfOnboardProxy {
  protocol: ProxyProtocol
  host: string
  port: number
  username?: string
  password?: string
}

export interface SelfOnboardSubmit {
  platform?: string
  session_id: string
  /** The `code#state` or callback URL / code for PKCE flows; omitted for device_code (Grok). */
  code?: string
  display_name: string
  proxy?: SelfOnboardProxy
  /** The real plan of the account (required). */
  plan_kind: PlanKind
}

export type ApplicationStatus = 'pending' | 'approved' | 'rejected' | 'cancelled' | 'expired'

export interface HostedApplication {
  id: number
  status: ApplicationStatus | string
  display_name: string
  /** Upstream platform (e.g. "anthropic", "openai", "antigravity", "grok"). Absent from older servers. */
  platform?: string
  upstream_email: string
  /** "socks5h://host:port", or "" when I did not submit a proxy. Never carries credentials. */
  proxy_display: string
  reject_reason: string
  account_id: number | null
  created_at: string
  reviewed_at: string | null
  /** The kind I declared; null on applications from before kinds (shown as 未标注). Absent from older servers. */
  plan_kind?: PlanKind | string | null
  /** Submit answer only: stored, but whether the automatic approval went through is not known yet (the list decides). */
  result_pending?: boolean
}

export interface OwnerState {
  id: number
  owner_paused: boolean
  withdraw_requested: boolean
}

export interface OwnedUsageItem {
  created_at: string
  model: string
  input_tokens: number
  output_tokens: number
  cache_creation_tokens: number
  cache_read_tokens: number
  standard_cost: number
  /** false: another user's call on my account — usage only. */
  is_self: boolean
  api_key_name: string | null
  /** Only for my own calls. */
  charged: number | null
}

export interface OwnedUsagePage {
  items: OwnedUsageItem[]
  next_cursor: string | null
}

export interface OwnedUsageQuery {
  /** RFC3339 (UTC); half-open [start, end), at most 31 days. */
  start: string
  end: string
  /** 1..100, server default 50. */
  limit?: number
  /** Opaque cursor from the previous page. */
  cursor?: string | null
}

/** Submitting an application waits longer than the default 30 s (code exchange + automatic approval + read-back). */
export const SUBMIT_TIMEOUT_MS = 60_000

export const hostedApi = {
  async listOwnedAccounts(): Promise<OwnedAccount[]> {
    const { data } = await api.get<{ items: OwnedAccount[] | null }>('/hosted/owned-accounts')
    return (data?.items ?? []).map((a) => ({ ...a, windows: a.windows ?? [] }))
  },
  async listOwnedAccountUsage(accountId: number, query: OwnedUsageQuery, signal?: AbortSignal): Promise<OwnedUsagePage> {
    const params: Record<string, string | number> = { start: query.start, end: query.end }
    if (query.limit != null) params.limit = query.limit
    if (query.cursor) params.cursor = query.cursor
    const { data } = await api.get<OwnedUsagePage>(`/hosted/owned-accounts/${encodeURIComponent(String(accountId))}/usage`, { params, signal })
    return { items: data?.items ?? [], next_cursor: data?.next_cursor || null }
  },

  /* ---------- Self-onboarding ---------- */
  async selfOnboardConfig(): Promise<SelfOnboardConfig> {
    const { data } = await api.get<SelfOnboardConfig>('/hosted/self-onboard/config')
    const out: SelfOnboardConfig = {
      enabled: data?.enabled === true,
      exchange_proxy_configured: data?.exchange_proxy_configured === true,
      max_pending: typeof data?.max_pending === 'number' ? data.max_pending : 3,
      auto_approve_enabled: data?.auto_approve_enabled === true,
      fee_rate: typeof data?.fee_rate === 'number' && Number.isFinite(data.fee_rate) && data.fee_rate >= 0 ? data.fee_rate : null
    }
    if (Array.isArray(data?.platforms)) {
      out.platforms = data.platforms.filter((p): p is string => typeof p === 'string' && p.trim() !== '')
    }
    if (data?.fee_rates_by_platform && typeof data.fee_rates_by_platform === 'object' && !Array.isArray(data.fee_rates_by_platform)) {
      const rates: Record<string, number> = {}
      for (const [k, v] of Object.entries(data.fee_rates_by_platform)) {
        if (k === '__proto__' || k === 'constructor' || k === 'prototype') continue
        if (typeof v === 'number' && Number.isFinite(v) && v >= 0) rates[k] = v
      }
      if (Object.keys(rates).length > 0) out.fee_rates_by_platform = rates
    }
    return out
  },
  async createAuthUrl(params?: SelfOnboardAuthUrlRequest): Promise<SelfOnboardAuthUrl> {
    if (params && (params.platform || params.proxy)) {
      const { data } = await api.post<SelfOnboardAuthUrl>('/hosted/self-onboard/auth-url', params)
      return data
    }
    const { data } = await api.post<SelfOnboardAuthUrl>('/hosted/applications/auth-url')
    return data
  },
  async submitApplication(req: SelfOnboardSubmit): Promise<HostedApplication> {
    // The server may exchange the code (≤ 20 s), check the proxy and approve automatically (≤ 10 s) before answering.
    const { data } = await api.post<HostedApplication>('/hosted/applications', req, { timeout: SUBMIT_TIMEOUT_MS })
    return data
  },
  async listApplications(): Promise<HostedApplication[]> {
    const { data } = await api.get<{ items: HostedApplication[] | null }>('/hosted/applications')
    return data?.items ?? []
  },
  async cancelApplication(id: number): Promise<HostedApplication> {
    const { data } = await api.post<HostedApplication>(`/hosted/applications/${encodeURIComponent(String(id))}/cancel`)
    return data
  },
  async setOwnerState(accountId: number, action: 'pause' | 'resume' | 'withdraw'): Promise<OwnerState> {
    const { data } = await api.post<OwnerState>(`/hosted/owned-accounts/${encodeURIComponent(String(accountId))}/${action}`)
    return data
  }
}
