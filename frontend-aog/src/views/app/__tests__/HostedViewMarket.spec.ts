import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { i18n } from '@/i18n'
import type { OwnedAccount } from '@/api'
import type { OwnerEarnings, OwnerMarketView } from '@/api/market'

const hosted = vi.hoisted(() => ({
  listOwnedAccounts: vi.fn(),
  listOwnedAccountUsage: vi.fn(),
  selfOnboardConfig: vi.fn(),
  listApplications: vi.fn(),
  setOwnerState: vi.fn()
}))
const market = vi.hoisted(() => ({ getListing: vi.fn(), setListing: vi.fn(), earnings: vi.fn(), entries: vi.fn(), convert: vi.fn(), daily: vi.fn() }))
// The share / 改价 dialogs read my groups for the tier's model multipliers (none here: the dialogs say nothing about them).
const groups = vi.hoisted(() => ({ available: vi.fn(async () => [] as unknown[]), rates: vi.fn(async () => ({})) }))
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
import { useHostedStore } from '@/stores/hosted'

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
    allowed_tiers: [{ group_id: 4, name: 'T2-Max', rate_multiplier: 1.6, available: true, admin_member: false }],
    unavailable_reasons: [],
    can_list: true,
    can_unlist: false,
    upstream_windows: [],
    ...over
  }
}

const TWO_TIERS = [
  { group_id: 3, name: 'T2-Max-A', rate_multiplier: 1.2, available: true, admin_member: false },
  { group_id: 4, name: 'T2-Max', rate_multiplier: 1.6, available: true, admin_member: false }
]
const NEXT = '2026-11-29T10:00:00Z'
const SHARED = view({ status: 'listed', mode: 'shared', selected_group_id: 4, version: 3, can_list: false, can_unlist: true })
const NOT_CONFIGURED = view({ status: 'not_configured', version: 0, plan: null, allowed_tiers: [], unavailable_reasons: ['not_configured'], can_list: false })
const ZERO: OwnerEarnings = { frozen: '0', available: '0', converted_total: '0', min_convert: '1', as_of: '2026-11-19T00:00:00Z' }
const SOME: OwnerEarnings = { frozen: '1.2', available: '3.4999999999', converted_total: '2', min_convert: '1', as_of: '2026-11-19T00:00:00Z' }

/** "12/02 09:16（约 23 小时后）" as the page writes it. */
const when = (iso: string) => whenWithRelative(iso, intlLocale(), i18n.global.t)

/** Mount options with a router at /hosted?<query> ({} = the default tab, 我的号). */
async function globalOpts(query: Record<string, string> = {}) {
  return { global: { plugins: [i18n, await hostedRouter(query)] }, attachTo: document.body }
}
const EARNINGS_TAB = { tab: 'earnings' }

async function mountView(
  opts: { views?: Record<number, OwnerMarketView | Error>; earnings?: OwnerEarnings | Error; accounts?: OwnedAccount[]; query?: Record<string, string> } = {}
) {
  hosted.listOwnedAccounts.mockResolvedValue(opts.accounts ?? [account()])
  const views = opts.views ?? { 11: NOT_CONFIGURED }
  market.getListing.mockImplementation(async (id: number) => {
    const v = views[id]
    if (v instanceof Error || !v) throw v ?? { status: 404 }
    return v
  })
  market.earnings.mockImplementation(async () => {
    const e = opts.earnings ?? ZERO
    if (e instanceof Error) throw e
    return e
  })
  freshPinia()
  const w = mount(HostedView, await globalOpts(opts.query))
  await flushPromises()
  return w
}

const OWNER_ID = 7

/** A new Pinia (as after a page reload) signed in as the owner. */
function freshPinia(): void {
  setActivePinia(createPinia())
  i18n.global.locale.value = 'zh'
  useAuthStore().user = { id: OWNER_ID, username: 'o', email: 'o@example.com', role: 'user', balance: 0, concurrency: 1, status: 'active', allowed_groups: null, created_at: '', updated_at: '' }
  // The signed-in account as every tab of the browser sees it (shared storage).
  localStorage.setItem('auth_user', JSON.stringify({ id: OWNER_ID }))
  // No real /auth/me from these tests (a transfer re-reads the balance).
  vi.spyOn(useAuthStore(), 'refreshUser').mockResolvedValue({} as never)
}

/** Opens an account card's 更多 menu (its rare actions are only in there). */
async function openMore(w: ReturnType<typeof mount>, id: number) {
  const btn = w.get(`[data-testid=hosted-more-${id}]`)
  if (btn.attributes('aria-expanded') !== 'true') await btn.trigger('click')
  await flushPromises()
}

enableAutoUnmount(afterEach)

