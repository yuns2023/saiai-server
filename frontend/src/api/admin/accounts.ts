/**
 * Admin Accounts API endpoints
 * Handles AI platform account management for administrators
 */

import { apiClient } from '../client'
import { i18n } from '@/i18n'
import { createRequestThrottle, runThrottledWithRetry } from '@/utils/requestThrottle'
import type {
  Account,
  CreateAccountRequest,
  UpdateAccountRequest,
  PaginatedResponse,
  AccountUsageInfo,
  WindowStats,
  UsageWindowRestart,
  ClaudeModel,
  AccountUsageStatsResponse,
  TempUnschedulableStatus,
  AdminDataExportPayload,
  AdminDataImportPayload,
  AdminDataImportResult
} from '@/types'

/**
 * List all accounts with pagination
 * @param page - Page number (default: 1)
 * @param pageSize - Items per page (default: 20)
 * @param filters - Optional filters
 * @returns Paginated list of accounts
 */
export async function list(
  page: number = 1,
  pageSize: number = 20,
  filters?: {
    platform?: string
    type?: string
    status?: string
    group?: string
    search?: string
    owner_user_id?: number
    lite?: string
    /** Server-side sort key (see utils/accountListSort); omitted = id DESC. */
    sort_by?: string
    sort_order?: 'asc' | 'desc'
  },
  options?: {
    signal?: AbortSignal
  }
): Promise<PaginatedResponse<Account>> {
  const { data } = await apiClient.get<PaginatedResponse<Account>>('/admin/accounts', {
    params: {
      page,
      page_size: pageSize,
      ...filters
    },
    signal: options?.signal
  })
  return data
}

export interface AccountListWithEtagResult {
  notModified: boolean
  etag: string | null
  data: PaginatedResponse<Account> | null
}

export async function listWithEtag(
  page: number = 1,
  pageSize: number = 20,
  filters?: {
    platform?: string
    type?: string
    status?: string
    group?: string
    search?: string
    owner_user_id?: number
    lite?: string
    /** Server-side sort key (see utils/accountListSort); omitted = id DESC. */
    sort_by?: string
    sort_order?: 'asc' | 'desc'
  },
  options?: {
    signal?: AbortSignal
    etag?: string | null
  }
): Promise<AccountListWithEtagResult> {
  const headers: Record<string, string> = {}
  if (options?.etag) {
    headers['If-None-Match'] = options.etag
  }

  const response = await apiClient.get<PaginatedResponse<Account>>('/admin/accounts', {
    params: {
      page,
      page_size: pageSize,
      ...filters
    },
    headers,
    signal: options?.signal,
    validateStatus: (status) => (status >= 200 && status < 300) || status === 304
  })

  const etagHeader = typeof response.headers?.etag === 'string' ? response.headers.etag : null
  if (response.status === 304) {
    return {
      notModified: true,
      etag: etagHeader,
      data: null
    }
  }

  return {
    notModified: false,
    etag: etagHeader,
    data: response.data
  }
}

/**
 * Get account by ID
 * @param id - Account ID
 * @returns Account details
 */
export async function getById(id: number): Promise<Account> {
  const { data } = await apiClient.get<Account>(`/admin/accounts/${id}`)
  return data
}

/**
 * Create new account
 * @param accountData - Account data
 * @returns Created account
 */
/**
 * Account write errors from hosted self-onboarding (and free-price tier
 * binding) rules, in the admin's language: callers show `message`, so it is
 * replaced; `reason` stays.
 */
