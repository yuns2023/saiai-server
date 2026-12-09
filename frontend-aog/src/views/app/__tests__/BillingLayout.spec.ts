/**
 * /billing layout (review issue 5): top-up first, then the redeem form, the folded purchase form, then the
 * histories; the Telegram line sits under the top-up form; no coin picker while there is one coin; no
 * "余额不足" for an amount the visitor did not choose.
 */
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { i18n } from '@/i18n'
import type { CryptoPayConfig } from '@/api'
import type { PublicSettings, User } from '@/types'

const crypto = vi.hoisted(() => ({ config: vi.fn(), deposits: vi.fn(), createOrder: vi.fn(), myOrders: vi.fn() }))
const purchaseApi = vi.hoisted(() => ({ overview: vi.fn(), purchase: vi.fn(), revoke: vi.fn() }))
const history = vi.hoisted(() => vi.fn())
vi.mock('@/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api')>()
  return {
    ...actual,
    cryptoPayApi: { ...actual.cryptoPayApi, ...crypto },
    redeemApi: { redeem: vi.fn(), history },
    redeemPurchaseApi: purchaseApi,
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
  return { ...actual, useRoute: () => ({ query: {} }), useRouter: () => ({ push: vi.fn(), replace: vi.fn() }) }
})

import BillingView from '../BillingView.vue'
import { paymentAPI } from '@/api'
import { useAppStore } from '@/stores/app'
import { useAuthStore } from '@/stores/auth'

const usdtOnly: CryptoPayConfig = {
  enabled: true,
  min_amount: '1',
  max_amount: '10000',
  order_ttl_minutes: 180,
  networks: [
    {
      network: 'solana-mainnet',
      label: 'Solana',
      assets: [{ symbol: 'USDT', contract: 'Es' }],
      finality_hint_minutes: 1,
      explorer_tx_url: 'https://solscan.io/tx/{tx}',
      explorer_address_url: 'https://solscan.io/account/{addr}'
    }
  ]
}

function overview(enabled = true) {
  return {
    config: { enabled, min_amount: 1, max_amount: 500, remaining_amount_24h: 1000, remaining_count_24h: 20 },
    items: [],
    pagination: { total: 0, page: 1, page_size: 10, pages: 1 }
  }
}

async function mountView(balance = 0, locale: 'zh' | 'en' = 'zh') {
  const pinia = createPinia()
  setActivePinia(pinia)
  const auth = useAuthStore()
  auth.token = 't'
  auth.user = { id: 1, email: 'a@b.c', balance } as User
  vi.spyOn(auth, 'refreshUser').mockResolvedValue(undefined as never)
  useAppStore().settings = { community_url: 'https://t.me/ccyou' } as PublicSettings
  i18n.global.locale.value = locale
  const w = mount(BillingView, { global: { plugins: [pinia, i18n], stubs: { RouterLink: true, Pager: true } } })
  await flushPromises()
  return w
}

/** True when `a` comes before `b` in document order. */
function before(a: Element, b: Element): boolean {
  return !!(a.compareDocumentPosition(b) & Node.DOCUMENT_POSITION_FOLLOWING)
}

enableAutoUnmount(afterEach)

