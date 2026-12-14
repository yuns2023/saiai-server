import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { i18n } from '@/i18n'
import type { StatusResult } from '@/api/status'
import type { ApiKey, Group } from '@/types'

const status = vi.hoisted(() => ({ fetch: vi.fn() }))
vi.mock('@/api/status', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api/status')>()
  return { ...actual, fetchStatus: status.fetch }
})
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

import KeyForm from '../KeyForm.vue'
import KeysView from '@/views/app/KeysView.vue'

const range = { market_pricing: 'ask', market_ask_min: '0.0300', market_ask_max: '0.3000', market_ask_step: '0.0100' }
const fixed = { id: 2, name: 'Claude', platform: 'anthropic', rate_multiplier: 0.8 } as Group
const askA = { id: 7, name: 'Max', platform: 'anthropic', rate_multiplier: 1, ...range } as Group
const askB = { id: 8, name: 'Max 2', platform: 'anthropic', rate_multiplier: 1, ...range } as Group

const NOW = new Date('2026-12-09T08:00:00Z')
const ladderA = [
  { max_rate: '0.0300', state: 'none' },
  { max_rate: '0.1000', state: 'tight' },
  { max_rate: '0.1500', state: 'tight' },
  { max_rate: '0.2000', state: 'ample' },
  { max_rate: '0.3000', state: 'ample' }
] as const
const ladderB = [
  { max_rate: '0.0300', state: 'none' },
  { max_rate: '0.3000', state: 'none' }
] as const

function okResult(over: Record<string, unknown> = {}): StatusResult {
  return {
    kind: 'ok',
    data: {
      generated_at: '2026-12-09T07:59:30Z',
      maintenance: { active: false, message: '' },
      notice: null,
      // Both plans are named "Max" on the status page: the form matches on the group id.
      tiers: [
        { id: 7, name: 'Max', state: 'available', price_steps: [...ladderA] },
        { id: 8, name: 'Max', state: 'busy', price_steps: [...ladderB] }
      ],
      ...over
    }
  } as StatusResult
}

function deferred<T>() {
  let resolve!: (v: T) => void
  const promise = new Promise<T>((r) => (resolve = r))
  return { promise, resolve }
}

enableAutoUnmount(afterEach)

function mountForm(groups: Group[] = [fixed, askA, askB], initial?: ApiKey) {
  return mount(KeyForm, { props: { groups, rates: {}, initial }, global: { plugins: [i18n] } })
}

const line = (w: ReturnType<typeof mountForm>) => w.get('[data-testid=key-cap-supply-line]').text()

async function pick(w: ReturnType<typeof mountForm>, id: number) {
  await w.get(`input[type=radio][value="${id}"]`).setValue(true)
}

async function typeCap(w: ReturnType<typeof mountForm>, v: string) {
  await w.get('[data-testid=key-cap-input]').setValue(v)
}

