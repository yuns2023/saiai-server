/**
 * KeysView with the key form's defaults: a new key on an owner-priced plan is created with the plan maximum
 * as its 最高价 without typing (same body shape as before: a normalised decimal string), the edit form of an
 * existing key never sends a changed 最高价 by itself, and the user-discount note follows the signed-in user.
 */
import { afterEach, describe, expect, it, vi } from 'vitest'
import { type DOMWrapper, enableAutoUnmount, flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { i18n } from '@/i18n'
import { useAuthStore } from '@/stores/auth'
import type { ApiKey, Group, User } from '@/types'

const api = vi.hoisted(() => ({ list: vi.fn(), available: vi.fn(), rates: vi.fn(), create: vi.fn(), update: vi.fn(), settings: vi.fn() }))
vi.mock('@/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api')>()
  return {
    ...actual,
    authApi: { ...actual.authApi, publicSettings: api.settings },
    keysApi: { list: api.list, create: api.create, update: api.update, remove: vi.fn() },
    groupsApi: { available: api.available, rates: api.rates }
  }
})
vi.mock('vue-router', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-router')>()
  return { ...actual, useRoute: () => ({ query: {} }), useRouter: () => ({ replace: vi.fn(), push: vi.fn() }) }
})

import KeysView from '../KeysView.vue'

const max = {
  id: 12, name: 'Max', platform: 'anthropic', rate_multiplier: 1, market_pricing: 'ask', market_ask_min: '0.0300', market_ask_max: '0.3000',
  market_ask_step: '0.0100', model_rate_multipliers: { 'claude-fable-*': 2.5 }
} as unknown as Group

function key(over: Partial<ApiKey> = {}): ApiKey {
  return {
    id: 9, name: 'laptop', key: 'TEST_ONLY_' + 'AOG_KEY_9', group_id: 12, group: max, status: 'active', quota: 0, quota_used: 0, max_concurrency: 5,
    rate_limit_5h: 0, rate_limit_1d: 0, rate_limit_7d: 0, ip_whitelist: [], ip_blacklist: [], market_max_rate: '0.1000',
    ...over
  } as unknown as ApiKey
}

enableAutoUnmount(afterEach)

async function mountKeys(items: ApiKey[] = [], discount?: number) {
  api.list.mockReset().mockResolvedValue({ items, page: 1, pages: 1, total: items.length })
  api.available.mockReset().mockResolvedValue([max])
  api.rates.mockReset().mockResolvedValue({})
  api.create.mockReset().mockResolvedValue(key({ id: 30 }))
  api.update.mockReset().mockImplementation(async () => key())
  setActivePinia(createPinia())
  if (discount !== undefined) {
    useAuthStore().user = { id: 1, email: 'u@example.test', effective_level: { payg_discount_multiplier: discount } } as unknown as User
  }
  i18n.global.locale.value = 'zh'
  const w = mount(KeysView, { global: { plugins: [i18n], stubs: { RouterLink: true, Pager: true, ConnectPanel: true } } })
  await flushPromises()
  return w
}
async function openCreate(w: VueWrapper): Promise<DOMWrapper<Element>> {
  await w.findAll('button').find((b) => b.text().includes('新建 Key'))!.trigger('click')
  return w.findAll('form')[0]
}

