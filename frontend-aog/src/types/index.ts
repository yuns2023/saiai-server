/**
 * Core Type Definitions for SAiAi Frontend
 */

// ==================== Common Types ====================

export interface SelectOption {
  value: string | number | boolean | null
  label: string
  [key: string]: any // Support extra properties for custom templates
}

export type ClaudeEnvironmentMode = 'off' | 'rewrite' | 'remove'
// SAIAI client proof v1 (docs/CLIENT_PROOF_V1.md). 'enforce' is reserved and not selectable.
export type ClientAttestationPolicy = 'off' | 'observe' | 'enforce'
export type ClaudeEntrypointPolicy = 'off' | 'observe' | 'enforce'

/** One row of GET /admin/groups/:id/claude-entrypoint-observations. */
export interface ClaudeEntrypointObservation {
  ua_entrypoint: string
  body_entrypoint: string
  body_status: 'valid' | 'missing' | 'malformed' | 'ambiguous'
  cli_version: string
  result: 'allowed' | 'violation_observed' | 'rejected'
  reason: string
  requests: number
  first_seen_at: string
  last_seen_at: string
  sample_user_agent: string
}

/** usage_logs.client_entrypoint (admin-only). */
export interface ClientEntrypointFlag {
  ua: string
  body: string
  body_status: string
  reason: string
  group_id: number
  policy: string
}

/** GET /admin/groups/:id/claude-entrypoint-observations response. */
export interface ClaudeEntrypointObservationList {
  days: number
  items: ClaudeEntrypointObservation[]
  truncated: boolean
  collector: { dropped_last_flush: number; last_error_at: string | null }
}

export type ClientAttestationStatus = 'valid' | 'missing' | 'invalid' | 'stale' | 'replay' | 'unknown_device' | 'revoked' | 'unverified'

export interface BasePaginationResponse<T> {
  items: T[]
  total: number
  page: number
  page_size: number
  pages: number
}

export interface FetchOptions {
  signal?: AbortSignal
}

// ==================== User & Auth Types ====================

export interface User {
  claude_device_base_limit?: number
  id: number
  username: string
  email: string
  role: 'admin' | 'user' // User role for authorization
  balance: number // User balance for API usage
  concurrency: number // Allowed concurrent requests
  status: 'active' | 'disabled' // Account status
  allowed_groups: number[] | null // Allowed group IDs (null = all non-exclusive groups)
  subscriptions?: UserSubscription[] // User's active subscriptions
  created_at: string
  updated_at: string
  effective_level?: AccessLevel | null
}

export interface AccessLevel {
  id: number
  name: string
  rank: number
  balance_threshold: number
  payg_discount_multiplier: number
  created_at: string
  updated_at: string
}

export interface AdminUser extends User {
  input_risk_alerts?: { count: number; start_time: string; end_time: string } | null
  is_trusted: boolean
  // 管理员备注（普通用户接口不返回）
  notes: string
  // 用户全局按量折扣倍率（仅管理员接口返回）
  payg_discount_multiplier: number
  effective_payg_discount_multiplier: number
  payg_discount_override_enabled: boolean
  auto_level?: AccessLevel | null
  manual_level?: AccessLevel | null
  // 用户专属分组倍率配置 (group_id -> rate_multiplier)
  group_rates?: Record<number, number>
  // 当前并发数（仅管理员列表接口返回）
  current_concurrency?: number
  // Claude Code 当前有效设备数与有效上限（跨启用设备限制的分组汇总）
  claude_device_count?: number
  claude_device_limit?: number | null
  // SAIAI 客户端设备：30 天内有 Codex 流量的未吊销设备数；null 表示暂不可用
  codex_device_count?: number | null
  // 7 天内计费请求的客户端校验状态计数（仅 observe 分组采集）；null 表示暂不可用
  client_attestation_7d?: Partial<Record<ClientAttestationStatus, number>> | null
  // Sora 存储配额（字节）
  sora_storage_quota_bytes: number
  sora_storage_used_bytes: number
}

export interface LoginRequest {
  email: string
  password: string
  turnstile_token?: string
}

export interface RegisterRequest {
  email: string
  password: string
  verify_code?: string
  turnstile_token?: string
  promo_code?: string
  invitation_code?: string
}

export interface SendVerifyCodeRequest {
  email: string
  turnstile_token?: string
}

export interface SendVerifyCodeResponse {
  message: string
  countdown: number
}

export interface CustomMenuItem {
  id: string
  label: string
  icon_svg: string
  url: string
  visibility: 'user' | 'admin'
  sort_order: number
}

export interface PublicSettings {
  registration_enabled: boolean
  email_verify_enabled: boolean
  registration_email_suffix_whitelist: string[]
  promo_code_enabled: boolean
  password_reset_enabled: boolean
  invitation_code_enabled: boolean
  /** Admin-set "how to get an invitation code" text; plain text, URLs become links. */
  invitation_code_hint?: string
  /** Users may generate their own invitation codes (Settings → Registration). */
  user_invite_enabled?: boolean
  /** Invite rewards are on: GET /invites carries the invitee's own reward state even when inviting is off. */
  invite_reward_enabled?: boolean
  turnstile_enabled: boolean
  turnstile_site_key: string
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
  custom_menu_items: CustomMenuItem[]
  linuxdo_oauth_enabled: boolean
  /** Absent on servers that predate Google / GitHub sign-in. */
  google_oauth_enabled?: boolean
  github_oauth_enabled?: boolean
  backend_mode_enabled: boolean
  maintenance_mode_enabled: boolean
  maintenance_message: string
  /** The Key page offers one-time AITP install codes (absent on older servers = off). */
  aitp_install_code_enabled?: boolean
  /** Public /status page is linked (absent on older servers = off). */
  status_page_enabled?: boolean
  status_availability_enabled?: boolean
  /** Community link (Telegram group); '' or absent (older servers) = shown nowhere. */
  community_url?: string
  /** New keys may be created for resale (absent on older servers = off). Existing resale keys keep working when off. */
  key_resale_enabled?: boolean
  /** Google Analytics 4 measurement ID (G-…); '' or absent = off. Checked again before use (lib/analytics). */
  analytics_ga_measurement_id?: string
  /** Cloudflare Web Analytics beacon token (32 hex); '' or absent = off. Checked again before use. */
  analytics_cf_beacon_token?: string
  version: string
}

/** POST /keys/:id/install-code. The code is a one-time secret for the key: never log it. */
export interface InstallCodeResponse {
  code: string
  /** RFC 3339. */
  expires_at: string
}

export interface APIEndpoint {
  id: string
  name: string
  url: string
  enabled: boolean
}

export interface AuthResponse {
  access_token: string
  refresh_token?: string  // New: Refresh Token for token renewal
  expires_in?: number     // New: Access Token expiry time in seconds
  token_type: string
  user: User & { run_mode?: 'standard' | 'simple' }
}

export interface CurrentUserResponse extends User {
  run_mode?: 'standard' | 'simple'
}

// ==================== Subscription Types ====================

export interface Subscription {
  id: number
  user_id: number
  name: string
  url: string
  type: 'clash' | 'v2ray' | 'surge' | 'quantumult' | 'shadowrocket'
  update_interval: number // in hours
  last_updated: string | null
  node_count: number
  is_active: boolean
  created_at: string
  updated_at: string
}

export interface CreateSubscriptionRequest {
  name: string
  url: string
  type: Subscription['type']
  update_interval?: number
}

export interface UpdateSubscriptionRequest {
  name?: string
  url?: string
  type?: Subscription['type']
  update_interval?: number
  is_active?: boolean
}

// ==================== Announcement Types ====================

export type AnnouncementStatus = 'draft' | 'active' | 'archived'
export type AnnouncementNotifyMode = 'silent' | 'popup'

export type AnnouncementConditionType = 'subscription' | 'balance'

export type AnnouncementOperator = 'in' | 'gt' | 'gte' | 'lt' | 'lte' | 'eq'

export interface AnnouncementCondition {
  type: AnnouncementConditionType
  operator: AnnouncementOperator
  group_ids?: number[]
  value?: number
}

export interface AnnouncementConditionGroup {
  all_of?: AnnouncementCondition[]
}

export interface AnnouncementTargeting {
  any_of?: AnnouncementConditionGroup[]
}

export interface Announcement {
  id: number
  title: string
  content: string
  status: AnnouncementStatus
  notify_mode: AnnouncementNotifyMode
  targeting: AnnouncementTargeting
  starts_at?: string
  ends_at?: string
  created_by?: number
  updated_by?: number
  created_at: string
  updated_at: string
}

