import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { i18n } from '@/i18n'
import type { CryptoPayConfig } from '@/api'

const crypto = vi.hoisted(() => ({ config: vi.fn(), deposits: vi.fn(), createOrder: vi.fn(), myOrders: vi.fn() }))
const push = vi.hoisted(() => vi.fn())
vi.mock('@/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api')>()
  return {
    ...actual,
    cryptoPayApi: { ...actual.cryptoPayApi, ...crypto },
    redeemApi: { redeem: vi.fn(), history: vi.fn().mockResolvedValue([]) },
    redeemPurchaseApi: {
      overview: vi.fn().mockResolvedValue({
        config: { enabled: false, min_amount: 1, max_amount: 500, remaining_amount_24h: 1000, remaining_count_24h: 20 },
        items: [],
        pagination: { total: 0, page: 1, page_size: 10, pages: 1 }
      }),
      purchase: vi.fn(),
      revoke: vi.fn()
    },
    subscriptionsApi: { summary: vi.fn().mockResolvedValue(null) },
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
  return { ...actual, useRoute: () => ({ query: {} }), useRouter: () => ({ push, replace: vi.fn() }) }
})

import BillingView from '../BillingView.vue'
import { redeemApi } from '@/api'
import { useAuthStore } from '@/stores/auth'

const enabled: CryptoPayConfig = {
  enabled: true,
  min_amount: '1',
  max_amount: '10000',
  order_ttl_minutes: 180,
  networks: [
    {
      network: 'arbitrum-one',
      label: 'Arbitrum',
      assets: [{ symbol: 'USDC', contract: '0xa' }, { symbol: 'USDT', contract: '0xb' }],
      finality_hint_minutes: 20,
      explorer_tx_url: 'https://arbiscan.io/tx/{tx}',
      explorer_address_url: 'https://arbiscan.io/address/{addr}'
    },
    {
      network: 'solana-mainnet',
      label: 'Solana',
      assets: [{ symbol: 'USDC', contract: 'EP' }, { symbol: 'USDT', contract: 'Es' }],
      finality_hint_minutes: 1,
      explorer_tx_url: 'https://solscan.io/tx/{tx}',
      explorer_address_url: 'https://solscan.io/account/{addr}'
    }
  ]
}
const disabled: CryptoPayConfig = { enabled: false, min_amount: '1', max_amount: '10000', order_ttl_minutes: 180, networks: [] }
const emptyPage = { items: [], total: 0, page: 1, page_size: 10 }

async function mountView() {
  setActivePinia(createPinia())
  i18n.global.locale.value = 'zh'
  const w = mount(BillingView, { global: { plugins: [i18n], stubs: { RouterLink: true, Pager: true } } })
  await flushPromises()
  return w
}

enableAutoUnmount(afterEach)

