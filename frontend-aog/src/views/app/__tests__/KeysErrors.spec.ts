import { afterEach, describe, expect, it, vi } from 'vitest'
import { defineComponent, h } from 'vue'
import { enableAutoUnmount, flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { i18n } from '@/i18n'
import { useAppStore } from '@/stores/app'
import type { ApiKey, Group } from '@/types'

const api = vi.hoisted(() => ({ list: vi.fn(), available: vi.fn(), rates: vi.fn(), create: vi.fn(), update: vi.fn(), remove: vi.fn() }))
vi.mock('@/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api')>()
  return {
    ...actual,
    keysApi: { list: api.list, create: api.create, update: api.update, remove: api.remove },
    groupsApi: { available: api.available, rates: api.rates }
  }
})
vi.mock('vue-router', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-router')>()
  return { ...actual, useRoute: () => ({ query: {} }), useRouter: () => ({ replace: vi.fn(), push: vi.fn() }) }
})

import KeysView from '../KeysView.vue'

const group = { id: 1, name: 'Claude', platform: 'anthropic', rate_multiplier: 1, hosted_usage_enabled: false } as Group
function key(id: number, over: Partial<ApiKey> = {}): ApiKey {
  return {
    id,
    name: `k${id}`,
    key: `sk-test-${id}-abcdefghijklmnop`,
    group_id: 1,
    group,
    status: 'active',
    quota: 0,
    quota_used: 0,
    ip_whitelist: [],
    ip_blacklist: [],
    expires_at: null,
    expired: false,
    ...over
  } as unknown as ApiKey
}
const page = (items: ApiKey[]) => ({ items, page: 1, pages: 1, total: items.length })

/** Shows the props KeysView hands to the panel. */
const ConnectStub = defineComponent({
  props: { apiKey: String, apiKeyId: Number, supported: Boolean, keyExpired: Boolean, justCreated: Boolean },
  setup: (p) => () => h('div', { 'data-testid': `connect-stub-${p.apiKeyId}`, 'data-key-expired': String(p.keyExpired) })
})
const DialogStub = defineComponent({
  props: { open: Boolean },
  emits: ['confirm', 'cancel'],
  setup: (p, { emit }) => () => (p.open ? h('button', { 'data-testid': 'confirm-yes', onClick: () => emit('confirm') }, 'yes') : null)
})

async function mountKeys(items: ApiKey[], locale: 'en' | 'zh' = 'zh') {
  api.list.mockReset().mockResolvedValue(page(items))
  api.available.mockReset().mockResolvedValue([group])
  api.rates.mockReset().mockResolvedValue({})
  api.create.mockReset()
  api.update.mockReset()
  api.remove.mockReset()
  setActivePinia(createPinia())
  i18n.global.locale.value = locale
  const w = mount(KeysView, {
    attachTo: document.body,
    global: { plugins: [i18n], stubs: { RouterLink: { template: '<a><slot /></a>' }, Pager: true, ConnectPanel: ConnectStub, ConfirmDialog: DialogStub } }
  })
  await flushPromises()
  return w
}

async function openCreate(w: VueWrapper) {
  await w.findAll('button').find((b) => b.text().includes(i18n.global.t('keys.new')))!.trigger('click')
  return w.get('form')
}

enableAutoUnmount(afterEach)
afterEach(() => {
  vi.useRealTimers()
  i18n.global.locale.value = 'en'
})

describe('KeysView: expired keys', () => {
  it('shows 已过期 (not 启用) from the server field, keeps other states next to it, and disables only the install command', async () => {
    const w = await mountKeys([
      key(1, { expired: true, expires_at: '2026-12-01T00:00:00Z' }),
      key(2, { status: 'inactive', expired: true, expires_at: '2026-12-01T00:00:00Z' }),
      key(3, { status: 'quota_exhausted', expired: false }),
      key(4)
    ])
    const tags = (id: number) => w.findAll('li').filter((li) => li.find(`[data-testid=key-connect-${id}]`).exists())[0].findAll('.tag').map((t) => t.text())
    expect(tags(1)).toEqual(['已过期'])
    expect(tags(2)).toEqual(['已过期', '停用'])
    expect(tags(3)).toEqual(['额度用完'])
    expect(tags(4)).toEqual(['启用'])
    await w.get('[data-testid=key-connect-1]').trigger('click')
    expect(w.get('[data-testid=connect-stub-1]').attributes('data-key-expired')).toBe('true')
    await w.get('[data-testid=key-connect-4]').trigger('click')
    expect(w.get('[data-testid=connect-stub-4]').attributes('data-key-expired')).toBe('false')
    // Edit and the More menu (copy the raw key, usage) stay available.
    const row1 = w.findAll('li')[0]
    expect(row1.findAll('button').map((b) => b.text())).toContain('编辑')
    expect(row1.find('[data-testid=key-more-1]').exists()).toBe(true)
  })

  it('reads the list again when a listed key reaches its expiry, so the row does not stay 启用', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout', 'Date'] })
    vi.setSystemTime(new Date('2026-12-08T10:00:00Z'))
    const soon = key(1, { expires_at: '2026-12-08T10:05:00Z', expired: false })
    const w = await mountKeys([soon])
    expect(w.findAll('.tag').map((t) => t.text())).toEqual(['启用'])
    api.list.mockResolvedValue(page([{ ...soon, expired: true }]))
    const reads = api.list.mock.calls.length
    vi.advanceTimersByTime(4 * 60 * 1000)
    expect(api.list.mock.calls.length).toBe(reads)
    vi.advanceTimersByTime(61 * 1000)
    await flushPromises()
    expect(api.list.mock.calls.length).toBe(reads + 1)
    expect(w.findAll('.tag').map((t) => t.text())).toEqual(['已过期'])
  })

  it('an older server without the field: expires_at in the past still reads 已过期', async () => {
    const w = await mountKeys([key(1, { expired: undefined, expires_at: '2020-01-01T00:00:00Z' })])
    expect(w.findAll('.tag').map((t) => t.text())).toEqual(['已过期'])
  })
})

