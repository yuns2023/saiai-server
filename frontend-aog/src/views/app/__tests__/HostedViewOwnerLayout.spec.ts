import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { i18n } from '@/i18n'
import type { OwnedAccount, SelfOnboardConfig } from '@/api'
import type { OwnerMarketView } from '@/api/market'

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
// The share / 改价 dialogs read my groups for the tier's model multipliers (none here).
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
import { useHostedStore } from '@/stores/hosted'

const ON: SelfOnboardConfig = { enabled: true, exchange_proxy_configured: true, max_pending: 3 }

function account(over: Partial<OwnedAccount> = {}): OwnedAccount {
  const s = { self_requests: 3, self_standard_cost: 1.23, self_service_fee: 0.12, others_requests: 40, others_standard_cost: 5.5, owner_earning: '0.42' }
  return {
    account_id: 12,
    current: true,
    display_name: 'Max main',
    platform: 'anthropic',
    type: 'setup-token',
    status: 'available',
    updated_at: '2026-12-01T10:00:00Z',
    stale: false,
    windows: [{ key: 'five_hour', utilization: 42, resets_at: '2026-12-01T12:00:00Z', expired: false, used_cost_usd: null, estimated_capacity_usd: null, estimate_sampled_at: null }],
    last_24h: s,
    last_7d: s,
    owner_paused: false,
    withdraw_requested: false,
    application_name: 'Max main',
    upstream_email: 'max@example.com',
    market_status: 'listed',
    ...over
  }
}

