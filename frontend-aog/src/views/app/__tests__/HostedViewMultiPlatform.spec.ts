import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { i18n } from '@/i18n'
import type { OwnedAccount } from '@/api'
import type { OwnerEarnings, OwnerMarketView } from '@/api/market'
import { nonAnthropicKindLabel, rowLimitWindowKeys } from '@/lib/hosted'

const hosted = vi.hoisted(() => ({
  listOwnedAccounts: vi.fn(),
  listOwnedAccountUsage: vi.fn(),
  selfOnboardConfig: vi.fn(),
  listApplications: vi.fn(),
  setOwnerState: vi.fn()
}))
const market = vi.hoisted(() => ({
  getListing: vi.fn(),
  setListing: vi.fn(),
  earnings: vi.fn(),
  entries: vi.fn(),
  convert: vi.fn(),
  daily: vi.fn()
}))
const groups = vi.hoisted(() => ({ available: vi.fn(async () => [] as unknown[]), rates: vi.fn(async () => ({})) }))
vi.mock('@/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api')>()
  return { ...actual, hostedApi: hosted, groupsApi: groups }
})
vi.mock('@/api/payouts', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api/payouts')>()
  const none = () => Promise.reject({ status: 404, message: 'not found' })
  return { ...actual, payoutsApi: { ...actual.payoutsApi, config: vi.fn(none), destinations: vi.fn(none), list: vi.fn(none) } }
})
vi.mock('@/api/market', () => ({ marketApi: market }))

import HostedView from '../HostedView.vue'
import { hostedRouter } from './hostedTestRouter'

enableAutoUnmount(afterEach)

const ZERO_SUMMARY = { self_requests: 1, self_standard_cost: 0.5, self_service_fee: 0, others_requests: 0, others_standard_cost: 0, owner_earning: '0' }
const ZERO_EARNINGS: OwnerEarnings = { frozen: '0', available: '0', converted_total: '0', min_convert: '1', as_of: '2026-11-19T00:00:00Z' }

function makeAccount(over: Partial<OwnedAccount>): OwnedAccount {
  return {
    account_id: 1,
    current: true,
    display_name: '托管号 #1',
    platform: 'anthropic',
    type: 'oauth',
    status: 'available',
    updated_at: '2026-11-19T00:00:00Z',
    stale: false,
    windows: [],
    last_24h: ZERO_SUMMARY,
    last_7d: ZERO_SUMMARY,
    market_status: null,
    owner_paused: false,
    withdraw_requested: false,
    ...over
  }
}

function makeNonAnthropicMarketView(accountId: number): OwnerMarketView {
  return {
    account_id: accountId,
    market_enabled: true,
    status: 'not_configured',
    selected_group_id: null,
    version: 0,
    plan: null,
    mode: 'self_use',
    cooldown_hours: 24,
    next_switch_at: null,
    allowed_tiers: [],
    unavailable_reasons: ['not_configured', 'platform_not_anthropic'],
    can_list: false,
    can_unlist: false,
    upstream_windows: []
  }
}

async function mountHosted(accounts: OwnedAccount[], locale: 'zh' | 'en' = 'zh') {
  hosted.listOwnedAccounts.mockResolvedValue(accounts)
  hosted.listOwnedAccountUsage.mockResolvedValue({ items: [], next_cursor: null })
  hosted.selfOnboardConfig.mockRejectedValue({ status: 404 })
  hosted.listApplications.mockRejectedValue({ status: 404 })
  market.getListing.mockImplementation(async (id: number) => makeNonAnthropicMarketView(id))
  market.earnings.mockResolvedValue(ZERO_EARNINGS)
  market.entries.mockResolvedValue({ items: [], next_cursor: null })

  setActivePinia(createPinia())
  i18n.global.locale.value = locale
  const router = await hostedRouter({})
  const w = mount(HostedView, { global: { plugins: [i18n, router] } })
  await flushPromises()
  return w
}

