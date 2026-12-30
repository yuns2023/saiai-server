/**
 * Admin Grok OAuth (RFC 8628 Device Code) & Token Refresh API endpoints
 */

import { apiClient } from '../client'
import { i18n } from '@/i18n'

export interface GrokAccountSummary {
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
  rate_multiplier?: number | null
  group_ids: number[]
  created_at: string
  updated_at: string
}

export interface GrokDeviceCodePayload {
  proxy_id?: number | null
}

export interface GrokDeviceCodeResponse {
  session_id: string
  user_code: string
  verification_uri: string
  verification_uri_complete: string
  expires_in: number
  interval: number
  expires_at?: string
}

export interface GrokCreateFromDevicePayload {
  session_id: string
  proxy_id?: number | null
  name?: string
  notes?: string | null
  concurrency?: number
  priority?: number
  rate_multiplier?: number | null
  group_ids?: number[]
  carpool_users_only?: boolean
  carpool_user_ids?: number[]
  carpool_api_key_ids?: number[]
}

export interface GrokReauthPayload {
  session_id: string
  proxy_id?: number | null
}

export interface GrokOAuthAccountResponse {
  account: GrokAccountSummary | null
  token_expires_at?: string
  subscription_tier?: string
  xai_user_id?: string
  email?: string
}

export interface GrokRefreshResponse {
  account: GrokAccountSummary | null
  outcome: 'refreshed' | 'already_refreshed' | string
  token_expires_at?: string
}

export const GROK_ERROR_REASON_KEYS: Readonly<Record<string, string>> = {
  PLATFORM_UNSUPPORTED: 'admin.accounts.grok.errors.PLATFORM_UNSUPPORTED',
  GROK_OAUTH_SESSION_STORE_UNAVAILABLE: 'admin.accounts.grok.errors.GROK_OAUTH_SESSION_STORE_UNAVAILABLE',
  GROK_OAUTH_SESSION_INVALID: 'admin.accounts.grok.errors.GROK_OAUTH_SESSION_INVALID',
  GROK_AUTHORIZATION_PENDING: 'admin.accounts.grok.errors.GROK_AUTHORIZATION_PENDING',
  GROK_SLOW_DOWN: 'admin.accounts.grok.errors.GROK_SLOW_DOWN',
  GROK_DEVICE_CODE_EXPIRED: 'admin.accounts.grok.errors.GROK_DEVICE_CODE_EXPIRED',
  GROK_ACCESS_DENIED: 'admin.accounts.grok.errors.GROK_ACCESS_DENIED',
  GROK_DEVICE_CODE_INVALID: 'admin.accounts.grok.errors.GROK_DEVICE_CODE_INVALID',
  GROK_DEVICE_CODE_FAILED: 'admin.accounts.grok.errors.GROK_DEVICE_CODE_FAILED',
  GROK_SUBSCRIPTION_REQUIRED: 'admin.accounts.grok.errors.GROK_SUBSCRIPTION_REQUIRED',
  GROK_ACCOUNT_BLOCKED: 'admin.accounts.grok.errors.GROK_ACCOUNT_BLOCKED',
  GROK_SUBSCRIPTION_CHECK_FAILED: 'admin.accounts.grok.errors.GROK_SUBSCRIPTION_CHECK_FAILED',
  GROK_ACCOUNT_NOT_MANAGEABLE: 'admin.accounts.grok.errors.GROK_ACCOUNT_NOT_MANAGEABLE',
  GROK_CREDENTIALS_MANAGED_BY_OAUTH: 'admin.accounts.grok.errors.GROK_CREDENTIALS_MANAGED_BY_OAUTH',
  GROK_ACCOUNT_TYPE_IMMUTABLE: 'admin.accounts.grok.errors.GROK_ACCOUNT_TYPE_IMMUTABLE',
  GROK_GROUP_INVALID: 'admin.accounts.grok.errors.GROK_GROUP_INVALID',
  GROK_REAUTH_IDENTITY_MISMATCH: 'admin.accounts.grok.errors.GROK_REAUTH_IDENTITY_MISMATCH',
  GROK_TOKEN_EXCHANGE_FAILED: 'admin.accounts.grok.errors.GROK_TOKEN_EXCHANGE_FAILED',
  GROK_TOKEN_REFRESH_FAILED: 'admin.accounts.grok.errors.GROK_TOKEN_REFRESH_FAILED',
  GROK_OAUTH_AUTH_REVOKED: 'admin.accounts.grok.errors.GROK_OAUTH_AUTH_REVOKED',
  GROK_UPSTREAM_RATE_LIMITED: 'admin.accounts.grok.errors.GROK_UPSTREAM_RATE_LIMITED',
  GROK_REFRESH_LOCK_UNAVAILABLE: 'admin.accounts.grok.errors.GROK_REFRESH_LOCK_UNAVAILABLE',
  GROK_REFRESH_IN_PROGRESS: 'admin.accounts.grok.errors.GROK_REFRESH_IN_PROGRESS',
  GROK_ACCOUNT_PERSIST_FAILED: 'admin.accounts.grok.errors.GROK_ACCOUNT_PERSIST_FAILED',
  GROUP_NOT_FOUND: 'admin.accounts.grok.errors.GROUP_NOT_FOUND',
  INVALID_PROXY: 'admin.accounts.grok.errors.INVALID_PROXY'
}

