/**
 * Visitor analytics (admin settings analytics_ga_measurement_id / analytics_cf_beacon_token; '' = off).
 *
 * Privacy: addresses on this site can carry secrets in the query or fragment (reset-password token and email,
 * OAuth callback handoff, invite codes, redirect targets). What this module reports is never the address bar: it is
 * the matched route's path with no query and no fragment, the catch-all page as a fixed /404, and no referrer.
 *
 * Google Analytics 4: page views are sent here, one per finished navigation, and every event gtag sends on its own
 * (user_engagement, scroll, ...) carries the same clean page_location. Two "Enhanced measurement" features of the GA
 * data stream ignore that and read the browser directly (observed with gtag.js in Chrome, 2026-12):
 *   - "Page views → Page changes based on browser history events" sends its own page_view with the full address
 *     (query included) as page_location and the previous full address as page_referrer, and counts every
 *     navigation twice next to ours;
 *   - "Form interactions" sends form_start / form_submit with form_destination = the form's action, which for our
 *     forms (no action attribute) is the full address including query and fragment.
 * Other enhanced-measurement events carry their own URL fields the same way (outbound click link_url, e.g. a payment
 * or block-explorer link; file download URL; site search terms). So the operator switches the whole "Enhanced
 * measurement" master switch off in GA (Admin → Data streams) and leaves "User-provided data collection" off; the
 * admin settings hint says so. Our own page views do not depend on it. Nothing in gtag's page API can switch these
 * off from here.
 *
 * Cloudflare Web Analytics: the beacon (beacon.min.js, js version 2026.10.1) removes query, fragment and user info
 * from the location and referrer it reports (observed), for the first load and for client-side navigations
 * (`spa: true`). It reports the address bar's path as is, so an unknown path typed by the visitor is sent as typed
 * (GA gets /404 for it).
 */
import { START_LOCATION, type RouteLocationNormalized, type Router } from 'vue-router'

/** Only ASCII white space is trimmed (the server trims the same set). */
const ASCII_SPACE = /^[ \t\n\r\f\v]+|[ \t\n\r\f\v]+$/g
const GA_MEASUREMENT_ID = /^G-[A-Z0-9]{4,20}$/
const CF_BEACON_TOKEN = /^[a-f0-9]{32}$/

export const GTAG_SRC = 'https://www.googletagmanager.com/gtag/js'
export const CF_BEACON_SRC = 'https://static.cloudflareinsights.com/beacon.min.js'
/** Reported instead of the typed address when no page matches (it may be anything, even a pasted secret). */
export const NOT_FOUND_PATH = '/404'

/** The measurement ID when it is a valid GA4 ID (same rules as the server), else null. */
export function gaMeasurementId(raw: unknown): string | null {
  if (typeof raw !== 'string') return null
  const v = raw.replace(ASCII_SPACE, '').toUpperCase()
  return GA_MEASUREMENT_ID.test(v) ? v : null
}

/** The Cloudflare Web Analytics token when it is 32 hex digits (same rules as the server), else null. */
export function cfBeaconToken(raw: unknown): string | null {
  if (typeof raw !== 'string') return null
  const v = raw.replace(ASCII_SPACE, '').toLowerCase()
  return CF_BEACON_TOKEN.test(v) ? v : null
}

type RouteForAnalytics = Pick<RouteLocationNormalized, 'path' | 'matched'> & { name?: RouteLocationNormalized['name'] | null }

/**
 * The path reported for a route: the matched route's path without query or fragment; the catch-all page (or no
 * match) is NOT_FOUND_PATH. Route params here are only the OAuth provider (google|github) and a numeric order id.
 */