describe('hosted multi-platform helpers', () => {
  it('formats non-Anthropic platform + auth type labels', () => {
    expect(nonAnthropicKindLabel('openai', 'oauth')).toBe('Codex OAuth')
    expect(nonAnthropicKindLabel('antigravity', 'oauth')).toBe('Antigravity OAuth')
    expect(nonAnthropicKindLabel('grok', 'oauth')).toBe('Grok OAuth')
    expect(nonAnthropicKindLabel('grok', null)).toBe('Grok')
    expect(nonAnthropicKindLabel(null, 'oauth')).toBe('')
  })

  it('chooses collapsed statement window keys by platform', () => {
    expect(rowLimitWindowKeys('anthropic', [])).toEqual(['five_hour', 'seven_day'])
    expect(rowLimitWindowKeys('openai', [])).toEqual(['five_hour', 'seven_day'])
    expect(rowLimitWindowKeys('grok', [])).toEqual(['grok_quota'])
    expect(rowLimitWindowKeys('grok', [{ key: 'grok_daily' }])).toEqual(['grok_daily'])
    expect(rowLimitWindowKeys('grok', [{ key: 'grok_weekly' }])).toEqual(['grok_weekly'])
    expect(rowLimitWindowKeys('grok', [{ key: 'grok_monthly' }])).toEqual(['grok_monthly'])
    expect(rowLimitWindowKeys('grok', [{ key: 'grok_quota' }])).toEqual(['grok_quota'])
    expect(rowLimitWindowKeys('antigravity', [])).toEqual(['agy_gemini_weekly', 'agy_3p_weekly'])
    expect(rowLimitWindowKeys('antigravity', [{ key: 'agy_gemini_5h' }, { key: 'agy_3p_weekly' }])).toEqual([
      'agy_gemini_5h',
      'agy_3p_weekly'
    ])
  })
})