describe('KeysView key form defaults', () => {
  it('creates with the plan maximum as the 最高价 without typing', async () => {
    const w = await mountKeys()
    const form = await openCreate(w)
    expect(form.find('[data-testid=key-cap-default-note]').exists()).toBe(false)
    await form.trigger('submit')
    await flushPromises()
    expect(api.create.mock.calls[0][0]).toStrictEqual({ name: '我的 Key', group_id: 12, market_max_rate: '0.3' })
  })

  it('editing a key sends no 最高价 unless the user changed it', async () => {
    const w = await mountKeys([key()])
    await w.findAll('button').find((b) => b.text() === '编辑')!.trigger('click')
    const form = w.findAll('form')[0]
    expect((form.get('[data-testid=key-cap-input]').element as HTMLInputElement).value).toBe('0.1')
    expect(form.find('[data-testid=key-cap-default-note]').exists()).toBe(false)
    await form.trigger('submit')
    await flushPromises()
    expect(api.update.mock.calls[0][1]).not.toHaveProperty('market_max_rate')
  })

  it('a list read that failed and is retried keeps the open form and its resale pick (no silent normal key)', async () => {
    api.list.mockReset()
    api.available.mockReset().mockResolvedValue([max])
    api.rates.mockReset().mockResolvedValue({})
    api.create.mockReset().mockResolvedValue(key({ id: 30 }))
    setActivePinia(createPinia())
    const { useAppStore } = await import('@/stores/app')
    useAppStore().settings = { key_resale_enabled: true } as never
    i18n.global.locale.value = 'zh'
    api.list.mockRejectedValueOnce({ status: 0, message: 'offline' })
    const w = mount(KeysView, { global: { plugins: [i18n], stubs: { RouterLink: true, Pager: true, ConnectPanel: true } } })
    await flushPromises()
    // Groups loaded, list failed: open the form and pick resale.
    const openBtn = w.findAll('button').find((b) => b.text().includes('新建 Key'))
    if (openBtn) await openBtn.trigger('click')
    let form = w.findAll('form')[0]
    await form.get('[data-testid=key-mode-resale]').setValue(true)
    await form.get('[data-testid=key-resale-input]').setValue('0.3')
    let resolveList!: (v: unknown) => void
    api.list.mockReturnValueOnce(new Promise((r) => (resolveList = r)))
    await w.findAll('button').find((b) => b.text() === '重试')!.trigger('click')
    expect(w.findAll('form')).toHaveLength(1)
    resolveList({ items: [], page: 1, pages: 1, total: 0 })
    await flushPromises()
    form = w.findAll('form')[0]
    expect((form.get('[data-testid=key-mode-resale]').element as HTMLInputElement).checked).toBe(true)
    expect((form.get('[data-testid=key-resale-input]').element as HTMLInputElement).value).toBe('0.3')
    await form.trigger('submit')
    await flushPromises()
    expect(api.create.mock.calls[0][0]).toMatchObject({ resale_rate: '0.3' })
  })

  it('the model example says it leaves the user discount out only when the user has one', async () => {
    for (const [discount, labelled] of [[0.9, true], [1, false], [undefined, false]] as const) {
      const w = await mountKeys([], discount)
      const form = await openCreate(w)
      expect(form.get('[data-testid=key-plan-model-rate]').text()).toBe(labelled ? 'Fable 按 2.5 倍计（例：30% → 75%，未计用户折扣）' : 'Fable 按 2.5 倍计（例：30% → 75%）')
      w.unmount()
    }
  })
})

