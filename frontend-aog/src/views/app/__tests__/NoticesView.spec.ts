import { afterEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { i18n } from '@/i18n'
import type { UserAnnouncement } from '@/types'

const announcements = vi.hoisted(() => ({ list: vi.fn(), markRead: vi.fn() }))
vi.mock('@/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api')>()
  return { ...actual, announcementsApi: announcements }
})
vi.mock('vue-router', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-router')>()
  return { ...actual, useRoute: () => ({ hash: '' }) }
})

import NoticesView from '../NoticesView.vue'

enableAutoUnmount(afterEach)

describe('NoticesView', () => {
  it('keeps a "New" badge on notices that arrived unread during this visit even after marking them read', async () => {
    const items: UserAnnouncement[] = [
      { id: 10, title: '新公告', content: 'body 1', notify_mode: 'popup', read_at: null, created_at: '2027-01-02T00:00:00Z' } as UserAnnouncement,
      { id: 9, title: '旧公告', content: 'body 2', notify_mode: 'silent', read_at: '2027-01-01T00:00:00Z', created_at: '2027-01-01T00:00:00Z' } as UserAnnouncement
    ]
    announcements.list.mockResolvedValue(items)
    announcements.markRead.mockResolvedValue(undefined)

    const pinia = createPinia()
    setActivePinia(pinia)
    i18n.global.locale.value = 'zh'
    const w = mount(NoticesView, { global: { plugins: [pinia, i18n] } })
    await flushPromises()

    expect(announcements.markRead).toHaveBeenCalledWith(10)
    expect(announcements.markRead).not.toHaveBeenCalledWith(9)
    expect(w.get('#n10').find('[data-testid=notice-new]').text()).toBe('新')
    expect(w.get('#n9').find('[data-testid=notice-new]').exists()).toBe(false)
  })
})