const LOCALIZED_ACCOUNT_REASONS: Record<string, string> = {
  UPSTREAM_ACCOUNT_ALREADY_EXISTS: 'admin.accounts.errors.upstreamAccountAlreadyExists',
  SELF_ONBOARDED_ACCOUNT_REQUIRES_PROXY: 'admin.accounts.errors.selfOnboardedRequiresProxy',
  SELF_ONBOARDED_ACCOUNT_TYPE_LOCKED: 'admin.accounts.errors.selfOnboardedTypeLocked',
  // Binding an account to a free-price (ask) tier: only owner-shared accounts belong there.
  MARKET_ASK_ADMIN_MEMBER_FORBIDDEN: 'market.errors.MARKET_ASK_ADMIN_MEMBER_FORBIDDEN',
  PLATFORM_RETIRED: 'admin.accounts.antigravity.errors.PLATFORM_RETIRED',
  PLATFORM_UNSUPPORTED: 'admin.accounts.antigravity.errors.PLATFORM_UNSUPPORTED',
  ANTIGRAVITY_ACCOUNT_NOT_MANAGEABLE: 'admin.accounts.antigravity.errors.ANTIGRAVITY_ACCOUNT_NOT_MANAGEABLE',
  ANTIGRAVITY_CREDENTIALS_MANAGED_BY_OAUTH: 'admin.accounts.antigravity.errors.ANTIGRAVITY_CREDENTIALS_MANAGED_BY_OAUTH',
  ANTIGRAVITY_ACCOUNT_TYPE_IMMUTABLE: 'admin.accounts.antigravity.errors.ANTIGRAVITY_ACCOUNT_TYPE_IMMUTABLE',
  ANTIGRAVITY_GROUP_SELF_USE_ONLY: 'admin.accounts.antigravity.errors.ANTIGRAVITY_GROUP_SELF_USE_ONLY',
  ANTIGRAVITY_GROUP_INVALID: 'admin.accounts.antigravity.errors.ANTIGRAVITY_GROUP_INVALID',
  GROUP_NOT_FOUND: 'admin.accounts.antigravity.errors.GROUP_NOT_FOUND',
  INVALID_PROXY: 'admin.accounts.antigravity.errors.INVALID_PROXY',
  ANTIGRAVITY_ACCOUNT_PERSIST_FAILED: 'admin.accounts.antigravity.errors.ANTIGRAVITY_ACCOUNT_PERSIST_FAILED',
  ANTIGRAVITY_DB_READ_FAILED: 'admin.accounts.antigravity.errors.ANTIGRAVITY_DB_READ_FAILED'
}

export function localizeAccountWriteError(err: unknown): unknown {
  const reason = (err as { reason?: unknown } | null)?.reason
  if (typeof reason === 'string' && LOCALIZED_ACCOUNT_REASONS[reason]) {
    return { ...(err as object), message: i18n.global.t(LOCALIZED_ACCOUNT_REASONS[reason]) }
  }
  return err
}

export async function create(accountData: CreateAccountRequest): Promise<Account> {
  try {
    const { data } = await apiClient.post<Account>('/admin/accounts', accountData)
    return data
  } catch (err) {
    throw localizeAccountWriteError(err)
  }
}

/**
 * Update account
 * @param id - Account ID
 * @param updates - Fields to update
 * @returns Updated account
 */
export async function update(id: number, updates: UpdateAccountRequest): Promise<Account> {
  try {
    const { data } = await apiClient.put<Account>(`/admin/accounts/${id}`, updates)
    return data
  } catch (err) {
    throw localizeAccountWriteError(err)
  }
}

/**
 * Delete account
 * @param id - Account ID
 * @returns Success confirmation
 */
export async function deleteAccount(id: number): Promise<{ message: string }> {
  const { data } = await apiClient.delete<{ message: string }>(`/admin/accounts/${id}`)
  return data
}

/**
 * Toggle account status
 * @param id - Account ID
 * @param status - New status
 * @returns Updated account
 */
export async function toggleStatus(id: number, status: 'active' | 'inactive'): Promise<Account> {
  return update(id, { status })
}

export interface ClaudeDeviceOwner {
  user_id: number
  username?: string
  email?: string
  api_key_id: number
  api_key_name?: string
}

export interface ClaudeCarpoolDevice {
  last_owner?: ClaudeDeviceOwner
  device_key: string
  original_device_id: string
  public_device_id: string
  created_at: number
  last_seen_at: number
  last_user_agent?: string
  last_os?: string
  last_arch?: string
  last_runtime?: string
  last_runtime_version?: string
  last_sdk_version?: string
  /** Platform state used by upstream device grouping (absent = undecided). */
  platform_family?: string
  platform_arch?: string
  platform_major?: string
  platform_source?: 'self' | 'borrowed' | 'none' | string
  /** family|major|arch of a decided platform state. */
  group_key?: string
  /** The upstream device id under the current config (derived, not observed). */
  derived_upstream_device_id?: string
  derived_grouped?: boolean
}

