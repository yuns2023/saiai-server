import { describe, expect, it } from 'vitest'
import type { HostedUsageSummary, OwnedAccount } from '@/api/hosted'
import {
  accountEmailLine,
  accountLabelById,
  accountTitle,
  allCurrentShared,
  hostedCounts,
  ownerPerDollar,
  planName,
  sevenDayEarnings,
  sharePercent,
  showsEarning
} from '../hosted'

const t = (key: string, v: Record<string, unknown>) => (key === 'hosted.accountRef' ? `托管号 #${v.id}` : key)

function summary(owner_earning?: string): HostedUsageSummary {
  return { self_requests: 0, self_standard_cost: 0, others_requests: 0, others_standard_cost: 0, ...(owner_earning !== undefined ? { owner_earning } : {}) }
}

function account(over: Partial<OwnedAccount> = {}): OwnedAccount {
  return {
    account_id: 8,
    current: true,
    display_name: '托管号 #8',
    platform: 'anthropic',
    type: 'setup-token',
    status: 'available',
    updated_at: null,
    stale: false,
    windows: [],
    last_24h: summary('0'),
    last_7d: summary('0'),
    owner_paused: false,
    withdraw_requested: false,
    application_name: null,
    upstream_email: null,
    market_status: 'listed',
    ...over
  }
}

describe('account labels', () => {
  it('title: the application name, else the upstream login, else 托管号 #id (blank counts as missing)', () => {
    expect(accountTitle(account({ application_name: '主力 Max', upstream_email: 'a@x.com' }), t)).toBe('主力 Max')
    expect(accountTitle(account({ application_name: '  ', upstream_email: 'a@x.com' }), t)).toBe('a@x.com')
    expect(accountTitle(account({ application_name: null, upstream_email: null }), t)).toBe('托管号 #8')
    // Older servers: the keys are absent.
    const { application_name: _a, upstream_email: _e, ...old } = account()
    expect(accountTitle(old, t)).toBe('托管号 #8')
    // The server's display_name is never the title (it is the same fixed label, in Chinese only).
    expect(accountTitle({ ...old, display_name: 'Something else' } as OwnedAccount, t)).toBe('托管号 #8')
  })

  it('the e-mail line only when it is not already the title', () => {
    expect(accountEmailLine(account({ application_name: '主力', upstream_email: 'a@x.com' }), t)).toBe('a@x.com')
    expect(accountEmailLine(account({ upstream_email: 'a@x.com' }), t)).toBe('')
    expect(accountEmailLine(account(), t)).toBe('')
  })

  it('by id: an account not in the list is 托管号 #id', () => {
    const list = [account({ account_id: 8, application_name: '主力' })]
    expect(accountLabelById(list, 8, t)).toBe('主力')
    expect(accountLabelById(list, 99, t)).toBe('托管号 #99')
  })
})

describe('plan, share and per-dollar', () => {
  it('plan slugs read as names', () => {
    expect(planName('pro')).toBe('Pro')
    expect(planName('max')).toBe('Max')
    expect(planName('ULTRA')).toBe('Ultra')
    expect(planName('team_plus')).toBe('Team_plus')
    expect(planName(null)).toBe('')
  })

  it('share rate as a percentage', () => {
    expect(sharePercent('0.8000')).toBe('80%')
    expect(sharePercent('0.755')).toBe('75.5%')
    expect(sharePercent('1.0000')).toBe('100%')
    expect(sharePercent('0.0000')).toBe('0%')
    expect(sharePercent('0.05')).toBe('5%')
    expect(sharePercent(null)).toBe('')
    expect(sharePercent('-1')).toBe('')
  })

  it('what $1 of standard usage pays me, exact', () => {
    expect(ownerPerDollar('0.04', '0.8000')).toBe('0.032')
    expect(ownerPerDollar('0.0500', '0.8')).toBe('0.04')
    expect(ownerPerDollar('0.35', '0.7550')).toBe('0.26425')
    expect(ownerPerDollar('1', '1')).toBe('1.00')
    expect(ownerPerDollar('0.04', null)).toBe('')
    expect(ownerPerDollar('x', '0.8')).toBe('')
  })
})