describe('BillingView stablecoin top-up', () => {
  beforeEach(() => {
    crypto.config.mockReset()
    crypto.deposits.mockReset().mockResolvedValue(emptyPage)
    crypto.createOrder.mockReset()
    push.mockReset()
  })

  it('is hidden when the feature is off and there is no history', async () => {
    crypto.config.mockResolvedValue(disabled)
    const w = await mountView()
    expect(w.find('[data-testid=crypto-topup]').exists()).toBe(false)
    expect(w.find('[data-testid=crypto-deposits-section]').exists()).toBe(false)
    expect(crypto.deposits).toHaveBeenCalledWith(1, 10)
  })

  it('still lists past deposits when the feature is off', async () => {
    crypto.config.mockResolvedValue(disabled)
    crypto.deposits.mockResolvedValue({
      items: [{ id: 1, network: 'solana-mainnet', asset: 'USDT', amount: '3.5', tx_hash: 'sig123', status: 'credited', block_time: '2026-11-16T08:00:00Z', credited_at: '2026-11-16T08:01:00Z' }],
      total: 1,
      page: 1,
      page_size: 10
    })
    const w = await mountView()
    const section = w.find('[data-testid=crypto-deposits-section]')
    expect(section.exists()).toBe(true)
    expect(section.text()).toContain('$3.50')
    expect(section.text()).toContain('已入账')
  })

  it('shows a load failure with retry instead of "no deposits"', async () => {
    crypto.config.mockResolvedValue(disabled)
    crypto.deposits.mockRejectedValueOnce({ status: 0, message: 'network' })
    const w = await mountView()
    const err = w.find('[data-testid=crypto-deposits-error]')
    expect(err.exists()).toBe(true)
    expect(w.text()).not.toContain('还没有到账')
    await err.find('button').trigger('click')
    await flushPromises()
    expect(w.find('[data-testid=crypto-deposits-error]').exists()).toBe(false)
  })

  it('pagination keeps only the latest response when answers arrive out of order', async () => {
    crypto.config.mockResolvedValue(enabled)
    const row = (id: number, amount: string) => ({ id, network: 'arbitrum-one', asset: 'USDC', amount, tx_hash: `0x${id}`, status: 'credited', block_time: '2026-11-16T08:00:00Z', credited_at: null })
    crypto.deposits.mockResolvedValueOnce({ items: [row(1, '1')], total: 30, page: 1, page_size: 10 })
    const w = await mountView()
    let page2!: (v: unknown) => void
    let page3!: (v: unknown) => void
    crypto.deposits.mockImplementationOnce(() => new Promise((r) => (page2 = r)))
    crypto.deposits.mockImplementationOnce(() => new Promise((r) => (page3 = r)))
    const pager = w.find('[data-testid=crypto-deposits-section]').findComponent({ name: 'Pager' })
    pager.vm.$emit('go', 2)
    pager.vm.$emit('go', 3)
    page3({ items: [row(3, '3')], total: 30, page: 3, page_size: 10 })
    await flushPromises()
    page2({ items: [row(2, '2')], total: 30, page: 2, page_size: 10 })
    await flushPromises()
    const text = w.find('[data-testid=crypto-deposits-section]').text()
    expect(text).toContain('$3.00')
    expect(text).not.toContain('$2.00')
  })

  it('a late failure for an older page does not replace the newer page', async () => {
    crypto.config.mockResolvedValue(enabled)
    const row = (id: number, amount: string) => ({ id, network: 'arbitrum-one', asset: 'USDC', amount, tx_hash: `0x${id}`, status: 'credited', block_time: '2026-11-16T08:00:00Z', credited_at: null })
    crypto.deposits.mockResolvedValueOnce({ items: [row(1, '1')], total: 25, page: 1, page_size: 10 })
    const w = await mountView()
    let page2!: (e: unknown) => void
    let page3!: (v: unknown) => void
    crypto.deposits.mockImplementationOnce(() => new Promise((_, reject) => (page2 = reject)))
    crypto.deposits.mockImplementationOnce(() => new Promise((r) => (page3 = r)))
    const section = () => w.find('[data-testid=crypto-deposits-section]')
    const pager = () => section().findComponent({ name: 'Pager' })
    pager().vm.$emit('go', 2)
    pager().vm.$emit('go', 3)
    page3({ items: [row(3, '3')], total: 21, page: 3, page_size: 10 })
    await flushPromises()
    page2({ status: 500, message: 'boom' })
    await flushPromises()
    expect(section().text()).toContain('$3.00')
    expect(w.find('[data-testid=crypto-deposits-error]').exists()).toBe(false)
    expect(pager().props()).toMatchObject({ page: 3, total: 21, pages: 3 })
  })

  it('creates an order with a string amount and opens the checkout page', async () => {
    crypto.config.mockResolvedValue(enabled)
    crypto.createOrder.mockResolvedValue({ id: 42 })
    const w = await mountView()
    const form = w.find('[data-testid=crypto-topup]')
    expect(form.exists()).toBe(true)
    // Native payment is off, so its "not available" line gives way to the stablecoin form.
    expect(w.text()).not.toContain('本站暂未开通在线支付')
    expect(w.find('[data-testid=crypto-deposits-section]').text()).toContain('还没有到账')

    // Each network says how long it takes to be credited (the order page's finality figure).
    expect(form.get('[data-testid=crypto-network-solana-mainnet]').text()).toBe('Solana约 1 分钟到账')
    expect(form.get('[data-testid=crypto-network-arbitrum-one]').text()).toBe('Arbitrum约 20 分钟到账')
    await form.get('[data-testid=crypto-network-solana-mainnet]').trigger('click')
    await form.findAll('button').find((b) => b.text() === 'USDT')!.trigger('click')
    await form.find('[data-testid=crypto-amount-input]').setValue('25.50')
    await form.find('form').trigger('submit')
    await flushPromises()
    expect(crypto.createOrder).toHaveBeenCalledWith({ network: 'solana-mainnet', asset: 'USDT', amount: '25.5' })
    expect(push).toHaveBeenCalledWith({ name: 'crypto-checkout', params: { id: '42' } })
  })

  it('explains a rejected amount from the server', async () => {
    crypto.config.mockResolvedValue(enabled)
    crypto.createOrder.mockRejectedValue({ status: 400, reason: 'CRYPTO_PAY_AMOUNT_INVALID', message: 'bad' })
    const w = await mountView()
    await w.find('[data-testid=crypto-topup] form').trigger('submit')
    await flushPromises()
    expect(w.find('[data-testid=crypto-topup] [role=alert]').text()).toContain('金额不正确')
  })

  it('an untagged 409 is a generic refusal; no answer (503, 502 + a reason) looks for the order and never says "try again"', async () => {
    crypto.config.mockResolvedValue(enabled)
    crypto.myOrders.mockReset().mockResolvedValue({ items: [], total: 0, page: 1, page_size: 10 })
    crypto.createOrder.mockRejectedValueOnce({ status: 409, message: 'conflict from somewhere' })
    const w = await mountView()
    await w.find('[data-testid=crypto-amount-input]').setValue('10')
    const submit = async () => {
      await w.find('[data-testid=crypto-topup] form').trigger('submit')
      await flushPromises()
    }
    await submit()
    expect(w.find('[data-testid=crypto-topup] [role=alert]').text()).toBe(i18n.global.t('crypto.orderFailed'))
    expect(crypto.myOrders).not.toHaveBeenCalled()

    crypto.createOrder.mockRejectedValueOnce({ status: 503, message: 'Service Unavailable' })
    await submit()
    const note = () => w.find('[data-testid=crypto-unknown-text]').text()
    expect(crypto.myOrders).toHaveBeenCalledTimes(1)
    expect(note()).toBe(i18n.global.t('crypto.orderUnknown'))
    expect(note()).not.toMatch(/再试|暂未开放|暂时无法分配/)

    // The order commits after that first read: 重新核对 reads the orders again and lists it with amount and time.
    const now = new Date().toISOString()
    crypto.myOrders.mockResolvedValueOnce({
      items: [
        { id: 78, network: 'arbitrum-one', asset: 'USDC', amount: '10', status: 'pending', created_at: now },
        { id: 77, network: 'arbitrum-one', asset: 'USDC', amount: '1', status: 'pending', created_at: now },
        { id: 70, network: 'arbitrum-one', asset: 'USDC', amount: '1', status: 'pending', created_at: '2020-01-01T00:00:00Z' },
        { id: 71, network: 'solana-mainnet', asset: 'USDC', amount: '1', status: 'pending', created_at: now }
      ],
      total: 4,
      page: 1,
      page_size: 10
    })
    await w.get('[data-testid=crypto-recheck]').trigger('click')
    await flushPromises()
    expect(crypto.myOrders).toHaveBeenCalledTimes(2)
    expect(note()).toBe(i18n.global.t('crypto.orderFoundIntro'))
    const items = w.findAll('[data-testid^=crypto-candidate-]').filter((x) => /^crypto-candidate-\d+$/.test(x.attributes('data-testid') ?? ''))
    expect(items.map((x) => x.attributes('data-testid'))).toEqual(['crypto-candidate-78', 'crypto-candidate-77']) // same amount first
    expect(w.get('[data-testid=crypto-candidate-78]').text()).toContain('#78 · 10 USDC')
    expect(w.find('[data-testid=crypto-candidate-78] [data-testid=crypto-candidate-other]').exists()).toBe(false)
    // A 1 USDC order from a minute ago must not look like this 10 USDC one.
    expect(w.get('[data-testid=crypto-candidate-77]').text()).toContain('#77 · 1 USDC')
    expect(w.get('[data-testid=crypto-candidate-77] [data-testid=crypto-candidate-other]').text()).toContain('可能不是这笔')

    // A 502 carrying a reason is still unknown (not "amount wrong").
    crypto.createOrder.mockRejectedValueOnce({ status: 502, reason: 'CRYPTO_PAY_AMOUNT_INVALID', message: 'bad' })
    await submit()
    expect(w.text()).not.toContain('金额不正确')
    expect(w.find('[data-testid=crypto-unknown]').exists()).toBe(true)

    // The orders cannot be read either: said as such, with the recheck still offered.
    crypto.myOrders.mockRejectedValueOnce({ status: 0, code: 'NETWORK', message: 'network' })
    crypto.createOrder.mockRejectedValueOnce({ status: 0, code: 'NETWORK', message: 'network' })
    await submit()
    expect(note()).toBe(i18n.global.t('crypto.orderUnknownUnread'))
    expect(w.find('[data-testid=crypto-recheck]').exists()).toBe(true)
    expect(push).not.toHaveBeenCalled()
  })

  it('blocks invalid amounts and explains an unavailable address', async () => {
    crypto.config.mockResolvedValue(enabled)
    crypto.createOrder.mockRejectedValue({ status: 409, reason: 'CRYPTO_PAY_ADDRESS_UNAVAILABLE', message: 'x' })
    const w = await mountView()
    const input = w.find('[data-testid=crypto-amount-input]')
    await input.setValue('0.5')
    expect(w.find('[data-testid=crypto-submit]').attributes('disabled')).toBeDefined()
    await input.setValue('10.123')
    expect(w.find('[data-testid=crypto-submit]').attributes('disabled')).toBeDefined()
    await input.setValue('10')
    await w.find('[data-testid=crypto-topup] form').trigger('submit')
    await flushPromises()
    expect(w.find('[data-testid=crypto-topup] [role=alert]').text()).toContain('暂时无法分配充值地址')
    expect(push).not.toHaveBeenCalled()
  })
})

