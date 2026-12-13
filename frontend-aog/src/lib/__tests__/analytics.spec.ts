import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { createMemoryHistory, createRouter, type Router } from 'vue-router'
import { createPinia, setActivePinia } from 'pinia'
import { router as appRouter } from '@/router'
import {
  CF_BEACON_SRC,
  GTAG_SRC,
  analyticsLocation,
  analyticsPath,
  cfBeaconToken,
  gaMeasurementId,
  initAnalytics,
  resetAnalyticsForTest
} from '../analytics'
import cases from './analyticsIdCases.json'

const GA = 'G-TEST1234'
const CF = '0123456789abcdef0123456789abcdef'

describe('analytics settings checks (same cases as the server)', () => {
  it('accepts and normalizes what the server accepts', () => {
    for (const c of cases.ga.accept) expect(gaMeasurementId(c.in), JSON.stringify(c.in)).toBe(c.want || null)
    for (const c of cases.cf.accept) expect(cfBeaconToken(c.in), JSON.stringify(c.in)).toBe(c.want || null)
  })

  it('refuses what the server refuses', () => {
    for (const v of cases.ga.reject) expect(gaMeasurementId(v), JSON.stringify(v)).toBeNull()
    for (const v of cases.cf.reject) expect(cfBeaconToken(v), JSON.stringify(v)).toBeNull()
    for (const v of [undefined, null, 1, {}, ['G-TEST1234']]) {
      expect(gaMeasurementId(v)).toBeNull()
      expect(cfBeaconToken(v)).toBeNull()
    }
  })
})

describe('analyticsPath (the app routes)', () => {
  beforeEach(() => setActivePinia(createPinia()))

  const path = (to: string) => analyticsPath(appRouter.resolve(to))

  it('drops query and fragment', () => {
    expect(path('/reset-password?token=SECRET&email=a%40b.c#frag')).toBe('/reset-password')
    expect(path('/register?invite=SECRET&redirect=%2Fbilling%3Fx%3D1')).toBe('/register')
    expect(path('/login?redirect=%2Fkeys#x')).toBe('/login')
    expect(path('/billing/crypto/42?token=SECRET')).toBe('/billing/crypto/42')
  })

  it('keeps the provider callback path without its query or fragment', () => {
    expect(path('/auth/oauth/google/callback?state=SECRET#code=SECRET')).toBe('/auth/oauth/google/callback')
    expect(path('/auth/oauth/github/callback#error=x')).toBe('/auth/oauth/github/callback')
  })

  it('reports the not-found page as /404, never the typed path', () => {
    expect(path('/no-such-page-SECRET?x=SECRET#SECRET')).toBe('/404')
    expect(path('/auth/oauth/evil/callback')).toBe('/404')
    expect(path('/billing/crypto/abc')).toBe('/404')
    expect(analyticsPath({ name: undefined, path: '/x', matched: [] })).toBe('/404')
  })

  it('builds page_location from this origin', () => {
    expect(analyticsLocation(appRouter.resolve('/faq?q=SECRET#a'), 'https://ccyou.dev')).toBe('https://ccyou.dev/faq')
  })
})

