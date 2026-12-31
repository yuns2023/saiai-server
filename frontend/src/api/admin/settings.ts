/**
 * Admin Settings API endpoints
 * Handles system settings management for administrators
 */

import { apiClient } from '../client'
import type { CustomMenuItem } from '@/types'

export interface APIEndpoint {
  id: string
  name: string
  url: string
  enabled: boolean
}

export interface DefaultSubscriptionSetting {
  group_id: number
  validity_days: number
}

/**
 * System settings interface
 */
export interface SystemSettings {
  // Registration settings
  registration_enabled: boolean
  email_verify_enabled: boolean
  registration_email_suffix_whitelist: string[]
  promo_code_enabled: boolean
  password_reset_enabled: boolean
  frontend_url: string
  invitation_code_enabled: boolean
  invitation_code_hint: string
  user_invite_enabled: boolean
  user_invite_max_unused: number
  user_invite_max_total: number
  user_invite_max_per_week: number
  // Invite rewards. invite_reward_since is read-only: stamped by the server the first time
  // the switch is turned on (null until then).
  invite_reward_enabled: boolean
  invite_reward_amount_usd: number
  invite_reward_threshold_usd: number
  invite_reward_inviter_monthly_cap: number
  invite_reward_since: string | null
  // User-bought balance redeem codes
  redeem_purchase_enabled: boolean
  redeem_purchase_min_amount: number
  redeem_purchase_max_amount: number
  redeem_purchase_window_max_amount: number
  redeem_purchase_window_max_count: number
  totp_enabled: boolean // TOTP 双因素认证
  totp_encryption_key_configured: boolean // TOTP 加密密钥是否已配置
  // Default settings
  default_balance: number
  default_concurrency: number
  default_subscriptions: DefaultSubscriptionSetting[]
  pricing_model_aliases: Record<string, string>
  // OEM settings
  site_name: string
  site_logo: string
  site_subtitle: string
  api_base_url: string
  api_endpoints: APIEndpoint[]
  contact_info: string
  doc_url: string
  home_content: string
  hide_ccs_import_button: boolean
  purchase_subscription_enabled: boolean
  purchase_subscription_url: string
  backend_mode_enabled: boolean
  custom_menu_items: CustomMenuItem[]
  // SMTP settings
  smtp_host: string
  smtp_port: number
  smtp_username: string
  smtp_password_configured: boolean
  smtp_from_email: string
  smtp_from_name: string
  smtp_use_tls: boolean
  // Cloudflare Turnstile settings
  turnstile_enabled: boolean
  turnstile_site_key: string
  turnstile_secret_key_configured: boolean

  // LinuxDo Connect OAuth settings
  linuxdo_connect_enabled: boolean
  linuxdo_connect_client_id: string
  linuxdo_connect_client_secret_configured: boolean
  linuxdo_connect_redirect_url: string

  // Google / GitHub sign-in (secrets are write-only; redirect URLs are derived from frontend_url)
  google_oauth_enabled?: boolean
  google_oauth_client_id?: string
  google_oauth_client_secret_configured?: boolean
  google_oauth_redirect_url?: string
  github_oauth_enabled?: boolean
  github_oauth_client_id?: string
  github_oauth_client_secret_configured?: boolean
  github_oauth_redirect_url?: string

  // Model fallback configuration
  enable_model_fallback: boolean
  fallback_model_anthropic: string
  fallback_model_openai: string

  // Ops Monitoring (vNext)
  ops_monitoring_enabled: boolean
  ops_realtime_monitoring_enabled: boolean
  ops_query_mode_default: 'auto' | 'raw' | 'preagg' | string
  ops_metrics_interval_seconds: number

  // Claude Code version check
  min_claude_code_version: string
  max_claude_code_version: string

  // Codex engine version gate (official Codex clients only)
  codex_version_gate_enabled: boolean
  codex_min_version: string
  codex_max_version: string
  // Global Codex version stamped into fixed single-UA presets
  codex_fixed_ua_version: string