describe('BillingView redeem failures', () => {
  beforeEach(() => {
    crypto.config.mockReset().mockResolvedValue(disabled)
    crypto.deposits.mockReset().mockResolvedValue(emptyPage)
  })

  it('a refusal is translated by reason; no answer says it may have been credited and reads history again', async () => {
    const w = await mountView()
    vi.spyOn(useAuthStore(), 'refreshUser').mockResolvedValue(undefined as never)
    const redeem = vi.mocked(redeemApi.redeem)
    const history = vi.mocked(redeemApi.history)
    const form = w.findAll('form').find((f) => f.find('input').exists() && f.text().includes(i18n.global.t('billing.redeem')))!
    await form.get('input').setValue('CODE-1')
    redeem.mockRejectedValueOnce({ status: 409, reason: 'REDEEM_CODE_USED', message: 'redeem code already used' })
    await form.trigger('submit')
    await flushPromises()
    expect(w.text()).toContain('这个兑换码已被使用。')
    expect(w.text()).not.toContain('already used')

    const reads = history.mock.calls.length
    await form.get('input').setValue('CODE-2')
    redeem.mockRejectedValueOnce({ status: 0, code: 'NETWORK', message: 'network' })
    await form.trigger('submit')
    await flushPromises()
    expect(w.text()).toContain(i18n.global.t('billing.redeemUnknown'))
    expect(history.mock.calls.length).toBeGreaterThan(reads)

    // The history cannot be read either: said, and the last list is kept (not "no records").
    history.mockResolvedValueOnce([{ id: 1, code: 'OLD-1', type: 'balance', value: 5, used_at: '2026-12-01T00:00:00Z' }] as never)
    await form.get('input').setValue('CODE-3')
    redeem.mockRejectedValueOnce({ status: 0, code: 'NETWORK', message: 'network' })
    await form.trigger('submit')
    await flushPromises()
    history.mockRejectedValueOnce({ status: 0, code: 'NETWORK', message: 'network' })
    await form.get('input').setValue('CODE-4')
    redeem.mockRejectedValueOnce({ status: 504, message: 'timeout' })
    await form.trigger('submit')
    await flushPromises()
    expect(w.get('[role=alert]').text()).toBe(i18n.global.t('billing.redeemUnknown') + i18n.global.t('billing.recheckFailed'))
    expect(w.text()).not.toContain(i18n.global.t('billing.noRedeem'))
  })
})
