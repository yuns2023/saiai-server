import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { defineComponent, h } from 'vue'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { i18n } from '@/i18n'
import type { RedeemPurchase, RedeemPurchaseOverview } from '@/api'
import { useAppStore } from '@/stores/app'
import { useAuthStore } from '@/stores/auth'
import type { PublicSettings } from '@/types'

const purchaseApi = vi.hoisted(() => ({ overview: vi.fn(), purchase: vi.fn(), revoke: vi.fn() }))
const history = vi.hoisted(() => vi.fn())
vi.mock('@/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api')>()
  return {
    ...actual,
    authApi: { ...actual.authApi, me: vi.fn().mockRejectedValue({ status: 0 }) },
    redeemPurchaseApi: purchaseApi,
    redeemApi: { redeem: vi.fn(), history },
    subscriptionsApi: { summary: vi.fn().mockResolvedValue(null) },
    cryptoPayApi: {
      ...actual.cryptoPayApi,
      config: vi.fn().mockResolvedValue({ enabled: false, min_amount: '1', max_amount: '1', order_ttl_minutes: 1, networks: [] }),
      deposits: vi.fn().mockResolvedValue({ items: [], total: 0, page: 1, page_size: 10 })
    },
    paymentAPI: {
      getConfig: vi.fn().mockResolvedValue({
        config: { enabled: false, min_amount: 1, max_amount: 1000, order_timeout_minutes: 30, max_pending_orders: 3, recharge_fee_rate: 0 },
        payment_methods: []
      }),
      listPlans: vi.fn(),
      listMyOrders: vi.fn(),
      createOrder: vi.fn(),
      getOrder: vi.fn(),
      cancelOrder: vi.fn()
    }
  }
})
vi.mock('vue-router', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-router')>()
  return { ...actual, useRoute: () => ({ query: {} }), useRouter: () => ({ push: vi.fn(), replace: vi.fn() }) }
})

import BillingView from '../BillingView.vue'

/** jsdom has no <dialog>.showModal; render the dialog inline while open. */
const DialogStub = defineComponent({
  props: { open: Boolean, title: String, body: String, confirmLabel: String, danger: Boolean, busy: Boolean },
  emits: ['confirm', 'cancel'],
  setup(props, { emit, slots }) {
    return () =>
      props.open
        ? h('div', { 'data-testid': props.danger ? 'dialog-danger' : 'dialog' }, [
            h('p', props.body),
            slots.default?.(),
            h('button', { 'data-testid': 'dialog-confirm', disabled: props.busy, onClick: () => emit('confirm') }, props.confirmLabel),
            h('button', { 'data-testid': 'dialog-cancel', onClick: () => emit('cancel') }, 'cancel')
          ])
        : null
  }
})

const row = (id: number, status: RedeemPurchase['status'], extra: Partial<RedeemPurchase> = {}): RedeemPurchase => ({
  id,
  code: `c0de${id}`.padEnd(32, '0'),
  amount: 10 * id,
  status,
  used_at: status === 'used' ? '2026-11-16T09:00:00Z' : null,
  created_at: '2026-11-16T08:00:00Z',
  revoked_at: status === 'revoked' ? '2026-11-16T10:00:00Z' : null,
  ...extra
})

function overview(enabled: boolean, items: RedeemPurchase[] = [], extra: Partial<RedeemPurchaseOverview['config']> = {}): RedeemPurchaseOverview {
  return {
    config: { enabled, min_amount: 1, max_amount: 500, remaining_amount_24h: 1000, remaining_count_24h: 20, ...extra },
    items,
    pagination: { total: items.length, page: 1, page_size: 10, pages: 1 }
  }
}

async function mountView(balance = 100) {
  setActivePinia(createPinia())
  const auth = useAuthStore()
  auth.user = { id: 7, email: 'a@example.com', balance } as never
  i18n.global.locale.value = 'zh'
  const w = mount(BillingView, { global: { plugins: [i18n], stubs: { RouterLink: true, Pager: true, ConfirmDialog: DialogStub } } })
  await flushPromises()
  return w
}

enableAutoUnmount(afterEach)

