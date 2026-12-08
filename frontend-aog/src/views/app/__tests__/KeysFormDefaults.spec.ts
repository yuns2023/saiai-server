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
    expect(form.get('[data-testid=key-cap-default-note]').exists()).toBe(true)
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
