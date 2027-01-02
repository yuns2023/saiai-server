import { afterEach, describe, expect, it, vi } from 'vitest'
import { type DOMWrapper, enableAutoUnmount, flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { i18n } from '@/i18n'
import KeyForm, { type KeyFormValue } from '../KeyForm.vue'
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
import { useAppStore } from '@/stores/app'

const normal = { id: 2, name: 'Claude', platform: 'anthropic', rate_multiplier: 0.8 } as Group
const ask = { id: 7, name: 'T3-自由', platform: 'anthropic', rate_multiplier: 1, market_pricing: 'ask', market_ask_min: '0.2000', market_ask_max: '0.6000', market_ask_step: '0.0500' } as Group

function key(over: Partial<ApiKey> = {}): ApiKey {
  return {
    id: 9, name: 'laptop', key: 'TEST_ONLY_' + 'AOG_KEY_9', group_id: 7, group: ask, status: 'active', quota: 0, quota_used: 0, max_concurrency: 5,
    rate_limit_5h: 0, rate_limit_1d: 0, rate_limit_7d: 0, ip_whitelist: [], ip_blacklist: [], market_max_rate: '0.4000',
    ...over
  } as unknown as ApiKey
}

enableAutoUnmount(afterEach)

function mountForm(initial?: ApiKey, groups: Group[] = [normal, ask]) {
  i18n.global.locale.value = 'zh'
  return mount(KeyForm, { props: { groups, rates: { 7: 0.5 }, initial }, global: { plugins: [i18n] } })
}

describe('KeyForm 最高价 (free-price tiers)', () => {
  it('only an ask tier shows the 最高价 field, with the hint; the picker shows the range as percents of the list price, not a rate', async () => {
    const w = mountForm()
    expect(w.find('[data-testid=key-cap]').exists()).toBe(false)
    const options = w.findAll('[data-testid=key-plan-option]').map((o) => `${o.find('span.font-medium').text()} · ${o.get('[data-testid=key-plan-price]').text()}`)
    expect(options).toContain('T3-自由 · 号主定价：官方价的 20%–60%')
    expect(options).toContain('Claude · 固定价：标准价的 0.8 倍')
    await w.get('input[type=radio][value="7"]').setValue(true)
    expect(w.get('[data-testid=key-cap]').text()).toContain('只匹配不高于此价的号，按实际成交价扣费。')
    // The plan line already says the range: no second range line under the field.
    expect(w.find('[data-testid=key-cap-range]').exists()).toBe(false)
  })

  it('is required and not below the tier minimum; the value is sent as a normalised string', async () => {
    const w = mountForm()
    await w.find('[data-testid=key-name]').setValue('k')
    await w.get('input[type=radio][value="7"]').setValue(true)
    // Prefilled with the plan maximum; cleared by the user, the reason is said at once and the save is blocked.
    await w.get('[data-testid=key-cap-input]').setValue('')
    expect(w.get('[data-testid=key-cap-error]').text()).toBe('请填写最高价。')
    await w.find('form').trigger('submit')
    expect(w.emitted('submit')).toBeUndefined()
    await w.get('[data-testid=key-cap-input]').setValue('0.15')
    expect(w.get('[data-testid=key-cap-error]').text()).toBe('最高价不能低于这个套餐的最低价 0.20。')
    await w.get('[data-testid=key-cap-input]').setValue('0.12345')
    expect(w.get('[data-testid=key-cap-error]').text()).toBe('最高价最多 4 位小数。')
    // Above the tier maximum and off the grid are fine.
    await w.get('[data-testid=key-cap-input]').setValue('0.9900')
    await w.find('form').trigger('submit')
    const [value] = w.emitted('submit')![0] as [KeyFormValue]
    expect(value.market_max_rate).toBe('0.99')
  })

  it('other groups never carry a 最高价 (null: not sent)', async () => {
    const w = mountForm(key({ group_id: 2, group: normal }))
    await w.find('form').trigger('submit')
    const [value] = w.emitted('submit')![0] as [KeyFormValue]
    expect(value.market_max_rate).toBeNull()
  })

  it('editing a key on an ask tier starts from its stored 最高价', () => {
    const w = mountForm(key())
    expect((w.get('[data-testid=key-cap-input]').element as HTMLInputElement).value).toBe('0.4')
  })

  it('a stored 最高价 below a raised tier minimum is flagged at once and blocks the save (even a rename)', async () => {
    const w = mountForm(key({ market_max_rate: '0.1500' }))
    expect(w.get('[data-testid=key-cap-error]').text()).toBe('最高价不能低于这个套餐的最低价 0.20。')
    await w.find('[data-testid=key-name]').setValue('renamed')
    await w.find('form').trigger('submit')
    expect(w.emitted('submit')).toBeUndefined()
  })

  it('supports ask-tier 最高价 prefill, validation, and submission for openai, antigravity, and grok plans', async () => {
    const codexAsk = { id: 17, name: 'Codex 自由价', platform: 'openai', rate_multiplier: 1, market_pricing: 'ask', market_ask_min: '0.1000', market_ask_max: '0.4000', market_ask_step: '0.0200' } as Group
    const agyAsk = { id: 18, name: 'AGY 自由价', platform: 'antigravity', rate_multiplier: 1, market_pricing: 'ask', market_ask_min: '0.1500', market_ask_max: '0.5000', market_ask_step: '0.0500' } as Group
    const grokAsk = { id: 19, name: 'Grok 自由价', platform: 'grok', rate_multiplier: 1, market_pricing: 'ask', market_ask_min: '0.2000', market_ask_max: '0.7000', market_ask_step: '0.0500' } as Group

    const w = mount(KeyForm, {
      props: {
        groups: [normal, codexAsk, agyAsk, grokAsk],
        rates: {},
        platformVisibility: { antigravity: true, grok: true }
      },
      global: { plugins: [i18n] }
    })

    // Switching to Codex platform selects its ask tier, prefills max 0.4, and validates min 0.10
    await w.get('[data-testid=key-plan-platform-openai]').trigger('click')
    expect((w.get('[data-testid=key-cap-input]').element as HTMLInputElement).value).toBe('0.4')
    await w.get('[data-testid=key-cap-input]').setValue('0.05')
    expect(w.get('[data-testid=key-cap-error]').text()).toBe('最高价不能低于这个套餐的最低价 0.10。')

    // Switching to Grok platform updates validation bounds and submits cleanly
    await w.get('[data-testid=key-plan-platform-grok]').trigger('click')
    await w.get('[data-testid=key-cap-input]').setValue('0.55')
    await w.find('form').trigger('submit')
    const [value] = w.emitted('submit')![0] as [KeyFormValue]
    expect(value.group_id).toBe(19)
    expect(value.market_max_rate).toBe('0.55')
  })
})

/** Disable / Enable and Delete live in the key row's More menu: open it, then pick the item. */
async function menuItem(w: VueWrapper, label: string | RegExp): Promise<DOMWrapper<Element>> {
  await w.get('button[aria-haspopup=menu]').trigger('click')
  const item = w.findAll('[role=menuitem]').find((b) => (typeof label === 'string' ? b.text() === label : label.test(b.text())))
  if (!item) throw new Error(`no menu item ${label}`)
  return item
}

describe('KeysView 最高价 presence on save', () => {
  async function mountKeys(items: ApiKey[]) {
    api.list.mockResolvedValue({ items, page: 1, pages: 1, total: items.length })
    api.available.mockResolvedValue([normal, ask])
    api.rates.mockResolvedValue({})
    setActivePinia(createPinia())
    i18n.global.locale.value = 'zh'
    const w = mount(KeysView, { global: { plugins: [i18n], stubs: { RouterLink: true, Pager: true, ConnectPanel: true } } })
    await flushPromises()
    return w
  }

  it('lists the 最高价 of a key on an ask tier (or that it has none)', async () => {
    const w = await mountKeys([key(), key({ id: 10, market_max_rate: null }), key({ id: 11, group_id: 2, group: normal })])
    expect(w.findAll('[data-testid=key-group-rate]').map((x) => x.text())).toEqual(['号主定价：官方价的 20%–60%', '号主定价：官方价的 20%–60%', '×0.8'])
    expect(w.findAll('[data-testid=key-cap-shown]').map((x) => x.text())).toEqual(['最高价：官方价的 40%', '未设最高价'])
  })

  it('create sends market_max_rate; an unchanged cap is omitted on update (keep), a changed one is sent', async () => {
    const w = await mountKeys([key()])
    api.update.mockResolvedValue(key())
    await w.findAll('button').find((b) => b.text() === '编辑')!.trigger('click')
    await w.find('form').trigger('submit')
    await flushPromises()
    expect(api.update).toHaveBeenCalledTimes(1)
    expect(api.update.mock.calls[0][1]).not.toHaveProperty('market_max_rate')

    await w.findAll('button').find((b) => b.text() === '编辑')!.trigger('click')
    await w.get('[data-testid=key-cap-input]').setValue('0.5')
    await w.find('form').trigger('submit')
    await flushPromises()
    expect(api.update.mock.calls[1][1]).toMatchObject({ market_max_rate: '0.5' })

    // A key moved away from the ask tier: the stored cap is kept (omitted), never cleared by accident.
    await w.findAll('button').find((b) => b.text() === '编辑')!.trigger('click')
    await w.get('form input[type=radio][value="2"]').setValue(true)
    await w.find('form').trigger('submit')
    await flushPromises()
    expect(api.update.mock.calls[2][1]).toMatchObject({ group_id: 2 })
    expect(api.update.mock.calls[2][1]).not.toHaveProperty('market_max_rate')

    api.create.mockResolvedValue(key({ id: 20 }))
    await w.findAll('button').find((b) => b.text().includes('新建 Key'))!.trigger('click')
    const form = w.findAll('form')[0]
    await form.find('[data-testid=key-name]').setValue('new')
    await form.get('input[type=radio][value="7"]').setValue(true)
    await form.get('[data-testid=key-cap-input]').setValue('0.3')
    await form.trigger('submit')
    await flushPromises()
    expect(api.create).toHaveBeenCalledWith(expect.objectContaining({ group_id: 7, market_max_rate: '0.3' }))
  })

  it('a 最高价 below the tier minimum is flagged in the list; a refused status change gets the plain text', async () => {
    const w = await mountKeys([key({ market_max_rate: '0.1500' })])
    expect(w.get('[data-testid=key-cap-shown]').text()).toBe('最高价（官方价的 15%）低于本套餐最低定价（官方价的 20%），请调高')
    const notify = vi.spyOn(useAppStore(), 'notify')
    api.update.mockRejectedValueOnce({ status: 400, reason: 'MARKET_CAP_BELOW_MIN', message: 'x', metadata: { min: '0.2000' } })
    await (await menuItem(w, '停用')).trigger('click')
    await flushPromises()
    expect(notify).toHaveBeenLastCalledWith('error', '最高价不能低于这个套餐的最低价 0.20。')
  })

  it('a key object replaced while the form is open (status toggle) never makes an untouched 最高价 be written back', async () => {
    const w = await mountKeys([key({ market_max_rate: '0.8000' })])
    await w.findAll('button').find((b) => b.text() === '编辑')!.trigger('click')
    // Another session lowered the cap to 0.30; the toggle answer brings that key object into the list.
    api.update.mockResolvedValueOnce(key({ market_max_rate: '0.3000', status: 'inactive' }))
    await (await menuItem(w, '停用')).trigger('click')
    await flushPromises()
    api.update.mockResolvedValueOnce(key({ market_max_rate: '0.3000', name: 'renamed' }))
    await w.find('form [data-testid=key-name]').setValue('renamed')
    await w.find('form').trigger('submit')
    await flushPromises()
    const body = api.update.mock.calls[api.update.mock.calls.length - 1][1]
    expect(body).toMatchObject({ name: 'renamed' })
    expect(body).not.toHaveProperty('market_max_rate')
  })

  it('maps MARKET_CAP_REQUIRED / MARKET_CAP_BELOW_MIN (with metadata.min) / MARKET_CAP_INVALID to plain texts', async () => {
    const w = await mountKeys([key()])
    const notify = vi.spyOn(useAppStore(), 'notify')
    for (const [err, text] of [
      [{ status: 400, reason: 'MARKET_CAP_BELOW_MIN', message: 'x', metadata: { min: '0.2500' } }, '最高价不能低于这个套餐的最低价 0.25。'],
      [{ status: 400, reason: 'MARKET_CAP_REQUIRED', message: 'x' }, '这个套餐需要最高价，请先填写。'],
      [{ status: 400, reason: 'MARKET_CAP_INVALID', message: 'x' }, '最高价格式不对：请输入大于 0、最多 4 位小数的数字。']
    ] as const) {
      api.update.mockRejectedValueOnce(err)
      if (!w.find('form').exists()) await w.findAll('button').find((b) => b.text() === '编辑')!.trigger('click')
      await w.get('[data-testid=key-cap-input]').setValue('0.3')
      await w.find('form').trigger('submit')
      await flushPromises()
      expect(notify).toHaveBeenLastCalledWith('error', text)
    }
  })

  it('renders and edits ask-tier max price on Codex, Antigravity, and Grok keys in KeysView', async () => {
    const codexAsk = { id: 17, name: 'Codex 自由价', platform: 'openai', rate_multiplier: 1, market_pricing: 'ask', market_ask_min: '0.1000', market_ask_max: '0.4000', market_ask_step: '0.0200' } as Group
    const agyAsk = { id: 18, name: 'AGY 自由价', platform: 'antigravity', rate_multiplier: 1, market_pricing: 'ask', market_ask_min: '0.1500', market_ask_max: '0.5000', market_ask_step: '0.0500' } as Group
    const grokAsk = { id: 19, name: 'Grok 自由价', platform: 'grok', rate_multiplier: 1, market_pricing: 'ask', market_ask_min: '0.2000', market_ask_max: '0.7000', market_ask_step: '0.0500' } as Group
    const items = [
      key({ id: 31, group_id: 17, group: codexAsk, market_max_rate: '0.3000' }),
      key({ id: 32, group_id: 18, group: agyAsk, market_max_rate: '0.2500' }),
      key({ id: 33, group_id: 19, group: grokAsk, market_max_rate: '0.6000' })
    ]
    api.list.mockResolvedValue({ items, page: 1, pages: 1, total: items.length })
    api.available.mockResolvedValue([codexAsk, agyAsk, grokAsk])
    api.rates.mockResolvedValue({})
    setActivePinia(createPinia())
    const appStore = useAppStore()
    appStore.settings = { antigravity_user_visible_enabled: true, grok_user_visible_enabled: true } as NonNullable<typeof appStore.settings>
    i18n.global.locale.value = 'zh'
    const w = mount(KeysView, { global: { plugins: [i18n], stubs: { RouterLink: true, Pager: true, ConnectPanel: true } } })
    await flushPromises()

    expect(w.findAll('[data-testid=key-group-rate]').map((x) => x.text())).toEqual([
      '号主定价：官方价的 10%–40%',
      '号主定价：官方价的 15%–50%',
      '号主定价：官方价的 20%–70%'
    ])
    expect(w.findAll('[data-testid=key-cap-shown]').map((x) => x.text())).toEqual([
      '最高价：官方价的 30%',
      '最高价：官方价的 25%',
      '最高价：官方价的 60%'
    ])

    api.update.mockResolvedValue(items[2])
    await w.findAll('button').filter((b) => b.text() === '编辑')[2].trigger('click')
    await w.get('[data-testid=key-cap-input]').setValue('0.50')
    await w.find('form').trigger('submit')
    await flushPromises()
    expect(api.update).toHaveBeenCalledWith(33, expect.objectContaining({ group_id: 19, market_max_rate: '0.5' }))
  })
})

describe('ChargeTable ask lines', () => {
  function row(over: Partial<UsageLog>): UsageLog {
    return {
      id: 1, user_id: 1, api_key_id: 1, request_id: 'r', model: 'm', group_id: 1, subscription_id: null,
      input_tokens: 1000, output_tokens: 100, cache_creation_tokens: 0, cache_read_tokens: 0,
      cache_creation_5m_tokens: 0, cache_creation_1h_tokens: 0,
      input_cost: 0.003, output_cost: 0.0015, cache_creation_cost: 0, cache_creation_5m_cost: 0, cache_creation_1h_cost: 0, cache_read_cost: 0,
      total_cost: 0.0045, actual_cost: 0.0036, rate_multiplier: 0.8, billing_type: 0, stream: true,
      duration_ms: 1000, first_token_ms: 200, image_count: 0, image_size: null, user_agent: null,
      cache_ttl_overridden: false, created_at: new Date().toISOString(),
      ...over
    } as UsageLog
  }

  it('an ask line shows the 成交价 with 4 decimals; other lines keep the usual rate', async () => {
    i18n.global.locale.value = 'zh'
    const w = mount(ChargeTable, { props: { rows: [row({ id: 1, rate_multiplier: 0.35, market_pricing_mode: 'ask' }), row({ id: 2, rate_multiplier: 0.8, market_pricing_mode: 'fixed' }), row({ id: 3 })] }, global: { plugins: [i18n] } })
    expect(w.findAll('[data-testid=charge-rate]').map((c) => c.text())).toEqual(['成交价×0.3500', '×0.8', '×0.8'])
    await w.findAll('tbody tr')[0].trigger('click')
    const hit = w.findAll('dl > div').find((d) => d.find('dt').exists() && d.find('dt').text() === '成交价')
    expect(hit?.find('dd').text()).toBe('×0.3500')
    expect(w.text()).not.toContain('计费倍率')
  })
})
