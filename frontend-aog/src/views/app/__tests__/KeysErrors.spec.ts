import { afterEach, describe, expect, it, vi } from 'vitest'
import { defineComponent, h } from 'vue'
import { enableAutoUnmount, flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { i18n } from '@/i18n'
import { useAppStore } from '@/stores/app'
import { noteServerDate } from '@/api/client'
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
  noteServerDate(new Date().toUTCString())
  i18n.global.locale.value = 'en'
})

describe('KeysView: expired keys', () => {
  it('shows 已过期 (not 启用) from the server field, keeps other states next to it, and disables only 接入 (with the reason)', async () => {
    const w = await mountKeys([
      key(1, { expired: true, expires_at: '2026-12-01T00:00:00Z' }),
      key(2, { status: 'inactive', expired: true, expires_at: '2026-12-01T00:00:00Z' }),
      key(3, { status: 'quota_exhausted', expired: false }),
      key(4)
    ])
    const tags = (id: number) => w.findAll('li').filter((li) => li.find(`[data-testid=key-connect-${id}]`).exists())[0].findAll('.tag').map((t) => t.text())
    expect(tags(1)).toEqual(['已过期'])
    expect(tags(2)).toEqual(['已过期', '已停用'])
    expect(tags(3)).toEqual(['额度用完'])
    expect(tags(4)).toEqual(['可用'])
    // An expired key cannot be set up: 接入 is off, and why is said next to it (also as its title), before any click.
    const connect1 = w.get('[data-testid=key-connect-1]')
    expect(connect1.attributes('disabled')).toBeDefined()
    expect(connect1.attributes('title')).toBe('已过期，不能接入。')
    expect(w.get('[data-testid=key-connect-off-1]').text()).toBe('已过期，不能接入。')
    expect(connect1.attributes('aria-describedby')).toBe('key-connect-off-1')
    // Expired and disabled: the expiry is the reason that counts (enabling it would not help).
    expect(w.get('[data-testid=key-connect-off-2]').text()).toBe('已过期，不能接入。')
    // Quota used up: setting up stays possible (raising the quota makes it work).
    expect(w.get('[data-testid=key-connect-3]').attributes('disabled')).toBeUndefined()
    await connect1.trigger('click')
    expect(w.find('[data-testid=connect-stub-1]').exists()).toBe(false)
    await w.get('[data-testid=key-connect-4]').trigger('click')
    expect(w.get('[data-testid=connect-stub-4]').attributes('data-key-expired')).toBe('false')
    // Edit and the More menu (copy the raw key, usage) stay available.
    const row1 = w.findAll('li')[0]
    expect(row1.findAll('button').map((b) => b.text())).toContain('编辑')
    expect(row1.find('[data-testid=key-more-1]').exists()).toBe(true)
  })

  for (const [label, skewMs] of [
    ['browser clock 1 h slow', -3600_000],
    ['browser clock 1 h fast', 3600_000],
    ['browser clock right', 0]
  ] as const) {
    it(`expiry follows the server clock (${label}): flips at expires_at by server time, then confirms with backoff`, async () => {
      vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout', 'Date', 'performance'] })
      const server = Date.parse('2026-12-08T10:00:00Z')
      vi.setSystemTime(server + skewMs) // the browser clock
      noteServerDate(new Date(server).toUTCString())
      const soon = key(1, { expires_at: '2026-12-08T10:05:00Z', expired: false })
      const w = await mountKeys([soon])
      const tags = () => w.findAll('.tag').map((t) => t.text())
      expect(tags()).toEqual(['可用'])
      const reads = api.list.mock.calls.length
      // Just before the expiry by server time: unchanged, no read.
      vi.advanceTimersByTime(5 * 60 * 1000 - 2000)
      await flushPromises()
      expect(tags()).toEqual(['可用'])
      expect(api.list.mock.calls.length).toBe(reads)
      // At the expiry: 已过期 at once (install command withdrawn), before any read.
      vi.advanceTimersByTime(3000)
      await flushPromises()
      expect(tags()).toEqual(['已过期'])
      expect(api.list.mock.calls.length).toBe(reads)
      // Confirmation read 5 s later; the server still says false and the read keeps the local view.
      vi.advanceTimersByTime(5000)
      await flushPromises()
      expect(api.list.mock.calls.length).toBe(reads + 1)
      expect(tags()).toEqual(['已过期'])
      // Backoff: nothing for the next 29 s, then the next read; never once a second.
      vi.advanceTimersByTime(29_000)
      await flushPromises()
      expect(api.list.mock.calls.length).toBe(reads + 1)
      api.list.mockResolvedValue(page([{ ...soon, expired: true }]))
      vi.advanceTimersByTime(1000)
      await flushPromises()
      expect(api.list.mock.calls.length).toBe(reads + 2)
      // Confirmed by the server: no more reads.
      vi.advanceTimersByTime(3600_000)
      await flushPromises()
      expect(api.list.mock.calls.length).toBe(reads + 2)
      expect(tags()).toEqual(['已过期'])
    })
  }

  it('a browser clock moved back 1 h after the answer does not delay the expiry (monotonic elapsed time)', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout', 'Date', 'performance'] })
    const server = Date.parse('2026-12-08T10:00:00Z')
    vi.setSystemTime(server)
    noteServerDate(new Date(server).toUTCString())
    const w = await mountKeys([key(1, { expires_at: '2026-12-08T10:02:00Z', expired: false })])
    vi.setSystemTime(Date.now() - 3600_000) // the user (or NTP) sets the clock back an hour
    vi.advanceTimersByTime(119_000)
    await flushPromises()
    expect(w.findAll('.tag').map((t) => t.text())).toEqual(['可用'])
    vi.advanceTimersByTime(2000)
    await flushPromises()
    expect(w.findAll('.tag').map((t) => t.text())).toEqual(['已过期'])
  })

  it('a failed read at the expiry keeps the local "expired" view', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout', 'Date', 'performance'] })
    const server = Date.parse('2026-12-08T10:00:00Z')
    vi.setSystemTime(server)
    noteServerDate(new Date(server).toUTCString())
    const w = await mountKeys([key(1, { expires_at: '2026-12-08T10:00:30Z', expired: false })])
    api.list.mockRejectedValue({ status: 0, code: 'NETWORK', message: 'network' })
    vi.advanceTimersByTime(31_000 + 5000)
    await flushPromises()
    expect(w.findAll('.tag').map((t) => t.text())).toEqual(['已过期'])
    expect(w.get('[data-testid=key-connect-1]').attributes('disabled')).toBeDefined()
    expect(w.get('[data-testid=key-connect-off-1]').text()).toBe('已过期，不能接入。')
  })

  it('a key that expires while its panel is open: the panel says so and 接入 still closes it', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout', 'Date', 'performance'] })
    const server = Date.parse('2026-12-08T10:00:00Z')
    vi.setSystemTime(server)
    noteServerDate(new Date(server).toUTCString())
    const w = await mountKeys([key(1, { expires_at: '2026-12-08T10:00:30Z', expired: false })])
    await w.get('[data-testid=key-connect-1]').trigger('click')
    expect(w.get('[data-testid=connect-stub-1]').attributes('data-key-expired')).toBe('false')
    vi.advanceTimersByTime(31_000)
    await flushPromises()
    expect(w.get('[data-testid=connect-stub-1]').attributes('data-key-expired')).toBe('true')
    const connect = w.get('[data-testid=key-connect-1]')
    expect(connect.attributes('disabled')).toBeUndefined()
    await connect.trigger('click')
    expect(w.find('[data-testid=connect-stub-1]').exists()).toBe(false)
    expect(w.get('[data-testid=key-connect-1]').attributes('disabled')).toBeDefined()
  })

  it('the expiry confirmation never supersedes a page change in flight, and stops when the page is left', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout', 'Date', 'performance'] })
    const server = Date.parse('2026-12-08T10:00:00Z')
    vi.setSystemTime(server)
    noteServerDate(new Date(server).toUTCString())
    const w = await mountKeys([key(1, { expires_at: '2026-12-08T10:00:30Z', expired: false })])
    let release!: (v: unknown) => void
    api.list.mockImplementationOnce(() => new Promise((r) => (release = r)))
    const reads = api.list.mock.calls.length
    vi.advanceTimersByTime(31_000) // expired locally; confirmation due 5 s later
    w.findComponent({ name: 'Pager' }).vm.$emit('go', 2)
    await flushPromises()
    expect(api.list.mock.calls.length).toBe(reads + 1)
    vi.advanceTimersByTime(5000)
    await flushPromises()
    // A page read is in flight: no extra (superseding) list read.
    expect(api.list.mock.calls.length).toBe(reads + 1)
    release(page([key(5)]))
    await flushPromises()
    expect(w.text()).toContain('k5')
    w.unmount()
    const n = api.list.mock.calls.length
    vi.advanceTimersByTime(24 * 3600 * 1000)
    await flushPromises()
    expect(api.list.mock.calls.length).toBe(n)
  })

  it('a stored status expired reads 已过期 even when the date check says not expired', async () => {
    const w = await mountKeys([key(1, { status: 'expired', expired: false })])
    expect(w.findAll('.tag').map((t) => t.text())).toEqual(['已过期'])
    expect(w.get('[data-testid=key-connect-1]').attributes('disabled')).toBeDefined()
    expect(w.get('[data-testid=key-connect-off-1]').text()).toBe('已过期，不能接入。')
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

  it('every key write outcome (done, refused, unknown) tells other pages the keys changed', async () => {
    const w = await mountKeys([key(3)])
    const app = useAppStore()
    const before = app.dataVersion.keys
    api.create.mockRejectedValueOnce({ status: 0, code: 'NETWORK', message: 'network' })
    await (await openCreate(w)).trigger('submit')
    await flushPromises()
    expect(app.dataVersion.keys).toBe(before + 1)
    api.create.mockRejectedValueOnce({ status: 400, reason: 'API_KEY_NAME_TOO_LONG', metadata: { max: '100' }, message: 'x' })
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(app.dataVersion.keys).toBe(before + 2)
  })

  it('create with no answer: a pending note stays (with refresh) until dismissed; a new same-name key is only a hint', async () => {
    const w = await mountKeys([key(3, { name: '我的 Key' })])
    const notify = vi.spyOn(useAppStore(), 'notify')
    // The POST commits after the list read was answered: the first read is empty of the new key.
    api.create.mockRejectedValueOnce({ status: 0, code: 'NETWORK', message: 'network' })
    const form = await openCreate(w)
    await form.trigger('submit')
    await flushPromises()
    const text = i18n.global.t('keys.createUnknown')
    expect(notify).toHaveBeenCalledWith('error', text)
    expect(text).not.toMatch(/重试|重新创建|再创建/)
    expect(api.list).toHaveBeenLastCalledWith(1, 20)
    expect(w.get('[data-testid=key-create-pending]').text()).toContain('我的 Key')
    expect(api.list.mock.results.length).toBeGreaterThan(1) // the read after the create came back without a new key
    // The form still open warns that creating again may make a second key.
    expect(w.get('[data-testid=key-create-pending-warn]').text()).toBe(i18n.global.t('keys.createPendingWarn'))
    // A 5xx with a reason is the same: unknown, note kept.
    api.create.mockRejectedValueOnce({ status: 500, reason: 'X', message: 'boom' })
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(notify).toHaveBeenLastCalledWith('error', text)
    expect(w.find('[data-testid=key-create-pending]').exists()).toBe(true)
    // A same-name key that existed before the attempt is no hint; a newer one is only a hint, the note stays.
    api.list.mockResolvedValue(page([key(3, { name: '我的 Key' })]))
    await w.get('[data-testid=key-create-pending-refresh]').trigger('click')
    await flushPromises()
    expect(w.find('[data-testid=key-create-pending-hint]').exists()).toBe(false)
    api.list.mockResolvedValue(page([key(9, { name: '我的 Key' }), key(3, { name: '我的 Key' })]))
    await w.get('[data-testid=key-create-pending-refresh]').trigger('click')
    await flushPromises()
    expect(w.find('[data-testid=key-create-pending]').exists()).toBe(true)
    expect(w.get('[data-testid=key-create-pending-hint]').text()).toBe(i18n.global.t('keys.createPendingHint'))
    expect(w.text()).toContain('我的 Key')
    // Only the user closes it.
    await w.get('[data-testid=key-create-pending-dismiss]').trigger('click')
    expect(w.find('[data-testid=key-create-pending]').exists()).toBe(false)
  })

  it('the pending note can be dismissed; a failed refresh says so', async () => {
    const w = await mountKeys([])
    const notify = vi.spyOn(useAppStore(), 'notify')
    api.create.mockRejectedValueOnce({ status: 504, message: 'timeout' })
    api.list.mockRejectedValueOnce({ status: 0, code: 'NETWORK', message: 'network' })
    const form = await openCreate(w)
    await form.trigger('submit')
    await flushPromises()
    expect(notify).toHaveBeenLastCalledWith('error', i18n.global.t('keys.recheckFailed'))
    expect(w.find('[data-testid=key-create-pending]').exists()).toBe(true)
    await w.get('[data-testid=key-create-pending-dismiss]').trigger('click')
    expect(w.find('[data-testid=key-create-pending]').exists()).toBe(false)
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