describe('KeyForm: what this 最高价 finds now', () => {
  beforeEach(() => {
    i18n.global.locale.value = 'zh'
    status.fetch.mockReset()
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout', 'setInterval', 'clearInterval', 'Date'] })
    vi.setSystemTime(NOW)
  })
  afterEach(() => {
    vi.useRealTimers()
  })

  it('a cap on a step, between equal steps, between different steps, and above the plan max', async () => {
    status.fetch.mockResolvedValue(okResult())
    const w = mountForm()
    await flushPromises()
    await pick(w, 7)
    // A new key starts at the plan maximum (30%): the highest step.
    expect(line(w)).toBe('按这个最高价，现在：充足')
    expect(w.get('[data-testid=key-cap-supply-note]').text()).toBe('按普通新设备估算；个别模型另有限制。')
    await typeCap(w, '0.15')
    expect(line(w)).toBe('按这个最高价，现在：空位少')
    await typeCap(w, '0.12')
    expect(line(w)).toBe('按这个最高价，现在：空位少')
    await typeCap(w, '0.17')
    expect(line(w)).toBe('按 15% 档参考，现在：空位少')
    await typeCap(w, '0.03')
    expect(line(w)).toBe('按这个最高价，现在：没有空号')
    // Between a "none" step and a "tight" one: the cheaper step's 没有空号 is named as that step's.
    await typeCap(w, '0.05')
    expect(line(w)).toBe('按 3% 档参考，现在：没有空号；更高的最高价可能有。')
    await typeCap(w, '0.035')
    expect(line(w)).toBe('按 3% 档参考，现在：没有空号；更高的最高价可能有。')
    await typeCap(w, '0.9')
    expect(line(w)).toBe('按这个最高价，现在：充足')
    // Typing never reads again.
    expect(status.fetch).toHaveBeenCalledTimes(1)
  })

  it('empty, invalid and below-minimum input say "—"', async () => {
    status.fetch.mockResolvedValue(okResult())
    const w = mountForm()
    await flushPromises()
    await pick(w, 7)
    for (const v of ['', 'abc', '0.12345', '0.02']) {
      await typeCap(w, v)
      expect(line(w), v).toBe('按这个最高价，现在：—')
    }
  })

  it('the line is described by the input', async () => {
    status.fetch.mockResolvedValue(okResult())
    const w = mountForm()
    await flushPromises()
    await pick(w, 7)
    const ids = (w.get('[data-testid=key-cap-input]').attributes('aria-describedby') ?? '').split(' ')
    expect(ids).toContain(w.get('[data-testid=key-cap-supply]').attributes('id'))
  })

  it('changing plan recomputes from memory, matched on the group id', async () => {
    status.fetch.mockResolvedValue(okResult())
    const w = mountForm()
    await flushPromises()
    await pick(w, 7)
    await typeCap(w, '0.2')
    expect(line(w)).toBe('按这个最高价，现在：充足')
    await pick(w, 8)
    await typeCap(w, '0.2')
    expect(line(w)).toBe('按这个最高价，现在：没有空号')
    expect(status.fetch).toHaveBeenCalledTimes(1)
  })

  it('a read still out when the plan changes is not used: "—" until the next regular read', async () => {
    const d = deferred<StatusResult>()
    status.fetch.mockReturnValueOnce(d.promise)
    const w = mountForm()
    await pick(w, 7)
    expect(line(w)).toBe('按这个最高价，现在：—')
    await pick(w, 8)
    d.resolve(okResult())
    await flushPromises()
    expect(line(w)).toBe('按这个最高价，现在：—')
    // The next regular read (60 s later) is used.
    status.fetch.mockResolvedValueOnce(okResult())
    await vi.advanceTimersByTimeAsync(60_000)
    await flushPromises()
    await typeCap(w, '0.2')
    expect(line(w)).toBe('按这个最高价，现在：没有空号')
  })

  it('an answer received before the plan change is recomputed for the new plan', async () => {
    status.fetch.mockResolvedValueOnce(okResult())
    const w = mountForm()
    await flushPromises()
    await pick(w, 8)
    await typeCap(w, '0.2')
    expect(line(w)).toBe('按这个最高价，现在：没有空号')
    await pick(w, 7)
    await typeCap(w, '0.2')
    expect(line(w)).toBe('按这个最高价，现在：充足')
    expect(status.fetch).toHaveBeenCalledTimes(1)
  })

  it('a held answer turns "—" exactly at its expiry', async () => {
    // Sampled 07:59:30, now 08:00:00: it expires at 08:04:30.
    status.fetch.mockResolvedValue(okResult())
    const w = mountForm()
    await flushPromises()
    await pick(w, 7)
    expect(line(w)).toBe('按这个最高价，现在：充足')
    // Hidden for the whole period: no refresh read refreshes the sample.
    Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => 'hidden' })
    try {
      await vi.advanceTimersByTimeAsync(4 * 60_000 + 29_000)
      expect(line(w)).toBe('按这个最高价，现在：充足')
      await vi.advanceTimersByTimeAsync(1_002)
      expect(line(w)).toBe('按这个最高价，现在：—')
    } finally {
      Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => 'visible' })
    }
  })

  it('reads again only when the answer expires (60 s), and shows the newer answer', async () => {
    status.fetch.mockResolvedValueOnce(okResult())
    const w = mountForm()
    await flushPromises()
    await pick(w, 7)
    expect(line(w)).toBe('按这个最高价，现在：充足')
    // Expiry: the next read, which answers with the plan now closed.
    const closed = okResult({ tiers: [{ id: 7, name: 'Max', state: 'busy', price_steps: [...ladderB] }] })
    status.fetch.mockResolvedValueOnce(closed)
    await vi.advanceTimersByTimeAsync(60_000)
    await flushPromises()
    expect(status.fetch).toHaveBeenCalledTimes(2)
    expect(line(w)).toBe('按这个最高价，现在：没有空号')
  })

  it('a stale answer, a 404, a failed read: "—"; maintenance says maintenance', async () => {
    status.fetch.mockResolvedValueOnce(okResult({ generated_at: '2026-12-09T07:50:00Z' }))
    let w = mountForm()
    await flushPromises()
    await pick(w, 7)
    expect(line(w)).toBe('按这个最高价，现在：—')
    w.unmount()

    for (const res of [{ kind: 'disabled' }, { kind: 'error' }] as StatusResult[]) {
      status.fetch.mockResolvedValueOnce(res)
      w = mountForm()
      await flushPromises()
      await pick(w, 7)
      expect(line(w)).toBe('按这个最高价，现在：—')
      w.unmount()
    }

    status.fetch.mockResolvedValueOnce(okResult({ maintenance: { active: true, message: '' }, tiers: [{ id: 7, name: 'Max', state: 'closed' }] }))
    w = mountForm()
    await flushPromises()
    await pick(w, 7)
    expect(line(w)).toBe('按这个最高价，现在：正在维护')
  })

  it('a ladder of another price range (one side not yet updated) says "—"', async () => {
    status.fetch.mockResolvedValue(okResult())
    const raised = { ...askA, market_ask_max: '0.4000' } as Group
    const w = mountForm([fixed, raised, askB])
    await flushPromises()
    await pick(w, 7)
    await typeCap(w, '0.4')
    expect(line(w)).toBe('按这个最高价，现在：—')
    await typeCap(w, '0.15')
    expect(line(w)).toBe('按这个最高价，现在：—')
  })

  it('a plan the page does not list says "—"', async () => {
    status.fetch.mockResolvedValue(okResult({ tiers: [{ id: 99, name: 'Max', state: 'available', price_steps: [...ladderA] }] }))
    const w = mountForm()
    await flushPromises()
    await pick(w, 7)
    expect(line(w)).toBe('按这个最高价，现在：—')
  })

  it('a fixed-price plan has no 最高价 and no line; a form without free-price plans never reads', async () => {
    status.fetch.mockResolvedValue(okResult())
    let w = mountForm()
    await pick(w, 2)
    expect(w.find('[data-testid=key-cap-supply]').exists()).toBe(false)
    w.unmount()
    status.fetch.mockClear()
    w = mountForm([fixed])
    await flushPromises()
    expect(status.fetch).not.toHaveBeenCalled()
  })

  it('a failed read never blocks the submit', async () => {
    status.fetch.mockResolvedValue({ kind: 'error' })
    const w = mountForm()
    await flushPromises()
    await pick(w, 7)
    await w.find('form').trigger('submit')
    expect(w.emitted('submit')).toHaveLength(1)
  })

  it('English', async () => {
    i18n.global.locale.value = 'en'
    status.fetch.mockResolvedValue(okResult())
    const w = mountForm()
    await flushPromises()
    await pick(w, 7)
    expect(line(w)).toBe('At this max price, now: plenty of room')
    await typeCap(w, '0.17')
    expect(line(w)).toBe('Based on the 15% step, now: little room')
    await typeCap(w, '0.03')
    expect(line(w)).toBe('At this max price, now: no account available')
    await typeCap(w, '')
    expect(line(w)).toBe('At this max price, now: —')
    expect(w.get('[data-testid=key-cap-supply-note]').text()).toBe('Estimated for an ordinary new device; some models have their own limits.')
  })
})

