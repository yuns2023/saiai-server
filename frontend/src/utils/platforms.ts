import { ref } from 'vue'
import type { AdminGroup, ApiKey, Group, GroupPlatform, SupportedPlatform } from '@/types'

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

/**
 * Mirrors the server's authoritative public `antigravity_user_visible_enabled`
 * runtime gate. Owned solely by `stores/app.ts`; starts false and fails closed.
 */
export const antigravityUserVisibleEnabled = ref(false)

/**
 * Grok is gated behind server runtime switches (all off by default).
 * Mirrors the server's effective `platform_enabled` switch for admin pages.
 */
export const grokPlatformEnabled = ref(false)

/**
 * Mirrors the server's authoritative public `grok_user_visible_enabled` runtime gate.
 * Owned solely by `stores/app.ts`; starts false and fails closed.
 */
export const grokUserVisibleEnabled = ref(false)

export type PlatformDisplayScope = 'admin' | 'user'

/**
 * Context-scoped display visibility for Antigravity:
 * - 'admin' (default): reads ONLY `antigravityPlatformEnabled`.
 * - 'user': reads ONLY `antigravityUserVisibleEnabled`.
 */
export function isAntigravityDisplayVisible(scope: PlatformDisplayScope = 'admin'): boolean {
  return scope === 'user'
    ? antigravityUserVisibleEnabled.value === true
    : antigravityPlatformEnabled.value === true
}

/**
 * Context-scoped display visibility for Grok:
 * - 'admin' (default): reads ONLY `grokPlatformEnabled`.
 * - 'user': reads ONLY `grokUserVisibleEnabled`.
 */
export function isGrokDisplayVisible(scope: PlatformDisplayScope = 'admin'): boolean {
  return scope === 'user'
    ? grokUserVisibleEnabled.value === true
    : grokPlatformEnabled.value === true
}

/** Platforms a group may be created on (or kept on) right now. */
export function groupWritablePlatforms(): GroupPlatform[] {
  const out: GroupPlatform[] = [...SUPPORTED_PLATFORMS]
  if (antigravityPlatformEnabled.value) out.push('antigravity')
  if (grokPlatformEnabled.value) out.push('grok')
  return out
}