export interface UserAnnouncement {
  id: number
  title: string
  content: string
  notify_mode: AnnouncementNotifyMode
  starts_at?: string
  ends_at?: string
  read_at?: string
  created_at: string
  updated_at: string
}

export interface CreateAnnouncementRequest {
  title: string
  content: string
  status?: AnnouncementStatus
  notify_mode?: AnnouncementNotifyMode
  targeting: AnnouncementTargeting
  starts_at?: number
  ends_at?: number
}

export interface UpdateAnnouncementRequest {
  title?: string
  content?: string
  status?: AnnouncementStatus
  notify_mode?: AnnouncementNotifyMode
  targeting?: AnnouncementTargeting
  starts_at?: number
  ends_at?: number
}

export interface AnnouncementUserReadStatus {
  user_id: number
  email: string
  username: string
  balance: number
  eligible: boolean
  read_at?: string
}

// ==================== Proxy Node Types ====================

export interface ProxyNode {
  id: number
  subscription_id: number
  name: string
  type: 'ss' | 'ssr' | 'vmess' | 'vless' | 'trojan' | 'hysteria' | 'hysteria2'
  server: string
  port: number
  config: Record<string, unknown> // JSON configuration specific to proxy type
  latency: number | null // in milliseconds
  last_checked: string | null
  is_available: boolean
  created_at: string
  updated_at: string
}

// ==================== Conversion Types ====================

export interface ConversionRequest {
  subscription_ids: number[]
  target_type: 'clash' | 'v2ray' | 'surge' | 'quantumult' | 'shadowrocket'
  filter?: {
    name_pattern?: string
    types?: ProxyNode['type'][]
    min_latency?: number
    max_latency?: number
    available_only?: boolean
  }
  sort?: {
    by: 'name' | 'latency' | 'type'
    order: 'asc' | 'desc'
  }
}

export interface ConversionResult {
  url: string // URL to download the converted subscription
  expires_at: string
  node_count: number
}

// ==================== Statistics Types ====================

export interface SubscriptionStats {
  subscription_id: number
  total_nodes: number
  available_nodes: number
  avg_latency: number | null
  by_type: Record<ProxyNode['type'], number>
  last_update: string
}

export interface UserStats {
  total_subscriptions: number
  total_nodes: number
  active_subscriptions: number
  total_conversions: number
  last_conversion: string | null
}

// ==================== API Response Types ====================

export interface ApiResponse<T = unknown> {
  code: number
  message: string
  data: T
}

export interface ApiError {
  detail: string
  code?: string
  field?: string
}

export interface PaginatedResponse<T> {
  items: T[]
  total: number
  page: number
  page_size: number
  pages: number
}

// ==================== UI State Types ====================

export type ToastType = 'success' | 'error' | 'info' | 'warning'

export interface Toast {
  id: string
  type: ToastType
  message: string
  title?: string
  duration?: number // in milliseconds, undefined means no auto-dismiss
  startTime?: number // timestamp when toast was created, for progress bar
}

export interface AppState {
  sidebarCollapsed: boolean
  loading: boolean
  toasts: Toast[]
}

// ==================== Validation Types ====================

export interface ValidationError {
  field: string
  message: string
}

// ==================== Table/List Types ====================

export interface SortConfig {
  key: string
  order: 'asc' | 'desc'
}

export interface FilterConfig {
  [key: string]: string | number | boolean | null | undefined
}

export interface PaginationConfig {
  page: number
  page_size: number
}

// ==================== API Key & Group Types ====================

export type GroupPlatform = 'anthropic' | 'openai' | 'gemini' | 'antigravity' | 'sora'

export type SubscriptionType = 'standard' | 'subscription'

export interface Group {
  id: number
  name: string
  description: string | null
  platform: GroupPlatform
  rate_multiplier: number
  is_exclusive: boolean
  hosted_usage_enabled?: boolean
  /** fixed (default; absent on older servers) or ask: a free-price tier, keys bound to it need a 最高价 (market_max_rate). */
  market_pricing?: 'fixed' | 'ask' | string | null
  /** Ask tiers: the sellers' price range and grid (decimal strings, multiples of the standard price); null otherwise. */
  market_ask_min?: string | null
  market_ask_max?: string | null
  market_ask_step?: string | null
  /**
   * Per-model billing multiples applied after the plan price, e.g. {"claude-fable-*": 2.5}.
   * {} = none; absent (older servers) = unknown, so nothing is said.
   */
  model_rate_multipliers?: Record<string, number>
  show_account_quota?: boolean
  status: 'active' | 'inactive'
  required_level_id: number | null
  required_level?: AccessLevel | null
  subscription_type: SubscriptionType
  five_hour_limit_usd: number | null
  daily_limit_usd: number | null
  weekly_limit_usd: number | null
  monthly_limit_usd: number | null
  // 统计用订阅折算倍率（元 / $1 订阅额度，仅管理员接口返回）；null = 未配置
  subscription_revenue_rate?: number | null
  // 图片生成计费配置（仅 antigravity 平台使用）
  image_price_1k: number | null
  image_price_2k: number | null
  image_price_4k: number | null
  // Sora 按次计费配置
  sora_image_price_360: number | null
  sora_image_price_540: number | null
  sora_video_price_per_request: number | null
  sora_video_price_per_request_hd: number | null
  // Sora 存储配额（字节）
  sora_storage_quota_bytes: number
  // Claude Code 客户端限制
  claude_code_only: boolean
  allow_claude_context_1m_beta: boolean
  claude_oauth_request_gate_disabled: boolean
  claude_environment_mode: ClaudeEnvironmentMode
  // Deprecated compatibility field for older servers and clients.
  claude_environment_rewrite: boolean
  fallback_group_id: number | null
  fallback_group_id_on_invalid_request: number | null
	created_at: string
  updated_at: string
}

export interface AdminGroup extends Group {
	input_moderation_enabled: boolean
	input_moderation_auto_disable_user: boolean
	input_moderation_categories: string[]
	input_moderation_action_mode: 'warn_then_cooldown' | 'warn_then_disable' | 'cooldown_then_disable' | 'immediate_disable'
	input_moderation_cooldown_minutes: number
	input_moderation_disable_after_hits: number
	input_moderation_strike_window_hours: number
	input_moderation_dedupe_minutes: number
 input_moderation_policy?: InputModerationPolicy | null
	input_moderation_min_confidence: number
	codex_client_policy: 'off' | 'official_clients' | 'cli_only' | 'local_proxy_only'
	codex_cn_timezone_guard?: boolean
	codex_timezone_action?: 'reject' | 'rewrite'
	client_attestation_policy?: ClientAttestationPolicy
	claude_device_limit_mode: 'off' | 'audit' | 'enforce'
	claude_device_base_limit: number
	claude_entrypoint_policy?: ClaudeEntrypointPolicy
	claude_entrypoint_allowlist?: string[]

  // 模型路由配置（仅管理员可见，内部信息）
  model_routing: Record<string, number[]> | null
  model_routing_enabled: boolean

  // 分组模型拒绝列表（仅管理员可见，支持 * 通配符）
  blocked_model_patterns: string[]
  model_rate_multipliers: Record<string, number>

  // MCP XML 协议注入（仅 antigravity 平台使用）
  mcp_xml_inject: boolean
  // Claude usage 模拟开关（仅 anthropic 平台使用）
  simulate_claude_max_enabled: boolean

  // 支持的模型系列（仅 antigravity 平台使用）
  supported_model_scopes?: string[]

  // 分组下账号数量（仅管理员可见）
  account_count?: number
  active_account_count?: number
  rate_limited_account_count?: number

  // 分组排序
  sort_order: number
}

export interface KeySmartSwitchPolicy {
  payg_budget_usd?: number | null
  enabled: boolean
  group_ids: number[]
  payg_confirmed: boolean
  version: number
}

