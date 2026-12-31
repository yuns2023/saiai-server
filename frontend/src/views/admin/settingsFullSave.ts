import type { UpdateSettingsRequest } from '@/api/admin/settings'

/**
 * Every setting the Settings page's full-object save always sends back (PUT /admin/settings). A GET (or PUT)
 * answer must contain each one: a missing key would leave the form's built-in default on screen and the next
 * save would store that default as real configuration.
 *
 * Source: the backend answer is handler/dto/settings.go SystemSettings, built for both GET and PUT by
 * SettingHandler.systemSettingsDTO; none of these fields has `omitempty` and none is a pointer, so the server
 * always sends them (only registration_email_suffix_whitelist can legitimately be null: a nil Go slice).
 *
 * Deliberately NOT listed:
 * - write-only secrets (smtp_password, turnstile_secret_key, *_client_secret): never in an answer, sent only
 *   when typed;
 * - invite_reward_*: SettingsView already treats a missing one as unknown (inviteRewardKnown) and then sends none;
 * - keys sent only when edited here (status_page_enabled, status_availability_enabled, key_resale_enabled,
 *   community_url, analytics_*, hosted_self_onboard_auto_approve_enabled, market_*): an absent one is compared
 *   with its own default and never sent unless the admin edits it, so no default is ever stored by a save;
 * - display-only answers the save never sends (totp_encryption_key_configured, *_configured,
 *   google/github redirect URLs, purchase_subscription_*, pricing_model_aliases, ops_*).
 */
export const FULL_SAVE_REQUIRED_KEYS = [
  'registration_enabled',
  'email_verify_enabled',
  'registration_email_suffix_whitelist',
  'promo_code_enabled',
  'invitation_code_enabled',
  'invitation_code_hint',
  'user_invite_enabled',
  'user_invite_max_unused',
  'user_invite_max_total',
  'user_invite_max_per_week',
  'redeem_purchase_enabled',
  'redeem_purchase_min_amount',
  'redeem_purchase_max_amount',
  'redeem_purchase_window_max_amount',
  'redeem_purchase_window_max_count',
  'password_reset_enabled',
  'totp_enabled',
  'default_balance',
  'default_concurrency',
  'default_subscriptions',
  'site_name',
  'site_logo',
  'site_subtitle',
  'api_base_url',
  'api_endpoints',
  'contact_info',
  'doc_url',
  'home_content',
  'backend_mode_enabled',
  'hide_ccs_import_button',
  'custom_menu_items',
  'frontend_url',
  'smtp_host',
  'smtp_port',
  'smtp_username',
  'smtp_from_email',
  'smtp_from_name',
  'smtp_use_tls',
  'turnstile_enabled',
  'turnstile_site_key',
  'linuxdo_connect_enabled',
  'linuxdo_connect_client_id',
  'linuxdo_connect_redirect_url',
  'google_oauth_enabled',
  'google_oauth_client_id',
  'github_oauth_enabled',
  'github_oauth_client_id',
  'enable_model_fallback',
  'fallback_model_anthropic',
  'fallback_model_openai',
  'min_claude_code_version',
  'max_claude_code_version',
  'codex_version_gate_enabled',
  'codex_min_version',
  'codex_max_version',
  'codex_fixed_ua_version',
  'allow_ungrouped_key_scheduling',
  'maintenance_mode_enabled',
  'maintenance_message',
  'client_brand_name',
  'client_setup_command',
  'aitp_install_code_enabled',
  'hosted_self_onboard_enabled',
  'hosted_self_onboard_exchange_proxy_id',
  'hosted_self_fee_rate',
  'hosted_self_onboard_default_concurrency',
  'hosted_self_onboard_default_priority',
  'hosted_self_onboard_default_device_limit',
  'hosted_self_onboard_default_admissions_per_cycle',
  'hosted_self_onboard_default_interval_hours'
] as const satisfies readonly (keyof UpdateSettingsRequest)[]

/** Keys whose answer may be null (a nil Go slice); null is then read as empty, not unknown. */
const NULLABLE_KEYS: ReadonlySet<string> = new Set(['registration_email_suffix_whitelist'])

/** The required keys an answer lacks (absent, undefined, or null where null is not a legitimate value). */
export function missingFullSaveKeys(answer: unknown): string[] {
  if (!answer || typeof answer !== 'object') return [...FULL_SAVE_REQUIRED_KEYS]
  const record = answer as Record<string, unknown>
  return FULL_SAVE_REQUIRED_KEYS.filter((key) => {
    if (!(key in record) || record[key] === undefined) return true
    return record[key] === null && !NULLABLE_KEYS.has(key)
  })
}

/** The 529 cooldown form: both keys are always answered (dto.OverloadCooldownSettings, no omitempty). */
export function missingOverloadCooldownKeys(answer: unknown): string[] {
  const record = (answer && typeof answer === 'object' ? answer : {}) as Record<string, unknown>
  const out: string[] = []
  if (typeof record.enabled !== 'boolean') out.push('enabled')
  if (typeof record.cooldown_minutes !== 'number' || !Number.isFinite(record.cooldown_minutes)) out.push('cooldown_minutes')
  return out
}

/** Answer keys whose null is a legitimate value; anything else null keeps the form value. */
const NULLABLE_VALUE_KEYS: ReadonlySet<string> = new Set(['invite_reward_since'])

function isPlainObject(value: unknown): value is Record<string, unknown> {
  return value !== null && typeof value === 'object' && !Array.isArray(value)
}

/**
 * Copies a GET/PUT settings answer into the form without ever breaking its shape, and returns the required
 * keys that did not get a usable answer (saving must stay blocked while any is listed).
 * - a value whose shape does not match the form (null / non-array for an array field, non-object for an
 *   object field) is not copied: the form keeps its current value and, for a required key, the key is listed;
 * - null is copied only where null is a real value (invite_reward_since); a null whitelist reads as empty;
 * - absent required keys are listed (missingFullSaveKeys).
 */
export function applySettingsAnswer(form: Record<string, unknown>, answer: unknown): string[] {
  const problems = new Set(missingFullSaveKeys(answer))
  if (!answer || typeof answer !== 'object') return [...problems]
  const required: ReadonlySet<string> = new Set(FULL_SAVE_REQUIRED_KEYS)
  for (const [key, value] of Object.entries(answer as Record<string, unknown>)) {
    if (value === undefined) continue
    const current = form[key]
    if (key === 'registration_email_suffix_whitelist' && value === null) {
      form[key] = []
      continue
    }
    let fits: boolean
    if (Array.isArray(current)) fits = Array.isArray(value)
    else if (isPlainObject(current)) fits = isPlainObject(value)
    else fits = value !== null || current === null || NULLABLE_VALUE_KEYS.has(key)
    if (fits) form[key] = value
    else if (required.has(key)) problems.add(key)
  }
  return FULL_SAVE_REQUIRED_KEYS.filter((k) => problems.has(k))
}
