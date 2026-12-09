import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { i18n } from '@/i18n'
import type { OwnedAccount } from '@/api'
import type { MarketTierOption, OwnerEarnings, OwnerMarketView } from '@/api/market'

const hosted = vi.hoisted(() => ({
  listOwnedAccounts: vi.fn(),
  listOwnedAccountUsage: vi.fn(),
  selfOnboardConfig: vi.fn(),
  listApplications: vi.fn(),
  setOwnerState: vi.fn()
}))
const market = vi.hoisted(() => ({ getListing: vi.fn(), setListing: vi.fn(), earnings: vi.fn(), entries: vi.fn(), convert: vi.fn(), daily: vi.fn() }))
vi.mock('@/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api')>()
  return { ...actual, hostedApi: hosted }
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
import { intlLocale } from '@/i18n'
import { whenWithRelative } from '@/lib/format'
import { useAuthStore } from '@/stores/auth'
import { useAppStore } from '@/stores/app'

function account(over: Partial<OwnedAccount> = {}): OwnedAccount {
  return {
    account_id: 11,
    current: true,
    display_name: '我的 Max 号',
    platform: 'anthropic',
    type: 'setup-token',
    status: 'available',
    updated_at: null,
    stale: false,
    windows: [],
    last_24h: null,
    last_7d: null,
    owner_paused: false,
    withdraw_requested: false,
    ...over
  }
}

const ASK: MarketTierOption = { group_id: 7, name: 'T3-自由', rate_multiplier: 1, available: true, admin_member: false, pricing: 'ask', ask_min: '0.2000', ask_max: '0.6000', ask_step: '0.0500' }
const FIXED: MarketTierOption = { group_id: 4, name: 'T2-Max', rate_multiplier: 1.6, available: true, admin_member: false, pricing: 'fixed', ask_min: null, ask_max: null, ask_step: null }

function view(over: Partial<OwnerMarketView> = {}): OwnerMarketView {
  return {
    account_id: 11,
    market_enabled: true,
    status: 'unlisted',
    selected_group_id: null,
    version: 2,
    plan: 'max',
    mode: 'self_use',
    cooldown_hours: 24,
    next_switch_at: null,
    allowed_tiers: [ASK],
    unavailable_reasons: [],
    can_list: true,
    can_unlist: false,
    upstream_windows: [],
    ask_rate: null,
    next_ask_change_at: null,
    free_pricing_enabled: true,
    ...over
  }
}

const LISTED = view({ status: 'listed', mode: 'shared', selected_group_id: 7, version: 3, can_list: false, can_unlist: true, ask_rate: '0.3500' })
const ZERO: OwnerEarnings = { frozen: '0', available: '0', converted_total: '0', min_convert: '1', as_of: '2026-11-19T00:00:00Z' }
const SOME: OwnerEarnings = { frozen: '1.2', available: '0', converted_total: '0', min_convert: '1', as_of: '2026-11-19T00:00:00Z' }

/** "12/02 09:16（约 23 小时后）" as the page writes it. */
const when = (iso: string) => whenWithRelative(iso, intlLocale(), i18n.global.t)

async function mountView(v: OwnerMarketView, earnings: OwnerEarnings = ZERO, query: Record<string, string> = {}) {
  hosted.listOwnedAccounts.mockResolvedValue([account()])
  market.getListing.mockResolvedValue(v)
  market.earnings.mockResolvedValue(earnings)
  setActivePinia(createPinia())
  i18n.global.locale.value = 'zh'
  useAuthStore().user = { id: 7, username: 'o', email: 'o@example.com', role: 'user', balance: 0, concurrency: 1, status: 'active', allowed_groups: null, created_at: '', updated_at: '' }
  const w = mount(HostedView, { global: { plugins: [i18n, await hostedRouter(query)] }, attachTo: document.body })
  await flushPromises()
  return w
}

enableAutoUnmount(afterEach)