  // 分组隔离
  allow_ungrouped_key_scheduling: boolean
  maintenance_mode_enabled: boolean
  maintenance_message: string
  // Client brand in client-facing error texts; empty = original SAIAI wording
  client_brand_name: string
  client_setup_command: string
  // AOG Key page: one-time AITP install codes instead of the full command (default off)
  aitp_install_code_enabled: boolean
  // Public status page GET /api/v1/status (default off = 404)
  status_page_enabled: boolean
  // Availability section of the status page GET /api/v1/status/availability (default off = 404)
  status_availability_enabled: boolean
  // Per-key resale price (default off; creating a resale key is refused while off)
  key_resale_enabled: boolean
  // Community link (Telegram group) shown on ccyou; https only, '' = hidden
  community_url: string
  // Visitor analytics on the new user UI (AOG); '' = off. GA4 measurement ID (G-…) and Cloudflare Web Analytics token (32 hex)
  analytics_ga_measurement_id: string
  analytics_cf_beacon_token: string
  // Hosted self-onboarding (users submit their own Claude setup-token account; admin approves)
  hosted_self_onboard_enabled: boolean
  /** Proxy used to exchange the code when the applicant gives none; 0 = none (then the applicant must give one). */
  hosted_self_onboard_exchange_proxy_id: number
  /** Rate multiplier of each owner's auto-created hosted group (service fee × standard price). */
  hosted_self_fee_rate: number
  hosted_self_onboard_default_concurrency: number
  hosted_self_onboard_default_priority: number
  hosted_self_onboard_default_device_limit: number
  hosted_self_onboard_default_admissions_per_cycle: number
  hosted_self_onboard_default_interval_hours: number
  /** Applications with the applicant's own proxy are approved right after submission (default off). */
  hosted_self_onboard_auto_approve_enabled: boolean
  // Sharing market. The PUT writes only the market keys present; an explicit 0 is kept.
  /** Master switch: off stops new listings and sales; earnings stay visible and convertible. */
  market_enabled: boolean
  /** Platform cut of what buyers pay, 0..1 with at most 4 decimals (0 = no cut). */
  market_platform_cut_rate: number
  /** Days an earning stays frozen (0..90). */
  market_earning_freeze_days: number
  /** Smallest conversion into balance, USD 0.01..10000 with at most 2 decimals. */
  market_min_convert_usd: number
  /** Hours between two 自用 / 共享 switches of an owner (0..168, 0 = no limit). */
  market_mode_switch_cooldown_hours: number
  /** Owners may list in free-price (ask) tiers and change their sell price (default off; unlisting always works). */
  market_free_pricing_enabled: boolean
  /** Minutes between two sell price changes of one listing (0..1440, default 60, 0 = no limit). */
  market_ask_change_min_interval_minutes: number
}

export interface UpdateSettingsRequest {
  registration_enabled?: boolean
  email_verify_enabled?: boolean
  registration_email_suffix_whitelist?: string[]
  promo_code_enabled?: boolean
  password_reset_enabled?: boolean
  frontend_url?: string
  invitation_code_enabled?: boolean
  invitation_code_hint?: string
  user_invite_enabled?: boolean
  user_invite_max_unused?: number
  user_invite_max_total?: number
  user_invite_max_per_week?: number
  invite_reward_enabled?: boolean
  invite_reward_amount_usd?: number
  invite_reward_threshold_usd?: number
  invite_reward_inviter_monthly_cap?: number
  redeem_purchase_enabled?: boolean
  redeem_purchase_min_amount?: number
  redeem_purchase_max_amount?: number
  redeem_purchase_window_max_amount?: number
  redeem_purchase_window_max_count?: number
  totp_enabled?: boolean // TOTP 双因素认证
  default_balance?: number
  default_concurrency?: number
  default_subscriptions?: DefaultSubscriptionSetting[]
  pricing_model_aliases?: Record<string, string>
  site_name?: string
  site_logo?: string
  site_subtitle?: string
  api_base_url?: string
  api_endpoints?: APIEndpoint[]
  contact_info?: string
  doc_url?: string
  home_content?: string
  hide_ccs_import_button?: boolean
  purchase_subscription_enabled?: boolean
  purchase_subscription_url?: string
  backend_mode_enabled?: boolean
  custom_menu_items?: CustomMenuItem[]
  smtp_host?: string
  smtp_port?: number
  smtp_username?: string
  smtp_password?: string
  smtp_from_email?: string
  smtp_from_name?: string
  smtp_use_tls?: boolean
  turnstile_enabled?: boolean
  turnstile_site_key?: string
  turnstile_secret_key?: string
  linuxdo_connect_enabled?: boolean
  linuxdo_connect_client_id?: string
  linuxdo_connect_client_secret?: string
  linuxdo_connect_redirect_url?: string
  google_oauth_enabled?: boolean
  google_oauth_client_id?: string
  google_oauth_client_secret?: string
  github_oauth_enabled?: boolean
  github_oauth_client_id?: string
  github_oauth_client_secret?: string
  enable_model_fallback?: boolean
  fallback_model_anthropic?: string
  fallback_model_openai?: string
  ops_monitoring_enabled?: boolean
  ops_realtime_monitoring_enabled?: boolean
  ops_query_mode_default?: 'auto' | 'raw' | 'preagg' | string
  ops_metrics_interval_seconds?: number
  min_claude_code_version?: string
  max_claude_code_version?: string
  codex_version_gate_enabled?: boolean
  codex_min_version?: string
  codex_max_version?: string
  codex_fixed_ua_version?: string
  allow_ungrouped_key_scheduling?: boolean
  maintenance_mode_enabled?: boolean
  maintenance_message?: string
  client_brand_name?: string
  client_setup_command?: string
  aitp_install_code_enabled?: boolean
  status_page_enabled?: boolean
  status_availability_enabled?: boolean
  key_resale_enabled?: boolean
  community_url?: string
  analytics_ga_measurement_id?: string
  analytics_cf_beacon_token?: string
  hosted_self_onboard_enabled?: boolean
  hosted_self_onboard_exchange_proxy_id?: number
  hosted_self_fee_rate?: number
  hosted_self_onboard_default_concurrency?: number
  hosted_self_onboard_default_priority?: number
  hosted_self_onboard_default_device_limit?: number
  hosted_self_onboard_default_admissions_per_cycle?: number
  hosted_self_onboard_default_interval_hours?: number
  /** Sent only when changed on this page: the server keeps the stored value when it is absent. */
  hosted_self_onboard_auto_approve_enabled?: boolean
  market_enabled?: boolean
  market_platform_cut_rate?: number
  market_earning_freeze_days?: number
  market_min_convert_usd?: number
  market_mode_switch_cooldown_hours?: number
  market_free_pricing_enabled?: boolean
  market_ask_change_min_interval_minutes?: number
}

