/**
 * The rail below 1024 px is a drawer (audit P1-2): closed, it is inert (no off-screen tab stops); open, the page
 * behind it is inert, focus moves into it, Esc closes it and focus returns to the menu button.
 * Also: the unread badge colour (P2-4) and the space kept for late shell parts (P2-11).
 */
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { nextTick } from 'vue'
import { i18n } from '@/i18n'
import type { User, UserAnnouncement } from '@/types'

const api = vi.hoisted(() => ({
  listOwnedAccounts: vi.fn(),
  selfOnboardConfig: vi.fn(),
  listApplications: vi.fn(),
  announcements: vi.fn()
}))
vi.mock('@/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api')>()
  return {
    ...actual,
    hostedApi: { listOwnedAccounts: api.listOwnedAccounts, listOwnedAccountUsage: vi.fn(), selfOnboardConfig: api.selfOnboardConfig, listApplications: api.listApplications },
    announcementsApi: { list: api.announcements, markRead: vi.fn() }
  }
})
vi.mock('vue-router', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-router')>()
  const { reactive } = await import('vue')
  const route = reactive({ path: '/dashboard', fullPath: '/dashboard' })
  return { ...actual, useRoute: () => route, useRouter: () => ({ replace: vi.fn() }) }
})

import AppShell from '../AppShell.vue'
import { useAuthStore } from '@/stores/auth'

/** A RouterLink that renders a real link (the drawer focuses `a[href]`). */
const LinkStub = { props: ['to'], template: `<a :href="typeof to === 'string' ? to : '#'"><slot /></a>` }

let wideNow = false
const listeners: Array<(e: MediaQueryListEvent) => void> = []
function stubMatchMedia(): void {
  window.matchMedia = vi.fn((query: string) => ({
    matches: query.includes('min-width: 64rem') ? wideNow : false,
    media: query,
    onchange: null,
    addEventListener: (_: string, fn: (e: MediaQueryListEvent) => void) => listeners.push(fn),
    removeEventListener: vi.fn(),
    addListener: vi.fn(),
    removeListener: vi.fn(),
    dispatchEvent: vi.fn()
  })) as unknown as typeof window.matchMedia
}

function notice(over: Partial<UserAnnouncement> = {}): UserAnnouncement {
  return { id: 3, title: '维护通知', content: '', notify_mode: 'popup', read_at: null, created_at: '2026-12-01T00:00:00Z', ...over } as UserAnnouncement
}

async function mountShell() {
  const pinia = createPinia()
  setActivePinia(pinia)
  const auth = useAuthStore()
  auth.token = 'token'
  localStorage.setItem('auth_token', 'token')
  auth.user = { id: 5, email: 'a@b.c' } as User
  i18n.global.locale.value = 'zh'
  const w = mount(AppShell, {
    attachTo: document.body,
    slots: { default: '<button data-testid="page-button">page</button>' },
    global: { plugins: [pinia, i18n], stubs: { RouterLink: LinkStub, PrefsMenu: { template: '<div />' } } }
  })
  await flushPromises()
  return w
}

const inert = (w: Awaited<ReturnType<typeof mountShell>>, id: string) => w.get(`[data-testid=${id}]`).attributes('inert') !== undefined

enableAutoUnmount(afterEach)

beforeEach(() => {
  wideNow = false
  listeners.length = 0
  stubMatchMedia()
  localStorage.clear()
  api.listOwnedAccounts.mockReset().mockResolvedValue([])
  api.selfOnboardConfig.mockReset().mockRejectedValue({ status: 404 })
  api.listApplications.mockReset().mockResolvedValue([])
  api.announcements.mockReset().mockResolvedValue([])
})

