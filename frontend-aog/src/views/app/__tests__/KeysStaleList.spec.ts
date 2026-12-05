import { afterEach, describe, expect, it, vi } from 'vitest'
import { type DOMWrapper, enableAutoUnmount, flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { i18n } from '@/i18n'
import type { ApiKey, Group } from '@/types'

const api = vi.hoisted(() => ({ list: vi.fn(), update: vi.fn(), remove: vi.fn(), available: vi.fn(), rates: vi.fn() }))
vi.mock('@/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api')>()
  return {
    ...actual,
    keysApi: { list: api.list, create: vi.fn(), update: api.update, remove: api.remove },
    groupsApi: { available: api.available, rates: api.rates }
  }
})
vi.mock('vue-router', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-router')>()
  return { ...actual, useRoute: () => ({ query: {} }), useRouter: () => ({ replace: vi.fn(), push: vi.fn() }) }
})

import KeysView from '../KeysView.vue'

const group = { id: 1, name: 'Claude', platform: 'anthropic', rate_multiplier: 1, hosted_usage_enabled: false } as Group
function key(id: number, status = 'active'): ApiKey {
  return { id, name: `k${id}`, key: `sk-test-${id}-abcdefghijkl`, group_id: 1, group, status, quota: 0, quota_used: 0 } as unknown as ApiKey
}
function deferred<T>() {
  let resolve!: (v: T) => void
  const promise = new Promise<T>((r) => (resolve = r))
  return { promise, resolve }
}
const page = (items: ApiKey[]) => ({ items, page: 1, pages: 2, total: items.length })

enableAutoUnmount(afterEach)

async function mountKeys() {
  api.list.mockReset()
  api.update.mockReset()
  api.remove.mockReset()
  api.list.mockResolvedValueOnce(page([key(1), key(2)]))
  api.available.mockResolvedValue([group])
  api.rates.mockResolvedValue({})
  setActivePinia(createPinia())
  i18n.global.locale.value = 'en'
  const w = mount(KeysView, { global: { plugins: [i18n], stubs: { RouterLink: true, ConnectPanel: true, ConfirmDialog: true, KeyForm: true } } })
  await flushPromises()
  return w
}

/** Disable / Enable and Delete live in the key row's More menu: open it, then pick the item. */
async function menuItem(w: VueWrapper, label: string | RegExp): Promise<DOMWrapper<Element>> {
  await w.get('button[aria-haspopup=menu]').trigger('click')
  const item = w.findAll('[role=menuitem]').find((b) => (typeof label === 'string' ? b.text() === label : label.test(b.text())))
  if (!item) throw new Error(`no menu item ${label}`)
  return item
}

describe('KeysView: a list read issued before a write does not undo it', () => {
  it('a toggle that finishes while an older page read is in flight keeps the new status', async () => {
    const w = await mountKeys()
    const stale = deferred<ReturnType<typeof page>>()
    api.list.mockReturnValueOnce(stale.promise)
    w.findComponent({ name: 'Pager' }).vm.$emit('go', 1)
    api.update.mockResolvedValueOnce(key(1, 'inactive'))
    const toggle = await menuItem(w, /disable/i)
    await toggle.trigger('click')
    await flushPromises()
    stale.resolve(page([key(1, 'active'), key(2)]))
    await flushPromises()
    expect(w.text()).toContain(i18n.global.t('keys.status_inactive'))
    // A read issued after the write is trusted again.
    api.list.mockResolvedValueOnce(page([key(1, 'active'), key(2)]))
    w.findComponent({ name: 'Pager' }).vm.$emit('go', 1)
    await flushPromises()
    expect(w.text()).not.toContain(i18n.global.t('keys.status_inactive'))
  })

  it('a save that finishes while an older page read is in flight keeps the saved row', async () => {
    const w = await mountKeys()
    const stale = deferred<ReturnType<typeof page>>()
    api.list.mockReturnValueOnce(stale.promise)
    w.findComponent({ name: 'Pager' }).vm.$emit('go', 1)
    api.update.mockResolvedValueOnce({ ...key(1), name: 'renamed' })
    await w.findAll('button').find((b) => b.text() === 'Edit')!.trigger('click')
    await flushPromises()
    w.findComponent({ name: 'KeyForm' }).vm.$emit('submit', {
      name: 'renamed', group_id: 1, quota: null, expires_in_days: null, max_concurrency: null,
      rate_limit_5h: null, rate_limit_1d: null, rate_limit_7d: null, ip_whitelist: '', ip_blacklist: '', market_max_rate: null
    })
    await flushPromises()
    stale.resolve(page([key(1), key(2)]))
    await flushPromises()
    expect(w.text()).toContain('renamed')
  })

  it('a key deleted while an older page read is in flight does not come back', async () => {
    const w = await mountKeys()
    const stale = deferred<ReturnType<typeof page>>()
    api.list.mockReturnValueOnce(stale.promise)
    w.findComponent({ name: 'Pager' }).vm.$emit('go', 1)
    api.remove.mockResolvedValueOnce(undefined)
    // The reload after the delete answers too; it was issued after the write.
    api.list.mockResolvedValueOnce(page([key(2)]))
    const del = await menuItem(w, /delete/i)
    await del.trigger('click')
    await flushPromises()
    w.findComponent({ name: 'ConfirmDialog' }).vm.$emit('confirm')
    await flushPromises()
    stale.resolve(page([key(1), key(2)]))
    await flushPromises()
    expect(w.text()).not.toContain('k1')
  })
})