describe('HostedView free pricing (自由价)', () => {
  beforeEach(() => {
    Object.values(hosted).forEach((f) => f.mockReset())
    Object.values(market).forEach((f) => f.mockReset())
    hosted.listOwnedAccountUsage.mockResolvedValue({ items: [], next_cursor: null })
    hosted.selfOnboardConfig.mockResolvedValue({ enabled: false, exchange_proxy_configured: false, max_pending: 3 })
    hosted.listApplications.mockResolvedValue([])
    market.entries.mockResolvedValue({ items: [], next_cursor: null })
    market.daily.mockRejectedValue({ status: 404, message: 'not found' })
    localStorage.clear()
    HTMLDialogElement.prototype.showModal ??= function (this: HTMLDialogElement) {
      this.open = true
    }
    HTMLDialogElement.prototype.close ??= function (this: HTMLDialogElement) {
      this.open = false
    }
  })

  const card = (w: Awaited<ReturnType<typeof mountView>>) => w.get('[data-testid=market-11]')
  const dialogs = () => Array.from(document.querySelectorAll<HTMLDialogElement>('[data-testid=market-11] dialog'))
  const openDialog = () => dialogs().find((d) => d.hasAttribute('open')) ?? null

  it('the picker shows each tier with its pricing; with free pricing closed the ask tier cannot be picked', async () => {
    const w = await mountView(view({ allowed_tiers: [FIXED, ASK] }))
    expect(card(w).get('[data-testid=market-tier-price-4]').text()).toBe('固定价 ×1.6')
    expect(card(w).get('[data-testid=market-tier-price-7]').text()).toBe('自由价（区间 0.20–0.60，步长 0.05）')
    // The rules are one line on top with the owner terms (the long per-case rules live there, not here or on the card).
    // Mixed plan (fixed and own-price both pickable): the neutral wording.
    expect(w.get('[data-testid=hosted-rules]').text()).toBe('共享的号给买家用，这期间你自己的 Key 用不了它。自用和共享每 24 小时只能切换一次。号主条款')
    expect(w.get('[data-testid=hosted-rules] [data-testid=hosted-terms-link]').attributes('href')).toBe('/terms')
    expect(card(w).find('[data-testid=hosted-rules]').exists()).toBe(false)

    const closed = await mountView(view({ allowed_tiers: [FIXED, ASK], free_pricing_enabled: false }))
    const radio = closed.get('[data-testid=market-11] [data-testid=market-tier-7] input').element as HTMLInputElement
    expect(radio.disabled).toBe(true)
    expect(closed.get('[data-testid=market-11] [data-testid=market-tier-7]').text()).toContain('自由定价暂未开放')
    // The fixed tier is the only pickable one: preselected, sharing there works.
    expect((closed.get('[data-testid=market-11] [data-testid=market-tier-4] input').element as HTMLInputElement).checked).toBe(true)
    expect(closed.find('[data-testid=market-11] [data-testid=market-ask-form]').exists()).toBe(false)
  })

  it('one ask tier: the sell price is required and checked (decimals, range, grid) before 开始共享', async () => {
    const w = await mountView(view())
    // The price form says the range and the unit (no separate tier line repeating the range); the confirmation names the tier.
    expect(card(w).find('[data-testid=market-sell-tier]').exists()).toBe(false)
    expect(card(w).get('[data-testid=market-ask-hint]').text()).toBe('区间 0.20–0.60，步长 0.05')
    expect(card(w).get('[data-testid=market-ask-unit]').text()).toBe('× 官方价')
    // No "fill the price first" line: the disabled 共享 next to an empty price says it.
    expect(card(w).find('[data-testid=market-ask-next]').exists()).toBe(false)
    const share = () => card(w).get('[data-testid=market-share]').element as HTMLButtonElement
    expect(share().disabled).toBe(true)
    expect(card(w).find('[data-testid=market-ask-error]').exists()).toBe(false)

    const input = card(w).get('[data-testid=market-ask-input]')
    for (const [typed, msg] of [
      ['abc', '请输入大于 0 的数字，例如 0.35。'],
      ['0', '请输入大于 0 的数字，例如 0.35。'],
      ['0.35001', '卖价最多 4 位小数。'],
      ['0.65', '卖价不在允许范围内：区间 0.20–0.60，步长 0.05。'],
      ['0.15', '卖价不在允许范围内：区间 0.20–0.60，步长 0.05。'],
      ['0.33', '卖价要从最低价起按步长取值：区间 0.20–0.60，步长 0.05。']
    ] as const) {
      await input.setValue(typed)
      expect(card(w).get('[data-testid=market-ask-error]').text()).toBe(msg)
      expect(share().disabled).toBe(true)
    }
    await input.setValue('')
    expect(card(w).get('[data-testid=market-ask-error]').text()).toBe('请填写卖价。')

    // Boundaries: min and max (on the grid) are valid.
    for (const ok of ['0.2', '0.60', '0.3500']) {
      await input.setValue(ok)
      expect(card(w).find('[data-testid=market-ask-error]').exists()).toBe(false)
      expect(share().disabled).toBe(false)
    }
  })

  it('开始共享 into an ask tier confirms tier and price, then sends {listed:true, group_id, ask_rate}', async () => {
    const w = await mountView(view())
    market.setListing.mockResolvedValue(view({ status: 'listed', mode: 'shared', selected_group_id: 7, version: 3, can_list: false, can_unlist: true, ask_rate: '0.3500', next_ask_change_at: '2099-01-01T00:00:00Z' }))
    await card(w).get('[data-testid=market-ask-input]').setValue('0.3500')
    await card(w).get('[data-testid=market-share]').trigger('click')
    expect(openDialog()).not.toBeNull()
    expect(card(w).get('[data-testid=market-confirm-tier]').text()).toBe('出售方式：T3-自由 · 自由价（区间 0.20–0.60，步长 0.05）')
    expect(card(w).get('[data-testid=market-confirm-ask]').text()).toBe('卖价：官方价的 35%')
    expect(card(w).get('[data-testid=market-confirm-ask-note]').text()).toBe('共享后也可以改卖价，两次改价之间有最短间隔。')
    await card(w).findAll('dialog')[0].get('.btn-primary').trigger('click')
    await flushPromises()
    expect(market.setListing).toHaveBeenCalledWith(11, { listed: true, group_id: 7, ask_rate: '0.35' })
    // Listed: the current price; the price set when listing starts the change interval.
    expect(card(w).get('[data-testid=market-ask-rate]').text()).toBe('官方价的 35%')
    expect(card(w).find('[data-testid=market-mode-hint]').exists()).toBe(false)
    expect((card(w).get('[data-testid=market-ask-change]').element as HTMLButtonElement).disabled).toBe(true)
    expect(card(w).get('[data-testid=market-next-ask]').text()).toBe(`下次可改价：${when('2099-01-01T00:00:00Z')}`)
  })

  it('the sell price typed is re-checked when the confirmation is sent: a changed range sends nothing', async () => {
    const w = await mountView(view())
    await card(w).get('[data-testid=market-ask-input]').setValue('0.55')
    await card(w).get('[data-testid=market-share]').trigger('click')
    market.getListing.mockResolvedValueOnce(view({ allowed_tiers: [{ ...ASK, ask_max: '0.5000' }] }))
    const { useHostedStore } = await import('@/stores/hosted')
    useHostedStore().notifyListingChanged(11)
    await flushPromises()
    await card(w).findAll('dialog')[0].get('.btn-primary').trigger('click')
    await flushPromises()
    expect(market.setListing).not.toHaveBeenCalled()
    expect(card(w).get('[data-testid=market-error]').text()).toBe('出售方式已变化，请重新确认。')
  })

  it('free pricing closed with one ask tier: no price input, the share button stays off', async () => {
    const w = await mountView(view({ free_pricing_enabled: false }))
    expect(card(w).get('[data-testid=market-sell-tier]').text()).toContain('· 自由定价暂未开放')
    expect(card(w).find('[data-testid=market-ask-form]').exists()).toBe(false)
    expect((card(w).get('[data-testid=market-share]').element as HTMLButtonElement).disabled).toBe(true)
  })

  it('a refused listing: MARKET_FREE_PRICING_DISABLED and MARKET_ASK_INVALID (range from metadata) say what to do', async () => {
    const w = await mountView(view())
    market.setListing.mockRejectedValueOnce({ status: 400, reason: 'MARKET_FREE_PRICING_DISABLED', message: 'x' })
    await card(w).get('[data-testid=market-ask-input]').setValue('0.4')
    await card(w).get('[data-testid=market-share]').trigger('click')
    await card(w).findAll('dialog')[0].get('.btn-primary').trigger('click')
    await flushPromises()
    expect(card(w).get('[data-testid=market-error]').text()).toBe('自由定价暂未开放；已共享的号可以随时切回自用。')
    expect(market.getListing).toHaveBeenCalledTimes(2)

    market.setListing.mockRejectedValueOnce({ status: 400, reason: 'MARKET_ASK_INVALID', message: 'x', metadata: { min: '0.3000', max: '0.5000', step: '0.1000' } })
    await card(w).get('[data-testid=market-share]').trigger('click')
    await card(w).findAll('dialog')[0].get('.btn-primary').trigger('click')
    await flushPromises()
    expect(card(w).get('[data-testid=market-error]').text()).toBe('卖价不在允许范围内（区间 0.30–0.50，步长 0.10），请重新填写。')

    // Without readable metadata the tier's own range is named.
    market.setListing.mockRejectedValueOnce({ status: 400, reason: 'MARKET_ASK_INVALID', message: 'x' })
    await card(w).get('[data-testid=market-share]').trigger('click')
    await card(w).findAll('dialog')[0].get('.btn-primary').trigger('click')
    await flushPromises()
    expect(card(w).get('[data-testid=market-error]').text()).toBe('卖价不在允许范围内（区间 0.20–0.60，步长 0.05），请重新填写。')
  })

  it('改价 while listed: the dialog says only later requests are affected; same price is refused here; a new one is sent', async () => {
    const w = await mountView(LISTED)
    expect(card(w).get('[data-testid=market-ask-current]').text()).toContain('当前卖价 官方价的 35%')
    expect(card(w).find('[data-testid=market-next-ask]').exists()).toBe(false)
    const notify = vi.spyOn(useAppStore(), 'notify')
    await card(w).get('[data-testid=market-ask-change]').trigger('click')
    await flushPromises()
    const dialog = openDialog()
    expect(dialog?.textContent).toContain('新卖价只影响之后的请求。改价不算共享/自用切换，不受「每 24 小时只能切换一次」的限制。')
    const input = card(w).get('[data-testid=market-reprice-input]')
    expect((input.element as HTMLInputElement).value).toBe('0.35')
    // Next to the input: its unit and the range in multiples; the read-only current price in percent, no range.
    expect(card(w).get('[data-testid=market-reprice-unit]').text()).toBe('× 官方价')
    expect(card(w).get('[data-testid=market-reprice-range]').text()).toMatch(/^区间 0\.\d+–0\.\d+，步长 0\.\d+$/)
    expect(card(w).get('[data-testid=market-reprice-current]').text()).toBe('当前卖价 官方价的 35%')
    expect(card(w).find('[data-testid=market-ask-current-range]').exists()).toBe(false)

    const confirm = () => card(w).findAll('dialog')[1].get('.btn-primary').trigger('click')
    await confirm()
    expect(card(w).get('[data-testid=market-reprice-error]').text()).toBe('新卖价与当前卖价相同。')
    await input.setValue('0.37')
    await confirm()
    expect(card(w).get('[data-testid=market-reprice-error]').text()).toBe('卖价要从最低价起按步长取值：区间 0.20–0.60，步长 0.05。')
    expect(market.setListing).not.toHaveBeenCalled()

    market.setListing.mockResolvedValue({ ...LISTED, version: 4, ask_rate: '0.4000', next_ask_change_at: '2099-01-01T00:00:00Z' })
    await input.setValue('0.40')
    await confirm()
    await flushPromises()
    expect(market.setListing).toHaveBeenCalledWith(11, { listed: true, group_id: 7, ask_rate: '0.4' })
    expect(openDialog()).toBeNull()
    expect(card(w).get('[data-testid=market-ask-rate]').text()).toBe('官方价的 40%')
    expect(notify).toHaveBeenCalledWith('ok', '卖价已改为官方价的 40%。')
    expect((card(w).get('[data-testid=market-ask-change]').element as HTMLButtonElement).disabled).toBe(true)
  })

  it('改价 re-reads the listing first: an account switched back to 自用 elsewhere is never listed again by a stale dialog', async () => {
    const w = await mountView(LISTED)
    await card(w).get('[data-testid=market-ask-change]').trigger('click')
    await flushPromises()
    await card(w).get('[data-testid=market-reprice-input]').setValue('0.45')
    // Another tab took it back to 自用 meanwhile (this page has not seen it yet).
    market.getListing.mockResolvedValueOnce(view({ version: 4 }))
    await card(w).findAll('dialog')[1].get('.btn-primary').trigger('click')
    await flushPromises()
    expect(market.setListing).not.toHaveBeenCalled()
    expect(openDialog()).toBeNull()
    expect(card(w).get('[data-testid=market-error]').text()).toBe('共享状态刚有变化，请看清后重新操作。')
    expect(card(w).get('[data-testid=market-state]').text()).toBe('自用')
  })

  it('改价 re-checks the fresh view: market closed, free pricing closed or a new change time send nothing (the 共享/自用 cooldown does not block)', async () => {
    const at = '2099-03-03T00:00:00Z'
    for (const [fresh, text] of [
      [{ ...LISTED, market_enabled: false, unavailable_reasons: ['market_disabled'] }, '共享市场暂未开放，暂时不能改价；可以随时切回自用。'],
      [{ ...LISTED, free_pricing_enabled: false }, '自由定价暂未开放；已共享的号可以随时切回自用。'],
      [{ ...LISTED, next_ask_change_at: at }, `还不能改价，下次可改价：${when(at)}`]
    ] as const) {
      market.setListing.mockReset()
      const w = await mountView(LISTED)
      await card(w).get('[data-testid=market-ask-change]').trigger('click')
      await flushPromises()
      await card(w).get('[data-testid=market-reprice-input]').setValue('0.45')
      market.getListing.mockResolvedValueOnce(fresh)
      await card(w).findAll('dialog')[1].get('.btn-primary').trigger('click')
      await flushPromises()
      expect(market.setListing).not.toHaveBeenCalled()
      expect(card(w).get('[data-testid=market-error]').text()).toBe(text)
      w.unmount()
    }
    // A pending 共享/自用 switch time does not stop a price change.
    market.setListing.mockReset()
    market.setListing.mockResolvedValue({ ...LISTED, version: 4, ask_rate: '0.4500' })
    const pendingSwitch = { ...LISTED, next_switch_at: '2099-01-01T00:00:00Z', can_unlist: false, unavailable_reasons: ['switch_cooldown'] }
    const w = await mountView(pendingSwitch)
    await card(w).get('[data-testid=market-ask-change]').trigger('click')
    await flushPromises()
    await card(w).get('[data-testid=market-reprice-input]').setValue('0.45')
    await card(w).findAll('dialog')[1].get('.btn-primary').trigger('click')
    await flushPromises()
    expect(market.setListing).toHaveBeenCalledWith(11, { listed: true, group_id: 7, ask_rate: '0.45' })
  })

  it('改价 is off while the sharing market is closed (switching back stays open)', async () => {
    const w = await mountView({ ...LISTED, market_enabled: false, unavailable_reasons: ['market_disabled'] })
    expect((card(w).get('[data-testid=market-ask-change]').element as HTMLButtonElement).disabled).toBe(true)
    expect((card(w).get('[data-testid=market-self-use]').element as HTMLButtonElement).disabled).toBe(false)
  })

  it('429 MARKET_ASK_CHANGE_TOO_SOON shows the time from metadata (not the 共享/自用 cooldown) and reads the view again', async () => {
    const w = await mountView(LISTED)
    const at = '2099-02-02T03:04:05Z'
    market.setListing.mockRejectedValueOnce({ status: 429, reason: 'MARKET_ASK_CHANGE_TOO_SOON', message: 'x', metadata: { next_ask_change_at: at } })
    // The read when the dialog opens (unchanged) …
    await card(w).get('[data-testid=market-ask-change]').trigger('click')
    await flushPromises()
    // … then the check before the PUT (unchanged), then the re-read after the refusal.
    market.getListing.mockResolvedValueOnce(LISTED).mockResolvedValueOnce({ ...LISTED, next_ask_change_at: at })
    await card(w).get('[data-testid=market-reprice-input]').setValue('0.45')
    await card(w).findAll('dialog')[1].get('.btn-primary').trigger('click')
    await flushPromises()
    expect(card(w).get('[data-testid=market-error]').text()).toBe(`还不能改价，下次可改价：${when(at)}`)
    expect(market.getListing).toHaveBeenCalledTimes(4)
    expect(card(w).get('[data-testid=market-next-ask]').text()).toBe(`下次可改价：${when(at)}`)
    expect((card(w).get('[data-testid=market-ask-change]').element as HTMLButtonElement).disabled).toBe(true)
    // The 共享/自用 switch is not affected.
    expect((card(w).get('[data-testid=market-self-use]').element as HTMLButtonElement).disabled).toBe(false)
  })

  it('改价 unlocks by itself when next_ask_change_at passes', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout', 'Date'] })
    try {
      vi.setSystemTime(new Date('2026-11-28T10:00:00Z'))
      const w = await mountView({ ...LISTED, next_ask_change_at: '2026-11-28T10:30:00Z' })
      expect((card(w).get('[data-testid=market-ask-change]').element as HTMLButtonElement).disabled).toBe(true)
      await vi.advanceTimersByTimeAsync(31 * 60_000 + 2000)
      expect((card(w).get('[data-testid=market-ask-change]').element as HTMLButtonElement).disabled).toBe(false)
      expect(card(w).find('[data-testid=market-next-ask]').exists()).toBe(false)
    } finally {
      vi.useRealTimers()
    }
  })

  it('listed while free pricing is closed: no 改价, but switching back to 自用 stays open', async () => {
    // Taking an ask listing back is not under the cooldown: can_unlist alone decides, a pending next_switch_at is not shown as a wait.
    const w = await mountView({ ...LISTED, free_pricing_enabled: false, next_switch_at: '2099-01-01T00:00:00Z', unavailable_reasons: ['switch_cooldown'] })
    expect(card(w).find('[data-testid=market-next-switch]').exists()).toBe(false)
    expect(card(w).find('[data-testid=market-reasons]').exists()).toBe(false)
    expect(card(w).get('[data-testid=market-cooldown-rule]').text()).toBe('现在可以随时切回自用；之后重新共享仍受每 24 小时只能切换一次的限制')
    expect((card(w).get('[data-testid=market-ask-change]').element as HTMLButtonElement).disabled).toBe(true)
    expect(card(w).get('[data-testid=market-ask-closed]').text()).toBe('自由定价暂未开放，暂时不能改价；可以随时切回自用。')
    expect(card(w).get('[data-testid=market-mode-hint]').text()).toBe('共享中，当前不接新请求。')
    expect((card(w).get('[data-testid=market-self-use]').element as HTMLButtonElement).disabled).toBe(false)
    market.setListing.mockResolvedValue(view({ free_pricing_enabled: false, version: 4 }))
    await card(w).get('[data-testid=market-self-use]').trigger('click')
    await card(w).findAll('dialog')[0].get('.btn-primary').trigger('click')
    await flushPromises()
    expect(market.setListing).toHaveBeenCalledWith(11, { listed: false })
  })

  it('the earnings ledger shows the sell price of each free-price sale', async () => {
    market.entries.mockResolvedValue({
      items: [
        { id: 1, kind: 'accrue', amount: '0.8', status: 'frozen', available_at: null, created_at: '2026-11-20T00:00:00Z', account_id: 11, model: 'claude', ask_rate: '0.3500' },
        { id: 2, kind: 'accrue', amount: '0.5', status: 'frozen', available_at: null, created_at: '2026-11-20T00:00:00Z', account_id: 11, model: 'claude', ask_rate: null }
      ],
      next_cursor: null
    })
    const w = await mountView(LISTED, SOME, { tab: 'earnings' })
    const rows = w.findAll('[data-testid=earnings-row]')
    expect(rows).toHaveLength(2)
    expect(rows[0].get('[data-testid=earnings-ask-rate]').text()).toBe('成交价 ×0.35')
    expect(rows[1].find('[data-testid=earnings-ask-rate]').exists()).toBe(false)
  })
})