export interface ApiKey {
  smart_switch_payg_used?: number
  smart_switch?: KeySmartSwitchPolicy
  id: number
  user_id: number
  key: string
  name: string
  group_id: number | null
  status: 'active' | 'inactive' | 'quota_exhausted' | 'expired'
  ip_whitelist: string[]
  ip_blacklist: string[]
  last_used_at: string | null
  quota: number // Quota limit in USD (0 = unlimited)
  quota_used: number // Used quota amount in USD
  expires_at: string | null // Expiration time (null = never expires)
  /** expires_at has passed by the server's clock; status keeps its stored value. Absent on older servers. */
  expired?: boolean
  max_concurrency: number // Max concurrent requests of this key (account concurrency still applies)
  /** 最高价 for an ask tier (decimal string, a multiple of the standard price); null = none. Stored but unused on other groups. */
  market_max_rate?: string | null
  /**
   * Resale multiple (4-decimal string, e.g. "0.3000"): the key is "for resale" and whoever holds it sees amounts
   * at standard price × model multiple × this. null = a normal key; absent = an older server (normal).
   * Fixed at creation; it can be changed later but never cleared.
   */
  resale_rate?: string | null
  created_at: string
  updated_at: string
  group?: Group
  rate_limit_5h: number
  rate_limit_1d: number
  rate_limit_7d: number
  usage_5h: number
  usage_1d: number
  usage_7d: number
  window_5h_start: string | null
  window_1d_start: string | null
  window_7d_start: string | null
  reset_5h_at: string | null
  reset_1d_at: string | null
  reset_7d_at: string | null
}

export interface CreateApiKeyRequest {
  smart_switch?: KeySmartSwitchPolicy
  name: string
  group_id?: number | null
  custom_key?: string // Optional custom API Key
  ip_whitelist?: string[]
  ip_blacklist?: string[]
  quota?: number // Quota limit in USD (0 = unlimited)
  expires_in_days?: number // Days until expiry (null = never expires)
  rate_limit_5h?: number
  rate_limit_1d?: number
  rate_limit_7d?: number
  max_concurrency?: number // Omitted = 5
  /** 最高价 (decimal string); required when the group is an ask tier. */
  market_max_rate?: string
  /** Resale multiple (decimal string, 0.0001–10, at most 4 decimals); omitted = a normal key. */
  resale_rate?: string
}

export interface UpdateApiKeyRequest {
  smart_switch?: KeySmartSwitchPolicy
  name?: string
  group_id?: number | null
  status?: 'active' | 'inactive'
  ip_whitelist?: string[]
  ip_blacklist?: string[]
  quota?: number // Quota limit in USD (null = no change, 0 = unlimited)
  expires_at?: string | null // Expiration time (null = no change)
  reset_quota?: boolean // Reset quota_used to 0
  rate_limit_5h?: number
  rate_limit_1d?: number
  rate_limit_7d?: number
  reset_rate_limit_usage?: boolean
  max_concurrency?: number // Omitted = no change
  /** 最高价: omitted = keep, null or "" = clear, a decimal string = set (required while bound to an ask tier). */
  market_max_rate?: string | null
  /** A resale key's new multiple; omitted = keep. Never null (a resale key cannot become normal, nor the reverse). */
  resale_rate?: string
}

/* ---------- GET /v1/usage for a resale key (usage_view "resale"): amounts in the holder's terms only ---------- */

/** One limit counted in the holder's amounts (USD). */
export interface ResaleLimit {
  limit: number
  used: number
  remaining: number
}

export interface ResaleWindowLimit extends ResaleLimit {
  /** "5h" | "1d" | "7d" (others shown as sent). */
  window: string
  window_start?: string | null
  reset_at?: string | null
}

export interface ResaleUsageTotals {
  requests?: number
  input_tokens?: number
  output_tokens?: number
  cache_creation_tokens?: number
  cache_read_tokens?: number
  total_tokens?: number
  /** Σ of the holder's amounts; rows whose amount is not known are counted in requests only. */
  actual_cost?: number | null
  /** Some rows in this period have no amount yet. */
  partial?: boolean
}

export interface ResaleModelStat {
  model: string
  requests?: number
  input_tokens?: number
  output_tokens?: number
  cache_creation_tokens?: number
  cache_read_tokens?: number
  total_tokens?: number
  actual_cost?: number | null
}

export interface ResaleUsageRecord {
  created_at: string
  model: string
  input_tokens?: number
  output_tokens?: number
  cache_creation_tokens?: number
  cache_read_tokens?: number
  total_tokens?: number
  /** null = not known yet (shown as "—"). */
  actual_cost: number | null
  request_type?: string
  duration_ms?: number | null
}

/** The holder's view of a resale key: no balance, billing, plan or owner price ever. */
export interface ResaleUsageResponse {
  usage_view: 'resale'
  isValid: boolean
  status: string
  unit?: 'USD'
  expires_at?: string | null
  days_until_expiry?: number | null
  key_limits?: { configured?: boolean; total?: ResaleLimit | null; windows?: ResaleWindowLimit[] | null }
  /** Compatibility alias of key_limits.total. */
  quota?: ResaleLimit
  /** Only when a total limit is set. */
  remaining?: number
  usage?: { today?: ResaleUsageTotals; total?: ResaleUsageTotals; range?: ResaleUsageTotals }
  model_stats?: ResaleModelStat[] | null
  recent_usage?: {
    records: ResaleUsageRecord[]
    pagination?: { total: number; page: number; page_size: number; pages: number }
  } | null
}

export interface CreateGroupRequest {
  name: string
  description?: string | null
  platform?: GroupPlatform
  rate_multiplier?: number
  is_exclusive?: boolean
  hosted_usage_enabled?: boolean
  show_account_quota?: boolean
  required_level_id?: number | null
  subscription_type?: SubscriptionType
  five_hour_limit_usd?: number | null
  daily_limit_usd?: number | null
  weekly_limit_usd?: number | null
  monthly_limit_usd?: number | null
  subscription_revenue_rate?: number | null
  image_price_1k?: number | null
  image_price_2k?: number | null
  image_price_4k?: number | null
  sora_image_price_360?: number | null
  sora_image_price_540?: number | null
  sora_video_price_per_request?: number | null
  sora_video_price_per_request_hd?: number | null
  sora_storage_quota_bytes?: number
  claude_code_only?: boolean
  allow_claude_context_1m_beta?: boolean
	claude_oauth_request_gate_disabled?: boolean
	input_moderation_enabled?: boolean
	input_moderation_auto_disable_user?: boolean
	input_moderation_categories?: string[]
	input_moderation_action_mode?: 'warn_then_cooldown' | 'warn_then_disable' | 'cooldown_then_disable' | 'immediate_disable'
	input_moderation_cooldown_minutes?: number
	input_moderation_disable_after_hits?: number
	input_moderation_strike_window_hours?: number
	input_moderation_dedupe_minutes?: number
 input_moderation_policy?: InputModerationPolicy | null
	input_moderation_min_confidence?: number
	codex_client_policy?: 'off' | 'official_clients' | 'cli_only' | 'local_proxy_only'
	codex_cn_timezone_guard?: boolean
	codex_timezone_action?: 'reject' | 'rewrite'
	client_attestation_policy?: ClientAttestationPolicy
	claude_device_limit_mode?: 'off' | 'audit' | 'enforce'
	claude_entrypoint_policy?: ClaudeEntrypointPolicy
	claude_entrypoint_allowlist?: string[]
	claude_device_base_limit?: number
  claude_environment_mode?: ClaudeEnvironmentMode
  claude_environment_rewrite?: boolean
  fallback_group_id?: number | null
  fallback_group_id_on_invalid_request?: number | null
  blocked_model_patterns?: string[]
  model_rate_multipliers?: Record<string, number>
  mcp_xml_inject?: boolean
  simulate_claude_max_enabled?: boolean
  supported_model_scopes?: string[]
  // 从指定分组复制账号
  copy_accounts_from_group_ids?: number[]
}

