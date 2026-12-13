import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { i18n } from '@/i18n'
import type { OwnedAccount, SelfOnboardConfig } from '@/api'
import type { OwnerEarningDay, OwnerMarketView } from '@/api/market'
import type { PayoutConfig } from '@/api/payouts'

/**
 * 我的号 with 3+ accounts (folded statement lines), the attention line, blocked cards, and the 收益 panel order
 * (summary → 提现 → 按天收益 → 明细) with the 7 / 30 days switch.
 */
const hosted = vi.hoisted(() => ({
  listOwnedAccounts: vi.fn(),
  listOwnedAccountUsage: vi.fn(),
  selfOnboardConfig: vi.fn(),
  listApplications: vi.fn(),
  cancelApplication: vi.fn(),
  setOwnerState: vi.fn(),
  createAuthUrl: vi.fn(),
  submitApplication: vi.fn()
}))
const market = vi.hoisted(() => ({
  getListing: vi.fn(),
  setListing: vi.fn(),
  earnings: vi.fn(),
  entries: vi.fn(),
  daily: vi.fn(),
  convert: vi.fn()
}))
const payouts = vi.hoisted(() => ({ config: vi.fn(), destinations: vi.fn(), list: vi.fn() }))
// The share / 改价 dialogs read my groups for the tier's model multipliers (none here).
const groupsMock = vi.hoisted(() => ({ available: vi.fn(async () => [] as unknown[]), rates: vi.fn(async () => ({})) }))
vi.mock('@/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api')>()
  return { ...actual, hostedApi: hosted, groupsApi: groupsMock }
})
vi.mock('@/api/payouts', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api/payouts')>()
  return { ...actual, payoutsApi: { ...actual.payoutsApi, ...payouts } }
})
vi.mock('@/api/market', () => ({ marketApi: market }))

import HostedView from '../HostedView.vue'
import HostedOnboard from '@/components/HostedOnboard.vue'
import { hostedRouter } from './hostedTestRouter'

const ON: SelfOnboardConfig = { enabled: true, exchange_proxy_configured: true, max_pending: 3, auto_approve_enabled: false }

function account(over: Partial<OwnedAccount> = {}): OwnedAccount {
  const s = { self_requests: 0, self_standard_cost: 0, self_service_fee: 0, others_requests: 40, others_standard_cost: 5.5, owner_earning: '0.42' }
  return {
    account_id: 12,
    current: true,
    display_name: 'x',
    platform: 'anthropic',
    type: 'setup-token',
    status: 'available',
    updated_at: '2026-12-01T10:00:00Z',
    stale: false,
    windows: [{ key: 'five_hour', utilization: 42, resets_at: null, expired: false, used_cost_usd: null, estimated_capacity_usd: null, estimate_sampled_at: null }],
    last_24h: s,
    last_7d: s,
    owner_paused: false,
    withdraw_requested: false,
    application_name: null,
    upstream_email: null,
    market_status: 'listed',
    claude_plan_kind: 'max',
    market_plan: 'max',
    ...over
  }
}

const ASK_TIER = { group_id: 7, name: 'Max', rate_multiplier: 1, available: true, admin_member: false, pricing: 'ask', ask_min: '0.0300', ask_max: '0.3000', ask_step: '0.0100' }

function shared(id: number, over: Partial<OwnerMarketView> = {}): OwnerMarketView {
  return {
    account_id: id,
    market_enabled: true,
    status: 'listed',
    selected_group_id: 7,
    version: 3,
    plan: 'max',
    mode: 'shared',
    cooldown_hours: 24,
    next_switch_at: null,
    allowed_tiers: [ASK_TIER],
    unavailable_reasons: [],
    can_list: false,
    can_unlist: true,
    upstream_windows: [],
    ask_rate: '0.0400',
    next_ask_change_at: null,
    free_pricing_enabled: true,
    owner_share_rate: '0.8000',
    ask_rank: 2,
    ask_rank_total: 5,
    ...over
  }
}

function selfUse(id: number, over: Partial<OwnerMarketView> = {}): OwnerMarketView {
  return shared(id, { status: 'unlisted', mode: 'self_use', selected_group_id: null, can_list: true, can_unlist: false, ask_rate: null, ask_rank: null, ask_rank_total: null, ...over })
}

let router: Awaited<ReturnType<typeof hostedRouter>>

async function mountView(opts: { accounts: OwnedAccount[]; views?: Record<number, OwnerMarketView>; query?: Record<string, string>; locale?: 'zh' | 'en' }) {
  hosted.listOwnedAccounts.mockResolvedValue(opts.accounts)
  hosted.listApplications.mockResolvedValue([])
  hosted.selfOnboardConfig.mockResolvedValue(ON)
  hosted.listOwnedAccountUsage.mockResolvedValue({ items: [], next_cursor: null })
  market.getListing.mockImplementation((id: number) => Promise.resolve(opts.views?.[id] ?? shared(id)))
  market.earnings.mockResolvedValue({ frozen: '11.8195', available: '23.4012', converted_total: '40', min_convert: '1', as_of: '2026-12-01T10:00:00Z', payout_total: '0' })
  market.entries.mockResolvedValue({ items: [], next_cursor: null })
  market.daily.mockResolvedValue({ as_of: '2026-12-01T10:00:00Z', items: [] })
  setActivePinia(createPinia())
  i18n.global.locale.value = opts.locale ?? 'zh'
  router = await hostedRouter(opts.query ?? {})
  const w = mount(HostedView, { global: { plugins: [i18n, router] }, attachTo: document.body })
  await flushPromises()
  return w
}

