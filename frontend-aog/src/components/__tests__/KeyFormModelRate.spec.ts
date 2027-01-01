import { afterEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { i18n } from '@/i18n'
import KeyForm from '../KeyForm.vue'
import ChargeTable from '../ChargeTable.vue'
import type { ApiKey, Group, UsageLog } from '@/types'

const api = vi.hoisted(() => ({ list: vi.fn(), available: vi.fn(), rates: vi.fn(), create: vi.fn(), update: vi.fn() }))
vi.mock('@/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api')>()
  return {
    ...actual,
    keysApi: { list: api.list, create: api.create, update: api.update, remove: vi.fn() },
    groupsApi: { available: api.available, rates: api.rates }
  }
})
vi.mock('vue-router', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-router')>()
  return { ...actual, useRoute: () => ({ query: {} }), useRouter: () => ({ replace: vi.fn(), push: vi.fn() }) }
})

import KeysView from '@/views/app/KeysView.vue'

const askTier = { market_pricing: 'ask', market_ask_min: '0.0300', market_ask_max: '0.3000', market_ask_step: '0.0100', rate_multiplier: 1, platform: 'anthropic' }
const pro = { id: 9, name: 'Pro', ...askTier, model_rate_multipliers: {} } as unknown as Group
const max = { id: 10, name: 'Max', ...askTier, model_rate_multipliers: { 'claude-fable-*': 2.5 } } as unknown as Group
const ultra = { id: 11, name: 'Ultra', ...askTier, model_rate_multipliers: { 'claude-fable-*': 2.5, 'claude-opus-*': 1.5 } } as unknown as Group
/** An older server: no model_rate_multipliers at all. */
const legacy = { id: 12, name: 'Legacy', platform: 'anthropic', rate_multiplier: 0.8 } as Group

function key(over: Partial<ApiKey> = {}): ApiKey {
  return {
    id: 9, name: 'laptop', key: 'TEST_ONLY_' + 'AOG_KEY_9', group_id: 10, group: max, status: 'active', quota: 0, quota_used: 0, max_concurrency: 5,
    rate_limit_5h: 0, rate_limit_1d: 0, rate_limit_7d: 0, ip_whitelist: [], ip_blacklist: [], market_max_rate: '0.1000',
    ...over
  } as unknown as ApiKey
}

enableAutoUnmount(afterEach)

function options(w: ReturnType<typeof mount>): Record<string, string> {
  const out: Record<string, string> = {}
  for (const o of w.findAll('[data-testid=key-plan-option]')) {
    const r = o.find('[data-testid=key-plan-model-rate]')
    out[o.find('span.font-medium').text()] = r.exists() ? r.text() : ''
  }
  return out
}

