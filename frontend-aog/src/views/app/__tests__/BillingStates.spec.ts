/**
 * /billing: loading, failed and empty are three different renderings; only the latest read of a list writes it;
 * the "just bought" block follows the purchase list; no table can widen the page.
 */
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { defineComponent, h } from 'vue'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { i18n } from '@/i18n'
import type { CryptoPayConfig, RedeemPurchase, RedeemPurchaseOverview, SubscriptionSummary } from '@/api'
import { useAuthStore } from '@/stores/auth'

const crypto = vi.hoisted(() => ({ config: vi.fn(), deposits: vi.fn(), createOrder: vi.fn(), myOrders: vi.fn() }))
const redeem = vi.hoisted(() => ({ redeem: vi.fn(), history: vi.fn() }))
const purchaseApi = vi.hoisted(() => ({ overview: vi.fn(), purchase: vi.fn(), revoke: vi.fn() }))
const subsApi = vi.hoisted(() => ({ summary: vi.fn() }))
const pay = vi.hoisted(() => ({
  getConfig: vi.fn(),
  listPlans: vi.fn(),
  listMyOrders: vi.fn(),
  createOrder: vi.fn(),
  getOrder: vi.fn(),
  cancelOrder: vi.fn()
}))
vi.mock('@/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api')>()
  return {
    ...actual,
    authApi: { ...actual.authApi, me: vi.fn().mockRejectedValue({ status: 0 }) },
    cryptoPayApi: { ...actual.cryptoPayApi, ...crypto },
    redeemApi: redeem,
    redeemPurchaseApi: purchaseApi,
    subscriptionsApi: subsApi,
    paymentAPI: pay
  }
})
const routeState = vi.hoisted(() => ({ query: {} as Record<string, string> }))
vi.mock('vue-router', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-router')>()
  return { ...actual, useRoute: () => routeState, useRouter: () => ({ push: vi.fn(), replace: vi.fn() }) }
})

import BillingView from '../BillingView.vue'

const DialogStub = defineComponent({
  props: { open: Boolean, title: String, body: String, confirmLabel: String, danger: Boolean, busy: Boolean },
  emits: ['confirm', 'cancel'],
  setup(props, { emit, slots }) {
    return () =>
      props.open
        ? h('div', { 'data-testid': props.danger ? 'dialog-danger' : 'dialog' }, [
            slots.default?.(),
            h('button', { 'data-testid': 'dialog-confirm', disabled: props.busy, onClick: () => emit('confirm') }, props.confirmLabel)
          ])
        : null
  }
})

const enabledCrypto: CryptoPayConfig = {
  enabled: true,
  min_amount: '1',
  max_amount: '10000',
  order_ttl_minutes: 180,
  networks: [
    {
      network: 'arbitrum-one',
      label: 'Arbitrum',
      assets: [{ symbol: 'USDT', contract: '0xb' }],
      finality_hint_minutes: 20,
      explorer_tx_url: 'https://arbiscan.io/tx/{tx}',
      explorer_address_url: 'https://arbiscan.io/address/{addr}'
    }
  ]
}
const disabledCrypto: CryptoPayConfig = { enabled: false, min_amount: '1', max_amount: '10000', order_ttl_minutes: 180, networks: [] }
const payOff = { config: { enabled: false, min_amount: 1, max_amount: 1000, order_timeout_minutes: 30, max_pending_orders: 3, recharge_fee_rate: 0 }, payment_methods: [] }
const payOn = { ...payOff, config: { ...payOff.config, enabled: true } }

const histRow = (id: number) => ({ id, code: `h${id}`.padEnd(32, 'x'), type: 'balance', value: id, status: 'used', used_at: '2026-11-16T08:00:00Z', created_at: '2026-11-16T08:00:00Z' })
const purchaseRow = (id: number, status: RedeemPurchase['status']): RedeemPurchase => ({
  id,
  code: `p${id}`.padEnd(32, '0'),
  amount: 10,
  status,
  used_at: status === 'used' ? '2026-11-16T09:00:00Z' : null,
  created_at: '2026-11-16T08:00:00Z',
  revoked_at: status === 'revoked' ? '2026-11-16T10:00:00Z' : null
})
function overview(items: RedeemPurchase[] = []): RedeemPurchaseOverview {
  return {
    config: { enabled: true, min_amount: 1, max_amount: 500, remaining_amount_24h: 1000, remaining_count_24h: 20 },
    items,
    pagination: { total: items.length, page: 1, page_size: 10, pages: 1 }
  }
}
const sub = (name: string): SubscriptionSummary => ({
  active_count: 1,
  total_used_usd: 1,
  subscriptions: [{ id: 1, group_id: 1, group_name: name, status: 'active', daily_used_usd: 1, daily_limit_usd: 20 }]
})
const orderRow = (id: number) => ({
  id,
  out_trade_no: `T${id}`,
  amount: 10,
  pay_amount: 10,
  currency: 'CNY',
  balance_credit_rate: 1,
  order_type: 'balance' as const,
  status: 'COMPLETED' as const,
  expires_at: '2026-11-16T09:00:00Z',
  created_at: '2026-11-16T08:00:00Z'
})

