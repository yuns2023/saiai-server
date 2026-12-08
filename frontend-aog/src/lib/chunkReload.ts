/**
 * After a deploy an open tab still runs the previous build. When it navigates to a page whose code chunk the
 * new build no longer has, the dynamic import fails (the server answers 404, uncached). Reload once so the tab
 * picks up the new build; a second failure within the guard window is left to the normal error path, so a
 * real outage never turns into a reload loop.
 */
const RELOAD_KEY = 'aog:chunk-reload-at'
const GUARD_MS = 10_000

/** Messages browsers use for a failed dynamic import (Chrome/Edge, Safari, Firefox). */
const CHUNK_ERROR = /Failed to fetch dynamically imported module|Importing a module script failed|error loading dynamically imported module|Unable to preload CSS/i

export function isChunkLoadError(err: unknown): boolean {
  const message = err instanceof Error ? err.message : typeof err === 'string' ? err : ''
  return CHUNK_ERROR.test(message)
}

/** Reloads (or opens `target`) unless a reload already happened within the guard window; true when it did. */
export function reloadForNewBuild(target?: string, now = Date.now()): boolean {
  try {
    const last = Number(sessionStorage.getItem(RELOAD_KEY) || 0)
    if (now - last < GUARD_MS) return false
    sessionStorage.setItem(RELOAD_KEY, String(now))
  } catch {
    // No sessionStorage (privacy mode): without a guard a reload could loop, so do nothing.
    return false
  }
  if (target) window.location.assign(target)
  else window.location.reload()
  return true
}
