/**
 * After a deploy an open tab still runs the previous build. When it navigates to a page whose code chunk the
 * new build no longer has, the dynamic import fails (the server answers 404, uncached). Load the target page
 * once as a full page so the tab picks up the new build. The attempt is remembered until a navigation succeeds
 * (clearChunkReloadMark), so a failure that persists (an outage, however slow) never turns into a reload loop.
 */
const RELOAD_KEY = 'aog:chunk-reload'

/** Messages browsers use for a failed dynamic import (Chrome/Edge, Safari, Firefox) and Vite's CSS preload. */
const CHUNK_ERROR = /Failed to fetch dynamically imported module|Importing a module script failed|error loading dynamically imported module|Unable to preload CSS/i

export function isChunkLoadError(err: unknown): boolean {
  const message = err instanceof Error ? err.message : typeof err === 'string' ? err : ''
  return CHUNK_ERROR.test(message)
}

/**
 * Loads `target` (an in-app path such as the route being navigated to) as a full page, once. Returns true when
 * it did. Refuses anything that does not resolve to this origin; reloads in place when the target is the
 * current document.
 */
export function reloadForNewBuild(target: string): boolean {
  let url: URL
  try {
    url = new URL(target, window.location.origin)
  } catch {
    return false
  }
  if (url.origin !== window.location.origin) return false
  try {
    if (sessionStorage.getItem(RELOAD_KEY)) return false
    sessionStorage.setItem(RELOAD_KEY, '1')
  } catch {
    // No sessionStorage (privacy mode): without the mark a reload could loop, so do nothing.
    return false
  }
  const current = window.location.pathname + window.location.search + window.location.hash
  if (url.pathname + url.search + url.hash === current) window.location.reload()
  else window.location.assign(url.href)
  return true
}

/** A navigation succeeded: the next missing chunk (after a later deploy) may reload again. */
export function clearChunkReloadMark(): void {
  try {
    sessionStorage.removeItem(RELOAD_KEY)
  } catch {
    // nothing to clear
  }
}