describe('KeysView: the line in create and edit, never blocking a save', () => {
  const key = (over: Partial<ApiKey> = {}) =>
    ({
      id: 9, name: 'laptop', key: 'TEST_ONLY_' + 'AOG_KEY_9', group_id: 7, group: askA, status: 'active', quota: 0, quota_used: 0, max_concurrency: 5,
      rate_limit_5h: 0, rate_limit_1d: 0, rate_limit_7d: 0, ip_whitelist: [], ip_blacklist: [], market_max_rate: '0.1500', ...over
    }) as unknown as ApiKey

  beforeEach(() => {
    i18n.global.locale.value = 'zh'
    status.fetch.mockReset()
  })

  it('edit shows the stored cap\'s line; create works while the status read fails', async () => {
    api.list.mockResolvedValue({ items: [key()], page: 1, pages: 1, total: 1 })
    api.available.mockResolvedValue([fixed, askA, askB])
    api.rates.mockResolvedValue({})
    setActivePinia(createPinia())
    vi.useFakeTimers({ toFake: ['Date'] })
    vi.setSystemTime(NOW)
    status.fetch.mockResolvedValueOnce(okResult())
    const w = mount(KeysView, { global: { plugins: [i18n], stubs: { RouterLink: true, Pager: true, ConnectPanel: true } } })
    await flushPromises()

    await w.findAll('button').find((b) => b.text() === '编辑')!.trigger('click')
    await flushPromises()
    expect(w.get('[data-testid=key-cap-supply-line]').text()).toBe('按这个最高价，现在：空位少')
    api.update.mockResolvedValue(key())
    await w.find('form').trigger('submit')
    await flushPromises()
    expect(api.update).toHaveBeenCalledTimes(1)

    status.fetch.mockResolvedValueOnce({ kind: 'error' })
    api.create.mockResolvedValue(key({ id: 20 }))
    await w.findAll('button').find((b) => b.text().includes('新建 Key'))!.trigger('click')
    const form = w.findAll('form')[0]
    await form.get('input[type=radio][value="7"]').setValue(true)
    await flushPromises()
    expect(form.get('[data-testid=key-cap-supply-line]').text()).toBe('按这个最高价，现在：—')
    await form.trigger('submit')
    await flushPromises()
    expect(api.create).toHaveBeenCalledWith(expect.objectContaining({ group_id: 7, market_max_rate: '0.3' }))
    vi.useRealTimers()
  })
})