export interface ClaudeCarpoolOverflowDevice {
  last_owner?: ClaudeDeviceOwner
  device_key: string
  original_device_id: string
  first_rejected_at: number
  last_rejected_at: number
  reject_count: number
  last_user_agent?: string
}

export interface ClaudeCarpoolDeviceOverview {
  maintenance_enabled?: boolean
  next_maintenance_at?: string
  /** -1 means no cycle budget; the fixed device limit still applies. */
  admissions_remaining?: number
  unlimited_devices: boolean
  /** Upstream device grouping by platform is in effect. */
  group_device_ids?: boolean
  recorded_limit: number
  recorded_count: number
  overflow_count: number
  recorded_items: ClaudeCarpoolDevice[]
  overflow_items: ClaudeCarpoolOverflowDevice[]
}

export interface ClaudeSharedBucket {
  bucket: number
  public_device_id: string
  last_seen_at?: number
  last_user_agent?: string
  user_agent?: string
  stainless_lang?: string
  stainless_package_version?: string
  stainless_os?: string
  stainless_arch?: string
  stainless_runtime?: string
  stainless_runtime_version?: string
  x_app?: string
  anthropic_beta?: string
  anthropic_version?: string
  dangerous_direct_access?: string
}

export interface ClaudePinnedBinding {
  group_id: number
  account_id: number
  account_name?: string
  account_uuid?: string
  slot_key: string
  device_key: string
  original_device_id: string
  first_bound_at: number
  last_used_at: number
}

export interface ClaudeSingleDeviceSlot {
  slot: number
  slot_key: string
  last_seen_at?: number
  last_user_agent?: string
  user_agent?: string
  accept?: string
  content_type?: string
  accept_encoding?: string
  stainless_lang?: string
  stainless_package_version?: string
  stainless_os?: string
  stainless_arch?: string
  stainless_runtime?: string
  stainless_runtime_version?: string
  x_app?: string
  anthropic_version?: string
}

export async function listClaudeCarpoolDevices(id: number): Promise<ClaudeCarpoolDeviceOverview> {
  const { data } = await apiClient.get<ClaudeCarpoolDeviceOverview>(`/admin/accounts/${id}/claude-carpool-devices`)
  return data
}

export async function deleteClaudeCarpoolDevice(id: number, deviceKey: string): Promise<{ message: string }> {
  const { data } = await apiClient.delete<{ message: string }>(`/admin/accounts/${id}/claude-carpool-devices/${deviceKey}`)
  return data
}

export async function listClaudeSingleDeviceAdmissions(id: number): Promise<ClaudeCarpoolDeviceOverview> {
  const { data } = await apiClient.get<ClaudeCarpoolDeviceOverview>(`/admin/accounts/${id}/claude-single-device-admissions`)
  return data
}

export async function deleteClaudeSingleDeviceAdmission(id: number, deviceKey: string): Promise<{ message: string }> {
  const { data } = await apiClient.delete<{ message: string }>(`/admin/accounts/${id}/claude-single-device-admissions/${encodeURIComponent(deviceKey)}`)
  return data
}

export async function listClaudeSharedBuckets(id: number): Promise<ClaudeSharedBucket[]> {
  const { data } = await apiClient.get<{ items: ClaudeSharedBucket[] }>(`/admin/accounts/${id}/claude-shared-buckets`)
  return data.items || []
}

export async function deleteClaudeSharedBucket(id: number, bucket: number): Promise<{ message: string }> {
  const { data } = await apiClient.delete<{ message: string }>(`/admin/accounts/${id}/claude-shared-buckets/${bucket}`)
  return data
}

export async function getClaudePinnedBinding(id: number): Promise<ClaudePinnedBinding | null> {
  const { data } = await apiClient.get<{ item: ClaudePinnedBinding | null }>(`/admin/accounts/${id}/claude-pinned-binding`)
  return data.item || null
}

export async function listClaudeSingleDeviceSlots(id: number): Promise<ClaudeSingleDeviceSlot[]> {
  const { data } = await apiClient.get<{ items: ClaudeSingleDeviceSlot[] }>(`/admin/accounts/${id}/claude-single-device-slots`)
  return data.items || []
}

export async function deleteClaudePinnedBinding(id: number): Promise<{ message: string }> {
  const { data } = await apiClient.delete<{ message: string }>(`/admin/accounts/${id}/claude-pinned-binding`)
  return data
}

