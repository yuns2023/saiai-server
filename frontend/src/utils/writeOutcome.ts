/**
 * True when a failed write was definitely refused by the server (an HTTP 4xx answer other than 408), so
 * nothing was stored. Anything else (no answer / network error / timeout / 408 / 5xx / unknown shape)
 * leaves the outcome unknown: the server may have committed before the error.
 */
export function isDefiniteRejection(err: unknown): boolean {
  const status = (err as { status?: unknown } | null)?.status
  return typeof status === 'number' && status >= 400 && status < 500 && status !== 408
}