describe('BillingView buy a redeem code', () => {
  beforeEach(() => {
    purchaseApi.overview.mockReset()
    purchaseApi.purchase.mockReset()
    purchaseApi.revoke.mockReset()
    history.mockReset().mockResolvedValue([])
  })

  it('is hidden when buying is off and the user never bought a code', async () => {
    purchaseApi.overview.mockResolvedValue(overview(false))
    const w = await mountView()
    expect(w.find('[data-testid=redeem-purchase]').exists()).toBe(false)
    expect(w.find('[data-testid=purchases-section]').exists()).toBe(false)
  })

  it('keeps past codes visible and revocable when buying is off', async () => {
    purchaseApi.overview.mockResolvedValue(overview(false, [row(1, 'unused'), row(2, 'used'), row(3, 'revoked'), row(4, 'unknown')]))
    const w = await mountView()
    expect(w.find('[data-testid=purchase-form]').exists()).toBe(false)
    expect(w.find('[data-testid=redeem-purchase]').text()).toContain('暂停')
    const list = w.find('[data-testid=purchases-section]')
    expect(list.text()).toContain('未使用')
    expect(list.text()).toContain('已使用')
    expect(list.text()).toContain('已撤回')
    expect(list.text()).toContain('状态异常')
    expect(w.find('[data-testid=purchase-revoke-1]').exists()).toBe(true)
    for (const id of [2, 3, 4]) expect(w.find(`[data-testid=purchase-revoke-${id}]`).exists()).toBe(false)
  })

  it('confirms, buys once with one request id per intent and shows the code', async () => {
    purchaseApi.overview.mockResolvedValue(overview(true))
    const w = await mountView()
    await w.find('[data-testid=purchase-amount]').setValue('12.5')
    await w.find('[data-testid=purchase-form]').trigger('submit')
    expect(w.find('[data-testid=purchase-confirm]').text()).toContain('$12.50')
    expect(w.find('[data-testid=purchase-confirm]').text()).toContain('$87.50')

    // First attempt: the response is lost (network). The retry must reuse the request id.
    purchaseApi.purchase.mockRejectedValueOnce({ status: 0, code: 'NETWORK', message: 'network' })
    await w.find('[data-testid=dialog-confirm]').trigger('click')
    await flushPromises()
    expect(w.find('[data-testid=purchase-unknown]').exists()).toBe(true)
    // While it is unknown the form offers no new purchase (it would replace the request id); the retry does.
    expect(w.find('[data-testid=purchase-blocker]').text()).toBe('上一笔购买还没确认，先点「重试确认」。')
    expect(w.find('[data-testid=purchase-submit]').attributes('disabled')).toBeDefined()
    await w.find('[data-testid=purchase-form]').trigger('submit')
    expect(w.find('[data-testid=dialog]').exists()).toBe(false)
    const done = { ...row(9, 'unused'), amount: 12.5, replayed: true }
    purchaseApi.purchase.mockResolvedValueOnce(done)
    await w.find('[data-testid=purchase-retry]').trigger('click')
    await flushPromises()

    expect(purchaseApi.purchase).toHaveBeenCalledTimes(2)
    const [first, second] = purchaseApi.purchase.mock.calls
    expect(first[0]).toBe('12.5')
    expect(first[1]).toMatch(/^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/)
    expect(second).toEqual(first)
    expect(w.find('[data-testid=purchase-done-code]').text()).toBe(done.code)

    // A new purchase after success is a new intent.
    purchaseApi.purchase.mockResolvedValueOnce({ ...row(10, 'unused'), amount: 12.5, replayed: false })
    await w.find('[data-testid=purchase-form]').trigger('submit')
    await w.find('[data-testid=dialog-confirm]').trigger('click')
    await flushPromises()
    expect(purchaseApi.purchase.mock.calls[2][1]).not.toBe(first[1])
  })

  it('after a lost response the same request can be retried even when the form would now block it', async () => {
    purchaseApi.overview.mockResolvedValueOnce(overview(true))
    const w = await mountView(10)
    await w.find('[data-testid=purchase-amount]').setValue('10')
    await w.find('[data-testid=purchase-form]').trigger('submit')
    // Charged on the server, but the answer is lost; the refresh then shows no balance left.
    purchaseApi.purchase.mockRejectedValueOnce({ status: 0, code: 'NETWORK', message: 'network' })
    purchaseApi.overview.mockResolvedValue(overview(true, [row(9, 'unused')], { remaining_count_24h: 0 }))
    await w.find('[data-testid=dialog-confirm]').trigger('click')
    await flushPromises()
    expect(w.find('[data-testid=purchase-unknown]').text()).toContain('不会重复扣款')
    expect(w.find('[data-testid=purchase-submit]').attributes('disabled')).toBeDefined()

    purchaseApi.purchase.mockResolvedValueOnce({ ...row(9, 'unused'), amount: 10, replayed: true })
    await w.find('[data-testid=purchase-retry]').trigger('click')
    await flushPromises()
    const [first, second] = purchaseApi.purchase.mock.calls
    expect(second).toEqual(first)
    expect(w.find('[data-testid=purchase-done-code]').text()).toBe(row(9, 'unused').code)
    expect(w.find('[data-testid=purchase-retry]').exists()).toBe(false)
  })

  for (const listed of [true, false]) {
    it(`the retry survives buying being switched off meanwhile (${listed ? 'charged' : 'not charged'})`, async () => {
      purchaseApi.overview.mockResolvedValueOnce(overview(true))
      const w = await mountView()
      await w.find('[data-testid=purchase-amount]').setValue('25')
      await w.find('[data-testid=purchase-form]').trigger('submit')
      purchaseApi.purchase.mockRejectedValueOnce({ status: 502, message: 'bad gateway' })
      purchaseApi.overview.mockResolvedValue(overview(false, listed ? [row(9, 'unused')] : []))
      await w.find('[data-testid=dialog-confirm]').trigger('click')
      await flushPromises()
      expect(w.find('[data-testid=purchase-form]').exists()).toBe(false)
      expect(w.find('[data-testid=purchase-retry]').exists()).toBe(true)

      purchaseApi.purchase.mockRejectedValueOnce({ status: 403, reason: 'REDEEM_PURCHASE_DISABLED', message: 'off' })
      await w.find('[data-testid=purchase-retry]').trigger('click')
      await flushPromises()
      const [first, second] = purchaseApi.purchase.mock.calls
      expect(second).toEqual(first)
      expect(first[0]).toBe('25')
      // A definite answer ends the unknown state.
      expect(w.find('[data-testid=purchase-retry]').exists()).toBe(false)
    })
  }

  const replayCases: Array<[RedeemPurchase['status'], string]> = [
    ['revoked', '这次购买已撤回，面额已退回余额。'],
    ['used', '这张码已被兑换。'],
    ['unknown', '这笔购买需要人工核对。请联系站点管理员。']
  ]
  for (const [status, text] of replayCases) {
    it(`a replayed ${status} purchase is reported as such, without handing out the code`, async () => {
      purchaseApi.overview.mockResolvedValue(overview(true))
      const w = await mountView()
      await w.find('[data-testid=purchase-amount]').setValue('10')
      await w.find('[data-testid=purchase-form]').trigger('submit')
      // Lost response, then the code was revoked / redeemed meanwhile; the same-request retry replays it.
      purchaseApi.purchase.mockRejectedValueOnce({ status: 0, code: 'NETWORK', message: 'network' })
      await w.find('[data-testid=dialog-confirm]').trigger('click')
      await flushPromises()
      const replayed = { ...row(9, status), amount: 10, replayed: true }
      purchaseApi.purchase.mockResolvedValueOnce(replayed)
      await w.find('[data-testid=purchase-retry]').trigger('click')
      await flushPromises()

      const done = w.find('[data-testid=purchase-done]')
      expect(done.attributes('data-status')).toBe(status)
      expect(done.find('[data-testid=purchase-done-state]').text()).toBe(text)
      expect(done.find('[data-testid=purchase-done-code]').exists()).toBe(false)
      expect(done.text()).not.toContain('兑换码已生成')
      expect(done.text()).not.toContain(replayed.code)
      expect(done.text()).not.toContain('复制')
    })
  }

  it('an unused result shows the code, copy and the bearer warning', async () => {
    purchaseApi.overview.mockResolvedValue(overview(true))
    purchaseApi.purchase.mockResolvedValueOnce({ ...row(9, 'unused'), amount: 10, replayed: false })
    const w = await mountView()
    await w.find('[data-testid=purchase-form]').trigger('submit')
    await w.find('[data-testid=dialog-confirm]').trigger('click')
    await flushPromises()
    const done = w.find('[data-testid=purchase-done]')
    expect(done.text()).toContain('兑换码已生成')
    expect(done.find('[data-testid=purchase-done-code]').text()).toBe(row(9, 'unused').code)
    expect(done.text()).toContain('复制')
    expect(done.text()).toContain('等同现金')
    expect(done.find('[data-testid=purchase-done-state]').exists()).toBe(false)
  })

  it('after an unknown outcome, a retry that is limited / in progress / unanswered keeps the same-request retry; only a refusal after the replay check clears it', async () => {
    purchaseApi.overview.mockResolvedValue(overview(true))
    const w = await mountView(10)
    await w.find('[data-testid=purchase-amount]').setValue('10')
    await w.find('[data-testid=purchase-form]').trigger('submit')
    purchaseApi.purchase.mockRejectedValueOnce({ status: 504, message: 'timeout' })
    await w.find('[data-testid=dialog-confirm]').trigger('click')
    await flushPromises()
    expect(w.find('[data-testid=purchase-retry]').exists()).toBe(true)
    for (const e of [
      { status: 429, message: 'rate limited' },
      { status: 429, reason: 'REDEEM_PURCHASE_WINDOW_COUNT_LIMIT', message: 'limit' },
      { status: 409, message: 'in progress' },
      { status: 0, code: 'NETWORK', message: 'network' },
      { status: 500, reason: 'REDEEM_PURCHASE_DISABLED', message: 'x' },
      { status: 400, reason: 'REDEEM_PURCHASE_INVALID_REQUEST_ID', message: 'x' }
    ]) {
      purchaseApi.purchase.mockRejectedValueOnce(e)
      await w.find('[data-testid=purchase-retry]').trigger('click')
      await flushPromises()
      expect(w.find('[data-testid=purchase-retry]').exists(), JSON.stringify(e)).toBe(true)
    }
    const ids = new Set(purchaseApi.purchase.mock.calls.map((c) => JSON.stringify(c)))
    expect(ids.size).toBe(1) // every attempt is the same request
    // The server looked the request up and refused after it (balance): nothing was written, the retry goes.
    purchaseApi.purchase.mockRejectedValueOnce({ status: 400, reason: 'INSUFFICIENT_BALANCE', message: 'insufficient balance' })
    await w.find('[data-testid=purchase-retry]').trigger('click')
    await flushPromises()
    expect(w.find('[data-testid=purchase-retry]').exists()).toBe(false)
    expect(w.find('[data-testid=purchase-error]').text()).toBe(i18n.global.t('purchase.err_balance'))
  })

  it('a definite refusal offers no blind retry', async () => {
    purchaseApi.overview.mockResolvedValue(overview(true))
    purchaseApi.purchase.mockRejectedValueOnce({ status: 429, reason: 'REDEEM_PURCHASE_WINDOW_COUNT_LIMIT', message: 'limit' })
    const w = await mountView()
    await w.find('[data-testid=purchase-form]').trigger('submit')
    await w.find('[data-testid=dialog-confirm]').trigger('click')
    await flushPromises()
    expect(w.find('[data-testid=purchase-error]').text()).toContain('次数上限')
    expect(w.find('[data-testid=purchase-retry]').exists()).toBe(false)
  })

  it('a changed amount is a new intent', async () => {
    purchaseApi.overview.mockResolvedValue(overview(true))
    purchaseApi.purchase.mockRejectedValue({ status: 400, reason: 'INSUFFICIENT_BALANCE', message: 'insufficient balance' })
    const w = await mountView()
    await w.find('[data-testid=purchase-amount]').setValue('10')
    await w.find('[data-testid=purchase-form]').trigger('submit')
    await w.find('[data-testid=dialog-confirm]').trigger('click')
    await flushPromises()
    expect(w.find('[data-testid=purchase-error]').text()).toBe('余额不足。')
    await w.find('[data-testid=purchase-amount]').setValue('11')
    await w.find('[data-testid=purchase-form]').trigger('submit')
    await w.find('[data-testid=dialog-confirm]').trigger('click')
    await flushPromises()
    const [a, b] = purchaseApi.purchase.mock.calls
    expect(b[0]).toBe('11')
    expect(b[1]).not.toBe(a[1])
  })

  it('rejects more than two decimals and explains client-side blockers', async () => {
    purchaseApi.overview.mockResolvedValue(overview(true, [], { remaining_amount_24h: 15, remaining_count_24h: 3 }))
    const w = await mountView(12)
    const submit = () => w.find('[data-testid=purchase-submit]')
    await w.find('[data-testid=purchase-amount]').setValue('1.005')
    expect(submit().attributes('disabled')).toBeDefined()
    await w.find('[data-testid=purchase-amount]').setValue('10.500')
    expect(submit().attributes('disabled')).toBeDefined()
    await w.find('[data-testid=purchase-amount]').setValue('10.')
    expect(submit().attributes('disabled')).toBeDefined()
    await w.find('[data-testid=purchase-amount]').setValue('20')
    expect(w.find('[data-testid=purchase-blocker]').text()).toContain('24 小时')
    await w.find('[data-testid=purchase-amount]').setValue('13')
    expect(w.find('[data-testid=purchase-blocker]').text()).toBe('余额不足。')
    await w.find('[data-testid=purchase-amount]').setValue('12')
    expect(w.find('[data-testid=purchase-blocker]').exists()).toBe(false)
    expect(submit().attributes('disabled')).toBeUndefined()
    expect(w.find('[data-testid=purchase-remaining]').text()).toContain('$15.00')
  })

  it('revokes an unused code after confirmation', async () => {
    purchaseApi.overview.mockResolvedValue(overview(true, [row(1, 'unused')]))
    purchaseApi.revoke.mockResolvedValue({ ...row(1, 'revoked') })
    const w = await mountView()
    await w.find('[data-testid=purchase-revoke-1]').trigger('click')
    expect(w.find('[data-testid=dialog-danger]').text()).toContain('$10.00')
    await w.find('[data-testid=dialog-danger] [data-testid=dialog-confirm]').trigger('click')
    await flushPromises()
    expect(purchaseApi.revoke).toHaveBeenCalledWith(1)
    expect(purchaseApi.overview).toHaveBeenCalledTimes(2)
  })

  it('shows debit and refund records as history lines, not codes', async () => {
    purchaseApi.overview.mockResolvedValue(overview(false))
    history.mockResolvedValue([
      { id: 1, code: 'aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa', type: 'purchase_debit', value: -12.5, status: 'used', used_at: '2026-11-16T08:00:00Z', created_at: '2026-11-16T08:00:00Z' },
      { id: 2, code: 'bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb', type: 'purchase_refund', value: 12.5, status: 'used', used_at: '2026-11-16T09:00:00Z', created_at: '2026-11-16T09:00:00Z' }
    ])
    const w = await mountView()
    const text = w.text()
    expect(text).toContain('购买兑换码')
    expect(text).toContain('−$12.50')
    expect(text).toContain('撤回退款')
    expect(text).toContain('+$12.50')
    expect(text).not.toContain('aaaaaaaa')
    expect(text).not.toContain('bbbbbbbb')
  })

  it('a failed load shows a retry instead of hiding the section', async () => {
    purchaseApi.overview.mockRejectedValueOnce({ status: 0, message: 'network' })
    const w = await mountView()
    const section = w.find('[data-testid=redeem-purchase]')
    expect(section.exists()).toBe(true)
    purchaseApi.overview.mockResolvedValueOnce(overview(true))
    await section.find('button').trigger('click')
    await flushPromises()
    expect(w.find('[data-testid=purchase-form]').exists()).toBe(true)
  })

  it('redeem history: an invitation, moved earnings and admin adjustments say what they are; unknown types keep the code', async () => {
    purchaseApi.overview.mockResolvedValue(overview(false))
    const at = '2026-11-28T06:23:29Z'
    const row = (id: number, type: string, value: number, code = `${'c'.repeat(31)}${id}`) => ({ id, code, type, value, status: 'used', used_at: at, created_at: at })
    history.mockResolvedValue([
      row(1, 'invitation', 0, '569ca36bec65c67575b7badf60c00001'),
      row(2, 'market_earning', 2.5),
      row(3, 'admin_balance', -3),
      row(4, 'admin_balance', 5),
      row(5, 'admin_concurrency', 2),
      row(6, 'admin_concurrency', -1),
      row(7, 'something_new', 7, 'zzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzz'),
      row(8, 'invite_reward', 1)
    ])
    const w = await mountView()
    const rows = w.findAll('table.ledger tbody tr').filter((r) => r.findAll('td').length === 3)
    const cells = rows.map((r) => r.findAll('td').slice(1).map((c, i) => (i === 0 ? c.find('span').text() : c.text())))
    expect(cells).toEqual([
      ['注册邀请码', '—'],
      ['收益转入', '+$2.50'],
      ['管理员调整余额', '−$3.00'],
      ['管理员调整余额', '+$5.00'],
      ['管理员调整并发', '+2 并发'],
      ['管理员调整并发', '−1 并发'],
      ['zzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzz', '7'],
      ['邀请奖励', '+$1.00']
    ])
    // The invitation's code is not shown as if it were a redeemable code.
    expect(w.text()).not.toContain('569ca36bec65c67575b7badf60c00001')
  })

  it('redeem history: admin subscription records keep their sign, remaining days and reset windows', async () => {
    purchaseApi.overview.mockResolvedValue(overview(false))
    const at = '2026-11-28T06:23:29Z'
    const row = (id: number, type: string, value: number) => ({ id, code: `${'s'.repeat(31)}${id}`, type, value, status: 'used', used_at: at, created_at: at })
    history.mockResolvedValue([row(1, 'admin_sub_adjust', 30), row(2, 'admin_sub_adjust', -2.5), row(3, 'admin_sub_revoke', -0.5), row(4, 'admin_sub_reset', 5), row(5, 'admin_sub_reset', 0)])
    const w = await mountView()
    const rows = w.findAll('table.ledger tbody tr').filter((r) => r.findAll('td').length === 3)
    expect(rows.map((r) => r.findAll('td').slice(1).map((c, i) => (i === 0 ? c.find('span').text() : c.text())))).toEqual([
      ['管理员调整订阅', '+30 天'],
      ['管理员调整订阅', '−2.5 天'],
      ['管理员撤销订阅', '剩余 0.5 天'],
      ['管理员重置订阅额度', '重置 5 小时、周'],
      ['管理员重置订阅额度', '—']
    ])
  })
})