describe('KeysView: independent review fixes', () => {
  function deferred<T>() {
    let resolve!: (v: T) => void
    let reject!: (e: unknown) => void
    const promise = new Promise<T>((r, j) => ((resolve = r), (reject = j)))
    return { promise, resolve, reject }
  }
  async function mountRaw(settings: Record<string, unknown> = { key_resale_enabled: true }) {
    setActivePinia(createPinia())
    const { useAppStore } = await import('@/stores/app')
    useAppStore().settings = settings as never
    i18n.global.locale.value = 'zh'
    const w = mount(KeysView, { global: { plugins: [i18n], stubs: { RouterLink: true, Pager: true, ConnectPanel: true } } })
    await flushPromises()
    return w
  }
  const retry = (w: VueWrapper) => w.findAll('button').find((b) => b.text() === '重试')!.trigger('click')
  const openNew = async (w: VueWrapper) => {
    const b = w.findAll('button').find((x) => x.text().includes('新建 Key'))
    if (b) await b.trigger('click')
    return w.findAll('form')[0]
  }
  function reset() {
    for (const f of Object.values(api)) f.mockReset()
    api.rates.mockResolvedValue({})
    api.create.mockResolvedValue(key({ id: 30 }))
  }

  it('the draft (resale pick included) survives a retry whose plan list comes back empty; creating waits for a plan', async () => {
    reset()
    api.available.mockResolvedValueOnce([max])
    api.list.mockRejectedValueOnce({ status: 0 })
    const w = await mountRaw()
    let form = await openNew(w)
    await form.get('[data-testid=key-name]').setValue('给小李')
    await form.get('[data-testid=key-cap-input]').setValue('0.2')
    await form.get('[data-testid=key-mode-resale]').setValue(true)
    await form.get('[data-testid=key-resale-input]').setValue('0.3')
    // Retry 1: still failing, and no plan offered right now.
    api.available.mockResolvedValueOnce([])
    api.list.mockRejectedValueOnce({ status: 0 })
    await retry(w)
    await flushPromises()
    form = w.findAll('form')[0]
    expect(form.get('[data-testid=key-plan-missing]').text()).toBe('当前没有可用的套餐。请联系站点管理员。')
    expect((form.get('button[type=submit]').element as HTMLButtonElement).disabled).toBe(true)
    // Retry 2: everything back.
    api.available.mockResolvedValueOnce([max])
    api.list.mockResolvedValueOnce({ items: [], page: 1, pages: 1, total: 0 })
    await retry(w)
    await flushPromises()
    form = w.findAll('form')[0]
    await form.trigger('submit')
    await flushPromises()
    expect(api.create.mock.calls[0][0]).toStrictEqual({ name: '给小李', group_id: 12, market_max_rate: '0.2', resale_rate: '0.3' })
  })

  it('after KEY_RESALE_DISABLED, resale stays held until a settings read succeeds and says on', async () => {
    reset()
    api.available.mockResolvedValue([max])
    api.list.mockResolvedValue({ items: [], page: 1, pages: 1, total: 0 })
    const w = await mountRaw()
    const form = await openNew(w)
    await form.get('[data-testid=key-mode-resale]').setValue(true)
    await form.get('[data-testid=key-resale-input]').setValue('0.3')
    api.create.mockRejectedValueOnce({ status: 403, reason: 'KEY_RESALE_DISABLED', message: 'x' })
    const read = deferred<unknown>()
    api.settings.mockReturnValueOnce(read.promise)
    await form.trigger('submit')
    await flushPromises()
    expect(w.get('[data-testid=key-resale-hold]').text()).toBe('正在重新确认本站是否开放转卖…')
    expect((w.get('form button[type=submit]').element as HTMLButtonElement).disabled).toBe(true)
    read.reject({ status: 0 })
    await flushPromises()
    expect(w.get('[data-testid=key-resale-hold]').text()).toContain('没能确认本站是否开放转卖')
    expect((w.get('form button[type=submit]').element as HTMLButtonElement).disabled).toBe(true)
    // Checking again succeeds and resale is on: the same request may go out again.
    api.settings.mockResolvedValueOnce({ key_resale_enabled: true })
    await w.get('[data-testid=key-resale-recheck]').trigger('click')
    await flushPromises()
    expect(w.find('[data-testid=key-resale-hold]').exists()).toBe(false)
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(api.create).toHaveBeenCalledTimes(2)
    expect(api.create.mock.calls[1][0]).toMatchObject({ resale_rate: '0.3' })
  })

  it('creating waits for the plan rates; a failed rates read says so with 重试; rates are kept even when the list read fails', async () => {
    reset()
    api.available.mockResolvedValue([max])
    api.list.mockResolvedValue({ items: [], page: 1, pages: 1, total: 0 })
    api.rates.mockReset().mockRejectedValueOnce({ status: 0 })
    const w = await mountRaw()
    const form = await openNew(w)
    expect(form.get('[data-testid=key-rates-state]').text()).toContain('没能读取你的套餐倍率')
    expect((form.get('button[type=submit]').element as HTMLButtonElement).disabled).toBe(true)
    api.rates.mockResolvedValueOnce({ 12: 0.9 })
    await form.get('[data-testid=key-rates-retry]').trigger('click')
    await flushPromises()
    expect(form.find('[data-testid=key-rates-state]').exists()).toBe(false)
    expect((form.get('button[type=submit]').element as HTMLButtonElement).disabled).toBe(false)

    reset()
    api.available.mockResolvedValue([max])
    api.list.mockRejectedValueOnce({ status: 0 })
    api.rates.mockReset().mockResolvedValueOnce({ 12: 0.9 })
    const w2 = await mountRaw()
    const form2 = await openNew(w2)
    expect(form2.find('[data-testid=key-rates-state]').exists()).toBe(false)
  })

  it('no plan offered: the reason 新建 Key is disabled is said', async () => {
    reset()
    api.available.mockResolvedValue([])
    api.list.mockResolvedValue({ items: [key()], page: 1, pages: 1, total: 1 })
    const w = await mountRaw()
    expect(w.get('[data-testid=keys-no-groups]').text()).toBe('当前没有可用的套餐。请联系站点管理员。')
    reset()
    api.available.mockResolvedValue([])
    api.list.mockResolvedValue({ items: [], page: 1, pages: 1, total: 0 })
    const empty = await mountRaw()
    expect(empty.get('[data-testid=keys-no-groups]').exists()).toBe(true)
  })
})

