/**
 * Axios client for /api/v1.
 * - unwraps the { code, message, data } envelope
 * - attaches the bearer token, locale and timezone (GET)
 * - on 401 refreshes once (single flight) and replays queued requests
 */
import axios, { type AxiosError, type AxiosInstance, type AxiosResponse, type InternalAxiosRequestConfig } from 'axios'
import { getLocale, i18n } from '@/i18n'
import { timezone } from '@/lib/format'
import { clearSession, getRefreshToken, getToken, readUser, saveTokens } from './session'

export const API_BASE_URL = import.meta.env.VITE_API_BASE_URL || '/api/v1'

export interface ApiError {
  status: number
  code?: string | number
  /** Structured backend reason (e.g. INVITATION_CODE_INVALID), when present. */
  reason?: string
  /** Extra string details from the envelope (e.g. correlation_id), when present. */
  metadata?: Record<string, string>
  /** Seconds from a Retry-After header (429 / 503), when the server sent one. */
  retryAfter?: number
  /**
   * The server's own text. Kept for logs and tests only: it is English, may
   * come from an upstream, and is never shown (see errorMessage).
   */
  message: string
  error?: unknown
}

export const api: AxiosInstance = axios.create({
  baseURL: API_BASE_URL,
  timeout: 30000,
  headers: { 'Content-Type': 'application/json' }
})

let refreshing: Promise<string> | null = null

/** String-valued entries of an envelope `metadata` object; undefined when there are none. */
function stringMap(v: unknown): Record<string, string> | undefined {
  if (!v || typeof v !== 'object') return undefined
  const out: Record<string, string> = {}
  for (const [k, x] of Object.entries(v)) if (typeof x === 'string') out[k] = x
  return Object.keys(out).length ? out : undefined
}

/** Which session sent a request, so a late 401 is never replayed as someone else. */
type SessionTagged = InternalAxiosRequestConfig & { _retry?: boolean; _sentToken?: string | null; _sentUser?: number | null }

function storedUserId(): number | null {
  return readUser<{ id?: number }>()?.id ?? null
}

class SessionChanged extends Error {
  readonly code = 'SESSION_EXPIRED'
}

api.interceptors.request.use((config: InternalAxiosRequestConfig) => {
  const tagged = config as SessionTagged
  if (tagged._retry) {
    // A replay keeps the identity it was approved for. If the stored session
    // moved on (sign-out, other account) since, it must not go out at all.
    if (storedUserId() !== tagged._sentUser || getToken() !== tagged._sentToken) throw new SessionChanged('session changed')
  } else {
    const token = getToken()
    if (token) config.headers.Authorization = `Bearer ${token}`
    tagged._sentToken = token
    tagged._sentUser = storedUserId()
  }
  config.headers['Accept-Language'] = getLocale()
  if (config.method === 'get') {
    config.params = { ...(config.params || {}), timezone: timezone() }
  }
  return config
})

/**
 * Server clock estimate: the Date header of the latest answer (1 s resolution) plus the monotonic time elapsed
 * since it was received, so neither a wrong browser clock nor a clock change afterwards moves it. Before any
 * answer with a readable Date it falls back to the browser clock. Used where the browser clock must not decide
 * (a key's expiry).
 */
let serverAnchor: { serverMs: number; perfMs: number } | null = null
export function noteServerDate(header: unknown, receivedPerf = performance.now()): void {
  if (typeof header !== 'string' || !header) return
  const at = Date.parse(header)
  if (!Number.isNaN(at)) serverAnchor = { serverMs: at, perfMs: receivedPerf }
}
/** Now by the server's clock (estimate). */
export function serverNow(): number {
  return serverAnchor ? serverAnchor.serverMs + (performance.now() - serverAnchor.perfMs) : Date.now()
}