function deferred<T>() {
  let resolve!: (v: T) => void
  let reject!: (e: unknown) => void
  const promise = new Promise<T>((res, rej) => {
    resolve = res
    reject = rej
  })
  return { promise, resolve, reject }
}

async function mountView() {
  setActivePinia(createPinia())
  useAuthStore().user = { id: 7, email: 'a@example.com', balance: 100 } as never
  i18n.global.locale.value = 'zh'
  const w = mount(BillingView, { global: { plugins: [i18n], stubs: { RouterLink: true, Pager: true, ConfirmDialog: DialogStub } } })
  await flushPromises()
  return w
}

async function redeemCode(w: Awaited<ReturnType<typeof mountView>>, value: string) {
  await w.find('#redeem-code').setValue(value)
  await w.find('form').trigger('submit')
  await flushPromises()
}

enableAutoUnmount(afterEach)

beforeEach(() => {
  routeState.query = {}
  crypto.config.mockReset().mockResolvedValue(disabledCrypto)
  crypto.deposits.mockReset().mockResolvedValue({ items: [], total: 0, page: 1, page_size: 10 })
  redeem.redeem.mockReset()
  redeem.history.mockReset().mockResolvedValue([])
  purchaseApi.overview.mockReset().mockResolvedValue(overview())
  purchaseApi.purchase.mockReset()
  purchaseApi.revoke.mockReset()
  subsApi.summary.mockReset().mockResolvedValue({ active_count: 0, total_used_usd: 0, subscriptions: [] })
  pay.getConfig.mockReset().mockResolvedValue(payOff)
  pay.listPlans.mockReset().mockResolvedValue([])
  pay.listMyOrders.mockReset().mockResolvedValue({ items: [], total: 0, page: 1, page_size: 10, pages: 1 })
})

describe('BillingView stablecoin config: loading / failed / off', () => {
  it('while the config is pending: a skeleton, and no "no online payment" claim', async () => {
    crypto.config.mockReturnValue(new Promise(() => undefined))
    const w = await mountView()
    expect(w.find('[data-testid=crypto-loading]').exists()).toBe(true)
    expect(w.text()).not.toContain('本站暂未开通在线支付')
  })

  it('a failed read says so with a retry, never "not offered"; the retry brings the form', async () => {
    crypto.config.mockRejectedValueOnce({ status: 0, code: 'NETWORK', message: 'network' })
    const w = await mountView()
    const err = w.find('[data-testid=crypto-config-error]')
    expect(err.exists()).toBe(true)
    expect(err.text()).toContain('没能读取 USDT 充值设置')
    expect(w.text()).not.toContain('本站暂未开通在线支付')
    expect(w.find('[data-testid=crypto-submit]').exists()).toBe(false)
    crypto.config.mockResolvedValueOnce(enabledCrypto)
    await err.find('button').trigger('click')
    await flushPromises()
    expect(w.find('[data-testid=crypto-config-error]').exists()).toBe(false)
    expect(w.find('[data-testid=crypto-submit]').exists()).toBe(true)
  })

  it('an answer of "off" hides the section and lets the payment block say it is not offered', async () => {
    const w = await mountView()
    expect(w.find('[data-testid=crypto-topup]').exists()).toBe(false)
    expect(w.text()).toContain('本站暂未开通在线支付')
  })
})

