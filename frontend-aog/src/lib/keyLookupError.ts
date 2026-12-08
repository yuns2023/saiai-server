/**
 * Text for a failed key lookup (GET /v1/usage with the key). That endpoint answers in the gateway's shapes, not
 * the /api/v1 envelope: a top-level string `code` (API key middleware: INVALID_API_KEY, API_KEY_DISABLED,
 * USER_INACTIVE …) or `{ error: { type, code?, message } }` (the usage handler). The server's message is never
 * shown (English, possibly brand text): known codes first, then the error code / type, then the HTTP status.
 */
import { retryAfterSeconds } from '@/api/client'

type T = (key: string, values?: Record<string, unknown>) => string

/** Top-level `code` / `error.code` values with their own message (lookup.errors.*). */
const CODES: Record<string, string> = {
  INVALID_API_KEY: 'invalidKey',
  API_KEY_REQUIRED: 'keyRequired',
  API_KEY_DISABLED: 'keyDisabled',
  USER_NOT_FOUND: 'userInactive',
  USER_INACTIVE: 'userInactive',
  GROUP_INACTIVE: 'groupInactive',
  ACCESS_DENIED: 'ipDenied',
  NOT_AVAILABLE_FOR_RESALE_KEY: 'notForResale'
}

/** `error.type` values (Anthropic-style errors from the usage handler). */
const TYPES: Record<string, string> = {
  authentication_error: 'invalidKey',
  permission_error: 'forbidden',
  rate_limit_error: 'rateLimited'
}

function str(v: unknown): string {
  return typeof v === 'string' ? v : ''
}

/** status 0 = no answer (fetch threw); body = the parsed JSON body or null; retryAfter = the header value. */
export function keyLookupErrorText(t: T, status: number, body: unknown, retryAfter?: string | null): string {
  if (status === 0) return t('lookup.errors.network')
  const b = (body && typeof body === 'object' ? body : {}) as { code?: unknown; reason?: unknown; error?: { code?: unknown; type?: unknown; reason?: unknown } }
  const err = b.error && typeof b.error === 'object' ? b.error : {}
  let id = ''
  // Top-level code, then the nested error.code / error.type, then the other reason fields.
  for (const c of [str(b.code), str(err.code), str(err.type), str(b.reason), str(err.reason)]) {
    if (c && CODES[c]) {
      id = CODES[c]
      break
    }
  }
  if (!id && TYPES[str(err.type)]) id = TYPES[str(err.type)]
  if (!id) {
    if (status === 401) id = 'invalidKey'
    else if (status === 403) id = 'forbidden'
    else if (status === 429) id = 'rateLimited'
    else if (status >= 500) id = 'server'
  }
  if (id === 'notForResale') return t('lookup.resale.notAvailable')
  if (id === 'rateLimited') {
    const wait = retryAfterSeconds(retryAfter ?? undefined)
    return wait && wait > 0 ? t('lookup.errors.rateLimitedWait', { n: wait }) : t('lookup.errors.rateLimited')
  }
  if (id) return t(`lookup.errors.${id}`)
  return t('lookup.failed', { status })
}
