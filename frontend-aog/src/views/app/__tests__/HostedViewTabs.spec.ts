import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import type { Router } from 'vue-router'
import { i18n } from '@/i18n'
import type { HostedUsageSummary, OwnedAccount } from '@/api'
import type { MarketTierOption, OwnerEarningDay, OwnerEarnings, OwnerMarketView } from '@/api/market'

const hosted = vi.hoisted(() => ({
  listOwnedAccounts: vi.fn(),
  listOwnedAccountUsage: vi.fn(),
  selfOnboardConfig: vi.fn(),
  listApplications: vi.fn(),
  setOwnerState: vi.fn()
}))
const market = vi.hoisted(() => ({ getListing: vi.fn(), setListing: vi.fn(), earnings: vi.fn(), entries: vi.fn(), convert: vi.fn(), daily: vi.fn() }))
// The 改价 dialog reads my groups for the tier's model multipliers (none here).
const groupsMock = vi.hoisted(() => ({ available: vi.fn(async () => [] as unknown[]), rates: vi.fn(async () => ({})) }))
vi.mock('@/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api')>()
  return { ...actual, hostedApi: hosted, groupsApi: groupsMock }
})
// The 提现到钱包 section reads its own endpoints; here the server has none (404), so it stays hidden.
vi.mock('@/api/payouts', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api/payouts')>()
  const none = () => Promise.reject({ status: 404, message: 'not found' })
  return { ...actual, payoutsApi: { ...actual.payoutsApi, config: vi.fn(none), destinations: vi.fn(none), list: vi.fn(none) } }
})
vi.mock('@/api/market', () => ({ marketApi: market }))

import HostedView from '../HostedView.vue'
import { hostedRouter } from './hostedTestRouter'
import { useAuthStore } from '@/stores/auth'

const OWNER_ID = 7

function summary(over: Partial<HostedUsageSummary> = {}): HostedUsageSummary {
  return { self_requests: 0, self_standard_cost: 0, self_service_fee: 0, others_requests: 724, others_standard_cost: 64.56, owner_earning: '2.8195555', ...over }
}

/** An account as the new server sends it (all new keys present). */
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
    last_24h: summary(),
    last_7d: summary({ owner_earning: '3.1' }),
    owner_paused: false,
    withdraw_requested: false,
    application_name: null,
    upstream_email: 'amanda@example.com',
    market_status: 'listed',
    ...over
  }
}

const ASK: MarketTierOption = { group_id: 7, name: 'Pro/Standard', rate_multiplier: 1, available: true, admin_member: false, pricing: 'ask', ask_min: '0.0300', ask_max: '0.3000', ask_step: '0.0100' }

function view(over: Partial<OwnerMarketView> = {}): OwnerMarketView {
  return {
    account_id: 8,
    market_enabled: true,
    status: 'listed',
    selected_group_id: 7,
    version: 3,
    plan: 'pro',
    mode: 'shared',
    cooldown_hours: 24,
    next_switch_at: null,
    allowed_tiers: [ASK],
    unavailable_reasons: [],
    can_list: false,
    can_unlist: true,
    upstream_windows: [],
    ask_rate: '0.0400',
    next_ask_change_at: null,
    free_pricing_enabled: true,
    owner_share_rate: '0.8000',
    ask_rank: 2,
    ask_rank_total: 7,
    ...over
  }
}

const ZERO: OwnerEarnings = { frozen: '0', available: '0', converted_total: '0', min_convert: '1', as_of: '2026-12-01T00:00:00Z' }
const SOME: OwnerEarnings = { frozen: '2.81955552', available: '0', converted_total: '0', min_convert: '1', as_of: '2026-12-01T00:00:00Z' }

function day(over: Partial<OwnerEarningDay> = {}): OwnerEarningDay {
  return { date: '2026-11-30', account_id: 8, sales: 3, standard_cost: '1.5', amount: '0.0480', frozen_amount: '0.0480', available_amount: '0', ...over }
}

let router: Router

/** The table by day shows the last 7 local days: pin "today" to 2026-12-01 (only Date is faked). */
function atDec1(): void {
  vi.useFakeTimers({ toFake: ['Date'] })
  vi.setSystemTime(new Date('2026-12-01T12:00:00Z'))
}
afterEach(() => {
  vi.useRealTimers()
})

async function mountView(
  opts: { accounts?: OwnedAccount[]; views?: Record<number, OwnerMarketView>; earnings?: OwnerEarnings; query?: Record<string, string>; onboard?: boolean } = {}
) {
  hosted.listOwnedAccounts.mockResolvedValue(opts.accounts ?? [account()])
  hosted.selfOnboardConfig.mockResolvedValue({ enabled: opts.onboard === true, exchange_proxy_configured: true, max_pending: 3 })
  const views = opts.views ?? { 8: view() }
  market.getListing.mockImplementation(async (id: number) => {
    const v = views[id]
    if (!v) throw { status: 404 }
    return v
  })
  market.earnings.mockResolvedValue(opts.earnings ?? SOME)
  setActivePinia(createPinia())
  i18n.global.locale.value = 'zh'
  useAuthStore().user = { id: OWNER_ID, username: 'o', email: 'o@example.com', role: 'user', balance: 0, concurrency: 1, status: 'active', allowed_groups: null, created_at: '', updated_at: '' }
  router = await hostedRouter(opts.query)
  const w = mount(HostedView, { global: { plugins: [i18n, router] }, attachTo: document.body })
  await flushPromises()
  return w
}

const tabNames = (w: Awaited<ReturnType<typeof mountView>>) => w.findAll('[role=tab]').map((x) => x.text())
const selectedTab = (w: Awaited<ReturnType<typeof mountView>>) => w.find('[role=tab][aria-selected=true]').text()

/** Opens an account card's 更多 menu (its rare actions are only in there). */
async function openMore(w: ReturnType<typeof mount>, id: number) {
  const btn = w.get(`[data-testid=hosted-more-${id}]`)
  if (btn.attributes('aria-expanded') !== 'true') await btn.trigger('click')
  await flushPromises()
}

enableAutoUnmount(afterEach)

