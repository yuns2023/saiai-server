import { ref } from 'vue'
import { i18n } from '@/i18n'
import {
  antigravityAPI,
  extractErrorReason,
  localizeAntigravityError,
  type AntigravityCreateFromOAuthPayload,
  type AntigravityOAuthAccountResponse,
  type AntigravityReauthPayload
} from '@/api/admin/antigravity'
import { forceAntigravityPlatformDisabled } from '@/composables/useAntigravitySwitch'
import { isDefiniteRejection } from '@/utils/writeOutcome'

export type AntigravityCallbackParseResult =
  | { kind: 'empty' }
  | { kind: 'callback_url'; code: string; state: string }
  | { kind: 'raw_code'; code: string }
  | {
      kind: 'error'
      reason:
        | 'oauth_error'
        | 'malformed_url'
        | 'missing_code'
        | 'missing_state'
        | 'duplicate_params'
    }

const QUERY_PARAM_PATTERN = /(?:^|[?&#])(?:code|state|error)=/i

/**
 * Pure atomic parser for Antigravity Google OAuth callback inputs.
 * Preserves `state` verbatim and checks `error` and duplicate query keys
 * before trimming/filtering empty values.
 */
export function parseAntigravityCallbackInput(raw: string): AntigravityCallbackParseResult {
  const trimmed = raw.trim()
  if (!trimmed) {
    return { kind: 'empty' }
  }

  const looksLikeUrlOrQuery =
    trimmed.includes('://') ||
    trimmed.includes('?') ||
    trimmed.includes('&') ||
    QUERY_PARAM_PATTERN.test(trimmed)

  if (looksLikeUrlOrQuery) {
    let url: URL
    try {
      if (trimmed.includes('://')) {
        if (/\s/.test(trimmed)) {
          return { kind: 'error', reason: 'malformed_url' }
        }
        url = new URL(trimmed)
      } else if (trimmed.startsWith('?')) {
        if (/\s/.test(trimmed)) {
          return { kind: 'error', reason: 'malformed_url' }
        }
        url = new URL(`https://antigravity.google/oauth-callback${trimmed}`)
      } else if (QUERY_PARAM_PATTERN.test(trimmed) && !/\s/.test(trimmed)) {
        url = new URL(`https://antigravity.google/oauth-callback?${trimmed}`)
      } else {
        return { kind: 'error', reason: 'malformed_url' }
      }
    } catch {
      return { kind: 'error', reason: 'malformed_url' }
    }

    if (url.searchParams.has('error')) {
      return { kind: 'error', reason: 'oauth_error' }
    }

    const codes = url.searchParams.getAll('code')
    const states = url.searchParams.getAll('state')
    if (codes.length > 1 || states.length > 1) {
      return { kind: 'error', reason: 'duplicate_params' }
    }

    const code = (codes[0] ?? '').trim()
    if (!code) {
      return { kind: 'error', reason: 'missing_code' }
    }

    const rawState = states[0] ?? ''
    if (!rawState.trim()) {
      return { kind: 'error', reason: 'missing_state' }
    }

    return { kind: 'callback_url', code, state: rawState }
  }

  if (/\s/.test(trimmed)) {
    return { kind: 'error', reason: 'malformed_url' }
  }

  return { kind: 'raw_code', code: trimmed }
}

export function resolveAntigravityExchangeParams(
  parsed: AntigravityCallbackParseResult | undefined,
  sessionState: string
): { code: string; state: string } | null {
  if (parsed?.kind === 'callback_url') {
    return { code: parsed.code, state: parsed.state }
  }
  if (parsed?.kind === 'raw_code') {
    if (sessionState.trim().length > 0) {
      return { code: parsed.code, state: sessionState }
    }
    return null
  }
  return null
}

export type AntigravityOAuthSubmitResult =
  | {
      status: 'ok'
      data: AntigravityOAuthAccountResponse
      stale: boolean
    }
  | {
      status: 'error'
      stale: boolean
      definiteRejection: boolean
      reason?: string
      message: string
    }

/**
 * Manages Antigravity Google OAuth PKCE onboarding & re-authorization state.
 * Never logs auth URLs, codes, states, or session IDs.
 */
export function useAntigravityOAuth() {
  const authUrl = ref('')
  const sessionId = ref('')
  const oauthState = ref('')
  const expiresAt = ref('')
  const loading = ref(false)
  const submitting = ref(false)
  const error = ref('')

  let opSeq = 0

  const clearSession = () => {
    authUrl.value = ''
    sessionId.value = ''
    oauthState.value = ''
    expiresAt.value = ''
  }

  const resetState = () => {
    opSeq += 1
    clearSession()
    loading.value = false
    submitting.value = false
    error.value = ''
  }

  const generateAuthUrl = async (proxyId?: number | null): Promise<boolean> => {
    if (loading.value || submitting.value) return false
    const seq = ++opSeq
    clearSession()
    loading.value = true
    error.value = ''

    try {
      const res = await antigravityAPI.generateAuthUrl({ proxy_id: proxyId })
      if (seq !== opSeq) return false
      if (!res?.auth_url || !res?.session_id) {
        error.value = i18n.global.t('admin.accounts.oauth.antigravity.failedToGenerateUrl')
        return false
      }
      let parsedStates: string[] = []
      try {
        parsedStates = new URL(res.auth_url).searchParams.getAll('state')
      } catch {
        parsedStates = []
      }
      if (parsedStates.length !== 1 || !parsedStates[0].trim()) {
        clearSession()
        error.value = i18n.global.t('admin.accounts.oauth.antigravity.failedToGenerateUrl')
        return false
      }
      authUrl.value = res.auth_url
      sessionId.value = res.session_id
      oauthState.value = parsedStates[0]
      expiresAt.value = res.expires_at ?? ''
      return true
    } catch (err) {
      if (extractErrorReason(err) === 'PLATFORM_RETIRED') {
        forceAntigravityPlatformDisabled()
      }
      if (seq !== opSeq) return false
      error.value = localizeAntigravityError(
        err,
        'admin.accounts.oauth.antigravity.failedToGenerateUrl'
      )
      return false
    } finally {
      if (seq === opSeq) {
        loading.value = false
      }
    }
  }

  const runSubmit = async (
    request: () => Promise<AntigravityOAuthAccountResponse>,
    fallbackKey: string
  ): Promise<AntigravityOAuthSubmitResult | null> => {
    if (loading.value || submitting.value) return null
    const seq = ++opSeq
    submitting.value = true
    loading.value = true
    error.value = ''

    try {
      const data = await request()
      const stale = seq !== opSeq
      if (!stale) {
        clearSession()
      }
      return { status: 'ok', data, stale }
    } catch (err) {
      const reason = extractErrorReason(err)
      if (reason === 'PLATFORM_RETIRED') {
        forceAntigravityPlatformDisabled()
      }
      const definiteRejection = isDefiniteRejection(err)
      const message = localizeAntigravityError(err, fallbackKey)
      const stale = seq !== opSeq
      if (!stale) {
        // One-time Redis session is consumed before exchange/refresh/persist (and
        // ambiguous failures may also have consumed it): always require regeneration.
        clearSession()
        error.value = message
      }
      return {
        status: 'error',
        stale,
        definiteRejection,
        reason,
        message
      }
    } finally {
      if (seq === opSeq) {
        submitting.value = false
        loading.value = false
      }
    }
  }

  const createAccount = (
    payload: AntigravityCreateFromOAuthPayload
  ): Promise<AntigravityOAuthSubmitResult | null> =>
    runSubmit(
      () => antigravityAPI.createFromOAuth(payload),
      'admin.accounts.oauth.antigravity.failedToCreate'
    )

  const reauthAccount = (
    accountId: number,
    payload: AntigravityReauthPayload
  ): Promise<AntigravityOAuthSubmitResult | null> =>
    runSubmit(
      () => antigravityAPI.reauthAccount(accountId, payload),
      'admin.accounts.oauth.antigravity.failedToReauth'
    )

  return {
    authUrl,
    sessionId,
    oauthState,
    expiresAt,
    loading,
    submitting,
    error,
    clearSession,
    resetState,
    generateAuthUrl,
    createAccount,
    reauthAccount
  }
}