export interface UpdateGroupRequest {
  name?: string
  description?: string | null
  platform?: GroupPlatform
  rate_multiplier?: number
  is_exclusive?: boolean
  hosted_usage_enabled?: boolean
  show_account_quota?: boolean
  required_level_id?: number | null
  status?: 'active' | 'inactive'
  subscription_type?: SubscriptionType
  five_hour_limit_usd?: number | null
  daily_limit_usd?: number | null
  weekly_limit_usd?: number | null
  monthly_limit_usd?: number | null
  subscription_revenue_rate?: number | null
  image_price_1k?: number | null
  image_price_2k?: number | null
  image_price_4k?: number | null
  sora_image_price_360?: number | null
  sora_image_price_540?: number | null
  sora_video_price_per_request?: number | null
  sora_video_price_per_request_hd?: number | null
  sora_storage_quota_bytes?: number
  claude_code_only?: boolean
  allow_claude_context_1m_beta?: boolean
	claude_oauth_request_gate_disabled?: boolean
	input_moderation_enabled?: boolean
	input_moderation_auto_disable_user?: boolean
	input_moderation_categories?: string[]
	input_moderation_action_mode?: 'warn_then_cooldown' | 'warn_then_disable' | 'cooldown_then_disable' | 'immediate_disable'
	input_moderation_cooldown_minutes?: number
	input_moderation_disable_after_hits?: number
	input_moderation_strike_window_hours?: number
	input_moderation_dedupe_minutes?: number
 input_moderation_policy?: InputModerationPolicy | null
	input_moderation_min_confidence?: number
	codex_client_policy?: 'off' | 'official_clients' | 'cli_only' | 'local_proxy_only'
	codex_cn_timezone_guard?: boolean
	codex_timezone_action?: 'reject' | 'rewrite'
	client_attestation_policy?: ClientAttestationPolicy
	claude_device_limit_mode?: 'off' | 'audit' | 'enforce'
	claude_entrypoint_policy?: ClaudeEntrypointPolicy
	claude_entrypoint_allowlist?: string[]
	claude_device_base_limit?: number
  claude_environment_mode?: ClaudeEnvironmentMode
  claude_environment_rewrite?: boolean
  fallback_group_id?: number | null
  fallback_group_id_on_invalid_request?: number | null
  blocked_model_patterns?: string[]
  model_rate_multipliers?: Record<string, number>
  mcp_xml_inject?: boolean
  simulate_claude_max_enabled?: boolean
  supported_model_scopes?: string[]
  copy_accounts_from_group_ids?: number[]
}

// ==================== Account & Proxy Types ====================

export type AccountPlatform = 'anthropic' | 'openai' | 'gemini' | 'antigravity' | 'sora'
export type AccountType = 'oauth' | 'setup-token' | 'apikey' | 'upstream' | 'bedrock'
export type OAuthAddMethod = 'oauth' | 'setup-token'
export type ProxyProtocol = 'http' | 'https' | 'socks5' | 'socks5h'

// Claude Model type (returned by /v1/models and account models API)
export interface ClaudeModel {
  id: string
  type: string
  display_name: string
  created_at: string
}

export interface Proxy {
  id: number
  name: string
  protocol: ProxyProtocol
  host: string
  port: number
  username: string | null
  password?: string | null
  status: 'active' | 'inactive'
  account_count?: number // Number of accounts using this proxy
  latency_ms?: number
  latency_status?: 'success' | 'failed'
  latency_message?: string
  ip_address?: string
  country?: string
  country_code?: string
  region?: string
  city?: string
  quality_status?: 'healthy' | 'warn' | 'challenge' | 'failed'
  quality_score?: number
  quality_grade?: string
  quality_summary?: string
  quality_checked?: number
  created_at: string
  updated_at: string
}

export interface ProxyAccountSummary extends AccountStatusSnapshot {
  id: number
  name: string
  platform: AccountPlatform
  type: AccountType
  notes?: string | null
}

export interface ProxyQualityCheckItem {
  target: string
  status: 'pass' | 'warn' | 'fail' | 'challenge'
  http_status?: number
  latency_ms?: number
  message?: string
  cf_ray?: string
}

export interface ProxyQualityCheckResult {
  proxy_id: number
  score: number
  grade: string
  summary: string
  exit_ip?: string
  country?: string
  country_code?: string
  base_latency_ms?: number
  passed_count: number
  warn_count: number
  failed_count: number
  challenge_count: number
  checked_at: number
  items: ProxyQualityCheckItem[]
}

// Gemini credentials structure for OAuth and API Key authentication
export interface GeminiCredentials {
  // API Key authentication
  api_key?: string

  // OAuth authentication
  access_token?: string
  refresh_token?: string
  oauth_type?: 'code_assist' | 'google_one' | 'ai_studio' | string
  tier_id?:
    | 'google_one_free'
    | 'google_ai_pro'
    | 'google_ai_ultra'
    | 'gcp_standard'
    | 'gcp_enterprise'
    | 'aistudio_free'
    | 'aistudio_paid'
    | 'LEGACY'
    | 'PRO'
    | 'ULTRA'
    | string
  project_id?: string
  token_type?: string
  scope?: string
  expires_at?: string
  model_mapping?: Record<string, string>
}

export interface TempUnschedulableRule {
  error_code: number
  keywords: string[]
  duration_minutes: number
  description: string
}

export interface TempUnschedulableState {
  until_unix: number
  triggered_at_unix: number
  status_code: number
  matched_keyword: string
  rule_index: number
  error_message: string
}

export interface TempUnschedulableStatus {
  active: boolean
  state?: TempUnschedulableState
}

export interface CarpoolAPIKeyRef {
  id: number
  user_id: number
  name: string
}

/** Account fields read by AccountStatusIndicator. */
export type AccountStatusSnapshot = Pick<
  Account,
  | 'status'
  | 'schedulable'
  | 'error_message'
  | 'error_at'
  | 'rate_limit_reset_at'
  | 'overload_until'
  | 'temp_unschedulable_until'
> & {
  extra?: Record<string, unknown> & {
    model_rate_limits?: Record<string, { rate_limited_at: string; rate_limit_reset_at: string }>
  }
}

export interface Account {
  carpool_user_ids?: number[]
  carpool_api_keys?: CarpoolAPIKeyRef[]
  id: number
  name: string
  notes?: string | null
  platform: AccountPlatform
  type: AccountType
  credentials?: Record<string, unknown>
  // Extra fields including Codex usage and model-level rate limits (Antigravity smart retry)
  extra?: (CodexUsageSnapshot & {
    model_rate_limits?: Record<string, { rate_limited_at: string; rate_limit_reset_at: string }>
  } & Record<string, unknown>)
  proxy_id: number | null
  concurrency: number
  load_factor?: number | null
  current_concurrency?: number // Real-time concurrency count from Redis
  priority: number
  rate_multiplier?: number // Account billing multiplier (>=0, 0 means free)
  payg_discount_multiplier?: number // Legacy read-only compatibility field; not used for new billing
  status: 'active' | 'inactive' | 'error'
  error_message: string | null
  error_at?: string | null // 进入 error 状态的时间；升级前已出错的账号为 null
  last_used_at: string | null
  expires_at: number | null
  auto_pause_on_expired: boolean
  created_at: string
  updated_at: string
  proxy?: Proxy
  group_ids?: number[] // Groups this account belongs to
  groups?: Group[] // Preloaded group objects

  // Rate limit & scheduling fields
  schedulable: boolean
  rate_limited_at: string | null
  rate_limit_reset_at: string | null
  overload_until: string | null
  temp_unschedulable_until: string | null
  temp_unschedulable_reason: string | null

  // Session window fields (5-hour window)
  session_window_start: string | null
  session_window_end: string | null
  session_window_status: 'allowed' | 'allowed_warning' | 'rejected' | null

  // 5h窗口费用控制（仅 Anthropic OAuth/SetupToken 账号有效）
  window_cost_limit?: number | null
  window_cost_sticky_reserve?: number | null

  // 会话数量控制（仅 Anthropic OAuth/SetupToken 账号有效）
  max_sessions?: number | null
  session_idle_timeout_minutes?: number | null

  // RPM 限制（仅 Anthropic OAuth/SetupToken 账号有效）
  base_rpm?: number | null
  rpm_strategy?: string | null
  rpm_sticky_buffer?: number | null
  user_msg_queue_mode?: string | null  // "serialize" | "throttle" | null

  // TLS指纹伪装（仅 Anthropic OAuth/SetupToken 账号有效）
  enable_tls_fingerprint?: boolean | null

  // 会话ID伪装（仅 Anthropic OAuth/SetupToken 账号有效）
  // 启用后将在15分钟内固定 metadata.user_id 中的 session ID
  session_id_masking_enabled?: boolean | null

  // 缓存 TTL 强制替换（仅 Anthropic OAuth/SetupToken 账号有效）
  cache_ttl_override_enabled?: boolean | null
  cache_ttl_override_target?: string | null