describe('KeysView: a late save answer only closes its own form', () => {
  const key = (id: number, name: string) =>
    ({
      id, name, key: 'TEST_ONLY_' + 'AOG_KEY_' + id, group_id: 2, group: fixed, status: 'active', quota: 0, quota_used: 0, max_concurrency: 5,
      rate_limit_5h: 0, rate_limit_1d: 0, rate_limit_7d: 0, ip_whitelist: [], ip_blacklist: [], market_max_rate: null
    }) as unknown as ApiKey

  async function mountKeys() {
    api.list.mockResolvedValue({ items: [key(1, 'alpha'), key(2, 'beta')], page: 1, pages: 1, total: 2 })
    api.available.mockResolvedValue([fixed])
    api.rates.mockResolvedValue({})
    setActivePinia(createPinia())
    i18n.global.locale.value = 'zh'
    const w = mount(KeysView, { global: { plugins: [i18n], stubs: { RouterLink: true, Pager: true, ConnectPanel: true } } })
    await flushPromises()
    return w
  }
  const editButtons = (w: Awaited<ReturnType<typeof mountKeys>>) => w.findAll('button').filter((b) => b.text() === '编辑')

  it('save A, open B: A\'s answer leaves B open', async () => {
    const w = await mountKeys()
    const d = deferred<ApiKey>()
    api.update.mockReturnValueOnce(d.promise)
    await editButtons(w)[0].trigger('click')
    await w.find('form').trigger('submit')
    await editButtons(w)[1].trigger('click')
    expect(w.find('form [data-testid=key-name]').element).toHaveProperty('value', 'beta')
    d.resolve(key(1, 'alpha'))
    await flushPromises()
    expect(w.find('form').exists()).toBe(true)
    expect(w.find('form [data-testid=key-name]').element).toHaveProperty('value', 'beta')
  })

  it('save A, close and reopen A: the old answer leaves the reopened form open', async () => {
    const w = await mountKeys()
    const d = deferred<ApiKey>()
    api.update.mockReturnValueOnce(d.promise)
    await editButtons(w)[0].trigger('click')
    await w.find('form').trigger('submit')
    await editButtons(w)[0].trigger('click')
    expect(w.find('form').exists()).toBe(false)
    await editButtons(w)[0].trigger('click')
    d.resolve(key(1, 'alpha'))
    await flushPromises()
    expect(w.find('form').exists()).toBe(true)
  })

  it('a save answer for the form still open closes it', async () => {
    const w = await mountKeys()
    api.update.mockResolvedValueOnce(key(1, 'alpha'))
    await editButtons(w)[0].trigger('click')
    await w.find('form').trigger('submit')
    await flushPromises()
    expect(w.find('form').exists()).toBe(false)
  })
})
