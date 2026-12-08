import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { clearChunkReloadMark, isChunkLoadError, reloadForNewBuild } from '../chunkReload'

describe('isChunkLoadError', () => {
  it('recognises failed dynamic imports in each browser', () => {
    expect(isChunkLoadError(new TypeError('Failed to fetch dynamically imported module: https://x/_aog/KeysView-a1B2c3D4.js'))).toBe(true)
    expect(isChunkLoadError(new TypeError('Importing a module script failed.'))).toBe(true)
    expect(isChunkLoadError(new TypeError('error loading dynamically imported module'))).toBe(true)
    expect(isChunkLoadError(new Error('Unable to preload CSS for /_aog/x-AbCdEfGh.css'))).toBe(true)
  })
  it('ignores other errors', () => {
    expect(isChunkLoadError(new Error('Request failed with status code 500'))).toBe(false)
    expect(isChunkLoadError(undefined)).toBe(false)
    expect(isChunkLoadError({ message: 'Failed to fetch dynamically imported module' })).toBe(false)
  })
})

describe('reloadForNewBuild', () => {
  const assign = vi.fn()
  const reload = vi.fn()
  const setLocation = (path: string) =>
    vi.stubGlobal('location', Object.assign(new URL(path, 'https://ccyou.dev'), { assign, reload }))
  beforeEach(() => {
    sessionStorage.clear()
    setLocation('/dashboard')
  })
  afterEach(() => {
    vi.unstubAllGlobals()
    assign.mockReset()
    reload.mockReset()
  })

  it('opens the navigation target once, until a navigation succeeds', () => {
    expect(reloadForNewBuild('/keys?tab=1')).toBe(true)
    expect(assign).toHaveBeenCalledWith('https://ccyou.dev/keys?tab=1')
    // The full page load fails again (slow outage): no second reload, however late.
    expect(reloadForNewBuild('/keys?tab=1')).toBe(false)
    expect(assign).toHaveBeenCalledTimes(1)
    clearChunkReloadMark()
    expect(reloadForNewBuild('/billing')).toBe(true)
    expect(assign).toHaveBeenCalledTimes(2)
  })

  it('reloads in place when the target is the current document', () => {
    setLocation('/oauth/callback?state=x#access_token=t')
    expect(reloadForNewBuild('/oauth/callback?state=x#access_token=t')).toBe(true)
    expect(reload).toHaveBeenCalledTimes(1)
    expect(assign).not.toHaveBeenCalled()
  })

  it('never leaves the origin', () => {
    expect(reloadForNewBuild('//evil.example/x')).toBe(false)
    expect(reloadForNewBuild('https://evil.example/')).toBe(false)
    expect(assign).not.toHaveBeenCalled()
    expect(reload).not.toHaveBeenCalled()
  })

  it('does nothing without sessionStorage (no loop guard)', () => {
    const spy = vi.spyOn(Storage.prototype, 'getItem').mockImplementation(() => {
      throw new Error('denied')
    })
    expect(reloadForNewBuild('/keys')).toBe(false)
    expect(assign).not.toHaveBeenCalled()
    spy.mockRestore()
  })
})