  // Claude OAuth 模式（仅 Anthropic OAuth/SetupToken 账号有效）
  claude_oauth_mode?: 'carpool' | 'shared' | 'pinned' | 'single_device' | null
  claude_oauth_carpool_device_limit?: number | null
  claude_oauth_carpool_unlimited_devices?: boolean | null
  claude_oauth_carpool_auto_expand_enabled?: boolean | null
  claude_oauth_shared_bucket_count?: number | null
  claude_oauth_5h_rate_limit_threshold_percent?: number | null
  claude_oauth_quota_disable_threshold_percent?: number | null
  claude_oauth_disable_token_refresh?: boolean | null
  claude_oauth_token_disable_before_expiry_minutes?: number | null
  claude_oauth_fixed_device_id?: string | null
  claude_oauth_fixed_headers_text?: string | null
  claude_oauth_fixed_headers_saved_text?: string | null
  claude_oauth_fixed_headers_enabled?: boolean | null
  claude_oauth_single_device_admission_enabled?: boolean | null
  claude_oauth_single_device_admission_limit?: number | null
  claude_oauth_single_device_admission_target?: number | null
  claude_oauth_single_device_admission_auto_expand_enabled?: boolean | null

  // 客户端亲和调度（仅 Anthropic/Antigravity 平台有效）
  // 启用后新会话会优先调度到客户端之前使用过的账号
  client_affinity_enabled?: boolean | null
  affinity_client_count?: number | null
  affinity_clients?: string[] | null

  // API Key 账号配额限制
  quota_limit?: number | null
  quota_used?: number | null
  quota_daily_limit?: number | null
  quota_daily_used?: number | null
  quota_weekly_limit?: number | null
  quota_weekly_used?: number | null

  // 配额固定时间重置配置
  quota_daily_reset_mode?: 'rolling' | 'fixed' | null
  quota_daily_reset_hour?: number | null
  quota_weekly_reset_mode?: 'rolling' | 'fixed' | null
  quota_weekly_reset_day?: number | null
  quota_weekly_reset_hour?: number | null
  quota_reset_timezone?: string | null
  quota_daily_reset_at?: string | null
  quota_weekly_reset_at?: string | null

  // 运行时状态（仅当启用对应限制时返回）
  current_window_cost?: number | null // 当前窗口费用
  active_sessions?: number | null // 当前活跃会话数
  current_rpm?: number | null // 当前分钟 RPM 计数
}

// Admin-only revenue parts. 实收 = balance_cost + subscription_revenue (no currency).
export interface RevenueParts {
  // 订阅折算（按分组当前统计倍率）与未配置倍率的订阅消耗（$）
  subscription_revenue?: number
  subscription_revenue_unpriced_cost?: number
  // 扣费拆分（$，不含托管行）：余额、订阅额度（含未配置倍率部分）、计费类型未知
  balance_cost?: number
  subscription_cost?: number
  unclassified_cost?: number
}

// Account Usage types
export interface WindowStats extends RevenueParts {
  requests: number
  tokens: number
  cost: number // Account cost (account multiplier)
  standard_cost?: number
  user_cost?: number
  hosted_requests?: number // Hosted-group requests (metered_cost set; account cost 0, user_cost = service fee, 0 when free)
  hosted_cost?: number // Hosted reference usage: SUM(metered_cost)
}

export interface UsageWindowRestart {
  start: string
  source: 'auto' | 'manual'
}

export interface UsageProgress {
  utilization: number // Percentage (0-100+, 100 = 100%)
  resets_at: string | null
  remaining_seconds: number
  window_stats?: WindowStats | null // 窗口期统计（从窗口开始到当前的使用量）
  window_stats_rolling?: boolean // 重置时间未知，window_stats 按滚动窗口统计
  standard_cost_usd?: number | null // 本窗口 [reset-窗口长度, now) 标准价平台用量；窗口无效时为空
  estimated_capacity_usd?: number | null // 按标准价折算的整窗口额度估算
  estimate_sampled_at?: string | null // 估算所用采样的时间；账号空闲时不再更新
  // 本窗口统计的重新计数点（上游中途清零但重置时间未变）；存在时标准价、A/U、估算都从此起算
  window_restart?: UsageWindowRestart | null
  used_requests?: number
  limit_requests?: number
}

// Antigravity 单个模型的配额信息
export interface AntigravityModelQuota {
  utilization: number // 使用率 0-100
  reset_time: string  // 重置时间 ISO8601
}

export interface AccountUsageInfo {
  source?: 'passive' | 'active'
  updated_at: string | null
  five_hour: UsageProgress | null
  seven_day: UsageProgress | null
  seven_day_sonnet: UsageProgress | null
  seven_day_fable?: UsageProgress | null
  gemini_shared_daily?: UsageProgress | null
  gemini_pro_daily?: UsageProgress | null
  gemini_flash_daily?: UsageProgress | null
  gemini_shared_minute?: UsageProgress | null
  gemini_pro_minute?: UsageProgress | null
  gemini_flash_minute?: UsageProgress | null
  antigravity_quota?: Record<string, AntigravityModelQuota> | null
  ai_credits?: Array<{
    credit_type?: string
    amount?: number
    minimum_balance?: number
  }> | null
  // Antigravity 403 forbidden 状态
  is_forbidden?: boolean
  forbidden_reason?: string
  forbidden_type?: string   // "validation" | "violation" | "forbidden"
  validation_url?: string   // 验证/申诉链接

  // 状态标记（后端自动推导）
  needs_verify?: boolean    // 需要人工验证（forbidden_type=validation）
  is_banned?: boolean       // 账号被封（forbidden_type=violation）
  needs_reauth?: boolean    // token 失效需重新授权（401）

  // 机器可读错误码：forbidden / unauthenticated / rate_limited / network_error
  error_code?: string

  error?: string            // usage 获取失败时的错误信息
}

// OpenAI Codex usage snapshot (from response headers)
export interface CodexUsageSnapshot {
  // Legacy fields (kept for backwards compatibility)
  // NOTE: The naming is ambiguous - actual window type is determined by window_minutes value
  codex_primary_used_percent?: number // Usage percentage (check window_minutes for actual window type)
  codex_primary_reset_after_seconds?: number // Seconds until reset
  codex_primary_window_minutes?: number // Window in minutes
  codex_secondary_used_percent?: number // Usage percentage (check window_minutes for actual window type)
  codex_secondary_reset_after_seconds?: number // Seconds until reset
  codex_secondary_window_minutes?: number // Window in minutes
  codex_primary_over_secondary_percent?: number // Overflow ratio

  // Canonical fields (normalized by backend, use these preferentially)
  codex_5h_used_percent?: number // 5-hour window usage percentage
  codex_5h_reset_after_seconds?: number // Seconds until 5h window reset
  codex_5h_reset_at?: string // 5-hour window absolute reset time (RFC3339)
  codex_5h_window_minutes?: number // 5h window in minutes (should be ~300)
  codex_7d_used_percent?: number // 7-day window usage percentage
  codex_7d_reset_after_seconds?: number // Seconds until 7d window reset
  codex_7d_reset_at?: string // 7-day window absolute reset time (RFC3339)
  codex_7d_window_minutes?: number // 7d window in minutes (should be ~10080)

  codex_usage_updated_at?: string // Last update timestamp
}

export interface CreateAccountRequest {
  carpool_user_ids?: number[]
  carpool_api_key_ids?: number[]
  name: string
  notes?: string | null
  platform: AccountPlatform
  type: AccountType
  credentials: Record<string, unknown>
  extra?: Record<string, unknown>
  proxy_id?: number | null
  concurrency?: number
  load_factor?: number | null
  priority?: number
  rate_multiplier?: number // Account billing multiplier (>=0, 0 means free)
  group_ids?: number[]
  expires_at?: number | null
  auto_pause_on_expired?: boolean
  confirm_mixed_channel_risk?: boolean
}

export interface UpdateAccountRequest {
  carpool_user_ids?: number[]
  carpool_api_key_ids?: number[]
  name?: string
  notes?: string | null
  type?: AccountType
  credentials?: Record<string, unknown>
  extra?: Record<string, unknown>
  proxy_id?: number | null
  concurrency?: number
  load_factor?: number | null
  priority?: number
  rate_multiplier?: number // Account billing multiplier (>=0, 0 means free)
  schedulable?: boolean
  status?: 'active' | 'inactive' | 'error'
  group_ids?: number[]
  expires_at?: number | null
  auto_pause_on_expired?: boolean
  confirm_mixed_channel_risk?: boolean
}

export interface CheckMixedChannelRequest {
  platform: AccountPlatform
  type?: AccountType
  extra?: Record<string, unknown>
  group_ids: number[]
  account_id?: number
}

