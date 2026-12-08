import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { i18n } from '@/i18n'
import type { UserAnnouncement } from '@/types'

const api = vi.hoisted(() => ({ list: vi.fn(), markRead: vi.fn() }))
vi.mock('@/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api')>()
  return { ...actual, announcementsApi: api }
})
vi.mock('vue-router', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-router')>()
  return { ...actual, useRoute: () => ({ hash: '' }) }
})

import { useNoticesStore } from '../notices'
import NoticesView from '@/views/app/NoticesView.vue'

const notice = (id: number, read_at: string | null = null): UserAnnouncement =>
  ({ id, title: `Notice ${id}`, content: 'body', notify_mode: 'popup', read_at, created_at: '2026-12-01T00:00:00Z' }) as unknown as UserAnnouncement

function deferred<T>() {
  let resolve!: (v: T) => void
  let reject!: (e: unknown) => void
  const promise = new Promise<T>((res, rej) => {
    resolve = res
    reject = rej
  })
  return { promise, resolve, reject }
}

enableAutoUnmount(afterEach)

beforeEach(() => {
  setActivePinia(createPinia())
  api.list.mockReset()
  api.markRead.mockReset().mockResolvedValue(undefined)
})

describe('notices store', () => {
  it('a failed read sets failed (and loaded); a later success clears it', async () => {
    const s = useNoticesStore()
    api.list.mockRejectedValueOnce({ status: 500 })
    await expect(s.load()).rejects.toBeTruthy()
    expect(s.failed).toBe(true)
    expect(s.loaded).toBe(true)
    api.list.mockResolvedValueOnce([notice(1)])
    await s.load()
    expect(s.failed).toBe(false)
    expect(s.items).toHaveLength(1)
  })

  it('a list read issued before mark-read that answers after it does not bring the banner back', async () => {
    const s = useNoticesStore()
    api.list.mockResolvedValueOnce([notice(1)])
    await s.load()
    expect(s.banner?.id).toBe(1)
    const old = deferred<UserAnnouncement[]>()
    api.list.mockReturnValueOnce(old.promise)
    const pending = s.load()
    await s.markRead(1)
    expect(s.banner).toBeNull()
    old.resolve([notice(1)])
    await pending
    expect(s.banner).toBeNull()
    expect(s.unread).toHaveLength(0)
  })

  it('the same holds while the mark-read write is still in flight', async () => {
    const s = useNoticesStore()
    api.list.mockResolvedValueOnce([notice(1)])
    await s.load()
    const write = deferred<void>()
    api.markRead.mockReturnValueOnce(write.promise)
    const marking = s.markRead(1)
    api.list.mockResolvedValueOnce([notice(1)])
    await s.load()
    expect(s.banner).toBeNull()
    write.resolve()
    await marking
    expect(s.banner).toBeNull()
  })

  it('a refused mark-read lets the next read show the notice again', async () => {
    const s = useNoticesStore()
    api.list.mockResolvedValue([notice(1)])
    await s.load()
    api.markRead.mockRejectedValueOnce({ status: 404, message: 'not found' })
    await s.markRead(1)
    await s.load()
    expect(s.banner?.id).toBe(1)
  })

  it('an unanswered mark-read (504) stays read: a list GET issued before it and answered after does not bring the banner back', async () => {
    const s = useNoticesStore()
    api.list.mockResolvedValueOnce([notice(1)])
    await s.load()
    const old = deferred<UserAnnouncement[]>()
    api.list.mockReturnValueOnce(old.promise)
    const pending = s.load()
    api.markRead.mockRejectedValueOnce({ status: 504, message: 'gateway timeout' })
    await s.markRead(1)
    old.resolve([notice(1)])
    await pending
    expect(s.banner).toBeNull()
    api.list.mockResolvedValueOnce([notice(1)])
    await s.load()
    expect(s.banner).toBeNull()
  })

  it('overlapping reads share one request, so both callers continue with the list that was written', async () => {
    const s = useNoticesStore()
    const first = deferred<UserAnnouncement[]>()
    api.list.mockReturnValueOnce(first.promise)
    const a = s.load()
    const b = s.load()
    expect(api.list).toHaveBeenCalledTimes(1)
    first.resolve([notice(2)])
    await Promise.all([a, b])
    expect(s.items.map((n) => n.id)).toEqual([2])
    api.list.mockResolvedValueOnce([])
    await s.load()
    expect(api.list).toHaveBeenCalledTimes(2)
  })

  it('a read in flight for the previous account is not joined after reset', async () => {
    const s = useNoticesStore()
    const old = deferred<UserAnnouncement[]>()
    api.list.mockReturnValueOnce(old.promise)
    const a = s.load()
    s.reset()
    api.list.mockResolvedValueOnce([notice(5)])
    await s.load()
    old.resolve([notice(1)])
    await a
    expect(s.items.map((n) => n.id)).toEqual([5])
  })

  it('reset forgets the reads of the previous account', async () => {
    const s = useNoticesStore()
    api.list.mockResolvedValue([notice(1)])
    await s.load()
    await s.markRead(1)
    s.reset()
    await s.load()
    expect(s.banner?.id).toBe(1)
  })
})

describe('NoticesView', () => {
  async function mountView() {
    i18n.global.locale.value = 'zh'
    const w = mount(NoticesView, { global: { plugins: [i18n] } })
    await flushPromises()
    return w
  }

  it('a failed read shows the failure with a retry, not "no notices"; the retry reads and marks read like opening', async () => {
    api.list.mockRejectedValueOnce({ status: 0, code: 'NETWORK' })
    const w = await mountView()
    expect(w.find('[data-testid=notices-error]').exists()).toBe(true)
    expect(w.text()).not.toContain('暂无公告')
    api.list.mockResolvedValueOnce([notice(3)])
    await w.find('[data-testid=notices-error] button').trigger('click')
    await flushPromises()
    expect(w.find('[data-testid=notices-error]').exists()).toBe(false)
    expect(w.text()).toContain('Notice 3')
    expect(api.markRead).toHaveBeenCalledWith(3)
  })

  it('first open of /notices with the shell reading too: the page marks read the list it shows', async () => {
    const shared = deferred<UserAnnouncement[]>()
    api.list.mockReturnValueOnce(shared.promise)
    i18n.global.locale.value = 'zh'
    const w = mount(NoticesView, { global: { plugins: [i18n] } })
    // The shell's onMounted runs after the page's (child first) and calls load() too.
    useNoticesStore().load().catch(() => undefined)
    shared.resolve([notice(4)])
    await flushPromises()
    expect(w.text()).toContain('Notice 4')
    expect(api.markRead).toHaveBeenCalledWith(4)
    expect(useNoticesStore().banner).toBeNull()
  })

  it('an answered empty list says there are none', async () => {
    api.list.mockResolvedValueOnce([])
    const w = await mountView()
    expect(w.find('[data-testid=notices-empty]').exists()).toBe(true)
    expect(w.find('[data-testid=notices-error]').exists()).toBe(false)
  })
})