/**
 * Get all system settings
 * @returns System settings
 */
export async function getSettings(): Promise<SystemSettings> {
  const { data } = await apiClient.get<SystemSettings>('/admin/settings')
  return data
}

/**
 * Update system settings
 * @param settings - Partial settings to update
 * @returns Updated settings
 */
export async function updateSettings(settings: UpdateSettingsRequest): Promise<SystemSettings> {
  const { data } = await apiClient.put<SystemSettings>('/admin/settings', settings)
  return data
}

/**
 * Test SMTP connection request
 */
export interface TestSmtpRequest {
  smtp_host: string
  smtp_port: number
  smtp_username: string
  smtp_password: string
  smtp_use_tls: boolean
}

/**
 * Test SMTP connection with provided config
 * @param config - SMTP configuration to test
 * @returns Test result message
 */
export async function testSmtpConnection(config: TestSmtpRequest): Promise<{ message: string }> {
  const { data } = await apiClient.post<{ message: string }>('/admin/settings/test-smtp', config)
  return data
}

/**
 * Send test email request
 */
export interface SendTestEmailRequest {
  email: string
  smtp_host: string
  smtp_port: number
  smtp_username: string
  smtp_password: string
  smtp_from_email: string
  smtp_from_name: string
  smtp_use_tls: boolean
}

/**
 * Send test email with provided SMTP config
 * @param request - Email address and SMTP config
 * @returns Test result message
 */
export async function sendTestEmail(request: SendTestEmailRequest): Promise<{ message: string }> {
  const { data } = await apiClient.post<{ message: string }>(
    '/admin/settings/send-test-email',
    request
  )
  return data
}

/**
 * Admin API Key status response
 */
export interface AdminApiKeyStatus {
  exists: boolean
  masked_key: string
}

/**
 * Get admin API key status
 * @returns Status indicating if key exists and masked version
 */
export async function getAdminApiKey(): Promise<AdminApiKeyStatus> {
  const { data } = await apiClient.get<AdminApiKeyStatus>('/admin/settings/admin-api-key')
  return data
}

/**
 * Create the first admin API key. The server refuses (409 ADMIN_API_KEY_EXISTS) when a key is already
 * stored, so this never replaces a working key; replacing one is regenerateAdminApiKey (after a confirm).
 * @returns The new full API key (only shown once)
 */
export async function createAdminApiKey(): Promise<{ key: string }> {
  const { data } = await apiClient.post<{ key: string }>('/admin/settings/admin-api-key')
  return data
}

/**
 * Regenerate admin API key
 * @returns The new full API key (only shown once)
 */
export async function regenerateAdminApiKey(): Promise<{ key: string }> {
  const { data } = await apiClient.post<{ key: string }>('/admin/settings/admin-api-key/regenerate')
  return data
}

/**
 * Delete admin API key
 * @returns Success message
 */
