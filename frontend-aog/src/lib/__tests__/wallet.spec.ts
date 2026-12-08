import { describe, expect, it } from 'vitest'
import { keySpendsWallet, knownBalance, zeroBalanceHint } from '../wallet'
import type { Group, User, UserSubscription } from '@/types'

const standard = { id: 1, subscription_type: 'standard', hosted_usage_enabled: false, rate_multiplier: 1 } as Group
const key = (over: Record<string, unknown> = {}) => ({ group_id: 1, smart_switch: undefined, ...over })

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
    expect(keySpendsWallet(key(), standard, null)).toBe(true)
    expect(keySpendsWallet(key(), { ...standard, hosted_usage_enabled: true, rate_multiplier: 1.2 }, null)).toBe(true)
  })

  it('free self-use of my hosting group (hosted, rate 0) is not', () => {
    expect(keySpendsWallet(key(), { ...standard, hosted_usage_enabled: true, rate_multiplier: 0 }, null)).toBe(false)
  })

  it('a subscription plan, or an active subscription on the group, is not', () => {
    expect(keySpendsWallet(key(), { ...standard, subscription_type: 'subscription' }, null)).toBe(false)
    const sub = (status: UserSubscription['status']) => ({ subscriptions: [{ group_id: 1, status } as UserSubscription] })
    expect(keySpendsWallet(key(), standard, sub('active'))).toBe(false)
    // An expired or revoked one, or one on another group, does not pay for this key.
    expect(keySpendsWallet(key(), standard, sub('expired'))).toBe(true)
    expect(keySpendsWallet(key(), standard, { subscriptions: [{ group_id: 2, status: 'active' } as UserSubscription] })).toBe(true)
  })

  it('anything it cannot tell for sure counts as "not known to" (no false hint)', () => {
    expect(keySpendsWallet(key({ group_id: null }), standard, null)).toBe(false)
    expect(keySpendsWallet(key(), undefined, null)).toBe(false)
    // A group that is not the key's.
    expect(keySpendsWallet(key({ group_id: 2 }), standard, null)).toBe(false)
    // Fields missing (older answer).
    const { subscription_type: _s, ...noType } = standard
    expect(keySpendsWallet(key(), noType as Group, null)).toBe(false)
    const { hosted_usage_enabled: _h, ...noHosted } = standard
    expect(keySpendsWallet(key(), noHosted as Group, null)).toBe(false)
    // Smart switching may serve it from other plans.
    expect(keySpendsWallet(key({ smart_switch: { enabled: true, group_ids: [2], payg_confirmed: true, version: 1 } }), standard, null)).toBe(false)
    expect(keySpendsWallet(key({ smart_switch: { enabled: false, group_ids: [], payg_confirmed: false, version: 1 } }), standard, null)).toBe(true)
  })
})

describe('zeroBalanceHint', () => {
  it('only on a fresh read of a balance <= 0, for a key known to spend the wallet', () => {
    expect(zeroBalanceHint({ balance: 0 }, true, true)).toBe(true)
    expect(zeroBalanceHint({ balance: -0.01 }, true, true)).toBe(true)
    expect(zeroBalanceHint({ balance: 0.01 }, true, true)).toBe(false)
    // Not read (yet, or the read failed): unknown, even if a stored copy says 0.
    expect(zeroBalanceHint({ balance: 0 }, false, true)).toBe(false)
    // The key does not spend the wallet.
    expect(zeroBalanceHint({ balance: 0 }, true, false)).toBe(false)
    // Absent balance.
    expect(zeroBalanceHint({} as User, true, true)).toBe(false)
    expect(zeroBalanceHint(null, true, true)).toBe(false)
  })
})
