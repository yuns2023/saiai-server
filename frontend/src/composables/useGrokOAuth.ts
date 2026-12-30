import { ref } from 'vue'
import {
  grokAPI,
  extractGrokErrorReason,
  localizeGrokError,
  type GrokCreateFromDevicePayload,
  type GrokOAuthAccountResponse,
  type GrokReauthPayload
} from '@/api/admin/grok'
import { forceGrokPlatformDisabled } from '@/composables/useGrokSwitch'
import { isDefiniteRejection } from '@/utils/writeOutcome'

export type GrokSubmitResult =
  | { status: 'ok'; data: GrokOAuthAccountResponse }
  | { status: 'pending'; message: string; reason: 'GROK_AUTHORIZATION_PENDING' | 'GROK_SLOW_DOWN' }
  | { status: 'error'; message: string; definiteRejection: boolean; reason?: string }

export function useGrokOAuth() {
  const sessionId = ref('')
  const userCode = ref('')
  const verificationUri = ref('')
  const verificationUriComplete = ref('')
  const expiresIn = ref(0)
  const expiresAt = ref('')
  const interval = ref(5)
  const loading = ref(false)
  const error = ref('')
  const pendingHint = ref('')

  let opGen = 0

  function clearDeviceSession() {
    sessionId.value = ''
    userCode.value = ''
    verificationUri.value = ''
    verificationUriComplete.value = ''
    expiresIn.value = 0
    expiresAt.value = ''
    interval.value = 5
  }

  function resetState() {
    opGen += 1
    clearDeviceSession()
    loading.value = false
    error.value = ''
    pendingHint.value = ''
  }

  async function startDeviceCode(proxyId?: number | null): Promise<boolean> {
    const seq = ++opGen
    loading.value = true
    error.value = ''
    pendingHint.value = ''
    clearDeviceSession()

    try {
      const res = await grokAPI.startDeviceCode({ proxy_id: proxyId })
      if (seq !== opGen) return false
      sessionId.value = res.session_id
      userCode.value = res.user_code
      verificationUri.value = res.verification_uri
      verificationUriComplete.value = res.verification_uri_complete
      expiresIn.value = res.expires_in
      expiresAt.value = res.expires_at || ''
      interval.value = res.interval || 5
      return true
    } catch (err) {
      if (seq !== opGen) return false
      const reason = extractGrokErrorReason(err)
      if (reason === 'PLATFORM_UNSUPPORTED') {
        forceGrokPlatformDisabled()
      }
      error.value = localizeGrokError(err, 'admin.accounts.grok.errors.GROK_DEVICE_CODE_FAILED')
      return false
    } finally {
      if (seq === opGen) {
        loading.value = false
      }
    }
  }

  function handleSubmitError(err: unknown, fallbackKey: string): GrokSubmitResult {
    const reason = extractGrokErrorReason(err)
    if (reason === 'GROK_AUTHORIZATION_PENDING' || reason === 'GROK_SLOW_DOWN') {
      const message = localizeGrokError(err, fallbackKey)
      // Preserve device code session so admin can confirm in browser and retry.
      pendingHint.value = message
      error.value = ''
      return { status: 'pending', message, reason }
    }
    if (reason === 'PLATFORM_UNSUPPORTED') {
      forceGrokPlatformDisabled()
    }
    if (
      reason === 'GROK_DEVICE_CODE_EXPIRED' ||
      reason === 'GROK_ACCESS_DENIED' ||
      reason === 'GROK_OAUTH_SESSION_INVALID'
    ) {
      clearDeviceSession()
    }
    const message = localizeGrokError(err, fallbackKey)
    pendingHint.value = ''
    error.value = message
    return {
      status: 'error',
      message,
      definiteRejection: isDefiniteRejection(err),
      reason
    }
  }

  async function createAccount(payload: GrokCreateFromDevicePayload): Promise<GrokSubmitResult | null> {
    const seq = ++opGen
    loading.value = true
    error.value = ''
    pendingHint.value = ''

    try {
      const data = await grokAPI.createFromDevice(payload)
      if (seq !== opGen) return null
      return { status: 'ok', data }
    } catch (err) {
      if (seq !== opGen) return null
      return handleSubmitError(err, 'admin.accounts.grok.errors.GROK_TOKEN_EXCHANGE_FAILED')
    } finally {
      if (seq === opGen) {
        loading.value = false
      }
    }
  }

  async function reauthAccount(
    accountId: number,
    payload: GrokReauthPayload
  ): Promise<GrokSubmitResult | null> {
    const seq = ++opGen
    loading.value = true
    error.value = ''
    pendingHint.value = ''

    try {
      const data = await grokAPI.reauthAccount(accountId, payload)
      if (seq !== opGen) return null
      return { status: 'ok', data }
    } catch (err) {
      if (seq !== opGen) return null
      return handleSubmitError(err, 'admin.accounts.grok.errors.GROK_TOKEN_EXCHANGE_FAILED')
    } finally {
      if (seq === opGen) {
        loading.value = false
      }
    }
  }

  return {
    sessionId,
    userCode,
    verificationUri,
    verificationUriComplete,
    expiresIn,
    expiresAt,
    interval,
    loading,
    error,
    pendingHint,
    startDeviceCode,
    createAccount,
    reauthAccount,
    resetState
  }
}
