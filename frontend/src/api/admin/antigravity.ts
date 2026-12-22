/**
 * Admin Antigravity OAuth & Token Refresh API endpoints
 */

import { apiClient } from '../client'
import { i18n } from '@/i18n'

export interface AntigravityAccountSummary {
  id: number
  name: string
  notes?: string | null
  platform: string
  type: string
  status: string
  schedulable: boolean
  proxy_id?: number | null
  concurrency: number
  priority: number
  group_ids: number[]
  created_at: string
  updated_at: string
}

export interface AntigravityGenerateAuthUrlPayload {
  proxy_id?: number | null
}

export interface AntigravityGenerateAuthUrlResponse {
  auth_url: string
  session_id: string
  expires_at?: string
}

export interface AntigravityCreateFromOAuthPayload {
  session_id: string
  code: string
  state: string
  proxy_id?: number | null
  name?: string
  notes?: string | null
  concurrency?: number
  priority?: number
  group_ids?: number[]
}

export interface AntigravityReauthPayload {
  session_id: string
  code: string
  state: string
  proxy_id?: number | null
}

export interface AntigravityOAuthAccountResponse {
  account: AntigravityAccountSummary | null
  token_expires_at?: string
  project_id?: string
  tier_id?: string
  tier_name?: string
  email?: string
  warnings?: string[]
}

export interface AntigravityRefreshResponse {
  account: AntigravityAccountSummary | null
  outcome: 'refreshed' | 'already_refreshed' | string
  token_expires_at?: string
}

/**
 * Exhaustive mapping from backend Antigravity error `reason` codes (Section 1.3)
 * to i18n keys. Unknown reasons MUST fall back to the caller's fallback key and
 * never surface raw upstream error messages.
 */