describe('BillingView redeem history: loading / failed / empty', () => {
  it('pending: a skeleton, not "no records"', async () => {
    redeem.history.mockReturnValue(new Promise(() => undefined))
    const w = await mountView()
    expect(w.find('[data-testid=redeem-history-loading]').exists()).toBe(true)
    expect(w.text()).not.toContain('还没有兑换记录')
  })

  it('failed: a failed line with retry, not "no records"; the retry reads again', async () => {
    redeem.history.mockRejectedValueOnce({ status: 500, message: 'x' })
    const w = await mountView()
    const err = w.find('[data-testid=redeem-history-error]')
    expect(err.exists()).toBe(true)
    expect(w.text()).not.toContain('还没有兑换记录')
    await err.find('button').trigger('click')
    await flushPromises()
    expect(w.find('[data-testid=redeem-history-empty]').exists()).toBe(true)
  })

  it('an older history read that answers after the post-redeem refresh is ignored', async () => {
    const first = deferred<unknown[]>()
    redeem.history.mockReturnValueOnce(first.promise)
    redeem.redeem.mockResolvedValue({ type: 'balance', value: 5 })
    const w = await mountView()
    redeem.history.mockResolvedValueOnce([histRow(1)])
    await redeemCode(w, 'CODE-1')
    expect(w.find('[data-testid=redeem-history]').exists()).toBe(true)
    first.resolve([])
    await flushPromises()
    expect(w.find('[data-testid=redeem-history]').exists()).toBe(true)
    expect(w.text()).not.toContain('还没有兑换记录')
  })

  it('an older failure that answers last does not replace the newer list', async () => {
    const first = deferred<unknown[]>()
    redeem.history.mockReturnValueOnce(first.promise)
    redeem.redeem.mockResolvedValue({ type: 'balance', value: 5 })
    const w = await mountView()
    redeem.history.mockResolvedValueOnce([histRow(1)])
    await redeemCode(w, 'CODE-1')
    first.reject({ status: 0, code: 'NETWORK', message: 'network' })
    await flushPromises()
    expect(w.find('[data-testid=redeem-history-error]').exists()).toBe(false)
    expect(w.find('[data-testid=redeem-history]').exists()).toBe(true)
  })
})

describe('BillingView subscriptions', () => {
  it('a failed summary says so with a retry instead of hiding the section', async () => {
    subsApi.summary.mockRejectedValueOnce({ status: 500, message: 'x' })
    const w = await mountView()
    expect(w.find('[data-testid=subs-error]').exists()).toBe(true)
    subsApi.summary.mockResolvedValueOnce(sub('Pro'))
    await w.find('[data-testid=subs-error] button').trigger('click')
    await flushPromises()
    expect(w.find('[data-testid=subs-section]').text()).toContain('Pro')
  })

  it('an older summary that answers after the post-redeem refresh is ignored', async () => {
    const first = deferred<SubscriptionSummary>()
    subsApi.summary.mockReturnValueOnce(first.promise)
    redeem.redeem.mockResolvedValue({ type: 'subscription', value: 30 })
    const w = await mountView()
    subsApi.summary.mockResolvedValueOnce(sub('Pro'))
    await redeemCode(w, 'CODE-2')
    first.resolve({ active_count: 0, total_used_usd: 0, subscriptions: [] })
    await flushPromises()
    expect(w.find('[data-testid=subs-section]').text()).toContain('Pro')
  })

  it('an absent used amount is $0.00 (the server leaves out exactly the zeros)', async () => {
    subsApi.summary.mockResolvedValue({
      active_count: 1,
      total_used_usd: 0,
      subscriptions: [{ id: 1, group_id: 1, group_name: 'Pro', status: 'active', five_hour_limit_usd: 5 }]
    })
    const w = await mountView()
    expect(w.find('[data-testid=subs-section]').text()).toContain('$0.00 / $5.00')
  })
})

describe('BillingView orders', () => {
  it('no "no orders" before the list was read; out-of-order pages keep the latest', async () => {
    pay.getConfig.mockResolvedValue(payOn)
    const firstPage = deferred<unknown>()
    pay.listMyOrders.mockReturnValueOnce(firstPage.promise)
    const w = await mountView()
    expect(w.text()).not.toContain('还没有订单')
    firstPage.resolve({ items: [orderRow(1)], total: 30, page: 1, page_size: 10, pages: 3 })
    await flushPromises()
    const p2 = deferred<unknown>()
    const p3 = deferred<unknown>()
    pay.listMyOrders.mockReturnValueOnce(p2.promise).mockReturnValueOnce(p3.promise)
    const pager = w.find('[data-testid=orders-section]').findComponent({ name: 'Pager' })
    pager.vm.$emit('go', 2)
    pager.vm.$emit('go', 3)
    p3.resolve({ items: [orderRow(3)], total: 30, page: 3, page_size: 10, pages: 3 })
    await flushPromises()
    p2.resolve({ items: [orderRow(2)], total: 30, page: 2, page_size: 10, pages: 3 })
    await flushPromises()
    const section = w.find('[data-testid=orders-section]')
    expect(section.text()).toContain('T3')
    expect(section.text()).not.toContain('T2')
  })
})

