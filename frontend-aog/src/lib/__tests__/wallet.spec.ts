import { describe, expect, it } from 'vitest'
import { accountNeedsWallet, keySpendsWallet, knownBalance, zeroBalanceHint } from '../wallet'
import type { Group, User, UserSubscription } from '@/types'

const standard = { id: 1, subscription_type: 'standard', hosted_usage_enabled: false, rate_multiplier: 1 } as Group
const key = (over: Record<string, unknown> = {}) => ({ user_id: 5, group_id: 1, smart_switch: undefined, ...over })
const ME = { id: 5 }

describe('knownBalance', () => {
  it('is the number when there is one, else null (never 0)', () => {
    expect(knownBalance({ balance: 0 })).toBe(0)
    expect(knownBalance({ balance: -0.5 })).toBe(-0.5)
    expect(knownBalance({ balance: 12.3 })).toBe(12.3)
    for (const u of [null, undefined, {}, { balance: undefined }, { balance: null }, { balance: NaN }, { balance: '0' }]) {
      expect(knownBalance(u as unknown as User), JSON.stringify(u)).toBeNull()
    }
  })
})

describe('keySpendsWallet (mirrors the gateway balance gate)', () => {
  it('a standard plan is paid from the wallet; a charged hosting group too', () => {
    expect(keySpendsWallet(key(), standard, ME)).toBe(true)
    expect(keySpendsWallet(key(), { ...standard, hosted_usage_enabled: true, rate_multiplier: 1.2 }, ME)).toBe(true)
  })

  it('free self-use of my hosting group (hosted, rate 0) is not', () => {
    expect(keySpendsWallet(key(), { ...standard, hosted_usage_enabled: true, rate_multiplier: 0 }, ME)).toBe(false)
  })

  it('a subscription plan, or an active subscription on the group, is not', () => {
    expect(keySpendsWallet(key(), { ...standard, subscription_type: 'subscription' }, ME)).toBe(false)
    const sub = (status: UserSubscription['status']) => ({ id: 5, subscriptions: [{ group_id: 1, status } as UserSubscription] })
    expect(keySpendsWallet(key(), standard, sub('active'))).toBe(false)
    // An expired or revoked one, or one on another group, does not pay for this key.
    expect(keySpendsWallet(key(), standard, sub('expired'))).toBe(true)
    expect(keySpendsWallet(key(), standard, { id: 5, subscriptions: [{ group_id: 2, status: 'active' } as UserSubscription] })).toBe(true)
  })

  it('anything it cannot tell for sure counts as "not known to" (no false hint)', () => {
    expect(keySpendsWallet(key({ group_id: null }), standard, ME)).toBe(false)
    expect(keySpendsWallet(key(), undefined, ME)).toBe(false)
    // A group that is not the key's.
    expect(keySpendsWallet(key({ group_id: 2 }), standard, ME)).toBe(false)
    // Fields missing (older answer).
    const { subscription_type: _s, ...noType } = standard
    expect(keySpendsWallet(key(), noType as Group, ME)).toBe(false)
    // Hosting flag missing but a known rate above 0: free is ruled out, the wallet pays.
    const { hosted_usage_enabled: _h, ...noHosted } = standard
    expect(keySpendsWallet(key(), noHosted as Group, ME)).toBe(true)
    // Smart switching may serve it from other plans.
    expect(keySpendsWallet(key({ smart_switch: { enabled: true, group_ids: [2], payg_confirmed: true, version: 1 } }), standard, ME)).toBe(false)
    expect(keySpendsWallet(key({ smart_switch: { enabled: false, group_ids: [], payg_confirmed: false, version: 1 } }), standard, ME)).toBe(true)
  })
})