describe('KeyForm model multiples', () => {
  it('each plan says its model multiples (EN), with one help line; none and unknown say nothing', () => {
    i18n.global.locale.value = 'en'
    const w = mount(KeyForm, { props: { groups: [pro, max, ultra, legacy], rates: {} }, global: { plugins: [i18n] } })
    // Pro (the first plan) is picked; a worked example appears only on the picked plan.
    expect(options(w)).toEqual({ Pro: '', Max: 'Fable models count ×2.5', Ultra: 'Fable models count ×2.5 · Opus models count ×1.5', Legacy: '' })
    expect(w.get('[data-testid=key-model-rate-help]').text()).toBe("Charge before discounts = standard price × matched price × model multiplier (the standard price comes from this site's price table). The matched price is the owner price of the account that serves the request. The usage details show the final charge.")
    expect(w.text()).not.toContain('1×')
  })

  it('ZH wording', () => {
    i18n.global.locale.value = 'zh'
    const w = mount(KeyForm, { props: { groups: [max], rates: {} }, global: { plugins: [i18n] } })
    // The picked plan's line carries the example from the 最高价 in the field (prefilled with the plan maximum).
    expect(w.get('[data-testid=key-plan-model-rate]').text()).toBe('Fable 按 2.5 倍计（例：30% → 75%）')
    expect(w.get('[data-testid=key-model-rate-help]').text()).toBe('折前金额 = 标准价 × 成交价 × 模型倍率（标准价按本站价格表计算）。成交价是实际用到的那个号的号主定价。最终扣费以用量明细为准。')
  })

  it('no help line when no plan has a multiple (or the server does not say)', () => {
    i18n.global.locale.value = 'en'
    const w = mount(KeyForm, { props: { groups: [pro, legacy], rates: {} }, global: { plugins: [i18n] } })
    expect(w.find('[data-testid=key-plan-model-rate]').exists()).toBe(false)
    expect(w.find('[data-testid=key-model-rate-help]').exists()).toBe(false)
  })

  it('the pre-discount example shows only while an owner-priced plan is picked', async () => {
    i18n.global.locale.value = 'en'
    const fixed = { id: 13, name: 'Fixed', platform: 'anthropic', rate_multiplier: 0.8, model_rate_multipliers: { 'claude-fable-*': 2.5 } } as unknown as Group
    const w = mount(KeyForm, { props: { groups: [fixed, max], rates: {} }, global: { plugins: [i18n] } })
    expect(w.find('[data-testid=key-model-rate-help]').exists()).toBe(false)
    await w.get('input[type=radio][value="10"]').setValue(true)
    expect(w.get('[data-testid=key-model-rate-help]').text()).toContain('Charge before discounts')
  })

  it("a key kept on a plan off the list shows that plan's multiples from the key's group", () => {
    i18n.global.locale.value = 'en'
    const w = mount(KeyForm, { props: { groups: [pro], rates: {}, initial: key() }, global: { plugins: [i18n] } })
    expect(options(w)).toEqual({ Max: 'Fable models count ×2.5 (e.g. 10% → 25%)', Pro: '' })
  })

  it('a key kept on an unsupported platform\'s plan (named neutrally) lists no multiples', () => {
    i18n.global.locale.value = 'en'
    const retired = { ...max, id: 40, name: 'Gemini', platform: 'gemini' } as unknown as Group
    const w = mount(KeyForm, { props: { groups: [pro], rates: {}, initial: key({ group_id: 40, group: retired }) }, global: { plugins: [i18n] } })
    expect(Object.values(options(w))).toEqual(['', ''])
    expect(w.find('[data-testid=key-model-rate-help]').exists()).toBe(false)
  })
})

