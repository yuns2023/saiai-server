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
  resolveAntigravityExchangeParams,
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

  it('recognizes raw authorization code including synthetic 4/0A... with surrounding whitespace', () => {
    const rawCode = '4/0A_SYNTHETIC_TEST_CODE_DO_NOT_USE'
    expect(parseAntigravityCallbackInput('4/0AQST0gExample')).toEqual({
      kind: 'raw_code',
      code: '4/0AQST0gExample'
    })
    expect(parseAntigravityCallbackInput(rawCode)).toEqual({
      kind: 'raw_code',
      code: rawCode
    })
    expect(parseAntigravityCallbackInput(`\n  ${rawCode}\r\n\t`)).toEqual({
      kind: 'raw_code',
      code: rawCode
    })
  })
})

describe('resolveAntigravityExchangeParams', () => {
  const rawCode = '4/0A_SYNTHETIC_TEST_CODE_DO_NOT_USE'

  it('uses session state for raw_code when non-empty and rejects blank session state', () => {
    const parsed = parseAntigravityCallbackInput(rawCode)
    expect(resolveAntigravityExchangeParams(parsed, 'session-state-1')).toEqual({
      code: rawCode,
      state: 'session-state-1'
    })
    // Preserves non-empty session state verbatim without trimming.
    expect(resolveAntigravityExchangeParams(parsed, ' keep-space ')).toEqual({
      code: rawCode,
      state: ' keep-space '
    })
    expect(resolveAntigravityExchangeParams(parsed, '')).toBeNull()
    expect(resolveAntigravityExchangeParams(parsed, '   ')).toBeNull()
  })

  it('prefers callback_url state over session state', () => {
    const parsed = parseAntigravityCallbackInput(
      'https://antigravity.google/oauth-callback?code=url-code&state=url-state'
    )
    expect(resolveAntigravityExchangeParams(parsed, 'session-state-1')).toEqual({
      code: 'url-code',
      state: 'url-state'
    })
    expect(resolveAntigravityExchangeParams(parsed, '')).toEqual({
      code: 'url-code',
      state: 'url-state'
    })
  })

  it('returns null for undefined, empty, or error results', () => {
    expect(resolveAntigravityExchangeParams(undefined, 's1')).toBeNull()
    expect(resolveAntigravityExchangeParams({ kind: 'empty' }, 's1')).toBeNull()
    expect(
      resolveAntigravityExchangeParams({ kind: 'error', reason: 'malformed_url' }, 's1')
    ).toBeNull()
  })
})