export const ANTIGRAVITY_ERROR_REASON_KEYS: Readonly<Record<string, string>> = {
  PLATFORM_RETIRED: 'admin.accounts.antigravity.errors.PLATFORM_RETIRED',
  PLATFORM_UNSUPPORTED: 'admin.accounts.antigravity.errors.PLATFORM_UNSUPPORTED',
  ANTIGRAVITY_OAUTH_NOT_CONFIGURED: 'admin.accounts.antigravity.errors.ANTIGRAVITY_OAUTH_NOT_CONFIGURED',
  ANTIGRAVITY_OAUTH_SESSION_STORE_UNAVAILABLE: 'admin.accounts.antigravity.errors.ANTIGRAVITY_OAUTH_SESSION_STORE_UNAVAILABLE',
  ANTIGRAVITY_OAUTH_SESSION_INVALID: 'admin.accounts.antigravity.errors.ANTIGRAVITY_OAUTH_SESSION_INVALID',
  ANTIGRAVITY_OAUTH_STATE_MISMATCH: 'admin.accounts.antigravity.errors.ANTIGRAVITY_OAUTH_STATE_MISMATCH',
  ANTIGRAVITY_OAUTH_STATE_GEN_FAILED: 'admin.accounts.antigravity.errors.ANTIGRAVITY_OAUTH_STATE_GEN_FAILED',
  ANTIGRAVITY_OAUTH_SESSION_GEN_FAILED: 'admin.accounts.antigravity.errors.ANTIGRAVITY_OAUTH_SESSION_GEN_FAILED',
  ANTIGRAVITY_OAUTH_PKCE_GEN_FAILED: 'admin.accounts.antigravity.errors.ANTIGRAVITY_OAUTH_PKCE_GEN_FAILED',
  ANTIGRAVITY_AUTH_CODE_INVALID: 'admin.accounts.antigravity.errors.ANTIGRAVITY_AUTH_CODE_INVALID',
  ANTIGRAVITY_OAUTH_AUTH_REVOKED: 'admin.accounts.antigravity.errors.ANTIGRAVITY_OAUTH_AUTH_REVOKED',
  ANTIGRAVITY_OAUTH_CLIENT_CONFIG_ERROR: 'admin.accounts.antigravity.errors.ANTIGRAVITY_OAUTH_CLIENT_CONFIG_ERROR',
  ANTIGRAVITY_UPSTREAM_RATE_LIMITED: 'admin.accounts.antigravity.errors.ANTIGRAVITY_UPSTREAM_RATE_LIMITED',
  ANTIGRAVITY_TOKEN_EXCHANGE_FAILED: 'admin.accounts.antigravity.errors.ANTIGRAVITY_TOKEN_EXCHANGE_FAILED',
  ANTIGRAVITY_TOKEN_REFRESH_FAILED: 'admin.accounts.antigravity.errors.ANTIGRAVITY_TOKEN_REFRESH_FAILED',
  ANTIGRAVITY_ACCOUNT_NOT_MANAGEABLE: 'admin.accounts.antigravity.errors.ANTIGRAVITY_ACCOUNT_NOT_MANAGEABLE',
  ANTIGRAVITY_CREDENTIALS_MANAGED_BY_OAUTH: 'admin.accounts.antigravity.errors.ANTIGRAVITY_CREDENTIALS_MANAGED_BY_OAUTH',
  ANTIGRAVITY_ACCOUNT_TYPE_IMMUTABLE: 'admin.accounts.antigravity.errors.ANTIGRAVITY_ACCOUNT_TYPE_IMMUTABLE',
  ANTIGRAVITY_GROUP_SELF_USE_ONLY: 'admin.accounts.antigravity.errors.ANTIGRAVITY_GROUP_SELF_USE_ONLY',
  ANTIGRAVITY_GROUP_INVALID: 'admin.accounts.antigravity.errors.ANTIGRAVITY_GROUP_INVALID',
  GROUP_NOT_FOUND: 'admin.accounts.antigravity.errors.GROUP_NOT_FOUND',
  INVALID_PROXY: 'admin.accounts.antigravity.errors.INVALID_PROXY',
  ANTIGRAVITY_REAUTH_IDENTITY_MISMATCH: 'admin.accounts.antigravity.errors.ANTIGRAVITY_REAUTH_IDENTITY_MISMATCH',
  ANTIGRAVITY_USERINFO_UNAVAILABLE: 'admin.accounts.antigravity.errors.ANTIGRAVITY_USERINFO_UNAVAILABLE',
  ANTIGRAVITY_REFRESH_LOCK_UNAVAILABLE: 'admin.accounts.antigravity.errors.ANTIGRAVITY_REFRESH_LOCK_UNAVAILABLE',
  ANTIGRAVITY_REFRESH_IN_PROGRESS: 'admin.accounts.antigravity.errors.ANTIGRAVITY_REFRESH_IN_PROGRESS',
  ANTIGRAVITY_ACCOUNT_PERSIST_FAILED: 'admin.accounts.antigravity.errors.ANTIGRAVITY_ACCOUNT_PERSIST_FAILED',
  ANTIGRAVITY_DB_READ_FAILED: 'admin.accounts.antigravity.errors.ANTIGRAVITY_DB_READ_FAILED',
  ANTIGRAVITY_PASSIVE_USAGE_UNSUPPORTED: 'admin.accounts.antigravity.errors.ANTIGRAVITY_PASSIVE_USAGE_UNSUPPORTED'
}

const KNOWN_WARNING_KEYS: Readonly<Record<string, string>> = {
  userinfo_unavailable: 'admin.accounts.antigravity.warnings.userinfo_unavailable',
  load_code_assist_unavailable: 'admin.accounts.antigravity.warnings.load_code_assist_unavailable'
}

export function extractErrorReason(err: unknown): string | undefined {
  const reason = (err as { reason?: unknown } | null)?.reason
  return typeof reason === 'string' && reason.length > 0 ? reason : undefined
}

/**
 * Localizes only known Antigravity error reason codes. Unknown errors always
 * resolve to `t(fallbackKey)` so raw upstream messages are never shown.
 */
