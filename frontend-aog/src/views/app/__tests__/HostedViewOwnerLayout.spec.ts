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
vi.mock('@/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api')>()
  return { ...actual, hostedApi: hosted }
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
  market.earnings.mockResolvedValue({ frozen: '11.8195', available: '23.4012', converted_total: '40', min_convert: '1', as_of: '2026-12-01T10:00:00Z' })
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
      expect(dialog.textContent).toContain('申请停止托管这个号？')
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

    it('a listed price whose range is unknown still says so (never hidden)', async () => {
      // The listed tier is no longer in the plan's list: its range is unknown.
      const w = await mountView('en')
      w.unmount()
      market.getListing.mockImplementation(() => Promise.resolve(view({ allowed_tiers: [] })))
      setActivePinia(createPinia())
      router = await hostedRouter()
      const again = mount(HostedView, { global: { plugins: [i18n, router] }, attachTo: document.body })
      await flushPromises()
      expect(again.get('[data-testid=market-ask-current-range]').text()).toContain('price range set by the site')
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
      expect(again.get('[data-testid=market-sell-tier]').text()).toContain('档位已停用')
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
      expect(w.get('[data-testid=hosted-rule-share]').text()).toBe('Shared accounts serve buyers at the listed price.')
    })
  })

  describe('English', () => {
    it('my accounts: no CJK or curly quotes anywhere on the page; the rules are one line linking the owner terms', async () => {
      const w = await mountView('en')
      expect(w.text()).not.toMatch(NOT_ENGLISH)
      const rules = w.get('[data-testid=hosted-rules]')
      expect(rules.text()).toBe('Shared accounts serve buyers at your price. You can switch between self-use and shared once every 24 hours. Terms for account owners')
      const link = rules.get('[data-testid=hosted-terms-link]')
      expect(link.attributes('href')).toBe('/terms')
      expect(link.text()).toBe('Terms for account owners')
      // No "ask tier" / "cap" / "rate factor" jargon in owner copy.
      expect(w.text()).not.toMatch(/ask tier|\bcap\b|rate factor|sell price/i)
      // The card: one 自用 | 共享 choice, the price and its range.
      const block = w.get('[data-testid=market-12]')
      expect(block.get('[data-testid=market-state]').text()).toBe('Shared')
      expect(block.get('[data-testid=market-self-use]').text()).toBe('Self-use')
      expect(block.get('[data-testid=market-ask-current]').text()).toContain('Your price 0.04× standard price')
      expect(block.get('[data-testid=market-ask-current-range]').text()).toContain('price range 0.03–0.30, steps of 0.01')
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