describe('useAntigravityOAuth', () => {
  it('extracts oauthState verbatim from auth_url and fails closed when missing, blank, or malformed', async () => {
    const oauth = useAntigravityOAuth()

    // Valid auth_url with encoded state containing spaces
    mocks.generateAuthUrl.mockResolvedValueOnce({
      auth_url:
        'https://accounts.google.com/o/oauth2/auth?client_id=c&state=Keep+Exact%20State_1',
      session_id: 'sess-state-1',
      expires_at: '2099-01-01T00:00:00Z'
    })
    expect(await oauth.generateAuthUrl()).toBe(true)
    expect(oauth.oauthState.value).toBe('Keep Exact State_1')

    // Preserves non-empty state with surrounding whitespace verbatim
    mocks.generateAuthUrl.mockResolvedValueOnce({
      auth_url: 'https://accounts.google.com/o/oauth2/auth?state=%20raw%20',
      session_id: 'sess-state-ws',
      expires_at: '2099-01-01T00:00:00Z'
    })
    expect(await oauth.generateAuthUrl()).toBe(true)
    expect(oauth.oauthState.value).toBe(' raw ')

    // Missing state fails closed and clears prior session
    mocks.generateAuthUrl.mockResolvedValueOnce({
      auth_url: 'https://accounts.google.com/o/oauth2/auth?client_id=c',
      session_id: 'sess-no-state'
    })
    expect(await oauth.generateAuthUrl()).toBe(false)
    expect(oauth.authUrl.value).toBe('')
    expect(oauth.sessionId.value).toBe('')
    expect(oauth.oauthState.value).toBe('')
    expect(oauth.error.value).not.toBe('')

    // Blank state fails closed
    mocks.generateAuthUrl.mockResolvedValueOnce({
      auth_url: 'https://accounts.google.com/o/oauth2/auth?state=%20%20',
      session_id: 'sess-blank-state'
    })
    expect(await oauth.generateAuthUrl()).toBe(false)
    expect(oauth.sessionId.value).toBe('')
    expect(oauth.oauthState.value).toBe('')

    // Malformed auth_url fails closed
    mocks.generateAuthUrl.mockResolvedValueOnce({
      auth_url: 'not-a-valid-url',
      session_id: 'sess-bad-url'
    })
    expect(await oauth.generateAuthUrl()).toBe(false)
    expect(oauth.sessionId.value).toBe('')
    expect(oauth.oauthState.value).toBe('')

    // Duplicate state params fail closed (including empty duplicate)
    mocks.generateAuthUrl.mockResolvedValueOnce({
      auth_url: 'https://accounts.google.com/o/oauth2/auth?state=s1&state=s2',
      session_id: 'sess-dup-state'
    })
    expect(await oauth.generateAuthUrl()).toBe(false)
    expect(oauth.sessionId.value).toBe('')
    expect(oauth.oauthState.value).toBe('')

    mocks.generateAuthUrl.mockResolvedValueOnce({
      auth_url: 'https://accounts.google.com/o/oauth2/auth?state=s1&state=',
      session_id: 'sess-dup-empty-state'
    })
    expect(await oauth.generateAuthUrl()).toBe(false)
    expect(oauth.sessionId.value).toBe('')
    expect(oauth.oauthState.value).toBe('')

    // resetState clears oauthState
    mocks.generateAuthUrl.mockResolvedValueOnce({
      auth_url: 'https://accounts.google.com/o/oauth2/auth?state=ok-state',
      session_id: 'sess-reset'
    })
    expect(await oauth.generateAuthUrl()).toBe(true)
    expect(oauth.oauthState.value).toBe('ok-state')
    oauth.resetState()
    expect(oauth.oauthState.value).toBe('')
  })

  it('ignores stale generateAuthUrl completion after resetState and a newer generation', async () => {
    const oauth = useAntigravityOAuth()
    let resolveStale: (v: unknown) => void = () => {}
    mocks.generateAuthUrl.mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          resolveStale = resolve
        })
    )

    const stalePromise = oauth.generateAuthUrl()
    oauth.resetState()

    mocks.generateAuthUrl.mockResolvedValueOnce({
      auth_url: 'https://accounts.google.com/o/oauth2/auth?state=newer-state',
      session_id: 'sess-newer',
      expires_at: '2099-01-01T00:00:00Z'
    })
    expect(await oauth.generateAuthUrl()).toBe(true)
    expect(oauth.sessionId.value).toBe('sess-newer')
    expect(oauth.oauthState.value).toBe('newer-state')

    resolveStale({
      auth_url: 'https://accounts.google.com/o/oauth2/auth?state=stale-state',
      session_id: 'sess-stale',
      expires_at: '2099-01-01T00:00:00Z'
    })
    expect(await stalePromise).toBe(false)
    expect(oauth.sessionId.value).toBe('sess-newer')
    expect(oauth.oauthState.value).toBe('newer-state')
  })

  it('clears one-time session after ANY HTTP error on create and reauth', async () => {
    const oauth = useAntigravityOAuth()
    mocks.generateAuthUrl.mockResolvedValue({
      auth_url: 'https://accounts.google.com/o/oauth2/auth?x=1&state=sess-state-x',
      session_id: 'sess-1',
      expires_at: '2099-01-01T00:00:00Z'
    })
    expect(await oauth.generateAuthUrl(12)).toBe(true)
    expect(oauth.sessionId.value).toBe('sess-1')
    expect(oauth.oauthState.value).toBe('sess-state-x')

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
    expect(oauth.oauthState.value).toBe('')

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
    expect(oauth.oauthState.value).toBe('')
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
