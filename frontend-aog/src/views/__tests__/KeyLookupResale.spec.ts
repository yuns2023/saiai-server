/**
 * /key-usage for a key created for resale (usage_view "resale"): only the holder's amounts, limits and usage.
 * Balance, billing, plan and hosting fields are never read from such an answer, even when present by mistake.
 */
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount, RouterLinkStub } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { i18n } from '@/i18n'
import KeyLookupView from '../KeyLookupView.vue'

const fetchMock = vi.fn()

async function lookup(body: unknown, locale: 'en' | 'zh' = 'en', res: { ok: boolean; status: number } = { ok: true, status: 200 }) {
  fetchMock.mockResolvedValue({ ...res, json: () => Promise.resolve(body) })
  setActivePinia(createPinia())
  i18n.global.locale.value = locale
  const w = mount(KeyLookupView, { global: { plugins: [i18n], stubs: { RouterLink: RouterLinkStub } } })
  await w.find('input').setValue('sk-test')
  await w.find('form').trigger('submit')
  await flushPromises()
  return w
}

const totals = (cost: number | null, partial = false) => ({
  requests: 3, input_tokens: 10, output_tokens: 20, cache_creation_tokens: 0, cache_read_tokens: 0, total_tokens: 30, actual_cost: cost, partial
})

function resale(over: Record<string, unknown> = {}) {
  return {
    usage_view: 'resale',
    isValid: true,
    status: 'active',
    unit: 'USD',
    expires_at: null,
    days_until_expiry: null,
    key_limits: {
      configured: true,
      total: { limit: 10, used: 4, remaining: 6 },
      windows: [
        { window: '5h', limit: 2, used: 0.5, remaining: 1.5, window_start: '2026-12-05T01:00:00Z', reset_at: '2026-12-05T06:00:00Z' },
        { window: '7d', limit: 20, used: 4, remaining: 16, window_start: '2026-12-01T00:00:00Z' }
      ]
    },
    quota: { limit: 10, used: 4, remaining: 6 },
    remaining: 6,
    usage: { today: totals(0.12), total: totals(4), range: totals(1.2345) },
    model_stats: [
      { model: 'claude-fable-5', requests: 2, input_tokens: 5, output_tokens: 10, cache_creation_tokens: 0, cache_read_tokens: 0, total_tokens: 15, actual_cost: 0.75 },
      { model: 'claude-sonnet-5', requests: 1, input_tokens: 5, output_tokens: 10, cache_creation_tokens: 0, cache_read_tokens: 0, total_tokens: 15, actual_cost: null }
    ],
    recent_usage: {
      records: [
        { created_at: '2026-12-05T02:00:00Z', model: 'claude-fable-5', input_tokens: 5, output_tokens: 10, cache_creation_tokens: 0, cache_read_tokens: 0, total_tokens: 15, actual_cost: 0.0045, request_type: 'stream' },
        { created_at: '2026-12-05T01:00:00Z', model: 'claude-sonnet-5', input_tokens: 5, output_tokens: 10, cache_creation_tokens: 0, cache_read_tokens: 0, total_tokens: 15, actual_cost: null, request_type: 'stream' }
      ],
      pagination: { total: 2, page: 1, page_size: 10, pages: 1 }
    },
    ...over
  }
}

enableAutoUnmount(afterEach)