api.interceptors.response.use(
  (response: AxiosResponse) => {
    noteServerDate(response.headers?.['date'])
    const body = response.data as { code?: number; message?: string; reason?: unknown; metadata?: unknown; data?: unknown } | undefined
    if (body && typeof body === 'object' && 'code' in body) {
      if (body.code === 0) {
        response.data = body.data
      } else {
        return Promise.reject({
          status: response.status,
          code: body.code,
          reason: typeof body.reason === 'string' ? body.reason : undefined,
          metadata: stringMap(body.metadata),
          message: body.message || 'Unknown error'
        } satisfies ApiError)
      }
    }
    return response
  },
  async (error: AxiosError) => {
    if (error.code === 'ERR_CANCELED' || axios.isCancel(error)) return Promise.reject(error)
    if (error instanceof SessionChanged) return Promise.reject(SESSION_EXPIRED)
    if (!error.response) {
      // No answer at all (offline, timeout, connection reset): the request may or may not have arrived.
      return Promise.reject({ status: 0, code: 'NETWORK', message: 'network' } satisfies ApiError)
    }

    noteServerDate(error.response.headers?.['date'])
    const original = error.config as SessionTagged | undefined
    const { status } = error.response
    const data = (typeof error.response.data === 'object' && error.response.data !== null ? error.response.data : {}) as Record<string, any>
    const url = String(original?.url || '')
    const isAuthEndpoint = /\/auth\/(login|register|refresh)/.test(url)

    if (status === 401 && original && !isAuthEndpoint) {
      return handleUnauthorized(original)
    }

    return Promise.reject({
      status,
      code: data.code,
      reason: typeof data.reason === 'string' ? data.reason : undefined,
      metadata: stringMap(data.metadata),
      retryAfter: retryAfterSeconds(error.response.headers?.['retry-after']),
      error: data.error,
      message: data.message || data.detail || error.message
    } satisfies ApiError)
  }
)

const SESSION_EXPIRED: ApiError = { status: 401, code: 'SESSION_EXPIRED', message: 'session_expired' }

/**
 * 401 handling bound to the session that sent the request:
 * - same session: refresh once and replay; if that fails, sign out;
 * - same account, token rotated elsewhere (other tab / classic console): replay once with it;
 * - different account or signed out since: reject only — never replay, never clear the new session.
 */
async function handleUnauthorized(req: SessionTagged): Promise<unknown> {
  const sameAccount = () => storedUserId() !== null && storedUserId() === req._sentUser
  const replay = (token: string) => {
    req._retry = true
    req._sentToken = token
    req.headers.Authorization = `Bearer ${token}`
    return api(req)
  }

  const current = getToken()
  if (current !== req._sentToken) {
    if (current && !req._retry && sameAccount()) return replay(current)
    return Promise.reject(SESSION_EXPIRED)
  }
  if (!req._retry && getRefreshToken()) {
    try {
      const fresh = await refreshAccessToken()
      if (!sameAccount()) return Promise.reject(SESSION_EXPIRED)
      return replay(fresh)
    } catch {
      const now = getToken()
      if (now && now !== req._sentToken && sameAccount()) return replay(now)
    }
  }
  // Still the session that failed: it is gone.
  if (getToken() === req._sentToken) expireSession()
  return Promise.reject(SESSION_EXPIRED)
}

/** Single-flight refresh shared by the interceptor and the proactive timer. */
export function refreshAccessToken(): Promise<string> {
  if (refreshing) return refreshing
  const refreshToken = getRefreshToken()
  if (!refreshToken) return Promise.reject(new Error('no refresh token'))
  refreshing = axios
    .post(`${API_BASE_URL}/auth/refresh`, { refresh_token: refreshToken }, { headers: { 'Content-Type': 'application/json' } })
    .then((res) => {
      const body = res.data as { code: number; data?: { access_token: string; refresh_token: string; expires_in: number } }
      if (body.code !== 0 || !body.data) throw new Error('refresh failed')
      // Signed out (or another tab rotated the session) while this was in
      // flight: do not write a session back into storage.
      if (getRefreshToken() !== refreshToken) throw new Error('session changed')
      saveTokens(body.data.access_token, body.data.refresh_token, body.data.expires_in)
      return body.data.access_token
    })
    .finally(() => {
      refreshing = null
    })
  return refreshing
}

/** Pages that stay put when a stale session is cleared. */
const PUBLIC_PATHS = ['/', '/login', '/register', '/forgot-password', '/reset-password', '/key-usage', '/terms', '/faq', '/status']

/** Fired after the stored session is cleared; the auth store drops its in-memory copy. */
export const SESSION_EXPIRED_EVENT = 'aog:session-expired'

function expireSession(): void {
  const hadSession = !!getToken()
  clearSession()
  window.dispatchEvent(new Event(SESSION_EXPIRED_EVENT))
  if (hadSession) sessionStorage.setItem('auth_expired', '1')
  const here = window.location.pathname
  // The Google / GitHub callback page reports its own failures; bouncing it to /login would lose the hand-over.
  // A trailing slash is the same public page ("/status/" = "/status").
  if (!PUBLIC_PATHS.includes(here.replace(/\/+$/, '') || '/') && !here.startsWith('/auth/oauth/')) {
    const back = encodeURIComponent(`${here}${window.location.search}`)
    window.location.href = `/login?redirect=${back}`
  }
}

