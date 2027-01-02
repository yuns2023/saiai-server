import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount, RouterLinkStub } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { i18n } from '@/i18n'
import KeyLookupView from '../KeyLookupView.vue'

const fetchMock = vi.fn()

async function lookup(body: Record<string, unknown>, locale: 'zh' | 'en' = 'zh') {
  fetchMock.mockResolvedValue({ ok: true, status: 200, json: () => Promise.resolve(body) })
  setActivePinia(createPinia())
  i18n.global.locale.value = locale
  const w = mount(KeyLookupView, { global: { plugins: [i18n], stubs: { RouterLink: RouterLinkStub } } })
  await w.find('input').setValue('sk-test')
  await w.find('form').trigger('submit')
  await flushPromises()
  return w
}

const usage = { range: { requests: 4, actual_cost: 0.06, cost: 0.05, usage_cost: 0.05 } }

enableAutoUnmount(afterEach)

describe('KeyLookupView hosted keys', () => {
  beforeEach(() => {
    fetchMock.mockReset()
    vi.stubGlobal('fetch', fetchMock)
  })
  afterEach(() => {
    vi.unstubAllGlobals()
  })

  it('shows the hosting fee rate and the wallet for a charged hosted key', async () => {
    const w = await lookup({
      isValid: true, status: 'active', mode: 'unrestricted', billing_mode: 'balance',
      planName: '自有账号托管', usage_basis: 'standard_reference', hosted_fee_rate: 1.2,
      billing: { type: 'wallet', available: true, balance_visible: true, balance: 12.5 },
      usage
    })
    expect(w.find('[data-testid=lookup-plan]').text()).toBe('自有账号托管 · 服务费 1.2× 标准价')
    expect(w.find('[data-testid=lookup-remaining]').text()).toBe('$12.50')
    expect(w.find('[data-testid=lookup-hosted-standard]').text()).toContain('$0.0500')
    expect(w.text()).not.toContain('不扣费')
  })

  it('keeps a free hosted key (charge_exempt) as not charged, without a balance', async () => {
    const w = await lookup({
      isValid: true, status: 'active', mode: 'unrestricted', billing_mode: 'balance',
      planName: '自有账号托管', usage_basis: 'standard_reference',
      billing: { type: 'wallet', available: true, balance_visible: false, charge_exempt: true },
      usage
    })
    expect(w.find('[data-testid=lookup-remaining]').text()).toBe('自有账号托管 · 不扣费')
    expect(w.find('[data-testid=lookup-plan]').exists()).toBe(false)
    expect(w.text().match(/不扣费/g)).toHaveLength(1)
    expect(w.find('[data-testid=lookup-hosted-standard]').exists()).toBe(true)
  })

  it('keeps the key quota and still names free hosting when the key has a quota', async () => {
    const w = await lookup({
      isValid: true, status: 'active', mode: 'quota_limited', billing_mode: 'balance',
      planName: '自有账号托管', usage_basis: 'standard_reference',
      billing: { type: 'wallet', available: true, balance_visible: false, charge_exempt: true },
      quota: { limit: 10, used: 4, remaining: 6 },
      usage
    })
    expect(w.text()).toContain('总额度剩余')
    expect(w.find('[data-testid=lookup-remaining]').text()).toBe('$6.00')
    expect(w.find('[data-testid=lookup-plan]').text()).toBe('自有账号托管 · 不扣费')
  })

  it('shows the fee with a key quota, and ignores a missing or non-numeric fee rate', async () => {
    const charged = await lookup({
      isValid: true, status: 'active', mode: 'quota_limited', billing_mode: 'balance', planName: '自有账号托管',
      hosted_fee_rate: 2, billing: { type: 'wallet', available: true, balance_visible: false },
      quota: { limit: 10, used: 1, remaining: 9 }, usage
    })
    expect(charged.find('[data-testid=lookup-remaining]').text()).toBe('$9.00')
    expect(charged.find('[data-testid=lookup-plan]').text()).toBe('自有账号托管 · 服务费 2× 标准价')
    // Period charge is the fee actually charged; the standard-price line is separate.
    expect(charged.text()).toContain('$0.0600')
    expect(charged.find('[data-testid=lookup-hosted-standard]').text()).toContain('$0.0500')

    const odd = await lookup({
      isValid: true, status: 'active', mode: 'unrestricted', billing_mode: 'balance', planName: '钱包余额',
      hosted_fee_rate: 'x', billing: { type: 'wallet', available: true, balance_visible: true, balance: 1 }, usage
    })
    expect(odd.find('[data-testid=lookup-plan]').text()).toBe('钱包余额')
    expect(odd.find('[data-testid=lookup-hosted-standard]').exists()).toBe(false)
  })

  it('leaves ordinary wallet keys as before', async () => {
    const w = await lookup({
      isValid: true, status: 'active', mode: 'unrestricted', billing_mode: 'balance', planName: '钱包余额',
      billing: { type: 'wallet', available: true, balance_visible: true, balance: 3 },
      usage: { range: { requests: 1, actual_cost: 0.01 } }
    })
    expect(w.find('[data-testid=lookup-plan]').text()).toBe('钱包余额')
    expect(w.find('[data-testid=lookup-remaining]').text()).toBe('$3.00')
    expect(w.find('[data-testid=lookup-hosted-standard]').exists()).toBe(false)
    expect(w.text()).not.toContain('托管')
  })

  // The server's planName is a fixed Chinese label for wallet and hosted keys; English says it in English.
  it('names the plan in the page language; a subscription keeps its own name; unknown shapes fall back to the server text', async () => {
    const wallet = { isValid: true, status: 'active', mode: 'unrestricted', billing_mode: 'balance', planName: '钱包余额', billing: { type: 'wallet', available: true, balance_visible: true, balance: 3 }, usage }
    expect((await lookup(wallet, 'en')).get('[data-testid=lookup-plan]').text()).toBe('Wallet balance')
    expect((await lookup(wallet, 'zh')).get('[data-testid=lookup-plan]').text()).toBe('钱包余额')
    const hostedNoFee = { isValid: true, status: 'active', mode: 'unrestricted', billing_mode: 'balance', planName: '自有账号托管', usage_basis: 'standard_reference', billing: { type: 'wallet', available: true, balance_visible: true, balance: 3 }, usage }
    expect((await lookup(hostedNoFee, 'en')).get('[data-testid=lookup-plan]').text()).toBe('Own-account hosting')
    const charged = { ...hostedNoFee, hosted_fee_rate: 1.2 }
    const en = await lookup(charged, 'en')
    expect(en.get('[data-testid=lookup-plan]').text()).toBe('Own-account hosting · fee 1.2× standard price')
    expect(en.find('main').text()).not.toMatch(/[\u4e00-\u9fff]/)
    const sub = { isValid: true, status: 'active', mode: 'unrestricted', billing_mode: 'subscription', planName: 'Team Max', billing: { type: 'subscription', plan_name: 'Team Max', available: true }, usage }
    expect((await lookup(sub, 'en')).get('[data-testid=lookup-plan]').text()).toBe('Team Max')
    const unknown = { isValid: true, status: 'active', mode: 'unrestricted', planName: 'Legacy plan', usage }
    expect((await lookup(unknown, 'en')).get('[data-testid=lookup-plan]').text()).toBe('Legacy plan')
    // "wallet" says only how the key pays: the server's hosted label (no usage_basis, no fee) stays hosted.
    const walletPaidHosted = { isValid: true, status: 'active', mode: 'unrestricted', billing_mode: 'balance', billing: { type: 'wallet' }, planName: '自有账号托管', usage }
    expect((await lookup(walletPaidHosted, 'en')).get('[data-testid=lookup-plan]').text()).toBe('Own-account hosting')
    expect((await lookup(walletPaidHosted, 'zh')).get('[data-testid=lookup-plan]').text()).toBe('自有账号托管')
    // Any other server name on a wallet key is kept; a wallet key without a name says wallet.
    const named = { isValid: true, status: 'active', mode: 'unrestricted', billing_mode: 'balance', billing: { type: 'wallet' }, planName: 'Team pool', usage }
    expect((await lookup(named, 'en')).get('[data-testid=lookup-plan]').text()).toBe('Team pool')
    const unnamed = { isValid: true, status: 'active', mode: 'unrestricted', billing_mode: 'balance', billing: { type: 'wallet', balance_visible: true, balance: 1 }, usage }
    expect((await lookup(unnamed, 'en')).get('[data-testid=lookup-plan]').text()).toBe('Wallet balance')
    // A non-string nested plan name never breaks the render.
    const odd = { isValid: true, status: 'active', mode: 'unrestricted', billing_mode: 'subscription', billing: { type: 'subscription', plan_name: 42 }, usage }
    const w = await lookup(odd, 'en')
    expect(w.find('[data-testid=lookup-plan]').exists()).toBe(false)
    expect(w.find('[data-testid=lookup-remaining]').exists()).toBe(true)
  })

  it('uses PublicLayout, formats range spend with cost(), and auto-re-queries when range changes', async () => {
    const w = await lookup({
      isValid: true, status: 'active', mode: 'unrestricted', billing_mode: 'balance', planName: '钱包余额',
      billing: { type: 'wallet', available: true, balance_visible: true, balance: 20 },
      usage: { range: { requests: 12, actual_cost: 12.5 } }
    })
    expect(w.find('footer').exists()).toBe(true)
    // >= $1 uses 2 decimals via cost()
    expect(w.get('[data-testid=lookup-range-spend]').text()).toBe('$12.50')

    // Changing range triggers a new query automatically without clicking submit.
    fetchMock.mockResolvedValueOnce({
      ok: true,
      status: 200,
      json: () => Promise.resolve({
        isValid: true, status: 'active', mode: 'unrestricted', billing_mode: 'balance', planName: '钱包余额',
        billing: { type: 'wallet', available: true, balance_visible: true, balance: 20 },
        usage: { range: { requests: 2, actual_cost: 0.045 } }
      })
    })
    await w.get('select').setValue('30d')
    await flushPromises()
    expect(fetchMock).toHaveBeenCalledTimes(2)
    expect(w.get('[data-testid=lookup-range-spend]').text()).toBe('$0.0450')
  })
})
