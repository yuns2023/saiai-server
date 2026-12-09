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
// The price dialogs name the tier's model multipliers from my groups (the tier's group, here id 7).
const groups = vi.hoisted(() => ({ available: vi.fn(), rates: vi.fn() }))
vi.mock('@/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api')>()
  return { ...actual, hostedApi: hosted, groupsApi: groups }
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
    application_name: '我的 Max 号',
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
    groups.available.mockResolvedValue([{ id: 7, name: 'T3-自由', platform: 'anthropic', model_rate_multipliers: { 'claude-fable-*': 2.5 } }])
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
  /** Opens the share dialog from the card (the price and the tier live in it). */
  const openShare = async (w: Awaited<ReturnType<typeof mountView>>) => {
    await card(w).get('[data-testid=market-share]').trigger('click')
    await flushPromises()
  }
  const shareConfirm = (w: Awaited<ReturnType<typeof mountView>>) => card(w).findAll('dialog')[0].get('[data-testid=confirm-dialog-confirm]')
  const dialogs = () => Array.from(document.querySelectorAll<HTMLDialogElement>('[data-testid=market-11] dialog'))
  const openDialog = () => dialogs().find((d) => d.hasAttribute('open')) ?? null

  it('the picker is in the share dialog with each tier and its price; with free pricing closed the ask tier cannot be picked', async () => {
    const w = await mountView(view({ allowed_tiers: [FIXED, ASK] }))
    // The card holds no tier list and no price form: only the 共享 switch that opens the dialog.
    expect(card(w).find('[data-testid=market-tier-4]').exists()).toBe(false)
    expect(card(w).find('[data-testid=market-ask-input]').exists()).toBe(false)
    // The rules are one line on top with the owner terms (the long per-case rules live there, not here or on the card).
    // Mixed plan (fixed and own-price both pickable): the neutral wording.
    expect(w.get('[data-testid=hosted-rules]').text()).toBe('共享的号给买家用，这期间你自己的 Key 用不了它。自用和共享每 24 小时只能切换一次。号主条款')
    expect(w.get('[data-testid=hosted-rules] [data-testid=hosted-terms-link]').attributes('href')).toBe('/terms')
    expect(card(w).find('[data-testid=hosted-rules]').exists()).toBe(false)
    await openShare(w)
    expect(card(w).get('[data-testid=market-tier-price-4]').text()).toBe('固定价：官方价的 160%')
    expect(card(w).get('[data-testid=market-tier-price-7]').text()).toBe('可填 0.20–0.60，每档 0.05')
    // Several tiers, none picked yet: the dialog asks for one and cannot be confirmed.
    expect(card(w).get('[data-testid=market-pick-first]').text()).toBe('请先选择出售方式。')
    expect((shareConfirm(w).element as HTMLButtonElement).disabled).toBe(true)

    const closed = await mountView(view({ allowed_tiers: [FIXED, ASK], free_pricing_enabled: false }))
    await openShare(closed)
    const radio = closed.get('[data-testid=market-11] [data-testid=market-tier-7] input').element as HTMLInputElement
    expect(radio.disabled).toBe(true)
    expect(closed.get('[data-testid=market-11] [data-testid=market-tier-7]').text()).toContain('自由定价暂未开放')
    // The fixed tier is the only pickable one: preselected, sharing there works.
    expect((closed.get('[data-testid=market-11] [data-testid=market-tier-4] input').element as HTMLInputElement).checked).toBe(true)
    expect(closed.find('[data-testid=market-11] [data-testid=market-ask-form]').exists()).toBe(false)
    expect((closed.findAll('[data-testid=market-11] dialog')[0].get('[data-testid=confirm-dialog-confirm]').element as HTMLButtonElement).disabled).toBe(false)
  })

  it('one ask tier: the dialog opens with an empty price; confirm is on only for a valid price (decimals, range, grid, both edges)', async () => {
    const w = await mountView(view({ owner_share_rate: '0.8000' }))
    // Opening does not wait for a price: 共享 is on while the server allows sharing.
    expect(card(w).find('[data-testid=market-sell-tier]').exists()).toBe(false)
    expect((card(w).get('[data-testid=market-share]').element as HTMLButtonElement).disabled).toBe(false)
    await openShare(w)
    expect(openDialog()).not.toBeNull()
    expect(card(w).get('[data-testid=market-ask-range]').text()).toBe('可填 0.20–0.60，每档 0.05')
    expect(card(w).get('[data-testid=market-ask-unit]').text()).toBe('× 官方价')
    // Empty: no percent, no per-$1 amount ("—", never $0), and the confirm is off.
    expect(card(w).get('[data-testid=market-ask-percent]').text()).toBe('= 官方价的 —')
    expect(card(w).get('[data-testid=market-ask-per-dollar]').text()).toBe('买家按官方价每用 $1，你得 —')
    expect(card(w).get('[data-testid=market-share-owner-share]').text()).toBe('你得成交额的 80%（当前分成）')
    const confirm = () => shareConfirm(w).element as HTMLButtonElement
    expect(confirm().disabled).toBe(true)
    expect(card(w).find('[data-testid=market-ask-error]').exists()).toBe(false)

    const input = card(w).get('[data-testid=market-ask-input]')
    for (const [typed, msg, pct] of [
      ['abc', '请输入大于 0 的数字，例如 0.35。', '—'],
      ['0', '请输入大于 0 的数字，例如 0.35。', '—'],
      ['0.35001', '卖价要按档位填写：可填 0.20–0.60，每档 0.05。', '—'],
      ['0.65', '卖价不在允许范围内：可填 0.20–0.60，每档 0.05。', '65%'],
      ['0.15', '卖价不在允许范围内：可填 0.20–0.60，每档 0.05。', '15%'],
      ['0.33', '卖价要按档位填写：可填 0.20–0.60，每档 0.05。', '33%']
    ] as const) {
      await input.setValue(typed)
      expect(card(w).get('[data-testid=market-ask-error]').text()).toBe(msg)
      // The typed number is read as a percent as typed; the per-$1 line waits for a valid price.
      expect(card(w).get('[data-testid=market-ask-percent]').text()).toBe(`= 官方价的 ${pct}`)
      expect(card(w).get('[data-testid=market-ask-per-dollar]').text()).toBe('买家按官方价每用 $1，你得 —')
      expect(confirm().disabled).toBe(true)
    }
    await input.setValue('')
    expect(card(w).get('[data-testid=market-ask-error]').text()).toBe('请填写卖价。')

    // Both edges of the range (on the grid) are valid; the percent and per-$1 lines follow the typed price.
    for (const [ok, pct, amount] of [
      ['0.2', '20%', '$0.16'],
      ['0.60', '60%', '$0.48'],
      ['0.3500', '35%', '$0.28']
    ] as const) {
      await input.setValue(ok)
      expect(card(w).find('[data-testid=market-ask-error]').exists()).toBe(false)
      expect(card(w).get('[data-testid=market-ask-percent]').text()).toBe(`= 官方价的 ${pct}`)
      expect(card(w).get('[data-testid=market-ask-per-dollar]').text()).toBe(`买家按官方价每用 $1，你得 ${amount}`)
      expect(confirm().disabled).toBe(false)
    }
  })

  it('开始共享 names the account, carries the Fable note of the tier, and sends exactly the price frozen at confirm', async () => {
    const w = await mountView(view())
    market.setListing.mockResolvedValue(view({ status: 'listed', mode: 'shared', selected_group_id: 7, version: 3, can_list: false, can_unlist: true, ask_rate: '0.3500', next_ask_change_at: '2099-01-01T00:00:00Z' }))
    await openShare(w)
    const dialog = card(w).findAll('dialog')[0]
    expect(dialog.get('[data-testid=confirm-dialog-title]').text()).toBe('开始共享「我的 Max 号」？')
    expect(dialog.text()).toContain('24 小时内不能切回自用。共享期间你自己的 Key 用不了这个号。')
    // The Fable note comes from the tier's group; its example follows the typed price.
    expect(card(w).get('[data-testid=market-share-model-rates]').text()).toBe('模型倍率：Fable 按 2.5 倍计')
    await card(w).get('[data-testid=market-ask-input]').setValue('0.3500')
    expect(card(w).get('[data-testid=market-share-model-rates]').text()).toBe('模型倍率：Fable 按 2.5 倍计（例：35% → 87.5%）')
    expect(card(w).get('[data-testid=market-confirm-ask-note]').text()).toBe('卖价之后可以改，两次改价之间要隔一段时间。')
    // No rank before listing (there is none yet).
    expect(dialog.find('[data-testid=market-reprice-rank]').exists()).toBe(false)
    let release: (v: OwnerMarketView) => void = () => undefined
    market.setListing.mockImplementationOnce(() => new Promise<OwnerMarketView>((r) => (release = r)))
    await shareConfirm(w).trigger('click')
    // In flight: the field is off and Esc does not close the dialog, so nothing typed now can change what was sent.
    expect((card(w).get('[data-testid=market-ask-input]').element as HTMLInputElement).disabled).toBe(true)
    dialog.element.dispatchEvent(new Event('cancel', { cancelable: true }))
    await flushPromises()
    expect(openDialog()).not.toBeNull()
    release(view({ status: 'listed', mode: 'shared', selected_group_id: 7, version: 3, can_list: false, can_unlist: true, ask_rate: '0.3500', next_ask_change_at: '2099-01-01T00:00:00Z' }))
    await flushPromises()
    expect(market.setListing).toHaveBeenCalledTimes(1)
    expect(market.setListing).toHaveBeenCalledWith(11, { listed: true, group_id: 7, ask_rate: '0.35' })
    // Listed: the current price; the price set when listing starts the change interval.
    expect(card(w).get('[data-testid=market-ask-rate]').text()).toBe('官方价的 35%')
    expect(card(w).find('[data-testid=market-mode-hint]').exists()).toBe(false)
    expect((card(w).get('[data-testid=market-ask-change]').element as HTMLButtonElement).disabled).toBe(true)
    expect(card(w).get('[data-testid=market-next-ask]').text()).toBe(`下次可改价：${when('2099-01-01T00:00:00Z')}`)
  })

  it('the multipliers are read again every time a price dialog opens (a change by an administrator shows up)', async () => {
    const w = await mountView(view())
    const reads = groups.available.mock.calls.length
    await openShare(w)
    expect(card(w).get('[data-testid=market-share-model-rates]').text()).toBe('模型倍率：Fable 按 2.5 倍计')
    await card(w).findAll('dialog')[0].get('[data-testid=confirm-dialog-dismiss]').trigger('click')
    groups.available.mockResolvedValue([{ id: 7, name: 'T3-自由', platform: 'anthropic', model_rate_multipliers: { 'claude-fable-*': 3 } }])
    await openShare(w)
    expect(groups.available.mock.calls.length).toBe(reads + 2)
    expect(card(w).get('[data-testid=market-share-model-rates]').text()).toBe('模型倍率：Fable 按 3 倍计')
  })

  it('the Fable note: no multipliers in the group says nothing; an unreadable group list says it in general words', async () => {
    groups.available.mockResolvedValue([{ id: 7, name: 'T3-自由', platform: 'anthropic', model_rate_multipliers: {} }])
    const none = await mountView(view())
    await openShare(none)
    expect(none.find('[data-testid=market-11] [data-testid=market-share-model-rates]').exists()).toBe(false)
    none.unmount()
    groups.available.mockRejectedValue({ status: 500, message: 'x' })
    const failed = await mountView(view())
    await openShare(failed)
    expect(failed.get('[data-testid=market-11] [data-testid=market-share-model-rates]').text()).toBe('部分模型另按模型倍率计，各套餐的倍率见 Key 页。')
  })

  it('a tier change while the share dialog is open closes it at once, sends nothing and asks to confirm again', async () => {
    const w = await mountView(view())
    await openShare(w)
    await card(w).get('[data-testid=market-ask-input]').setValue('0.55')
    // A re-read that changes nothing about the tiers leaves the dialog alone.
    market.getListing.mockResolvedValueOnce(view())
    const { useHostedStore } = await import('@/stores/hosted')
    useHostedStore().notifyListingChanged(11)
    await flushPromises()
    expect(openDialog()).not.toBeNull()
    // The range changes: the dialog closes and says why.
    market.getListing.mockResolvedValueOnce(view({ allowed_tiers: [{ ...ASK, ask_max: '0.5000' }] }))
    useHostedStore().notifyListingChanged(11)
    await flushPromises()
    expect(openDialog()).toBeNull()
    expect(market.setListing).not.toHaveBeenCalled()
    expect(card(w).get('[data-testid=market-error]').text()).toBe('出售方式已变化，请重新确认。')
    // Opened again: the new range.
    await openShare(w)
    expect(card(w).get('[data-testid=market-ask-range]').text()).toBe('可填 0.20–0.50，每档 0.05')
  })

  it('free pricing closed with one ask tier: no price input, the share button stays off', async () => {
    const w = await mountView(view({ free_pricing_enabled: false }))
    expect(card(w).get('[data-testid=market-sell-tier]').text()).toContain('· 自由定价暂未开放')
    expect(card(w).find('[data-testid=market-ask-form]').exists()).toBe(false)
    expect((card(w).get('[data-testid=market-share]').element as HTMLButtonElement).disabled).toBe(true)
  })

  it('a refused listing: MARKET_FREE_PRICING_DISABLED and MARKET_ASK_INVALID (range from metadata) say what to do', async () => {
    const w = await mountView(view())
    const share = async (price: string) => {
      await openShare(w)
      await card(w).get('[data-testid=market-ask-input]').setValue(price)
      await shareConfirm(w).trigger('click')
      await flushPromises()
    }
    market.setListing.mockRejectedValueOnce({ status: 400, reason: 'MARKET_FREE_PRICING_DISABLED', message: 'x' })
    await share('0.4')
    expect(card(w).get('[data-testid=market-error]').text()).toBe('自由定价暂未开放；已共享的号可以随时切回自用。')
    expect(market.getListing).toHaveBeenCalledTimes(2)

    market.setListing.mockRejectedValueOnce({ status: 400, reason: 'MARKET_ASK_INVALID', message: 'x', metadata: { min: '0.3000', max: '0.5000', step: '0.1000' } })
    await share('0.4')
    expect(card(w).get('[data-testid=market-error]').text()).toBe('卖价不在允许范围内（可填 0.30–0.50，每档 0.10），请重新填写。')

    // Without readable metadata the tier's own range is named.
    market.setListing.mockRejectedValueOnce({ status: 400, reason: 'MARKET_ASK_INVALID', message: 'x' })
    await share('0.4')
    expect(card(w).get('[data-testid=market-error]').text()).toBe('卖价不在允许范围内（可填 0.20–0.60，每档 0.05），请重新填写。')
  })

  it('改价 while listed: the dialog names the account, shows the price lines and the rank with its caveat; same price is refused; a new one is sent', async () => {
    const w = await mountView({ ...LISTED, owner_share_rate: '0.8000', ask_rank: 2, ask_rank_total: 5 })
    expect(card(w).get('[data-testid=market-ask-current]').text()).toContain('当前卖价 官方价的 35%')
    expect(card(w).get('[data-testid=market-rank]').text()).toBe('价格排第 2，共 5 个（第 1 最便宜）')
    expect(card(w).find('[data-testid=market-next-ask]').exists()).toBe(false)
    const notify = vi.spyOn(useAppStore(), 'notify')
    await card(w).get('[data-testid=market-ask-change]').trigger('click')
    await flushPromises()
    const dialog = openDialog()
    expect(dialog?.querySelector('[data-testid=confirm-dialog-title]')?.textContent).toBe('改「我的 Max 号」的卖价')
    expect(dialog?.textContent).toContain('新卖价只对之后的请求生效。改价不算切换，不受 24 小时限制。')
    const input = card(w).get('[data-testid=market-reprice-input]')
    expect((input.element as HTMLInputElement).value).toBe('0.35')
    // Next to the input: its unit, the live percent and the range in multiples; no separate "current price" line.
    expect(card(w).get('[data-testid=market-reprice-unit]').text()).toBe('× 官方价')
    expect(card(w).get('[data-testid=market-reprice-percent]').text()).toBe('= 官方价的 35%')
    expect(card(w).get('[data-testid=market-reprice-range]').text()).toBe('可填 0.20–0.60，每档 0.05')
    expect(card(w).find('[data-testid=market-reprice-current]').exists()).toBe(false)
    expect(card(w).get('[data-testid=market-reprice-per-dollar]').text()).toBe('买家按官方价每用 $1，你得 $0.28')
    expect(card(w).get('[data-testid=market-reprice-share]').text()).toBe('你得成交额的 80%（当前分成）')
    // The rank and its caveat are both visible text (not only a title).
    expect(card(w).get('[data-testid=market-reprice-rank]').text()).toBe('价格排第 2，共 5 个（第 1 最便宜）只按同类共享号的当前价格排序，同价并列；不代表实际分配请求的顺序。')
    expect(card(w).get('[data-testid=market-reprice-model-rates]').text()).toBe('模型倍率：Fable 按 2.5 倍计（例：35% → 87.5%）')

    const confirm = () => card(w).findAll('dialog')[1].get('[data-testid=confirm-dialog-confirm]').trigger('click')
    await confirm()
    expect(card(w).get('[data-testid=market-reprice-error]').text()).toBe('新卖价与当前卖价相同。')
    await input.setValue('0.37')
    expect(card(w).get('[data-testid=market-reprice-per-dollar]').text()).toBe('买家按官方价每用 $1，你得 —')
    await confirm()
    expect(card(w).get('[data-testid=market-reprice-error]').text()).toBe('卖价要按档位填写：可填 0.20–0.60，每档 0.05。')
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

  it('改价 without a rank from the server says "—" for it, never hides the line', async () => {
    const w = await mountView(LISTED)
    await card(w).get('[data-testid=market-ask-change]').trigger('click')
    await flushPromises()
    expect(card(w).get('[data-testid=market-reprice-rank]').text()).toContain('价格排名：—')
    expect(card(w).get('[data-testid=market-reprice-share]').text()).toBe('你得成交额的 —（当前分成）')
  })

  it('English: the share dialog and the 改价 dialog', async () => {
    const w = await mountView(view({ owner_share_rate: '0.8000' }))
    i18n.global.locale.value = 'en'
    await flushPromises()
    await openShare(w)
    expect(card(w).findAll('dialog')[0].get('[data-testid=confirm-dialog-title]').text()).toBe('Share "我的 Max 号"?')
    await card(w).get('[data-testid=market-ask-input]').setValue('0.2')
    expect(card(w).get('[data-testid=market-ask-percent]').text()).toBe('= 20% of the official price')
    expect(card(w).get('[data-testid=market-ask-range]').text()).toBe('Between 0.20 and 0.60, in steps of 0.05')
    expect(card(w).get('[data-testid=market-ask-per-dollar]').text()).toBe('For every $1 of official-price usage, you get $0.16')
    expect(card(w).get('[data-testid=market-share-owner-share]').text()).toBe('You keep 80% of each sale (current rate)')
    expect(card(w).get('[data-testid=market-share-model-rates]').text()).toBe('Model multipliers: Fable models count ×2.5 (e.g. 20% → 50%)')
    expect(card(w).findAll('dialog')[0].get('[data-testid=confirm-dialog-dismiss]').text()).toBe('Cancel')
    i18n.global.locale.value = 'zh'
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
    expect(rows[0].get('[data-testid=earnings-ask-rate]').text()).toBe('卖价 官方价的 35%')
    expect(rows[1].find('[data-testid=earnings-ask-rate]').exists()).toBe(false)
  })
})