describe('KeysView: failed writes', () => {
  it('create refused for a long name: said under the name field, with the server limit, never the server text', async () => {
    const w = await mountKeys([])
    const notify = vi.spyOn(useAppStore(), 'notify')
    api.create.mockRejectedValueOnce({ status: 400, reason: 'API_KEY_NAME_TOO_LONG', metadata: { max: '100' }, message: 'name must be at most 100 characters' })
    const form = await openCreate(w)
    await form.trigger('submit')
    await flushPromises()
    expect(form.get('[data-testid=key-name-error]').text()).toBe('名称最多 100 个字符。')
    expect(notify).toHaveBeenLastCalledWith('error', '名称最多 100 个字符。')
    expect(w.text()).not.toContain('must be at most')
  })

  it('create with no answer: may have been created, says to check the (reloaded) list, never to retry', async () => {
    const w = await mountKeys([])
    const notify = vi.spyOn(useAppStore(), 'notify')
    const reads = api.list.mock.calls.length
    api.list.mockResolvedValue(page([key(9, { name: '我的 Key' })]))
    api.create.mockRejectedValueOnce({ status: 0, code: 'NETWORK', message: 'network' })
    const form = await openCreate(w)
    await form.trigger('submit')
    await flushPromises()
    const text = i18n.global.t('keys.createUnknown')
    expect(notify).toHaveBeenLastCalledWith('error', text)
    expect(w.get('form [data-testid=key-server-error]').text()).toBe(text)
    expect(text).not.toMatch(/重试/)
    expect(api.list.mock.calls.length).toBeGreaterThan(reads)
    expect(w.text()).toContain('我的 Key')
    // A 502 / 504 / 5xx with a reason is the same: unknown.
    for (const e of [{ status: 502, message: 'bad gateway' }, { status: 500, reason: 'X', message: 'boom' }]) {
      api.create.mockRejectedValueOnce(e)
      await w.get('form').trigger('submit')
      await flushPromises()
      expect(notify).toHaveBeenLastCalledWith('error', text)
    }
  })

  it('delete: a refusal says the fallback, no answer says to check; both reload the list', async () => {
    const w = await mountKeys([key(1)])
    const notify = vi.spyOn(useAppStore(), 'notify')
    for (const [e, text] of [
      [{ status: 404, reason: 'API_KEY_NOT_FOUND', message: 'api key not found' }, i18n.global.t('apiErrors.API_KEY_NOT_FOUND')],
      [{ status: 504, message: 'timeout' }, i18n.global.t('keys.deleteUnknown')]
    ] as const) {
      const reads = api.list.mock.calls.length
      api.remove.mockRejectedValueOnce(e)
      await w.get('[data-testid=key-more-1]').trigger('click')
      await flushPromises()
      await w.get('[data-testid=key-delete]').trigger('click')
      await flushPromises()
      await w.get('[data-testid=confirm-yes]').trigger('click')
      await flushPromises()
      expect(notify).toHaveBeenLastCalledWith('error', text)
      expect(api.list.mock.calls.length).toBeGreaterThan(reads)
    }
  })

  it('concurrency max comes from metadata only; without it, the generic text (no parsing of English)', async () => {
    const w = await mountKeys([])
    api.create.mockRejectedValueOnce({ status: 400, reason: 'API_KEY_MAX_CONCURRENCY_INVALID', message: 'max_concurrency must be between 1 and 77' })
    const form = await openCreate(w)
    await form.trigger('submit')
    await flushPromises()
    expect(form.get('[data-testid=key-server-error]').text()).toBe(i18n.global.t('keys.errors.concurrency'))
    api.create.mockRejectedValueOnce({ status: 400, reason: 'API_KEY_MAX_CONCURRENCY_INVALID', message: 'x', metadata: { max: '1000' } })
    await form.trigger('submit')
    await flushPromises()
    expect(form.get('[data-testid=key-server-error]').text()).toBe(i18n.global.t('keys.errors.concurrencyRange', { max: '1000' }))
  })
})