export interface MixedChannelWarningDetails {
  group_id: number
  group_name: string
  current_platform: string
  other_platform: string
}

export interface CheckMixedChannelResponse {
  has_risk: boolean
  error?: string
  message?: string
  details?: MixedChannelWarningDetails
}

export interface CreateProxyRequest {
  name: string
  protocol: ProxyProtocol
  host: string
  port: number
  username?: string | null
  password?: string | null
}

export interface UpdateProxyRequest {
  name?: string
  protocol?: ProxyProtocol
  host?: string
  port?: number
  username?: string | null
  password?: string | null
  status?: 'active' | 'inactive'
}

export interface AdminDataPayload {
  type?: string
  version?: number
  exported_at: string
  proxies: AdminDataProxy[]
  accounts: AdminDataAccount[]
}

export interface AdminDataProxy {
  proxy_key: string
  name: string
  protocol: ProxyProtocol
  host: string
  port: number
  username?: string | null
  password?: string | null
  status: 'active' | 'inactive'
}

export interface AdminDataAccount {
  name: string
  notes?: string | null
  platform: AccountPlatform
  type: AccountType
  credentials: Record<string, unknown>
  extra?: Record<string, unknown>
  proxy_key?: string | null
  concurrency: number
  priority: number
  rate_multiplier?: number | null
  payg_discount_multiplier?: number | null
  expires_at?: number | null
  auto_pause_on_expired?: boolean
}

export interface AdminDataImportError {
  kind: 'proxy' | 'account'
  name?: string
  proxy_key?: string
  message: string
}

export interface AdminDataImportResult {
  proxy_created: number
  proxy_reused: number
  proxy_failed: number
  account_created: number
  account_failed: number
  errors?: AdminDataImportError[]
}

// ==================== Usage & Redeem Types ====================

export type RedeemCodeType = 'balance' | 'concurrency' | 'subscription' | 'invitation' | 'claude_device'
export type UsageRequestType = 'unknown' | 'sync' | 'stream' | 'ws_v2'

export interface UsageLog {
  smart_switch?: { original_group_id: number; policy_version: number; reason: string }
  // 用户可见的计价快照子集：只含长上下文证据与计费 tier（完整快照仅管理员）
  pricing_snapshot?: UserUsagePricingSnapshot | null
  metered_cost?: number | null
  billing_unit?: 'turn'
  native_chat_turn_cost_usd?: number
  native_chat_image_cost_usd?: number
  token_usage_source?: 'unknown'
  chat_tier?: 'instant' | 'medium' | 'high' | 'extreme' | 'pro' | 'default'
  id: number
  user_id: number
  api_key_id: number
  request_id: string
  session_id?: string | null
  model: string
  service_tier?: string | null
  reasoning_effort?: string | null
  reasoning_effort_effective?: string | null
  reasoning_effort_inherited?: boolean
  inbound_endpoint?: string | null

  group_id: number | null
  subscription_id: number | null

  input_tokens: number
  output_tokens: number
  cache_creation_tokens: number
  cache_read_tokens: number
  cache_creation_5m_tokens: number
  cache_creation_1h_tokens: number

  input_cost: number
  output_cost: number
  cache_creation_cost: number
  cache_creation_5m_cost: number
  cache_creation_1h_cost: number
  cache_read_cost: number
  total_cost: number
  actual_cost: number
  /** Locked sell price of an ask (free-price) tier when market_pricing_mode is "ask" (4 decimals). */
  rate_multiplier: number
  /** "ask": sold on a free-price tier, rate_multiplier is the 成交价; "fixed" / null / absent: as before. */
  market_pricing_mode?: 'ask' | 'fixed' | string | null
  model_rate_multiplier?: number | null
  account_payg_discount_multiplier?: number | null
  user_payg_discount_multiplier?: number | null
  billing_type: number

  request_type?: UsageRequestType
  stream: boolean
  openai_ws_mode?: boolean
  duration_ms: number
  first_token_ms: number | null

  // 图片生成字段
  image_count: number
  image_size: string | null

  // User-Agent
  user_agent: string | null

  // Cache TTL Override
  cache_ttl_overridden: boolean

  created_at: string

  user?: User
  api_key?: ApiKey
  group?: Group
  subscription?: UserSubscription
}

export interface UsageLogAccountSummary {
  id: number
  name: string
}

export interface UsageLogFailoverEvent {
  source_account: UsageLogAccountSummary
  status_code?: number
  error_type?: string
  error_source?: string
  message?: string
  detail?: string
  created_at: string
}

export interface LongContextPricing {
  applied: boolean
  mode: 'whole_request' | 'excess_input'
  threshold: number
  total_input_tokens: number
  input_multiplier: number
  output_multiplier: number
  cache_read_multiplier: number
  cache_write_multiplier: number
  inferred?: boolean
}

/** Long-context evidence and billed tier; the only pricing fields users receive. */
export type UserUsagePricingSnapshot = Pick<
  UsagePricingSnapshot,
  'service_tier' | 'effective' | 'long_context' | 'long_context_threshold' | 'long_context_extra_multiplier'
> & { priority_billed_as_standard?: boolean }

export interface UsagePricingSnapshot {
  version: string
  billed_model: string
  resolved_model: string
  source: string
  reference_total_cost: number
  service_tier?: string
  effective?: {
    long_context_threshold?: number
    long_context_input_multiplier?: number
    long_context_output_multiplier?: number
    long_context_cache_read_multiplier?: number
    long_context_cache_write_multiplier?: number
  }
  long_context?: LongContextPricing
  long_context_threshold?: number
  long_context_extra_multiplier?: number
}

export interface AdminUsageLog extends UsageLog {
  // 上游路由信息（仅管理员可见）
  account_id: number | null
  upstream_model?: string | null
  upstream_endpoint?: string | null
 moderation_unavailable?: boolean
 moderation_result?: { diagnostics?: ModerationDiagnostics; decision_snapshot?: ModerationDecisionSnapshot; status: 'pending' | 'passed' | 'flagged' | 'skipped' | 'failed'; reason?: string; scores?: Record<string, number>; min_confidence: number; model_version?: string; updated_at: string }
 moderation_events?: Array<{ categories: string[]; scores: Record<string, number> | null; min_confidence: number | null; action: string; counted_as_strike: boolean; model_version: string; event_id?: number; evidence_count?: number; evidence_status?: string }>
  pricing_snapshot?: UsagePricingSnapshot | null
  // 账号计费倍率（仅管理员可见）
  account_rate_multiplier?: number | null

  // 用户请求 IP（仅管理员可见）
  ip_address?: string | null

  // 上游 Anthropic 原生 stop_reason（仅管理员可见；null 表示未记录/不适用）
  stop_reason?: string | null

  // 客户端入站请求体字节数（仅管理员可见；null 表示未知/旧记录，0 表示空请求体）
  request_body_bytes?: number | null

  // SAIAI 客户端校验状态码（1 通过 … 8 未校验；null 表示未采集；仅管理员可见）
  client_attestation?: number | null

  // Claude 入口告警（观察模式下不合规但已放行；null 表示无告警；仅管理员可见）
  client_entrypoint?: ClientEntrypointFlag | null

  // 最小账号信息（仅管理员接口返回）
  account?: UsageLogAccountSummary

  // 当前查询窗口内，同一 API Key + 分组 + 会话经过的账号集合。
  session_account_count?: number
  session_accounts?: UsageLogAccountSummary[]

  // 当前请求内被恢复的上游失败，用于解释最终账号为何来自 failover。
  failover_events?: UsageLogFailoverEvent[]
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

export interface RedeemCode {
  id: number
  code: string
  type: RedeemCodeType
  value: number
  status: 'active' | 'used' | 'expired' | 'unused'
  used_by: number | null
  used_at: string | null
  created_at: string
  updated_at?: string
  group_id?: number | null // 订阅类型专用
  validity_days?: number // 订阅类型专用
  user?: User
  group?: Group // 关联的分组
}

export interface GenerateRedeemCodesRequest {
  count: number
  type: RedeemCodeType
  value: number
  group_id?: number | null // 订阅类型专用
  validity_days?: number // 订阅类型专用
}

export interface RedeemCodeRequest {
  code: string
}

// ==================== Dashboard & Statistics ====================

export interface DashboardStats {
  // 用户统计
  total_users: number
  today_new_users: number // 今日新增用户数
  active_users: number // 今日有请求的用户数
  hourly_active_users: number // 当前小时活跃用户数（UTC）
  stats_updated_at: string // 统计更新时间（UTC RFC3339）
  stats_stale: boolean // 统计是否过期