describe('AppShell drawer below 1024 px', () => {
  it('closed: the rail is inert, the page is not', async () => {
    const w = await mountShell()
    expect(inert(w, 'app-rail')).toBe(true)
    expect(inert(w, 'app-main')).toBe(false)
    expect(w.get('header button').attributes('aria-controls')).toBe('app-rail')
  })

  it('open: the rail takes focus and the page behind is inert; Esc closes and returns focus to the menu button', async () => {
    const w = await mountShell()
    const menu = w.get('header button')
    await menu.trigger('click')
    await nextTick()
    expect(menu.attributes('aria-expanded')).toBe('true')
    expect(inert(w, 'app-rail')).toBe(false)
    expect(inert(w, 'app-main')).toBe(true)
    // The covered header (brand link, menu button) cannot be reached with Shift+Tab either.
    expect(inert(w, 'app-header')).toBe(true)
    expect(w.get('[data-testid=app-rail]').element.contains(document.activeElement)).toBe(true)

    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    await nextTick()
    await nextTick()
    expect(menu.attributes('aria-expanded')).toBe('false')
    expect(inert(w, 'app-rail')).toBe(true)
    expect(inert(w, 'app-main')).toBe(false)
    expect(document.activeElement).toBe(menu.element)
  })

  it('a close button inside the drawer closes it and returns focus to the menu button', async () => {
    const w = await mountShell()
    expect(w.find('[data-testid=drawer-close]').exists()).toBe(false)
    await w.get('header button').trigger('click')
    const close = w.get('[data-testid=drawer-close]')
    expect(close.attributes('aria-label')).toBe('关闭')
    await close.trigger('click')
    await nextTick()
    await nextTick()
    expect(inert(w, 'app-rail')).toBe(true)
    expect(inert(w, 'app-header')).toBe(false)
    expect(document.activeElement).toBe(w.get('header button').element)
  })

  it('the scrim closes it too, with focus back on the menu button', async () => {
    const w = await mountShell()
    await w.get('header button').trigger('click')
    await w.get('div.fixed.inset-0').trigger('click')
    await nextTick()
    expect(inert(w, 'app-rail')).toBe(true)
    expect(document.activeElement).toBe(w.get('header button').element)
  })

  it('growing past 1024 px closes the drawer; the rail is then never inert', async () => {
    const w = await mountShell()
    await w.get('header button').trigger('click')
    wideNow = true
    listeners.forEach((fn) => fn({ matches: true } as MediaQueryListEvent))
    await nextTick()
    expect(inert(w, 'app-rail')).toBe(false)
    expect(inert(w, 'app-main')).toBe(false)
  })
})

describe('AppShell at 1024 px and up', () => {
  it('the rail is always reachable and Esc does nothing', async () => {
    wideNow = true
    const w = await mountShell()
    expect(inert(w, 'app-rail')).toBe(false)
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    await nextTick()
    expect(inert(w, 'app-main')).toBe(false)
  })
})