describe('BillingView layout', () => {
  beforeEach(() => {
    crypto.config.mockReset().mockResolvedValue(usdtOnly)
    crypto.deposits.mockReset().mockResolvedValue({ items: [], total: 0, page: 1, page_size: 10 })
    purchaseApi.overview.mockReset().mockResolvedValue(overview())
    history.mockReset().mockResolvedValue([{ id: 1, code: 'X', type: 'balance', value: 8, status: 'used', used_at: '2026-12-01T00:00:00Z', created_at: '2026-12-01T00:00:00Z' }])
  })

  it('USDT top-up first, then the redeem form, the purchase form, then the histories', async () => {
    const w = await mountView()
    const order = ['crypto-topup', 'billing-redeem', 'redeem-purchase', 'history-section', 'crypto-deposits-section'].map(
      (id) => w.get(`[data-testid=${id}]`).element
    )
    for (let i = 1; i < order.length; i++) expect(before(order[i - 1], order[i]), `${i}`).toBe(true)
    // The redeem history is no longer inside the redeem column.
    expect(w.get('[data-testid=billing-redeem]').find('[data-testid=redeem-history]').exists()).toBe(false)
    expect(w.get('[data-testid=history-section] h2').text()).toBe('余额记录')
    // Every money line carries its sign.
    expect(w.get('[data-testid=redeem-history]').text()).toContain('+$8.00')
  })

  it('a balance row without a value shows "—", never "+$0.00"', async () => {
    history.mockResolvedValue([{ id: 2, code: 'Y', type: 'balance', value: null, status: 'used', used_at: '2026-12-01T00:00:00Z', created_at: '2026-12-01T00:00:00Z' }])
    const w = await mountView()
    const row = w.get('[data-testid=redeem-history] tbody tr')
    expect(row.text()).toContain('—')
    expect(row.text()).not.toContain('$0.00')
  })

  it('the Telegram line sits under the top-up form, not above the page', async () => {
    const w = await mountView()
    const line = w.get('[data-testid=billing-topup]').find('a[href="https://t.me/ccyou"]')
    expect(line.exists()).toBe(true)
    expect(before(w.get('[data-testid=crypto-topup]').element, line.element)).toBe(true)
    expect(before(line.element, w.get('[data-testid=billing-redeem]').element)).toBe(true)
  })

  it('one coin on the network: no coin picker, and the order still names it', async () => {
    crypto.createOrder.mockResolvedValue({ id: 9 })
    const w = await mountView()
    expect(w.find('[data-testid=crypto-assets]').exists()).toBe(false)
    expect(w.get('[data-testid=crypto-topup]').text()).not.toContain('币种')
    await w.get('[data-testid=crypto-topup] form').trigger('submit')
    await flushPromises()
    expect(crypto.createOrder).toHaveBeenCalledWith({ network: 'solana-mainnet', asset: 'USDT', amount: '50' })
  })

  it('two coins: the picker is there', async () => {
    crypto.config.mockResolvedValue({
      ...usdtOnly,
      networks: [{ ...usdtOnly.networks[0], assets: [{ symbol: 'USDC', contract: 'EP' }, { symbol: 'USDT', contract: 'Es' }] }]
    })
    const w = await mountView()
    expect(w.get('[data-testid=crypto-assets]').findAll('button').map((b) => b.text())).toEqual(['USDC', 'USDT'])
  })

  it('the purchase form is folded behind its heading until opened', async () => {
    const w = await mountView(100)
    const toggle = w.get('[data-testid=purchase-toggle]')
    expect(toggle.text()).toBe('购买兑换码')
    expect(toggle.attributes('aria-expanded')).toBe('false')
    expect(w.get('[data-testid=purchase-body]').attributes('style')).toContain('display: none')
    await toggle.trigger('click')
    expect(toggle.attributes('aria-expanded')).toBe('true')
    expect(w.get('[data-testid=purchase-body]').attributes('style') ?? '').not.toContain('display: none')
  })

  it('buying switched off with history: plain heading and the "off" line, no toggle', async () => {
    purchaseApi.overview.mockResolvedValue({ ...overview(false), pagination: { total: 1, page: 1, page_size: 10, pages: 1 } })
    const w = await mountView()
    expect(w.find('[data-testid=purchase-toggle]').exists()).toBe(false)
    expect(w.get('[data-testid=redeem-purchase]').text()).toContain('本站暂停了购买兑换码')
  })

  it('no "余额不足" for the prefilled amount; it appears once the visitor picks or tries to buy', async () => {
    const w = await mountView(0)
    await w.get('[data-testid=purchase-toggle]').trigger('click')
    expect(w.find('[data-testid=purchase-blocker]').exists()).toBe(false)
    expect(w.get('[data-testid=purchase-submit]').attributes('disabled')).toBeUndefined()
    await w.get('[data-testid=purchase-form]').trigger('submit')
    expect(w.get('[data-testid=purchase-blocker]').text()).toBe('余额不足。')
    expect(w.get('[data-testid=purchase-submit]').attributes('disabled')).toBeDefined()
  })

  it('no placeholder for the other payment method while its config loads (it vanished and moved the USDT form)', async () => {
    vi.mocked(paymentAPI.getConfig).mockReturnValueOnce(new Promise(() => undefined))
    const w = await mountView()
    expect(w.find('[aria-labelledby=pay-title]').exists()).toBe(false)
    expect(w.find('[data-testid=crypto-submit]').exists()).toBe(true)
  })

  it('a site with both: USDT first, the other method after it', async () => {
    vi.mocked(paymentAPI.getConfig).mockResolvedValueOnce({
      config: { enabled: true, min_amount: 1, max_amount: 1000, order_timeout_minutes: 30, max_pending_orders: 3, recharge_fee_rate: 0 },
      payment_methods: []
    } as never)
    vi.mocked(paymentAPI.listPlans).mockResolvedValueOnce([])
    vi.mocked(paymentAPI.listMyOrders).mockResolvedValue({ items: [], total: 0, page: 1, page_size: 10, pages: 1 } as never)
    const w = await mountView()
    expect(before(w.get('[data-testid=crypto-topup]').element, w.get('[aria-labelledby=pay-title]').element)).toBe(true)
  })

  it('English headings', async () => {
    const w = await mountView(0, 'en')
    expect(w.get('[data-testid=history-section] h2').text()).toBe('Balance history')
    expect(w.get('[data-testid=crypto-network-solana-mainnet]').text()).toBe('SolanaCredited in about 1 min')
  })
})