describe('BillingView "just bought" block follows the purchase list', () => {
  async function buy(w: Awaited<ReturnType<typeof mountView>>) {
    await w.find('[data-testid=purchase-form]').trigger('submit')
    await w.find('[data-testid=dialog] [data-testid=dialog-confirm]').trigger('click')
    await flushPromises()
  }

  it('after redeeming the bought code here, the block says it is used and no longer offers it', async () => {
    purchaseApi.purchase.mockResolvedValue(purchaseRow(9, 'unused'))
    const w = await mountView()
    purchaseApi.overview.mockResolvedValue(overview([purchaseRow(9, 'unused')]))
    await buy(w)
    expect(w.find('[data-testid=purchase-done-code]').exists()).toBe(true)
    redeem.redeem.mockResolvedValue({ type: 'balance', value: 10 })
    purchaseApi.overview.mockResolvedValue(overview([purchaseRow(9, 'used')]))
    await redeemCode(w, purchaseRow(9, 'unused').code)
    const done = w.find('[data-testid=purchase-done]')
    expect(done.attributes('data-status')).toBe('used')
    expect(w.find('[data-testid=purchase-done-code]').exists()).toBe(false)
  })

  it('a redeem with no answer reads the purchase list again too', async () => {
    purchaseApi.purchase.mockResolvedValue(purchaseRow(9, 'unused'))
    const w = await mountView()
    purchaseApi.overview.mockResolvedValue(overview([purchaseRow(9, 'unused')]))
    await buy(w)
    redeem.redeem.mockRejectedValue({ status: 0, code: 'NETWORK', message: 'network' })
    purchaseApi.overview.mockResolvedValue(overview([purchaseRow(9, 'used')]))
    await redeemCode(w, purchaseRow(9, 'unused').code)
    expect(w.find('[data-testid=purchase-done]').attributes('data-status')).toBe('used')
  })

  it('a revoke with no answer: the list shows it revoked, so the block does too', async () => {
    purchaseApi.purchase.mockResolvedValue(purchaseRow(9, 'unused'))
    const w = await mountView()
    purchaseApi.overview.mockResolvedValue(overview([purchaseRow(9, 'unused')]))
    await buy(w)
    purchaseApi.revoke.mockRejectedValue({ status: 502, message: 'bad gateway' })
    purchaseApi.overview.mockResolvedValue(overview([purchaseRow(9, 'revoked')]))
    await w.find('[data-testid=purchase-revoke-9]').trigger('click')
    await w.find('[data-testid=dialog-danger] [data-testid=dialog-confirm]').trigger('click')
    await flushPromises()
    expect(w.find('[data-testid=purchase-done]').attributes('data-status')).toBe('revoked')
    expect(w.find('[data-testid=purchase-done-code]').exists()).toBe(false)
  })
})