describe('HostedView tabs', () => {
  beforeEach(() => {
    Object.values(hosted).forEach((f) => f.mockReset())
    Object.values(market).forEach((f) => f.mockReset())
    hosted.listOwnedAccountUsage.mockResolvedValue({ items: [], next_cursor: null })
    hosted.listApplications.mockResolvedValue([])
    market.entries.mockResolvedValue({ items: [], next_cursor: null })
    market.daily.mockResolvedValue({ as_of: '2026-12-01T00:00:00Z', items: [] })
    localStorage.clear()
    HTMLDialogElement.prototype.showModal ??= function (this: HTMLDialogElement) {
      this.open = true
    }
    HTMLDialogElement.prototype.close ??= function (this: HTMLDialogElement) {
      this.open = false
    }
  })

  describe('which tab, and what loads', () => {
    it('an owner lands on 我的号; hidden tabs read nothing until shown', async () => {
      const w = await mountView({ onboard: true })
      expect(tabNames(w)).toEqual(['我的号', '收益', '请求记录', '添加新号'])
      expect(selectedTab(w)).toBe('我的号')
      expect(w.find('[data-testid=hosted-account-8]').exists()).toBe(true)
      // Not shown: no calls, no table by day, no ledger, no form.
      expect(hosted.listOwnedAccountUsage).not.toHaveBeenCalled()
      expect(market.daily).not.toHaveBeenCalled()
      expect(w.find('[data-testid=onboard]').exists()).toBe(false)

      await w.get('[data-testid=hosted-tab-usage]').trigger('click')
      await flushPromises()
      expect(selectedTab(w)).toBe('请求记录')
      expect(hosted.listOwnedAccountUsage).toHaveBeenCalledTimes(1)
      expect(router.currentRoute.value.query).toEqual({ tab: 'usage', account: '8' })
      // The cards (and their timers) are gone while another tab is shown.
      expect(w.find('[data-testid=hosted-account-8]').exists()).toBe(false)

      await w.get('[data-testid=hosted-tab-earnings]').trigger('click')
      await flushPromises()
      expect(market.daily).toHaveBeenCalledTimes(1)
      expect(market.daily.mock.calls[0][0]).toBe(30)
      expect(typeof market.daily.mock.calls[0][1]).toBe('string')
      // 明细 stays closed (and unread) until asked for.
      expect(market.entries.mock.calls.filter((c) => c[1] === 20)).toHaveLength(0)
      await w.get('[data-testid=earnings-details-toggle]').trigger('click')
      await flushPromises()
      expect(market.entries).toHaveBeenLastCalledWith(null, 20)
      expect(w.find('[data-testid=earnings-empty]').exists()).toBe(true)

      await w.get('[data-testid=hosted-tab-add]').trigger('click')
      await flushPromises()
      expect(w.find('[data-testid=onboard]').exists()).toBe(true)
    })

    it('?tab= opens that tab directly; ?account= opens the calls of that account', async () => {
      const past = account({ account_id: 5, current: false, display_name: '托管号 #5', upstream_email: null, market_status: null, status: null })
      const w = await mountView({ accounts: [account(), past], query: { tab: 'earnings' } })
      expect(selectedTab(w)).toBe('收益')
      expect(w.find('[data-testid=earnings]').exists()).toBe(true)
      w.unmount()

      const u = await mountView({ accounts: [account(), past], query: { account: '5' } })
      expect(selectedTab(u)).toBe('请求记录')
      expect((u.get('[data-testid=hosted-usage-account]').element as HTMLSelectElement).value).toBe('5')
      expect(hosted.listOwnedAccountUsage.mock.calls.at(-1)?.[0]).toBe(5)
      // The list: current first, past ones marked.
      expect(u.findAll('[data-testid=hosted-usage-account] option').map((o) => o.text())).toEqual(['amanda@example.com · #8', '托管号 #5（历史）'])
    })

    it('an unknown tab or an account not mine falls back (to 我的号 / the first current account)', async () => {
      const w = await mountView({ query: { tab: 'bogus' } })
      expect(selectedTab(w)).toBe('我的号')
      w.unmount()
      const u = await mountView({ query: { tab: 'usage', account: '999' } })
      expect(selectedTab(u)).toBe('请求记录')
      expect(hosted.listOwnedAccountUsage.mock.calls.at(-1)?.[0]).toBe(8)
      u.unmount()
      // 添加新号 asked for while self-onboarding is off and there is no application: the default instead.
      const a = await mountView({ query: { tab: 'add' } })
      expect(selectedTab(a)).toBe('我的号')
    })

    it('查看调用记录 on a card opens the calls of that account (Back returns to the cards)', async () => {
      const second = account({ account_id: 9, display_name: '托管号 #9', upstream_email: 'b@example.com' })
      const w = await mountView({ accounts: [account(), second], views: { 8: view(), 9: view({ account_id: 9 }) } })
      await openMore(w, 9)
      await w.get('[data-testid=hosted-view-usage-9]').trigger('click')
      await flushPromises()
      expect(selectedTab(w)).toBe('请求记录')
      expect(hosted.listOwnedAccountUsage.mock.calls.at(-1)?.[0]).toBe(9)
      expect(router.currentRoute.value.query).toEqual({ tab: 'usage', account: '9' })
      router.back()
      await flushPromises()
      expect(selectedTab(w)).toBe('我的号')
    })

    it('without accounts: only ledger history (or a transfer to settle) still opens 收益; nothing else falls to 添加新号', async () => {
      market.entries.mockResolvedValue({ items: [{ id: 3, kind: 'reverse', amount: '-1', status: 'reversed', available_at: null, created_at: '2026-11-18T00:00:00Z', account_id: 4, model: null }], next_cursor: null })
      const w = await mountView({ accounts: [], earnings: ZERO, onboard: true })
      expect(tabNames(w)).toEqual(['收益', '添加新号'])
      expect(selectedTab(w)).toBe('收益')
      w.unmount()

      market.entries.mockResolvedValue({ items: [], next_cursor: null })
      localStorage.setItem(`ccyou.market.pendingConvert.${OWNER_ID}`, JSON.stringify({ requestId: '0b0e9b5e-6a1f-4c55-9d43-3b8f0d7a9e11', amount: '2' }))
      const p = await mountView({ accounts: [], earnings: ZERO, onboard: true })
      expect(selectedTab(p)).toBe('收益')
      p.unmount()
      localStorage.clear()

      const n = await mountView({ accounts: [], earnings: ZERO, onboard: true })
      expect(n.find('[data-testid=hosted-tabs]').exists()).toBe(false)
      expect(n.find('[data-testid=onboard]').exists()).toBe(true)
    })
  })

  describe('我的号 cards', () => {
    it('named by application name, else upstream login, else 托管号 #id; the login and #id underneath', async () => {
      const w = await mountView({
        accounts: [
          account({ account_id: 8, application_name: '主力 Max' }),
          account({ account_id: 9, display_name: '托管号 #9' }),
          account({ account_id: 10, display_name: '托管号 #10', upstream_email: null })
        ],
        views: { 8: view(), 9: view({ account_id: 9 }), 10: view({ account_id: 10 }) }
      })
      const titles = w.findAll('[data-testid=hosted-title]').map((x) => x.text())
      expect(titles).toEqual(['主力 Max', 'amanda@example.com', '托管号 #10'])
      // E-mail and #id only (platform and type are the same on every account); no #10 again under 托管号 #10.
      const subs = w.findAll('[data-testid=hosted-subtitle]').map((x) => x.text())
      expect(subs).toEqual(['amanda@example.com · #8', '#9'])
      expect(w.get('[data-testid=hosted-subtitle]').classes()).toContain('break-words')
    })

    it('buyers: count and standard price, then what the sales earned me', async () => {
      const w = await mountView()
      const card = w.get('[data-testid=hosted-account-8]')
      expect(card.findAll('[data-testid=hosted-others-value]').map((x) => x.text())).toEqual(['标准价 $64.56', '标准价 $64.56'])
      const earned = card.findAll('[data-testid=hosted-earning]')
      expect(earned.map((x) => x.text())).toEqual(['你赚 $2.82', '你赚 $3.10'])
      expect(earned[0].attributes('title')).toContain('$2.8195555')
    })

    it('a zero is shown except on a current account never given sharing; a negative one (reversals) is shown', async () => {
      const zero = { last_24h: summary({ owner_earning: '0' }), last_7d: summary({ owner_earning: '0' }) }
      const w = await mountView({
        accounts: [
          account({ account_id: 8, market_status: 'unlisted', last_24h: summary({ owner_earning: '0' }), last_7d: summary({ owner_earning: '-0.25' }) }),
          account({ account_id: 9, display_name: '托管号 #9', ...zero }),
          account({ account_id: 10, display_name: '托管号 #10', market_status: 'revoked', ...zero }),
          account({ account_id: 11, display_name: '托管号 #11', market_status: null, ...zero }),
          account({ account_id: 5, current: false, status: null, display_name: '托管号 #5', market_status: null, ...zero })
        ],
        views: {
          8: view({ status: 'unlisted', mode: 'self_use', can_list: true, can_unlist: false, ask_rate: null, ask_rank: null, ask_rank_total: null }),
          9: view({ account_id: 9 }),
          10: view({ account_id: 10 }),
          11: view({ account_id: 11 })
        }
      })
      const earned = (id: number) => w.get(`[data-testid=hosted-account-${id}]`).findAll('[data-testid=hosted-earning]').map((x) => x.text())
      // Just switched back to self use: $0.00 is said.
      expect(earned(8)).toEqual(['你赚 $0.00', '你赚 -$0.25'])
      expect(earned(9)).toEqual(['你赚 $0.00', '你赚 $0.00'])
      expect(earned(10)).toEqual(['你赚 $0.00', '你赚 $0.00'])
      // Current and never configured: hidden. A past account with null: shown.
      expect(earned(11)).toEqual([])
      expect(earned(5)).toEqual(['你赚 $0.00', '你赚 $0.00'])
    })

    it('the card says the price as a percent of the official price and its rank; share and range stay in the price dialog', async () => {
      const w = await mountView()
      const block = w.get('[data-testid=market-8]')
      // The card says the price; my share and the range live where the price is edited (改价), not on every card.
      expect(block.get('[data-testid=market-ask-current]').text()).toContain('当前卖价 官方价的 4%')
      expect(block.find('[data-testid=market-owner-share]').exists()).toBe(false)
      expect(block.find('[data-testid=market-ask-current-range]').exists()).toBe(false)
      expect(block.get('[data-testid=market-rank]').text()).toBe('价格排第 2，共 7 个（第 1 最便宜）')
      expect(block.get('[data-testid=market-rank]').attributes('title')).toContain('不代表实际分配请求的顺序')
      // The account list names no listing plan here: the plan is said in the mode line (once; never with the kind again).
      expect(block.get('[data-testid=market-plan]').text()).toBe('套餐：Pro/Standard')
      expect(w.get('[data-testid=hosted-account-8] [data-testid=hosted-kind]').text()).toBe('订阅类型未标注')
    })

    it('改价 reads the listing first (fresh rank) and shows what $1 of standard usage pays me as I type', async () => {
      const w = await mountView()
      const before = market.getListing.mock.calls.length
      market.getListing.mockResolvedValueOnce(view({ ask_rank: 1, ask_rank_total: 6 }))
      await w.get('[data-testid=market-ask-change]').trigger('click')
      await flushPromises()
      expect(market.getListing.mock.calls.length).toBe(before + 1)
      expect(w.get('[data-testid=market-reprice-rank]').text()).toContain('价格排第 1，共 6 个（第 1 最便宜）')
      expect(w.get('[data-testid=market-rank]').text()).toBe('价格排第 1，共 6 个（第 1 最便宜）')
      expect(w.get('[data-testid=market-reprice-per-dollar]').text()).toBe('买家按官方价每用 $1，你得 $0.032')
      await w.get('[data-testid=market-reprice-input]').setValue('0.05')
      expect(w.get('[data-testid=market-reprice-per-dollar]').text()).toBe('买家按官方价每用 $1，你得 $0.04')
      // An invalid price: "—", never a made-up or $0 figure.
      await w.get('[data-testid=market-reprice-input]').setValue('abc')
      expect(w.get('[data-testid=market-reprice-per-dollar]').text()).toBe('买家按官方价每用 $1，你得 —')
    })

    it('after an accepted switch or price change the account list is read again (keys / overview follow)', async () => {
      const w = await mountView()
      const before = hosted.listOwnedAccounts.mock.calls.length
      market.setListing.mockResolvedValue(view({ status: 'unlisted', mode: 'self_use', version: 4, can_list: false, can_unlist: false, ask_rate: null, ask_rank: null, ask_rank_total: null }))
      await w.get('[data-testid=market-self-use]').trigger('click')
      await w.get('[data-testid=market-8] dialog .btn-primary').trigger('click')
      await flushPromises()
      expect(market.setListing).toHaveBeenCalledWith(8, { listed: false })
      expect(hosted.listOwnedAccounts.mock.calls.length).toBeGreaterThan(before)
    })

    it('rules are one line on top (real cooldown) with the owner terms, not on each card; 申请停止托管 sits in the account menu', async () => {
      const w = await mountView({
        accounts: [account(), account({ account_id: 9, display_name: '托管号 #9' })],
        views: { 8: view({ cooldown_hours: 12 }), 9: view({ account_id: 9, cooldown_hours: 12 }) }
      })
      expect(w.findAll('[data-testid=hosted-rules]')).toHaveLength(1)
      expect(w.get('[data-testid=hosted-rules-cooldown]').text()).toBe('自用和共享每 12 小时只能切换一次。')
      expect(w.findAll('[data-testid=hosted-terms-link]')).toHaveLength(1)
      expect(w.get('[data-testid=hosted-terms-link]').attributes('href')).toBe('/terms')
      expect(w.findAll('[data-testid=hosted-rules-cooldown]')).toHaveLength(1)
      // A card that takes requests normally repeats no rule.
      expect(w.find('[data-testid=market-8] [data-testid=market-mode-hint]').exists()).toBe(false)
      expect(w.find('[data-testid=hosted-owner-8]').exists()).toBe(false)
      await openMore(w, 8)
      expect(w.get('[data-testid=hosted-owner-8]').text()).toContain('申请停止托管')
      expect(w.get('[data-testid=market-8]').text()).not.toContain('申请停止托管')
    })

    it('an older server (no new keys): the card is still whole, with no claim it cannot back', async () => {
      const old = account()
      for (const k of ['application_name', 'upstream_email', 'market_status'] as const) delete (old as Partial<OwnedAccount>)[k]
      old.last_24h = { self_requests: 1, self_standard_cost: 0.5, others_requests: 2, others_standard_cost: 0.7 }
      old.last_7d = old.last_24h
      const { owner_share_rate: _s, ask_rank: _r, ask_rank_total: _t, ...oldView } = view()
      const w = await mountView({ accounts: [old], views: { 8: oldView as OwnerMarketView } })
      expect(w.get('[data-testid=hosted-title]').text()).toBe('托管号 #8')
      expect(w.find('[data-testid=hosted-subtitle]').exists()).toBe(false)
      expect(w.findAll('[data-testid=hosted-earning]').map((x) => x.text())).toEqual(['你赚 —', '你赚 —'])
      // No share from an older server: never a made-up figure.
      expect(w.get('[data-testid=market-ask-current]').text()).not.toContain('80%')
      expect(w.find('[data-testid=market-rank]').exists()).toBe(false)
      market.getListing.mockResolvedValueOnce(oldView as OwnerMarketView)
      await w.get('[data-testid=market-ask-change]').trigger('click')
      await flushPromises()
      expect(w.get('[data-testid=market-reprice-per-dollar]').text()).toBe('买家按官方价每用 $1，你得 —')
      expect(w.get('[data-testid=market-reprice-rank]').text()).toContain('价格排名：—')
    })
  })

  describe('收益 tab', () => {
    it('table by day: newest first, per account, signed and zero amounts, accounts not in my list as 托管号 #id, totals', async () => {
      market.daily.mockResolvedValue({
        as_of: '2026-12-01T00:00:00Z',
        items: [
          day({ date: '2026-11-29', account_id: 8, sales: 0, standard_cost: '0', amount: '-0.25', frozen_amount: '0', available_amount: '-0.25' }),
          day({ date: '2026-11-30', account_id: 42, sales: 1, standard_cost: '0.2', amount: '0', frozen_amount: '0', available_amount: '0' }),
          day({ date: '2026-11-30', account_id: 8, sales: 3, standard_cost: '1.5', amount: '0.0048', frozen_amount: '0.0048', available_amount: '0' })
        ]
      })
      atDec1()
      const w = await mountView({ accounts: [account({ application_name: '主力 Max' })], query: { tab: 'earnings' } })
      // One line per day (sum over accounts), newest first; no hold columns (the summary and ledger carry hold state).
      const rows = w.findAll('[data-testid=earnings-daily-row]')
      expect(rows.map((r) => r.get('button').text())).toEqual(['11/30', '11/29'])
      expect(rows.map((r) => r.get('[data-testid=earnings-daily-amount]').text())).toEqual(['$0.0048', '-$0.25'])
      expect(w.find('[data-testid=earnings-daily-frozen]').exists()).toBe(false)
      expect(w.get('[data-testid=earnings-daily-table]').text()).not.toMatch(/冻结中|已解冻/)
      expect(rows[0].findAll('td')[1].text()).toBe('4')
      expect(rows[0].get('[data-testid=earnings-daily-amount]').attributes('title')).toBe('完整金额 $0.0048')
      // A day unfolds into its accounts (by id; one not in my list as 托管号 #id).
      const toggle = w.get('[data-testid=earnings-daily-toggle-2026-11-30]')
      expect(toggle.attributes('aria-expanded')).toBe('false')
      const accountRows = () => w.findAll('[data-testid=earnings-daily-day]')[0].findAll('[data-testid=earnings-daily-account-row]')
      expect(accountRows().every((r) => !r.isVisible())).toBe(true)
      await toggle.trigger('click')
      expect(toggle.attributes('aria-expanded')).toBe('true')
      expect(accountRows().map((r) => [r.get('[data-testid=earnings-daily-account]').text(), r.get('[data-testid=earnings-daily-account-amount]').text()])).toEqual([
        ['主力 Max', '$0.0048'],
        ['托管号 #42', '$0.00']
      ])
      expect(accountRows().every((r) => r.isVisible())).toBe(true)
      expect(toggle.attributes('aria-controls')).toBe(accountRows().map((r) => r.attributes('id')).join(' '))
      expect(w.get('[data-testid=earnings-daily-total-amount]').text()).toBe('-$0.25')
      expect(w.get('[data-testid=earnings-daily-total-amount]').attributes('title')).toBe('完整金额 -$0.2452')
      expect(w.get('[data-testid=earnings-daily-total]').text()).toContain('4')
      // 显示完整金额 shows every amount in full.
      await w.get('[data-testid=earnings-exact]').setValue(true)
      expect(w.get('[data-testid=earnings-frozen]').text()).toBe('$2.81955552')
      expect(w.findAll('[data-testid=earnings-daily-amount]')[0].text()).toContain('$0.0048')
    })

    it('summary in smart precision with no "next to unfreeze"; an empty table says so', async () => {
      const w = await mountView({ query: { tab: 'earnings' } })
      expect(w.get('[data-testid=earnings-frozen]').text()).toBe('$2.82')
      expect(w.get('[data-testid=earnings-summary]').text()).not.toMatch(/下一笔|解冻时间/)
      expect(w.get('[data-testid=earnings-daily-empty]').text()).toBe('近 7 天没有出售收益。')
    })

    it('a failed table offers a retry; an older server without it shows the ledger directly', async () => {
      atDec1()
      market.daily.mockRejectedValueOnce({ status: 500, message: 'boom' })
      const w = await mountView({ query: { tab: 'earnings' } })
      expect(w.get('[data-testid=earnings-daily-error]').text()).toContain('按天收益读取失败')
      market.daily.mockResolvedValueOnce({ as_of: 'x', items: [day()] })
      await w.get('[data-testid=earnings-daily-error] button').trigger('click')
      await flushPromises()
      expect(w.findAll('[data-testid=earnings-daily-row]')).toHaveLength(1)
      w.unmount()

      market.daily.mockRejectedValue({ status: 404, message: 'nf' })
      market.entries.mockResolvedValue({
        items: [{ id: 9, kind: 'accrue', amount: '0.000890176', status: 'frozen', available_at: '2026-12-08T10:20:00Z', created_at: '2026-12-01T10:20:00Z', account_id: 8, model: 'claude-opus-5-5' }],
        next_cursor: null
      })
      const old = await mountView({ query: { tab: 'earnings' } })
      expect(old.find('[data-testid=earnings-daily]').exists()).toBe(false)
      expect(old.find('[data-testid=earnings-details-toggle]').exists()).toBe(false)
      // Ledger amounts: smart precision, not 9 decimals; the exact one in the title.
      const amount = old.get('[data-testid=earnings-row-amount]')
      expect(amount.text()).toBe('$0.0008902')
      expect(amount.attributes('title')).toBe('完整金额 $0.000890176')
    })
  })

  describe('no early answers taken for final ones', () => {
    it('while the account list is still loading, 添加新号 is not shown first (unknown is not "none")', async () => {
      let resolveList!: (v: OwnedAccount[]) => void
      hosted.listOwnedAccounts.mockReturnValue(new Promise((r) => (resolveList = r)))
      hosted.selfOnboardConfig.mockResolvedValue({ enabled: true, exchange_proxy_configured: true, max_pending: 3 })
      market.getListing.mockResolvedValue(view())
      market.earnings.mockResolvedValue(SOME)
      setActivePinia(createPinia())
      i18n.global.locale.value = 'zh'
      useAuthStore().user = { id: OWNER_ID, username: 'o', email: 'o@example.com', role: 'user', balance: 0, concurrency: 1, status: 'active', allowed_groups: null, created_at: '', updated_at: '' }
      router = await hostedRouter()
      const w = mount(HostedView, { global: { plugins: [i18n, router] }, attachTo: document.body })
      await flushPromises()
      expect(w.find('[data-testid=onboard]').exists()).toBe(false)
      expect(w.find('[data-testid=hosted-panel-add]').exists()).toBe(false)
      resolveList([account()])
      await flushPromises()
      expect(selectedTab(w)).toBe('我的号')
    })

    it('no account, a transfer to settle, and the summary read fails: 收益 stays with its retry', async () => {
      localStorage.setItem(`ccyou.market.pendingConvert.${OWNER_ID}`, JSON.stringify({ requestId: '0b0e9b5e-6a1f-4c55-9d43-3b8f0d7a9e11', amount: '2' }))
      market.earnings.mockRejectedValueOnce({ status: 500, message: 'boom' })
      hosted.listOwnedAccounts.mockResolvedValue([])
      hosted.selfOnboardConfig.mockResolvedValue({ enabled: false, exchange_proxy_configured: true, max_pending: 3 })
      market.getListing.mockRejectedValue({ status: 404 })
      setActivePinia(createPinia())
      i18n.global.locale.value = 'zh'
      useAuthStore().user = { id: OWNER_ID, username: 'o', email: 'o@example.com', role: 'user', balance: 0, concurrency: 1, status: 'active', allowed_groups: null, created_at: '', updated_at: '' }
      router = await hostedRouter()
      const w = mount(HostedView, { global: { plugins: [i18n, router] }, attachTo: document.body })
      await flushPromises()
      expect(w.get('[data-testid=earnings-error]').text()).toContain('共享收益读取失败')
      market.earnings.mockResolvedValueOnce(ZERO)
      await w.get('[data-testid=earnings-error] button').trigger('click')
      await flushPromises()
      expect(w.find('[data-testid=earnings-convert]').exists()).toBe(true)
    })

    it('?tab=earnings waits for the sharing views: a shared account answering last still opens 收益', async () => {
      let resolveView!: (v: OwnerMarketView) => void
      market.getListing.mockReturnValue(new Promise((r) => (resolveView = r)))
      hosted.listOwnedAccounts.mockResolvedValue([account()])
      hosted.selfOnboardConfig.mockResolvedValue({ enabled: false, exchange_proxy_configured: true, max_pending: 3 })
      market.earnings.mockResolvedValue(ZERO)
      setActivePinia(createPinia())
      i18n.global.locale.value = 'zh'
      useAuthStore().user = { id: OWNER_ID, username: 'o', email: 'o@example.com', role: 'user', balance: 0, concurrency: 1, status: 'active', allowed_groups: null, created_at: '', updated_at: '' }
      router = await hostedRouter({ tab: 'earnings' })
      const w = mount(HostedView, { global: { plugins: [i18n, router] }, attachTo: document.body })
      await flushPromises()
      // Everything else answered (zero earnings, no ledger); the one listing has not: still on 收益.
      expect(w.find('[data-testid=hosted-account-8]').exists()).toBe(false)
      resolveView(view())
      await flushPromises()
      expect(selectedTab(w)).toBe('收益')
      expect(w.find('[data-testid=earnings]').exists()).toBe(true)
    })
  })

  describe('after a listing change', () => {
    it('answered after the page was left: the account list is still read again; until then nothing is claimed', async () => {
      const w = await mountView()
      const { useHostedStore } = await import('@/stores/hosted')
      const store = useHostedStore()
      let resolve!: (v: OwnerMarketView) => void
      market.setListing.mockReturnValueOnce(new Promise((r) => (resolve = r)))
      await w.get('[data-testid=market-self-use]').trigger('click')
      await w.get('[data-testid=market-8] dialog .btn-primary').trigger('click')
      expect(store.listingUnsure).toBe(true)
      w.unmount()
      const before = hosted.listOwnedAccounts.mock.calls.length
      hosted.listOwnedAccounts.mockResolvedValue([account({ market_status: 'unlisted' })])
      resolve(view({ status: 'unlisted', mode: 'self_use', version: 4, can_list: false, can_unlist: false, ask_rate: null, ask_rank: null, ask_rank_total: null }))
      await flushPromises()
      expect(hosted.listOwnedAccounts.mock.calls.length).toBeGreaterThan(before)
      expect(store.listingUnsure).toBe(false)
      expect(store.accounts[0].market_status).toBe('unlisted')
    })

    it('a failed PUT also re-reads the list (the server state may differ)', async () => {
      const w = await mountView()
      const before = hosted.listOwnedAccounts.mock.calls.length
      market.setListing.mockRejectedValueOnce({ status: 409, reason: 'MARKET_LISTING_REVOKED', message: 'x' })
      await w.get('[data-testid=market-self-use]').trigger('click')
      await w.get('[data-testid=market-8] dialog .btn-primary').trigger('click')
      await flushPromises()
      expect(hosted.listOwnedAccounts.mock.calls.length).toBeGreaterThan(before)
    })
  })

  describe('改价 opening', () => {
    it('a failed read before the dialog: no dialog, the error is said; an older answer opens nothing either', async () => {
      const w = await mountView()
      market.getListing.mockRejectedValueOnce({ status: 0, message: 'network' })
      await w.get('[data-testid=market-ask-change]').trigger('click')
      await flushPromises()
      expect(document.querySelector('[data-testid=market-8] dialog[open]')).toBeNull()
      expect(w.get('[data-testid=market-8] [data-testid=market-error]').text()).toContain('网络连接失败')

      market.getListing.mockResolvedValueOnce(view({ version: 2 }))
      await w.get('[data-testid=market-ask-change]').trigger('click')
      await flushPromises()
      expect(document.querySelector('[data-testid=market-8] dialog[open]')).toBeNull()
    })

    it('while it reads, no other action can open (one at a time); the confirm read locks the input', async () => {
      const w = await mountView()
      let resolve!: (v: OwnerMarketView) => void
      market.getListing.mockReturnValueOnce(new Promise((r) => (resolve = r)))
      await openMore(w, 8)
      await w.get('[data-testid=market-ask-change]').trigger('click')
      expect(w.get('[data-testid=market-self-use]').attributes('disabled')).toBeDefined()
      expect(w.get('[data-testid=hosted-withdraw]').attributes('disabled')).toBeDefined()
      resolve(view())
      await flushPromises()
      expect(w.get('[data-testid=market-self-use]').attributes('disabled')).toBeUndefined()
      // Confirm: while the listing is read again before the PUT, the typed price cannot change.
      await w.get('[data-testid=market-reprice-input]').setValue('0.05')
      market.getListing.mockReturnValueOnce(new Promise(() => undefined))
      await w.get('[data-testid=market-8] [data-testid=market-reprice-form]').trigger('submit')
      expect(w.get('[data-testid=market-reprice-input]').attributes('disabled')).toBeDefined()
    })
  })

  describe('exact amounts without hover', () => {
    it('a card earning is plain text (no hidden tap target); the page switch shows it in full', async () => {
      const w = await mountView()
      const earned = w.get('[data-testid=hosted-account-8]').findAll('[data-testid=hosted-earning]')
      expect(earned[0].text()).toBe('你赚 $2.82')
      expect(earned[0].element.tagName).toBe('SPAN')
      await w.get('[data-testid=accounts-exact]').setValue(true)
      expect(w.get('[data-testid=hosted-account-8]').findAll('[data-testid=hosted-earning]').map((x) => x.text())).toEqual(['你赚 $2.8195555', '你赚 $3.10'])
    })

    it('table totals add up more than 10 decimals exactly; a column with an unreadable value totals —', async () => {
      market.daily.mockResolvedValue({
        as_of: 'x',
        items: [day({ amount: '1.00000000001', frozen_amount: '1.00000000001', standard_cost: 'n/a' }), day({ date: '2026-11-29', amount: '0.5', frozen_amount: '0.5' })]
      })
      atDec1()
      const w = await mountView({ query: { tab: 'earnings' } })
      expect(w.get('[data-testid=earnings-daily-total-amount]').attributes('title')).toBe('完整金额 $1.50000000001')
      const total = w.get('[data-testid=earnings-daily-total]').findAll('td').map((c) => c.text())
      // 标准价 cannot be read in one row: its total is unknown, not that row counted as 0.
      // Cells: 合计, 成交数, 标准价, 收益.
      expect(total[1]).toBe('6')
      expect(total[2]).toBe('—')
      expect(total[3]).toBe('$1.50')
    })
  })

  describe('independent review round', () => {
    const signIn = () => {
      setActivePinia(createPinia())
      i18n.global.locale.value = 'zh'
      useAuthStore().user = { id: OWNER_ID, username: 'o', email: 'o@example.com', role: 'user', balance: 0, concurrency: 1, status: 'active', allowed_groups: null, created_at: '', updated_at: '' }
    }

    it('another account reprices: the other card re-reads its view and hides its rank until then', async () => {
      const b = account({ account_id: 9, display_name: '托管号 #9', upstream_email: 'b@example.com' })
      const views: Record<number, OwnerMarketView> = { 8: view({ ask_rank: 1, ask_rank_total: 2 }), 9: view({ account_id: 9, ask_rate: '0.0500', ask_rank: 2, ask_rank_total: 2 }) }
      const w = await mountView({ accounts: [account(), b], views })
      expect(w.get('[data-testid=market-9] [data-testid=market-rank]').text()).toBe('价格排第 2，共 2 个（第 1 最便宜）')
      // Reprice A above B.
      await w.get('[data-testid=market-8] [data-testid=market-ask-change]').trigger('click')
      await flushPromises()
      await w.get('[data-testid=market-8] [data-testid=market-reprice-input]').setValue('0.06')
      market.setListing.mockResolvedValueOnce(view({ version: 4, ask_rate: '0.0600', ask_rank: 2, ask_rank_total: 2 }))
      let resolveB!: (v: OwnerMarketView) => void
      market.getListing.mockImplementation(async (id: number) => {
        if (id === 9) return new Promise<OwnerMarketView>((r) => (resolveB = r))
        return views[id]
      })
      await w.get('[data-testid=market-8] [data-testid=market-reprice-form]').trigger('submit')
      await flushPromises()
      expect(market.setListing).toHaveBeenCalledWith(8, { listed: true, group_id: 7, ask_rate: '0.06' })
      // B is being read again: no stale "2 / 2" meanwhile.
      expect(w.find('[data-testid=market-9] [data-testid=market-rank]').exists()).toBe(false)
      resolveB(view({ account_id: 9, ask_rate: '0.0500', ask_rank: 1, ask_rank_total: 2 }))
      await flushPromises()
      expect(w.get('[data-testid=market-9] [data-testid=market-rank]').text()).toBe('价格排第 1，共 2 个（第 1 最便宜）')
    })

    it('pausing one account re-reads the other accounts\' views (a paused account is no rank candidate)', async () => {
      const b = account({ account_id: 9, display_name: '托管号 #9' })
      const w = await mountView({ accounts: [account(), b], views: { 8: view(), 9: view({ account_id: 9 }) } })
      const before = market.getListing.mock.calls.filter((c) => c[0] === 9).length
      hosted.setOwnerState.mockResolvedValueOnce({ id: 8, owner_paused: true, withdraw_requested: false })
      await openMore(w, 8)
      await w.get('[data-testid=hosted-account-8] [data-testid=hosted-pause]').trigger('click')
      await flushPromises()
      expect(market.getListing.mock.calls.filter((c) => c[0] === 9).length).toBeGreaterThan(before)
    })

    it('explicit 收益: a 5xx summary keeps the tab with its retry, also without accounts', async () => {
      market.earnings.mockRejectedValueOnce({ status: 502, message: 'bad gateway' })
      const w = await mountView({ accounts: [], query: { tab: 'earnings' }, onboard: true })
      expect(selectedTab(w)).toBe('收益')
      expect(w.get('[data-testid=earnings-error]').text()).toContain('共享收益读取失败')
    })

    it('no tab asked: a failed earnings read is unknown — 收益 with its retry, never a jump to 添加新号', async () => {
      market.earnings.mockRejectedValueOnce({ status: 500, message: 'boom' })
      const w = await mountView({ accounts: [], onboard: true })
      expect(selectedTab(w)).toBe('收益')
      expect(w.find('[data-testid=onboard]').exists()).toBe(false)
      expect(w.get('[data-testid=earnings-error]').exists()).toBe(true)
    })

    it('a failed account list is not "no accounts": no default jump to 添加新号', async () => {
      hosted.listOwnedAccounts.mockRejectedValue({ status: 500, message: 'boom' })
      hosted.selfOnboardConfig.mockResolvedValue({ enabled: true, exchange_proxy_configured: true, max_pending: 3 })
      market.earnings.mockResolvedValue(ZERO)
      market.getListing.mockRejectedValue({ status: 404 })
      signIn()
      router = await hostedRouter()
      const w = mount(HostedView, { global: { plugins: [i18n, router] }, attachTo: document.body })
      await flushPromises()
      expect(w.find('[data-testid=hosted-list-error]').exists()).toBe(true)
      expect(w.find('[data-testid=onboard]').exists()).toBe(false)
      // The owner can still go there on purpose.
      await w.get('[data-testid=hosted-tab-add]').trigger('click')
      await flushPromises()
      expect(w.find('[data-testid=onboard]').exists()).toBe(true)
    })

    it('a listed account without owner_earning shows "你的收益 —" (unknown, not hidden, not $0)', async () => {
      const a = account({ last_24h: summary({ owner_earning: undefined }), last_7d: summary({ owner_earning: undefined }) })
      delete (a.last_24h as Partial<HostedUsageSummary>).owner_earning
      delete (a.last_7d as Partial<HostedUsageSummary>).owner_earning
      const w = await mountView({ accounts: [a] })
      expect(w.findAll('[data-testid=hosted-earning]').map((x) => x.text())).toEqual(['你赚 —', '你赚 —'])
    })

    it('table by day: a row without a count shows and totals "—"; an answer without items is an error, not "no sales"', async () => {
      market.daily.mockResolvedValueOnce({ as_of: 'x', items: [day({ sales: null }), day({ date: '2026-11-29', sales: 2 })] })
      atDec1()
      const w = await mountView({ query: { tab: 'earnings' } })
      const rows = w.findAll('[data-testid=earnings-daily-row]')
      expect(rows[0].findAll('td')[1].text()).toBe('—')
      expect(w.get('[data-testid=earnings-daily-total]').findAll('td')[1].text()).toContain('—')
      w.unmount()
      market.daily.mockRejectedValueOnce({ status: 0, code: 'MALFORMED', message: 'unreadable' })
      const m = await mountView({ query: { tab: 'earnings' } })
      expect(m.find('[data-testid=earnings-daily-empty]').exists()).toBe(false)
      expect(m.get('[data-testid=earnings-daily-error]').exists()).toBe(true)
    })

    it('显示完整金额和时间: one switch on every tab shows full times (with seconds) and full dates without hover', async () => {
      const a = account({ updated_at: '2026-12-01T03:04:05Z', windows: [{ key: 'five_hour', utilization: 10, resets_at: '2026-12-01T05:06:07Z', expired: false, used_cost_usd: null, estimated_capacity_usd: null, estimate_sampled_at: null }] })
      hosted.listOwnedAccountUsage.mockResolvedValue({ items: [{ created_at: '2026-12-01T01:02:03Z', model: 'm', input_tokens: 1, output_tokens: 1, cache_creation_tokens: 0, cache_read_tokens: 0, standard_cost: 0.01, is_self: false, api_key_name: null, charged: null }], next_cursor: null })
      market.daily.mockResolvedValue({ as_of: 'x', items: [day()] })
      atDec1()
      const w = await mountView({ accounts: [a] })
      expect(w.get('[data-testid=hosted-window-five_hour]').text()).not.toContain(':07')
      await w.get('[data-testid=accounts-exact]').setValue(true)
      expect(w.get('[data-testid=hosted-window-five_hour]').text()).toMatch(/\d{2}:\d{2}:07/)
      expect(w.get('[data-testid=hosted-sampled]').text()).toMatch(/\d{2}:\d{2}:05/)
      // The same switch on the other tabs.
      await w.get('[data-testid=hosted-tab-usage]').trigger('click')
      await flushPromises()
      expect((w.get('[data-testid=usage-exact]').element as HTMLInputElement).checked).toBe(true)
      expect(w.get('[data-testid=hosted-usage-row]').text()).toMatch(/\d{2}:\d{2}:03/)
      await w.get('[data-testid=hosted-tab-earnings]').trigger('click')
      await flushPromises()
      expect(w.get('[data-testid=earnings-daily-row]').text()).toContain('2026-11-30')
    })

    it('the 改价 preview only for a price the confirm would accept (on the tier grid)', async () => {
      const w = await mountView()
      await w.get('[data-testid=market-ask-change]').trigger('click')
      await flushPromises()
      // Off the grid, then just above the range: the percent reads what was typed, the per-$1 figure waits ("—").
      await w.get('[data-testid=market-reprice-input]').setValue('0.035')
      expect(w.get('[data-testid=market-reprice-per-dollar]').text()).toBe('买家按官方价每用 $1，你得 —')
      expect(w.get('[data-testid=market-reprice-percent]').text()).toBe('= 官方价的 3.5%')
      await w.get('[data-testid=market-reprice-input]').setValue('0.31')
      expect(w.get('[data-testid=market-reprice-per-dollar]').text()).toBe('买家按官方价每用 $1，你得 —')
      await w.get('[data-testid=market-reprice-input]').setValue('0.05')
      expect(w.get('[data-testid=market-reprice-per-dollar]').text()).toBe('买家按官方价每用 $1，你得 $0.04')
    })

    it('applications are read once on mount (the store and the page share the request)', async () => {
      await mountView({ onboard: true })
      expect(hosted.listApplications).toHaveBeenCalledTimes(1)
    })

    it('?account= takes any positive whole id (no digit cap)', async () => {
      const big = account({ account_id: 1234567890123, display_name: 'x', upstream_email: 'big@example.com' })
      const w = await mountView({ accounts: [account(), big], views: { 8: view() }, query: { account: '1234567890123' } })
      expect((w.get('[data-testid=hosted-usage-account]').element as HTMLSelectElement).value).toBe('1234567890123')
      expect(hosted.listOwnedAccountUsage.mock.calls.at(-1)?.[0]).toBe(1234567890123)
    })
  })

  describe('final review round', () => {
    it('a sibling whose re-reads are all older than its view keeps its rank hidden (no pre-change rank shown again)', async () => {
      const b = account({ account_id: 9, display_name: '托管号 #9', upstream_email: 'b@example.com' })
      const views: Record<number, OwnerMarketView> = { 8: view(), 9: view({ account_id: 9, version: 5, ask_rank: 2, ask_rank_total: 2 }) }
      const w = await mountView({ accounts: [account(), b], views })
      market.getListing.mockImplementation(async (id: number) => (id === 9 ? view({ account_id: 9, version: 4, ask_rank: 1, ask_rank_total: 2 }) : views[id]))
      market.setListing.mockResolvedValueOnce(view({ status: 'unlisted', mode: 'self_use', version: 4, can_list: false, can_unlist: false, ask_rate: null, ask_rank: null, ask_rank_total: null }))
      await w.get('[data-testid=market-8] [data-testid=market-self-use]').trigger('click')
      await w.get('[data-testid=market-8] dialog .btn-primary').trigger('click')
      await flushPromises()
      expect(market.getListing.mock.calls.filter((c) => c[0] === 9).length).toBeGreaterThanOrEqual(3)
      expect(w.find('[data-testid=market-9] [data-testid=market-rank]').exists()).toBe(false)
    })

    it('a failed or lost PUT reply still hides and re-reads the other accounts\' ranks (nothing re-sent)', async () => {
      const b = account({ account_id: 9, display_name: '托管号 #9' })
      const w = await mountView({ accounts: [account(), b], views: { 8: view(), 9: view({ account_id: 9 }) } })
      const reads = () => market.getListing.mock.calls.filter((c) => c[0] === 9).length
      const before = reads()
      market.setListing.mockRejectedValueOnce({ status: 504, message: 'timeout' })
      await w.get('[data-testid=market-8] [data-testid=market-self-use]').trigger('click')
      await w.get('[data-testid=market-8] dialog .btn-primary').trigger('click')
      await flushPromises()
      expect(market.setListing).toHaveBeenCalledTimes(1)
      expect(reads()).toBeGreaterThan(before)
      // A failed pause too.
      const mid = reads()
      hosted.setOwnerState.mockRejectedValueOnce({ status: 502, message: 'bad gateway' })
      await openMore(w, 8)
      await w.get('[data-testid=hosted-account-8] [data-testid=hosted-pause]').trigger('click')
      await flushPromises()
      expect(hosted.setOwnerState).toHaveBeenCalledTimes(1)
      expect(reads()).toBeGreaterThan(mid)
    })

    it('the switch also shows the next-change times of a listing in full (with seconds)', async () => {
      const at = new Date(Date.now() + 3 * 3600_000).toISOString().replace(/\.\d{3}Z$/, 'Z')
      const w = await mountView({ views: { 8: view({ can_unlist: false, next_switch_at: at, next_ask_change_at: at, unavailable_reasons: ['switch_cooldown'] }) } })
      const sec = at.slice(17, 19)
      expect(w.get('[data-testid=market-next-switch]').text()).not.toMatch(new RegExp(`:\\d{2}:${sec}`))
      await w.get('[data-testid=accounts-exact]').setValue(true)
      expect(w.get('[data-testid=market-next-switch]').text()).toMatch(new RegExp(`\\d{2}:\\d{2}:${sec}`))
      expect(w.get('[data-testid=market-next-ask]').text()).toMatch(new RegExp(`\\d{2}:\\d{2}:${sec}`))
    })

    it('calls tab: the switch shows standard and charged amounts exactly', async () => {
      hosted.listOwnedAccountUsage.mockResolvedValue({ items: [{ created_at: '2026-12-01T01:02:03Z', model: 'm', input_tokens: 1, output_tokens: 1, cache_creation_tokens: 0, cache_read_tokens: 0, standard_cost: 0.0123456789, is_self: true, api_key_name: 'k', charged: 0.00123456789 }], next_cursor: null })
      const w = await mountView({ query: { tab: 'usage' } })
      expect(w.get('[data-testid=hosted-standard]').text()).toBe('$0.0123')
      await w.get('[data-testid=usage-exact]').setValue(true)
      expect(w.get('[data-testid=hosted-standard]').text()).toBe('$0.0123456789')
      expect(w.get('[data-testid=hosted-charged]').text()).toBe('$0.00123456789')
    })

    it('applications: a first read that fails before the switch answers is not repeated by it; an explicit retry reads again', async () => {
      hosted.listApplications.mockRejectedValueOnce({ status: 500, message: 'boom' }).mockResolvedValueOnce([
        { id: 1, status: 'pending', display_name: 'A', upstream_email: 'a@example.com', proxy_display: '', reject_reason: '', account_id: null, created_at: '2026-11-18T01:00:00Z', reviewed_at: null }
      ])
      let resolveConfig!: (v: { enabled: boolean; exchange_proxy_configured: boolean; max_pending: number }) => void
      hosted.selfOnboardConfig.mockReturnValue(new Promise((r) => (resolveConfig = r)))
      hosted.listOwnedAccounts.mockResolvedValue([])
      market.earnings.mockResolvedValue(ZERO)
      market.getListing.mockRejectedValue({ status: 404 })
      setActivePinia(createPinia())
      i18n.global.locale.value = 'zh'
      useAuthStore().user = { id: OWNER_ID, username: 'o', email: 'o@example.com', role: 'user', balance: 0, concurrency: 1, status: 'active', allowed_groups: null, created_at: '', updated_at: '' }
      router = await hostedRouter({ tab: 'add' })
      const w = mount(HostedView, { global: { plugins: [i18n, router] }, attachTo: document.body })
      await flushPromises()
      expect(w.find('[data-testid=apps-error]').exists()).toBe(true)
      resolveConfig({ enabled: true, exchange_proxy_configured: true, max_pending: 3 })
      await flushPromises()
      // That read answered (with an error) during this load: exactly one request, the error stays.
      expect(hosted.listApplications).toHaveBeenCalledTimes(1)
      expect(w.find('[data-testid=apps-error]').exists()).toBe(true)
      // The owner retries: the answer drives the page (and the store flag).
      await w.get('[data-testid=apps-error] button').trigger('click')
      await flushPromises()
      expect(hosted.listApplications).toHaveBeenCalledTimes(2)
      expect(w.find('[data-testid=apps-error]').exists()).toBe(false)
      expect(w.find('[data-testid=app-1]').exists()).toBe(true)
    })
  })
})