export function localizeAntigravityError(err: unknown, fallbackKey: string): string {
  const reason = extractErrorReason(err)
  if (reason && Object.prototype.hasOwnProperty.call(ANTIGRAVITY_ERROR_REASON_KEYS, reason)) {
    return i18n.global.t(ANTIGRAVITY_ERROR_REASON_KEYS[reason])
  }
  return i18n.global.t(fallbackKey)
}

/**
 * Maps known Antigravity warning codes to localized strings; unknown codes map
 * to a generic localized fallback so raw payloads are never surfaced.
 */
export function localizeAntigravityWarnings(warnings: unknown): string[] {
  if (!Array.isArray(warnings) || warnings.length === 0) return []
  const seen = new Set<string>()
  const out: string[] = []
  for (const raw of warnings) {
    const code = typeof raw === 'string' ? raw : ''
    const key =
      code && Object.prototype.hasOwnProperty.call(KNOWN_WARNING_KEYS, code)
        ? KNOWN_WARNING_KEYS[code]
        : 'admin.accounts.antigravity.warnings.unknown'
    if (!seen.has(key)) {
      seen.add(key)
      out.push(i18n.global.t(key))
    }
  }
  return out
}

export async function generateAuthUrl(
  payload: AntigravityGenerateAuthUrlPayload = {}
): Promise<AntigravityGenerateAuthUrlResponse> {
  const body: { proxy_id?: number } = {}
  if (typeof payload.proxy_id === 'number' && payload.proxy_id > 0) {
    body.proxy_id = payload.proxy_id
  }
  const { data } = await apiClient.post<AntigravityGenerateAuthUrlResponse>(
    '/admin/antigravity/generate-auth-url',
    body
  )
  return data
}

export async function createFromOAuth(
  payload: AntigravityCreateFromOAuthPayload
): Promise<AntigravityOAuthAccountResponse> {
  const body: AntigravityCreateFromOAuthPayload = {
    session_id: payload.session_id,
    code: payload.code,
    state: payload.state
  }
  if (typeof payload.proxy_id === 'number' && payload.proxy_id > 0) {
    body.proxy_id = payload.proxy_id
  }
  if (typeof payload.name === 'string' && payload.name.trim()) {
    body.name = payload.name.trim()
  }
  if (payload.notes !== undefined) {
    body.notes = payload.notes
  }
  if (typeof payload.concurrency === 'number' && Number.isFinite(payload.concurrency) && payload.concurrency > 0) {
    body.concurrency = Math.trunc(payload.concurrency)
  }
  if (typeof payload.priority === 'number' && Number.isFinite(payload.priority)) {
    body.priority = Math.trunc(payload.priority)
  }
  if (Array.isArray(payload.group_ids)) {
    body.group_ids = payload.group_ids
  }
  const { data } = await apiClient.post<AntigravityOAuthAccountResponse>(
    '/admin/antigravity/create-from-oauth',
    body
  )
  return data
}

export async function reauthAccount(
  accountId: number,
  payload: AntigravityReauthPayload
): Promise<AntigravityOAuthAccountResponse> {
  const body: AntigravityReauthPayload = {
    session_id: payload.session_id,
    code: payload.code,
    state: payload.state
  }
  if (typeof payload.proxy_id === 'number' && payload.proxy_id > 0) {
    body.proxy_id = payload.proxy_id
  }
  const { data } = await apiClient.post<AntigravityOAuthAccountResponse>(
    `/admin/antigravity/accounts/${accountId}/reauth`,
    body
  )
  return data
}

export async function refreshAccount(accountId: number): Promise<AntigravityRefreshResponse> {
  const { data } = await apiClient.post<AntigravityRefreshResponse>(
    `/admin/antigravity/accounts/${accountId}/refresh`
  )
  return data
}

export const antigravityAPI = {
  generateAuthUrl,
  createFromOAuth,
  reauthAccount,
  refreshAccount
}

export default antigravityAPI