describe('keySpendsWallet: free self-use needs hosting on AND rate 0 (either field rules it out)', () => {
  const g = (over: Record<string, unknown>) => ({ ...standard, ...over }) as Group
  it('hosting off: the wallet pays whatever the rate says', () => {
    expect(keySpendsWallet(key(), g({ hosted_usage_enabled: false, rate_multiplier: 0 }), ME)).toBe(true)
    expect(keySpendsWallet(key(), g({ hosted_usage_enabled: false, rate_multiplier: undefined }), ME)).toBe(true)
  })
  it('a known rate above 0: the wallet pays whatever the hosting flag says', () => {
    expect(keySpendsWallet(key(), g({ hosted_usage_enabled: true, rate_multiplier: 0.5 }), ME)).toBe(true)
    expect(keySpendsWallet(key(), g({ hosted_usage_enabled: undefined, rate_multiplier: 0.5 }), ME)).toBe(true)
  })
  it('neither rules free out: no', () => {
    expect(keySpendsWallet(key(), g({ hosted_usage_enabled: true, rate_multiplier: 0 }), ME)).toBe(false)
    expect(keySpendsWallet(key(), g({ hosted_usage_enabled: undefined, rate_multiplier: 0 }), ME)).toBe(false)
    expect(keySpendsWallet(key(), g({ hosted_usage_enabled: true, rate_multiplier: undefined }), ME)).toBe(false)
    expect(keySpendsWallet(key(), g({ hosted_usage_enabled: undefined, rate_multiplier: NaN }), ME)).toBe(false)
  })
})

describe('keySpendsWallet: the balance read must be the key owner\'s', () => {
  it('another account (a tab switched accounts) or an unknown owner: no', () => {
    expect(keySpendsWallet(key({ user_id: 6 }), standard, ME)).toBe(false)
    expect(keySpendsWallet(key({ user_id: undefined }), standard, ME)).toBe(false)
    expect(keySpendsWallet(key(), standard, null)).toBe(false)
    expect(keySpendsWallet(key(), standard, {} as User)).toBe(false)
  })
})

describe('accountNeedsWallet (overview: the whole account)', () => {
  const free = { ...standard, id: 2, hosted_usage_enabled: true, rate_multiplier: 0 } as Group
  const k = (id: number, group: Group, over: Record<string, unknown> = {}) => ({ user_id: 5, group_id: group.id, group, status: 'active' as const, ...over })

  it('every usable key paid from the wallet, all keys read: yes', () => {
    expect(accountNeedsWallet([k(1, standard), k(2, standard)], 2, ME)).toBe(true)
  })

  it('a usable free self-use key among them: no (the account works without a top-up)', () => {
    expect(accountNeedsWallet([k(1, standard), k(2, free)], 2, ME)).toBe(false)
  })

  it('disabled or expired keys do not count either way', () => {
    expect(accountNeedsWallet([k(1, standard), k(2, free, { status: 'inactive' })], 2, ME)).toBe(true)
    expect(accountNeedsWallet([k(1, standard), k(2, free, { expired: true })], 2, ME)).toBe(true)
    // Nothing usable: the hint would not be the blocker.
    expect(accountNeedsWallet([k(1, standard, { status: 'inactive' })], 1, ME)).toBe(false)
  })

  it('keys not all read, an unknown total, an unjudgeable key: no', () => {
    expect(accountNeedsWallet([k(1, standard)], 21, ME)).toBe(false)
    expect(accountNeedsWallet([k(1, standard)], null, ME)).toBe(false)
    expect(accountNeedsWallet([k(1, standard), { ...k(2, standard), group: undefined }], 2, ME)).toBe(false)
    expect(accountNeedsWallet([], 0, ME)).toBe(false)
  })
})

describe('zeroBalanceHint', () => {
  it('only on a fresh read of a balance <= 0, for a key known to spend the wallet', () => {
    expect(zeroBalanceHint({ balance: 0 }, true, true, 'standard')).toBe(true)
    expect(zeroBalanceHint({ balance: -0.01 }, true, true, 'standard')).toBe(true)
    expect(zeroBalanceHint({ balance: 0.01 }, true, true, 'standard')).toBe(false)
    // Not read (yet, or the read failed): unknown, even if a stored copy says 0.
    expect(zeroBalanceHint({ balance: 0 }, false, true, 'standard')).toBe(false)
    // The key does not spend the wallet.
    expect(zeroBalanceHint({ balance: 0 }, true, false, 'standard')).toBe(false)
    // Absent balance.
    expect(zeroBalanceHint({} as User, true, true, 'standard')).toBe(false)
    expect(zeroBalanceHint(null, true, true, 'standard')).toBe(false)
    // Simple run mode skips the balance gate; an unknown mode says nothing either.
    expect(zeroBalanceHint({ balance: 0 }, true, true, 'simple')).toBe(false)
    expect(zeroBalanceHint({ balance: 0 }, true, true, null)).toBe(false)
    expect(zeroBalanceHint({ balance: 0 }, true, true, undefined)).toBe(false)
  })
})
