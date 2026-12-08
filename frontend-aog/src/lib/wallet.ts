/**
 * The zero-balance hint ("余额为 $0.00，充值后才能使用。"): said only when it is known to be true.
 *
 * Mirrors the gateway's balance gate (backend APIKeyAuth): a request is refused for balance when the key's group
 * is billed from the wallet (subscription_type "standard"), the group is not an owner's free hosting group
 * (HostedChargeFree: hosted and rate 0) and the user's balance is <= 0. Anything this page cannot tell for sure
 * (no group, a field missing, smart switching to other groups) counts as "does not spend the wallet": a missing
 * hint is better than a false one.
 */
import type { ApiKey, Group, User } from '@/types'

/** The wallet balance when it is a real number; null (unknown) otherwise, never 0. */
export function knownBalance(user: Pick<User, 'balance'> | null | undefined): number | null {
  const b = user?.balance
  return typeof b === 'number' && Number.isFinite(b) ? b : null
}

/** An active subscription of the user on this group (such a group never draws on the wallet). */
function subscribed(user: Pick<User, 'subscriptions'> | null | undefined, groupId: number): boolean {
  return (user?.subscriptions ?? []).some((s) => s.group_id === groupId && s.status === 'active')
}

/**
 * Requests on this key are paid from the wallet balance, as far as the data on hand says for sure.
 * `group` is the key's own group (KeysView merges the plan list's flags into it); a group that is not the key's
 * (k.group_id) counts as unknown.
 */
export function keySpendsWallet(
  key: Pick<ApiKey, 'group_id' | 'smart_switch'>,
  group: Pick<Group, 'id' | 'subscription_type' | 'hosted_usage_enabled' | 'rate_multiplier'> | null | undefined,
  user: Pick<User, 'subscriptions'> | null | undefined
): boolean {
  if (key.group_id == null || !group || group.id !== key.group_id) return false
  // Smart switching may serve the key from other groups (subscriptions included): unknown.
  if (key.smart_switch?.enabled) return false
  // Subscription plans are paid by the subscription; an absent type (older answer) is unknown.
  if (group.subscription_type !== 'standard') return false
  if (subscribed(user, group.id)) return false
  if (typeof group.hosted_usage_enabled !== 'boolean' || typeof group.rate_multiplier !== 'number') return false
  // An owner's hosting group at rate 0 is free self-use.
  return !(group.hosted_usage_enabled && group.rate_multiplier === 0)
}

/**
 * Show the hint: the balance was read successfully for this view (`fresh`), it is <= 0 (the gateway refuses at
 * <= 0), and the key (or one of the keys) is known to spend the wallet.
 */
export function zeroBalanceHint(user: Pick<User, 'balance'> | null | undefined, fresh: boolean, spendsWallet: boolean): boolean {
  if (!fresh || !spendsWallet) return false
  const b = knownBalance(user)
  return b !== null && b <= 0
}