/**
 * Refresh account credentials
 * @param id - Account ID
 * @returns Updated account
 */
export async function refreshCredentials(id: number): Promise<Account> {
  const { data } = await apiClient.post<Account>(`/admin/accounts/${id}/refresh`)
  return data
}

/**
 * Get account usage statistics
 * @param id - Account ID
 * @param days - Number of days (default: 30)
 * @returns Account usage statistics with history, summary, and models
 */
export async function getStats(id: number, range: number | { start_time: string; end_time: string; timezone: string } = 30): Promise<AccountUsageStatsResponse> {
  const { data } = await apiClient.get<AccountUsageStatsResponse>(`/admin/accounts/${id}/stats`, {
    params: typeof range === 'number' ? { days: range } : range
  })
  return data
}

/**
 * Clear account error
 * @param id - Account ID
 * @returns Updated account
 */
export async function clearError(id: number): Promise<Account> {
  const { data } = await apiClient.post<Account>(`/admin/accounts/${id}/clear-error`)
  return data
}

/**
 * Get account usage information (5h/7d window)
 * @param id - Account ID
 * @returns Account usage info
 */
// Shared by every usage cell on the accounts page so a full-page refresh no longer
// bursts ~100 requests into the edge per-IP limit (20 r/s, burst 80). Per tab and
// usage-only: other tabs/requests share the same edge quota, hence the 503 retry.
// Page loads pass 'passive' or no source; an explicit 'active' is a user-initiated
// single lookup (row 查询 button, quota-window modal) and jumps the queue.
const usageRequestThrottle = createRequestThrottle({ capacity: 40, refillPerSecond: 10 })

export async function getUsage(id: number, source?: 'passive' | 'active'): Promise<AccountUsageInfo> {
  return runThrottledWithRetry(usageRequestThrottle, async () => {
    const { data } = await apiClient.get<AccountUsageInfo>(`/admin/accounts/${id}/usage`, {
      params: source ? { source } : undefined
    })
    return data
  }, 2, 1500, { priority: source === 'active' })
}

/**
 * Clear account rate limit status
 * @param id - Account ID
 * @returns Updated account
 */
export async function clearRateLimit(id: number): Promise<Account> {
  const { data } = await apiClient.post<Account>(
    `/admin/accounts/${id}/clear-rate-limit`
  )
  return data
}

/**
 * Recover account runtime state in one call
 * @param id - Account ID
 * @returns Updated account
 */
export async function recoverState(id: number): Promise<Account> {
  const { data } = await apiClient.post<Account>(`/admin/accounts/${id}/recover-state`)
  return data
}

/**
 * Clear locally cached provider 5h/7d quota snapshots.
 * This does not send an upstream request; the next normal request repopulates the snapshot.
 */
export async function clearQuotaSnapshot(id: number): Promise<Account> {
  const { data } = await apiClient.post<Account>(
    `/admin/accounts/${id}/clear-quota-snapshot`
  )
  return data
}

/**
 * Restart a quota window's statistics (admin-only, statistics only) for an
 * upstream reset that kept the window's reset time. expectedReset is the
 * reset the admin was looking at (unix seconds); a moved window returns 409.
 */
export async function setQuotaWindowRestart(
  id: number,
  payload: { window: 'seven_day'; expected_reset: number; start?: string }
): Promise<UsageWindowRestart> {
  const { data } = await apiClient.post<UsageWindowRestart>(`/admin/accounts/${id}/quota-window-restart`, payload)
  return data
}

export async function clearQuotaWindowRestart(id: number, expectedReset: number, window: 'seven_day' = 'seven_day'): Promise<void> {
  await apiClient.delete(`/admin/accounts/${id}/quota-window-restart`, { params: { window, expected_reset: expectedReset } })
}

/**
 * Reset account quota usage
 * @param id - Account ID
 * @returns Updated account
 */
export async function resetAccountQuota(id: number): Promise<Account> {
  const { data } = await apiClient.post<Account>(
    `/admin/accounts/${id}/reset-quota`
  )
  return data
}

/**
 * Get temporary unschedulable status
 * @param id - Account ID
 * @returns Status with detail state if active
 */
