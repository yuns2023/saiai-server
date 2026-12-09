import { defineStore } from 'pinia'
import { computed, ref } from 'vue'
import { authApi, needs2FA, type LoginResult } from '@/api'
import { refreshAccessToken, SESSION_EXPIRED_EVENT } from '@/api/client'
import { clearSession, getExpiresAt, getRefreshToken, getToken, readUser, refreshTokenForLogout, saveTokens, saveUser } from '@/api/session'
import type { AuthResponse, RegisterRequest, User } from '@/types'
import { i18n } from '@/i18n'
import { useAppStore } from './app'
import { useHostedStore } from './hosted'
import { useNoticesStore } from './notices'

const USER_REFRESH_MS = 60_000
const TOKEN_REFRESH_BUFFER_MS = 120_000

function knownRunMode(v: unknown): 'standard' | 'simple' | null {
  return v === 'standard' || v === 'simple' ? v : null
}

export const useAuthStore = defineStore('auth', () => {
  const user = ref<User | null>(null)
  const token = ref<string | null>(null)
  /**
   * The server's run mode from the last adopted /auth/me (or sign-in) answer; null until one says. In "simple"
   * mode the gateway skips every balance check, so balance hints need this to be "standard".
   */
  const runMode = ref<'standard' | 'simple' | null>(null)
  /** Bumped on every sign-in and sign-out; late responses from an older session are dropped. */
  let generation = 0
  /** Order of /auth/me reads: an older read answering late must not overwrite a newer one (e.g. the balance). */
  let meIssued = 0
  let meApplied = 0
  let userTimer: ReturnType<typeof setInterval> | null = null
  let tokenTimer: ReturnType<typeof setTimeout> | null = null

  const isAuthenticated = computed(() => !!token.value && !!user.value)
  const isAdmin = computed(() => user.value?.role === 'admin')

  function stopTimers(): void {
    if (userTimer) clearInterval(userTimer)
    if (tokenTimer) clearTimeout(tokenTimer)
    userTimer = null
    tokenTimer = null
  }

  function startTimers(): void {
    stopTimers()
    userTimer = setInterval(() => {
      if (token.value) refreshUser().catch(() => undefined)
    }, USER_REFRESH_MS)
    scheduleTokenRefresh()
  }

  function scheduleTokenRefresh(): void {
    const expiresAt = getExpiresAt()
    if (!getRefreshToken() || expiresAt === null) return
    const wait = Math.max(0, expiresAt - Date.now() - TOKEN_REFRESH_BUFFER_MS)
    const issuedIn = generation
    tokenTimer = setTimeout(async () => {
      try {
        const fresh = await refreshAccessToken()
        if (issuedIn !== generation) return // signed out or switched while refreshing
        token.value = fresh
        scheduleTokenRefresh()
      } catch {
        // The response interceptor signs out on the next 401.
      }
    }, wait)
  }

  function dropLocalState(): void {
    generation++
    useNoticesStore().reset()
    useHostedStore().reset()
    stopTimers()
    token.value = null
    user.value = null
    runMode.value = null
  }
  window.addEventListener(SESSION_EXPIRED_EVENT, dropLocalState)

  /** Restore a session saved by this app or by the classic console. */
  function restore(): void {
    const saved = getToken()
    const savedUser = readUser<User>()
    if (!saved || !savedUser) return
    token.value = saved
    user.value = savedUser
    refreshUser().catch(() => undefined)
    startTimers()
  }

  function adopt(response: AuthResponse): void {
    generation++
    useNoticesStore().reset()
    useHostedStore().reset()
    saveTokens(response.access_token, response.refresh_token, response.expires_in)
    const { run_mode: mode, ...rest } = response.user
    token.value = response.access_token
    user.value = rest
    runMode.value = knownRunMode(mode)
    saveUser(rest)
    startTimers()
  }

  async function login(email: string, password: string, turnstileToken?: string): Promise<LoginResult> {
    const result = await authApi.login(email, password, turnstileToken)
    if (!needs2FA(result)) adopt(result)
    return result
  }

  async function login2FA(tempToken: string, code: string): Promise<void> {
    adopt(await authApi.login2FA(tempToken, code))
  }

  async function register(req: RegisterRequest): Promise<void> {
    adopt(await authApi.register(req))
  }

  /** Sign in with tokens handed over by the Google / GitHub callback, then load the user. */
  async function adoptTokens(accessToken: string, refreshToken: string, expiresIn: number): Promise<void> {
    generation++
    useNoticesStore().reset()
    useHostedStore().reset()
    stopTimers()
    clearSession()
    saveTokens(accessToken, refreshToken, expiresIn || undefined)
    token.value = accessToken
    user.value = null
    const issuedIn = generation
    const seq = ++meIssued
    let me: User & { run_mode?: 'standard' | 'simple' }
    try {
      me = await authApi.me()
    } catch (e) {
      if (issuedIn === generation) {
        clearSession()
        dropLocalState()
      }
      throw e
    }
    if (issuedIn !== generation) return
    const { run_mode: mode, ...rest } = me
    // A refreshUser issued after this read already answered: keep it, but still start the session.
    if (seq > meApplied) {
      meApplied = seq
      user.value = rest
      runMode.value = knownRunMode(mode)
      saveUser(rest)
    }
    startTimers()
  }

  async function completeOAuthRegistration(provider: 'google' | 'github', pendingToken: string, invitationCode: string): Promise<void> {
    adopt(await authApi.completeOAuthRegistration(provider, pendingToken, invitationCode))
  }

  /**
   * Reads /auth/me. `adopted` is true when the store's user now comes from this read or from a newer one of the
   * same session; false when the answer was dropped: signed out or switched here, or the stored session token
   * changed while it ran (another tab switched accounts or refreshed the token), so it may describe someone else.
   */
  async function readMe(): Promise<{ user: User; adopted: boolean }> {
    const issuedIn = generation
    const issuedToken = getToken()
    const seq = ++meIssued
    const me = await authApi.me()
    const { run_mode: mode, ...rest } = me
    // Signed out or switched account meanwhile: keep the newer state.
    if (issuedIn !== generation || !token.value || getToken() !== issuedToken) return { user: rest, adopted: false }
    // A newer read already answered: keep it (callers still get this answer).
    if (seq < meApplied) return { user: rest, adopted: true }
    meApplied = seq
    user.value = rest
    runMode.value = knownRunMode(mode)
    saveUser(rest)
    return { user: rest, adopted: true }
  }

  async function refreshUser(): Promise<User> {
    return (await readMe()).user
  }

  /** Reads /auth/me; true when the store adopted it (see readMe), so views may treat the store's user as fresh. */
  async function refreshUserAdopted(): Promise<boolean> {
    return (await readMe()).adopted
  }

  async function logout(): Promise<void> {
    // The token this tab holds is revoked even if storage cannot be read right now.
    await authApi.logout(refreshTokenForLogout())
    const cleared = clearSession()
    dropLocalState()
    // Never pretend: credentials left in storage would sign this account in again on the next load.
    if (!cleared) useAppStore().notify('error', i18n.global.t('auth.signOutClearFailed'), 12000)
  }

  return {
    user,
    token,
    runMode,
    isAuthenticated,
    isAdmin,
    restore,
    login,
    login2FA,
    register,
    adoptTokens,
    completeOAuthRegistration,
    refreshUser,
    refreshUserAdopted,
    logout
  }
})
