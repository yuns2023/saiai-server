/**
 * Admin Usage API endpoints
 * Handles admin-level usage logs and statistics retrieval
 */

import { apiClient } from '../client'
import type { PlatformValue, AdminUsageLog, UsageQueryParams, PaginatedResponse, UsageRequestType } from '@/types'
import type { EndpointStat } from '@/types'

// ==================== Types ====================

export interface AdminUsageStatsResponse {
  total_requests: number
  total_input_tokens: number
  total_output_tokens: number
  total_cache_creation_tokens: number
  total_cache_read_tokens: number
  total_cache_tokens: number
  total_tokens: number
  total_cost: number
  total_balance_cost?: number
  total_subscription_cost?: number
  total_unclassified_cost?: number
  total_actual_cost: number
  total_account_cost?: number
  total_metered_cost?: number | null
  // 订阅折算（元，按分组当前统计倍率）与未配置倍率的订阅消耗（$）
  total_subscription_revenue?: number | null
  subscription_revenue_unpriced_cost?: number | null
  average_duration_ms: number
  endpoints?: EndpointStat[]
  upstream_endpoints?: EndpointStat[]
  endpoint_paths?: EndpointStat[]
}

export interface SimpleUser {
  id: number
  email: string
}

export interface SimpleApiKey {
  id: number
  name: string
  user_id: number
}

export interface UsageCleanupFilters {
  start_time: string
  end_time: string
  user_id?: number
  api_key_id?: number
  account_id?: number
  group_id?: number
  model?: string | null
  request_type?: UsageRequestType | null
  stream?: boolean | null
  billing_type?: number | null
}

export interface UsageCleanupTask {
  id: number
  status: string
  filters: UsageCleanupFilters
  created_by: number
  deleted_rows: number
  error_message?: string | null
  canceled_by?: number | null
  canceled_at?: string | null
  started_at?: string | null
  finished_at?: string | null
  created_at: string
  updated_at: string
}

export interface CreateUsageCleanupTaskRequest {
  start_date: string
  end_date: string
  user_id?: number
  api_key_id?: number
  account_id?: number
  group_id?: number
  model?: string | null
  request_type?: UsageRequestType | null
  stream?: boolean | null
  billing_type?: number | null
  timezone?: string
}

export interface AdminUsageQueryParams extends UsageQueryParams {
  moderation_flagged?: boolean
  /** Only rows with a Claude entrypoint warning (client_entrypoint IS NOT NULL). */
  entrypoint_flagged?: boolean
  /** Exact upstream stop_reason filter (e.g. "refusal"). */
  stop_reason?: string
  user_id?: number
  /** Platform of the serving account (accounts.platform); null/undefined = all. */
  platform?: PlatformValue | null
  exact_total?: boolean
  account_switch?: boolean
}

// ==================== API Functions ====================

/**
 * List all usage logs with optional filters (admin only)
 * @param params - Query parameters for filtering and pagination
 * @returns Paginated list of usage logs
 */
export async function list(
  params: AdminUsageQueryParams,
  options?: { signal?: AbortSignal }
): Promise<PaginatedResponse<AdminUsageLog>> {
  const { data } = await apiClient.get<PaginatedResponse<AdminUsageLog>>('/admin/usage', {
    params,
    signal: options?.signal
  })
  return data
}

/**
 * Get usage statistics with optional filters (admin only)
 * @param params - Query parameters for filtering
 * @returns Usage statistics
 */
export async function getStats(params: {
  user_id?: number
  api_key_id?: number
  account_id?: number
  group_id?: number
  /** Platform of the serving account (accounts.platform); null/undefined = all. */
  platform?: PlatformValue | null
  model?: string
  session_id?: string
  request_type?: UsageRequestType
  stream?: boolean
  billing_type?: number | null
  account_switch?: boolean
  moderation_flagged?: boolean
  entrypoint_flagged?: boolean
  period?: string
  start_date?: string
  end_date?: string
  start_time?: string
  end_time?: string
  timezone?: string
}): Promise<AdminUsageStatsResponse> {
  const { data } = await apiClient.get<AdminUsageStatsResponse>('/admin/usage/stats', {
    params
  })
  return data
}

/**
 * Search users by email keyword (admin only)
 * @param keyword - Email keyword to search
 * @returns List of matching users (max 30)
 */
export async function searchUsers(keyword: string): Promise<SimpleUser[]> {
  const { data } = await apiClient.get<SimpleUser[]>('/admin/usage/search-users', {
    params: { q: keyword }
  })
  return data
}