export async function getTempUnschedulableStatus(id: number): Promise<TempUnschedulableStatus> {
  const { data } = await apiClient.get<TempUnschedulableStatus>(
    `/admin/accounts/${id}/temp-unschedulable`
  )
  return data
}

/**
 * Reset temporary unschedulable status
 * @param id - Account ID
 * @returns Success confirmation
 */
export async function resetTempUnschedulable(id: number): Promise<{ message: string }> {
  const { data } = await apiClient.delete<{ message: string }>(
    `/admin/accounts/${id}/temp-unschedulable`
  )
  return data
}

/**
 * Generate OAuth authorization URL
 * @param endpoint - API endpoint path
 * @param config - Proxy configuration
 * @returns Auth URL and session ID
 */
export async function generateAuthUrl(
  endpoint: string,
  config: { proxy_id?: number }
): Promise<{ auth_url: string; session_id: string }> {
  const { data } = await apiClient.post<{ auth_url: string; session_id: string }>(endpoint, config)
  return data
}

/**
 * Exchange authorization code for tokens
 * @param endpoint - API endpoint path
 * @param exchangeData - Session ID, code, and optional proxy config
 * @returns Token information
 */
export async function exchangeCode(
  endpoint: string,
  exchangeData: { session_id: string; code: string; state?: string; proxy_id?: number }
): Promise<Record<string, unknown>> {
  const { data } = await apiClient.post<Record<string, unknown>>(endpoint, exchangeData)
  return data
}

/**
 * Batch create accounts
 * @param accounts - Array of account data
 * @returns Results of batch creation
 */
export async function batchCreate(accounts: CreateAccountRequest[]): Promise<{
  success: number
  failed: number
  results: Array<{ success: boolean; account?: Account; error?: string }>
}> {
  const { data } = await apiClient.post<{
    success: number
    failed: number
    results: Array<{ success: boolean; account?: Account; error?: string }>
  }>('/admin/accounts/batch', { accounts })
  return data
}

/**
 * Batch update credentials fields for multiple accounts
 * @param request - Batch update request containing account IDs, field name, and value
 * @returns Results of batch update
 */
export async function batchUpdateCredentials(request: {
  account_ids: number[]
  field: string
  value: any
}): Promise<{
  success: number
  failed: number
  results: Array<{ account_id: number; success: boolean; error?: string }>
}> {
  const { data } = await apiClient.post<{
    success: number
    failed: number
    results: Array<{ account_id: number; success: boolean; error?: string }>
  }>('/admin/accounts/batch-update-credentials', request)
  return data
}

/**
 * Bulk update multiple accounts
 * @param accountIds - Array of account IDs
 * @param updates - Fields to update
 * @returns Success confirmation
 */
export async function bulkUpdate(
  accountIds: number[],
  updates: Record<string, unknown>
): Promise<{
  success: number
  failed: number
  success_ids?: number[]
  failed_ids?: number[]
  results: Array<{ account_id: number; success: boolean; error?: string }>
  }> {
  try {
    const { data } = await apiClient.post<{
      success: number
      failed: number
      success_ids?: number[]
      failed_ids?: number[]
      results: Array<{ account_id: number; success: boolean; error?: string }>
    }>('/admin/accounts/bulk-update', {
      account_ids: accountIds,
      ...updates
    })
    return data
  } catch (err) {
    throw localizeAccountWriteError(err)
  }
}

/**
 * Get account today statistics
 * @param id - Account ID
 * @returns Today's stats (requests, tokens, cost)
 */
export async function getTodayStats(id: number): Promise<WindowStats> {
  const { data } = await apiClient.get<WindowStats>(`/admin/accounts/${id}/today-stats`)
  return data
}

export interface BatchTodayStatsResponse {
  stats: Record<string, WindowStats>
}

/**
 * 批量获取多个账号的今日统计
 * @param accountIds - 账号 ID 列表
 * @returns 以账号 ID（字符串）为键的统计映射
 */
export async function getBatchTodayStats(accountIds: number[]): Promise<BatchTodayStatsResponse> {
  const { data } = await apiClient.post<BatchTodayStatsResponse>('/admin/accounts/today-stats/batch', {
    account_ids: accountIds
  })
  return data
}

/**
 * Set account schedulable status
 * @param id - Account ID
 * @param schedulable - Whether the account should participate in scheduling
 * @returns Updated account
 */