describe('BillingView "just bought" block: paging, refusals and final states', () => {
  async function buy(w: Awaited<ReturnType<typeof mountView>>) {
    await w.find('[data-testid=purchase-form]').trigger('submit')
    await w.find('[data-testid=dialog] [data-testid=dialog-confirm]').trigger('click')
    await flushPromises()
  }
  const paged = (items: RedeemPurchase[], page: number): RedeemPurchaseOverview => ({ ...overview(items), pagination: { total: 20, page, page_size: 10, pages: 2 } })

  it('redeeming the bought code while the list shows page 2 still marks the block used', async () => {
    purchaseApi.purchase.mockResolvedValue(purchaseRow(9, 'unused'))
    const w = await mountView()
    purchaseApi.overview.mockResolvedValue(paged([purchaseRow(9, 'unused')], 1))
    await buy(w)
    purchaseApi.overview.mockResolvedValue(paged([purchaseRow(1, 'used')], 2))
    w.find('[data-testid=purchases-section]').findComponent({ name: 'Pager' }).vm.$emit('go', 2)
    await flushPromises()
    redeem.redeem.mockResolvedValue({ type: 'balance', value: 10 })
    await redeemCode(w, purchaseRow(9, 'unused').code)
    expect(w.find('[data-testid=purchase-done]').attributes('data-status')).toBe('used')
    expect(w.find('[data-testid=purchase-done-code]').exists()).toBe(false)
  })

  it('a refused redeem (code used elsewhere) reads the purchase list again and the block follows it', async () => {
    purchaseApi.purchase.mockResolvedValue(purchaseRow(9, 'unused'))
    const w = await mountView()
    purchaseApi.overview.mockResolvedValue(overview([purchaseRow(9, 'unused')]))
    await buy(w)
    const reads = purchaseApi.overview.mock.calls.length
    redeem.redeem.mockRejectedValue({ status: 400, reason: 'REDEEM_CODE_USED', message: 'used' })
    purchaseApi.overview.mockResolvedValue(overview([purchaseRow(9, 'used')]))
    await redeemCode(w, purchaseRow(9, 'unused').code)
    expect(purchaseApi.overview.mock.calls.length).toBeGreaterThan(reads)
    expect(w.find('[data-testid=purchase-done]').attributes('data-status')).toBe('used')
  })

  it('a used / revoked block is final: a list read that still says unused does not offer the code again', async () => {
    purchaseApi.purchase.mockResolvedValue(purchaseRow(9, 'revoked'))
    const w = await mountView()
    purchaseApi.overview.mockResolvedValue(overview([purchaseRow(9, 'unused')]))
    await buy(w)
    expect(w.find('[data-testid=purchase-done]').attributes('data-status')).toBe('revoked')
    expect(w.find('[data-testid=purchase-done-code]').exists()).toBe(false)
  })

  it('the bought code is looked up on page 1 when the list is on another page', async () => {
    purchaseApi.purchase.mockResolvedValue(purchaseRow(9, 'unused'))
    const w = await mountView()
    purchaseApi.overview.mockResolvedValue(paged([purchaseRow(9, 'unused')], 1))
    await buy(w)
    purchaseApi.overview.mockImplementation(async (p: number) => (p === 1 ? paged([purchaseRow(9, 'revoked')], 1) : paged([purchaseRow(1, 'used')], 2)))
    w.find('[data-testid=purchases-section]').findComponent({ name: 'Pager' }).vm.$emit('go', 2)
    await flushPromises()
    expect(w.find('[data-testid=purchase-done]').attributes('data-status')).toBe('revoked')
  })

  it('the field is cleared after a redeem only if it still holds that code', async () => {
    let answer!: (v: unknown) => void
    redeem.redeem.mockReturnValueOnce(new Promise((r) => (answer = r)))
    const w = await mountView()
    await w.find('#redeem-code').setValue('CODE-A')
    await w.find('form').trigger('submit')
    await w.find('#redeem-code').setValue('CODE-B')
    answer({ type: 'balance', value: 1 })
    await flushPromises()
    expect((w.find('#redeem-code').element as HTMLInputElement).value).toBe('CODE-B')
  })
})

