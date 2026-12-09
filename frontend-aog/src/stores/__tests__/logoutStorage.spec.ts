/**
 * Sign-out while the browser blocks storage: the server still revokes the refresh token this tab holds, the
 * in-memory session is dropped, and a failed clear of the stored credentials is said, not swallowed.
 */
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { i18n } from '@/i18n'

const logout = vi.hoisted(() => vi.fn())
vi.mock('@/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api')>()
  return { ...actual, authApi: { ...actual.authApi, logout } }
})

import { saveTokens } from '@/api/session'
import { useAppStore } from '@/stores/app'
import { useAuthStore } from '@/stores/auth'
import type { User } from '@/types'

const blocked = () => {
  throw new DOMException('denied', 'SecurityError')
}

beforeEach(() => {
  setActivePinia(createPinia())
  i18n.global.locale.value = 'zh'
  logout.mockReset().mockResolvedValue(undefined)
  localStorage.clear()
})
afterEach(() => {
  vi.restoreAllMocks()
  localStorage.clear()
})

function signedIn() {
  saveTokens('access-1', 'refresh-1', 3600)
  const auth = useAuthStore()
  auth.token = 'access-1'
  auth.user = { id: 5, email: 'a@b.c' } as User
  return auth
}

describe('sign-out with storage blocked', () => {
  it('reads and removals throw: the held refresh token is revoked, the session dropped, and the failed clear said', async () => {
    const auth = signedIn()
    const notify = vi.spyOn(useAppStore(), 'notify').mockImplementation(() => undefined)
    vi.spyOn(Storage.prototype, 'getItem').mockImplementation(blocked)
    vi.spyOn(Storage.prototype, 'removeItem').mockImplementation(blocked)
    await auth.logout()
    expect(logout).toHaveBeenCalledWith('refresh-1')
    expect(auth.user).toBeNull()
    expect(auth.token).toBeNull()
    expect(auth.isAuthenticated).toBe(false)
    expect(notify).toHaveBeenCalledWith('error', '没能清除本机登录信息，请关闭浏览器或清除本站数据。', 12000)
  })

  it('reads blocked but removals work: revoked with the held token, no warning', async () => {
    const auth = signedIn()
    const notify = vi.spyOn(useAppStore(), 'notify').mockImplementation(() => undefined)
    const get = vi.spyOn(Storage.prototype, 'getItem').mockImplementation(blocked)
    await auth.logout()
    expect(logout).toHaveBeenCalledWith('refresh-1')
    expect(notify).not.toHaveBeenCalled()
    get.mockRestore()
    expect(localStorage.getItem('refresh_token')).toBeNull()
    expect(localStorage.getItem('auth_token')).toBeNull()
  })

  it('normal storage: the stored (current) refresh token is revoked', async () => {
    const auth = signedIn()
    // Another tab refreshed the tokens meanwhile: the stored one is the current one.
    localStorage.setItem('refresh_token', 'refresh-2')
    await auth.logout()
    expect(logout).toHaveBeenCalledWith('refresh-2')
  })

  it('English warning', async () => {
    i18n.global.locale.value = 'en'
    const auth = signedIn()
    const notify = vi.spyOn(useAppStore(), 'notify').mockImplementation(() => undefined)
    vi.spyOn(Storage.prototype, 'removeItem').mockImplementation(blocked)
    await auth.logout()
    expect(notify).toHaveBeenCalledWith('error', "Could not clear the sign-in data on this device. Close the browser or clear this site's data.", 12000)
  })
})
