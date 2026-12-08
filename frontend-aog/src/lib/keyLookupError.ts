/**
 * Text for a failed key lookup (GET /v1/usage with the key). That endpoint answers in the gateway's shapes, not
 * the /api/v1 envelope: a top-level string `code` (API key middleware: INVALID_API_KEY, API_KEY_DISABLED,
 * USER_INACTIVE …) or `{ error: { type, code?, message } }` (the usage handler). The server's message is never
 * shown (English, possibly brand text): known codes first, then the error code / type, then the HTTP status.
 */
import { retryAfterSeconds } from '@/api/client'

type T = (key: string, values?: Record<string, unknown>) => string

/** `code` / `error.code` / reason values with their own message (lookup.errors.*). A Map: no inherited keys. */
const CODES = new Map<string, string>([
  ['INVALID_API_KEY', 'invalidKey'],
  ['API_KEY_REQUIRED', 'keyRequired'],
  ['API_KEY_DISABLED', 'keyDisabled'],
  ['USER_NOT_FOUND', 'userNotFound'],
  ['USER_INACTIVE', 'userInactive'],
  ['GROUP_INACTIVE', 'groupInactive'],
  ['ACCESS_DENIED', 'ipDenied'],
  ['NOT_AVAILABLE_FOR_RESALE_KEY', 'notForResale']
])

/** `error.type` values (Anthropic-style errors from the usage handler). */
const TYPES = new Map<string, string>([
  ['authentication_error', 'invalidKey'],
  ['permission_error', 'forbidden'],
  ['rate_limit_error', 'rateLimited'],
  ['NOT_AVAILABLE_FOR_RESALE_KEY', 'notForResale']
])

function str(v: unknown): string {
  return typeof v === 'string' ? v : ''
}

/** status 0 = no answer (fetch threw); body = the parsed JSON body or null; retryAfter = the header value. */
export function keyLookupErrorText(t: T, status: number, body: unknown, retryAfter?: string | null): string {
  if (status === 0) return t('lookup.errors.network')
  const b = (body && typeof body === 'object' ? body : {}) as { code?: unknown; reason?: unknown; error?: { code?: unknown; type?: unknown; reason?: unknown } }
  const err = b.error && typeof b.error === 'object' ? b.error : {}
  // Strictly in this order, the first field that is known wins: top-level code, error.code, error.type, then the
  // reason fields; the HTTP status only when none is known.
  const fields: Array<[string, Map<string, string>]> = [
    [str(b.code), CODES],
    [str(err.code), CODES],
    [str(err.type), TYPES],
    [str(b.reason), CODES],
    [str(err.reason), CODES]
  ]
  let id = ''
  for (const [value, table] of fields) {
    const hit = value ? table.get(value) : undefined
    if (hit) {
      id = hit
      break
    }
  }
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