describe('HostedView multi-platform accounts', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('renders platform badges, platform kind lines, quota windows, and clean market state without error banners', async () => {
    const agy = makeAccount({
      account_id: 20,
      display_name: '托管号 #20',
      upstream_email: 'agy@example.com',
      platform: 'antigravity',
      type: 'oauth',
      windows: [
        { key: 'agy_gemini_5h', utilization: 15, resets_at: '2026-11-19T05:00:00Z', expired: false, used_cost_usd: null, estimated_capacity_usd: null, estimate_sampled_at: null },
        { key: 'agy_gemini_weekly', utilization: 40, resets_at: '2026-11-26T00:00:00Z', expired: false, used_cost_usd: null, estimated_capacity_usd: null, estimate_sampled_at: null },
        { key: 'agy_3p_5h', utilization: 10, resets_at: '2026-11-19T05:00:00Z', expired: false, used_cost_usd: null, estimated_capacity_usd: null, estimate_sampled_at: null },
        { key: 'agy_3p_weekly', utilization: 65, resets_at: '2026-11-26T00:00:00Z', expired: false, used_cost_usd: null, estimated_capacity_usd: null, estimate_sampled_at: null }
      ]
    })
    const grok = makeAccount({
      account_id: 21,
      display_name: '托管号 #21',
      upstream_email: 'grok@example.com',
      platform: 'grok',
      type: 'oauth',
      windows: [
        { key: 'grok_weekly', utilization: 38, resets_at: '2026-11-26T00:00:00Z', expired: false, used_cost_usd: null, estimated_capacity_usd: null, estimate_sampled_at: null }
      ]
    })

    const w = await mountHosted([agy, grok], 'zh')

    // No error alerts for non-Anthropic market views.
    expect(w.find('[data-testid=market-error-20]').exists()).toBe(false)
    expect(w.find('[data-testid=market-error-21]').exists()).toBe(false)

    const agyCard = w.get('[data-testid=hosted-account-20]')
    expect(agyCard.get('[data-testid=hosted-platform]').text()).toBe('AGY')
    expect(agyCard.get('[data-testid=hosted-kind]').text()).toBe('Antigravity OAuth')
    expect(agyCard.get('[data-testid=hosted-window-agy_gemini_5h]').text()).toContain('Gemini 5 小时')
    expect(agyCard.get('[data-testid=hosted-window-agy_gemini_weekly]').text()).toContain('Gemini 7 天')
    expect(agyCard.get('[data-testid=hosted-window-agy_3p_5h]').text()).toContain('Claude/GPT 5 小时')
    expect(agyCard.get('[data-testid=hosted-window-agy_3p_weekly]').text()).toContain('Claude/GPT 7 天')
    expect(agyCard.get('[data-testid=market-not-granted]').text()).toBe('只支持 Claude 号')

    const grokCard = w.get('[data-testid=hosted-account-21]')
    expect(grokCard.get('[data-testid=hosted-platform]').text()).toBe('Grok')
    expect(grokCard.get('[data-testid=hosted-kind]').text()).toBe('Grok OAuth')
    expect(grokCard.get('[data-testid=hosted-window-grok_weekly]').text()).toContain('Grok 每周')
    expect(grokCard.get('[data-testid=hosted-window-grok_weekly]').text()).toContain('38%')
    expect(grokCard.get('[data-testid=market-not-granted]').text()).toBe('只支持 Claude 号')
  })

  it('shows platform-appropriate collapsed statement lines when 3+ accounts fold', async () => {
    const accounts: OwnedAccount[] = [
      makeAccount({
        account_id: 30,
        platform: 'openai',
        type: 'oauth',
        windows: [
          { key: 'five_hour', utilization: 25, resets_at: null, expired: false, used_cost_usd: null, estimated_capacity_usd: null, estimate_sampled_at: null },
          { key: 'seven_day', utilization: 50, resets_at: null, expired: false, used_cost_usd: null, estimated_capacity_usd: null, estimate_sampled_at: null }
        ]
      }),
      makeAccount({
        account_id: 31,
        platform: 'antigravity',
        type: 'oauth',
        windows: [
          { key: 'agy_gemini_weekly', utilization: 40, resets_at: null, expired: false, used_cost_usd: null, estimated_capacity_usd: null, estimate_sampled_at: null },
          { key: 'agy_3p_weekly', utilization: 65, resets_at: null, expired: false, used_cost_usd: null, estimated_capacity_usd: null, estimate_sampled_at: null }
        ]
      }),
      makeAccount({
        account_id: 32,
        platform: 'grok',
        type: 'oauth',
        windows: [
          { key: 'grok_weekly', utilization: 70, resets_at: null, expired: false, used_cost_usd: null, estimated_capacity_usd: null, estimate_sampled_at: null }
        ]
      })
    ]

    const w = await mountHosted(accounts, 'en')
    expect(w.get('[data-testid=hosted-account-30] [data-testid=hosted-platform]').text()).toBe('Codex')
    expect(w.get('[data-testid=hosted-account-30] [data-testid=hosted-row-limits]').text()).toBe('5 hours 25% · 7 days 50%')
    expect(w.get('[data-testid=hosted-account-31] [data-testid=hosted-platform]').text()).toBe('AGY')
    expect(w.get('[data-testid=hosted-account-31] [data-testid=hosted-row-limits]').text()).toBe('Gemini 7d 40% · Claude/GPT 7d 65%')
    expect(w.get('[data-testid=hosted-account-32] [data-testid=hosted-platform]').text()).toBe('Grok')
    expect(w.get('[data-testid=hosted-account-32] [data-testid=hosted-row-limits]').text()).toBe('Grok weekly 70%')
  })

  it('renders Grok daily, weekly, monthly, and generic quota windows accurately in folded and open cards', async () => {
    const accounts: OwnedAccount[] = [
      makeAccount({
        account_id: 40,
        platform: 'grok',
        type: 'oauth',
        windows: [{ key: 'grok_daily', utilization: 12, resets_at: null, expired: false, used_cost_usd: null, estimated_capacity_usd: null, estimate_sampled_at: null }]
      }),
      makeAccount({
        account_id: 41,
        platform: 'grok',
        type: 'oauth',
        windows: [{ key: 'grok_monthly', utilization: 55, resets_at: null, expired: false, used_cost_usd: null, estimated_capacity_usd: null, estimate_sampled_at: null }]
      }),
      makeAccount({
        account_id: 42,
        platform: 'grok',
        type: 'oauth',
        windows: [{ key: 'grok_quota', utilization: 80, resets_at: null, expired: false, used_cost_usd: null, estimated_capacity_usd: null, estimate_sampled_at: null }]
      }),
      makeAccount({
        account_id: 43,
        platform: 'grok',
        type: 'oauth',
        windows: []
      })
    ]

    const w = await mountHosted(accounts, 'zh')
    expect(w.get('[data-testid=hosted-account-40] [data-testid=hosted-row-limits]').text()).toBe('Grok 每日 12%')
    expect(w.get('[data-testid=hosted-account-41] [data-testid=hosted-row-limits]').text()).toBe('Grok 每月 55%')
    expect(w.get('[data-testid=hosted-account-42] [data-testid=hosted-row-limits]').text()).toBe('Grok 额度 80%')
    expect(w.get('[data-testid=hosted-account-43] [data-testid=hosted-row-limits]').text()).toBe('Grok 额度 —')
  })
})
