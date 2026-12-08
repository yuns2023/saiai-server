import { afterEach, describe, expect, it } from 'vitest'
import { AxiosError, type AxiosAdapter } from 'axios'
import { i18n } from '@/i18n'
import { api, errorMessage, isOutcomeUnknown, isRejected, retryAfterSeconds, writeErrorMessage } from '../client'

const SERVER_TEXT = 'invalid email or password (raw server text)'

afterEach(() => {
  i18n.global.locale.value = 'en'
})

describe('errorMessage never shows server text', () => {
  it('translates a known reason in the current language', () => {
    const e = { status: 401, reason: 'INVALID_CREDENTIALS', message: SERVER_TEXT }
    i18n.global.locale.value = 'zh'
    expect(errorMessage(e, '登录失败')).toBe('邮箱或密码不正确。')
    i18n.global.locale.value = 'en'
    expect(errorMessage(e, 'Sign-in failed')).toBe('Wrong email or password.')
  })

  it('an unknown reason, a missing reason, a 5xx or a non-API error gets the call site fallback', () => {
    for (const e of [
      { status: 400, reason: 'SOMETHING_NEW', message: SERVER_TEXT },
      { status: 400, message: SERVER_TEXT },
      { status: 500, message: 'internal error' },
      { status: 502, reason: 'UPSTREAM', message: SERVER_TEXT },
      { status: 400, reason: 'lower_case_or<script>', message: SERVER_TEXT },
      new Error(SERVER_TEXT),
      'just a string',
      undefined
    ]) {
      expect(errorMessage(e, 'Fallback.')).toBe('Fallback.')
    }
  })

  it('says network failures and an expired session as such', () => {
    expect(errorMessage({ status: 0, code: 'NETWORK', message: 'network' }, 'Fallback.')).toBe(i18n.global.t('apiErrors.network'))
    expect(errorMessage({ status: 401, code: 'SESSION_EXPIRED', message: 'session_expired' }, 'Fallback.')).toBe(i18n.global.t('auth.sessionExpired'))
  })

  it('a rate limit says the cause and the wait from Retry-After, never "rejected for good"', () => {
    i18n.global.locale.value = 'zh'
    expect(errorMessage({ status: 429, message: SERVER_TEXT }, 'x')).toBe('请求太频繁。请稍后再试。')
    expect(errorMessage({ status: 429, message: SERVER_TEXT, retryAfter: 30 }, 'x')).toBe('请求太频繁。30 秒后可以再试。')
    expect(errorMessage({ status: 429, reason: 'REDEEM_RATE_LIMITED', message: SERVER_TEXT, retryAfter: 600 }, 'x')).toBe('兑换失败次数太多。10 分钟后可以再试。')
    i18n.global.locale.value = 'en'
    expect(errorMessage({ status: 429, reason: 'TOTP_TOO_MANY_ATTEMPTS', message: SERVER_TEXT }, 'x')).toBe('Too many wrong codes. Try again later.')
    expect(errorMessage({ status: 429, message: SERVER_TEXT, retryAfter: 7200 }, 'x')).toBe('Too many requests. You can try again in 2 h.')
  })
})

describe('write outcome: rejected vs unknown', () => {
  const cases: Array<[unknown, boolean]> = [
    [{ status: 400, reason: 'API_KEY_NAME_TOO_LONG', message: '' }, true],
    [{ status: 400, message: 'Invalid request: binding' }, true],
    [{ status: 403, reason: 'GROUP_NOT_ALLOWED', message: '' }, true],
    [{ status: 404, message: '' }, true],
    [{ status: 409, reason: 'REDEEM_CODE_LOCKED', message: '' }, true],
    [{ status: 429, message: '' }, true],
    [{ status: 401, code: 'SESSION_EXPIRED', message: '' }, true],
    [{ status: 0, code: 'NETWORK', message: 'network' }, false],
    [{ status: 408, message: '' }, false],
    [{ status: 500, message: 'internal error' }, false],
    [{ status: 500, reason: 'TOTP_VERIFY_ERROR', message: '' }, false],
    [{ status: 502, message: '' }, false],
    [{ status: 503, reason: 'CRYPTO_PAY_DISABLED', message: '' }, false],
    [{ status: 504, message: '' }, false],
    [new Error('canceled'), false],
    [undefined, false]
  ]
  it.each(cases)('%j rejected=%s', (e, rejected) => {
    expect(isRejected(e)).toBe(rejected)
    expect(isOutcomeUnknown(e)).toBe(!rejected)
    expect(writeErrorMessage(e, { rejected: 'R', unknown: 'U' })).toBe(rejected ? errorMessage(e, 'R') : 'U')
  })
})

describe('Retry-After', () => {
  it('reads delta-seconds and HTTP dates; ignores junk', () => {
    const now = Date.parse('2026-12-08T00:00:00Z')
    expect(retryAfterSeconds('120', now)).toBe(120)
    expect(retryAfterSeconds(' 5 ', now)).toBe(5)
    expect(retryAfterSeconds('Tue, 08 Dec 2026 00:01:00 GMT', now)).toBe(60)
    expect(retryAfterSeconds('Mon, 07 Dec 2026 00:00:00 GMT', now)).toBe(0)
    expect(retryAfterSeconds('soon', now)).toBeUndefined()
    expect(retryAfterSeconds(undefined, now)).toBeUndefined()
  })

  it('the client keeps the header on a 429 and never needs the message', async () => {
    const adapter: AxiosAdapter = async (config) => {
      const res = { data: { code: 429, message: 'slow down (raw)' }, status: 429, statusText: '', headers: { 'retry-after': '45' }, config }
      throw new AxiosError('failed', 'ERR_BAD_REQUEST', config, null, res)
    }
    const err = await api.post('/x', {}, { adapter }).catch((e: unknown) => e)
    expect(err).toMatchObject({ status: 429, retryAfter: 45 })
    i18n.global.locale.value = 'en'
    expect(errorMessage(err, 'x')).toBe('Too many requests. You can try again in 45 s.')
  })
})

describe('server clock and rate-limit text', () => {
  it('serverNow follows the Date header offset', async () => {
    const { noteServerDate, serverNow } = await import('../client')
    const now = Date.now()
    noteServerDate(new Date(now + 3600_000).toUTCString(), performance.now())
    expect(Math.abs(serverNow() - (Date.now() + 3600_000))).toBeLessThan(2000)
    noteServerDate('not a date')
    expect(Math.abs(serverNow() - (Date.now() + 3600_000))).toBeLessThan(2000)
    noteServerDate(new Date().toUTCString())
    expect(Math.abs(serverNow() - Date.now())).toBeLessThan(2000)
  })

  it('rateLimitText: cause + wait with Retry-After, else the full text', async () => {
    const { rateLimitText } = await import('../client')
    i18n.global.locale.value = 'en'
    expect(rateLimitText({ status: 429, retryAfter: 90 }, 'Too many.', 'Too many. Try later.')).toBe('Too many. You can try again in 2 min.')
    expect(rateLimitText({ status: 429 }, 'Too many.', 'Too many. Try later.')).toBe('Too many. Try later.')
  })
})
