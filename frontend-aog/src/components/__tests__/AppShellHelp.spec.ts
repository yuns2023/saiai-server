/** The signed-in shell's help line: 状态 · 常见问题 · Telegram 群, at the bottom of the rail (also the phone drawer). */
import { afterEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount, RouterLinkStub } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { i18n } from '@/i18n'
import type { PublicSettings, User } from '@/types'

vi.mock('@/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api')>()
  return {
    ...actual,
    hostedApi: { listOwnedAccounts: vi.fn().mockResolvedValue([]), listOwnedAccountUsage: vi.fn(), selfOnboardConfig: vi.fn().mockRejectedValue({ status: 404 }), listApplications: vi.fn().mockResolvedValue([]) },
    announcementsApi: { list: vi.fn().mockResolvedValue([]), markRead: vi.fn() }
  }
})
vi.mock('vue-router', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-router')>()
  const { reactive } = await import('vue')
  const route = reactive({ path: '/dashboard', fullPath: '/dashboard' })
  return { ...actual, useRoute: () => route, useRouter: () => ({ replace: vi.fn() }) }
})

import AppShell from '../AppShell.vue'
import { useAppStore } from '@/stores/app'
import { useAuthStore } from '@/stores/auth'

const URL = 'https://t.me/ccyou'

async function mountShell(settings: Partial<PublicSettings>, locale: 'zh' | 'en' = 'zh') {
  const pinia = createPinia()
  setActivePinia(pinia)
  const auth = useAuthStore()
  auth.token = 'token'
  auth.user = { id: 5, email: 'a@b.c' } as User
  useAppStore().settings = settings as PublicSettings
  i18n.global.locale.value = locale
  const w = mount(AppShell, { global: { plugins: [pinia, i18n], stubs: { RouterLink: RouterLinkStub, PrefsMenu: { template: '<div data-testid="prefs" />' } } } })
  await flushPromises()
  return w
}

enableAutoUnmount(afterEach)

describe('AppShell help line', () => {
  it('reads 状态 · 常见问题 · Telegram 群 with the right targets, above the language switch', async () => {
    const w = await mountShell({ status_page_enabled: true, community_url: URL })
    const line = w.get('[data-testid=nav-help]')
    expect(line.text().replace(/\s+/g, ' ')).toBe('状态 · 常见问题 · Telegram 群')
    expect(line.findAllComponents(RouterLinkStub).map((l) => l.props('to'))).toEqual(['/status', '/faq'])
    expect(line.get('a[href]').attributes()).toMatchObject({ href: URL, target: '_blank', rel: 'noopener noreferrer' })
    expect(line.element.compareDocumentPosition(w.get('[data-testid=prefs]').element) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    // Inside the rail, which is the drawer on phones.
    expect(line.element.closest('aside')).not.toBeNull()
  })

  it('English', async () => {
    const w = await mountShell({ status_page_enabled: true, community_url: URL }, 'en')
    expect(w.get('[data-testid=nav-help]').text().replace(/\s+/g, ' ')).toBe('Status · FAQ · Telegram group')
  })

  it('no community link set (or not a plain https URL): no group item and no dangling separator', async () => {
    for (const community_url of ['', 'javascript:alert(1)', undefined]) {
      const w = await mountShell({ status_page_enabled: true, community_url })
      const line = w.get('[data-testid=nav-help]')
      expect(line.text().replace(/\s+/g, ' '), String(community_url)).toBe('状态 · 常见问题')
      expect(line.findAll('a[href^="javascript"]')).toHaveLength(0)
      w.unmount()
    }
  })

  it('status page off: no status item (the page would say it is closed)', async () => {
    const w = await mountShell({ status_page_enabled: false, community_url: URL })
    const line = w.get('[data-testid=nav-help]')
    expect(line.text().replace(/\s+/g, ' ')).toBe('常见问题 · Telegram 群')
    expect(line.findAllComponents(RouterLinkStub).map((l) => l.props('to'))).toEqual(['/faq'])
  })

  it('works in the phone drawer: opening the menu shows the rail that holds the line', async () => {
    const w = await mountShell({ status_page_enabled: true, community_url: URL })
    const aside = w.get('aside')
    expect(aside.classes()).toContain('-translate-x-full')
    await w.get('header button[aria-expanded]').trigger('click')
    expect(aside.classes()).toContain('translate-x-0')
    expect(aside.find('[data-testid=nav-help]').exists()).toBe(true)
  })
})