describe('AppShell details', () => {
  it('unread badge: page-coloured text on seal (5.83:1 in dark, white was 3.04:1)', async () => {
    api.announcements.mockResolvedValue([notice({ notify_mode: 'silent' })])
    const w = await mountShell()
    const badge = w.get('[aria-label="1 条未读"]')
    expect(badge.classes()).toContain('text-paper')
    expect(badge.classes()).not.toContain('text-white')
  })

  it('keeps the banner space while notices load when the last answer had a banner', async () => {
    localStorage.setItem('aog:shell:5', JSON.stringify({ banner: true }))
    let answer!: (v: UserAnnouncement[]) => void
    api.announcements.mockImplementation(() => new Promise((r) => (answer = r)))
    const w = await mountShell()
    expect(w.find('[data-testid=banner-reserve]').exists()).toBe(true)
    answer([notice()])
    await flushPromises()
    expect(w.find('[data-testid=banner-reserve]').exists()).toBe(false)
    expect(w.text()).toContain('维护通知')
    expect(JSON.parse(localStorage.getItem('aog:shell:5')!)).toMatchObject({ banner: true })
  })

  it('no reserve on a first visit; a banner-less answer clears the memory; another user has their own', async () => {
    const first = await mountShell()
    expect(first.find('[data-testid=banner-reserve]').exists()).toBe(false)
    first.unmount()
    localStorage.setItem('aog:shell:6', JSON.stringify({ banner: true }))
    expect((await mountShell()).find('[data-testid=banner-reserve]').exists()).toBe(false)
    localStorage.setItem('aog:shell:5', JSON.stringify({ banner: true }))
    let answer!: (v: UserAnnouncement[]) => void
    api.announcements.mockImplementation(() => new Promise((r) => (answer = r)))
    const w = await mountShell()
    expect(w.find('[data-testid=banner-reserve]').exists()).toBe(true)
    answer([])
    await flushPromises()
    expect(w.find('[data-testid=banner-reserve]').exists()).toBe(false)
    expect(JSON.parse(localStorage.getItem('aog:shell:5')!)).toMatchObject({ banner: false })
  })

  it('keeps the hosted entry place while ownership is unknown when it was shown last time', async () => {
    localStorage.setItem('aog:shell:5', JSON.stringify({ hosted: true }))
    api.selfOnboardConfig.mockResolvedValue({ enabled: false })
    let answer!: (v: unknown[]) => void
    api.listOwnedAccounts.mockImplementation(() => new Promise((r) => (answer = r)))
    const w = await mountShell()
    expect(w.find('[data-testid=nav-hosted-reserve]').exists()).toBe(true)
    answer([])
    await flushPromises()
    expect(w.find('[data-testid=nav-hosted-reserve]').exists()).toBe(false)
    expect(JSON.parse(localStorage.getItem('aog:shell:5')!)).toMatchObject({ hosted: false })
  })

  it('a slow answer keeps the reserve until it lands (no remove-then-reinsert); a failure releases it', async () => {
    vi.useFakeTimers()
    try {
      localStorage.setItem('aog:shell:5', JSON.stringify({ banner: true }))
      let answer!: (v: UserAnnouncement[]) => void
      api.announcements.mockImplementation(() => new Promise((r) => (answer = r)))
      const w = await mountShell()
      await vi.advanceTimersByTimeAsync(7000)
      expect(w.find('[data-testid=banner-reserve]').exists()).toBe(true)
      answer([notice()])
      await flushPromises()
      expect(w.find('[data-testid=banner-reserve]').exists()).toBe(false)
      expect(w.text()).toContain('维护通知')
      w.unmount()

      let fail!: (e: unknown) => void
      api.announcements.mockImplementation(() => new Promise((_, rej) => (fail = rej)))
      const again = await mountShell()
      expect(again.find('[data-testid=banner-reserve]').exists()).toBe(true)
      fail({ status: 500 })
      await flushPromises()
      expect(again.find('[data-testid=banner-reserve]').exists()).toBe(false)
      // A failure is not an answer: the memory keeps the banner.
      expect(JSON.parse(localStorage.getItem('aog:shell:5')!)).toMatchObject({ banner: true })
    } finally {
      vi.useRealTimers()
    }
  })

  it('hosted entry: a slow owned-accounts answer keeps the row; a failed config read releases it', async () => {
    vi.useFakeTimers()
    try {
      localStorage.setItem('aog:shell:5', JSON.stringify({ hosted: true }))
      let accounts!: (v: unknown[]) => void
      api.listOwnedAccounts.mockImplementation(() => new Promise((r) => (accounts = r)))
      let config!: (e: unknown) => void
      api.selfOnboardConfig.mockImplementation(() => new Promise((_, rej) => (config = rej)))
      const w = await mountShell()
      await vi.advanceTimersByTimeAsync(7000)
      expect(w.find('[data-testid=nav-hosted-reserve]').exists()).toBe(true)
      accounts([])
      await flushPromises()
      expect(w.find('[data-testid=nav-hosted-reserve]').exists()).toBe(true)
      config({ status: 503 })
      await flushPromises()
      expect(w.find('[data-testid=nav-hosted-reserve]').exists()).toBe(false)
      expect(JSON.parse(localStorage.getItem('aog:shell:5')!)).toMatchObject({ hosted: true })
    } finally {
      vi.useRealTimers()
    }
  })

  it('the account changes under a mounted shell: memory follows the new user, never written into the old one', async () => {
    const w = await mountShell()
    const auth = useAuthStore()
    // User 5's last answer had a banner.
    localStorage.setItem('aog:shell:5', JSON.stringify({ banner: true }))
    // Account switched in another tab: the stored token is someone else's; answers are not remembered for user 5.
    localStorage.setItem('auth_token', 'other-token')
    const { useNoticesStore } = await import('@/stores/notices')
    const notices = useNoticesStore()
    notices.reset()
    api.announcements.mockResolvedValue([])
    await notices.load()
    await flushPromises()
    expect(JSON.parse(localStorage.getItem('aog:shell:5')!)).toMatchObject({ banner: true })
    expect(localStorage.getItem('aog:shell:6')).toBeNull()

    // This tab now signs in as user 6 (same shell instance): its own memory, its own answers.
    localStorage.setItem('aog:shell:6', JSON.stringify({ banner: true }))
    let answer!: (v: UserAnnouncement[]) => void
    api.announcements.mockImplementation(() => new Promise((r) => (answer = r)))
    auth.token = 'token-6'
    localStorage.setItem('auth_token', 'token-6')
    auth.user = { id: 6, email: 'b@b.c' } as User
    notices.reset()
    void notices.load()
    await nextTick()
    expect(w.find('[data-testid=banner-reserve]').exists()).toBe(true)
    answer([])
    await flushPromises()
    expect(JSON.parse(localStorage.getItem('aog:shell:6')!)).toMatchObject({ banner: false })
    expect(JSON.parse(localStorage.getItem('aog:shell:5')!)).toMatchObject({ banner: true })
  })
})