export async function deleteAdminApiKey(): Promise<{ message: string }> {
  const { data } = await apiClient.delete<{ message: string }>('/admin/settings/admin-api-key')
  return data
}

// ==================== Overload Cooldown Settings ====================

/**
 * Overload cooldown settings interface (529 handling)
 */
export interface OverloadCooldownSettings {
  enabled: boolean
  cooldown_minutes: number
}

export async function getOverloadCooldownSettings(): Promise<OverloadCooldownSettings> {
  const { data } = await apiClient.get<OverloadCooldownSettings>('/admin/settings/overload-cooldown')
  return data
}

export async function updateOverloadCooldownSettings(
  settings: OverloadCooldownSettings
): Promise<OverloadCooldownSettings> {
  const { data } = await apiClient.put<OverloadCooldownSettings>(
    '/admin/settings/overload-cooldown',
    settings
  )
  return data
}

export interface ChatGPTBillingSettings {
  success_turn_price_usd: number
  tier_prices_usd?: Record<ChatGPTBillingTier, number>
  image_prices_usd?: Record<ChatGPTImagePriceTier, number> | null
}

export type ChatGPTImagePriceTier = '1K' | '2K' | '4K' | 'unknown'

export type ChatGPTBillingTier = 'instant' | 'medium' | 'high' | 'extreme' | 'pro'

export async function getChatGPTBillingSettings(): Promise<ChatGPTBillingSettings> {
  const { data } = await apiClient.get<ChatGPTBillingSettings>('/admin/settings/chatgpt-billing')
  return data
}

export async function updateChatGPTBillingSettings(
  settings: ChatGPTBillingSettings
): Promise<ChatGPTBillingSettings> {
  const { data } = await apiClient.put<ChatGPTBillingSettings>('/admin/settings/chatgpt-billing', settings)
  return data
}

/**
 * Notice published on the public status page (own route: an ordinary
 * settings save never writes it). Bounds are UTC ISO strings; null = open.
 */
export interface StatusNotice {
  text: string
  starts_at: string | null
  ends_at: string | null
}

export const STATUS_NOTICE_MAX_CHARS = 500

export async function getStatusNotice(): Promise<StatusNotice | null> {
  const { data } = await apiClient.get<StatusNotice | null>('/admin/settings/status-notice')
  return data ?? null
}

export async function updateStatusNotice(notice: StatusNotice): Promise<StatusNotice> {
  const { data } = await apiClient.put<StatusNotice>('/admin/settings/status-notice', notice)
  return data
}

export async function clearStatusNotice(): Promise<void> {
  await apiClient.delete('/admin/settings/status-notice')
}

export const settingsAPI = {
  getSettings,
  updateSettings,
  testSmtpConnection,
  sendTestEmail,
  getAdminApiKey,
  createAdminApiKey,
  regenerateAdminApiKey,
  deleteAdminApiKey,
  getOverloadCooldownSettings,
  updateOverloadCooldownSettings,
  getChatGPTBillingSettings,
  updateChatGPTBillingSettings,
  getStatusNotice,
  updateStatusNotice,
  clearStatusNotice,
  getAntigravitySwitches,
  getAntigravitySwitchesRaw,
  updateAntigravitySwitches,
  getGrokSwitches,
  getGrokSwitchesRaw,
  updateGrokSwitches
}

export default settingsAPI

export interface JevSettings {
  runtime_metrics?: {
    since: string
    results: Record<string, number>
    completed_checks: number
    cache_hits: number
    detector_calls: number
    duration_ms: number
    queue_wait_ms: number
  }
  endpoint: string
  key_configured: boolean
  source: 'admin' | 'environment'
  engine: string
  can_save: boolean
}
export async function getJevSettings(): Promise<JevSettings> {
  const { data } = await apiClient.get<JevSettings>('/admin/settings/jev')
  return data
}
export async function updateJevSettings(settings: { endpoint: string; api_key: string; clear_key: boolean }): Promise<JevSettings> {
  const { data } = await apiClient.put<JevSettings>('/admin/settings/jev', settings)
  return data
}

export const ANTIGRAVITY_SWITCH_KEYS = [
  'platform_enabled',
  'user_visible_enabled',
  'scheduling_enabled',
  'gateway_enabled'
] as const

export type AntigravitySwitchKey = (typeof ANTIGRAVITY_SWITCH_KEYS)[number]

/** Antigravity re-introduction switches (all default off; absent = off). */
export interface AntigravitySwitchState {
  platform_enabled: boolean
  user_visible_enabled: boolean
  scheduling_enabled: boolean
  gateway_enabled: boolean
}