describe('BillingView community link', () => {
  beforeEach(() => {
    purchaseApi.overview.mockReset().mockResolvedValue(overview(false))
    history.mockReset().mockResolvedValue([])
  })

  it('says members in the Telegram group can top up, only when the link is set', async () => {
    const w = await mountView()
    const app = useAppStore()
    for (const v of [undefined, '', 'http://t.me/x', 'https://u@t.me/x']) {
      app.settings = (v === undefined ? {} : { community_url: v }) as PublicSettings
      await flushPromises()
      expect(w.find('[data-testid=community-topup]').exists(), String(v)).toBe(false)
      expect(w.find('a[href*="t.me"]').exists()).toBe(false)
    }
    app.settings = { community_url: 'https://t.me/ccyou' } as PublicSettings
    await flushPromises()
    const line = w.get('[data-testid=community-topup]')
    expect(line.text()).toBe('不方便充值？Telegram 群里有人可以代充。')
    // Quiet text link under the top-up form, without a boxed card.
    expect(line.element.parentElement?.classList.contains('bg-blue-wash')).toBe(false)
    expect(line.element.parentElement?.classList.contains('text-ink-3')).toBe(true)
    expect(line.get('a').attributes()).toMatchObject({ href: 'https://t.me/ccyou', target: '_blank', rel: 'noopener noreferrer' })
    i18n.global.locale.value = 'en'
    await flushPromises()
    expect(w.get('[data-testid=community-topup]').text()).toBe("Can't top up yourself? Members in our Telegram group can top up for you.")
  })
})