describe('card earnings', () => {
  it('a known zero is hidden only on a current account never given sharing; otherwise shown', () => {
    expect(showsEarning(account({ market_status: 'listed' }), summary('0'))).toBe(true)
    // Back to self use or revoked: $0.00 is said, not hidden.
    expect(showsEarning(account({ market_status: 'unlisted' }), summary('0'))).toBe(true)
    expect(showsEarning(account({ market_status: 'revoked' }), summary('0'))).toBe(true)
    // A past account: null cannot prove it never sold.
    expect(showsEarning(account({ current: false, market_status: null }), summary('0'))).toBe(true)
    // Current and never configured: nothing to say.
    expect(showsEarning(account({ current: true, market_status: null }), summary('0.0000'))).toBe(false)
    expect(showsEarning(account({ market_status: 'unlisted' }), summary('1.5'))).toBe(true)
    // A reversal-only window is negative: still shown.
    expect(showsEarning(account({ market_status: 'revoked' }), summary('-0.25'))).toBe(true)
    // Not sent for an account that is (or was) shared: shown as unknown ("—"), never hidden as if 0.
    expect(showsEarning(account({ market_status: 'listed' }), summary())).toBe(true)
    expect(showsEarning(account({ market_status: 'revoked' }), null)).toBe(true)
    expect(showsEarning(account({ market_status: 'unlisted' }), summary())).toBe(true)
    // Not sent at all (an older server), whatever the sharing state says or does not say: unknown, shown as "—".
    expect(showsEarning(account({ market_status: null }), summary())).toBe(true)
    const { market_status: _m, ...old } = account()
    expect(showsEarning(old, summary())).toBe(true)
    expect(showsEarning(old, null)).toBe(true)
  })
})

describe('都在共享中 (all current accounts shared)', () => {
  it('every current account listed, not paused, not stopping: N = all current accounts', () => {
    const past = account({ account_id: 1, current: false, market_status: null })
    expect(allCurrentShared([account({ account_id: 8 }), account({ account_id: 9 }), past])).toBe(2)
  })

  it('a paused, stopping or self-use account breaks it', () => {
    expect(allCurrentShared([account(), account({ account_id: 9, owner_paused: true })])).toBeNull()
    expect(allCurrentShared([account(), account({ account_id: 9, withdraw_requested: true })])).toBeNull()
    expect(allCurrentShared([account(), account({ account_id: 9, market_status: 'unlisted' })])).toBeNull()
    expect(allCurrentShared([account(), account({ account_id: 9, market_status: null })])).toBeNull()
    expect(allCurrentShared([account(), account({ account_id: 9, market_status: 'revoked' })])).toBeNull()
  })

  it('owner flags absent (cannot prove "not paused"): nothing is claimed, no counts', () => {
    const noFlags = account({ account_id: 9 })
    delete (noFlags as Partial<OwnedAccount>).owner_paused
    expect(allCurrentShared([account(), noFlags])).toBeNull()
    expect(hostedCounts([account(), noFlags])).toBeNull()
  })

  it('unknown (older server, key absent) or no current account: nothing is claimed', () => {
    const { market_status: _m, ...old } = account({ account_id: 9 })
    expect(allCurrentShared([account(), old])).toBeNull()
    expect(allCurrentShared([account({ current: false })])).toBeNull()
    expect(allCurrentShared([])).toBeNull()
  })
})

describe('overview counts and 7-day earnings', () => {
  it('counts by state; paused and stopping apart from shared / self use', () => {
    expect(
      hostedCounts([
        account({ account_id: 1 }),
        account({ account_id: 2, market_status: 'unlisted' }),
        account({ account_id: 3, market_status: null }),
        account({ account_id: 4, market_status: 'revoked' }),
        account({ account_id: 5, owner_paused: true }),
        account({ account_id: 6, withdraw_requested: true, owner_paused: true }),
        account({ account_id: 7, current: false, market_status: null })
      ])
    ).toEqual({ shared: 1, selfUse: 3, paused: 1, stopping: 1 })
  })

  it('counts are unknown when any current account lacks the key', () => {
    const { market_status: _m, ...old } = account({ account_id: 9 })
    expect(hostedCounts([account(), old])).toBeNull()
  })

  it('7-day earnings sum current and past accounts exactly, negative allowed; missing anywhere = unknown', () => {
    expect(sevenDayEarnings([account({ last_7d: summary('1.2345678901') }), account({ current: false, last_7d: summary('-0.2345678901') })])).toBe('1')
    expect(sevenDayEarnings([account({ last_7d: summary('-0.5') })])).toBe('-0.5')
    // More than 10 decimals still adds up exactly.
    expect(sevenDayEarnings([account({ last_7d: summary('1.00000000001') }), account({ last_7d: summary('0.5') })])).toBe('1.50000000001')
    expect(sevenDayEarnings([account({ last_7d: summary('0') })])).toBe('0')
    expect(sevenDayEarnings([account({ last_7d: summary('1') }), account({ last_7d: summary() })])).toBeNull()
    expect(sevenDayEarnings([account({ last_7d: null })])).toBeNull()
    expect(sevenDayEarnings([])).toBeNull()
  })
})
