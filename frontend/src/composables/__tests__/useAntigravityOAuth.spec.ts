import { beforeEach, describe, expect, it, vi } from 'vitest'
import { antigravityPlatformEnabled } from '@/utils/platforms'

const mocks = vi.hoisted(() => ({
  generateAuthUrl: vi.fn(),
  createFromOAuth: vi.fn(),
  reauthAccount: vi.fn()
}))

vi.mock('@/api/admin/antigravity', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api/admin/antigravity')>()
  return {
    ...actual,
    antigravityAPI: {
      generateAuthUrl: mocks.generateAuthUrl,
      createFromOAuth: mocks.createFromOAuth,
      reauthAccount: mocks.reauthAccount
    }
  }
})

import {
  parseAntigravityCallbackInput,
  useAntigravityOAuth
} from '../useAntigravityOAuth'
import { localizeAntigravityError, localizeAntigravityWarnings } from '@/api/admin/antigravity'

beforeEach(() => {
  vi.clearAllMocks()
  antigravityPlatformEnabled.value = true
})

describe('parseAntigravityCallbackInput', () => {
  it('handles empty input', () => {
    expect(parseAntigravityCallbackInput('   ')).toEqual({ kind: 'empty' })
  })

  it('parses full callback URL and preserves state verbatim', () => {
    const parsed = parseAntigravityCallbackInput(
      'https://antigravity.google/oauth-callback?code=abc123&state=Keep+Exact%20State_1'
    )
    expect(parsed).toEqual({
      kind: 'callback_url',
      code: 'abc123',
      state: 'Keep Exact State_1'
    })
  })

  it('rejects error parameter even when empty', () => {
    expect(
      parseAntigravityCallbackInput('https://antigravity.google/oauth-callback?error=&code=a&state=b')
    ).toEqual({ kind: 'error', reason: 'oauth_error' })
  })

  it('checks duplicate code/state params before filtering empty values', () => {
    expect(
      parseAntigravityCallbackInput('https://antigravity.google/oauth-callback?code=a&code=&state=b')
    ).toEqual({ kind: 'error', reason: 'duplicate_params' })
    expect(
      parseAntigravityCallbackInput('https://antigravity.google/oauth-callback?code=a&state=b&state=')
    ).toEqual({ kind: 'error', reason: 'duplicate_params' })
  })

  it('rejects missing code, missing state, and malformed URLs', () => {
    expect(
      parseAntigravityCallbackInput('https://antigravity.google/oauth-callback?state=s1')
    ).toEqual({ kind: 'error', reason: 'missing_code' })
    expect(
      parseAntigravityCallbackInput('https://antigravity.google/oauth-callback?code=c1')
    ).toEqual({ kind: 'error', reason: 'missing_state' })
    expect(parseAntigravityCallbackInput('http://[invalid')).toEqual({
      kind: 'error',
      reason: 'malformed_url'
    })
    expect(parseAntigravityCallbackInput('two words here')).toEqual({
      kind: 'error',
      reason: 'malformed_url'
    })
  })

  it('recognizes raw authorization code', () => {
    expect(parseAntigravityCallbackInput('4/0AQST0gExample')).toEqual({
      kind: 'raw_code',
      code: '4/0AQST0gExample'
    })
  })
})

describe('useAntigravityOAuth', () => {
  it('clears one-time session after ANY HTTP error on create and reauth', async () => {
    const oauth = useAntigravityOAuth()
    mocks.generateAuthUrl.mockResolvedValue({
      auth_url: 'https://accounts.google.com/o/oauth2/auth?x=1',
      session_id: 'sess-1',
      expires_at: '2099-01-01T00:00:00Z'
    })
    expect(await oauth.generateAuthUrl(12)).toBe(true)
    expect(oauth.sessionId.value).toBe('sess-1')

    mocks.createFromOAuth.mockRejectedValue({
      status: 400,
      reason: 'ANTIGRAVITY_OAUTH_STATE_MISMATCH',
      message: 'raw leak'
    })
    const createRes = await oauth.createAccount({
      session_id: 'sess-1',
      code: 'c1',
      state: 's1'
    })
    expect(createRes?.status).toBe('error')
    if (createRes?.status === 'error') {
      expect(createRes.definiteRejection).toBe(true)
      expect(createRes.reason).toBe('ANTIGRAVITY_OAUTH_STATE_MISMATCH')
    }
    expect(oauth.sessionId.value).toBe('')
    expect(oauth.authUrl.value).toBe('')

    // Re-generate and test ambiguous 500 on reauth
    expect(await oauth.generateAuthUrl()).toBe(true)
    mocks.reauthAccount.mockRejectedValue({ status: 500, message: 'boom' })
    const reauthRes = await oauth.reauthAccount(9, {
      session_id: 'sess-1',
      code: 'c2',
      state: 's2'
    })
    expect(reauthRes?.status).toBe('error')
    if (reauthRes?.status === 'error') {
      expect(reauthRes.definiteRejection).toBe(false)
    }
    expect(oauth.sessionId.value).toBe('')
  })

  it('forces global switch off on PLATFORM_RETIRED', async () => {
    const oauth = useAntigravityOAuth()
    mocks.generateAuthUrl.mockRejectedValue({ status: 400, reason: 'PLATFORM_RETIRED' })
    expect(await oauth.generateAuthUrl()).toBe(false)
    expect(antigravityPlatformEnabled.value).toBe(false)
  })

  it('never leaks raw upstream messages or unknown warning strings', () => {
    const msg = localizeAntigravityError(
      { reason: 'UNKNOWN_UPSTREAM_XYZ', message: 'secret-token-leak' },
      'fallback.key'
    )
    expect(msg).not.toContain('secret-token-leak')

    const warnings = localizeAntigravityWarnings(['userinfo_unavailable', 'raw-upstream-leak'])
    expect(warnings.join(' ')).not.toContain('raw-upstream-leak')
    expect(warnings).toHaveLength(2)
  })
})
