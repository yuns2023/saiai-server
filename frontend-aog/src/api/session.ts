/**
 * Browser session storage contract shared with the classic SPA (admin console).
 * Same keys and formats as frontend/src/api/auth.ts + stores/auth.ts so a login
 * in either app is valid in the other. token_expires_at is epoch milliseconds.
 */
import { readStored, removeStored, writeStored } from '@/lib/storage'

export const SESSION_KEYS = {
  token: 'auth_token',
  refresh: 'refresh_token',
  user: 'auth_user',
  expiresAt: 'token_expires_at'
} as const

export function getToken(): string | null {
  return readStored(SESSION_KEYS.token)
}

/**
 * The refresh token this tab last saw (stored or read). Sign-out revokes it on the server even when storage is
 * blocked at that moment; the stored value still wins when it can be read (it is the current one).
 */
let heldRefresh: string | null = null

export function getRefreshToken(): string | null {
  const v = readStored(SESSION_KEYS.refresh)
  if (v) heldRefresh = v
  return v
}

/** For sign-out: the stored refresh token, else the one held in memory. */
export function refreshTokenForLogout(): string | null {
  return getRefreshToken() ?? heldRefresh
}

export function getExpiresAt(): number | null {
  const raw = readStored(SESSION_KEYS.expiresAt)
  if (!raw) return null
  const n = parseInt(raw, 10)
  return Number.isFinite(n) ? n : null
}

export function saveTokens(access: string, refresh?: string, expiresInSeconds?: number): void {
  writeStored(SESSION_KEYS.token, access)
  if (refresh) {
    heldRefresh = refresh
    writeStored(SESSION_KEYS.refresh, refresh)
  }
  if (expiresInSeconds) writeStored(SESSION_KEYS.expiresAt, String(Date.now() + expiresInSeconds * 1000))
}

export function saveUser(user: unknown): void {
  writeStored(SESSION_KEYS.user, JSON.stringify(user))
}

export function readUser<T>(): T | null {
  const raw = readStored(SESSION_KEYS.user)
  if (!raw) return null
  try {
    return JSON.parse(raw) as T
  } catch {
    return null
  }
}

/** False when storage refused a removal: the stored credentials may still sign this browser in after a reload. */
export function clearSession(): boolean {
  heldRefresh = null
  const results = [SESSION_KEYS.token, SESSION_KEYS.refresh, SESSION_KEYS.user, SESSION_KEYS.expiresAt].map((k) => removeStored(k))
  return results.every(Boolean)
}
