import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount, RouterLinkStub } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { i18n } from '@/i18n'
import { useAppStore } from '@/stores/app'
import { useAuthStore } from '@/stores/auth'
import type { PublicSettings, User } from '@/types'
import { SESSION_KEYS } from '@/api/session'
import StatusView from '../StatusView.vue'

type Reply = { status: number; body?: unknown } | 'network'

const GEN = '2026-12-05T07:00:00Z'

function snapshot(over: Record<string, unknown> = {}) {
  return {
    generated_at: GEN,
    maintenance: { active: false, message: '' },
    notice: null,
    tiers: [
      { id: 1, name: 'Pro', state: 'available' },
      { id: 2, name: 'Max', state: 'busy' },
      { id: 3, name: 'Ultra', state: 'closed' },
      { id: 4, name: 'Team', state: 'unknown' }
    ],
    ...over
  }
}

const ok = (data: unknown): Reply => ({ status: 200, body: { code: 0, message: 'success', data } })

function respond(r: Reply): Promise<Response> {
  if (r === 'network') return Promise.reject(new TypeError('Failed to fetch'))
  const text = typeof r.body === 'string' ? r.body : JSON.stringify(r.body ?? {})
  return Promise.resolve(new Response(text, { status: r.status, headers: { 'Content-Type': 'application/json' } }))
}

let fetchMock: ReturnType<typeof vi.fn>

function queue(...replies: Reply[]) {
  for (const r of replies) fetchMock.mockImplementationOnce(() => respond(r))
}

function mountStatus() {
  const pinia = createPinia()
  setActivePinia(pinia)
  useAppStore().settings = { site_name: 'CCYou.dev' } as PublicSettings
  return mount(StatusView, { global: { plugins: [pinia, i18n], stubs: { RouterLink: RouterLinkStub, StatusAvailability: true } } })
}

const chips = (w: ReturnType<typeof mountStatus>) => w.findAll('[data-test="chip"]').map((c) => [c.attributes('data-state'), c.text()])

