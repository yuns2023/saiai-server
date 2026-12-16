/**
 * Statuses in the 4xx range that still say nothing about whether the write happened: 408 (request timeout)
 * and 499 (client closed request, e.g. a proxy giving up) are like no answer at all.
 */
const UNKNOWN_4XX: ReadonlySet<number> = new Set([408, 499])

/**
 * True when a failed write was definitely refused by the server (an HTTP 4xx answer other than 408/499, e.g.
 * 400/403/409/429), so nothing was stored. Anything else (no answer / network error / axios cancel / timeout /
 * 408 / 499 / 5xx / unknown shape) leaves the outcome unknown: the server may have committed before the error.
 */
export function isDefiniteRejection(err: unknown): boolean {
  const status = (err as { status?: unknown } | null)?.status
  return typeof status === 'number' && status >= 400 && status < 500 && !UNKNOWN_4XX.has(status)
}