describe('BillingView "just bought" block: unconfirmed writes and the page-1 lookup', () => {
  async function buy(w: Awaited<ReturnType<typeof mountView>>) {
    await w.find('[data-testid=purchase-form]').trigger('submit')
    await w.find('[data-testid=dialog] [data-testid=dialog-confirm]').trigger('click')
    await flushPromises()
  }
  const paged = (items: RedeemPurchase[], page: number): RedeemPurchaseOverview => ({ ...overview(items), pagination: { total: 20, page, page_size: 10, pages: 2 } })
  const pager = (w: Awaited<ReturnType<typeof mountView>>) => w.find('[data-testid=purchases-section]').findComponent({ name: 'Pager' })

  it('an older page-1 lookup (unused) answering after a newer one (unknown) is ignored', async () => {
    purchaseApi.purchase.mockResolvedValue(purchaseRow(9, 'unused'))
    const w = await mountView()
    purchaseApi.overview.mockResolvedValue(paged([purchaseRow(9, 'unused')], 1))
    await buy(w)
    const oldLookup = deferred<RedeemPurchaseOverview>()
    purchaseApi.overview.mockResolvedValueOnce(paged([purchaseRow(1, 'used')], 2)).mockReturnValueOnce(oldLookup.promise)
    pager(w).vm.$emit('go', 2)
    await flushPromises()
    purchaseApi.overview.mockResolvedValueOnce(paged([purchaseRow(1, 'used')], 2)).mockResolvedValueOnce(paged([purchaseRow(9, 'unknown')], 1))
    pager(w).vm.$emit('go', 2)
    await flushPromises()
    expect(w.find('[data-testid=purchase-done]').attributes('data-status')).toBe('unknown')
    oldLookup.resolve(paged([purchaseRow(9, 'unused')], 1))
    await flushPromises()
    expect(w.find('[data-testid=purchase-done]').attributes('data-status')).toBe('unknown')
    expect(w.find('[data-testid=purchase-done-code]').exists()).toBe(false)
  })

  it('a redeem of the bought code with no answer pauses the block (no copy, no revoke) until a later read finds it', async () => {
    purchaseApi.purchase.mockResolvedValue(purchaseRow(9, 'unused'))
    const w = await mountView()
    purchaseApi.overview.mockResolvedValue(overview([purchaseRow(9, 'unused')]))
    await buy(w)
    redeem.redeem.mockRejectedValue({ status: 504, message: 'gateway timeout' })
    const after = deferred<RedeemPurchaseOverview>()
    purchaseApi.overview.mockReturnValueOnce(after.promise)
    await w.find('#redeem-code').setValue(purchaseRow(9, 'unused').code)
    await w.find('form').trigger('submit')
    await flushPromises()
    expect(w.find('[data-testid=purchase-done-paused]').text()).toContain('结果未确认')
    expect(w.find('[data-testid=purchase-done-code]').exists()).toBe(false)
    expect(w.find('[data-testid=purchase-revoke-9]').exists()).toBe(false)
    after.resolve(overview([purchaseRow(9, 'unused')]))
    await flushPromises()
    expect(w.find('[data-testid=purchase-done-paused]').exists()).toBe(false)
    expect(w.find('[data-testid=purchase-done-code]').exists()).toBe(true)
  })

  it('if the read after an unconfirmed revoke fails, the block stays paused with a retry', async () => {
    purchaseApi.purchase.mockResolvedValue(purchaseRow(9, 'unused'))
    const w = await mountView()
    purchaseApi.overview.mockResolvedValue(overview([purchaseRow(9, 'unused')]))
    await buy(w)
    purchaseApi.revoke.mockRejectedValue({ status: 0, code: 'NETWORK', message: 'network' })
    purchaseApi.overview.mockRejectedValueOnce({ status: 500, message: 'x' })
    await w.find('[data-testid=purchase-revoke-9]').trigger('click')
    await w.find('[data-testid=dialog-danger] [data-testid=dialog-confirm]').trigger('click')
    await flushPromises()
    const paused = w.find('[data-testid=purchase-done-paused]')
    expect(paused.exists()).toBe(true)
    purchaseApi.overview.mockResolvedValueOnce(overview([purchaseRow(9, 'revoked')]))
    await paused.find('button').trigger('click')
    await flushPromises()
    expect(w.find('[data-testid=purchase-done-paused]').exists()).toBe(false)
    expect(w.find('[data-testid=purchase-done]').attributes('data-status')).toBe('revoked')
  })
})