describe('Keys list model multiples', () => {
  async function mountKeys(items: ApiKey[], groups: Group[] = [pro, max, ultra, legacy]) {
    api.list.mockResolvedValue({ items, page: 1, pages: 1, total: items.length })
    api.available.mockResolvedValue(groups)
    api.rates.mockResolvedValue({})
    setActivePinia(createPinia())
    i18n.global.locale.value = 'en'
    const w = mount(KeysView, { global: { plugins: [i18n], stubs: { RouterLink: true, Pager: true, ConnectPanel: true } } })
    await flushPromises()
    return w
  }
  const rowRate = (w: ReturnType<typeof mount>, i: number) => {
    const el = w.findAll('li')[i].find('[data-testid=key-model-rate]')
    return el.exists() ? el.text() : null
  }

  it("each row says its plan's multiples from the key's group; none and unknown say nothing", async () => {
    const w = await mountKeys([
      key(),
      key({ id: 2, group_id: 11, group: ultra }),
      key({ id: 3, group_id: 9, group: pro }),
      // The key's group lacks the field (older answer): the plan list's value for the same group.
      key({ id: 4, group_id: 10, group: { ...max, model_rate_multipliers: undefined } as unknown as Group }),
      // An explicit {} on the key's group is "none", even though the list says otherwise.
      key({ id: 5, group_id: 10, group: { ...max, model_rate_multipliers: {} } as unknown as Group }),
      // Neither says (older server): nothing.
      key({ id: 6, group_id: 12, group: legacy, market_max_rate: null }),
      // An embedded group that is not the bound one is ignored: the list's entry for group_id.
      key({ id: 7, group_id: 11, group: pro }),
      // No binding: no group at all.
      key({ id: 8, group_id: null, group: max })
    ])
    expect([0, 1, 2, 3, 4, 5, 6, 7].map((i) => rowRate(w, i))).toEqual(['Fable 2.5×', 'Fable 2.5× · Opus 1.5×', null, 'Fable 2.5×', null, null, 'Fable 2.5× · Opus 1.5×', null])
    // The whole row follows the bound group: name of Ultra on row 7, none on row 8.
    const names = w.findAll('[data-testid=key-group-name]').map((x) => x.text())
    expect(names[6]).toBe('Ultra')
    expect(names[7]).toBe('—')
    expect(w.findAll('li')[0].text()).toContain('· Fable 2.5×')
  })

  it("after an edit moves a key to another plan, the row shows the new plan's multiples", async () => {
    const w = await mountKeys([key({ group_id: 9, group: pro })])
    expect(rowRate(w, 0)).toBeNull()
    api.update.mockResolvedValue(key({ group_id: 11, group: ultra }))
    await w.findAll('button').find((b) => b.text() === 'Edit')!.trigger('click')
    await w.get('form input[type=radio][value="11"]').setValue(true)
    await w.find('form').trigger('submit')
    await flushPromises()
    expect(api.update.mock.calls[0][1]).toMatchObject({ group_id: 11 })
    expect(rowRate(w, 0)).toBe('Fable 2.5× · Opus 1.5×')

    api.update.mockResolvedValue(key({ group_id: 9, group: pro }))
    await w.findAll('button').find((b) => b.text() === 'Edit')!.trigger('click')
    await w.get('form input[type=radio][value="9"]').setValue(true)
    await w.find('form').trigger('submit')
    await flushPromises()
    expect(rowRate(w, 0)).toBeNull()
  })

  it('a created key without an embedded group falls back to the plan list', async () => {
    const w = await mountKeys([])
    api.create.mockResolvedValue(key({ id: 20, group: undefined }))
    api.list.mockRejectedValueOnce(new Error('offline'))
    await w.findAll('button').find((b) => b.text().includes('New key'))!.trigger('click')
    const form = w.findAll('form')[0]
    await form.get('input[type=radio][value="10"]').setValue(true)
    await form.get('[data-testid=key-cap-input]').setValue('0.1')
    await form.trigger('submit')
    await flushPromises()
    expect(api.create).toHaveBeenCalledWith(expect.objectContaining({ group_id: 10 }))
    expect(rowRate(w, 0)).toBe('Fable 2.5×')
  })
})

describe('ChargeTable model rate (EN)', () => {
  it('a Fable line itemises "Model multiplier ×2.5"; a 1× line has no model multiplier', async () => {
    i18n.global.locale.value = 'en'
    const base = {
      user_id: 1, api_key_id: 1, request_id: 'r', group_id: 10, subscription_id: null,
      input_tokens: 1000, output_tokens: 100, cache_creation_tokens: 0, cache_read_tokens: 0, cache_creation_5m_tokens: 0, cache_creation_1h_tokens: 0,
      input_cost: 0.003, output_cost: 0.0015, cache_creation_cost: 0, cache_creation_5m_cost: 0, cache_creation_1h_cost: 0, cache_read_cost: 0,
      total_cost: 0.0045, rate_multiplier: 0.1, market_pricing_mode: 'ask', billing_type: 0, stream: true, duration_ms: 1000, first_token_ms: 200,
      image_count: 0, image_size: null, user_agent: null, cache_ttl_overridden: false, created_at: new Date().toISOString()
    }
    const rows = [
      { ...base, id: 1, model: 'claude-fable-5', model_rate_multiplier: 2.5, actual_cost: 0.001125 },
      { ...base, id: 2, model: 'claude-opus-4-7', model_rate_multiplier: 1, actual_cost: 0.00045 }
    ] as unknown as UsageLog[]
    const w = mount(ChargeTable, { props: { rows }, global: { plugins: [i18n] } })
    const modelRate = () => w.findAll('dl > div').find((d) => d.find('dt').exists() && d.find('dt').text() === 'Model multiplier')
    await w.findAll('tbody tr')[0].trigger('click')
    expect(modelRate()?.find('dd').text()).toBe('×2.5')
    await w.findAll('tbody tr')[0].trigger('click')
    await w.findAll('tbody tr')[1].trigger('click')
    expect(modelRate()).toBeUndefined()
  })
})
