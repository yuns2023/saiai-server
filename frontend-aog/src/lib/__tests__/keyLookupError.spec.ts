import { describe, expect, it } from 'vitest'
import { i18n } from '@/i18n'
import { keyLookupErrorText } from '../keyLookupError'

const t = (k: string, v?: Record<string, unknown>) => (v ? i18n.global.t(k, v) : i18n.global.t(k))
const RAW = 'Invalid API key (raw English from the server)'

describe('keyLookupErrorText', () => {
  it('maps the top-level code first, then error.code / error.type, then the HTTP status; never the message', () => {
    i18n.global.locale.value = 'zh'
    const cases: Array<[number, unknown, string]> = [
      [401, { code: 'INVALID_API_KEY', message: RAW, error: { code: 'INVALID_API_KEY', type: 'authentication_error', message: RAW } }, '没有这个 Key，请检查是否复制完整。'],
      [401, { code: 'API_KEY_DISABLED', message: RAW }, '这个 Key 已停用。'],
      [401, { code: 'USER_INACTIVE', message: RAW }, '这个 Key 所属的账号已停用。'],
      [403, { code: 'GROUP_INACTIVE', message: RAW }, '这个 Key 绑定的套餐已停用。'],
      [403, { code: 'ACCESS_DENIED', message: RAW }, '这个 Key 设置了 IP 名单，当前网络不在允许范围内。'],
      // Top-level code wins over a conflicting error.type.
      [401, { code: 'API_KEY_DISABLED', error: { type: 'authentication_error', message: RAW } }, '这个 Key 已停用。'],
      [401, { type: 'error', error: { type: 'authentication_error', message: RAW } }, '没有这个 Key，请检查是否复制完整。'],
      [400, { error: { code: 'NOT_AVAILABLE_FOR_RESALE_KEY', message: RAW } }, t('lookup.resale.notAvailable')],
      [503, { type: 'error', error: { type: 'api_error', message: 'usage data is unavailable' } }, '查询服务暂时出错，请稍后再试。'],
      [401, null, '没有这个 Key，请检查是否复制完整。'],
      [403, { code: 'SOMETHING_NEW', message: RAW }, '这个 Key 现在不能查询。'],
      [418, { message: RAW }, '查询失败（418）'],
      [0, null, '网络连接失败，请检查网络后重试。']
    ]
    for (const [status, body, want] of cases) {
      const got = keyLookupErrorText(t, status, body)
      expect(got, JSON.stringify(body)).toBe(want)
      expect(got).not.toContain('raw English')
    }
  })

  it('a rate limit uses Retry-After when present', () => {
    i18n.global.locale.value = 'en'
    expect(keyLookupErrorText(t, 429, { code: 'INPUT_MODERATION_COOLDOWN', message: RAW }, '20')).toBe('Too many lookups. Try again in 20 s.')
    expect(keyLookupErrorText(t, 429, { error: { type: 'rate_limit_error', message: RAW } }, null)).toBe('Too many lookups. Try again later.')
    // A known code keeps its own text even on a 429; the nested error.code wins over a top-level reason.
    expect(keyLookupErrorText(t, 429, { code: 'API_KEY_DISABLED', message: RAW }, '20')).toBe('This key is disabled.')
    expect(keyLookupErrorText(t, 401, { reason: 'GROUP_INACTIVE', error: { code: 'INVALID_API_KEY' } })).toBe('No such key. Check that you copied all of it.')
    // error.code before error.type
    expect(keyLookupErrorText(t, 403, { error: { code: 'GROUP_INACTIVE', type: 'authentication_error' } })).toBe('The plan this key is bound to is disabled.')
    // Own entries only: inherited names never match.
    for (const v of ['constructor', 'toString', '__proto__', 'hasOwnProperty']) {
      expect(keyLookupErrorText(t, 403, { code: v, error: { type: v } })).toBe("This key can't be looked up right now.")
    }
    expect(keyLookupErrorText(t, 401, { code: 'USER_NOT_FOUND' })).toBe(i18n.global.t('lookup.errors.userNotFound'))
  })
})