describe('KeysView: confirm-round fixes', () => {
  function deferred<T>() {
    let resolve!: (v: T) => void
    let reject!: (e: unknown) => void
    const promise = new Promise<T>((r, j) => ((resolve = r), (reject = j)))
    return { promise, resolve, reject }
  }
  const fixedPlan = { id: 4, name: 'Claude', platform: 'anthropic', rate_multiplier: 1 } as Group
  function reset() {
    for (const f of Object.values(api)) f.mockReset()
    api.rates.mockResolvedValue({})
    api.create.mockResolvedValue(key({ id: 30 }))
  }
  const mountView = () => mount(KeysView, { global: { plugins: [i18n], stubs: { RouterLink: true, Pager: true, ConnectPanel: true } } })
  const openNew = async (w: VueWrapper) => {
    await w.findAll('button').find((x) => x.text().includes('新建 Key'))!.trigger('click')
    return w.findAll('form')[0]
  }

  it('a KEY_RESALE_DISABLED hold lives in the store: leaving and re-entering the page does not bring resale back; a cancelled and reopened form says why and retries', async () => {
    reset()
    api.available.mockResolvedValue([max])
    api.list.mockResolvedValue({ items: [], page: 1, pages: 1, total: 0 })
    setActivePinia(createPinia())
    const { useAppStore } = await import('@/stores/app')
    const app = useAppStore()
    app.settings = { key_resale_enabled: true } as never
    i18n.global.locale.value = 'zh'
    const w = mountView()
    await flushPromises()
    let form = await openNew(w)
    await form.get('[data-testid=key-mode-resale]').setValue(true)
    await form.get('[data-testid=key-resale-input]').setValue('0.3')
    api.create.mockRejectedValueOnce({ status: 403, reason: 'KEY_RESALE_DISABLED', message: 'x' })
    const read = deferred<unknown>()
    api.settings.mockReturnValueOnce(read.promise)
    await form.trigger('submit')
    await flushPromises()
    expect(app.resaleHold).toBe('checking')
    // Leave the page and come back while the read is still running: the cached "on" is not adopted.
    w.unmount()
    const again = mountView()
    await flushPromises()
    form = await openNew(again)
    expect(form.find('[data-testid=key-mode]').exists()).toBe(false)
    expect(form.get('[data-testid=key-resale-hold]').text()).toBe('正在重新确认本站是否开放转卖…')
    read.reject({ status: 0 })
    await flushPromises()
    expect(app.resaleHold).toBe('failed')
    // Cancel and reopen: still says why, with 重试.
    await form.findAll('button').find((b) => b.text() === '取消')!.trigger('click')
    form = await openNew(again)
    expect(form.get('[data-testid=key-resale-hold]').text()).toContain('没能确认本站是否开放转卖')
    api.settings.mockResolvedValueOnce({ key_resale_enabled: true })
    await form.get('[data-testid=key-resale-recheck]').trigger('click')
    await flushPromises()
    expect(app.resaleHold).toBeNull()
    expect(form.find('[data-testid=key-mode]').exists()).toBe(true)
    again.unmount()
  })

  it('only the latest rates read stores its values and its state (older answers, early or late, are dropped)', async () => {
    reset()
    api.available.mockResolvedValue([fixedPlan, max])
    const a = deferred<Record<number, number>>()
    const b = deferred<Record<number, number>>()
    api.rates.mockReset().mockReturnValueOnce(a.promise).mockReturnValueOnce(b.promise)
    api.list.mockRejectedValueOnce({ status: 0 }).mockResolvedValue({ items: [], page: 1, pages: 1, total: 0 })
    setActivePinia(createPinia())
    i18n.global.locale.value = 'zh'
    const w = mountView()
    await flushPromises()
    // The list failed while rates A is still out; the form is opened, then 重试 starts rates B.
    const form = await openNew(w)
    await w.findAll('button').find((x) => x.text() === '重试')!.trigger('click')
    await flushPromises()
    // A answers first: dropped, creating still waits for B.
    a.resolve({ 4: 0.5 })
    await flushPromises()
    expect(form.get('[data-testid=key-rates-state]').text()).toBe('正在读取你的套餐倍率…')
    expect((form.get('button[type=submit]').element as HTMLButtonElement).disabled).toBe(true)
    b.resolve({ 4: 0.9 })
    await flushPromises()
    expect(form.find('[data-testid=key-rates-state]').exists()).toBe(false)
    expect(form.findAll('[data-testid=key-plan-price]')[0].text()).toBe('固定价：标准价的 0.9 倍')

    // Late order: B answers, then an older failure arrives and must not overwrite it.
    reset()
    api.available.mockResolvedValue([fixedPlan, max])
    const a2 = deferred<Record<number, number>>()
    const b2 = deferred<Record<number, number>>()
    api.rates.mockReset().mockReturnValueOnce(a2.promise).mockReturnValueOnce(b2.promise)
    api.list.mockRejectedValueOnce({ status: 0 }).mockResolvedValue({ items: [], page: 1, pages: 1, total: 0 })
    setActivePinia(createPinia())
    const w2 = mountView()
    await flushPromises()
    const form2 = await openNew(w2)
    await w2.findAll('button').find((x) => x.text() === '重试')!.trigger('click')
    b2.resolve({ 4: 0.9 })
    await flushPromises()
    a2.reject({ status: 0 })
    await flushPromises()
    expect(form2.find('[data-testid=key-rates-state]').exists()).toBe(false)
    expect(form2.findAll('[data-testid=key-plan-price]')[0].text()).toBe('固定价：标准价的 0.9 倍')
  })
})