export function analyticsPath(route: RouteForAnalytics): string {
  if (route.matched.length === 0 || route.name === 'not-found') return NOT_FOUND_PATH
  // vue-router keeps query and hash out of `path`; cut anyway so nothing after them can ever be reported.
  const path = route.path.split(/[?#]/, 1)[0]
  return path.startsWith('/') ? path : NOT_FOUND_PATH
}

/** Absolute page_location for a route: this origin + analyticsPath. */
export function analyticsLocation(route: RouteForAnalytics, origin = window.location.origin): string {
  return origin + analyticsPath(route)
}

export interface AnalyticsSettings {
  analytics_ga_measurement_id?: string
  analytics_cf_beacon_token?: string
}

type Gtag = (...args: unknown[]) => void

declare global {
  interface Window {
    dataLayer?: unknown[]
  }
}

let started = false

/**
 * Loads the configured analytics once (nothing when both settings are empty or invalid). Never throws: a failure
 * here only means no analytics, never a broken page.
 */
export function initAnalytics(router: Router, settings: AnalyticsSettings | null | undefined): void {
  if (started) return
  try {
    const gaId = gaMeasurementId(settings?.analytics_ga_measurement_id)
    const cfToken = cfBeaconToken(settings?.analytics_cf_beacon_token)
    if (!gaId && !cfToken) return
    started = true
    if (cfToken) loadCloudflareBeacon(cfToken)
    if (gaId) loadGtag(router, gaId)
  } catch {
    // Analytics is optional.
  }
}

function appendScript(src: string, attrs: Record<string, string> = {}): void {
  const el = document.createElement('script')
  el.async = true
  el.src = src
  for (const [k, v] of Object.entries(attrs)) el.setAttribute(k, v)
  document.head.appendChild(el)
}

/** Cloudflare Web Analytics, following client-side navigations too (see the module comment for what it sends). */
function loadCloudflareBeacon(token: string): void {
  appendScript(CF_BEACON_SRC, { 'data-cf-beacon': JSON.stringify({ token, spa: true }) })
}

/**
 * gtag.js with the address taken out of its hands: page_location is always set from the route (before a
 * navigation commits, so any event gtag sends on its own carries the clean address too), page_referrer is always
 * empty (an external referrer is dropped; an in-site one could carry a query), and the automatic page view is off.
 */
function loadGtag(router: Router, id: string): void {
  window.dataLayer = window.dataLayer || []
  const gtag: Gtag = function () {
    // gtag.js expects the arguments object itself, not an array.
    window.dataLayer!.push(arguments)
  }
  const locationOf = (route: RouteForAnalytics) => analyticsLocation(route)
  const setLocation = (location: string) => gtag('set', { page_location: location, page_referrer: '' })

  // Before the first navigation finishes the current route is START_LOCATION: resolve the address bar instead
  // (only its path is used).
  const current = router.currentRoute.value
  const initial = current === START_LOCATION ? router.resolve(window.location.pathname) : current
  setLocation(locationOf(initial))
  gtag('js', new Date())
  // No page_location in the target config: config parameters outrank `set`, so automatic events would keep the
  // first page's address after client-side navigations. The global `set` above (updated before every
  // navigation) carries the sanitized address instead.
  gtag('config', id, { send_page_view: false })

  const pageView = (route: RouteForAnalytics) => {
    const location = locationOf(route)
    gtag('event', 'page_view', {
      page_location: location,
      page_path: analyticsPath(route),
      page_title: document.title,
      page_referrer: ''
    })
  }

  router.beforeResolve((to) => {
    try {
      setLocation(locationOf(to))
    } catch {
      // Analytics is optional.
    }
  })
  router.afterEach((to, _from, failure) => {
    try {
      if (failure) {
        // The navigation did not happen: point gtag back at the page still shown.
        setLocation(locationOf(router.currentRoute.value))
        return
      }
      pageView(to)
    } catch {
      // Analytics is optional.
    }
  })
  // The first navigation already finished (settings came from the API): count the page shown now.
  if (current !== START_LOCATION) pageView(current)

  appendScript(`${GTAG_SRC}?id=${encodeURIComponent(id)}`)
}

/** Tests only. */
export function resetAnalyticsForTest(): void {
  started = false
}