describe('BillingView last-round residuals', () => {
  async function buy(w: Awaited<ReturnType<typeof mountView>>) {
    await w.find('[data-testid=purchase-form]').trigger('submit')
    await w.find('[data-testid=dialog] [data-testid=dialog-confirm]').trigger('click')
    await flushPromises()
  }
  async function pausedAfterRedeem() {
    purchaseApi.purchase.mockResolvedValue(purchaseRow(9, 'unused'))
    const w = await mountView()
    purchaseApi.overview.mockResolvedValue(overview([purchaseRow(9, 'unused')]))
    await buy(w)
    redeem.redeem.mockRejectedValue({ status: 504, message: 'gateway timeout' })
    purchaseApi.overview.mockRejectedValueOnce({ status: 500, message: 'x' })
    await redeemCode(w, purchaseRow(9, 'unused').code)
    expect(w.find('[data-testid=purchase-done-paused]').exists()).toBe(true)
    return w
  }

  it('(a) hiding the block does not lift the pause: the row still offers no copy / revoke, and the block shows paused again', async () => {
    const w = await pausedAfterRedeem()
    await w.findAll('[data-testid=purchase-done] button').find((b) => b.text() === i18n.global.t('purchase.doneHide'))!.trigger('click')
    expect(w.find('[data-testid=purchase-done]').exists()).toBe(false)
    expect(w.find('[data-testid=purchase-revoke-9]').exists()).toBe(false)
    // The same purchase comes back (a replay of that request): still paused.
    purchaseApi.purchase.mockResolvedValue(purchaseRow(9, 'unused'))
    purchaseApi.overview.mockRejectedValueOnce({ status: 500, message: 'x' })
    await buy(w)
    expect(w.find('[data-testid=purchase-done-paused]').exists()).toBe(true)
    expect(w.find('[data-testid=purchase-done-code]').exists()).toBe(false)
  })

  it('(b) a revoke dialog opened before the pause cannot submit for that code', async () => {
    purchaseApi.purchase.mockResolvedValue(purchaseRow(9, 'unused'))
    const w = await mountView()
    purchaseApi.overview.mockResolvedValue(overview([purchaseRow(9, 'unused')]))
    await buy(w)
    await w.find('[data-testid=purchase-revoke-9]').trigger('click')
    expect(w.find('[data-testid=dialog-danger]').exists()).toBe(true)
    redeem.redeem.mockRejectedValue({ status: 504, message: 'gateway timeout' })
    purchaseApi.overview.mockRejectedValueOnce({ status: 500, message: 'x' })
    await redeemCode(w, purchaseRow(9, 'unused').code)
    await w.find('[data-testid=dialog-danger] [data-testid=dialog-confirm]').trigger('click')
    await flushPromises()
    expect(purchaseApi.revoke).not.toHaveBeenCalled()
  })

  it('(d) 重试 after a failed page change retries that page', async () => {
    pay.getConfig.mockResolvedValue(payOn)
    pay.listMyOrders.mockResolvedValueOnce({ items: [orderRow(1)], total: 30, page: 1, page_size: 10, pages: 3 })
    const w = await mountView()
    pay.listMyOrders.mockRejectedValueOnce({ status: 0, code: 'NETWORK' })
    w.find('[data-testid=orders-section]').findComponent({ name: 'Pager' }).vm.$emit('go', 3)
    await flushPromises()
    pay.listMyOrders.mockResolvedValueOnce({ items: [orderRow(3)], total: 30, page: 3, page_size: 10, pages: 3 })
    await w.find('[data-testid=orders-error] button').trigger('click')
    await flushPromises()
    expect(pay.listMyOrders).toHaveBeenLastCalledWith(3, 10)
    expect(w.find('[data-testid=orders-section]').text()).toContain('T3')
  })

  it('(e) back from payment with the order reads failing: a failed state with 重试, never "not found"; a later read clears it', async () => {
    routeState.query = { out_trade_no: 'T7' }
    pay.getConfig.mockResolvedValue(payOn)
    pay.listMyOrders.mockRejectedValue({ status: 0, code: 'NETWORK' })
    const w = await mountView()
    expect(w.find('[data-testid=return-failed]').text()).toContain('T7')
    expect(w.text()).not.toContain('没有找到订单')
    pay.listMyOrders.mockReset().mockResolvedValue({ items: [{ ...orderRow(7), out_trade_no: 'T7' }], total: 1, page: 1, page_size: 50, pages: 1 })
    await w.find('[data-testid=return-failed] button').trigger('click')
    await flushPromises()
    expect(w.find('[data-testid=return-failed]').exists()).toBe(false)
    expect(w.text()).not.toContain('没有找到订单')
  })

  it('(e) the failed notice also clears when the orders list later shows that order', async () => {
    routeState.query = { out_trade_no: 'T7' }
    pay.getConfig.mockResolvedValue(payOn)
    pay.listMyOrders.mockRejectedValue({ status: 0, code: 'NETWORK' })
    const w = await mountView()
    expect(w.find('[data-testid=return-failed]').exists()).toBe(true)
    pay.listMyOrders.mockReset().mockResolvedValue({ items: [{ ...orderRow(7), out_trade_no: 'T7' }], total: 1, page: 1, page_size: 10, pages: 1 })
    await w.find('[data-testid=orders-error] button').trigger('click')
    await flushPromises()
    expect(w.find('[data-testid=return-failed]').exists()).toBe(false)
  })

  it('(f) a same-id retry answered 409 conflict keeps the request id and the unknown state', async () => {
    const w = await mountView()
    await w.find('[data-testid=purchase-form]').trigger('submit')
    purchaseApi.purchase.mockRejectedValueOnce({ status: 0, code: 'NETWORK', message: 'network' })
    await w.find('[data-testid=dialog] [data-testid=dialog-confirm]').trigger('click')
    await flushPromises()
    const id = purchaseApi.purchase.mock.calls[0][1]
    purchaseApi.purchase.mockRejectedValueOnce({ status: 409, reason: 'REDEEM_PURCHASE_REQUEST_CONFLICT', message: 'conflict' })
    await w.find('[data-testid=purchase-retry]').trigger('click')
    await flushPromises()
    expect(w.find('[data-testid=purchase-unknown]').exists()).toBe(true)
    purchaseApi.purchase.mockResolvedValueOnce(purchaseRow(9, 'unused'))
    await w.find('[data-testid=purchase-retry]').trigger('click')
    await flushPromises()
    expect(purchaseApi.purchase.mock.calls[2][1]).toBe(id)
  })
})