function view(over: Partial<OwnerMarketView> = {}): OwnerMarketView {
  return {
    account_id: 12,
    market_enabled: true,
    status: 'listed',
    selected_group_id: 7,
    version: 3,
    plan: 'max',
    mode: 'shared',
    cooldown_hours: 24,
    next_switch_at: null,
    allowed_tiers: [{ group_id: 7, name: 'Max', rate_multiplier: 1, available: true, admin_member: false, pricing: 'ask', ask_min: '0.0300', ask_max: '0.3000', ask_step: '0.0100' }],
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

let router: Awaited<ReturnType<typeof hostedRouter>>

async function mountView(locale: 'en' | 'zh', query: Record<string, string> = {}, accounts: OwnedAccount[] = [account()]) {
  hosted.listOwnedAccounts.mockResolvedValue(accounts)
  hosted.listApplications.mockResolvedValue([])
  hosted.selfOnboardConfig.mockResolvedValue(ON)
  hosted.listOwnedAccountUsage.mockResolvedValue({ items: [], next_cursor: null })
  market.getListing.mockImplementation((id: number) => Promise.resolve(view({ account_id: id })))
  market.earnings.mockResolvedValue({ frozen: '11.8195', available: '23.4012', converted_total: '40', min_convert: '1', as_of: '2026-12-01T10:00:00Z', payout_total: '0' })
  market.entries.mockResolvedValue({ items: [], next_cursor: null })
  market.daily.mockResolvedValue({ as_of: '2026-12-01T10:00:00Z', items: [] })
  setActivePinia(createPinia())
  i18n.global.locale.value = locale
  router = await hostedRouter(query)
  const w = mount(HostedView, { global: { plugins: [i18n, router] }, attachTo: document.body })
  await flushPromises()
  return w
}

/** CJK ideographs / punctuation and curly quotes (the latter render as wide CJK glyphs in the site font). */
const NOT_ENGLISH = /[‘’“”　-〿㐀-鿿＀-￯]/

enableAutoUnmount(afterEach)

describe('HostedView owner layout', () => {
  beforeEach(() => {
    for (const f of [...Object.values(hosted), ...Object.values(market)]) f.mockReset()
    // jsdom has no <dialog> methods.
    HTMLDialogElement.prototype.showModal ??= function (this: HTMLDialogElement) {
      this.open = true
    }
    HTMLDialogElement.prototype.close ??= function (this: HTMLDialogElement) {
      this.open = false
    }
  })
  afterEach(() => {
    i18n.global.locale.value = 'zh'
  })

  describe('更多 menu', () => {
    it('is closed at first; the button says so; opening focuses the first item, Esc closes it and returns focus', async () => {
      const w = await mountView('zh')
      const btn = w.get('[data-testid=hosted-more-12]')
      expect(btn.attributes('aria-haspopup')).toBe('menu')
      expect(btn.attributes('aria-expanded')).toBe('false')
      expect(w.find('[data-testid=hosted-more-menu-12]').exists()).toBe(false)
      expect(w.find('[data-testid=hosted-pause]').exists()).toBe(false)

      await btn.trigger('click')
      await flushPromises()
      expect(btn.attributes('aria-expanded')).toBe('true')
      const menu = w.get('[data-testid=hosted-more-menu-12]')
      expect(menu.attributes('role')).toBe('menu')
      expect(btn.attributes('aria-controls')).toBe(menu.attributes('id'))
      const items = menu.findAll('[role=menuitem]')
      expect(items.map((i) => i.attributes('data-testid'))).toEqual(['hosted-view-usage-12', 'hosted-pause', 'hosted-withdraw'])
      expect(document.activeElement).toBe(items[0].element)

      // Arrow keys move between items (wrapping), Home / End jump.
      await menu.trigger('keydown', { key: 'ArrowDown' })
      expect(document.activeElement).toBe(items[1].element)
      await menu.trigger('keydown', { key: 'End' })
      expect(document.activeElement).toBe(items[2].element)
      await menu.trigger('keydown', { key: 'ArrowDown' })
      expect(document.activeElement).toBe(items[0].element)
      await menu.trigger('keydown', { key: 'ArrowUp' })
      expect(document.activeElement).toBe(items[2].element)

      await menu.trigger('keydown', { key: 'Escape' })
      await flushPromises()
      expect(w.find('[data-testid=hosted-more-menu-12]').exists()).toBe(false)
      expect(btn.attributes('aria-expanded')).toBe('false')
      expect(document.activeElement).toBe(btn.element)
    })

    it('a second click or a click outside closes it', async () => {
      const w = await mountView('zh')
      const btn = w.get('[data-testid=hosted-more-12]')
      await btn.trigger('click')
      await btn.trigger('click')
      expect(w.find('[data-testid=hosted-more-menu-12]').exists()).toBe(false)
      await btn.trigger('click')
      await flushPromises()
      document.body.dispatchEvent(new Event('pointerdown', { bubbles: true }))
      await flushPromises()
      expect(w.find('[data-testid=hosted-more-menu-12]').exists()).toBe(false)
    })

    it('its items do what the old buttons did: pause / resume through setOwnerState, stop hosting after a confirmation, calls tab', async () => {
      const w = await mountView('zh')
      const open = async () => {
        await w.get('[data-testid=hosted-more-12]').trigger('click')
        await flushPromises()
      }
      await open()
      hosted.setOwnerState.mockResolvedValueOnce({ id: 12, owner_paused: true, withdraw_requested: false })
      hosted.listOwnedAccounts.mockResolvedValue([account({ status: 'paused', owner_paused: true })])
      await w.get('[data-testid=hosted-pause]').trigger('click')
      await flushPromises()
      expect(hosted.setOwnerState).toHaveBeenLastCalledWith(12, 'pause')
      // Closed after picking, focus back on its button.
      expect(w.find('[data-testid=hosted-more-menu-12]').exists()).toBe(false)
      expect(document.activeElement).toBe(w.get('[data-testid=hosted-more-12]').element)

      await open()
      hosted.setOwnerState.mockResolvedValueOnce({ id: 12, owner_paused: false, withdraw_requested: false })
      hosted.listOwnedAccounts.mockResolvedValue([account()])
      await w.get('[data-testid=hosted-resume]').trigger('click')
      await flushPromises()
      expect(hosted.setOwnerState).toHaveBeenLastCalledWith(12, 'resume')

      // Stop hosting: nothing is sent before the confirmation.
      await open()
      await w.get('[data-testid=hosted-withdraw]').trigger('click')
      await flushPromises()
      expect(hosted.setOwnerState).toHaveBeenCalledTimes(2)
      const dialog = document.querySelector('dialog[open]') as HTMLDialogElement
      expect(dialog.querySelector('[data-testid=confirm-dialog-title]')?.textContent).toBe('停止托管「Max main」？')
      hosted.setOwnerState.mockResolvedValueOnce({ id: 12, owner_paused: false, withdraw_requested: true })
      ;([...dialog.querySelectorAll('button')].find((b) => b.textContent?.includes('确认停止托管')) as HTMLButtonElement).click()
      await flushPromises()
      expect(hosted.setOwnerState).toHaveBeenLastCalledWith(12, 'withdraw')

      await open()
      await w.get('[data-testid=hosted-view-usage-12]').trigger('click')
      await flushPromises()
      expect(router.currentRoute.value.query).toEqual({ tab: 'usage', account: '12' })
    })

    it('while an account action is in flight its items are disabled (one action at a time)', async () => {
      const w = await mountView('zh', {}, [account(), account({ account_id: 13, display_name: 'Pro spare' })])
      hosted.setOwnerState.mockReturnValueOnce(new Promise(() => undefined))
      await w.get('[data-testid=hosted-more-12]').trigger('click')
      await flushPromises()
      await w.get('[data-testid=hosted-pause]').trigger('click')
      await w.get('[data-testid=hosted-more-13]').trigger('click')
      await flushPromises()
      const menu = w.get('[data-testid=hosted-more-menu-13]')
      expect(menu.get('[data-testid=hosted-pause]').attributes('disabled')).toBeDefined()
      expect(menu.get('[data-testid=hosted-withdraw]').attributes('disabled')).toBeDefined()
      // 查看调用记录 is not an account write: still open.
      expect(menu.get('[data-testid=hosted-view-usage-13]').attributes('disabled')).toBeUndefined()
      expect(hosted.setOwnerState).toHaveBeenCalledTimes(1)
    })
  })

  describe('review fixes', () => {
    it('the menu keeps focus inside when a list re-read replaces the focused item (Pause becomes Resume)', async () => {
      const w = await mountView('zh')
      await w.get('[data-testid=hosted-more-12]').trigger('click')
      await flushPromises()
      const menu = w.get('[data-testid=hosted-more-menu-12]')
      await menu.trigger('keydown', { key: 'ArrowDown' })
      expect(document.activeElement).toBe(w.get('[data-testid=hosted-pause]').element)
      hosted.listOwnedAccounts.mockResolvedValue([account({ status: 'paused', owner_paused: true })])
      await useHostedStore().reload()
      await flushPromises()
      expect(w.find('[data-testid=hosted-pause]').exists()).toBe(false)
      expect(w.get('[data-testid=hosted-more-menu-12]').element.contains(document.activeElement)).toBe(true)
      await w.get('[data-testid=hosted-more-menu-12]').trigger('keydown', { key: 'Escape' })
      expect(document.activeElement).toBe(w.get('[data-testid=hosted-more-12]').element)
    })

    it('a listed card says its price only: no range line, also when the range is unknown (it lives where the price is edited)', async () => {
      // The listed tier is no longer in the plan's list: its range is unknown.
      const w = await mountView('en')
      w.unmount()
      market.getListing.mockImplementation(() => Promise.resolve(view({ allowed_tiers: [] })))
      setActivePinia(createPinia())
      router = await hostedRouter()
      const again = mount(HostedView, { global: { plugins: [i18n, router] }, attachTo: document.body })
      await flushPromises()
      expect(again.get('[data-testid=market-ask-rate]').text()).toBe('4% of the official price')
      expect(again.find('[data-testid=market-ask-current-range]').exists()).toBe(false)
    })

    it('one own-price tier that is gone: its reason still shows next to the price form', async () => {
      market.getListing.mockImplementation(() => Promise.resolve(view()))
      const w = await mountView('zh')
      w.unmount()
      const gone = view({
        status: 'unlisted',
        mode: 'self_use',
        selected_group_id: null,
        can_list: false,
        can_unlist: false,
        ask_rate: null,
        ask_rank: null,
        ask_rank_total: null,
        allowed_tiers: [{ group_id: 7, name: 'Max', rate_multiplier: 1, available: false, admin_member: false, pricing: 'ask', ask_min: '0.0300', ask_max: '0.3000', ask_step: '0.0100' }]
      })
      market.getListing.mockImplementation(() => Promise.resolve(gone))
      setActivePinia(createPinia())
      router = await hostedRouter()
      const again = mount(HostedView, { global: { plugins: [i18n, router] }, attachTo: document.body })
      await flushPromises()
      expect(again.get('[data-testid=market-sell-tier]').text()).toContain('已停用')
      expect((again.get('[data-testid=market-share]').element as HTMLButtonElement).disabled).toBe(true)
    })

    it('the exact switch shows the earnings summary and the total in full (exact decimal sum)', async () => {
      const w = await mountView('en')
      await w.get('[data-testid=accounts-exact]').setValue(true)
      expect(w.get('[data-testid=hosted-earnings-available]').text()).toBe('$23.4012')
      expect(w.get('[data-testid=hosted-earnings-frozen]').text()).toBe('$11.8195')
      await w.get('[data-testid=hosted-tab-earnings]').trigger('click')
      await flushPromises()
      expect(w.get('[data-testid=earnings-total]').text()).toBe('$75.2207')
    })

    it('fixed-price only: the rules line does not say "your price"', async () => {
      market.getListing.mockImplementation(() => Promise.resolve(view({ allowed_tiers: [{ group_id: 7, name: 'Max', rate_multiplier: 1.6, available: true, admin_member: false, pricing: 'fixed' }], ask_rate: null, ask_rank: null, ask_rank_total: null })))
      hosted.listOwnedAccounts.mockResolvedValue([account()])
      hosted.listApplications.mockResolvedValue([])
      hosted.selfOnboardConfig.mockResolvedValue(ON)
      market.earnings.mockResolvedValue({ frozen: '0', available: '0', converted_total: '0', min_convert: '1', as_of: '' })
      market.entries.mockResolvedValue({ items: [], next_cursor: null })
      setActivePinia(createPinia())
      i18n.global.locale.value = 'en'
      router = await hostedRouter()
      const w = mount(HostedView, { global: { plugins: [i18n, router] }, attachTo: document.body })
      await flushPromises()
      expect(w.get('[data-testid=hosted-rule-share]').text()).toBe("A shared account serves buyers; your own keys can't use it meanwhile.")
    })
  })

  describe('controller review round', () => {
    it('only one 更多 menu is open at a time, also when opened by a plain click() (no pointerdown)', async () => {
      const w = await mountView('zh', {}, [account(), account({ account_id: 13, display_name: 'Pro spare' })])
      const a = w.get('[data-testid=hosted-more-12]').element as HTMLButtonElement
      const b = w.get('[data-testid=hosted-more-13]').element as HTMLButtonElement
      a.click()
      await flushPromises()
      b.click()
      await flushPromises()
      expect(a.getAttribute('aria-expanded')).toBe('false')
      expect(b.getAttribute('aria-expanded')).toBe('true')
      expect(w.findAll('[aria-expanded=true]')).toHaveLength(1)
      expect(w.find('[data-testid=hosted-more-menu-12]').exists()).toBe(false)
      a.click()
      await flushPromises()
      expect(w.findAll('[aria-expanded=true]').map((x) => x.attributes('data-testid'))).toEqual(['hosted-more-12'])
    })

    it('the menu button is named after the account title, not the raw server name', async () => {
      const w = await mountView('en', {}, [account({ display_name: '托管号 #12', application_name: 'Max main' })])
      expect(w.get('[data-testid=hosted-more-12]').attributes('aria-label')).toBe('More actions for Max main')
    })

    it('a failed (or lost) pause also re-reads this card\'s sharing block, not only the others', async () => {
      const w = await mountView('zh')
      const reads = () => market.getListing.mock.calls.filter((c) => c[0] === 12).length
      const before = reads()
      hosted.setOwnerState.mockRejectedValueOnce({ status: 502, message: 'bad gateway' })
      await w.get('[data-testid=hosted-more-12]').trigger('click')
      await flushPromises()
      await w.get('[data-testid=hosted-pause]').trigger('click')
      await flushPromises()
      expect(hosted.setOwnerState).toHaveBeenCalledTimes(1)
      expect(reads()).toBeGreaterThan(before)
    })

    it('my share is said where the price is set (reprice dialog), not on every card; the price form shows what $1 pays', async () => {
      // mountView sets up every other mock; then remount with a listing whose price is locked for now.
      const setup = await mountView('zh')
      setup.unmount()
      market.getListing.mockImplementation(() => Promise.resolve(view({ next_ask_change_at: '2099-01-01T00:00:00Z' })))
      setActivePinia(createPinia())
      router = await hostedRouter()
      const w = mount(HostedView, { global: { plugins: [i18n, router] }, attachTo: document.body })
      await flushPromises()
      expect((w.get('[data-testid=market-ask-change]').element as HTMLButtonElement).disabled).toBe(true)
      expect(w.find('[data-testid=market-owner-share]').exists()).toBe(false)
      w.unmount()

      // Price form (self use, own-price tier): the share, and what $1 pays once a valid price is typed; unknown share = "—".
      const selfUse = (over: Partial<OwnerMarketView> = {}) =>
        view({ status: 'unlisted', mode: 'self_use', selected_group_id: null, can_list: true, can_unlist: false, ask_rate: null, ask_rank: null, ask_rank_total: null, ...over })
      market.getListing.mockImplementation(() => Promise.resolve(selfUse()))
      setActivePinia(createPinia())
      router = await hostedRouter()
      const f = mount(HostedView, { global: { plugins: [i18n, router] }, attachTo: document.body })
      await flushPromises()
      // The price is set in the share dialog: before a valid price the per-$1 line says "—", never $0.
      await f.get('[data-testid=market-share]').trigger('click')
      expect(f.get('[data-testid=market-ask-per-dollar]').text()).toBe('买家按官方价每用 $1，你得 —')
      expect(f.get('[data-testid=market-share-owner-share]').text()).toBe('你得成交额的 80%（当前分成）')
      await f.get('[data-testid=market-ask-input]').setValue('0.05')
      expect(f.get('[data-testid=market-ask-per-dollar]').text()).toBe('买家按官方价每用 $1，你得 $0.04')
      f.unmount()
      market.getListing.mockImplementation(() => Promise.resolve(selfUse({ owner_share_rate: null })))
      setActivePinia(createPinia())
      router = await hostedRouter()
      const g = mount(HostedView, { global: { plugins: [i18n, router] }, attachTo: document.body })
      await flushPromises()
      // Unknown share: no made-up per-$1 figure ("—"), and the share line says "—" too.
      await g.get('[data-testid=market-share]').trigger('click')
      await g.get('[data-testid=market-ask-input]').setValue('0.05')
      expect(g.get('[data-testid=market-ask-per-dollar]').text()).toBe('买家按官方价每用 $1，你得 —')
      expect(g.get('[data-testid=market-share-owner-share]').text()).toBe('你得成交额的 —（当前分成）')
      g.unmount()

      // Reprice dialog.
      market.getListing.mockImplementation(() => Promise.resolve(view()))
      const r = await mountView('zh')
      await r.get('[data-testid=market-ask-change]').trigger('click')
      await flushPromises()
      expect(r.get('[data-testid=market-reprice-share]').text()).toBe('你得成交额的 80%（当前分成）')
    })

    it('earnings line: a recorded (unsettled) or unreadable transfer shows "—" (never the old Available)', async () => {
      const w = await mountView('en')
      expect(w.get('[data-testid=hosted-earnings-available]').text()).toBe('$23.40')
      const store = useHostedStore()
      store.pendingConvert = { requestId: 'r-1', amount: '5.00' }
      await flushPromises()
      expect(w.get('[data-testid=hosted-earnings-available]').text()).toBe('—')
      expect(w.get('[data-testid=hosted-earnings-frozen]').text()).toBe('—')
      expect(w.get('[data-testid=hosted-earnings-unsure]').text()).toBe('a transfer is being confirmed')
      store.pendingConvert = null
      store.pendingUnreadable = true
      await flushPromises()
      expect(w.get('[data-testid=hosted-earnings-available]').text()).toBe('—')
    })

    it('earnings line: after a transfer settles only a read started after it clears "being confirmed"; an older one cannot', async () => {
      const w = await mountView('en')
      const store = useHostedStore()
      const deferred = () => {
        let resolve!: (v: unknown) => void
        const p = new Promise((r) => (resolve = r))
        return { p, resolve }
      }
      const first = deferred()
      const second = deferred()
      market.earnings.mockReturnValueOnce(first.p).mockReturnValueOnce(second.p)
      store.settledSeq++
      await flushPromises()
      store.settledSeq++
      await flushPromises()
      expect(w.get('[data-testid=hosted-earnings-available]').text()).toBe('—')
      first.resolve({ frozen: '11.8195', available: '23.4012', converted_total: '40', min_convert: '1', as_of: '' })
      await flushPromises()
      expect(w.get('[data-testid=hosted-earnings-available]').text()).toBe('—')
      second.resolve({ frozen: '11.8195', available: '18.4012', converted_total: '45', min_convert: '1', as_of: '' })
      await flushPromises()
      expect(w.get('[data-testid=hosted-earnings-available]').text()).toBe('$18.40')
      expect(w.find('[data-testid=hosted-earnings-unsure]').exists()).toBe(false)
    })

    it('earnings line: a failed read keeps the line with "—" and the way to the earnings tab', async () => {
      hosted.listOwnedAccounts.mockResolvedValue([account()])
      hosted.listApplications.mockResolvedValue([])
      hosted.selfOnboardConfig.mockResolvedValue(ON)
      market.getListing.mockImplementation(() => Promise.resolve(view()))
      market.earnings.mockRejectedValue({ status: 500, message: 'x' })
      setActivePinia(createPinia())
      i18n.global.locale.value = 'en'
      router = await hostedRouter()
      const w = mount(HostedView, { global: { plugins: [i18n, router] }, attachTo: document.body })
      await flushPromises()
      expect(w.get('[data-testid=hosted-earnings-available]').text()).toBe('—')
      expect(w.get('[data-testid=hosted-earnings-unsure]').text()).toBe('could not be read')
      await w.get('[data-testid=hosted-earnings-open]').trigger('click')
      await flushPromises()
      expect(router.currentRoute.value.query).toEqual({ tab: 'earnings' })
    })
  })

  describe('confirmation round', () => {
    it('earnings line: clearing an unreadable transfer record re-reads the summary and keeps "—" until that read answers', async () => {
      const w = await mountView('en')
      const store = useHostedStore()
      store.pendingUnreadable = true
      await flushPromises()
      expect(w.get('[data-testid=hosted-earnings-available]').text()).toBe('—')
      let resolve!: (v: unknown) => void
      market.earnings.mockReturnValueOnce(new Promise((r) => (resolve = r)))
      const reads = market.earnings.mock.calls.length
      // Cleared after checking the ledger: no settled outcome, settledSeq does not move.
      const seq = store.settledSeq
      store.pendingUnreadable = false
      await flushPromises()
      expect(store.settledSeq).toBe(seq)
      expect(market.earnings.mock.calls.length).toBe(reads + 1)
      expect(w.get('[data-testid=hosted-earnings-available]').text()).toBe('—')
      resolve({ frozen: '11.8195', available: '20.0000', converted_total: '43.4012', min_convert: '1', as_of: '' })
      await flushPromises()
      expect(w.get('[data-testid=hosted-earnings-available]').text()).toBe('$20.00')
    })

    const fixed = { group_id: 4, name: 'Max fixed', rate_multiplier: 1.6, available: true, admin_member: false, pricing: 'fixed' }
    const ask = { group_id: 7, name: 'Max', rate_multiplier: 1, available: true, admin_member: false, pricing: 'ask', ask_min: '0.0300', ask_max: '0.3000', ask_step: '0.0100' }
    const selfUse = (tiers: OwnerMarketView['allowed_tiers']) =>
      view({ status: 'unlisted', mode: 'self_use', selected_group_id: null, can_list: true, can_unlist: false, ask_rate: null, ask_rank: null, ask_rank_total: null, allowed_tiers: tiers })
    async function rulesFor(v: OwnerMarketView) {
      const setup = await mountView('en')
      setup.unmount()
      market.getListing.mockImplementation(() => Promise.resolve(v))
      setActivePinia(createPinia())
      router = await hostedRouter()
      const w = mount(HostedView, { global: { plugins: [i18n, router] }, attachTo: document.body })
      await flushPromises()
      const text = w.get('[data-testid=hosted-rule-share]').text()
      w.unmount()
      return text
    }

    it('"your price" only when what can actually be picked is own-price: a live fixed option + a disabled own-price one is neutral', async () => {
      expect(await rulesFor(selfUse([fixed, { ...ask, available: false }]))).toBe("A shared account serves buyers; your own keys can't use it meanwhile.")
      // Mixed (both pickable): neutral too.
      expect(await rulesFor(selfUse([fixed, ask]))).toBe("A shared account serves buyers; your own keys can't use it meanwhile.")
      // Own price closed site-wide: neutral.
      expect(await rulesFor({ ...selfUse([ask]), free_pricing_enabled: false })).toBe("A shared account serves buyers; your own keys can't use it meanwhile.")
      // Only an own-price option, open: "your price".
      expect(await rulesFor(selfUse([ask]))).toBe("A shared account serves buyers at your price; your own keys can't use it meanwhile.")
    })
  })

  describe('final round', () => {
    it('earnings line: valid record → unreadable → cleared; older reads answering late never bring the figures back, only the read sent after the last change does', async () => {
      const w = await mountView('en')
      const store = useHostedStore()
      expect(w.get('[data-testid=hosted-earnings-available]').text()).toBe('$23.40')
      const deferred = () => {
        let resolve!: (v: unknown) => void
        const p = new Promise((r) => (resolve = r))
        return { p, resolve }
      }
      const reads = [deferred(), deferred(), deferred()]
      market.earnings.mockReturnValueOnce(reads[0].p).mockReturnValueOnce(reads[1].p).mockReturnValueOnce(reads[2].p)
      const before = market.earnings.mock.calls.length

      store.pendingConvert = { requestId: 'r-1', amount: '5.00' }
      await flushPromises()
      expect(w.get('[data-testid=hosted-earnings-available]').text()).toBe('—')
      store.pendingConvert = null
      store.pendingUnreadable = true
      await flushPromises()
      expect(w.get('[data-testid=hosted-earnings-available]').text()).toBe('—')
      store.pendingUnreadable = false
      await flushPromises()
      // One read per change.
      expect(market.earnings.mock.calls.length).toBe(before + 3)
      expect(w.get('[data-testid=hosted-earnings-available]').text()).toBe('—')

      const summary = (available: string) => ({ frozen: '11.8195', available, converted_total: '40', min_convert: '1', as_of: '' })
      // The reads sent before the last change answer late: still "—".
      reads[0].resolve(summary('23.4012'))
      await flushPromises()
      reads[1].resolve(summary('23.4012'))
      await flushPromises()
      expect(w.get('[data-testid=hosted-earnings-available]').text()).toBe('—')
      // The read sent after the last change: figures again.
      reads[2].resolve(summary('18.4012'))
      await flushPromises()
      expect(w.get('[data-testid=hosted-earnings-available]').text()).toBe('$18.40')
      expect(w.find('[data-testid=hosted-earnings-unsure]').exists()).toBe(false)
    })

    it('"your price" needs every current account read: A own-price + B unreadable is neutral; once B reads own-price too, "your price"', async () => {
      const setup = await mountView('en')
      setup.unmount()
      const b = account({ account_id: 13, display_name: 'Pro spare', application_name: 'Pro spare' })
      hosted.listOwnedAccounts.mockResolvedValue([account(), b])
      market.getListing.mockImplementation((id: number) => (id === 13 ? Promise.reject({ status: 500, message: 'x' }) : Promise.resolve(view({ account_id: id }))))
      setActivePinia(createPinia())
      router = await hostedRouter()
      const w = mount(HostedView, { global: { plugins: [i18n, router] }, attachTo: document.body })
      await flushPromises()
      expect(w.find('[data-testid=market-error-13]').exists()).toBe(true)
      expect(w.get('[data-testid=hosted-rule-share]').text()).toBe("A shared account serves buyers; your own keys can't use it meanwhile.")
      market.getListing.mockImplementation((id: number) => Promise.resolve(view({ account_id: id })))
      await w.get('[data-testid=market-error-13] button').trigger('click')
      await flushPromises()
      expect(w.get('[data-testid=hosted-rule-share]').text()).toBe("A shared account serves buyers at your price; your own keys can't use it meanwhile.")
    })
  })

  describe('English', () => {
    it('my accounts: no CJK or curly quotes anywhere on the page; the rules are one line linking the owner terms', async () => {
      const w = await mountView('en')
      expect(w.text()).not.toMatch(NOT_ENGLISH)
      const rules = w.get('[data-testid=hosted-rules]')
      expect(rules.text()).toBe("A shared account serves buyers at your price; your own keys can't use it meanwhile. You can switch between self-use and shared once every 24 hours. Terms for account owners")
      const link = rules.get('[data-testid=hosted-terms-link]')
      expect(link.attributes('href')).toBe('/terms')
      expect(link.text()).toBe('Terms for account owners')
      // No "ask tier" / "cap" / "rate factor" jargon in owner copy.
      expect(w.text()).not.toMatch(/ask tier|\bcap\b|rate factor|sell price/i)
      // The card: one 自用 | 共享 choice, the price and its range.
      const block = w.get('[data-testid=market-12]')
      expect(block.get('[data-testid=market-state]').text()).toBe('Shared')
      expect(block.get('[data-testid=market-self-use]').text()).toBe('Self-use')
      expect(block.get('[data-testid=market-ask-current]').text()).toContain('Your price 4% of the official price')
      expect(block.find('[data-testid=market-ask-current-range]').exists()).toBe(false)
      // The earnings line on top: available and on hold, never 0 for an unknown.
      expect(w.get('[data-testid=hosted-earnings-available]').text()).toBe('$23.40')
      expect(w.get('[data-testid=hosted-earnings-frozen]').text()).toBe('$11.82')
      await w.get('[data-testid=hosted-more-12]').trigger('click')
      await flushPromises()
      expect(w.get('[data-testid=hosted-more-menu-12]').text()).not.toMatch(NOT_ENGLISH)
    })

    it('earnings and add-an-account tabs: no CJK or curly quotes either', async () => {
      const e = await mountView('en', { tab: 'earnings' })
      expect(e.get('[data-testid=earnings-available]').text()).toBe('$23.40')
      expect(e.get('[data-testid=earnings-frozen]').text()).toBe('$11.82')
      expect(e.get('[data-testid=earnings-total]').text()).toBe('$75.22')
      expect(e.get('[data-testid=earnings-converted]').text()).toBe('$40.00')
      expect(e.text()).not.toMatch(NOT_ENGLISH)
      e.unmount()
      const a = await mountView('en', { tab: 'add' })
      expect(a.get('[data-testid=onboard-risk]').text()).not.toMatch(NOT_ENGLISH)
      expect(a.text()).not.toMatch(NOT_ENGLISH)
    })

    it('an unreadable earnings figure reads "—" in the total, never $0', async () => {
      const w = await mountView('en', { tab: 'earnings' })
      w.unmount()
      market.earnings.mockResolvedValue({ frozen: 'x', available: '1', converted_total: '0', min_convert: '1', as_of: '' })
      setActivePinia(createPinia())
      router = await hostedRouter({ tab: 'earnings' })
      const again = mount(HostedView, { global: { plugins: [i18n, router] }, attachTo: document.body })
      await flushPromises()
      expect(again.get('[data-testid=earnings-total]').text()).toBe('—')
      expect(again.get('[data-testid=earnings-frozen]').text()).toBe('—')
    })
  })
})