/**
 * Search API keys by user ID and/or keyword (admin only)
 * @param userId - Optional user ID to filter by
 * @param keyword - Optional keyword to search in key name
 * @returns List of matching API keys (max 30)
 */
export async function searchApiKeys(userId?: number, keyword?: string): Promise<SimpleApiKey[]> {
  const params: Record<string, unknown> = {}
  if (userId !== undefined) {
    params.user_id = userId
  }
  if (keyword) {
    params.q = keyword
  }
  const { data } = await apiClient.get<SimpleApiKey[]>('/admin/usage/search-api-keys', {
    params
  })
  return data
}

/**
 * List usage cleanup tasks (admin only)
 * @param params - Query parameters for pagination
 * @returns Paginated list of cleanup tasks
 */
export async function listCleanupTasks(
  params: { page?: number; page_size?: number },
  options?: { signal?: AbortSignal }
): Promise<PaginatedResponse<UsageCleanupTask>> {
  const { data } = await apiClient.get<PaginatedResponse<UsageCleanupTask>>('/admin/usage/cleanup-tasks', {
    params,
    signal: options?.signal
  })
  return data
}

/**
 * Create a usage cleanup task (admin only)
 * @param payload - Cleanup task parameters
 * @returns Created cleanup task
 */
export async function createCleanupTask(payload: CreateUsageCleanupTaskRequest): Promise<UsageCleanupTask> {
  const { data } = await apiClient.post<UsageCleanupTask>('/admin/usage/cleanup-tasks', payload)
  return data
}

/**
 * Cancel a usage cleanup task (admin only)
 * @param taskId - Task ID to cancel
 */
export async function cancelCleanupTask(taskId: number): Promise<{ id: number; status: string }> {
  const { data } = await apiClient.post<{ id: number; status: string }>(
    `/admin/usage/cleanup-tasks/${taskId}/cancel`
  )
  return data
}

export interface ModerationEvidenceCheck {
  check_index: number
  kinds: Array<'joint' | 'text' | 'instructions'>
  sources: Array<{ kind: 'joint' | 'text' | 'instructions'; bundle?: number; start: number; end: number }>
  char_count: number
  text: string
  scores: Record<string, number>
  categories: string[]
}

export interface ModerationEvidence {
  event_id: number
  checks: ModerationEvidenceCheck[]
  truncated: boolean
  omitted_categories?: string[]
  expires_at: string
  hold_until: string | null
}

/** Each call is recorded server-side; only personal admin logins may read evidence. */
export async function getModerationEvidence(eventId: number): Promise<ModerationEvidence> {
  const { data } = await apiClient.get<ModerationEvidence>(`/admin/usage/input-moderation-events/${eventId}/evidence`)
  return data
}

export async function holdModerationEvidence(eventId: number, days: number, reason: string): Promise<{ event_id: number; hold_until: string }> {
  const { data } = await apiClient.post<{ event_id: number; hold_until: string }>(
    `/admin/usage/input-moderation-events/${eventId}/evidence/hold`, { days, reason })
  return data
}

export async function releaseModerationEvidence(eventId: number, reason = ''): Promise<{ event_id: number }> {
  const { data } = await apiClient.post<{ event_id: number }>(
    `/admin/usage/input-moderation-events/${eventId}/evidence/release`, { reason })
  return data
}

export interface RefusalAuditDetail {
  usage_log_id: number
  user_id: number
  api_key_id: number
  account_id: number
  request_id: string
  session_id: string
  model: string
  stop_reason: string
  refusal_category: string
  request_excerpt: string
  request_input_bytes: number
  request_truncated: boolean
  response_text: string
  response_bytes: number
  response_truncated: boolean
  stop_details?: Record<string, unknown> | null
  created_at: string
  expires_at: string
}

/** Personal admin JWT login required; shared admin API keys are rejected. */
export async function getRefusalAudit(usageLogId: number): Promise<RefusalAuditDetail> {
  const { data } = await apiClient.get<RefusalAuditDetail>(`/admin/usage/${usageLogId}/refusal-audit`)
  return data
}

export const adminUsageAPI = {
  list,
  getStats,
  searchUsers,
  searchApiKeys,
  listCleanupTasks,
  createCleanupTask,
  cancelCleanupTask,
  getModerationEvidence,
  holdModerationEvidence,
  releaseModerationEvidence,
  getRefusalAudit
}

export default adminUsageAPI