describe('BillingView deposits and orders', () => {
  it('orders: a failed list read shows failed + retry in the orders section; the payment form stays', async () => {
    pay.getConfig.mockResolvedValue(payOn)
    pay.listMyOrders.mockRejectedValueOnce({ status: 500, message: 'x' })
    setActivePinia(createPinia())
    useAuthStore().user = { id: 7, email: 'a@example.com', balance: 100 } as never
    i18n.global.locale.value = 'zh'
    const errorHandler = vi.fn()
    const w = mount(BillingView, { global: { plugins: [i18n], config: { errorHandler }, stubs: { RouterLink: true, Pager: true, ConfirmDialog: DialogStub } } })
    await flushPromises()
    expect(w.find('[data-testid=orders-error]').exists()).toBe(true)
    expect(w.text()).not.toContain('还没有订单')
    expect(w.text()).toContain(i18n.global.t('billing.pay'))
    pay.listMyOrders.mockResolvedValueOnce({ items: [orderRow(1)], total: 30, page: 1, page_size: 10, pages: 3 })
    await w.find('[data-testid=orders-error] button').trigger('click')
    await flushPromises()
    expect(w.find('[data-testid=orders-section]').text()).toContain('T1')
    pay.listMyOrders.mockRejectedValueOnce({ status: 0, code: 'NETWORK' })
    w.find('[data-testid=orders-section]').findComponent({ name: 'Pager' }).vm.$emit('go', 2)
    await flushPromises()
    expect(errorHandler).not.toHaveBeenCalled()
    expect(w.find('[data-testid=orders-error]').exists()).toBe(true)
  })

  it('deposits: a skeleton until the list answered, never "no deposits" before', async () => {
    crypto.config.mockResolvedValue(enabledCrypto)
    crypto.deposits.mockReturnValue(new Promise(() => undefined))
    const w = await mountView()
    expect(w.find('[data-testid=crypto-deposits-loading]').exists()).toBe(true)
    expect(w.text()).not.toContain('还没有稳定币到账')
  })

  it("orders: an overtaken read's failure is not reported", async () => {
    pay.getConfig.mockResolvedValue(payOn)
    pay.listMyOrders.mockResolvedValueOnce({ items: [orderRow(1)], total: 30, page: 1, page_size: 10, pages: 3 })
    setActivePinia(createPinia())
    useAuthStore().user = { id: 7, email: 'a@example.com', balance: 100 } as never
    i18n.global.locale.value = 'zh'
    const errorHandler = vi.fn()
    const w = mount(BillingView, { global: { plugins: [i18n], config: { errorHandler }, stubs: { RouterLink: true, Pager: true, ConfirmDialog: DialogStub } } })
    await flushPromises()
    const old = deferred<unknown>()
    pay.listMyOrders.mockReturnValueOnce(old.promise).mockResolvedValueOnce({ items: [orderRow(3)], total: 30, page: 3, page_size: 10, pages: 3 })
    const pager = w.find('[data-testid=orders-section]').findComponent({ name: 'Pager' })
    pager.vm.$emit('go', 2)
    pager.vm.$emit('go', 3)
    await flushPromises()
    old.reject({ status: 0, code: 'NETWORK' })
    await flushPromises()
    expect(errorHandler).not.toHaveBeenCalled()
    expect(w.find('[data-testid=orders-section]').text()).toContain('T3')
  })
})

describe('BillingView never widens the page', () => {
  it('every ledger table sits in a horizontal scroll container', async () => {
    crypto.config.mockResolvedValue(enabledCrypto)
    crypto.deposits.mockResolvedValue({
      items: [{ id: 1, network: 'arbitrum-one', asset: 'USDT', amount: '3.5', tx_hash: '0xabc', status: 'credited', block_time: '2026-11-16T08:00:00Z', credited_at: null }],
      total: 1,
      page: 1,
      page_size: 10
    })
    redeem.history.mockResolvedValue([histRow(1)])
    purchaseApi.overview.mockResolvedValue(overview([purchaseRow(1, 'unused')]))
    subsApi.summary.mockResolvedValue(sub('Pro'))
    pay.getConfig.mockResolvedValue(payOn)
    pay.listMyOrders.mockResolvedValue({ items: [orderRow(1)], total: 1, page: 1, page_size: 10, pages: 1 })
    const w = await mountView()
    const tables = w.findAll('table.ledger')
    expect(tables.length).toBe(5)
    // relative: an absolutely positioned child (sr-only text, the copy button's note) is clipped too, not left outside.
    for (const t of tables) expect(t.element.closest('.overflow-x-auto')?.classList.contains('relative')).toBe(true)
  })
})