describe('HostedView sharing market', () => {
  beforeEach(() => {
    Object.values(hosted).forEach((f) => f.mockReset())
    Object.values(market).forEach((f) => f.mockReset())
    hosted.listOwnedAccountUsage.mockResolvedValue({ items: [], next_cursor: null })
    hosted.selfOnboardConfig.mockResolvedValue({ enabled: false, exchange_proxy_configured: false, max_pending: 3 })
    hosted.listApplications.mockResolvedValue([])
    market.entries.mockResolvedValue({ items: [], next_cursor: null })
    // An older server without the table by day: the ledger is shown directly.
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
  const dialogOpen = () => document.querySelector('[data-testid=market-11] dialog')?.hasAttribute('open') === true

  it('no listing yet: the card says 未开通 and the earnings tab stays hidden', async () => {
    const w = await mountView()
    expect(market.getListing).toHaveBeenCalledWith(11)
    expect(card(w).get('[data-testid=market-state]').text()).toBe('未开通')
    expect(card(w).get('[data-testid=market-not-granted]').text()).toBe('这个号还没开通共享。请联系站点管理员。')
    expect(card(w).find('[data-testid=market-share]').exists()).toBe(false)
    expect(card(w).find('[data-testid=market-self-use]').exists()).toBe(false)
    expect(card(w).find('[data-testid=market-closed]').exists()).toBe(false)
    expect(w.find('[data-testid=earnings]').exists()).toBe(false)
    expect(w.find('[data-testid=hosted-tab-earnings]').exists()).toBe(false)
    // Not granted: no sharing rules on top either (only the owner line, if any).
    expect(w.find('[data-testid=hosted-rule-share]').exists()).toBe(false)
    expect(w.find('[data-testid=hosted-rules-cooldown]').exists()).toBe(false)
    expect(w.find('[data-testid=hosted-rule-no-cooldown]').exists()).toBe(false)
  })

  it('dead ends that need an administrator link the Telegram group when the site has one', async () => {
    const w = await mountView({ views: { 11: NOT_CONFIGURED } })
    const appStore = (await import('@/stores/app')).useAppStore()
    appStore.settings = { ...(appStore.settings ?? {}), community_url: 'https://t.me/+group' } as NonNullable<typeof appStore.settings>
    await flushPromises()
    const line = card(w).get('[data-testid=market-not-granted]')
    expect(line.text()).toBe('这个号还没开通共享。到 Telegram 群找管理员。')
    expect(line.get('a').attributes('href')).toBe('https://t.me/+group')
    const w2 = await mountView({ views: { 11: view({ can_list: false, unavailable_reasons: ['not_carpool', 'proxy_unavailable'] }) } })
    const app2 = (await import('@/stores/app')).useAppStore()
    app2.settings = { ...(app2.settings ?? {}), community_url: 'https://t.me/+group' } as NonNullable<typeof app2.settings>
    await flushPromises()
    const items = card(w2).findAll('[data-testid=market-reasons] li')
    expect(items.map((li) => li.text())).toEqual(['· 这个号的设置暂不支持共享。到 Telegram 群找管理员。', '· 代理不可用'])
    expect(items[0].find('a').exists()).toBe(true)
    expect(items[1].find('a').exists()).toBe(false)
  })

  it('no plan says 未开通; revoked says an administrator stopped it; neither has a reason list or a form', async () => {
    for (const [v, tag, text] of [
      [view({ plan: null, can_list: false, unavailable_reasons: ['no_plan'] }), '未开通', '这个号还没开通共享。请联系站点管理员。'],
      [view({ status: 'revoked', can_list: false, unavailable_reasons: ['not_configured'] }), '已停止共享', '管理员已停止这个号的共享。请联系站点管理员。']
    ] as const) {
      const w = await mountView({ views: { 11: v } })
      expect(card(w).get('[data-testid=market-state]').text()).toBe(tag)
      expect(card(w).get('[data-testid=market-not-granted]').text()).toBe(text)
      expect(card(w).find('[data-testid=market-reasons]').exists()).toBe(false)
      expect(card(w).find('[data-testid=market-ask-input]').exists()).toBe(false)
      expect(card(w).find('[data-testid=market-share]').exists()).toBe(false)
      w.unmount()
    }
  })

  it('market closed is said apart from 未开通: on a granted account the share button is off', async () => {
    const w = await mountView({ views: { 11: view({ market_enabled: false, can_list: false, unavailable_reasons: ['market_disabled'] }) } })
    expect(card(w).get('[data-testid=market-state]').text()).toBe('自用')
    expect(card(w).get('[data-testid=market-closed]').text()).toBe('共享市场暂未开放')
    expect(card(w).find('[data-testid=market-not-granted]').exists()).toBe(false)
    expect(card(w).find('[data-testid=market-reasons]').exists()).toBe(false)
    expect(card(w).get('[data-testid=market-share]').attributes('disabled')).toBeDefined()
    w.unmount()
    // Not granted and closed: both lines.
    const w2 = await mountView({ views: { 11: view({ ...NOT_CONFIGURED, market_enabled: false }) } })
    expect(card(w2).get('[data-testid=market-not-granted]').exists()).toBe(true)
    expect(card(w2).get('[data-testid=market-closed]').text()).toBe('共享市场暂未开放')
  })

  it('a server without the market (404 everywhere) shows nothing and no error', async () => {
    const w = await mountView({ views: {}, earnings: Object.assign(new Error('nf'), { status: 404 }) })
    expect(w.find('[data-testid=market-11]').exists()).toBe(false)
    expect(w.find('[data-testid=market-error-11]').exists()).toBe(false)
    expect(w.find('[data-testid=earnings-error]').exists()).toBe(false)
  })

  it('a failed sharing read (not 404) shows the per-account error line with a retry', async () => {
    const w = await mountView({ views: { 11: Object.assign(new Error('boom'), { status: 500 }) } })
    expect(w.get('[data-testid=market-error-11]').text()).toContain('共享状态读取失败')
    market.getListing.mockResolvedValueOnce(view())
    await w.get('[data-testid=market-error-11] button').trigger('click')
    await flushPromises()
    expect(card(w).get('[data-testid=market-state]').text()).toBe('自用')
  })

  it('earnings read failures are reported (first load and refresh), a 404 hides the section', async () => {
    const w = await mountView({ views: { 11: view() }, earnings: Object.assign(new Error('boom'), { status: 500 }), query: EARNINGS_TAB })
    expect(w.get('[data-testid=earnings-error]').text()).toContain('共享收益读取失败')
    market.earnings.mockResolvedValueOnce(SOME)
    await w.get('[data-testid=earnings-error] button').trigger('click')
    await flushPromises()
    expect(w.find('[data-testid=earnings-error]').exists()).toBe(false)
    expect(w.get('[data-testid=earnings-available]').text()).toBe('$3.50')
    // A refresh (after a conversion) that fails keeps the last values and says so.
    vi.spyOn(useAuthStore(), 'refreshUser').mockResolvedValue({} as never)
    market.earnings.mockRejectedValueOnce({ status: 502 })
    market.convert.mockResolvedValueOnce({ entry_id: 1, request_id: 'r', amount: '1', created_at: 'x', replayed: false })
    await w.get('[data-testid=earnings-convert]').trigger('click')
    await w.get('[data-testid=earnings-amount]').setValue('1')
    await w.get('[data-testid=earnings] form').trigger('submit')
    await flushPromises()
    expect(w.get('[data-testid=earnings-error]').text()).toContain('刷新失败')
    expect(w.find('[data-testid=earnings]').exists()).toBe(true)
    // The endpoint is gone (404): nothing stays on screen.
    market.earnings.mockRejectedValueOnce({ status: 404 })
    await w.get('[data-testid=earnings-error] button').trigger('click')
    await flushPromises()
    expect(w.find('[data-testid=earnings-error]').exists()).toBe(false)
    expect(w.find('[data-testid=earnings-frozen]').exists()).toBe(false)
    // Asked for explicitly: 收益 stays open and says there is nothing.
    expect(w.get('[data-testid=earnings-none]').text()).toBe('还没有收益记录。')
  })

  it('all balances zero but ledger history (e.g. everything reversed): the section still shows', async () => {
    market.entries.mockResolvedValue({ items: [{ id: 3, kind: 'reverse', amount: '-1', status: 'reversed', available_at: '2026-11-24T00:00:00Z', created_at: '2026-11-18T00:00:00Z', account_id: 11, model: null }], next_cursor: null })
    const w = await mountView({ query: EARNINGS_TAB })
    expect(market.entries).toHaveBeenCalledWith(null, 1)
    expect(w.find('[data-testid=earnings]').exists()).toBe(true)
    expect(w.get('[data-testid=earnings-row]').text()).toContain('扣回')
  })

  it('earnings visibility is its own: earnings alone show it (card 未开通); a shared account shows it with zero earnings; 自用 that cannot share does not', async () => {
    const w = await mountView({ earnings: SOME })
    expect(card(w).get('[data-testid=market-state]').text()).toBe('未开通')
    expect(w.find('[data-testid=hosted-tab-earnings]').exists()).toBe(true)
    // Summary amounts: smart precision, the exact value in the title.
    await w.get('[data-testid=hosted-tab-earnings]').trigger('click')
    await flushPromises()
    expect(w.get('[data-testid=earnings-frozen]').text()).toBe('$1.20')
    expect(w.get('[data-testid=earnings-available]').text()).toBe('$3.50')
    expect(w.get('[data-testid=earnings-available]').attributes('title')).toBe('完整金额 $3.4999999999')
    // 显示完整金额: the exact value on screen (phones have no hover).
    await w.get('[data-testid=earnings-exact]').setValue(true)
    expect(w.get('[data-testid=earnings-available]').text()).toBe('$3.4999999999')
    w.unmount()
    const shared = await mountView({ views: { 11: SHARED } })
    expect(shared.find('[data-testid=hosted-tab-earnings]').exists()).toBe(true)
    shared.unmount()
    const blocked = await mountView({ views: { 11: view({ can_list: false, unavailable_reasons: ['proxy_unavailable'] }) } })
    expect(blocked.find('[data-testid=market-11]').exists()).toBe(true)
    expect(blocked.find('[data-testid=hosted-tab-earnings]').exists()).toBe(false)
  })

  it('the declared kind is on the type line once; the share area names only the plan (never derived from the kind)', async () => {
    const w = await mountView({ accounts: [account({ claude_plan_kind: 'team_standard' })], views: { 11: view() } })
    expect(card(w).get('[data-testid=market-plan]').text()).toBe('套餐：Max/Premium')
    expect(w.get('[data-testid=hosted-account-11] [data-testid=hosted-kind]').text()).toBe('Team Standard 订阅')
    // The listing's plan on the account list: said on the type line, not again in the share area.
    const w2 = await mountView({ accounts: [account({ claude_plan_kind: 'team_standard', market_plan: 'max' })], views: { 11: view() } })
    expect(w2.get('[data-testid=hosted-account-11] [data-testid=hosted-kind]').text()).toBe('Team Standard 订阅 · 在 Max/Premium 套餐出售')
    expect(card(w2).find('[data-testid=market-plan]').exists()).toBe(false)
  })

  it('自用 with one tier: plan name, cooldown rule once on top; 开始共享 asks first and sends {listed:true} without group_id', async () => {
    const win = (key: string, utilization: number | null) => ({ key, utilization, resets_at: null, expired: false, used_cost_usd: null, estimated_capacity_usd: null, estimate_sampled_at: null })
    const w = await mountView({ views: { 11: view({ upstream_windows: [win('five_hour', 41.6), win('seven_day', null)] }) } })
    const block = card(w)
    expect(block.get('[data-testid=market-state]').text()).toBe('自用')
    // 自用 needs no line under the pressed 自用 button.
    expect(block.find('[data-testid=market-mode-hint]').exists()).toBe(false)
    // The 套餐 slug reads like the card (Max/Premium); an account without a declared kind says 未标注.
    expect(block.get('[data-testid=market-plan]').text()).toBe('套餐：Max/Premium')
    // The upstream windows are on the account card already: no second 上游用量 line here.
    expect(block.find('[data-testid=market-upstream]').exists()).toBe(false)
    expect(block.text()).not.toContain('上游用量')
    // The rules (cooldown from the real setting) are one line on top of the page, with the owner terms.
    expect(block.find('[data-testid=market-cooldown-rule]').exists()).toBe(false)
    expect(block.find('[data-testid=hosted-rules]').exists()).toBe(false)
    expect(w.get('[data-testid=hosted-rules-cooldown]').text()).toBe('自用和共享每 24 小时只能切换一次。')
    expect(w.findAll('[data-testid=hosted-rules]')).toHaveLength(1)
    expect(w.get('[data-testid=hosted-rules] [data-testid=hosted-terms-link]').attributes('href')).toBe('/terms')
    expect(block.find('[data-testid=market-next-switch]').exists()).toBe(false)
    // One tier: no picker and no tier line on the card (the dialog says the price); no reservation wording anywhere.
    expect(block.find('[data-testid=market-tier-4]').exists()).toBe(false)
    expect(block.find('[data-testid=market-sell-tier]').exists()).toBe(false)
    expect(block.text()).not.toContain('预留')

    await block.get('[data-testid=market-share]').trigger('click')
    expect(dialogOpen()).toBe(true)
    expect(block.get('dialog [data-testid=confirm-dialog-title]').text()).toBe('开始共享「托管号 #11」？')
    expect(block.get('dialog').text()).toContain('24 小时内不能切回自用。共享期间你自己的 Key 用不了这个号。')
    // A fixed tier: its price as a percent of the official price, no price field.
    expect(block.get('dialog [data-testid=market-share-fixed]').text()).toBe('固定价：官方价的 160%')
    expect(block.find('dialog [data-testid=market-ask-input]').exists()).toBe(false)
    // Cancel: nothing is sent.
    await block.get('dialog .btn-line').trigger('click')
    expect(dialogOpen()).toBe(false)
    expect(market.setListing).not.toHaveBeenCalled()

    market.setListing.mockResolvedValue({ ...SHARED, next_switch_at: NEXT, can_unlist: false })
    await block.get('[data-testid=market-share]').trigger('click')
    await block.get('dialog .btn-primary').trigger('click')
    await flushPromises()
    expect(market.setListing).toHaveBeenCalledWith(11, { listed: true })
    expect(dialogOpen()).toBe(false)
    expect(card(w).get('[data-testid=market-state]').text()).toBe('共享中')
    expect(card(w).get('[data-testid=market-current-tier]').text()).toBe('出售方式：T2-Max · 官方价的 160%')
    expect(card(w).get('[data-testid=market-next-switch]').text()).toBe(`下次可切换：${when(NEXT)}`)
    expect(card(w).get('[data-testid=market-self-use]').attributes('disabled')).toBeDefined()
  })

  it('several tiers: a picker, the button waits for a choice, the PUT names the tier', async () => {
    const w = await mountView({ views: { 11: view({ allowed_tiers: TWO_TIERS }) } })
    const block = card(w)
    // The dialog opens without a choice; its confirm waits for one; the money lines say "—" until then.
    expect(block.get('[data-testid=market-share]').attributes('disabled')).toBeUndefined()
    await block.get('[data-testid=market-share]').trigger('click')
    expect(block.get('[data-testid=market-ask-per-dollar]').text()).toBe('买家按官方价每用 $1，你得 —')
    expect(block.find('[data-testid=market-share-owner-share]').exists()).toBe(true)
    expect(block.get('[data-testid=market-tier-3]').text()).toContain('官方价的 120%')
    expect(block.get('dialog .btn-primary').attributes('disabled')).toBeDefined()
    await block.get('[data-testid=market-tier-4] input').setValue(true)
    expect(block.get('dialog .btn-primary').attributes('disabled')).toBeUndefined()
    market.setListing.mockResolvedValue(SHARED)
    await block.get('dialog .btn-primary').trigger('click')
    await flushPromises()
    expect(market.setListing).toHaveBeenCalledWith(11, { listed: true, group_id: 4 })
  })

  it('a tier picked in the open share dialog stays picked across a re-read of the same tiers (no silent reset to the old tier)', async () => {
    // Self-use, last listed in tier 4: the dialog preselects 4; the owner picks 3.
    const w = await mountView({ views: { 11: view({ allowed_tiers: TWO_TIERS, selected_group_id: 4 }) } })
    const block = card(w)
    await block.get('[data-testid=market-share]').trigger('click')
    expect((block.get('[data-testid=market-tier-4] input').element as HTMLInputElement).checked).toBe(true)
    await block.get('[data-testid=market-tier-3] input').setValue(true)
    // A re-read with the same tiers (a new answer object) lands while the dialog is open.
    market.getListing.mockResolvedValueOnce(view({ allowed_tiers: TWO_TIERS.map((x) => ({ ...x })), selected_group_id: 4 }))
    useHostedStore().notifyListingChanged(11)
    await flushPromises()
    expect(dialogOpen()).toBe(true)
    expect((block.get('[data-testid=market-tier-3] input').element as HTMLInputElement).checked).toBe(true)
    market.setListing.mockResolvedValue({ ...SHARED, selected_group_id: 3, allowed_tiers: TWO_TIERS })
    await block.get('dialog .btn-primary').trigger('click')
    await flushPromises()
    expect(market.setListing).toHaveBeenCalledWith(11, { listed: true, group_id: 3 })
  })

  it('共享中: 切回自用 asks first (buyers move, cooldown) and sends {listed:false}; off while can_unlist is false', async () => {
    const w = await mountView({ views: { 11: SHARED } })
    const block = card(w)
    expect(block.get('[data-testid=market-state]').text()).toBe('共享中')
    // What sharing means is said once on top of the page, not on the card.
    expect(block.find('[data-testid=market-mode-hint]').exists()).toBe(false)
    expect(w.get('[data-testid=hosted-rule-share]').text()).toContain('这期间你自己的 Key 用不了它')
    expect(block.find('[data-testid=market-share]').exists()).toBe(false)
    await block.get('[data-testid=market-self-use]').trigger('click')
    expect(block.get('dialog [data-testid=confirm-dialog-title]').text()).toBe('把「托管号 #11」切回自用？')
    expect(block.get('dialog').text()).toContain('24 小时内不能再共享。切回后不再接买家的新请求，进行中的会正常完成。')
    expect(block.get('dialog').text()).not.toContain('买家会被换到')
    expect(block.find('dialog [data-testid=market-share-form]').exists()).toBe(false)
    market.setListing.mockResolvedValue(view({ version: 4, next_switch_at: NEXT, can_list: false, unavailable_reasons: ['switch_cooldown'] }))
    await block.get('dialog .btn-primary').trigger('click')
    await flushPromises()
    expect(market.setListing).toHaveBeenCalledWith(11, { listed: false })
    expect(card(w).get('[data-testid=market-state]').text()).toBe('自用')
    expect(card(w).get('[data-testid=market-next-switch]').text()).toContain('下次可切换：')
    // The cooldown is said by the next-switch line, not repeated as a reason.
    expect(card(w).find('[data-testid=market-reasons]').exists()).toBe(false)
    expect(card(w).get('[data-testid=market-share]').attributes('disabled')).toBeDefined()
    w.unmount()

    const locked = await mountView({ views: { 11: { ...SHARED, can_unlist: false, next_switch_at: NEXT } } })
    expect(card(locked).get('[data-testid=market-self-use]').attributes('disabled')).toBeDefined()
  })

  it('cooldown 0: no rule and no hours in the confirmation', async () => {
    const w = await mountView({ views: { 11: view({ cooldown_hours: 0 }) } })
    expect(card(w).find('[data-testid=market-cooldown-rule]').exists()).toBe(false)
    expect(w.find('[data-testid=hosted-rules-cooldown]').exists()).toBe(false)
    expect(w.get('[data-testid=hosted-rule-no-cooldown]').text()).toBe('共享 / 自用可以随时切换。')
    await card(w).get('[data-testid=market-share]').trigger('click')
    expect(card(w).get('dialog').text()).toContain('共享期间你自己的 Key 用不了这个号。')
    expect(card(w).get('dialog').text()).not.toContain('小时')
  })

  it('429 MARKET_SWITCH_COOLDOWN: "还不能切换，下次可切换：<time>" and the view is read again', async () => {
    const w = await mountView({ views: { 11: view() } })
    market.setListing.mockRejectedValueOnce({ status: 429, reason: 'MARKET_SWITCH_COOLDOWN', metadata: { next_switch_at: NEXT }, message: 'x' })
    market.getListing.mockResolvedValueOnce(view({ version: 3, can_list: false, next_switch_at: NEXT, unavailable_reasons: ['switch_cooldown'] }))
    await card(w).get('[data-testid=market-share]').trigger('click')
    await card(w).get('dialog .btn-primary').trigger('click')
    await flushPromises()
    expect(market.getListing).toHaveBeenCalledTimes(2)
    expect(card(w).get('[data-testid=market-error]').text()).toBe(`还不能切换，下次可切换：${when(NEXT)}`)
    expect(card(w).get('[data-testid=market-next-switch]').exists()).toBe(true)
    expect(card(w).get('[data-testid=market-share]').attributes('disabled')).toBeDefined()
  })

  it('a cooldown error without a time uses the re-read view\'s next_switch_at', async () => {
    const w = await mountView({ views: { 11: SHARED } })
    market.setListing.mockRejectedValueOnce({ status: 429, reason: 'MARKET_SWITCH_COOLDOWN', message: 'x' })
    market.getListing.mockResolvedValueOnce({ ...SHARED, version: 4, can_unlist: false, next_switch_at: NEXT })
    await card(w).get('[data-testid=market-self-use]').trigger('click')
    await card(w).get('dialog .btn-primary').trigger('click')
    await flushPromises()
    expect(card(w).get('[data-testid=market-error]').text()).toBe(`还不能切换，下次可切换：${when(NEXT)}`)
  })

  it('400 MARKET_TIER_REQUIRED: the picker appears and the next PUT names the chosen tier', async () => {
    const w = await mountView({ views: { 11: view() } })
    market.setListing.mockRejectedValueOnce({ status: 400, reason: 'MARKET_TIER_REQUIRED', message: 'x' })
    market.getListing.mockResolvedValueOnce(view({ version: 3, allowed_tiers: TWO_TIERS }))
    await card(w).get('[data-testid=market-share]').trigger('click')
    await card(w).get('dialog .btn-primary').trigger('click')
    await flushPromises()
    expect(market.setListing).toHaveBeenLastCalledWith(11, { listed: true })
    expect(card(w).get('[data-testid=market-error]').text()).toContain('请先选一种再开始共享')
    await card(w).get('[data-testid=market-share]').trigger('click')
    await card(w).get('[data-testid=market-tier-3] input').setValue(true)
    market.setListing.mockResolvedValueOnce({ ...SHARED, selected_group_id: 3, allowed_tiers: TWO_TIERS })
    await card(w).get('dialog .btn-primary').trigger('click')
    await flushPromises()
    expect(market.setListing).toHaveBeenLastCalledWith(11, { listed: true, group_id: 3 })
  })

  it('MARKET_TIER_REQUIRED while only one tier is known here: the picker shows that tier and the PUT names it', async () => {
    const w = await mountView({ views: { 11: view() } })
    market.setListing.mockRejectedValueOnce({ status: 400, reason: 'MARKET_TIER_REQUIRED', message: 'x' })
    market.getListing.mockResolvedValueOnce(view())
    await card(w).get('[data-testid=market-share]').trigger('click')
    await card(w).get('dialog .btn-primary').trigger('click')
    await flushPromises()
    await card(w).get('[data-testid=market-share]').trigger('click')
    expect(card(w).get('[data-testid=market-tier-4]').exists()).toBe(true)
    market.setListing.mockResolvedValueOnce(SHARED)
    await card(w).get('dialog .btn-primary').trigger('click')
    await flushPromises()
    expect(market.setListing).toHaveBeenLastCalledWith(11, { listed: true, group_id: 4 })
  })

  it('after MARKET_TIER_REQUIRED, a new listing version with one tier decides again: the PUT omits group_id', async () => {
    const w = await mountView({ views: { 11: view() } })
    market.setListing.mockRejectedValueOnce({ status: 400, reason: 'MARKET_TIER_REQUIRED', message: 'x' })
    market.getListing.mockResolvedValueOnce(view())
    await card(w).get('[data-testid=market-share]').trigger('click')
    await card(w).get('dialog .btn-primary').trigger('click')
    await flushPromises()
    await card(w).get('[data-testid=market-share]').trigger('click')
    expect(card(w).find('[data-testid=market-tier-4]').exists()).toBe(true)
    await card(w).get('dialog .btn-line').trigger('click')
    // The listing changes (new version, still one tier).
    market.getListing.mockResolvedValueOnce(view({ version: 3 }))
    useHostedStore().notifyListingChanged(11)
    await flushPromises()
    await card(w).get('[data-testid=market-share]').trigger('click')
    expect(card(w).find('[data-testid=market-tier-4]').exists()).toBe(false)
    market.setListing.mockResolvedValueOnce(SHARED)
    await card(w).get('dialog .btn-primary').trigger('click')
    await flushPromises()
    expect(market.setListing).toHaveBeenLastCalledWith(11, { listed: true })
  })

  it('the listing changes while the confirmation is open (tier gone, new version): nothing is sent, the owner is asked to look again', async () => {
    const w = await mountView({ views: { 11: view({ allowed_tiers: TWO_TIERS }) } })
    await card(w).get('[data-testid=market-share]').trigger('click')
    await card(w).get('[data-testid=market-tier-3] input').setValue(true)
    expect(dialogOpen()).toBe(true)
    // A re-read lands meanwhile: tier 3 is gone, only tier 4 is left (the dialog now shows it picked).
    market.getListing.mockResolvedValueOnce(view({ version: 3 }))
    useHostedStore().notifyListingChanged(11)
    await flushPromises()
    await card(w).get('dialog .btn-primary').trigger('click')
    await flushPromises()
    expect(market.setListing).not.toHaveBeenCalled()
    expect(dialogOpen()).toBe(false)
    expect(card(w).get('[data-testid=market-error]').text()).toBe('出售方式已变化，请重新确认。')
  })

  it('the single tier is swapped while the confirmation is open (same version): nothing is sent, "档位已变化"', async () => {
    const w = await mountView({ views: { 11: view() } })
    await card(w).get('[data-testid=market-share]').trigger('click')
    expect(card(w).get('dialog [data-testid=market-share-fixed]').text()).toBe('固定价：官方价的 160%')
    market.getListing.mockResolvedValueOnce(view({ allowed_tiers: [{ group_id: 5, name: 'T2-Max-B', rate_multiplier: 1.9, available: true, admin_member: false }] }))
    useHostedStore().notifyListingChanged(11)
    await flushPromises()
    // The dialog closes at once (what the owner was confirming is gone); nothing is sent.
    expect(dialogOpen()).toBe(false)
    await card(w).get('dialog .btn-primary').trigger('click')
    await flushPromises()
    expect(market.setListing).not.toHaveBeenCalled()
    expect(dialogOpen()).toBe(false)
    expect(card(w).get('[data-testid=market-error]').text()).toBe('出售方式已变化，请重新确认。')
  })

  it('the single tier is repriced while the confirmation is open: nothing is sent', async () => {
    const w = await mountView({ views: { 11: view() } })
    await card(w).get('[data-testid=market-share]').trigger('click')
    market.getListing.mockResolvedValueOnce(view({ allowed_tiers: [{ group_id: 4, name: 'T2-Max', rate_multiplier: 2.2, available: true, admin_member: false }] }))
    useHostedStore().notifyListingChanged(11)
    await flushPromises()
    await card(w).get('dialog .btn-primary').trigger('click')
    await flushPromises()
    expect(market.setListing).not.toHaveBeenCalled()
    expect(card(w).get('[data-testid=market-error]').text()).toBe('出售方式已变化，请重新确认。')
  })

  it('cooldown time already passed but the switch is still closed: re-read after 5 s, 15 s, 60 s, then stop', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout', 'Date'] })
    try {
      vi.setSystemTime(new Date('2026-11-28T10:00:00Z'))
      const stuck = { ...SHARED, can_unlist: false, next_switch_at: '2026-11-28T09:59:00Z' }
      await mountView({ views: { 11: stuck } })
      // Every read is a new answer object (as the API layer returns).
      market.getListing.mockImplementation(async () => ({ ...stuck }))
      const calls = () => market.getListing.mock.calls.length
      const start = calls()
      for (const step of [5_000, 15_000, 60_000]) {
        vi.advanceTimersByTime(step - 1)
        await flushPromises()
        expect(calls()).toBe(start + [5_000, 15_000, 60_000].indexOf(step))
        vi.advanceTimersByTime(1)
        await flushPromises()
      }
      expect(calls()).toBe(start + 3)
      vi.advanceTimersByTime(10 * 60_000)
      await flushPromises()
      expect(calls()).toBe(start + 3)
    } finally {
      vi.useRealTimers()
    }
  })

  it('same-time views arriving before a retry fires keep it pending: the 3 retries all happen', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout', 'Date'] })
    try {
      vi.setSystemTime(new Date('2026-11-28T10:00:00Z'))
      const stuck = { ...SHARED, can_unlist: false, next_switch_at: '2026-11-28T09:59:00Z' }
      await mountView({ views: { 11: stuck } })
      market.getListing.mockImplementation(async () => ({ ...stuck }))
      // Three more views with the same time land before the first retry fires (other re-reads).
      for (let i = 0; i < 3; i++) {
        useHostedStore().notifyListingChanged(11)
        await flushPromises()
        vi.advanceTimersByTime(1_000)
      }
      const start = market.getListing.mock.calls.length
      vi.advanceTimersByTime(2_000)
      await flushPromises()
      expect(market.getListing.mock.calls.length).toBe(start + 1)
      vi.advanceTimersByTime(15_000)
      await flushPromises()
      vi.advanceTimersByTime(60_000)
      await flushPromises()
      expect(market.getListing.mock.calls.length).toBe(start + 3)
      vi.advanceTimersByTime(10 * 60_000)
      await flushPromises()
      expect(market.getListing.mock.calls.length).toBe(start + 3)
    } finally {
      vi.useRealTimers()
    }
  })

  it('after the end-of-cooldown read returns the same (passed) time and a closed switch, it retries with the same backoff', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout', 'Date'] })
    try {
      vi.setSystemTime(new Date('2026-11-28T10:00:00Z'))
      const at = '2026-11-28T10:00:10Z'
      const w = await mountView({ views: { 11: { ...SHARED, can_unlist: false, next_switch_at: at } } })
      market.getListing.mockImplementation(async () => ({ ...SHARED, can_unlist: false, next_switch_at: at }))
      const start = market.getListing.mock.calls.length
      vi.advanceTimersByTime(11_000)
      await flushPromises()
      expect(market.getListing.mock.calls.length).toBe(start + 1)
      vi.advanceTimersByTime(5_000)
      await flushPromises()
      expect(market.getListing.mock.calls.length).toBe(start + 2)
      // The server opens it now: no more reads, the button unlocks.
      market.getListing.mockResolvedValue({ ...SHARED, version: 4, next_switch_at: null })
      vi.advanceTimersByTime(15_000)
      await flushPromises()
      expect(card(w).get('[data-testid=market-self-use]').attributes('disabled')).toBeUndefined()
      const settled = market.getListing.mock.calls.length
      vi.advanceTimersByTime(120_000)
      await flushPromises()
      expect(market.getListing.mock.calls.length).toBe(settled)
    } finally {
      vi.useRealTimers()
    }
  })

  it('a cooldown refusal clears once a newer view opens the switch', async () => {
    const w = await mountView({ views: { 11: view() } })
    market.setListing.mockRejectedValueOnce({ status: 429, reason: 'MARKET_SWITCH_COOLDOWN', metadata: { next_switch_at: NEXT }, message: 'x' })
    market.getListing.mockResolvedValueOnce(view({ version: 3, can_list: false, next_switch_at: NEXT }))
    await card(w).get('[data-testid=market-share]').trigger('click')
    await card(w).get('dialog .btn-primary').trigger('click')
    await flushPromises()
    expect(card(w).find('[data-testid=market-error]').exists()).toBe(true)
    market.getListing.mockResolvedValueOnce(view({ version: 3 }))
    useHostedStore().notifyListingChanged(11)
    await flushPromises()
    expect(card(w).find('[data-testid=market-error]').exists()).toBe(false)
  })

  it('shared on a closed market with switching back open: says it takes no orders and may switch back now; no cooldown line', async () => {
    const w = await mountView({ views: { 11: { ...SHARED, market_enabled: false, next_switch_at: NEXT, unavailable_reasons: ['market_disabled'] } } })
    expect(card(w).get('[data-testid=market-closed]').text()).toBe('共享市场已关闭，当前不接新请求；可立即切回自用（不受冷却限制）')
    expect(card(w).get('[data-testid=market-mode-hint]').text()).not.toContain('买家按标价使用')
    expect(card(w).find('[data-testid=market-cooldown-rule]').exists()).toBe(false)
    expect(card(w).find('[data-testid=market-next-switch]').exists()).toBe(false)
    expect(card(w).get('[data-testid=market-self-use]').attributes('disabled')).toBeUndefined()
  })

  it('shared but paused: "已暂停，当前不接单" instead of "买家按标价使用这个号"', async () => {
    const w = await mountView({ views: { 11: { ...SHARED, unavailable_reasons: ['owner_paused'] } } })
    expect(card(w).get('[data-testid=market-mode-hint]').text()).toBe('共享中，但已暂停，当前不接新请求。')
    expect(card(w).find('[data-testid=market-reasons]').exists()).toBe(false)
  })

  it('permission lost while the confirmation is open (same version): nothing is sent', async () => {
    const w = await mountView({ views: { 11: SHARED } })
    await card(w).get('[data-testid=market-self-use]').trigger('click')
    market.getListing.mockResolvedValueOnce({ ...SHARED, can_unlist: false, next_switch_at: NEXT })
    useHostedStore().notifyListingChanged(11)
    await flushPromises()
    await card(w).get('dialog .btn-primary').trigger('click')
    await flushPromises()
    expect(market.setListing).not.toHaveBeenCalled()
  })

  it('while its own switch is in flight, Esc does not hide the confirmation', async () => {
    const w = await mountView({ views: { 11: view() } })
    let resolve!: (v: unknown) => void
    market.setListing.mockReturnValueOnce(new Promise((r) => (resolve = r)))
    await card(w).get('[data-testid=market-share]').trigger('click')
    await card(w).get('dialog .btn-primary').trigger('click')
    await card(w).get('dialog').trigger('cancel')
    expect(dialogOpen()).toBe(true)
    resolve(SHARED)
    await flushPromises()
    expect(dialogOpen()).toBe(false)
  })

  it('when the cooldown ends, the view is read again (the server decides whether the switch is open)', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout', 'Date'] })
    try {
      vi.setSystemTime(new Date('2026-11-28T10:00:00Z'))
      const w = await mountView({ views: { 11: { ...SHARED, can_unlist: false, next_switch_at: '2026-11-28T10:00:30Z' } } })
      expect(card(w).get('[data-testid=market-self-use]').attributes('disabled')).toBeDefined()
      market.getListing.mockResolvedValueOnce({ ...SHARED, version: 3 })
      const before = market.getListing.mock.calls.length
      vi.advanceTimersByTime(29_000)
      expect(market.getListing.mock.calls.length).toBe(before)
      vi.advanceTimersByTime(3_000)
      await flushPromises()
      expect(market.getListing.mock.calls.length).toBe(before + 1)
      expect(card(w).get('[data-testid=market-self-use]').attributes('disabled')).toBeUndefined()
    } finally {
      vi.useRealTimers()
    }
  })

  it('an answer that arrives after sign-out / another sign-in shows nothing to the new session', async () => {
    const w = await mountView({ views: { 11: view() } })
    const notify = vi.spyOn((await import('@/stores/app')).useAppStore(), 'notify')
    let resolve!: (v: unknown) => void
    market.setListing.mockReturnValueOnce(new Promise((r) => (resolve = r)))
    await card(w).get('[data-testid=market-share]').trigger('click')
    await card(w).get('dialog .btn-primary').trigger('click')
    useHostedStore().reset()
    useHostedStore().ownerBusy = 99
    resolve(SHARED)
    await flushPromises()
    expect(notify).not.toHaveBeenCalled()
    // The new session's lock is untouched.
    expect(useHostedStore().ownerBusy).toBe(99)
  })

  it('shared with the plan cleared, its tier gone and the market closed: still 共享中 and can switch back', async () => {
    const w = await mountView({
      views: { 11: { ...SHARED, plan: null, market_enabled: false, allowed_tiers: [], unavailable_reasons: ['no_plan', 'market_disabled'] } }
    })
    expect(card(w).get('[data-testid=market-state]').text()).toBe('共享中')
    expect(card(w).get('[data-testid=market-current-tier]').text()).toBe('出售方式：#4 · 官方价的 —')
    expect(card(w).get('[data-testid=market-closed]').exists()).toBe(true)
    market.setListing.mockResolvedValueOnce(view({ version: 4, plan: null, allowed_tiers: [], can_list: false, unavailable_reasons: ['no_plan'] }))
    await card(w).get('[data-testid=market-self-use]').trigger('click')
    await card(w).get('dialog .btn-primary').trigger('click')
    await flushPromises()
    expect(market.setListing).toHaveBeenCalledWith(11, { listed: false })
    expect(card(w).get('[data-testid=market-state]').text()).toBe('未开通')
  })

  it('account-configuration reasons never reveal device / session limits (list and error), each text once', async () => {
    const w = await mountView({ views: { 11: view({ can_list: false, unavailable_reasons: ['unlimited_devices', 'max_sessions_enabled', 'protection_invalid'] }) } })
    const items = card(w).findAll('[data-testid=market-reasons] li')
    expect(items).toHaveLength(1)
    expect(items[0].text()).toBe('· 这个号的设置暂不支持共享。请联系站点管理员。')
    expect(card(w).text()).not.toMatch(/设备|会话|并发|预留/)
    w.unmount()
    const w2 = await mountView({ views: { 11: view() } })
    market.setListing.mockRejectedValueOnce({ status: 409, reason: 'MARKET_ACCOUNT_NOT_ELIGIBLE', metadata: { reason: 'unlimited_devices' }, message: 'x' })
    await card(w2).get('[data-testid=market-share]').trigger('click')
    await card(w2).get('dialog .btn-primary').trigger('click')
    await flushPromises()
    expect(card(w2).get('[data-testid=market-error]').text()).toBe('这个号暂时不能共享：这个号的设置暂不支持共享。请联系站点管理员。')
  })

  it('two accounts: a failed read stays on its own line; the other card and the earnings tab still show', async () => {
    const w = await mountView({
      accounts: [account(), account({ account_id: 12, display_name: 'Pro 号' })],
      views: { 11: view(), 12: Object.assign(new Error('boom'), { status: 502 }) }
    })
    expect(w.get('[data-testid=market-error-12]').text()).toContain('共享状态读取失败')
    expect(w.find('[data-testid=market-error-11]').exists()).toBe(false)
    expect(card(w).get('[data-testid=market-state]').text()).toBe('自用')
    expect(w.find('[data-testid=hosted-tab-earnings]').exists()).toBe(true)
  })

  it('one listing action at a time per page: pause in flight disables sharing', async () => {
    const w = await mountView({ views: { 11: view() } })
    hosted.setOwnerState.mockReturnValueOnce(new Promise(() => undefined))
    await openMore(w, 11)
    await w.get('[data-testid=hosted-pause]').trigger('click')
    expect(w.get('[data-testid=market-share]').attributes('disabled')).toBeDefined()
  })

  it('the shared action lock is released even when the page was left before the answer', async () => {
    const opts = await globalOpts()
    const w = await mountView({ views: { 11: view() } })
    let resolve!: (v: unknown) => void
    market.setListing.mockReturnValueOnce(new Promise((r) => (resolve = r)))
    await w.get('[data-testid=market-share]').trigger('click')
    await w.get('[data-testid=market-11] dialog .btn-primary').trigger('click')
    w.unmount()
    resolve(SHARED)
    await flushPromises()
    market.getListing.mockResolvedValue(SHARED)
    const again = mount(HostedView, opts)
    await flushPromises()
    expect(again.get('[data-testid=market-self-use]').attributes('disabled')).toBeUndefined()
    await openMore(again, 11)
    expect(again.get('[data-testid=hosted-pause]').attributes('disabled')).toBeUndefined()
  })

  it('a switch answered after leaving the page: the left card neither applies nor announces it; the new page re-reads', async () => {
    const opts = await globalOpts()
    const w = await mountView({ views: { 11: view({ version: 2 }) } })
    const notify = vi.spyOn((await import('@/stores/app')).useAppStore(), 'notify')
    let resolve!: (v: unknown) => void
    market.setListing.mockReturnValueOnce(new Promise((r) => (resolve = r)))
    await w.get('[data-testid=market-share]').trigger('click')
    await w.get('[data-testid=market-11] dialog .btn-primary').trigger('click')
    w.unmount()
    // The new page reads a newer 自用 view (v4).
    market.getListing.mockResolvedValue(view({ version: 4 }))
    const again = mount(HostedView, opts)
    await flushPromises()
    const before = market.getListing.mock.calls.length
    resolve({ ...SHARED, version: 3 })
    await flushPromises()
    expect(notify).not.toHaveBeenCalledWith('ok', expect.anything())
    expect(market.getListing.mock.calls.length).toBeGreaterThan(before)
    expect(again.get('[data-testid=market-state]').text()).toBe('自用')
    again.unmount()
  })

  it('a listing action answered after the page was re-entered: the new page shows the result', async () => {
    const opts = await globalOpts()
    const w = await mountView({ views: { 11: view() } })
    let resolve!: (v: unknown) => void
    market.setListing.mockReturnValueOnce(new Promise((r) => (resolve = r)))
    await w.get('[data-testid=market-share]').trigger('click')
    await w.get('[data-testid=market-11] dialog .btn-primary').trigger('click')
    w.unmount()
    // Re-entered while the request is still open: the server still says 自用.
    const again = mount(HostedView, opts)
    await flushPromises()
    expect(again.get('[data-testid=market-state]').text()).toBe('自用')
    market.getListing.mockResolvedValue(SHARED)
    resolve(SHARED)
    await flushPromises()
    expect(again.get('[data-testid=market-state]').text()).toBe('共享中')
  })

  it('a failed ledger probe (all balances zero) keeps the section and a retry', async () => {
    market.entries.mockRejectedValue({ status: 500, message: 'boom' })
    const w = await mountView({ views: { 11: view() }, earnings: ZERO, query: EARNINGS_TAB })
    expect(w.find('[data-testid=earnings]').exists()).toBe(true)
    expect(w.find('[data-testid=earnings-error]').exists()).toBe(true)
  })

  it('a listing answer older than the view on screen is dropped, the state read again, and no success is announced', async () => {
    const w = await mountView({ views: { 11: view({ version: 5 }) } })
    const notify = vi.spyOn((await import('@/stores/app')).useAppStore(), 'notify')
    market.setListing.mockResolvedValueOnce({ ...SHARED, version: 4 })
    await w.get('[data-testid=market-share]').trigger('click')
    await w.get('[data-testid=market-11] dialog .btn-primary').trigger('click')
    await flushPromises()
    expect(market.getListing).toHaveBeenCalledTimes(2)
    expect(w.get('[data-testid=market-state]').text()).toBe('自用')
    expect(notify).not.toHaveBeenCalledWith('ok', expect.anything())
  })

  it('a GET older than the view on screen never rolls it back: read once more, then the screen keeps its view', async () => {
    const w = await mountView({ views: { 11: { ...SHARED, version: 5 } } })
    const before = market.getListing.mock.calls.length
    market.getListing.mockResolvedValue(view({ version: 4 }))
    useHostedStore().notifyListingChanged(11)
    await flushPromises()
    expect(market.getListing.mock.calls.length).toBe(before + 2)
    expect(card(w).get('[data-testid=market-state]').text()).toBe('共享中')
    // A newer (or equal) version is taken.
    market.getListing.mockResolvedValue(view({ version: 6 }))
    useHostedStore().notifyListingChanged(11)
    await flushPromises()
    expect(card(w).get('[data-testid=market-state]').text()).toBe('自用')
  })

  it('pause / resume answered after the page was re-entered: the new page re-reads that account\'s sharing card', async () => {
    const opts = await globalOpts()
    const w = await mountView({ views: { 11: SHARED } })
    let resolve!: (v: unknown) => void
    hosted.setOwnerState.mockReturnValueOnce(new Promise((r) => (resolve = r)))
    await openMore(w, 11)
    await w.get('[data-testid=hosted-pause]').trigger('click')
    w.unmount()
    const again = mount(HostedView, opts)
    await flushPromises()
    const before = market.getListing.mock.calls.length
    market.getListing.mockResolvedValue({ ...SHARED, version: 4, unavailable_reasons: ['owner_paused'] })
    resolve({ id: 11, owner_paused: true, withdraw_requested: false })
    await flushPromises()
    expect(market.getListing.mock.calls.length).toBeGreaterThan(before)
    expect(again.get('[data-testid=market-mode-hint]').text()).toBe('共享中，但已暂停，当前不接新请求。')
    again.unmount()
  })

  it('reasons map to plain text with a generic one for unknown codes; the share button stays off', async () => {
    const w = await mountView({
      views: { 11: view({ can_list: false, unavailable_reasons: ['proxy_unavailable', 'owner_paused', 'brand_new_reason'] }) }
    })
    const reasons = w.get('[data-testid=market-reasons]').text()
    expect(reasons).toContain('代理不可用')
    expect(reasons).toContain('你已暂停这个号')
    expect(reasons).toContain('暂时不满足共享条件')
    expect(reasons).not.toContain('brand_new_reason')
    // The sharing view says paused while the account list does not (yet): no way to start sharing, the reason stays listed.
    expect(w.find('[data-testid=market-share]').exists()).toBe(false)
    expect(w.find('[data-testid=market-ask-input]').exists()).toBe(false)
    w.unmount()
    const v = await mountView({ views: { 11: view({ can_list: false, unavailable_reasons: ['proxy_unavailable'] }) } })
    expect(v.get('[data-testid=market-share]').attributes('disabled')).toBeDefined()
  })

  it('409 / 400 / unknown errors show plain messages and the state is read again', async () => {
    const w = await mountView({ views: { 11: view() } })
    const attempt = async (err: unknown) => {
      market.setListing.mockRejectedValueOnce(err)
      await w.get('[data-testid=market-share]').trigger('click')
      await w.get('[data-testid=market-11] dialog .btn-primary').trigger('click')
      await flushPromises()
      return w.get('[data-testid=market-error]').text()
    }
    expect(await attempt({ status: 409, reason: 'MARKET_ADMIN_MEMBERSHIP_CONFLICT', message: 'x' })).toContain('管理员已把这个号放在这')
    expect(market.getListing).toHaveBeenCalledTimes(2)
    expect(await attempt({ status: 409, reason: 'MARKET_ACCOUNT_NOT_ELIGIBLE', metadata: { reason: 'switch_cooldown' }, message: 'x' })).toBe('这个号暂时不能共享：刚切换过，暂时不能再切换')
    expect(await attempt({ status: 409, reason: 'MARKET_DISABLED', message: 'x' })).toContain('共享市场暂未开放')
    expect(await attempt({ status: 400, reason: 'MARKET_SOMETHING_NEW', message: 'x' })).toBe('没有成功，请再试一次。')
    // A bare 429 (not the cooldown) is not reported as one.
    expect(await attempt({ status: 429, message: 'slow down' })).toBe('没有成功，请再试一次。')
  })

  it('earnings ledger: no buyer identity, account named «托管号 #id», keyset load more', async () => {
    market.entries.mockResolvedValueOnce({
      items: [
        { id: 9, kind: 'accrue', amount: '0.8', status: 'frozen', available_at: '2026-11-26T00:00:00Z', created_at: '2026-11-19T00:00:00Z', account_id: 11, model: 'claude-sonnet-5' },
        { id: 8, kind: 'convert', amount: '-2', status: 'converted', available_at: null, created_at: '2026-11-18T00:00:00Z', account_id: null, model: null }
      ],
      next_cursor: 8
    })
    const w = await mountView({ views: { 11: view() }, earnings: SOME, query: EARNINGS_TAB })
    const rows = w.findAll('[data-testid=earnings-row]')
    expect(rows).toHaveLength(2)
    // The account is named as on its card (no name, no login: 托管号 #id in the page's language).
    expect(rows[0].get('[data-testid=earnings-row-account]').text()).toBe('托管号 #11')
    expect(rows[0].text()).toContain('出售收益')
    expect(rows[0].text()).toContain('冻结中')
    expect(rows[1].text()).toContain('-$2.00')
    expect(market.entries).toHaveBeenLastCalledWith(null, 20)
    market.entries.mockResolvedValueOnce({ items: [{ id: 7, kind: 'reverse', amount: '-0.5', status: 'reversed', available_at: '2026-11-24T00:00:00Z', created_at: '2026-11-17T00:00:00Z', account_id: 11, model: null }], next_cursor: null })
    await w.get('[data-testid=earnings-more]').trigger('click')
    await flushPromises()
    expect(market.entries).toHaveBeenLastCalledWith(8, 20)
    expect(w.findAll('[data-testid=earnings-row]')).toHaveLength(3)
    expect(w.find('[data-testid=earnings-more]').exists()).toBe(false)
  })

  describe('convert to balance', () => {
    async function openDialog(earnings: OwnerEarnings = SOME) {
      const w = await mountView({ views: { 11: view() }, earnings, query: EARNINGS_TAB })
      const auth = useAuthStore()
      vi.spyOn(auth, 'refreshUser').mockResolvedValue({} as never)
      await w.get('[data-testid=earnings-convert]').trigger('click')
      return { w, auth }
    }
    const confirm = (w: Awaited<ReturnType<typeof openDialog>>['w']) => w.get('[data-testid=earnings] form').trigger('submit')

    it('«全部» fills the available amount floored to cents', async () => {
      const { w } = await openDialog()
      await w.get('[data-testid=earnings-all]').trigger('click')
      expect((w.get('[data-testid=earnings-amount]').element as HTMLInputElement).value).toBe('3.49')
    })

    it('rejects bad amounts before sending', async () => {
      const { w } = await openDialog()
      for (const [input, text] of [
        ['0.5', '最少转入'],
        ['3.5', '超过可用收益'],
        ['1.234', '最多两位小数'],
        ['abc', '大于 0']
      ]) {
        await w.get('[data-testid=earnings-amount]').setValue(input)
        await confirm(w)
        await flushPromises()
        expect(w.get('[data-testid=earnings-convert-error]').text()).toContain(text)
      }
      expect(market.convert).not.toHaveBeenCalled()
    })

    it('reuses one request id across retries, a second click and reopening; a new one after success', async () => {
      const { w, auth } = await openDialog()
      await w.get('[data-testid=earnings-amount]').setValue('2.50')
      // Timeout (no answer), and its automatic replay times out too: the outcome stays unknown.
      market.convert.mockRejectedValueOnce({ status: 0, code: 'NETWORK', message: 'network' }).mockRejectedValueOnce({ status: 0, code: 'NETWORK', message: 'network' })
      await confirm(w)
      await flushPromises()
      expect(w.get('[data-testid=earnings-convert-error]').text()).toContain('不会重复转入')
      const first = market.convert.mock.calls[0][1] as string
      expect(market.convert.mock.calls[0][0]).toBe('2.5')
      expect(market.convert.mock.calls[1]).toEqual(['2.5', first])

      // Server error (and its replay): still unknown.
      market.convert.mockRejectedValueOnce({ status: 502, message: 'bad gateway' }).mockRejectedValueOnce({ status: 502, message: 'bad gateway' })
      await confirm(w)
      await flushPromises()
      expect(market.convert.mock.calls[2][1]).toBe(first)
      expect(market.convert.mock.calls[3][1]).toBe(first)

      // Close and reopen: the unsettled attempt keeps its id.
      await w.get('[data-testid=earnings] dialog .btn-line').trigger('click')
      await w.get('[data-testid=earnings-convert]').trigger('click')
      await w.get('[data-testid=earnings-amount]').setValue('2.5')

      // Double click while the request is in flight: only one request.
      let resolve!: (v: unknown) => void
      market.convert.mockReturnValueOnce(new Promise((r) => (resolve = r)))
      await confirm(w)
      await confirm(w)
      expect(market.convert).toHaveBeenCalledTimes(5)
      expect(market.convert.mock.calls[4][1]).toBe(first)
      market.earnings.mockResolvedValue({ ...SOME, available: '0.9999999999', converted_total: '4.5' })
      resolve({ entry_id: 4, request_id: first, amount: '2.5', created_at: 'x', replayed: true })
      await flushPromises()
      expect(auth.refreshUser).toHaveBeenCalled()
      // The page read once on mount, then once per change of the transfer record (it appeared on the first attempt,
      // the outcome settled, the record was cleared) and twice per unknown answer (before the replay, after it).
      expect(market.earnings).toHaveBeenCalledTimes(8)
      expect(w.get('[data-testid=earnings-converted]').text()).toBe('$4.50')

      expect(document.querySelector('[data-testid=earnings] dialog')?.hasAttribute('open')).toBe(false)

      // The next conversion is a new attempt with a new id.
      market.earnings.mockResolvedValue(SOME)
      await w.vm.$nextTick()
    })

    it('after a success the next conversion gets a new id', async () => {
      const { w } = await openDialog()
      await w.get('[data-testid=earnings-amount]').setValue('1')
      market.convert.mockResolvedValue({ entry_id: 1, request_id: 'r', amount: '1', created_at: 'x', replayed: false })
      await confirm(w)
      await flushPromises()
      await w.get('[data-testid=earnings-convert]').trigger('click')
      await w.get('[data-testid=earnings-amount]').setValue('1')
      await confirm(w)
      await flushPromises()
      expect(market.convert).toHaveBeenCalledTimes(2)
      expect(market.convert.mock.calls[0][1]).not.toBe(market.convert.mock.calls[1][1])
    })

    it('a definite 4xx ends the attempt: conflict and insufficient get a fresh id next time', async () => {
      const { w } = await openDialog()
      await w.get('[data-testid=earnings-amount]').setValue('2')
      market.convert.mockRejectedValueOnce({ status: 409, reason: 'MARKET_EARNING_CONVERT_CONFLICT', message: 'x' })
      await confirm(w)
      await flushPromises()
      expect(w.get('[data-testid=earnings-convert-error]').text()).toContain('上一次转入已经完成')
      // A settled attempt clears the amount: the next one is typed again.
      expect((w.get('[data-testid=earnings-amount]').element as HTMLInputElement).value).toBe('')
      await w.get('[data-testid=earnings-amount]').setValue('2')
      market.convert.mockRejectedValueOnce({ status: 409, reason: 'MARKET_EARNING_INSUFFICIENT', message: 'x' })
      await confirm(w)
      await flushPromises()
      expect(w.get('[data-testid=earnings-convert-error]').text()).toContain('可用收益不足')
      await w.get('[data-testid=earnings-amount]').setValue('2')
      market.convert.mockResolvedValueOnce({ entry_id: 5, request_id: 'r', amount: '2', created_at: 'x', replayed: false })
      await confirm(w)
      await flushPromises()
      const ids = market.convert.mock.calls.map((c) => c[1])
      expect(new Set(ids).size).toBe(3)
    })

    it('an unknown outcome is replayed with the same id and amount, even when the balance no longer covers it', async () => {
      const { w } = await openDialog()
      await w.get('[data-testid=earnings-amount]').setValue('3')
      market.convert.mockRejectedValueOnce({ status: 504, message: 'timeout' }).mockRejectedValueOnce({ status: 504, message: 'timeout' })
      await confirm(w)
      await flushPromises()
      const [amount, id] = market.convert.mock.calls[0]
      expect(market.convert.mock.calls[1]).toEqual([amount, id])
      w.unmount()

      // It went through after all: on the next visit the summary shows less than the attempt.
      market.earnings.mockResolvedValue({ ...SOME, available: '0.4999999999', converted_total: '5' })
      const again = mount(HostedView, await globalOpts(EARNINGS_TAB))
      await flushPromises()
      expect(again.get('[data-testid=earnings-convert]').attributes('disabled')).toBeUndefined()
      await again.get('[data-testid=earnings-convert]').trigger('click')
      expect(again.get('[data-testid=earnings-pending]').text()).toContain('$3.00')
      expect(again.get('[data-testid=earnings-amount]').attributes('disabled')).toBeDefined()
      market.convert.mockResolvedValueOnce({ entry_id: 4, request_id: id, amount: '3', created_at: 'x', replayed: true })
      await again.get('[data-testid=earnings] form').trigger('submit')
      await flushPromises()
      expect(market.convert.mock.calls[2]).toEqual([amount, id])
      expect(again.find('[data-testid=earnings-convert-error]').exists()).toBe(false)
      again.unmount()
    })

    it('a 5xx says "结果未知，正在核对…", re-reads the summary and replays the same id once; the real outcome is shown', async () => {
      const { w, auth } = await openDialog()
      const notify = vi.spyOn((await import('@/stores/app')).useAppStore(), 'notify')
      await w.get('[data-testid=earnings-amount]').setValue('2')
      let answer!: (v: unknown) => void
      market.convert.mockRejectedValueOnce({ status: 502, message: 'bad gateway' }).mockReturnValueOnce(new Promise((r) => (answer = r)))
      const readsBefore = market.earnings.mock.calls.length
      await confirm(w)
      await flushPromises()
      // Checking: never "failed"; the summary is read again while the same request is asked once more.
      expect(w.get('[data-testid=earnings-convert-error]').text()).toBe('结果未知，正在核对…')
      expect(market.earnings.mock.calls.length).toBeGreaterThan(readsBefore)
      expect(market.convert).toHaveBeenCalledTimes(2)
      expect(market.convert.mock.calls[1]).toEqual(market.convert.mock.calls[0])
      // The dialog stays busy: Esc does not close it while the check runs.
      const dialog = w.get('[data-testid=earnings] dialog')
      dialog.element.dispatchEvent(new Event('cancel', { cancelable: true }))
      await flushPromises()
      expect(dialog.element.hasAttribute('open')).toBe(true)
      // The server says the first one went through: that is the outcome shown.
      market.earnings.mockResolvedValue({ ...SOME, available: '1.4999999999', converted_total: '4' })
      answer({ entry_id: 9, request_id: market.convert.mock.calls[0][1], amount: '2', created_at: 'x', replayed: true })
      await flushPromises()
      expect(notify).toHaveBeenCalledWith('ok', '已转入 $2.00，余额已更新。')
      expect(dialog.element.hasAttribute('open')).toBe(false)
      expect(auth.refreshUser).toHaveBeenCalled()
      expect(w.get('[data-testid=earnings-converted]').text()).toBe('$4.00')
      expect(localStorage.getItem(`ccyou.market.pendingConvert.${OWNER_ID}`)).toBeNull()
    })

    it('a replay that is refused for good settles the attempt and says why (no "unknown" left behind)', async () => {
      const { w } = await openDialog()
      await w.get('[data-testid=earnings-amount]').setValue('2')
      market.convert.mockRejectedValueOnce({ status: 0, code: 'NETWORK', message: 'network' }).mockRejectedValueOnce({ status: 409, reason: 'MARKET_EARNING_INSUFFICIENT', message: 'x' })
      await confirm(w)
      await flushPromises()
      expect(w.get('[data-testid=earnings-convert-error]').text()).toContain('可用收益不足')
      expect(w.find('[data-testid=earnings-pending]').exists()).toBe(false)
      expect(localStorage.getItem(`ccyou.market.pendingConvert.${OWNER_ID}`)).toBeNull()
    })

    it('a 5xx carrying a business reason decides nothing: it is replayed with the same id like any 5xx', async () => {
      const { w } = await openDialog()
      await w.get('[data-testid=earnings-amount]').setValue('2')
      market.convert
        .mockRejectedValueOnce({ status: 500, reason: 'MARKET_EARNING_INSUFFICIENT', message: 'x' })
        .mockResolvedValueOnce({ entry_id: 3, request_id: 'r', amount: '2', created_at: 'x', replayed: true })
      await confirm(w)
      await flushPromises()
      expect(market.convert).toHaveBeenCalledTimes(2)
      expect(market.convert.mock.calls[1]).toEqual(market.convert.mock.calls[0])
      expect(document.querySelector('[data-testid=earnings] dialog')?.hasAttribute('open')).toBe(false)
    })

    it('no automatic replay as another account: a 502 after another tab signed in as someone else sends nothing and clears nothing', async () => {
      const { w, auth } = await openDialog()
      await w.get('[data-testid=earnings-amount]').setValue('2')
      let fail!: (e: unknown) => void
      market.convert.mockReturnValueOnce(new Promise((_, r) => (fail = r)))
      await confirm(w)
      await flushPromises()
      const refreshes = (auth.refreshUser as unknown as { mock: { calls: unknown[] } }).mock.calls.length
      // Another tab signs in as user 8 (shared storage): the next request would carry 8's token.
      localStorage.setItem('auth_user', JSON.stringify({ id: 8 }))
      fail({ status: 502, message: 'bad gateway' })
      await flushPromises()
      expect(market.convert).toHaveBeenCalledTimes(1)
      expect(w.get('[data-testid=earnings-convert-error]').text()).toContain('当前登录的账号已变化')
      // The record of user 7 stays for when 7 is signed in again; no balance read as the other account.
      expect(JSON.parse(localStorage.getItem(`ccyou.market.pendingConvert.${OWNER_ID}`) ?? 'null')?.amount).toBe('2')
      expect((auth.refreshUser as unknown as { mock: { calls: unknown[] } }).mock.calls.length).toBe(refreshes)
    })

    it('a manual retry after another tab signed in as someone else sends nothing and keeps the record', async () => {
      const { w } = await openDialog()
      await w.get('[data-testid=earnings-amount]').setValue('2')
      let fail!: (e: unknown) => void
      market.convert.mockReturnValueOnce(new Promise((_, r) => (fail = r)))
      await confirm(w)
      await flushPromises()
      // Tab B signs in as user 8; A's first answer is a 502 and the automatic replay is blocked.
      localStorage.setItem('auth_user', JSON.stringify({ id: 8 }))
      fail({ status: 502, message: 'bad gateway' })
      await flushPromises()
      expect(market.convert).toHaveBeenCalledTimes(1)
      // The owner clicks 确认转入 again on A: nothing goes out with B's token, the record of 7 stays.
      market.convert.mockResolvedValue({ entry_id: 1, request_id: 'x', amount: '2', created_at: 'x', replayed: false })
      await confirm(w)
      await flushPromises()
      expect(market.convert).toHaveBeenCalledTimes(1)
      expect(w.get('[data-testid=earnings-convert-error]').text()).toBe('当前登录的账号已变化，这笔转入没有再发出。请刷新页面后再核对。')
      expect(JSON.parse(localStorage.getItem(`ccyou.market.pendingConvert.${OWNER_ID}`) ?? 'null')?.amount).toBe('2')
      // Signed in as 7 again: the retry goes out with the same id.
      localStorage.setItem('auth_user', JSON.stringify({ id: OWNER_ID }))
      await confirm(w)
      await flushPromises()
      expect(market.convert).toHaveBeenCalledTimes(2)
      expect(market.convert.mock.calls[1]).toEqual(market.convert.mock.calls[0])
    })

    it('this tab\'s user moved to another account (a refresh read the other tab\'s token) while the store mirrors 7\'s record: a manual retry sends nothing', async () => {
      const { w, auth } = await openDialog()
      await w.get('[data-testid=earnings-amount]').setValue('2')
      market.convert.mockRejectedValueOnce({ status: 0, code: 'NETWORK', message: 'x' }).mockRejectedValueOnce({ status: 0, code: 'NETWORK', message: 'x' })
      await confirm(w)
      await flushPromises()
      expect(market.convert).toHaveBeenCalledTimes(2)
      // Tab B signed in as 8; A's /auth/me refresh adopted 8 (memory and storage). The store still mirrors 7's record.
      localStorage.setItem('auth_user', JSON.stringify({ id: 8 }))
      auth.user = { ...(auth.user as NonNullable<typeof auth.user>), id: 8 }
      market.convert.mockResolvedValue({ entry_id: 1, request_id: 'x', amount: '2', created_at: 'x', replayed: false })
      await confirm(w)
      await flushPromises()
      expect(market.convert).toHaveBeenCalledTimes(2)
      expect(w.get('[data-testid=earnings-convert-error]').text()).toBe('当前登录的账号已变化，这笔转入没有再发出。请刷新页面后再核对。')
      expect(JSON.parse(localStorage.getItem(`ccyou.market.pendingConvert.${OWNER_ID}`) ?? 'null')?.amount).toBe('2')
    })

    it('a first send never goes out as another account either', async () => {
      const { w } = await openDialog()
      await w.get('[data-testid=earnings-amount]').setValue('2')
      localStorage.setItem('auth_user', JSON.stringify({ id: 8 }))
      await confirm(w)
      await flushPromises()
      expect(market.convert).not.toHaveBeenCalled()
      expect(w.get('[data-testid=earnings-convert-error]').text()).toContain('当前登录的账号已变化')
    })

    it('an unknown replay also reads the balance again (not left at the value before the write)', async () => {
      const { w, auth } = await openDialog()
      await w.get('[data-testid=earnings-amount]').setValue('2')
      market.convert.mockRejectedValueOnce({ status: 503, message: 'x' }).mockRejectedValueOnce({ status: 503, message: 'x' })
      await confirm(w)
      await flushPromises()
      expect(w.get('[data-testid=earnings-convert-error]').text()).toContain('结果未确认')
      expect(auth.refreshUser).toHaveBeenCalled()
    })

    it('no automatic replay when the record was settled elsewhere while the first request was out', async () => {
      const { w } = await openDialog()
      await w.get('[data-testid=earnings-amount]').setValue('2')
      let fail!: (e: unknown) => void
      market.convert.mockReturnValueOnce(new Promise((_, r) => (fail = r)))
      await confirm(w)
      await flushPromises()
      // Another tab got the answer and settled it.
      localStorage.removeItem(`ccyou.market.pendingConvert.${OWNER_ID}`)
      fail({ status: 504, message: 'timeout' })
      await flushPromises()
      expect(market.convert).toHaveBeenCalledTimes(1)
    })

    it('a retry dialog whose conversion was settled elsewhere never sends a new one', async () => {
      const { w } = await openDialog()
      await w.get('[data-testid=earnings-amount]').setValue('3')
      market.convert.mockRejectedValueOnce({ status: 503, message: 'busy' }).mockRejectedValueOnce({ status: 503, message: 'busy' })
      await confirm(w)
      await flushPromises()
      expect(market.convert).toHaveBeenCalledTimes(2)
      // Reopened as a retry of that conversion …
      await w.get('[data-testid=earnings] dialog .btn-line').trigger('click')
      await w.get('[data-testid=earnings-convert]').trigger('click')
      expect(w.get('[data-testid=earnings-pending]').text()).toContain('$3.00')
      // … which another visit then settles (success).
      const { useHostedStore } = await import('@/stores/hosted')
      useHostedStore().pendingConvert = null
      await flushPromises()
      expect(document.querySelector('[data-testid=earnings] dialog')?.hasAttribute('open')).toBe(false)
      // Confirming the (now closed) dialog sends nothing new.
      await confirm(w)
      await flushPromises()
      expect(market.convert).toHaveBeenCalledTimes(2)
    })

    it('an unsettled conversion survives a page reload (fresh store): the retry sends the same id and amount', async () => {
      const { w } = await openDialog()
      await w.get('[data-testid=earnings-amount]').setValue('2.5')
      market.convert.mockRejectedValueOnce({ status: 0, code: 'NETWORK', message: 'network' }).mockRejectedValueOnce({ status: 0, code: 'NETWORK', message: 'network' })
      await confirm(w)
      await flushPromises()
      const [amount, id] = market.convert.mock.calls[0]
      expect(JSON.parse(localStorage.getItem(`ccyou.market.pendingConvert.${OWNER_ID}`) ?? 'null')).toEqual({ requestId: id, amount })
      w.unmount()

      // Reload: a new Pinia, the same signed-in user.
      freshPinia()
      const again = mount(HostedView, await globalOpts(EARNINGS_TAB))
      await flushPromises()
      await again.get('[data-testid=earnings-convert]').trigger('click')
      expect(again.get('[data-testid=earnings-pending]').text()).toContain('$2.50')
      market.convert.mockResolvedValueOnce({ entry_id: 4, request_id: id, amount: '2.5', created_at: 'x', replayed: true })
      await again.get('[data-testid=earnings] form').trigger('submit')
      await flushPromises()
      expect(market.convert.mock.calls[2]).toEqual([amount, id])
      // Settled (a replay counts): storage is cleared.
      expect(localStorage.getItem(`ccyou.market.pendingConvert.${OWNER_ID}`)).toBeNull()
      again.unmount()
    })

    it('429, 401/403 and 5xx keep the id and amount ("结果未确认，可重试")', async () => {
      const { w } = await openDialog()
      await w.get('[data-testid=earnings-amount]').setValue('2')
      for (const err of [{ status: 429, message: 'slow down' }, { status: 403, message: 'forbidden' }, { status: 500, reason: 'MARKET_EARNING_UNAVAILABLE', message: 'x' }]) {
        // A refusal (429, 403) is not replayed; a 5xx is, once, with the same id (unknown again here).
        market.convert.mockRejectedValueOnce(err)
        if (err.status >= 500) market.convert.mockRejectedValueOnce(err)
        await confirm(w)
        await flushPromises()
        expect(w.get('[data-testid=earnings-convert-error]').text()).toContain('结果未确认，可重试')
        expect(w.get('[data-testid=earnings-pending]').text()).toContain('$2.00')
      }
      const ids = new Set(market.convert.mock.calls.map((c) => c[1]))
      expect(ids.size).toBe(1)
      expect(localStorage.getItem(`ccyou.market.pendingConvert.${OWNER_ID}`)).not.toBeNull()
    })

    it('two tabs: B cannot start a new conversion while A has one unsettled; B retries A\'s id; settling never deletes another id', async () => {
      const key = `ccyou.market.pendingConvert.${OWNER_ID}`
      const opts = await globalOpts(EARNINGS_TAB)
      hosted.listOwnedAccounts.mockResolvedValue([account()])
      market.getListing.mockResolvedValue(view())
      market.earnings.mockResolvedValue(SOME)
      // Tab B is open first (nothing pending yet) and starts typing.
      freshPinia()
      const tabB = mount(HostedView, opts)
      await flushPromises()
      await tabB.get('[data-testid=earnings-convert]').trigger('click')
      await tabB.get('[data-testid=earnings-amount]').setValue('1')
      // Tab A (another store, same storage) records a conversion whose answer is lost.
      const aId = '11111111-1111-4111-8111-111111111111'
      localStorage.setItem(key, JSON.stringify({ requestId: aId, amount: '3' }))
      // B's new conversion is refused: it shows A's and sends nothing.
      await tabB.get('[data-testid=earnings] form').trigger('submit')
      await flushPromises()
      expect(market.convert).not.toHaveBeenCalled()
      expect(tabB.get('[data-testid=earnings-pending]').text()).toContain('$3.00')
      expect(tabB.get('[data-testid=earnings-convert-error]').text()).toContain('结果未确认，可重试')
      // Confirming again retries A's id and amount.
      let resolve!: (v: unknown) => void
      market.convert.mockReturnValueOnce(new Promise((r) => (resolve = r)))
      await tabB.get('[data-testid=earnings] form').trigger('submit')
      expect(market.convert.mock.calls[0]).toEqual(['3', aId])
      // Meanwhile another conversion replaced the record (e.g. A settled and started a new one).
      const otherId = '22222222-2222-4222-8222-222222222222'
      localStorage.setItem(key, JSON.stringify({ requestId: otherId, amount: '1' }))
      resolve({ entry_id: 1, request_id: aId, amount: '3', created_at: 'x', replayed: true })
      await flushPromises()
      // Compare-and-delete: the other conversion is still recorded.
      expect(JSON.parse(localStorage.getItem(key) ?? 'null')).toEqual({ requestId: otherId, amount: '1' })
      tabB.unmount()
    })

    it('no record, no request: a storage that refuses the write blocks the conversion', async () => {
      const { w } = await openDialog()
      const spy = vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => {
        throw new Error('QuotaExceededError')
      })
      await w.get('[data-testid=earnings-amount]').setValue('1')
      await confirm(w)
      await flushPromises()
      spy.mockRestore()
      expect(market.convert).not.toHaveBeenCalled()
      expect(w.get('[data-testid=earnings-convert-error]').text()).toContain('无法保存转换记录')
    })

    it('BALANCE_OUT_OF_RANGE is not terminal: the id and amount are kept', async () => {
      const { w } = await openDialog()
      await w.get('[data-testid=earnings-amount]').setValue('1')
      market.convert.mockRejectedValueOnce({ status: 400, reason: 'BALANCE_OUT_OF_RANGE', message: 'x' })
      await confirm(w)
      await flushPromises()
      expect(w.get('[data-testid=earnings-pending]').text()).toContain('$1.00')
      expect(localStorage.getItem(`ccyou.market.pendingConvert.${OWNER_ID}`)).not.toBeNull()
    })

    it('two tabs confirming at once (Web Locks): one request id is created and sent; no lock is held during the request', async () => {
      const held: string[] = []
      let chain: Promise<unknown> = Promise.resolve()
      const request = vi.fn((name: string, fn: () => unknown) => {
        const run = chain.then(async () => {
          held.push(name)
          try {
            return await fn()
          } finally {
            held.pop()
          }
        })
        chain = run.catch(() => undefined)
        return run
      })
      Object.defineProperty(navigator, 'locks', { value: { request }, configurable: true })
      try {
        hosted.listOwnedAccounts.mockResolvedValue([account()])
        market.getListing.mockResolvedValue(view())
        market.earnings.mockResolvedValue(SOME)
        const opts = await globalOpts(EARNINGS_TAB)
        const tabs = []
        for (const amt of ['1', '2']) {
          freshPinia()
          const w = mount(HostedView, opts)
          await flushPromises()
          await w.get('[data-testid=earnings-convert]').trigger('click')
          await w.get('[data-testid=earnings-amount]').setValue(amt)
          tabs.push(w)
        }
        const heldDuringRequest: number[] = []
        market.convert.mockImplementation(async () => {
          heldDuringRequest.push(held.length)
          throw { status: 0, message: 'network' }
        })
        await Promise.all(tabs.map((w) => w.get('[data-testid=earnings] form').trigger('submit')))
        await flushPromises()
        // One tab sent it (and replayed it once, same id, after no answer); the other sent nothing.
        expect(heldDuringRequest).toEqual([0, 0])
        expect(market.convert).toHaveBeenCalledTimes(2)
        const sentId = market.convert.mock.calls[0][1]
        expect(market.convert.mock.calls[1][1]).toBe(sentId)
        expect(JSON.parse(localStorage.getItem(`ccyou.market.pendingConvert.${OWNER_ID}`) ?? 'null').requestId).toBe(sentId)
        tabs.forEach((w) => w.unmount())
      } finally {
        Reflect.deleteProperty(navigator, 'locks')
      }
    })

    it('an unreadable record: no POST, no overwrite; the user clears it explicitly after checking the ledger', async () => {
      const key = `ccyou.market.pendingConvert.${OWNER_ID}`
      localStorage.setItem(key, '{"requestId":"not-a-uuid"')
      const { w } = await openDialog()
      expect(w.get('[data-testid=earnings-unreadable]').text()).toContain('无法读取上一笔转换记录')
      await w.get('[data-testid=earnings-amount]').setValue('1')
      await confirm(w)
      await flushPromises()
      expect(market.convert).not.toHaveBeenCalled()
      expect(localStorage.getItem(key)).toBe('{"requestId":"not-a-uuid"')
      await w.get('[data-testid=earnings-clear-unreadable]').trigger('click')
      await flushPromises()
      expect(localStorage.getItem(key)).toBeNull()
      expect(w.find('[data-testid=earnings-unreadable]').exists()).toBe(false)
    })

    it('records the server would reject (nil UUID, zero amount) are unreadable: no POST, the record stays', async () => {
      const key = `ccyou.market.pendingConvert.${OWNER_ID}`
      for (const record of ['{"requestId":"00000000-0000-0000-0000-000000000000","amount":"1"}', '{"requestId":"33333333-3333-4333-8333-333333333333","amount":"0.00"}']) {
        localStorage.setItem(key, record)
        const { w } = await openDialog()
        expect(w.get('[data-testid=earnings-unreadable]').text()).toContain('清除并重新开始')
        await w.get('[data-testid=earnings-amount]').setValue('1')
        await confirm(w)
        await flushPromises()
        expect(market.convert).not.toHaveBeenCalled()
        expect(localStorage.getItem(key)).toBe(record)
        w.unmount()
      }
    })

    it('the create lock fails: no POST, "未发出转换"', async () => {
      const { w } = await openDialog()
      Object.defineProperty(navigator, 'locks', { value: { request: vi.fn(() => Promise.reject(new Error('lock'))) }, configurable: true })
      try {
        await w.get('[data-testid=earnings-amount]').setValue('1')
        await confirm(w)
        await flushPromises()
        expect(market.convert).not.toHaveBeenCalled()
        expect(w.get('[data-testid=earnings-convert-error]').text()).toContain('未发出转换')
      } finally {
        Reflect.deleteProperty(navigator, 'locks')
      }
    })

    it('success but the settle lock fails: success shown with a note, record kept, balance / summary / ledger refreshed', async () => {
      const { w, auth } = await openDialog()
      const appStore = (await import('@/stores/app')).useAppStore()
      const notify = vi.spyOn(appStore, 'notify')
      await w.get('[data-testid=earnings-amount]').setValue('1')
      let calls = 0
      const request = vi.fn((_n: string, fn: () => unknown) => (++calls === 1 ? Promise.resolve(fn()) : Promise.reject(new Error('lock'))))
      Object.defineProperty(navigator, 'locks', { value: { request }, configurable: true })
      try {
        market.convert.mockResolvedValueOnce({ entry_id: 1, request_id: 'x', amount: '1', created_at: 'x', replayed: false })
        const earningsBefore = market.earnings.mock.calls.length
        const entriesBefore = market.entries.mock.calls.length
        await confirm(w)
        await flushPromises()
        expect(notify).toHaveBeenCalledWith('ok', expect.stringContaining('本地记录未清理'))
        expect(localStorage.getItem(`ccyou.market.pendingConvert.${OWNER_ID}`)).not.toBeNull()
        expect(auth.refreshUser).toHaveBeenCalled()
        expect(market.earnings.mock.calls.length).toBeGreaterThan(earningsBefore)
        expect(market.entries.mock.calls.length).toBeGreaterThan(entriesBefore)
      } finally {
        Reflect.deleteProperty(navigator, 'locks')
      }
    })

    it('success but the record cannot be read back while settling: success with "本地记录未清理"', async () => {
      const { w } = await openDialog()
      const notify = vi.spyOn((await import('@/stores/app')).useAppStore(), 'notify')
      await w.get('[data-testid=earnings-amount]').setValue('1')
      let calls = 0
      let getItemSpy: { mockRestore: () => void } | null = null
      const request = vi.fn((_n: string, fn: () => unknown) => {
        if (++calls === 2) {
          getItemSpy = vi.spyOn(Storage.prototype, 'getItem').mockImplementation(() => {
            throw new Error('denied')
          })
        }
        return Promise.resolve(fn())
      })
      Object.defineProperty(navigator, 'locks', { value: { request }, configurable: true })
      try {
        market.convert.mockResolvedValueOnce({ entry_id: 1, request_id: 'x', amount: '1', created_at: 'x', replayed: false })
        await confirm(w)
        await flushPromises()
        expect(notify).toHaveBeenCalledWith('ok', expect.stringContaining('本地记录未清理'))
      } finally {
        getItemSpy?.mockRestore()
        Reflect.deleteProperty(navigator, 'locks')
      }
    })

    it('session switch while waiting for the settle lock: no toast, no balance refresh for the old user', async () => {
      const { w, auth } = await openDialog()
      const notify = vi.spyOn((await import('@/stores/app')).useAppStore(), 'notify')
      const { useHostedStore } = await import('@/stores/hosted')
      await w.get('[data-testid=earnings-amount]').setValue('1')
      let calls = 0
      let release!: () => void
      const gate = new Promise<void>((r) => (release = r))
      const request = vi.fn(async (_n: string, fn: () => unknown) => {
        if (++calls === 2) await gate
        return fn()
      })
      Object.defineProperty(navigator, 'locks', { value: { request }, configurable: true })
      try {
        market.convert.mockResolvedValueOnce({ entry_id: 1, request_id: 'x', amount: '1', created_at: 'x', replayed: false })
        await confirm(w)
        await flushPromises()
        useHostedStore().reset()
        release()
        await flushPromises()
        expect(notify).not.toHaveBeenCalledWith('ok', expect.anything())
        expect(auth.refreshUser).not.toHaveBeenCalled()
      } finally {
        Reflect.deleteProperty(navigator, 'locks')
      }
    })

    it('the explicit clear fails: an error is shown and the record stays', async () => {
      const key = `ccyou.market.pendingConvert.${OWNER_ID}`
      localStorage.setItem(key, '{broken')
      const { w } = await openDialog()
      Object.defineProperty(navigator, 'locks', { value: { request: vi.fn(() => Promise.reject(new Error('lock'))) }, configurable: true })
      try {
        await w.get('[data-testid=earnings-clear-unreadable]').trigger('click')
        await flushPromises()
        expect(w.get('[data-testid=earnings-convert-error]').text()).toContain('清除失败')
        expect(localStorage.getItem(key)).toBe('{broken')
      } finally {
        Reflect.deleteProperty(navigator, 'locks')
      }
    })

    it('getItem throws: no POST', async () => {
      const { w } = await openDialog()
      const spy = vi.spyOn(Storage.prototype, 'getItem').mockImplementation(() => {
        throw new Error('denied')
      })
      await w.get('[data-testid=earnings-amount]').setValue('1')
      await confirm(w)
      await flushPromises()
      spy.mockRestore()
      expect(market.convert).not.toHaveBeenCalled()
      expect(w.get('[data-testid=earnings-convert-error]').text()).toContain('无法读取上一笔转换记录')
    })

    it('a second mount cannot send while the first request is in flight, and a late answer never clears a newer attempt', async () => {
      freshPinia()
      hosted.listOwnedAccounts.mockResolvedValue([account()])
      market.getListing.mockResolvedValue(view())
      market.earnings.mockResolvedValue(SOME)
      const opts = await globalOpts(EARNINGS_TAB)
      const first = mount(HostedView, opts)
      await flushPromises()
      await first.get('[data-testid=earnings-convert]').trigger('click')
      await first.get('[data-testid=earnings-amount]').setValue('3')
      let resolveA!: (v: unknown) => void
      market.convert.mockReturnValueOnce(new Promise((r) => (resolveA = r)))
      await first.get('[data-testid=earnings] form').trigger('submit')
      first.unmount()

      // Same session, page opened again while A is still in flight: no second request can start.
      const second = mount(HostedView, opts)
      await flushPromises()
      expect(second.get('[data-testid=earnings-convert]').attributes('disabled')).toBeDefined()
      expect(market.convert).toHaveBeenCalledTimes(1)
      const refreshesBefore = market.earnings.mock.calls.length

      // A answers: settled; the next attempt is a new one with a new id.
      resolveA({ entry_id: 1, request_id: 'a', amount: '3', created_at: 'x', replayed: false })
      await flushPromises()
      // The page on screen (not the unmounted one) refreshes its summary.
      expect(market.earnings.mock.calls.length).toBeGreaterThan(refreshesBefore)
      await second.get('[data-testid=earnings-convert]').trigger('click')
      expect(second.find('[data-testid=earnings-pending]').exists()).toBe(false)
      await second.get('[data-testid=earnings-amount]').setValue('1')
      market.convert.mockRejectedValueOnce({ status: 0, message: 'network' }).mockRejectedValueOnce({ status: 0, message: 'network' })
      await second.get('[data-testid=earnings] form').trigger('submit')
      await flushPromises()
      expect(market.convert).toHaveBeenCalledTimes(3)
      expect(market.convert.mock.calls[1][1]).not.toBe(market.convert.mock.calls[0][1])
      expect(market.convert.mock.calls[2][1]).toBe(market.convert.mock.calls[1][1])
      expect(second.get('[data-testid=earnings-pending]').text()).toContain('$1.00')
      second.unmount()
    })
  })
})