  // API Key 统计
  total_api_keys: number
  active_api_keys: number // 状态为 active 的 API Key 数

  // 账户统计
  total_accounts: number
  normal_accounts: number // 正常账户数
  error_accounts: number // 异常账户数
  ratelimit_accounts: number // 限流账户数
  overload_accounts: number // 过载账户数

  // 累计 Token 使用统计
  total_requests: number
  total_input_tokens: number
  total_output_tokens: number
  total_cache_creation_tokens: number
  total_cache_read_tokens: number
  total_tokens: number
  total_cost: number // 累计标准计费
  total_actual_cost: number // 累计实际扣除

  // 今日 Token 使用统计
  today_requests: number
  today_input_tokens: number
  today_output_tokens: number
  today_cache_creation_tokens: number
  today_cache_read_tokens: number
  today_tokens: number
  today_cost: number // 今日标准计费
  today_actual_cost: number // 今日实际扣除

  // 系统运行统计
  average_duration_ms: number // 平均响应时间
  uptime: number // 系统运行时间(秒)

  // 性能指标
  rpm: number // 近5分钟平均每分钟请求数
  tpm: number // 近5分钟平均每分钟Token数

  // 托管用量（metered_cost 非空）。平台请求/Token/费用不含托管行；RPM/TPM 为网关负载，包含托管流量。
  // hosted_total_* 仅覆盖原始使用日志保留期内的数据。
  hosted_total_requests?: number
  hosted_total_tokens?: number
  hosted_total_metered_cost?: number
  hosted_today_requests?: number
  hosted_today_tokens?: number
  hosted_today_metered_cost?: number
}

export interface UsageStatsResponse {
  period?: string
  total_requests: number
  total_input_tokens: number
  total_output_tokens: number
  total_cache_tokens: number
  total_cache_creation_tokens: number
  total_cache_read_tokens: number
  total_tokens: number
  total_cost: number // 标准计费
  total_balance_cost?: number
  total_subscription_cost?: number
  total_unclassified_cost?: number
  total_actual_cost: number // 实际扣除
  total_metered_cost?: number | null // 托管折算用量（仅用户自身统计，含托管记录时返回）
  average_duration_ms: number
  models?: Record<string, number>
}

// ==================== Trend & Chart Types ====================

export interface TrendDataPoint {
  date: string
  requests: number
  input_tokens: number
  output_tokens: number
  cache_creation_tokens: number
  cache_read_tokens: number
  total_tokens: number
  cost: number // 标准计费
  actual_cost: number // 实际扣除
}

export interface ModelStat {
  model: string
  requests: number
  input_tokens: number
  output_tokens: number
  cache_creation_tokens: number
  cache_read_tokens: number
  total_tokens: number
  cost: number // 标准计费
  actual_cost: number // 实际扣除
}

export interface EndpointStat {
  endpoint: string
  requests: number
  total_tokens: number
  cost: number
  actual_cost: number
}

export interface GroupStat {
  group_id: number
  group_name: string
  requests: number
  total_tokens: number
  cost: number // 标准计费
  actual_cost: number // 实际扣除
}

export interface UserBreakdownItem {
  user_id: number
  email: string
  requests: number
  total_tokens: number
  cost: number
  actual_cost: number
}

export interface UserUsageTrendPoint {
  date: string
  user_id: number
  email: string
  username: string
  requests: number
  tokens: number
  cost: number // 标准计费
  actual_cost: number // 实际扣除
}

// Ranking order: default standard cost, or total inbound request body bytes.
export type SpendingRankingSort = 'cost' | 'request_body_bytes'

// Inbound request size aggregates of a ranking row. Rows without a recorded
// size are excluded: total 0, avg/max null when nothing is known. avg is the
// mean over known sizes rounded to whole bytes.
export interface RequestBodySizeStats {
  request_body_bytes_total?: number
  request_body_bytes_avg?: number | null
  request_body_bytes_max?: number | null
  request_body_bytes_known_count?: number
}

export interface UserSpendingRankingItem extends RequestBodySizeStats, RevenueParts {
  user_id: number
  email: string
  cost: number // 标准计费（排序依据；托管行即参考用量）
  actual_cost: number
  requests: number
  hosted_requests: number
  tokens: number
}

export interface UserSpendingRankingResponse {
  ranking: UserSpendingRankingItem[]
  total_cost: number
  total_actual_cost: number
  total_requests: number
  total_tokens: number
  total_subscription_revenue?: number
  total_subscription_revenue_unpriced_cost?: number
  total_balance_cost?: number
  total_subscription_cost?: number
  total_unclassified_cost?: number
  start_date: string
  end_date: string
}

export interface APIKeySpendingRankingItem extends RequestBodySizeStats, RevenueParts {
  api_key_id: number
  key_name: string
  user_id: number
  email: string
  cost: number // 标准计费（排序依据；托管行即参考用量）
  actual_cost: number
  requests: number
  hosted_requests: number
  tokens: number
  input_tokens: number
  output_tokens: number
  cache_creation_tokens: number
  cache_read_tokens: number
}

export interface APIKeySpendingRankingResponse {
  ranking: APIKeySpendingRankingItem[]
  total_cost: number
  total_actual_cost: number
  total_requests: number
  total_tokens: number
  total_subscription_revenue?: number
  total_subscription_revenue_unpriced_cost?: number
  total_balance_cost?: number
  total_subscription_cost?: number
  total_unclassified_cost?: number
  start_date: string
  end_date: string
}

export interface ApiKeyUsageTrendPoint {
  date: string
  api_key_id: number
  key_name: string
  requests: number
  tokens: number
}

// ==================== Admin User Management ====================

export interface UpdateUserRequest {
  claude_device_base_limit?: number
  is_trusted?: boolean
  email?: string
  password?: string
  username?: string
  notes?: string
  role?: 'admin' | 'user'
  balance?: number
  payg_discount_multiplier?: number
  payg_discount_override_enabled?: boolean
  concurrency?: number
  status?: 'active' | 'disabled'
  allowed_groups?: number[] | null
  // 用户专属分组倍率配置 (group_id -> rate_multiplier | null)
  // null 表示删除该分组的专属倍率
  group_rates?: Record<number, number | null>
}

export interface ChangePasswordRequest {
  old_password: string
  new_password: string
}

// ==================== User Subscription Types ====================

export interface UserSubscription {
  id: number
  user_id: number
  group_id: number
  status: 'active' | 'expired' | 'revoked'
  five_hour_usage_usd: number
  daily_usage_usd: number
  weekly_usage_usd: number
  monthly_usage_usd: number
  five_hour_window_start: string | null
  daily_window_start: string | null
  weekly_window_start: string | null
  monthly_window_start: string | null
  created_at: string
  updated_at: string
  expires_at: string | null
  user?: User
  group?: Group
}

export interface SubscriptionProgress {
  subscription_id: number
  five_hour: {
    used: number
    limit: number | null
    percentage: number
    reset_in_seconds: number | null
  } | null
  daily: {
    used: number
    limit: number | null
    percentage: number
    reset_in_seconds: number | null
  } | null
  weekly: {
    used: number
    limit: number | null
    percentage: number
    reset_in_seconds: number | null
  } | null
  monthly: {
    used: number
    limit: number | null
    percentage: number
    reset_in_seconds: number | null
  } | null
  expires_at: string | null
  days_remaining: number | null
}

export interface AssignSubscriptionRequest {
  user_id: number
  group_id: number
  validity_days?: number
}

export interface BulkAssignSubscriptionRequest {
  user_ids: number[]
  group_id: number
  validity_days?: number
}

export interface ExtendSubscriptionRequest {
  days: number
}

// ==================== Query Parameters ====================

export interface UsageQueryParams {
  page?: number
  page_size?: number
  api_key_id?: number
  user_id?: number
  account_id?: number
  group_id?: number
  model?: string
  session_id?: string
  request_type?: UsageRequestType
  stream?: boolean
  billing_type?: number | null
  total_cost_gt?: number
  start_date?: string
  end_date?: string
  start_time?: string
  end_time?: string
  timezone?: string
}

// ==================== Account Usage Statistics ====================

export interface AccountUsageHistory {
  date: string
  label: string
  requests: number
  tokens: number
  cost: number
  actual_cost: number // Account cost (account multiplier)
  user_cost: number // User/API key billed cost (group multiplier)
  revenue?: RevenueParts
}

export interface AccountUsageSummary {
  days: number
  actual_days_used: number
  total_cost: number // Account cost (account multiplier)
  total_user_cost: number
  total_standard_cost: number
  total_hosted_requests?: number
  total_hosted_cost?: number // hosted reference usage, not part of total_cost
  total_requests: number
  total_tokens: number
  avg_daily_cost: number // Account cost
  avg_daily_user_cost: number
  avg_daily_requests: number
  avg_daily_tokens: number
  avg_duration_ms: number
  revenue?: RevenueParts // admin revenue parts over the range
  today: {
    date: string
    cost: number
    user_cost: number
    requests: number
    tokens: number
    revenue?: RevenueParts
  } | null
  highest_cost_day: {
    date: string
    label: string
    cost: number
    user_cost: number
    requests: number
    revenue?: RevenueParts
  } | null
  highest_request_day: {
    date: string
    label: string
    requests: number
    cost: number
    user_cost: number
    revenue?: RevenueParts
  } | null
}

export interface AccountUsageStatsResponse {
  history: AccountUsageHistory[]
  summary: AccountUsageSummary
  models: ModelStat[]
  endpoints: EndpointStat[]
  upstream_endpoints: EndpointStat[]
}

// ==================== User Attribute Types ====================

export type UserAttributeType = 'text' | 'textarea' | 'number' | 'email' | 'url' | 'date' | 'select' | 'multi_select'

export interface UserAttributeOption {
  value: string
  label: string
  [key: string]: unknown
}

export interface UserAttributeValidation {
  min_length?: number
  max_length?: number
  min?: number
  max?: number
  pattern?: string
  message?: string
}

export interface UserAttributeDefinition {
  id: number
  key: string
  name: string
  description: string
  type: UserAttributeType
  options: UserAttributeOption[]
  required: boolean
  validation: UserAttributeValidation
  placeholder: string
  display_order: number
  enabled: boolean
  created_at: string
  updated_at: string
}

export interface UserAttributeValue {
  id: number
  user_id: number
  attribute_id: number
  value: string
  created_at: string
  updated_at: string
}

export interface CreateUserAttributeRequest {
  key: string
  name: string
  description?: string
  type: UserAttributeType
  options?: UserAttributeOption[]
  required?: boolean
  validation?: UserAttributeValidation
  placeholder?: string
  display_order?: number
  enabled?: boolean
}

export interface UpdateUserAttributeRequest {
  key?: string
  name?: string
  description?: string
  type?: UserAttributeType
  options?: UserAttributeOption[]
  required?: boolean
  validation?: UserAttributeValidation
  placeholder?: string
  display_order?: number
  enabled?: boolean
}

export interface UserAttributeValuesMap {
  [attributeId: number]: string
}

// ==================== Promo Code Types ====================

export interface PromoCode {
  id: number
  code: string
  bonus_amount: number
  max_uses: number
  used_count: number
  status: 'active' | 'disabled'
  expires_at: string | null
  notes: string | null
  created_at: string
  updated_at: string
}

export interface PromoCodeUsage {
  id: number
  promo_code_id: number
  user_id: number
  bonus_amount: number
  used_at: string
  user?: User
}

export interface CreatePromoCodeRequest {
  code?: string
  bonus_amount: number
  max_uses?: number
  expires_at?: number | null
  notes?: string
}

export interface UpdatePromoCodeRequest {
  code?: string
  bonus_amount?: number
  max_uses?: number
  status?: 'active' | 'disabled'
  expires_at?: number | null
  notes?: string
}

// ==================== TOTP (2FA) Types ====================

export interface TotpStatus {
  enabled: boolean
  enabled_at: number | null  // Unix timestamp in seconds
  feature_enabled: boolean
}

export interface TotpSetupRequest {
  email_code?: string
  password?: string
}

export interface TotpSetupResponse {
  secret: string
  qr_code_url: string
  setup_token: string
  countdown: number
}

export interface TotpEnableRequest {
  totp_code: string
  setup_token: string
}

export interface TotpEnableResponse {
  success: boolean
}

export interface TotpDisableRequest {
  email_code?: string
  password?: string
}

export interface TotpVerificationMethod {
  method: 'email' | 'password'
}

export interface TotpLoginResponse {
  requires_2fa: boolean
  temp_token?: string
  user_email_masked?: string
}

export interface TotpLogin2FARequest {
  temp_token: string
  totp_code: string
}

// ==================== Scheduled Test Types ====================

export interface ScheduledTestPlan {
  id: number
  account_id: number
  model_id: string
  cron_expression: string
  enabled: boolean
  max_results: number
  auto_recover: boolean
  last_run_at: string | null
  next_run_at: string | null
  created_at: string
  updated_at: string
}

export interface ScheduledTestResult {
  id: number
  plan_id: number
  status: string
  response_text: string
  error_message: string
  latency_ms: number
  started_at: string
  finished_at: string
  created_at: string
}

export interface CreateScheduledTestPlanRequest {
  account_id: number
  model_id: string
  cron_expression: string
  enabled?: boolean
  max_results?: number
  auto_recover?: boolean
}

export interface UpdateScheduledTestPlanRequest {
  model_id?: string
  cron_expression?: string
  enabled?: boolean
  max_results?: number
  auto_recover?: boolean
}

export interface InputModerationPolicy {
 rules_version: 'jev-v2' | 'jev-expanded-v1'
 audit_categories: string[]
 enforcement_categories: string[]
 thresholds: Record<string, number>
}
export interface ModerationDiagnostics {
  input_chars: number
  instruction_chars: number
  instruction_blocks: number
  // Absent on results recorded before instruction bundling.
  instruction_bundles?: number
  joint_skipped?: boolean
  planned_checks: number
  completed_checks: number
  cache_hits: number
  detector_calls: number
  chunk_size: number
  max_input_chars: number
  max_detector_calls: number
  max_planned_checks: number
  duration_ms: number
  queue_wait_ms: number
  limit?: string
  // Evidence capture outcome of flagged results (absent on older results).
  evidence_status?: string
  evidence_count?: number
  evidence_truncated?: boolean
  evidence_omitted_categories?: string[]
  evidence_omitted_checks?: number
}

export interface ModerationDecisionSnapshot {
 policy: InputModerationPolicy
 auto_enforce: boolean
 action_mode: string
 group_updated_at: string
}

/** GET /invites — the signed-in user's invitation page. */
export interface UserInviteCode {
  code: string
  status: 'unused' | 'used' | 'expired' | string
  created_at: string
  used_at?: string
  /** Masked by the server, e.g. a***@qq.com. */
  invitee_email?: string
  /** Used codes only, when the reward block is known; absent = unknown (show nothing). */
  reward_status?: 'pending' | 'paused' | 'granted' | 'capped' | 'inviter_inactive' | 'not_applicable' | string
}

/** The invite reward rules and states in GET /invites. */
export interface InviteRewardInfo {
  enabled: boolean
  amount_usd: number
  threshold_usd: number
  /** Rewards per inviter per window_days (granted or with the inviter inactive). */
  inviter_cap: number
  window_days: number
  /** This user's settlements as an inviter that count against the cap in the window (received or not). */
  slots_used: number
  /** Rewards this user actually received as an inviter in the window. Optional: missing = unknown ("—"). */
  granted_30d?: number
  granted_total: number
  /** This user as an invitee; paused = still counts, rewards switched off for now. */
  mine: 'none' | 'pending' | 'paused' | 'paid' | 'capped' | string
  /** Wallet usage counted so far (rounded down to the cent), only while mine is pending or paused. */
  my_spent_usd?: number
}

export interface UserInviteOverview {
  enabled: boolean
  eligible: boolean
  max_unused: number
  /** 0 = no lifetime limit. */
  max_total: number
  unused: number
  invited: number
  /** 20 codes generated in the last 24h (revoked ones included). */
  daily_limit_reached: boolean
  /** Codes per rolling 7 days, revoked ones excluded; 0 = no weekly limit. */
  max_per_week: number
  /** Non-revoked codes generated in the last 7 days. Optional: an answer without it means "unknown" ("—"), never 0. */
  created_this_week?: number
  weekly_limit_reached: boolean
  can_create: boolean
  codes: UserInviteCode[]
  pagination: { total: number; page: number; page_size: number; pages: number }
  /** Absent when the server could not read it (unknown, not "off"). */
  reward?: InviteRewardInfo
}