const three = () => [account({ account_id: 12, application_name: 'A' }), account({ account_id: 13, application_name: 'B' }), account({ account_id: 14, application_name: 'C' })]
const toggle = (w: ReturnType<typeof mount>, id: number) => w.get(`[data-testid=hosted-row-toggle-${id}]`)
const body = (w: ReturnType<typeof mount>, id: number) => w.get(`[data-testid=hosted-card-body-${id}]`)

enableAutoUnmount(afterEach)

describe('HostedView owner rows and panels', () => {
  beforeEach(() => {
    for (const f of [...Object.values(hosted), ...Object.values(market), ...Object.values(payouts)]) f.mockReset()
    const none = () => Promise.reject({ status: 404, message: 'not found' })
    payouts.config.mockImplementation(none)
    payouts.destinations.mockImplementation(none)
    payouts.list.mockImplementation(none)
    HTMLDialogElement.prototype.showModal ??= function (this: HTMLDialogElement) {
      this.open = true
    }
    HTMLDialogElement.prototype.close ??= function (this: HTMLDialogElement) {
      this.open = false
    }
  })
  afterEach(() => {
    vi.useRealTimers()
    i18n.global.locale.value = 'zh'
  })

  describe('folded statement lines', () => {
    it('1–2 accounts stay open (no toggles); 3 or more fold into lines that unfold', async () => {
      const two = await mountView({ accounts: three().slice(0, 2) })
      expect(two.find('[data-testid^=hosted-row-toggle-]').exists()).toBe(false)
      expect(body(two, 12).isVisible()).toBe(true)
      expect(two.find('[data-testid=market-12]').exists()).toBe(true)
      two.unmount()

      const w = await mountView({ accounts: three() })
      for (const id of [12, 13, 14]) {
        expect(toggle(w, id).attributes('aria-expanded')).toBe('false')
        expect(toggle(w, id).attributes('aria-controls')).toBe(`hosted-card-body-${id}`)
        expect(body(w, id).isVisible()).toBe(false)
      }
      // No 更多 menu on a folded line (the line is one button).
      expect(w.find('[data-testid=hosted-more-12]').exists()).toBe(false)
      await toggle(w, 13).trigger('click')
      expect(toggle(w, 13).attributes('aria-expanded')).toBe('true')
      expect(body(w, 13).isVisible()).toBe(true)
      expect(w.find('[data-testid=hosted-more-13]').exists()).toBe(true)
      expect(body(w, 12).isVisible()).toBe(false)
      await toggle(w, 13).trigger('click')
      expect(body(w, 13).isVisible()).toBe(false)
    })

    it('a line says name, state, the 套餐 it sells under, price as a percent, 5 小时 / 7 天, the 7-day earning; unknowns read "—"', async () => {
      const accounts = [
        account({ account_id: 12, application_name: 'A', windows: [...account().windows, { key: 'seven_day', utilization: 80, resets_at: null, expired: false, used_cost_usd: null, estimated_capacity_usd: null, estimate_sampled_at: null }] }),
        // No 7-day window from the server, no earning: "—", never 0.
        // The list has no plan yet; the sharing view says pro: the line follows the view (same source as 共享中).
        account({ account_id: 13, application_name: 'B', market_plan: null, last_7d: { self_requests: 0, self_standard_cost: 0, others_requests: 0, others_standard_cost: 0 } }),
        // Never shared: no earning on its line; self use with no price.
        account({ account_id: 14, application_name: 'C', market_status: null, last_7d: { self_requests: 0, self_standard_cost: 0, others_requests: 0, others_standard_cost: 0, owner_earning: '0' } })
      ]
      const w = await mountView({ accounts, views: { 12: shared(12), 13: shared(13, { plan: 'pro' }), 14: selfUse(14) } })
      const line = (id: number) => toggle(w, id)
      expect(line(12).get('[data-testid=hosted-title]').text()).toBe('A')
      expect(line(13).get('[data-testid=hosted-row-plan]').text()).toBe('在 Pro/Standard 套餐出售')
      expect(line(12).get('[data-testid=hosted-status]').text()).toBe('正常')
      expect(line(12).get('[data-testid=hosted-row-mode]').text()).toBe('共享中')
      expect(line(12).get('[data-testid=hosted-row-plan]').text()).toBe('在 Max/Premium 套餐出售')
      expect(line(12).get('[data-testid=hosted-row-price]').text()).toBe('官方价的 4%')
      expect(line(12).get('[data-testid=hosted-row-limits]').text()).toBe('5 小时 42% · 7 天 80%')
      expect(line(12).get('[data-testid=hosted-row-earning]').text()).toBe('近 7 天赚 $0.42')
      expect(line(13).get('[data-testid=hosted-row-limits]').text()).toBe('5 小时 42% · 7 天 —')
      expect(line(13).get('[data-testid=hosted-row-earning]').text()).toBe('近 7 天赚 —')
      expect(line(14).get('[data-testid=hosted-row-mode]').text()).toBe('自用')
      expect(line(14).find('[data-testid=hosted-row-price]').exists()).toBe(false)
      expect(line(14).find('[data-testid=hosted-row-plan]').exists()).toBe(false)
      expect(line(14).find('[data-testid=hosted-row-earning]').exists()).toBe(false)
      expect(w.text()).not.toContain('$0.42 ')
    })

    it('a fixed-price share says its price too (the tier rate as a percent), on the line and the open card; unreadable reads "—"', async () => {
      const fixed = { group_id: 4, name: 'T2-Max', rate_multiplier: 1.6, available: true, admin_member: false, pricing: 'fixed' }
      const w = await mountView({
        accounts: three(),
        views: {
          12: shared(12, { allowed_tiers: [fixed], selected_group_id: 4, ask_rate: null, ask_rank: null, ask_rank_total: null }),
          // Own-price listing without its price, and a listing whose tier is gone: unknown, never hidden.
          13: shared(13, { ask_rate: null }),
          14: shared(14, { allowed_tiers: [], ask_rate: null })
        }
      })
      expect(toggle(w, 12).get('[data-testid=hosted-row-price]').text()).toBe('官方价的 160%')
      expect(toggle(w, 13).get('[data-testid=hosted-row-price]').text()).toBe('官方价的 —')
      expect(toggle(w, 14).get('[data-testid=hosted-row-price]').text()).toBe('官方价的 —')
      await toggle(w, 12).trigger('click')
      expect(w.get('[data-testid=market-12] [data-testid=market-current-tier]').text()).toBe('出售方式：T2-Max · 官方价的 160%')
      // The tier is gone from the plan: the open card says the price is unknown too, like the line.
      await toggle(w, 14).trigger('click')
      expect(w.get('[data-testid=market-14] [data-testid=market-current-tier]').text()).toBe('出售方式：#7 · 官方价的 —')
    })

    it('unfolded state is kept by account id across a re-read that reorders the list; a gone account drops it; a new one comes folded', async () => {
      const w = await mountView({ accounts: three() })
      await toggle(w, 14).trigger('click')
      const { useHostedStore } = await import('@/stores/hosted')
      const store = useHostedStore()
      // Re-read: reordered.
      hosted.listOwnedAccounts.mockResolvedValue([...three()].reverse())
      await store.reload()
      await flushPromises()
      expect(w.findAll('[data-testid^=hosted-row-toggle-]').map((b) => b.attributes('data-testid'))).toEqual(['hosted-row-toggle-14', 'hosted-row-toggle-13', 'hosted-row-toggle-12'])
      expect(toggle(w, 14).attributes('aria-expanded')).toBe('true')
      expect(toggle(w, 12).attributes('aria-expanded')).toBe('false')
      // 14 goes away, a new 15 comes: 15 folded; when 14 comes back it is folded too (its state was dropped).
      hosted.listOwnedAccounts.mockResolvedValue([...three().slice(0, 2), account({ account_id: 15, application_name: 'D' })])
      await store.reload()
      await flushPromises()
      expect(toggle(w, 15).attributes('aria-expanded')).toBe('false')
      hosted.listOwnedAccounts.mockResolvedValue([...three(), account({ account_id: 15, application_name: 'D' })])
      await store.reload()
      await flushPromises()
      expect(toggle(w, 14).attributes('aria-expanded')).toBe('false')
    })

    it('a write re-reads the list and the folded line follows it (no copy of its own)', async () => {
      const w = await mountView({ accounts: three() })
      await toggle(w, 12).trigger('click')
      hosted.setOwnerState.mockResolvedValueOnce({ id: 12, owner_paused: true, withdraw_requested: false })
      hosted.listOwnedAccounts.mockResolvedValue([account({ account_id: 12, application_name: 'A', owner_paused: true }), ...three().slice(1)])
      market.getListing.mockImplementation((id: number) => Promise.resolve(id === 12 ? shared(12, { unavailable_reasons: ['owner_paused'] }) : shared(id)))
      await w.get('[data-testid=hosted-more-12]').trigger('click')
      await flushPromises()
      await w.get('[data-testid=hosted-pause]').trigger('click')
      await flushPromises()
      await toggle(w, 12).trigger('click')
      expect(toggle(w, 12).attributes('aria-expanded')).toBe('false')
      expect(toggle(w, 12).get('[data-testid=hosted-owner-paused]').text()).toBe('你已暂停')
      // Folded rows never read anything themselves: one listing read per account per change, from the page.
      expect(market.getListing.mock.calls.every((c) => typeof c[0] === 'number')).toBe(true)
    })

    it('a status or window key this page has no label for never shows raw, on the line either', async () => {
      const w = await mountView({
        accounts: [
          account({ account_id: 12, status: 'brand_new_state' as OwnedAccount['status'], windows: [{ key: 'weird_window', utilization: 5, resets_at: null, expired: false, used_cost_usd: null, estimated_capacity_usd: null, estimate_sampled_at: null }] }),
          ...three().slice(1)
        ]
      })
      expect(toggle(w, 12).get('[data-testid=hosted-status]').text()).toBe('其他状态')
      expect(w.text()).not.toContain('brand_new_state')
      expect(w.text()).not.toContain('weird_window')
    })
  })

  describe('attention', () => {
    const accounts = () => [
      account({ account_id: 12, application_name: 'A' }),
      account({ account_id: 13, application_name: 'B', status: 'needs_attention' }),
      account({ account_id: 14, application_name: 'C', status: 'needs_attention' }),
      account({ account_id: 9, current: false, status: 'needs_attention', application_name: 'old' })
    ]

    it('a line on top counts the current accounts that need attention and moves to the first one (unfolded, focused)', async () => {
      const w = await mountView({ accounts: accounts(), views: { 13: selfUse(13, { unavailable_reasons: ['account_inactive'] }), 14: selfUse(14) } })
      const line = w.get('[data-testid=hosted-attention-line]')
      expect(line.text()).toBe('2 个号需要处理 →')
      // Before the rules line.
      const order = [...w.get('[data-testid=hosted-panel-accounts]').element.querySelectorAll('[data-testid]')].map((e) => e.getAttribute('data-testid'))
      expect(order.indexOf('hosted-attention-line')).toBeLessThan(order.indexOf('hosted-rules'))
      // Folded lines still say it.
      expect(toggle(w, 13).get('[data-testid=hosted-status]').text()).toBe('需处理')
      expect(body(w, 13).isVisible()).toBe(false)
      await line.get('button').trigger('click')
      await flushPromises()
      expect(toggle(w, 13).attributes('aria-expanded')).toBe('true')
      expect(document.activeElement).toBe(toggle(w, 13).element)
      expect(toggle(w, 14).attributes('aria-expanded')).toBe('false')
    })

    it('the card says what happened, how to get help and the #id to quote; no price form, no 共享 switch', async () => {
      const w = await mountView({ accounts: accounts(), views: { 13: selfUse(13, { unavailable_reasons: ['account_inactive'] }) } })
      await toggle(w, 13).trigger('click')
      const hint = w.get('[data-testid=hosted-account-13] [data-testid=hosted-attention-hint]')
      expect(hint.text()).toContain('这个号出了问题，现在接不了请求。')
      expect(hint.text()).toContain('#13')
      expect(hint.find('[data-testid=community-correlation]').exists()).toBe(true)
      const block = w.get('[data-testid=market-13]')
      expect(block.find('[data-testid=market-ask-input]').exists()).toBe(false)
      expect(block.find('[data-testid=market-share]').exists()).toBe(false)
      expect(block.find('[data-testid=market-ask-form]').exists()).toBe(false)
      expect(block.get('[data-testid=market-state]').text()).toBe('自用')
      // The card says it once: no "这个号当前不可用" bullet besides.
      expect(block.find('[data-testid=market-reasons]').exists()).toBe(false)
    })

    it('?focus= (the dashboard link) unfolds and moves to that account', async () => {
      const w = await mountView({ accounts: accounts(), query: { tab: 'accounts', focus: '14' } })
      await flushPromises()
      expect(toggle(w, 14).attributes('aria-expanded')).toBe('true')
      expect(document.activeElement).toBe(toggle(w, 14).element)
    })

    it('English: one account', async () => {
      const w = await mountView({ accounts: [account({ status: 'needs_attention' })], locale: 'en' })
      expect(w.get('[data-testid=hosted-attention-line]').text()).toBe('1 account needs attention →')
    })

    it('a failed list read is unknown, not "none": said with a re-read that brings the count back', async () => {
      const w = await mountView({ accounts: accounts() })
      const { useHostedStore } = await import('@/stores/hosted')
      useHostedStore().failed = true
      await flushPromises()
      expect(w.find('[data-testid=hosted-attention-line]').exists()).toBe(false)
      const unknown = w.get('[data-testid=hosted-attention-unknown]')
      expect(unknown.text()).toContain('需处理的号：—')
      const reads = hosted.listOwnedAccounts.mock.calls.length
      await unknown.get('button').trigger('click')
      await flushPromises()
      expect(hosted.listOwnedAccounts.mock.calls.length).toBeGreaterThan(reads)
      expect(w.find('[data-testid=hosted-attention-unknown]').exists()).toBe(false)
      expect(w.get('[data-testid=hosted-attention-line]').text()).toBe('2 个号需要处理 →')
    })

    it('a deep-link target whose owner moved into a control of the same card keeps that focus when the list starts folding', async () => {
      const two = [account({ account_id: 12, application_name: 'A' }), account({ account_id: 13, application_name: 'B', market_status: 'unlisted' })]
      const w = await mountView({ accounts: two, views: { 12: shared(12), 13: selfUse(13) }, query: { tab: 'accounts', focus: '13' } })
      await flushPromises()
      const input = w.get('[data-testid=market-13] [data-testid=market-share]').element as HTMLButtonElement
      input.focus()
      expect(document.activeElement).toBe(input)
      const { useHostedStore } = await import('@/stores/hosted')
      hosted.listOwnedAccounts.mockResolvedValue([...two, account({ account_id: 14, application_name: 'C' })])
      await useHostedStore().reload()
      await flushPromises()
      expect(toggle(w, 13).attributes('aria-expanded')).toBe('true')
      expect(document.activeElement).toBe(input)
    })

    it('a cached list of only past accounts with a failed re-read is unknown, not "none"', async () => {
      const w = await mountView({ accounts: [account({ account_id: 9, current: false, status: null })] })
      const { useHostedStore } = await import('@/stores/hosted')
      useHostedStore().failed = true
      await flushPromises()
      expect(w.find('[data-testid=hosted-attention-unknown]').exists()).toBe(true)
    })

    it('a current account without a status makes the count unknown (never "none")', async () => {
      const w = await mountView({ accounts: [account({ account_id: 12, status: null }), account({ account_id: 13 })] })
      expect(w.find('[data-testid=hosted-attention-line]').exists()).toBe(false)
      expect(w.find('[data-testid=hosted-attention-unknown]').exists()).toBe(true)
    })

    it('a deep link handled with 2 accounts keeps its target open when a 3rd arrives, and focus moves to its line', async () => {
      const two = [account({ account_id: 12, application_name: 'A' }), account({ account_id: 13, application_name: 'B' })]
      const w = await mountView({ accounts: two, query: { tab: 'accounts', focus: '13' } })
      await flushPromises()
      expect(document.activeElement).toBe(w.get('[data-testid=hosted-account-13]').element)
      const { useHostedStore } = await import('@/stores/hosted')
      hosted.listOwnedAccounts.mockResolvedValue([...two, account({ account_id: 14, application_name: 'C' })])
      await useHostedStore().reload()
      await flushPromises()
      expect(toggle(w, 13).attributes('aria-expanded')).toBe('true')
      expect(toggle(w, 12).attributes('aria-expanded')).toBe('false')
      expect(document.activeElement).toBe(toggle(w, 13).element)
    })

    it('no account needs attention: no line', async () => {
      const w = await mountView({ accounts: three() })
      expect(w.find('[data-testid=hosted-attention-line]').exists()).toBe(false)
    })
  })

  describe('blocked cards', () => {
    it('paused or stopping in self use: the reason once, no price form and no 共享 switch', async () => {
      const w = await mountView({
        accounts: [account({ account_id: 12, owner_paused: true, market_status: 'unlisted' }), account({ account_id: 13, withdraw_requested: true, market_status: 'unlisted' })],
        views: { 12: selfUse(12, { can_list: false, unavailable_reasons: ['owner_paused'] }), 13: selfUse(13, { can_list: false, unavailable_reasons: ['withdraw_requested'] }) }
      })
      expect(w.get('[data-testid=hosted-account-12] [data-testid=hosted-paused-hint]').text()).toBe('恢复之前不接新请求，也不能开始共享。在「更多」里恢复。')
      expect(w.get('[data-testid=hosted-account-13] [data-testid=hosted-withdraw-pending]').text()).toBe('不再接新请求，等管理员从本站移除。')
      for (const id of [12, 13]) {
        const block = w.get(`[data-testid=market-${id}]`)
        expect(block.find('[data-testid=market-ask-input]').exists()).toBe(false)
        expect(block.find('[data-testid=market-share]').exists()).toBe(false)
        expect(block.find('[data-testid=market-reasons]').exists()).toBe(false)
        expect(block.find('[data-testid=market-ask-hint]').exists()).toBe(false)
      }
      // The tags say it; no "已申请停止托管" three times.
      expect(w.get('[data-testid=hosted-account-13]').text().split('已申请停止托管').length - 1).toBe(1)
    })

    it('a shared paused account can still go back to self use', async () => {
      const w = await mountView({
        accounts: [account({ account_id: 12, owner_paused: true })],
        views: { 12: shared(12, { unavailable_reasons: ['owner_paused'] }) }
      })
      expect((w.get('[data-testid=market-self-use]').element as HTMLButtonElement).disabled).toBe(false)
      expect(w.get('[data-testid=market-mode-hint]').text()).toBe('共享中，但已暂停，当前不接新请求。')
      // No price form on a blocked card: no 改价 either.
      expect(w.find('[data-testid=market-ask-change]').exists()).toBe(false)
      expect(w.get('[data-testid=market-ask-rate]').text()).toBe('官方价的 4%')
    })

    it('a self-use account that takes requests offers 共享; the price form is in its dialog (range under the field)', async () => {
      const w = await mountView({ accounts: [account({ account_id: 12, market_status: 'unlisted' })], views: { 12: selfUse(12) } })
      expect(w.find('[data-testid=market-ask-input]').exists()).toBe(false)
      await w.get('[data-testid=market-share]').trigger('click')
      expect(w.find('[data-testid=market-ask-input]').exists()).toBe(true)
      expect(w.get('[data-testid=market-ask-range]').text()).toBe('可填 0.03–0.30，每档 0.01')
    })
  })

  describe('usage grid', () => {
    it('shared with no own use: no 自用 column; never shared: no 买家 column; one line per cell', async () => {
      const w = await mountView({
        accounts: [account({ account_id: 12 }), account({ account_id: 13, market_status: null, last_24h: { self_requests: 2, self_standard_cost: 1, self_service_fee: 0.1, others_requests: 0, others_standard_cost: 0, owner_earning: '0' }, last_7d: { self_requests: 2, self_standard_cost: 1, self_service_fee: 0.1, others_requests: 0, others_standard_cost: 0, owner_earning: '0' } })],
        views: { 12: shared(12), 13: selfUse(13) }
      })
      const a = w.get('[data-testid=hosted-account-12] [data-testid=hosted-stats]')
      expect(a.find('[data-testid=hosted-self]').exists()).toBe(false)
      expect(a.findAll('[data-testid=hosted-others]').map((x) => x.text())).toEqual(['40 次 · 标准价 $5.50 · 你赚 $0.42', '40 次 · 标准价 $5.50 · 你赚 $0.42'])
      const b = w.get('[data-testid=hosted-account-13] [data-testid=hosted-stats]')
      expect(b.find('[data-testid=hosted-others]').exists()).toBe(false)
      expect(b.findAll('[data-testid=hosted-self]')[0].text()).toBe('2 次 · 标准价 $1.00 · 服务费 $0.1000')
    })

    it('a column is dropped only when every value of both periods is a known zero; missing amounts keep it', async () => {
      const zeroSelf = { self_requests: 0, self_standard_cost: 0, self_service_fee: 0 }
      // Never shared, no buyer requests, but the earning key is absent: unknown, the 买家 column stays (shows —).
      const a = account({ account_id: 12, market_status: null, last_24h: { ...zeroSelf, others_requests: 0, others_standard_cost: 0 }, last_7d: { ...zeroSelf, others_requests: 0, others_standard_cost: 0 } })
      // Shared, no own requests, but the own standard cost is missing in one period: the 自用 column stays.
      const b = account({ account_id: 13, last_24h: { self_requests: 0, others_requests: 1, others_standard_cost: 1, owner_earning: '0.1' } as never, last_7d: { ...zeroSelf, others_requests: 1, others_standard_cost: 1, owner_earning: '0.1' } })
      const w = await mountView({ accounts: [a, b], views: { 12: selfUse(12), 13: shared(13) } })
      const others = w.get('[data-testid=hosted-account-12] [data-testid=hosted-stats]').findAll('[data-testid=hosted-others]')
      expect(others).toHaveLength(2)
      expect(w.get('[data-testid=hosted-account-12]').findAll('[data-testid=hosted-earning]').map((x) => x.text())).toEqual(['你赚 —', '你赚 —'])
      expect(w.get('[data-testid=hosted-account-13] [data-testid=hosted-stats]').findAll('[data-testid=hosted-self]')).toHaveLength(2)
    })

    it('a missing fee is unknown too: the 自用 column stays when one period does not send it', async () => {
      const c = account({
        account_id: 12,
        last_24h: { self_requests: 0, self_standard_cost: 0, others_requests: 1, others_standard_cost: 1, owner_earning: '0.1' },
        last_7d: { self_requests: 0, self_standard_cost: 0, self_service_fee: 0, others_requests: 1, others_standard_cost: 1, owner_earning: '0.1' }
      })
      const w = await mountView({ accounts: [c], views: { 12: shared(12) } })
      expect(w.get('[data-testid=hosted-account-12] [data-testid=hosted-stats]').findAll('[data-testid=hosted-self]')).toHaveLength(2)
    })

    it('a period the server left out never breaks the card; buyers reported on a never-shared account are shown', async () => {
      const a = account({ account_id: 12, market_status: null, last_7d: { self_requests: 0, self_standard_cost: 0, others_requests: 3, others_standard_cost: 1, owner_earning: '0' } })
      delete (a as Partial<OwnedAccount>).last_24h
      const w = await mountView({ accounts: [a], views: { 12: selfUse(12) } })
      const stats = w.get('[data-testid=hosted-account-12] [data-testid=hosted-stats]')
      expect(stats.findAll('[data-testid=hosted-self]')[0].text()).toContain('—')
      expect(stats.findAll('[data-testid=hosted-others]')[1].text()).toContain('3 次')
    })
  })

  describe('收益 panel', () => {
    const cfg: PayoutConfig = { requests_open: true, min_usd: '10.00', max_usd: '200.00', daily_cap_usd: '300.00', networks: ['solana-mainnet'], assets: ['USDT'] }
    const day = (date: string, account_id: number, amount: string): OwnerEarningDay => ({ date, account_id, sales: 1, standard_cost: '1', amount, frozen_amount: amount, available_amount: '0' })

    it('order: summary (with 提现 next to 转入余额), 提现到钱包, 按天收益, 明细', async () => {
      payouts.config.mockResolvedValue(cfg)
      payouts.destinations.mockResolvedValue({ items: [], as_of: '' })
      payouts.list.mockResolvedValue({ items: [], next_cursor: null })
      const w = await mountView({ accounts: [account()], query: { tab: 'earnings' } })
      const order = [...w.get('[data-testid=hosted-panel-earnings]').element.querySelectorAll('[data-testid]')]
        .map((e) => e.getAttribute('data-testid'))
        .filter((id) => ['earnings-summary', 'earnings-withdraw', 'payouts', 'earnings-daily', 'earnings-details-toggle'].includes(id ?? ''))
      expect(order).toEqual(['earnings-summary', 'earnings-withdraw', 'payouts', 'earnings-daily', 'earnings-details-toggle'])
      expect(w.get('[data-testid=earnings-withdraw]').text()).toBe('提现')
      const heading = document.getElementById('payouts-title') as HTMLElement
      await w.get('[data-testid=earnings-withdraw]').trigger('click')
      expect(document.activeElement).toBe(heading)
    })

    it('a server without withdrawals: no 提现 button in the summary', async () => {
      const w = await mountView({ accounts: [account()], query: { tab: 'earnings' } })
      expect(w.find('[data-testid=payouts]').exists()).toBe(false)
      expect(w.find('[data-testid=earnings-withdraw]').exists()).toBe(false)
    })

    it('按天收益: the last 7 days by default, 30 behind the switch; lead and totals follow', async () => {
      vi.useFakeTimers({ toFake: ['Date'] })
      vi.setSystemTime(new Date('2026-12-09T12:00:00Z'))
      const w = await mountView({ accounts: [account()], query: { tab: 'earnings' } })
      w.unmount()
      market.daily.mockResolvedValue({ as_of: '', items: [day('2026-12-08', 12, '1.00'), day('2026-12-03', 12, '0.50'), day('2026-11-20', 12, '2.00')] })
      setActivePinia(createPinia())
      router = await hostedRouter({ tab: 'earnings' })
      const v = mount(HostedView, { global: { plugins: [i18n, router] }, attachTo: document.body })
      await flushPromises()
      const days = () => v.findAll('[data-testid=earnings-daily-row]').map((r) => r.get('button').attributes('title'))
      expect(days()).toEqual(['2026-12-08', '2026-12-03'])
      expect(v.get('[data-testid=earnings-daily-lead]').text()).toBe('近 7 天，按你的时区分日，已减去扣回。')
      expect(v.get('[data-testid=earnings-daily-total-amount]').text()).toBe('$1.50')
      const more = v.get('[data-testid=earnings-daily-more]')
      expect(more.text()).toBe('显示近 30 天')
      await more.trigger('click')
      expect(days()).toEqual(['2026-12-08', '2026-12-03', '2026-11-20'])
      expect(v.get('[data-testid=earnings-daily-lead]').text()).toBe('近 30 天，按你的时区分日，已减去扣回。')
      expect(v.get('[data-testid=earnings-daily-total-amount]').text()).toBe('$3.50')
      expect(v.get('[data-testid=earnings-daily-more]').text()).toBe('只看近 7 天')
      // Phone layout: fixed table (the money column never clips), the day as a 44 px target.
      expect(v.get('[data-testid=earnings-daily-table]').classes()).toContain('table-fixed')
      expect(v.get('[data-testid=earnings-daily-toggle-2026-12-08]').classes()).toContain('min-h-11')
      v.unmount()
    })

    it('nothing older than 7 days: no switch', async () => {
      vi.useFakeTimers({ toFake: ['Date'] })
      vi.setSystemTime(new Date('2026-12-09T12:00:00Z'))
      const w = await mountView({ accounts: [account()], query: { tab: 'earnings' } })
      // No sales at all: the empty week says so, without the switch.
      expect(w.get('[data-testid=earnings-daily-empty]').text()).toBe('近 7 天没有出售收益。')
      expect(w.find('[data-testid=earnings-daily-more]').exists()).toBe(false)
    })

    it('ledger kinds and statuses this page has no label for read neutral words, never the raw code', async () => {
      const w = await mountView({ accounts: [account()], query: { tab: 'earnings' } })
      // The ledger toggle points at the ledger only while it exists.
      expect(w.get('[data-testid=earnings-details-toggle]').attributes('aria-controls')).toBeUndefined()
      market.entries.mockResolvedValue({
        items: [{ id: 1, kind: 'brand_new_kind', amount: '1', status: 'brand_new_status', available_at: null, created_at: '2026-12-01T10:20:00Z', account_id: 12, model: null }],
        next_cursor: null
      })
      await w.get('[data-testid=earnings-details-toggle]').trigger('click')
      await flushPromises()
      expect(w.get('[data-testid=earnings-details-toggle]').attributes('aria-controls')).toBe('earnings-ledger')
      const row = w.get('[data-testid=earnings-row]').text()
      expect(row).toContain('其他')
      expect(row).toContain('其他状态')
      expect(row).not.toContain('brand_new')
    })
  })

  describe('phone targets', () => {
    it('tabs, the line toggles, 更多, the 自用 / 共享 segments and 改价 are at least 44 px tall below sm', async () => {
      const w = await mountView({ accounts: three() })
      expect(w.get('[data-testid=hosted-tab-accounts]').classes()).toContain('max-sm:min-h-11')
      expect(toggle(w, 12).classes()).toContain('min-h-11')
      await toggle(w, 12).trigger('click')
      expect(w.get('[data-testid=hosted-more-12]').classes()).toContain('max-sm:min-h-11')
      expect(w.get('[data-testid=market-self-use]').classes()).toContain('max-sm:h-11')
      expect(w.get('[data-testid=market-12] [data-testid=market-state]').classes()).toContain('max-sm:h-11')
      expect(w.get('[data-testid=market-ask-change]').classes()).toContain('max-sm:min-h-11')
    })
  })
  describe('去「我的号」 from an activated receipt', () => {
    it('the new account not in the list yet: the page reads it, keeps the receipt meanwhile, then opens 我的号 on it', async () => {
      const w = await mountView({ accounts: [], query: { tab: 'add' } })
      let resolve!: (v: OwnedAccount[]) => void
      hosted.listOwnedAccounts.mockReturnValueOnce(new Promise<OwnedAccount[]>((r) => (resolve = r)))
      w.findComponent(HostedOnboard).vm.$emit('goAccounts', 31)
      await flushPromises()
      expect(w.findComponent(HostedOnboard).props('goState')).toBe('loading')
      expect(w.find('[data-testid=hosted-panel-add]').exists()).toBe(true)
      resolve([account({ account_id: 31, application_name: 'New' })])
      await flushPromises()
      expect(w.find('[data-testid=hosted-panel-accounts]').exists()).toBe(true)
      expect(w.find('[data-testid=hosted-account-31]').exists()).toBe(true)
      expect(router.currentRoute.value.query.tab).toBe('accounts')
    })

    it('a failed read keeps the receipt with a retry; the retry reads again', async () => {
      const w = await mountView({ accounts: [], query: { tab: 'add' } })
      hosted.listOwnedAccounts.mockRejectedValueOnce({ status: 502, message: 'bad gateway' })
      w.findComponent(HostedOnboard).vm.$emit('goAccounts', 31)
      await flushPromises()
      expect(w.findComponent(HostedOnboard).props('goState')).toBe('failed')
      expect(w.find('[data-testid=hosted-panel-add]').exists()).toBe(true)
      hosted.listOwnedAccounts.mockResolvedValueOnce([account({ account_id: 31 })])
      w.findComponent(HostedOnboard).vm.$emit('goAccounts', 31)
      await flushPromises()
      expect(w.find('[data-testid=hosted-panel-accounts]').exists()).toBe(true)
    })

    it('the owner moves to another tab while 我的号 is being read: the late answer does not pull them back', async () => {
      const w = await mountView({ accounts: [], query: { tab: 'add' } })
      let resolve!: (v: OwnedAccount[]) => void
      hosted.listOwnedAccounts.mockReturnValueOnce(new Promise<OwnedAccount[]>((r) => (resolve = r)))
      w.findComponent(HostedOnboard).vm.$emit('goAccounts', 31)
      await flushPromises()
      await w.get('[data-testid=hosted-tab-earnings]').trigger('click')
      await flushPromises()
      expect(w.find('[data-testid=hosted-panel-earnings]').exists()).toBe(true)
      resolve([account({ account_id: 31 })])
      await flushPromises()
      expect(w.find('[data-testid=hosted-panel-earnings]').exists()).toBe(true)
      expect(router.currentRoute.value.query.tab).toBe('earnings')
    })

    it('the page is left while 我的号 is being read: the late answer never moves a later visit', async () => {
      const w = await mountView({ accounts: [], query: { tab: 'add' } })
      let resolve!: (v: OwnedAccount[]) => void
      hosted.listOwnedAccounts.mockReturnValueOnce(new Promise<OwnedAccount[]>((r) => (resolve = r)))
      w.findComponent(HostedOnboard).vm.$emit('goAccounts', 31)
      await flushPromises()
      w.unmount()
      // A fresh visit on 收益 (same store and router state as the app would keep).
      await router.replace({ path: '/hosted', query: { tab: 'earnings' } })
      const again = mount(HostedView, { global: { plugins: [i18n, router] }, attachTo: document.body })
      await flushPromises()
      expect(again.find('[data-testid=hosted-panel-earnings]').exists()).toBe(true)
      const replace = vi.spyOn(router, 'replace')
      resolve([account({ account_id: 31 })])
      await flushPromises()
      expect(again.find('[data-testid=hosted-panel-earnings]').exists()).toBe(true)
      expect(router.currentRoute.value.query.tab).toBe('earnings')
      expect(replace).not.toHaveBeenCalled()
    })

    it('already in the list: straight to 我的号', async () => {
      const w = await mountView({ accounts: [account({ account_id: 31 })], query: { tab: 'add' } })
      w.findComponent(HostedOnboard).vm.$emit('goAccounts', 31)
      await flushPromises()
      expect(w.find('[data-testid=hosted-panel-accounts]').exists()).toBe(true)
    })
  })
})