describe('initAnalytics', () => {
  const Stub = { template: '<div />' }
  let router: Router

  function makeRouter(): Router {
    return createRouter({
      history: createMemoryHistory(),
      routes: [
        { path: '/', name: 'landing', component: Stub },
        { path: '/reset-password', name: 'reset', component: Stub },
        { path: '/register', name: 'register', component: Stub },
        { path: '/blocked', name: 'blocked', component: Stub, beforeEnter: () => false },
        { path: '/:pathMatch(.*)*', name: 'not-found', component: Stub }
      ]
    })
  }

  /** dataLayer entries as plain arrays (gtag pushes `arguments` objects). */
  const calls = () => (window.dataLayer ?? []).map((a) => Array.from(a as ArrayLike<unknown>))
  const scripts = () => Array.from(document.head.querySelectorAll('script'))
  const pageViews = () => calls().filter((c) => c[0] === 'event' && c[1] === 'page_view')

  beforeEach(() => {
    resetAnalyticsForTest()
    delete window.dataLayer
    document.head.innerHTML = ''
    document.title = 'T'
    router = makeRouter()
  })
  afterEach(() => {
    delete window.dataLayer
    document.head.innerHTML = ''
  })

  it('loads nothing when both settings are empty, absent or invalid', async () => {
    for (const s of [null, undefined, {}, { analytics_ga_measurement_id: '', analytics_cf_beacon_token: '' }, { analytics_ga_measurement_id: 'G-abc"><script>', analytics_cf_beacon_token: 'nope' }]) {
      initAnalytics(router, s)
    }
    await router.push('/register?invite=SECRET')
    expect(scripts()).toHaveLength(0)
    expect(window.dataLayer).toBeUndefined()
  })

  it('loads the Cloudflare beacon alone with only the token', () => {
    initAnalytics(router, { analytics_cf_beacon_token: ` ${CF.toUpperCase()} ` })
    const [s] = scripts()
    expect(scripts()).toHaveLength(1)
    expect(s.src).toBe(CF_BEACON_SRC)
    expect(s.async).toBe(true)
    expect(JSON.parse(s.getAttribute('data-cf-beacon')!)).toEqual({ token: CF, spa: true })
    expect(window.dataLayer).toBeUndefined()
  })

  it('starts once', () => {
    initAnalytics(router, { analytics_ga_measurement_id: GA, analytics_cf_beacon_token: CF })
    initAnalytics(router, { analytics_ga_measurement_id: GA, analytics_cf_beacon_token: CF })
    expect(scripts().map((s) => s.src)).toEqual([CF_BEACON_SRC, `${GTAG_SRC}?id=${GA}`])
  })

  it('configures gtag with a clean address, no referrer and no automatic page view, then sends one page view per navigation', async () => {
    const origin = window.location.origin
    await router.push('/reset-password?token=SECRET&email=a%40b.c#frag')
    initAnalytics(router, { analytics_ga_measurement_id: 'g-test1234' })

    expect(scripts().map((s) => s.src)).toEqual([`${GTAG_SRC}?id=${GA}`])
    const first = calls()
    expect(first[0]).toEqual(['set', { page_location: `${origin}/reset-password`, page_referrer: '' }])
    expect(first[1][0]).toBe('js')
    expect(first[1][1]).toBeInstanceOf(Date)
    // The address lives in the global `set` (updated per navigation), never in the target config, which would
    // outrank later `set` calls for automatic events.
    expect(first[2]).toEqual(['config', GA, { send_page_view: false }])
    // The page already shown when analytics started is counted once.
    expect(first[3]).toEqual(['event', 'page_view', { page_location: `${origin}/reset-password`, page_path: '/reset-password', page_title: 'T', page_referrer: '' }])
    expect(first).toHaveLength(4)

    await router.push('/register?invite=SECRET#x')
    await router.push('/no-such-SECRET?x=SECRET')
    const later = calls().slice(4)
    expect(later).toEqual([
      // Set before the navigation commits, so events gtag sends by itself carry the clean address too.
      ['set', { page_location: `${origin}/register`, page_referrer: '' }],
      ['event', 'page_view', { page_location: `${origin}/register`, page_path: '/register', page_title: 'T', page_referrer: '' }],
      ['set', { page_location: `${origin}/404`, page_referrer: '' }],
      ['event', 'page_view', { page_location: `${origin}/404`, page_path: '/404', page_title: 'T', page_referrer: '' }]
    ])
    expect(JSON.stringify(calls())).not.toMatch(/SECRET|frag|invite|token|#/)
  })

  it('counts the first navigation once when started before it finished', async () => {
    initAnalytics(router, { analytics_ga_measurement_id: GA })
    expect(pageViews()).toHaveLength(0)
    await router.push('/register?invite=SECRET')
    expect(pageViews()).toHaveLength(1)
    expect(pageViews()[0][2]).toMatchObject({ page_path: '/register' })
  })

  it('sends no page view for a navigation that did not happen and points gtag back at the page shown', async () => {
    await router.push('/register')
    initAnalytics(router, { analytics_ga_measurement_id: GA })
    const before = calls().length
    await router.push('/blocked?x=SECRET')
    const after = calls().slice(before)
    expect(after.filter((c) => c[0] === 'event')).toHaveLength(0)
    expect(after.at(-1)).toEqual(['set', { page_location: `${window.location.origin}/register`, page_referrer: '' }])
  })

  it('never throws into the app', async () => {
    Object.defineProperty(window, 'dataLayer', {
      configurable: true,
      get: () => ({ push: () => { throw new Error('boom') } }),
      set: () => undefined
    })
    try {
      expect(() => initAnalytics(router, { analytics_ga_measurement_id: GA })).not.toThrow()
      await expect(router.push('/register')).resolves.toBeUndefined()
    } finally {
      delete (window as any).dataLayer
    }
  })
})