export async function setSchedulable(id: number, schedulable: boolean): Promise<Account> {
  try {
    const { data } = await apiClient.post<Account>(`/admin/accounts/${id}/schedulable`, {
      schedulable
    })
    return data
  } catch (err) {
    throw localizeAccountWriteError(err)
  }
}

/**
 * Get available models for an account
 * @param id - Account ID
 * @returns List of available models for this account
 */
export async function getAvailableModels(id: number): Promise<ClaudeModel[]> {
  const { data } = await apiClient.get<ClaudeModel[]>(`/admin/accounts/${id}/models`)
  return data
}

export interface CRSPreviewAccount {
  crs_account_id: string
  kind: string
  name: string
  platform: string
  type: string
}

export interface PreviewFromCRSResult {
  new_accounts: CRSPreviewAccount[]
  existing_accounts: CRSPreviewAccount[]
}

export async function previewFromCrs(params: {
  base_url: string
  username: string
  password: string
}): Promise<PreviewFromCRSResult> {
  const { data } = await apiClient.post<PreviewFromCRSResult>('/admin/accounts/sync/crs/preview', params)
  return data
}

export async function syncFromCrs(params: {
  base_url: string
  username: string
  password: string
  sync_proxies?: boolean
  selected_account_ids?: string[]
}): Promise<{
  created: number
  updated: number
  skipped: number
  failed: number
  items: Array<{
    crs_account_id: string
    kind: string
    name: string
    action: string
    error?: string
  }>
}> {
  const { data } = await apiClient.post<{
    created: number
    updated: number
    skipped: number
    failed: number
    items: Array<{
      crs_account_id: string
      kind: string
      name: string
      action: string
      error?: string
    }>
  }>('/admin/accounts/sync/crs', params)
  return data
}

export async function exportData(options?: {
  ids?: number[]
  filters?: {
    platform?: string
    type?: string
    status?: string
    search?: string
    owner_user_id?: number
  }
  includeProxies?: boolean
}): Promise<AdminDataExportPayload> {
  const params: Record<string, string> = {}
  if (options?.ids && options.ids.length > 0) {
    params.ids = options.ids.join(',')
  } else if (options?.filters) {
    const { platform, type, status, search, owner_user_id } = options.filters
    if (platform) params.platform = platform
    if (type) params.type = type
    if (status) params.status = status
    if (search) params.search = search
    if (owner_user_id && owner_user_id > 0) params.owner_user_id = String(owner_user_id)
  }
  if (options?.includeProxies === false) {
    params.include_proxies = 'false'
  }
  const { data } = await apiClient.get<AdminDataExportPayload>('/admin/accounts/data', { params })
  return data
}

export async function importData(payload: {
  data: AdminDataImportPayload
  skip_default_group_bind?: boolean
}): Promise<AdminDataImportResult> {
  const { data } = await apiClient.post<AdminDataImportResult>('/admin/accounts/data', {
    data: payload.data,
    skip_default_group_bind: payload.skip_default_group_bind
  })
  return data
}

/**
 * Refresh OpenAI token using refresh token
 * @param refreshToken - The refresh token
 * @param proxyId - Optional proxy ID
 * @returns Token information including access_token, email, etc.
 */
export async function refreshOpenAIToken(
  refreshToken: string,
  proxyId?: number | null,
  endpoint: string = '/admin/openai/refresh-token'
): Promise<Record<string, unknown>> {
  const payload: { refresh_token: string; proxy_id?: number } = {
    refresh_token: refreshToken
  }
  if (proxyId) {
    payload.proxy_id = proxyId
  }
  const { data } = await apiClient.post<Record<string, unknown>>(endpoint, payload)
  return data
}

/**
 * Batch operation result type
 */
export interface BatchOperationResult {
  total: number
  success: number
  failed: number
  errors?: Array<{ account_id: number; error: string }>
  warnings?: Array<{ account_id: number; warning: string }>
}

/**
 * Batch clear account errors
 * @param accountIds - Array of account IDs
 * @returns Batch operation result
 */
export async function batchClearError(accountIds: number[]): Promise<BatchOperationResult> {
  const { data } = await apiClient.post<BatchOperationResult>('/admin/accounts/batch-clear-error', {
    account_ids: accountIds
  })
  return data
}