export function extractGrokErrorReason(err: unknown): string | undefined {
  const e = err as { reason?: unknown; response?: { data?: { reason?: unknown } } } | null
  const reason = e?.reason ?? e?.response?.data?.reason
  return typeof reason === 'string' && reason.length > 0 ? reason : undefined
}

export function localizeGrokError(err: unknown, fallbackKey: string): string {
  const reason = extractGrokErrorReason(err)
  if (reason && Object.prototype.hasOwnProperty.call(GROK_ERROR_REASON_KEYS, reason)) {
    return i18n.global.t(GROK_ERROR_REASON_KEYS[reason])
  }
  return i18n.global.t(fallbackKey)
}

export async function startDeviceCode(
  payload: GrokDeviceCodePayload = {}
): Promise<GrokDeviceCodeResponse> {
  const body: { proxy_id?: number } = {}
  if (typeof payload.proxy_id === 'number' && payload.proxy_id > 0) {
    body.proxy_id = payload.proxy_id
  }
  const { data } = await apiClient.post<GrokDeviceCodeResponse>(
    '/admin/grok/device-code',
    body
  )
  return data
}

export async function createFromDevice(
  payload: GrokCreateFromDevicePayload
): Promise<GrokOAuthAccountResponse> {
  const body: GrokCreateFromDevicePayload = {
    session_id: payload.session_id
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
  if (typeof payload.rate_multiplier === 'number' && Number.isFinite(payload.rate_multiplier) && payload.rate_multiplier >= 0) {
    body.rate_multiplier = payload.rate_multiplier
  }
  if (Array.isArray(payload.group_ids)) {
    body.group_ids = payload.group_ids
  }
  if (typeof payload.carpool_users_only === 'boolean') {
    body.carpool_users_only = payload.carpool_users_only
  }
  if (Array.isArray(payload.carpool_user_ids)) {
    body.carpool_user_ids = payload.carpool_user_ids
  }
  if (Array.isArray(payload.carpool_api_key_ids)) {
    body.carpool_api_key_ids = payload.carpool_api_key_ids
  }
  const { data } = await apiClient.post<GrokOAuthAccountResponse>(
    '/admin/grok/create-from-device',
    body
  )
  return data
}

export async function reauthAccount(
  accountId: number,
  payload: GrokReauthPayload
): Promise<GrokOAuthAccountResponse> {
  const body: GrokReauthPayload = {
    session_id: payload.session_id
  }
  if (typeof payload.proxy_id === 'number' && payload.proxy_id > 0) {
    body.proxy_id = payload.proxy_id
  }
  const { data } = await apiClient.post<GrokOAuthAccountResponse>(
    `/admin/grok/accounts/${accountId}/reauth`,
    body
  )
  return data
}

export async function refreshAccount(accountId: number): Promise<GrokRefreshResponse> {
  const { data } = await apiClient.post<GrokRefreshResponse>(
    `/admin/grok/accounts/${accountId}/refresh`
  )
  return data
}

export const grokAPI = {
  startDeviceCode,
  createFromDevice,
  reauthAccount,
  refreshAccount
}

export default grokAPI