describe('KeyLookupView resale keys', () => {
  beforeEach(() => {
    fetchMock.mockReset()
    vi.stubGlobal('fetch', fetchMock)
  })
  afterEach(() => {
    vi.unstubAllGlobals()
  })

  it('shows the total limit left, the range amount and the windows in the holder\'s amounts', async () => {
    const w = await lookup(resale())
    expect(w.find('[data-testid=lookup-resale]').exists()).toBe(true)
    expect(w.get('[data-testid=lookup-remaining]').text()).toBe('$6.00')
    expect(w.get('[data-testid=lookup-total-line]').text()).toBe('$4.00 of $10.00 used · $6.00 left')
    expect(w.get('[data-testid=lookup-range-amount]').text()).toBe('$1.2345')
    expect(w.text()).toContain('Total limit left')
    expect(w.text()).toContain('Amount in range')
    const windows = w.findAll('[data-testid=lookup-windows] li').map((li) => li.text())
    expect(windows[0]).toContain('5-hour')
    expect(windows[0]).toContain('$0.50 of $2.00 used · $1.50 left')
    expect(windows[0]).toContain('resets')
    expect(windows[1]).toContain('7-day')
    expect(windows[1]).not.toContain('resets')
    expect(w.find('[data-testid=lookup-partial]').exists()).toBe(false)
  })

  it('without a total limit says so (never $0)', async () => {
    const w = await lookup(resale({ key_limits: { configured: false }, quota: undefined, remaining: undefined }))
    expect(w.get('[data-testid=lookup-remaining]').text()).toBe('No total limit set')
    expect(w.find('[data-testid=lookup-total-line]').exists()).toBe(false)
    expect(w.find('[data-testid=lookup-windows]').exists()).toBe(false)
    const zh = await lookup(resale({ key_limits: { configured: false } }), 'zh')
    expect(zh.get('[data-testid=lookup-remaining]').text()).toBe('未设总额度')
  })

  it('model and record amounts come from actual_cost; an unknown amount reads "—"', async () => {
    const w = await lookup(resale())
    const models = w.findAll('[data-testid=lookup-models] tbody tr').map((tr) => tr.findAll('td').map((td) => td.text()))
    expect(models[0][0]).toBe('claude-fable-5')
    expect(models[0][3]).toBe('$0.7500')
    expect(models[1][3]).toBe('—')
    const records = w.findAll('[data-testid=lookup-records] tbody tr').map((tr) => tr.findAll('td').map((td) => td.text()))
    expect(records[0][3]).toBe('$0.0045')
    expect(records[1][3]).toBe('—')
  })

  it('a partial summary adds a short note', async () => {
    const w = await lookup(resale({ usage: { today: totals(0), total: totals(4, true), range: totals(1) } }))
    expect(w.get('[data-testid=lookup-partial]').text()).toBe('Some amounts are not available yet.')
    const zh = await lookup(resale({ usage: { range: totals(null, true) } }), 'zh')
    expect(zh.get('[data-testid=lookup-partial]').text()).toBe('部分金额暂不可用。')
    // An unknown range amount is "—", not $0.
    expect(zh.get('[data-testid=lookup-range-amount]').text()).toBe('—')
  })

  it('never shows balance, billing, plan or hosting text, even when the answer carries such fields', async () => {
    const stray = resale({
      balance: 987.65,
      billing: { type: 'wallet', balance: 987.65, balance_visible: true, plan_name: 'Owner Plan' },
      billing_mode: 'balance',
      planName: 'Owner Plan',
      hosted_fee_rate: 1.2,
      usage_basis: 'standard_reference',
      key_limits: { configured: false },
      quota: undefined,
      remaining: 987.65
    })
    for (const locale of ['en', 'zh'] as const) {
      const w = await lookup(stray, locale)
      // The result section (the page lead above the form is the same for every key).
      const text = w.get('[data-testid=lookup-resale]').text()
      expect(text).not.toContain('987.65')
      expect(text).not.toContain('Owner Plan')
      for (const word of ['balance', 'Balance', 'Billing', 'hosting', 'fee', '余额', '计费', '托管', '服务费', '订阅']) expect(text).not.toContain(word)
      expect(w.find('[data-testid=lookup-plan]').exists()).toBe(false)
      expect(w.find('[data-testid=lookup-hosted-standard]').exists()).toBe(false)
    }
  })

  it('missing lists and amounts render as unknown, not as zero or a crash', async () => {
    const w = await lookup({ usage_view: 'resale', isValid: true, status: 'active' })
    expect(w.get('[data-testid=lookup-remaining]').text()).toBe('No total limit set')
    expect(w.get('[data-testid=lookup-range-amount]').text()).toBe('—')
    expect(w.text()).toContain('No calls in this period.')
    expect(w.find('[data-testid=lookup-models]').exists()).toBe(false)
  })

  it('a NOT_AVAILABLE_FOR_RESALE_KEY refusal is said quietly, without a crash', async () => {
    for (const body of [
      { code: 'NOT_AVAILABLE_FOR_RESALE_KEY', message: 'raw server text' },
      { error: { type: 'NOT_AVAILABLE_FOR_RESALE_KEY', message: 'raw server text' } },
      { error: { code: 'NOT_AVAILABLE_FOR_RESALE_KEY', message: 'raw server text' } }
    ]) {
      const w = await lookup(body, 'en', { ok: false, status: 400 })
      expect(w.get('[role=alert]').text()).toBe('This is not available for this key.')
      expect(w.find('[data-testid=lookup-resale]').exists()).toBe(false)
      w.unmount()
    }
  })

  it('a normal answer after a resale one renders the normal view only', async () => {
    const w = await lookup(resale())
    fetchMock.mockResolvedValue({
      ok: true,
      status: 200,
      json: () => Promise.resolve({ isValid: true, status: 'active', mode: 'unrestricted', billing_mode: 'balance', billing: { type: 'wallet', balance: 3, balance_visible: true }, usage: { range: { requests: 1, actual_cost: 0.5 } } })
    })
    await w.find('form').trigger('submit')
    await flushPromises()
    expect(w.find('[data-testid=lookup-resale]').exists()).toBe(false)
    expect(w.get('[data-testid=lookup-remaining]').text()).toBe('$3.00')
    expect(w.text()).toContain('Account balance')
  })
})