/**
 * Batch refresh account credentials
 * @param accountIds - Array of account IDs
 * @returns Batch operation result
 */
export async function batchRefresh(accountIds: number[]): Promise<BatchOperationResult> {
  const { data } = await apiClient.post<BatchOperationResult>('/admin/accounts/batch-refresh', {
    account_ids: accountIds,
  }, {
    timeout: 120000  // 120s timeout for large batch refreshes
  })
  return data
}

export interface CodexResetCredit {
  id: string
  reset_type: string
  status: string
  granted_at: string
  expires_at: string | null
  title?: string
  description?: string
}

export interface CodexResetResult {
  outcome: 'reset' | 'nothing_to_reset' | 'no_credit' | 'already_redeemed'
  windows_reset: number
  quota_synced: boolean
  sync_error?: string
}

export async function listCodexResetCredits(id: number): Promise<{ available_count: number; credits: CodexResetCredit[] }> {
  const { data } = await apiClient.get(`/admin/accounts/${id}/codex-reset-credits`)
  return data
}

export async function consumeCodexResetCredit(id: number, creditId: string, idempotencyKey: string): Promise<CodexResetResult> {
  const { data } = await apiClient.post<CodexResetResult>(`/admin/accounts/${id}/codex-reset-credits/consume`, {
    credit_id: creditId,
    idempotency_key: idempotencyKey
  }, { timeout: 60000 })
  return data
}

export interface AccountOwnerResult {
  account_id: number
  owner_user_id: number | null
  owner_email: string | null
}

/** Server reason when an account that already belonged to another user is given to someone else. */
export const ACCOUNT_OWNER_TRANSFER_FORBIDDEN = 'ACCOUNT_OWNER_TRANSFER_FORBIDDEN'

/**
 * Set (or clear with null) the account's owner (号主). The key is always sent:
 * the server treats a missing owner_user_id as a bad request, not as "clear".
 */
/** Server reason when a guarded assignment finds the account's hosted groups are no longer exactly that owner's group. */
export const HOSTED_GROUP_OWNER_MISMATCH = 'HOSTED_GROUP_OWNER_MISMATCH'

/**
 * expectHostedGroupId: assign only while the account's hosted group bindings are exactly
 * that group of ownerUserId (else 409 HOSTED_GROUP_OWNER_MISMATCH, nothing written).
 */
export async function setAccountOwner(
  id: number,
  ownerUserId: number | null,
  options?: { expectHostedGroupId?: number }
): Promise<AccountOwnerResult> {
  const body: Record<string, number | null> = { owner_user_id: ownerUserId }
  // Sent whenever given (an invalid value gets the server's 400, never a silent unguarded write).
  if (options && options.expectHostedGroupId !== undefined) body.expect_hosted_group_id = options.expectHostedGroupId
  const { data } = await apiClient.put<AccountOwnerResult>(`/admin/accounts/${id}/owner`, body)
  return data
}

export const accountsAPI = {
  setAccountOwner,
  listCodexResetCredits,
  consumeCodexResetCredit,
  list,
  listWithEtag,
  getById,
  create,
  update,
  delete: deleteAccount,
  toggleStatus,
  listClaudeCarpoolDevices,
  deleteClaudeCarpoolDevice,
  listClaudeSingleDeviceAdmissions,
  deleteClaudeSingleDeviceAdmission,
  listClaudeSharedBuckets,
  deleteClaudeSharedBucket,
  listClaudeSingleDeviceSlots,
  getClaudePinnedBinding,
  deleteClaudePinnedBinding,
  refreshCredentials,
  getStats,
  clearError,
  getUsage,
  getTodayStats,
  getBatchTodayStats,
  clearRateLimit,
  recoverState,
  clearQuotaSnapshot,
  setQuotaWindowRestart,
  clearQuotaWindowRestart,
  resetAccountQuota,
  getTempUnschedulableStatus,
  resetTempUnschedulable,
  setSchedulable,
  getAvailableModels,
  generateAuthUrl,
  exchangeCode,
  refreshOpenAIToken,
  batchCreate,
  batchUpdateCredentials,
  bulkUpdate,
  previewFromCrs,
  syncFromCrs,
  exportData,
  importData,
  batchClearError,
  batchRefresh
}

export default accountsAPI
