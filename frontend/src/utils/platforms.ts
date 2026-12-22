import { ref } from 'vue'
import type { AdminGroup, Group, GroupPlatform, SupportedPlatform } from '@/types'

/**
 * Platforms that can still be created, edited, scheduled or picked in a form.
 * Historic data may carry other (retired) platform strings; readers show them as raw
 * text and never offer them for new writes.
 */
export const SUPPORTED_PLATFORMS: readonly SupportedPlatform[] = ['anthropic', 'openai']

export function isSupportedPlatform(platform: string | null | undefined): platform is SupportedPlatform {
  return !!platform && (SUPPORTED_PLATFORMS as readonly string[]).includes(platform)
}

/**
 * Antigravity is being re-introduced behind server switches (all off by default).
 * This ref mirrors the server's effective `platform_enabled` switch for the admin
 * pages that loaded it (see useAntigravitySwitch). It starts false and stays false
 * when the switches were never loaded or could not be read: unknown is off.
 */
export const antigravityPlatformEnabled = ref(false)

/** Platforms a group may be created on (or kept on) right now. */
export function groupWritablePlatforms(): GroupPlatform[] {
  return antigravityPlatformEnabled.value ? [...SUPPORTED_PLATFORMS, 'antigravity'] : [...SUPPORTED_PLATFORMS]
}

/** Whether a group of this platform may be created / edited right now. */
export function isGroupWritablePlatform(platform: string | null | undefined): platform is GroupPlatform {
  return isSupportedPlatform(platform) || (platform === 'antigravity' && antigravityPlatformEnabled.value)
}

/** Minimal account shape required for Antigravity manageability checks. */
export interface ManageableAccountLike {
  platform?: string | null
  type?: string | null
  credentials?: Record<string, unknown> | null
}

/**
 * Strictly true only when the server platform switch is effectively ON, the row is
 * an Antigravity OAuth account, and its credentials carry the v2 marker `agy_v2: true`.
 */
export function isAntigravityAccountManageable(account: ManageableAccountLike | null | undefined): boolean {
  if (!account) return false
  return (
    antigravityPlatformEnabled.value === true &&
    account.platform === 'antigravity' &&
    account.type === 'oauth' &&
    account.credentials?.agy_v2 === true
  )
}

/** Whether an account row may be mutated/selected by admin actions right now. */
export function isManageableAccount(account: ManageableAccountLike | null | undefined): boolean {
  if (!account) return false
  return isSupportedPlatform(account.platform) || isAntigravityAccountManageable(account)
}

/**
 * Strictly true only for self-use Antigravity groups: platform === 'antigravity'
 * with explicit boolean `market_tier === false` and `hosted_usage_enabled === false`.
 * Fail-closed when flags are absent or non-boolean.
 */
export function isAntigravitySelfUseGroup(
  group: Pick<Group | AdminGroup, 'platform' | 'market_tier' | 'hosted_usage_enabled'> | null | undefined
): boolean {
  if (!group) return false
  return (
    group.platform === 'antigravity' &&
    group.market_tier === false &&
    group.hosted_usage_enabled === false
  )
}

/** Display label for a platform value read from the server (unknown values shown as-is). */
export function platformLabel(platform: string | null | undefined): string {
  if (platform === 'anthropic') return 'Anthropic'
  if (platform === 'openai') return 'OpenAI'
  if (platform === 'antigravity' && antigravityPlatformEnabled.value) return 'Antigravity'
  return platform || ''
}
