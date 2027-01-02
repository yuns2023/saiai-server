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

async function mountHosted(
  accounts: OwnedAccount[],
  locale: 'zh' | 'en' = 'zh',
  views?: Record<number, OwnerMarketView>
) {
  hosted.listOwnedAccounts.mockResolvedValue(accounts)
  hosted.listOwnedAccountUsage.mockResolvedValue({ items: [], next_cursor: null })
  hosted.selfOnboardConfig.mockRejectedValue({ status: 404 })
  hosted.listApplications.mockRejectedValue({ status: 404 })
  market.getListing.mockImplementation(async (id: number) => views?.[id] ?? makeNonAnthropicMarketView(id))
  market.earnings.mockResolvedValue(ZERO_EARNINGS)
  market.entries.mockResolvedValue({ items: [], next_cursor: null })

  setActivePinia(createPinia())
  i18n.global.locale.value = locale
  const router = await hostedRouter({})
  const w = mount(HostedView, { global: { plugins: [i18n, router] }, attachTo: document.body })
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
    HTMLDialogElement.prototype.showModal ??= function (this: HTMLDialogElement) {
      this.open = true
    }
    HTMLDialogElement.prototype.close ??= function (this: HTMLDialogElement) {
      this.open = false
    }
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
    expect(agyCard.get('[data-testid=market-not-granted]').text()).toBe('当前平台暂不支持共享')

    const grokCard = w.get('[data-testid=hosted-account-21]')
    expect(grokCard.get('[data-testid=hosted-platform]').text()).toBe('Grok')
    expect(grokCard.get('[data-testid=hosted-kind]').text()).toBe('Grok OAuth')
    expect(grokCard.get('[data-testid=hosted-window-grok_weekly]').text()).toContain('Grok 每周')
    expect(grokCard.get('[data-testid=hosted-window-grok_weekly]').text()).toContain('38%')
    expect(grokCard.get('[data-testid=market-not-granted]').text()).toBe('当前平台暂不支持共享')
  })

  it('supports Codex, Antigravity, and Grok sharing toggle, ask pricing, plan labels, and folded row summaries', async () => {
    const codexAcc = makeAccount({
      account_id: 50,
      application_name: 'My Codex',
      platform: 'openai',
      type: 'oauth',
      market_status: 'unlisted',
      market_plan: 'codex_pro',
      last_7d: { ...ZERO_SUMMARY, owner_earning: '1.25' }
    })
    const agyAcc = makeAccount({
      account_id: 51,
      application_name: 'My AGY',
      platform: 'antigravity',
      type: 'oauth',
      market_status: 'listed',
      market_plan: 'agy_ultra',
      last_7d: { ...ZERO_SUMMARY, owner_earning: '2.50' }
    })
    const grokAcc = makeAccount({
      account_id: 52,
      application_name: 'My Grok',
      platform: 'grok',
      type: 'oauth',
      market_status: 'listed',
      market_plan: 'grok_heavy',
      last_7d: { ...ZERO_SUMMARY, owner_earning: '0.80' }
    })

    const codexView: OwnerMarketView = {
      account_id: 50,
      market_enabled: true,
      status: 'unlisted',
      selected_group_id: null,
      version: 1,
      plan: 'codex_pro',
      mode: 'self_use',
      cooldown_hours: 24,
      next_switch_at: null,
      allowed_tiers: [
        { group_id: 91, name: 'Codex Ask', rate_multiplier: 1, available: true, admin_member: false, pricing: 'ask', ask_min: '0.1000', ask_max: '0.4000', ask_step: '0.0200' }
      ],
      unavailable_reasons: [],
      can_list: true,
      can_unlist: false,
      upstream_windows: [],
      free_pricing_enabled: true,
      owner_share_rate: '0.8000'
    }
    const agyView: OwnerMarketView = {
      account_id: 51,
      market_enabled: true,
      status: 'listed',
      selected_group_id: 92,
      version: 3,
      plan: 'agy_ultra',
      mode: 'shared',
      cooldown_hours: 24,
      next_switch_at: null,
      allowed_tiers: [
        { group_id: 92, name: 'AGY Ask', rate_multiplier: 1, available: true, admin_member: false, pricing: 'ask', ask_min: '0.1500', ask_max: '0.5000', ask_step: '0.0500' }
      ],
      unavailable_reasons: [],
      can_list: false,
      can_unlist: true,
      upstream_windows: [],
      free_pricing_enabled: true,
      ask_rate: '0.2500',
      owner_share_rate: '0.8000',
      ask_rank: 1,
      ask_rank_total: 4
    }
    const grokView: OwnerMarketView = {
      account_id: 52,
      market_enabled: true,
      status: 'listed',
      selected_group_id: 93,
      version: 2,
      plan: 'grok_heavy',
      mode: 'shared',
      cooldown_hours: 24,
      next_switch_at: null,
      allowed_tiers: [
        { group_id: 93, name: 'Grok Fixed', rate_multiplier: 1.5, available: true, admin_member: false, pricing: 'fixed' }
      ],
      unavailable_reasons: [],
      can_list: false,
      can_unlist: true,
      upstream_windows: [],
      free_pricing_enabled: true,
      owner_share_rate: '0.8000'
    }

    const w = await mountHosted([codexAcc, agyAcc, grokAcc], 'zh', { 50: codexView, 51: agyView, 52: grokView })

    // Folded statement lines show clean selling plans, prices, and earnings for all 3 platforms
    expect(w.get('[data-testid=hosted-account-50] [data-testid=hosted-row-mode]').text()).toBe('自用')
    expect(w.get('[data-testid=hosted-account-51] [data-testid=hosted-row-mode]').text()).toBe('共享中')
    expect(w.get('[data-testid=hosted-account-51] [data-testid=hosted-row-plan]').text()).toBe('Antigravity Ultra 套餐')
    expect(w.get('[data-testid=hosted-account-51] [data-testid=hosted-row-price]').text()).toBe('官方价的 25%')
    expect(w.get('[data-testid=hosted-account-52] [data-testid=hosted-row-plan]').text()).toBe('Grok Heavy 套餐')
    expect(w.get('[data-testid=hosted-account-52] [data-testid=hosted-row-price]').text()).toBe('官方价的 150%')

    // Unfold Codex card and share into ask tier with ask_rate 0.24
    await w.get('[data-testid=hosted-row-toggle-50]').trigger('click')
    const codexCard = w.get('[data-testid=hosted-account-50]')
    expect(codexCard.get('[data-testid=hosted-kind]').text()).toBe('Codex OAuth · 在 Codex Pro 套餐出售')

    await codexCard.get('[data-testid=market-share]').trigger('click')
    await codexCard.get('[data-testid=market-ask-input]').setValue('0.24')
    expect(codexCard.get('[data-testid=market-ask-percent]').text()).toBe('= 官方价的 24%')

    market.setListing.mockResolvedValueOnce({
      ...codexView,
      status: 'listed',
      mode: 'shared',
      selected_group_id: 91,
      version: 2,
      can_list: false,
      can_unlist: true,
      ask_rate: '0.2400',
      ask_rank: 2,
      ask_rank_total: 5
    })
    await codexCard.get('dialog .btn-primary').trigger('click')
    await flushPromises()

    expect(market.setListing).toHaveBeenCalledWith(50, { listed: true, group_id: 91, ask_rate: '0.24' })
    expect(codexCard.get('[data-testid=market-state]').text()).toBe('共享中')
    expect(codexCard.get('[data-testid=market-ask-rate]').text()).toBe('官方价的 24%')
    expect(codexCard.get('[data-testid=market-rank]').text()).toContain('第 2')
  })

  it('renders not_oauth, missing_platform_marker reasons and GROUP_PLATFORM_NOT_AVAILABLE refusal cleanly', async () => {
    const codexApiKey = makeAccount({ account_id: 60, platform: 'openai', type: 'apikey', market_status: 'unlisted', market_plan: 'codex_plus' })
    const agyUnmarked = makeAccount({ account_id: 61, platform: 'antigravity', type: 'oauth', market_status: 'unlisted', market_plan: 'agy_pro' })

    const codexView: OwnerMarketView = {
      account_id: 60,
      market_enabled: true,
      status: 'unlisted',
      selected_group_id: null,
      version: 1,
      plan: 'codex_plus',
      mode: 'self_use',
      cooldown_hours: 24,
      next_switch_at: null,
      allowed_tiers: [{ group_id: 94, name: 'Codex Plus', rate_multiplier: 1, available: true, admin_member: false }],
      unavailable_reasons: ['not_oauth'],
      can_list: false,
      can_unlist: false,
      upstream_windows: []
    }
    const agyView: OwnerMarketView = {
      account_id: 61,
      market_enabled: true,
      status: 'unlisted',
      selected_group_id: null,
      version: 1,
      plan: 'agy_pro',
      mode: 'self_use',
      cooldown_hours: 24,
      next_switch_at: null,
      allowed_tiers: [{ group_id: 95, name: 'AGY Pro', rate_multiplier: 1.2, available: true, admin_member: false }],
      unavailable_reasons: ['missing_platform_marker'],
      can_list: false,
      can_unlist: false,
      upstream_windows: []
    }

    const w = await mountHosted([codexApiKey, agyUnmarked], 'zh', { 60: codexView, 61: agyView })
    expect(w.get('[data-testid=market-60] [data-testid=market-reasons]').text()).toContain('只支持 OAuth 授权的账号共享。')
    expect(w.get('[data-testid=market-61] [data-testid=market-reasons]').text()).toContain('这个号的授权信息需要更新，暂不能共享。')
    w.unmount()

    // GROUP_PLATFORM_NOT_AVAILABLE refusal when platform visibility switch turns off mid-action
    const grokAcc = makeAccount({ account_id: 62, platform: 'grok', type: 'oauth', market_status: 'unlisted', market_plan: 'grok_pro' })
    const grokView: OwnerMarketView = {
      account_id: 62,
      market_enabled: true,
      status: 'unlisted',
      selected_group_id: null,
      version: 1,
      plan: 'grok_pro',
      mode: 'self_use',
      cooldown_hours: 24,
      next_switch_at: null,
      allowed_tiers: [{ group_id: 96, name: 'Grok Pro', rate_multiplier: 1.2, available: true, admin_member: false }],
      unavailable_reasons: [],
      can_list: true,
      can_unlist: false,
      upstream_windows: []
    }
    const w2 = await mountHosted([grokAcc], 'zh', { 62: grokView })
    market.setListing.mockRejectedValueOnce({ status: 400, reason: 'GROUP_PLATFORM_NOT_AVAILABLE', message: 'platform hidden' })
    await w2.get('[data-testid=market-62] [data-testid=market-share]').trigger('click')
    await w2.get('[data-testid=market-62] dialog .btn-primary').trigger('click')
    await flushPromises()
    expect(w2.get('[data-testid=market-62] [data-testid=market-error]').text()).toBe('该平台暂未开放，暂时不能开始共享。')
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

  it('shows hosted_plan_kind on non-Anthropic cards and platform badges + all-platform plan kinds on applications', async () => {
    const codexWithKind = makeAccount({
      account_id: 70,
      application_name: 'Codex Plus 号',
      platform: 'openai',
      type: 'oauth',
      hosted_plan_kind: 'codex_plus',
      market_plan: 'codex_plus',
      market_status: 'unlisted'
    })
    const grokWithKind = makeAccount({
      account_id: 71,
      application_name: 'Grok Heavy 号',
      platform: 'grok',
      type: 'oauth',
      hosted_plan_kind: 'grok_heavy',
      market_plan: null,
      market_status: null
    })

    hosted.listOwnedAccounts.mockResolvedValue([codexWithKind, grokWithKind])
    hosted.listOwnedAccountUsage.mockResolvedValue({ items: [], next_cursor: null })
    hosted.selfOnboardConfig.mockResolvedValue({
      enabled: true,
      exchange_proxy_configured: true,
      max_pending: 3,
      auto_approve_enabled: false,
      fee_rate: 0.01,
      platforms: ['anthropic', 'openai', 'antigravity', 'grok']
    })
    hosted.listApplications.mockResolvedValue([
      {
        id: 101,
        status: 'pending',
        display_name: '我的 Codex',
        platform: 'openai',
        plan_kind: 'codex_team',
        upstream_email: 'codex@example.com',
        proxy_display: 'socks5h://p.example.com:1080',
        reject_reason: '',
        account_id: null,
        created_at: '2026-11-19T02:00:00Z',
        reviewed_at: null
      },
      {
        id: 102,
        status: 'pending',
        display_name: '我的 AGY',
        platform: 'antigravity',
        plan_kind: 'agy_pro',
        upstream_email: 'agy@example.com',
        proxy_display: '',
        reject_reason: '',
        account_id: null,
        created_at: '2026-11-19T01:00:00Z',
        reviewed_at: null
      },
      {
        id: 103,
        status: 'pending',
        display_name: '我的 Grok',
        platform: 'grok',
        plan_kind: 'grok_heavy',
        upstream_email: 'grok@example.com',
        proxy_display: 'http://p.example.com:8080',
        reject_reason: '',
        account_id: null,
        created_at: '2026-11-19T00:00:00Z',
        reviewed_at: null
      }
    ])
    market.getListing.mockImplementation(async (id: number) => makeNonAnthropicMarketView(id))
    market.earnings.mockResolvedValue(ZERO_EARNINGS)
    market.entries.mockResolvedValue({ items: [], next_cursor: null })

    setActivePinia(createPinia())
    i18n.global.locale.value = 'zh'
    const router = await hostedRouter({})
    const w = mount(HostedView, { global: { plugins: [i18n, router] }, attachTo: document.body })
    await flushPromises()

    expect(w.get('[data-testid=hosted-account-70] [data-testid=hosted-kind]').text()).toBe('Codex Plus 订阅')
    expect(w.get('[data-testid=hosted-account-71] [data-testid=hosted-kind]').text()).toBe('Grok Heavy 订阅')

    await w.get('[data-testid=hosted-tab-add]').trigger('click')
    await flushPromises()

    expect(w.get('[data-testid=app-101] [data-testid=app-platform]').text()).toBe('Codex')
    expect(w.get('[data-testid=app-101] [data-testid=app-kind]').text()).toBe('订阅类型：Codex Team')
    expect(w.get('[data-testid=app-102] [data-testid=app-platform]').text()).toBe('AGY')
    expect(w.get('[data-testid=app-102] [data-testid=app-kind]').text()).toBe('订阅类型：Antigravity Pro')
    expect(w.get('[data-testid=app-103] [data-testid=app-platform]').text()).toBe('Grok')
    expect(w.get('[data-testid=app-103] [data-testid=app-kind]').text()).toBe('订阅类型：Grok Heavy')
  })

  it('shows platform_not_available without an admin contact link when a platform is not open yet', async () => {
    const grokAcc = makeAccount({ account_id: 80, platform: 'grok', type: 'oauth' })
    const unavailableView: OwnerMarketView = {
      account_id: 80,
      market_enabled: true,
      status: 'not_configured',
      selected_group_id: null,
      version: 0,
      plan: null,
      mode: 'self_use',
      cooldown_hours: 24,
      next_switch_at: null,
      allowed_tiers: [],
      unavailable_reasons: ['not_configured', 'platform_not_available'],
      can_list: false,
      can_unlist: false,
      upstream_windows: []
    }
    const w = await mountHosted([grokAcc], 'zh', { 80: unavailableView })
    const line = w.get('[data-testid=market-80] [data-testid=market-not-granted]')
    expect(line.text()).toBe('该平台暂未开放共享')
    expect(line.text()).not.toContain('管理员')
    expect(line.find('a').exists()).toBe(false)
  })
})