describe('StatusView', () => {
  enableAutoUnmount(afterEach)
  beforeEach(() => {
    i18n.global.locale.value = 'en'
    fetchMock = vi.fn()
    vi.stubGlobal('fetch', fetchMock)
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout', 'setInterval', 'clearInterval', 'Date'] })
    vi.setSystemTime(new Date('2026-12-05T07:03:00Z'))
  })
  afterEach(() => {
    vi.useRealTimers()
    vi.unstubAllGlobals()
    localStorage.clear()
  })

  it('renders every state with its short text label and no decorative dots', async () => {
    queue(ok(snapshot()))
    const w = mountStatus()
    await flushPromises()
    expect(chips(w)).toEqual([
      ['available', 'Available'],
      ['busy', 'Full'],
      ['closed', 'Paused'],
      ['unknown', 'Unverified']
    ])
    expect(w.find('.dot').exists()).toBe(false)
    expect(w.find('h2').text()).toBe('Pool availability')
    expect(w.find('[data-test="section-note"]').text()).toBe('Status reflects open slots for new devices.')
    expect(w.find('[data-test="scope-note"]').text()).toContain('Claude Code · Codex')
    expect(w.find('[data-test="scope-note"]').text()).not.toContain('Antigravity')
    expect(w.find('[data-test="scope-note"]').text()).not.toContain('Grok')
    expect(w.findAll('[data-test="platform-heading"]')).toHaveLength(0)
    expect(w.find('[data-test="checked"]').text()).toMatch(/^Checked at .*3 min ago/)
    expect(w.find('[data-test="footnote"]').text()).toContain("Your key's plan, max price and model also decide")
  })

  it('includes enabled Antigravity and Grok tools in the scope note and groups multi-platform tiers', async () => {
    queue(
      ok(
        snapshot({
          tiers: [
            { id: 22, platform: 'grok', name: 'Grok Pro', state: 'available' },
            { id: 1, platform: 'anthropic', name: 'Pro/Standard', state: 'available' },
            { id: 16, platform: 'openai', name: 'Codex Plus', state: 'busy' },
            { id: 20, platform: 'antigravity', name: 'Antigravity Pro', state: 'closed' }
          ]
        })
      )
    )
    const pinia = createPinia()
    setActivePinia(pinia)
    useAppStore().settings = {
      site_name: 'CCYou.dev',
      antigravity_user_visible_enabled: true,
      grok_user_visible_enabled: true
    } as PublicSettings
    const w = mount(StatusView, { global: { plugins: [pinia, i18n], stubs: { RouterLink: RouterLinkStub, StatusAvailability: true } } })
    await flushPromises()
    expect(w.find('[data-test="scope-note"]').text()).toContain('Claude Code · Codex · Antigravity · Grok')
    const headings = w.findAll('[data-test="platform-heading"]')
    expect(headings.map((h) => h.text())).toEqual(['Claude Code', 'Codex', 'Antigravity', 'Grok'])
    for (const h of headings) expect(h.classes()).not.toContain('uppercase')
    expect(w.findAll('[data-test="tier"]').map((t) => t.text())).toEqual([
      expect.stringContaining('Pro/Standard'),
      expect.stringContaining('Codex Plus'),
      expect.stringContaining('Antigravity Pro'),
      expect.stringContaining('Grok Pro')
    ])
  })

  it('renders the zh labels', async () => {
    i18n.global.locale.value = 'zh'
    queue(ok(snapshot()))
    const w = mountStatus()
    await flushPromises()
    expect(chips(w).map((c) => c[1])).toEqual(['有空位', '已满', '暂停接入', '待确认'])
    expect(w.find('h2').text()).toBe('号池接入状态')
    expect(w.find('[data-test="section-note"]').text()).toBe('以下状态指新设备接入空位。')
  })

  it('shows an unrecognised state string as unknown, never as available', async () => {
    queue(ok(snapshot({ tiers: [{ id: 9, name: 'New', state: 'degraded' }] })))
    const w = mountStatus()
    await flushPromises()
    expect(chips(w)).toEqual([['unknown', 'Unverified']])
  })

  it('says no plans are listed for an empty tier list', async () => {
    queue(ok(snapshot({ tiers: [] })))
    const w = mountStatus()
    await flushPromises()
    expect(w.find('[data-test="empty"]').text()).toBe('No plans are listed right now.')
    expect(w.findAll('[data-test="tier"]')).toHaveLength(0)
  })

  it('404 means the site has no status page', async () => {
    queue({ status: 404, body: { code: 404, message: 'not found' } })
    const w = mountStatus()
    await flushPromises()
    expect(w.find('[data-test="disabled"]').text()).toBe("Status page isn't available on this site.")
    expect(w.find('[data-test="chip"]').exists()).toBe(false)
  })

  const failures: [string, Reply][] = [
    ['503', { status: 503, body: { code: 503, reason: 'STATUS_UNAVAILABLE', message: 'unavailable' } }],
    ['network error', 'network'],
    ['non-JSON body', { status: 200, body: '<html>oops</html>' }],
    ['code != 0 envelope', { status: 200, body: { code: 500, message: 'x' } }],
    ['missing generated_at', ok({ ...snapshot(), generated_at: undefined })],
    ['tiers not an array', ok({ ...snapshot(), tiers: { a: 1 } })],
    ['tier without state', ok(snapshot({ tiers: [{ id: 1, name: 'Pro' }] }))],
    ['maintenance missing', ok({ ...snapshot(), maintenance: undefined })],
    ['notice text not a string', ok(snapshot({ notice: { text: 5, starts_at: null, ends_at: null } }))],
    ['date-only generated_at', ok(snapshot({ generated_at: '2026-12-05' }))],
    ['zone-less generated_at', ok(snapshot({ generated_at: '2026-12-05T07:00:00' }))],
    ['maintenance.message missing', ok(snapshot({ maintenance: { active: false } }))],
    ['notice field missing', ok((({ notice: _n, ...rest }) => rest)(snapshot()))],
    ['notice window end missing', ok(snapshot({ notice: { text: 'x', starts_at: null } }))],
    ['notice window not a time', ok(snapshot({ notice: { text: 'x', starts_at: 'soon', ends_at: null } }))],
    ['well-formed but impossible time (Feb 30)', ok(snapshot({ generated_at: '2026-02-30T07:00:00Z' }))],
    ['well-formed but impossible time (24:00:00)', ok(snapshot({ generated_at: '2026-12-05T24:00:00Z' }))],
    ['maintenance with a non-closed tier', ok(snapshot({ maintenance: { active: true, message: '' }, tiers: [{ id: 1, name: 'Pro', state: 'available' }] }))],
    ['maintenance with an unrecognised tier state', ok(snapshot({ maintenance: { active: true, message: '' }, tiers: [{ id: 1, name: 'Pro', state: 'new' }] }))]
  ]
  for (const [name, reply] of failures) {
    it(`${name}: shows the could-not-verify error with Retry, never a state`, async () => {
      queue(reply, ok(snapshot()))
      const w = mountStatus()
      await flushPromises()
      expect(w.find('[data-test="error"]').text()).toContain("We couldn't verify the status right now.")
      expect(w.find('[data-test="chip"]').exists()).toBe(false)
      await w.find('[data-test="retry"]').trigger('click')
      await flushPromises()
      expect(w.find('[data-test="error"]').exists()).toBe(false)
      expect(w.findAll('[data-test="chip"]')).toHaveLength(4)
    })
  }

  it('sends no Authorization header, no cookies and no timezone param, even when signed in', async () => {
    localStorage.setItem(SESSION_KEYS.token, 'tok')
    queue(ok(snapshot()))
    const pinia = createPinia()
    setActivePinia(pinia)
    const auth = useAuthStore()
    auth.token = 'tok'
    auth.user = { id: 1, email: 'a@b.c' } as User
    mount(StatusView, { global: { plugins: [pinia, i18n], stubs: { RouterLink: RouterLinkStub, StatusAvailability: true } } })
    await flushPromises()
    expect(fetchMock).toHaveBeenCalledTimes(1)
    const [url, init] = fetchMock.mock.calls[0] as [string, RequestInit]
    expect(url).toBe('/api/v1/status')
    expect(url).not.toContain('?')
    expect(init.credentials).toBe('omit')
    const headers = new Headers(init.headers)
    expect(headers.has('Authorization')).toBe(false)
    expect([...headers.keys()]).toEqual(['accept'])
  })

  it('a failed refresh keeps the last data, marks it stale and does not re-stamp it', async () => {
    queue(ok(snapshot()), { status: 503, body: { code: 503 } })
    const w = mountStatus()
    await flushPromises()
    const before = w.find('[data-test="checked"]').text()
    vi.advanceTimersByTime(60_000)
    await flushPromises()
    expect(fetchMock).toHaveBeenCalledTimes(2)
    expect(chips(w)).toHaveLength(4)
    const stale = w.find('[data-test="stale"]').text()
    expect(stale).toMatch(/^Refresh failed; last checked .*\.$/)
    // Same snapshot time as before (only the relative part ages).
    const abs = (s: string) => s.replace(/^(Checked at|Refresh failed; last checked) /, '').replace(/ \(.*$/, '')
    expect(abs(stale)).toBe(abs(before))
    expect(stale).toContain('4 min ago')
    // No current-looking (green) state survives a failed refresh.
    for (const c of w.findAll('[data-test="chip"]')) {
      expect(c.classes()).not.toContain('tag-ok')
      expect(c.text()).toMatch(/^Last check: /)
    }
    expect(w.find('[data-test="chip"]').text()).toBe('Last check: Available')
  })

  it('refreshes every 60 s only while the tab is visible', async () => {
    queue(ok(snapshot()), ok(snapshot()))
    mountStatus()
    await flushPromises()
    const vis = vi.spyOn(document, 'visibilityState', 'get').mockReturnValue('hidden')
    vi.advanceTimersByTime(60_000)
    await flushPromises()
    expect(fetchMock).toHaveBeenCalledTimes(1)
    vis.mockReturnValue('visible')
    document.dispatchEvent(new Event('visibilitychange'))
    await flushPromises()
    expect(fetchMock).toHaveBeenCalledTimes(2)
    vis.mockRestore()
  })

  it('schedules the next read 60 s after a Retry, not on the mount clock', async () => {
    queue('network', ok(snapshot()), ok(snapshot()))
    const w = mountStatus()
    await flushPromises()
    vi.advanceTimersByTime(30_000)
    await w.find('[data-test="retry"]').trigger('click')
    await flushPromises()
    expect(fetchMock).toHaveBeenCalledTimes(2)
    vi.advanceTimersByTime(59_000)
    await flushPromises()
    expect(fetchMock).toHaveBeenCalledTimes(2)
    vi.advanceTimersByTime(1_000)
    await flushPromises()
    expect(fetchMock).toHaveBeenCalledTimes(3)
  })

  it('a 404 after data clears the old rows, and keeps probing so re-enabling recovers', async () => {
    queue(ok(snapshot()), { status: 404, body: { code: 404 } }, ok(snapshot()))
    const w = mountStatus()
    await flushPromises()
    vi.advanceTimersByTime(60_000)
    await flushPromises()
    expect(w.find('[data-test="disabled"]').exists()).toBe(true)
    expect(w.find('[data-test="chip"]').exists()).toBe(false)
    vi.advanceTimersByTime(60_000)
    await flushPromises()
    expect(w.findAll('[data-test="chip"]')).toHaveLength(4)
  })

  it('keeps Retry disabled while the newest read is still pending, even if an older one answers', async () => {
    let releaseNew!: (r: Response) => void
    queue('network')
    const w = mountStatus()
    await flushPromises()
    let releaseOld!: (r: Response) => void
    fetchMock.mockImplementationOnce(() => new Promise<Response>((res) => (releaseOld = res)))
    fetchMock.mockImplementationOnce(() => new Promise<Response>((res) => (releaseNew = res)))
    await w.find('[data-test="retry"]').trigger('click')
    vi.advanceTimersByTime(60_000)
    await flushPromises()
    expect(fetchMock).toHaveBeenCalledTimes(3)
    releaseOld(new Response(JSON.stringify({ code: 0, data: snapshot() }), { status: 200 }))
    await flushPromises()
    expect(w.find('[data-test="retry"]').attributes('disabled')).toBeDefined()
    expect(w.find('[data-test="chip"]').exists()).toBe(false)
    releaseNew(new Response(JSON.stringify({ code: 0, data: snapshot({ tiers: [] }) }), { status: 200 }))
    await flushPromises()
    expect(w.find('[data-test="empty"]').exists()).toBe(true)
  })

  it('stops reading after unmount', async () => {
    let release!: (r: Response) => void
    fetchMock.mockImplementationOnce(() => new Promise<Response>((res) => (release = res)))
    const w = mountStatus()
    await flushPromises()
    w.unmount()
    vi.advanceTimersByTime(180_000)
    document.dispatchEvent(new Event('visibilitychange'))
    release(new Response(JSON.stringify({ code: 0, data: snapshot() }), { status: 200 }))
    await flushPromises()
    expect(fetchMock).toHaveBeenCalledTimes(1)
  })

  it('greys a 200 whose sample is older than 5 minutes, every time it is served', async () => {
    const old = snapshot({ generated_at: '2026-12-05T06:53:00Z' }) // 10 min before "now"
    queue(ok(old), ok(old))
    const w = mountStatus()
    await flushPromises()
    for (let round = 0; round < 2; round++) {
      if (round > 0) {
        vi.advanceTimersByTime(60_000)
        await flushPromises()
      }
      expect(w.find('[data-test="stale"]').text()).toMatch(/^This check is out of date; last checked .*1[01] min ago/)
      expect(w.find('[data-test="checked"]').exists()).toBe(false)
      for (const c of w.findAll('[data-test="chip"]')) {
        expect(c.classes()).not.toContain('tag-ok')
        expect(c.text()).toMatch(/^Last check: /)
      }
    }
    expect(fetchMock).toHaveBeenCalledTimes(2)
  })

  it('a tab back after hours greys old greens before the new read answers, then shows the fresh one normally', async () => {
    queue(ok(snapshot()))
    const w = mountStatus()
    await flushPromises()
    expect(w.find('[data-test="chip"]').classes()).toContain('tag-ok')
    const vis = vi.spyOn(document, 'visibilityState', 'get').mockReturnValue('hidden')
    vi.advanceTimersByTime(3 * 3600_000)
    await flushPromises()
    expect(fetchMock).toHaveBeenCalledTimes(1)
    let release!: (r: Response) => void
    fetchMock.mockImplementationOnce(() => new Promise<Response>((res) => (release = res)))
    vis.mockReturnValue('visible')
    document.dispatchEvent(new Event('visibilitychange'))
    await flushPromises()
    expect(fetchMock).toHaveBeenCalledTimes(2)
    expect(w.find('[data-test="chip"]').classes()).not.toContain('tag-ok')
    expect(w.find('[data-test="stale"]').text()).toMatch(/out of date/)
    release(new Response(JSON.stringify({ code: 0, data: snapshot({ generated_at: new Date(Date.now() - 30_000).toISOString() }) }), { status: 200 }))
    await flushPromises()
    expect(w.find('[data-test="chip"]').classes()).toContain('tag-ok')
    expect(w.find('[data-test="chip"]').text()).toBe('Available')
    expect(w.find('[data-test="stale"]').exists()).toBe(false)
    vis.mockRestore()
  })

  it('mounted in a hidden tab, reads nothing until first shown, then once', async () => {
    const vis = vi.spyOn(document, 'visibilityState', 'get').mockReturnValue('hidden')
    queue(ok(snapshot()))
    const w = mountStatus()
    await flushPromises()
    vi.advanceTimersByTime(120_000)
    await flushPromises()
    expect(fetchMock).not.toHaveBeenCalled()
    expect(w.find('[data-test="loading"]').exists()).toBe(true)
    vis.mockReturnValue('visible')
    document.dispatchEvent(new Event('visibilitychange'))
    document.dispatchEvent(new Event('visibilitychange'))
    await flushPromises()
    expect(fetchMock).toHaveBeenCalledTimes(1)
    expect(w.findAll('[data-test="chip"]')).toHaveLength(4)
    vis.mockRestore()
  })

  it('dates the maintenance banner when stale and hides a notice whose window has ended', async () => {
    queue(
      ok(snapshot({ maintenance: { active: true, message: 'Upgrading' }, tiers: [{ id: 1, name: 'Pro', state: 'closed' }] })),
      { status: 503, body: { code: 503 } }
    )
    const w = mountStatus()
    await flushPromises()
    expect(w.find('[data-test="maintenance-asof"]').exists()).toBe(false)
    vi.advanceTimersByTime(60_000)
    await flushPromises()
    expect(w.find('[data-test="maintenance-asof"]').text()).toMatch(/^As of /)
    w.unmount()

    queue(ok(snapshot({ notice: { text: 'over', starts_at: null, ends_at: '2026-12-05T07:02:00Z' } })))
    const v = mountStatus()
    await flushPromises()
    expect(v.find('[data-test="notice"]').exists()).toBe(false)
  })

  it('drops an older response that answers after a newer one', async () => {
    let releaseOld!: (r: Response) => void
    fetchMock.mockImplementationOnce(() => new Promise<Response>((res) => (releaseOld = res)))
    queue(ok(snapshot({ generated_at: '2026-12-05T07:02:00Z', tiers: [{ id: 1, name: 'Pro', state: 'busy' }] })))
    const w = mountStatus()
    await flushPromises()
    // First read still pending: Retry is not shown in loading, so trigger the timer-driven refresh.
    vi.advanceTimersByTime(60_000)
    await flushPromises()
    expect(chips(w)).toEqual([['busy', 'Full']])
    releaseOld(new Response(JSON.stringify({ code: 0, data: snapshot({ tiers: [{ id: 1, name: 'Pro', state: 'available' }] }) }), { status: 200 }))
    await flushPromises()
    expect(chips(w)).toEqual([['busy', 'Full']])
  })

  it('renders maintenance and notice text literally, with the window in local time and UTC', async () => {
    const html = '<img src=x onerror=alert(1)><b>bold</b>'
    queue(
      ok(
        snapshot({
          maintenance: { active: true, message: html },
          notice: { text: html, starts_at: '2026-12-05T06:00:00Z', ends_at: '2026-12-05T09:30:00Z' },
          tiers: [{ id: 1, name: 'Pro', state: 'closed' }]
        })
      )
    )
    const w = mountStatus()
    await flushPromises()
    const m = w.find('[data-test="maintenance"]')
    expect(m.text()).toContain('Maintenance in progress')
    expect(m.text()).toContain(html)
    expect(m.find('img').exists()).toBe(false)
    const n = w.find('[data-test="notice-text"]')
    expect(n.text()).toBe(html)
    expect(n.find('b').exists()).toBe(false)
    expect(w.find('[data-test="notice-window"]').text()).toMatch(/^From .*\(2026-12-05 06:00 UTC\) to .*\(2026-12-05 09:30 UTC\)$/)
  })

  it('makes no uptime or SLA promise', async () => {
    for (const locale of ['en', 'zh'] as const) {
      i18n.global.locale.value = locale
      queue(ok(snapshot()))
      const w = mountStatus()
      await flushPromises()
      expect(w.text()).not.toMatch(/\bSLA\b|uptime|guarantee|保证|承诺|可用率/i)
      w.unmount()
    }
  })
})

describe('StatusView availability section', () => {
  beforeEach(() => {
    i18n.global.locale.value = 'en'
  })
  afterEach(() => {
    vi.unstubAllGlobals()
  })

  function mountWith(settings: Partial<PublicSettings>) {
    const fetchByUrl = vi.fn((url: string) =>
      url.endsWith('/status/availability')
        ? respond({ status: 404, body: { code: 404 } })
        : respond(ok(snapshot()))
    )
    vi.stubGlobal('fetch', fetchByUrl)
    const pinia = createPinia()
    setActivePinia(pinia)
    useAppStore().settings = { site_name: 'CCYou.dev', ...settings } as PublicSettings
    const w = mount(StatusView, { global: { plugins: [pinia, i18n], stubs: { RouterLink: RouterLinkStub } } })
    return { w, fetchByUrl }
  }

  it('is probed once /status answers, even when the page was opened before the status page was switched on', async () => {
    const { w, fetchByUrl } = mountWith({})
    await flushPromises()
    await flushPromises()
    expect(fetchByUrl.mock.calls.some((c) => String(c[0]).endsWith('/status/availability'))).toBe(true)
    expect(w.find('[data-test="availability"]').exists()).toBe(false)
    w.unmount()
  })

  it('is probed while its public switch is off (so switching it on needs no reload); a 404 shows nothing', async () => {
    const { w, fetchByUrl } = mountWith({ status_page_enabled: true })
    await flushPromises()
    await flushPromises()
    expect(fetchByUrl.mock.calls.some((c) => String(c[0]).endsWith('/status/availability'))).toBe(true)
    expect(w.find('[data-test="availability"]').exists()).toBe(false)
    w.unmount()
  })

  it('is read when on, and a 404 renders nothing', async () => {
    const { w, fetchByUrl } = mountWith({ status_page_enabled: true, status_availability_enabled: true })
    await flushPromises()
    await flushPromises()
    expect(fetchByUrl.mock.calls.some((c) => String(c[0]).endsWith('/status/availability'))).toBe(true)
    expect(w.find('[data-test="availability"]').exists()).toBe(false)
    expect(w.findAll('[data-test="tier"]')).toHaveLength(4)
    w.unmount()
  })
})