/** Whether a group of this platform may be created / edited right now. */
export function isGroupWritablePlatform(platform: string | null | undefined): platform is GroupPlatform {
  return (
    isSupportedPlatform(platform) ||
    (platform === 'antigravity' && antigravityPlatformEnabled.value) ||
    (platform === 'grok' && grokPlatformEnabled.value)
  )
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

/**
 * Strictly true only when the server Grok platform switch is effectively ON,
 * the row is a Grok OAuth account, and its credentials carry `grok_v1: true`.
 */
export function isGrokAccountManageable(account: ManageableAccountLike | null | undefined): boolean {
  if (!account) return false
  return (
    grokPlatformEnabled.value === true &&
    account.platform === 'grok' &&
    account.type === 'oauth' &&
    account.credentials?.grok_v1 === true
  )
}

/** Whether an account row may be mutated/selected by admin actions right now. */
export function isManageableAccount(account: ManageableAccountLike | null | undefined): boolean {
  if (!account) return false
  return (
    isSupportedPlatform(account.platform) ||
    isAntigravityAccountManageable(account) ||
    isGrokAccountManageable(account)
  )
}

/**
 * Strictly true only for eligible Grok groups (self-use, hosted self-use, or
 * sharing market tiers): platform === 'grok' with explicit boolean
 * `market_tier` and boolean `hosted_usage_enabled`, and never both true.
 * Fail-closed when flags are absent or non-boolean.
 */
export function isGrokSelfUseGroup(
  group: Pick<Group | AdminGroup, 'platform' | 'market_tier' | 'hosted_usage_enabled'> | null | undefined
): boolean {
  if (!group) return false
  return (
    group.platform === 'grok' &&
    typeof group.market_tier === 'boolean' &&
    typeof group.hosted_usage_enabled === 'boolean' &&
    !(group.market_tier && group.hosted_usage_enabled)
  )
}

/**
 * Strictly true only for eligible Antigravity groups (self-use, hosted
 * self-use, or sharing market tiers): platform === 'antigravity' with explicit
 * boolean `market_tier` and boolean `hosted_usage_enabled`, and never both
 * true. Fail-closed when flags are absent or non-boolean.
 */
export function isAntigravitySelfUseGroup(
  group: Pick<Group | AdminGroup, 'platform' | 'market_tier' | 'hosted_usage_enabled'> | null | undefined
): boolean {
  if (!group) return false
  return (
    group.platform === 'antigravity' &&
    typeof group.market_tier === 'boolean' &&
    typeof group.hosted_usage_enabled === 'boolean' &&
    !(group.market_tier && group.hosted_usage_enabled)
  )
}

/**
 * Strictly true only for Antigravity groups that an administrator may bind
 * directly to an account: self-use, hosted self-use, or fixed-price market
 * tiers. Free-price (`ask`) market tiers are excluded (backend forbids direct
 * admin account bindings on ask tiers; accounts enter only via owner listing).
 */
export function isAntigravityAccountBindableGroup(
  group: Pick<Group | AdminGroup, 'platform' | 'market_tier' | 'hosted_usage_enabled' | 'market_pricing'> | null | undefined
): boolean {
  return isAntigravitySelfUseGroup(group) && group?.market_pricing !== 'ask'
}

/**
 * Strictly true only for Grok groups that an administrator may bind directly
 * to an account: self-use, hosted self-use, or fixed-price market tiers.
 * Free-price (`ask`) market tiers are excluded.
 */
export function isGrokAccountBindableGroup(
  group: Pick<Group | AdminGroup, 'platform' | 'market_tier' | 'hosted_usage_enabled' | 'market_pricing'> | null | undefined
): boolean {
  return isGrokSelfUseGroup(group) && group?.market_pricing !== 'ask'
}

type KeyGroupLike = Partial<Pick<Group | AdminGroup, 'id' | 'platform' | 'status' | 'market_tier' | 'hosted_usage_enabled' | 'subscription_type'>>

function isCompleteKeyGroup(group: KeyGroupLike | null | undefined, expectedId: number): group is KeyGroupLike & {
  id: number
  platform: string
  status: string
  market_tier: boolean
  hosted_usage_enabled: boolean
} {
  return (
    group != null &&
    group.id === expectedId &&
    typeof group.platform === 'string' &&
    typeof group.status === 'string' &&
    typeof group.market_tier === 'boolean' &&
    typeof group.hosted_usage_enabled === 'boolean'
  )
}

function groupsContradict(a: KeyGroupLike, b: KeyGroupLike): boolean {
  if (typeof a.platform === 'string' && typeof b.platform === 'string' && a.platform !== b.platform) return true
  if (typeof a.status === 'string' && typeof b.status === 'string' && a.status !== b.status) return true
  if (typeof a.market_tier === 'boolean' && typeof b.market_tier === 'boolean' && a.market_tier !== b.market_tier) return true
  if (typeof a.hosted_usage_enabled === 'boolean' && typeof b.hosted_usage_enabled === 'boolean' && a.hosted_usage_enabled !== b.hosted_usage_enabled) return true
  if (typeof a.subscription_type === 'string' && typeof b.subscription_type === 'string' && a.subscription_type !== b.subscription_type) return true
  return false
}

/**
 * Resolves the complete group object matching a positive `key.group_id`,
 * preferring complete embedded `key.group` data and falling back to
 * `availableGroups` when the embedded group is absent or incomplete (e.g.
 * newly created keys). Fails closed (`null`) on missing IDs or contradictions.
 */
export function resolveAntigravityKeyGroup(
  key: Pick<ApiKey, 'group_id' | 'group'> | null | undefined,
  availableGroups: readonly KeyGroupLike[]
): KeyGroupLike | null {
  const groupId = key?.group_id
  if (typeof groupId !== 'number' || groupId <= 0) return null
  const avail = availableGroups.find((g) => g.id === groupId) ?? null
  const embedded = key?.group?.id === groupId ? key.group : null
  if (embedded && avail && groupsContradict(embedded, avail)) {
    return null
  }
  if (isCompleteKeyGroup(embedded, groupId)) {
    return embedded
  }
  return avail
}

/**
 * Strictly true only when public user visibility is enabled, the resolved
 * group matches a positive `group_id`, is `status === 'active'`, satisfies
 * `isAntigravitySelfUseGroup()`, and (for subscription groups) is confirmed
 * present in the loaded available groups list.
 */
export function isAntigravityKeySetupEligible(
  key: Pick<ApiKey, 'group_id' | 'group'> | null | undefined,
  availableGroups: readonly KeyGroupLike[],
  userVisibleEnabled: boolean
): boolean {
  if (userVisibleEnabled !== true) return false
  const groupId = key?.group_id
  if (typeof groupId !== 'number' || groupId <= 0) return false
  const resolved = resolveAntigravityKeyGroup(key, availableGroups)
  if (!isCompleteKeyGroup(resolved, groupId) || resolved.status !== 'active') return false
  if (!isAntigravitySelfUseGroup(resolved)) return false
  if (resolved.subscription_type === 'subscription') {
    const avail = availableGroups.find((g) => g.id === groupId) ?? null
    if (!isCompleteKeyGroup(avail, groupId) || avail.status !== 'active' || !isAntigravitySelfUseGroup(avail)) {
      return false
    }
  }
  return true
}

/**
 * Strictly true only when public Grok user visibility is enabled, the resolved
 * group matches a positive `group_id`, is `status === 'active'`, satisfies
 * `isGrokSelfUseGroup()`, and (for subscription groups) is confirmed present
 * in the loaded available groups list.
 */
export function isGrokKeySetupEligible(
  key: Pick<ApiKey, 'group_id' | 'group'> | null | undefined,
  availableGroups: readonly KeyGroupLike[],
  userVisibleEnabled: boolean
): boolean {
  if (userVisibleEnabled !== true) return false
  const groupId = key?.group_id
  if (typeof groupId !== 'number' || groupId <= 0) return false
  const resolved = resolveAntigravityKeyGroup(key, availableGroups)
  if (!isCompleteKeyGroup(resolved, groupId) || resolved.status !== 'active') return false
  if (!isGrokSelfUseGroup(resolved)) return false
  if (resolved.subscription_type === 'subscription') {
    const avail = availableGroups.find((g) => g.id === groupId) ?? null
    if (!isCompleteKeyGroup(avail, groupId) || avail.status !== 'active' || !isGrokSelfUseGroup(avail)) {
      return false
    }
  }
  return true
}

/** Display label for a platform value read from the server (unknown values shown as-is). */
export function platformLabel(platform: string | null | undefined, scope: PlatformDisplayScope = 'admin'): string {
  if (platform === 'anthropic') return 'Anthropic'
  if (platform === 'openai') return 'OpenAI'
  if (platform === 'antigravity' && isAntigravityDisplayVisible(scope)) return 'Antigravity'
  if (platform === 'grok' && isGrokDisplayVisible(scope)) return 'Grok'
  return platform || ''
}