/** Retry-After as whole seconds (delta-seconds or an HTTP date); undefined when absent or unreadable. */
export function retryAfterSeconds(v: unknown, now = Date.now()): number | undefined {
  if (typeof v !== 'string' || !v.trim()) return undefined
  const raw = v.trim()
  if (/^\d+$/.test(raw)) return Number(raw)
  const at = Date.parse(raw)
  if (Number.isNaN(at)) return undefined
  return Math.max(0, Math.ceil((at - now) / 1000))
}

/** The structured reason of an API failure ('' when there is none). */
export function errorReason(err: unknown): string {
  const r = (err as Partial<ApiError> | undefined)?.reason
  return typeof r === 'string' ? r : ''
}

/**
 * The server answered and refused the request (a 4xx other than 408): nothing was written, the user can act on
 * it. Everything else (no answer, timeout, 5xx with or without a reason) is outcome unknown for a write.
 */
export function isRejected(err: unknown): boolean {
  const e = err as Partial<ApiError> | undefined
  if (e?.code === 'SESSION_EXPIRED') return true
  const s = e?.status
  return typeof s === 'number' && s >= 400 && s < 500 && s !== 408
}

/** A write whose result is not known: it may or may not have been applied (see isRejected). */
export function isOutcomeUnknown(err: unknown): boolean {
  return !isRejected(err)
}

/** "30 秒" / "5 分钟" for a wait in seconds, in the current locale. */
function waitText(seconds: number): string {
  const { t } = i18n.global
  if (seconds < 60) return t('apiErrors.waitSeconds', { n: Math.max(1, seconds) })
  if (seconds < 3600) return t('apiErrors.waitMinutes', { n: Math.ceil(seconds / 60) })
  return t('apiErrors.waitHours', { n: Math.ceil(seconds / 3600) })
}

/**
 * Text for a failed API call, in the user's language. The server's own message is never shown (it is English
 * and may come from an upstream): a known structured reason is translated through apiErrors.*, the session
 * expiry and a rate limit are said as such, anything else gets the call site's fallback. For a rate limit the
 * wait from Retry-After is added when the server sent one.
 */
export function errorMessage(err: unknown, fallback: string): string {
  const e = err as Partial<ApiError> | undefined
  const { t, te } = i18n.global
  if (e?.code === 'SESSION_EXPIRED') return t('auth.sessionExpired')
  if (e?.status === 0 && e.code === 'NETWORK') return t('apiErrors.network')
  const reason = errorReason(err)
  const known = !!reason && /^[A-Z0-9_]{1,80}$/.test(reason) && te(`apiErrors.${reason}`)
  if (e?.status === 429) {
    // A rate limit only says this attempt was limited: the cause, then when to try again.
    const cause = known ? t(`apiErrors.${reason}`) : t('apiErrors.tooManyRequests')
    const wait = typeof e.retryAfter === 'number' && e.retryAfter > 0 ? t('apiErrors.retryAfter', { wait: waitText(e.retryAfter) }) : t('apiErrors.tryLater')
    return `${cause}${wait}`
  }
  return known ? t(`apiErrors.${reason}`) : fallback
}

/**
 * A rate-limit refusal with its own wording: `cause` plus the wait from Retry-After when the server sent one,
 * else `withoutWait` (the full localized text, which already says when to try again).
 */
export function rateLimitText(err: unknown, cause: string, withoutWait: string): string {
  const e = err as Partial<ApiError> | undefined
  if (typeof e?.retryAfter === 'number' && e.retryAfter > 0) return `${cause}${i18n.global.t('apiErrors.retryAfter', { wait: waitText(e.retryAfter) })}`
  return withoutWait
}

/**
 * Text for a request that got no definite answer (see isRejected): the network text when nothing came back,
 * else `fallback`. A reason on a 5xx is not trusted to describe the outcome.
 */
export function unknownOutcomeMessage(err: unknown, fallback: string): string {
  const e = err as Partial<ApiError> | undefined
  return e?.status === 0 && e.code === 'NETWORK' ? i18n.global.t('apiErrors.network') : fallback
}

/**
 * Text for a failed write. A refusal (isRejected) is said like errorMessage(err, rejected); an unknown outcome
 * gets `unknown`, which must tell the user how to check the result (refresh a list, look at records), never to
 * simply retry an operation that is not idempotent.
 */
export function writeErrorMessage(err: unknown, texts: { rejected: string; unknown: string }): string {
  return isRejected(err) ? errorMessage(err, texts.rejected) : texts.unknown
}