export interface AntigravitySwitches {
  stored: AntigravitySwitchState
  effective: AntigravitySwitchState
}

const ALL_OFF_SWITCH_STATE: AntigravitySwitchState = {
  platform_enabled: false,
  user_visible_enabled: false,
  scheduling_enabled: false,
  gateway_enabled: false
}

function isPlainObject(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value)
}

export function parseAntigravitySwitchesStrict(
  raw: unknown
): { value: AntigravitySwitches | null; missingKeys: string[] } {
  const missingKeys: string[] = []
  if (!isPlainObject(raw)) {
    return { value: null, missingKeys: ['stored', 'effective'] }
  }
  const storedRaw = raw.stored
  const effectiveRaw = raw.effective
  if (!isPlainObject(storedRaw)) {
    missingKeys.push('stored')
  }
  if (!isPlainObject(effectiveRaw)) {
    missingKeys.push('effective')
  }
  if (missingKeys.length > 0) {
    return { value: null, missingKeys }
  }

  const stored = {} as AntigravitySwitchState
  const effective = {} as AntigravitySwitchState
  const s = storedRaw as Record<string, unknown>
  const e = effectiveRaw as Record<string, unknown>

  for (const key of ANTIGRAVITY_SWITCH_KEYS) {
    if (typeof s[key] === 'boolean') {
      stored[key] = s[key]
    } else {
      missingKeys.push(`stored.${key}`)
    }
    if (typeof e[key] === 'boolean') {
      effective[key] = e[key]
    } else {
      missingKeys.push(`effective.${key}`)
    }
  }

  if (missingKeys.length > 0) {
    return { value: null, missingKeys }
  }
  return { value: { stored, effective }, missingKeys: [] }
}

/** Reads the raw antigravity switches payload for strict validation by callers. */
export async function getAntigravitySwitchesRaw(): Promise<unknown> {
  const { data } = await apiClient.get<unknown>('/admin/settings/antigravity')
  return data
}

/** Updates only the supplied Antigravity switch keys (returns raw payload). */
export async function updateAntigravitySwitches(
  payload: Partial<AntigravitySwitchState>
): Promise<unknown> {
  const { data } = await apiClient.put<unknown>('/admin/settings/antigravity', payload)
  return data
}

/** Reads the switches strictly; any missing or non-boolean field returns all-off (fail-closed). */
export async function getAntigravitySwitches(): Promise<AntigravitySwitches> {
  const data = await getAntigravitySwitchesRaw()
  const parsed = parseAntigravitySwitchesStrict(data)
  if (!parsed.value) {
    return {
      stored: { ...ALL_OFF_SWITCH_STATE },
      effective: { ...ALL_OFF_SWITCH_STATE }
    }
  }
  return parsed.value
}

export const GROK_SWITCH_KEYS = ANTIGRAVITY_SWITCH_KEYS
export type GrokSwitchKey = AntigravitySwitchKey
export type GrokSwitchState = AntigravitySwitchState
export type GrokSwitches = AntigravitySwitches

export const parseGrokSwitchesStrict = parseAntigravitySwitchesStrict

/** Reads the raw Grok switches payload for strict validation by callers. */
export async function getGrokSwitchesRaw(): Promise<unknown> {
  const { data } = await apiClient.get<unknown>('/admin/settings/grok-switches')
  return data
}

/** Updates only the supplied Grok switch keys (returns raw payload). */
export async function updateGrokSwitches(
  payload: Partial<GrokSwitchState>
): Promise<unknown> {
  const { data } = await apiClient.put<unknown>('/admin/settings/grok-switches', payload)
  return data
}

/** Reads the Grok switches strictly; any missing or non-boolean field returns all-off (fail-closed). */
export async function getGrokSwitches(): Promise<GrokSwitches> {
  const data = await getGrokSwitchesRaw()
  const parsed = parseGrokSwitchesStrict(data)
  if (!parsed.value) {
    return {
      stored: { ...ALL_OFF_SWITCH_STATE },
      effective: { ...ALL_OFF_SWITCH_STATE }
    }
  }
  return parsed.value
}

export interface JevCategory {
 description_zh: string
 description_en: string
 id: string
 label_zh: string
 label_en: string
 legacy: boolean
 enforcement_allowed: boolean
}
export async function getJevCategories(): Promise<{ legacy_version: 'jev-v2'; expanded_version: 'jev-expanded-v1'; categories: JevCategory[] }> {
 const { data } = await apiClient.get('/admin/settings/jev/categories')
 return data
}
