import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { isChunkLoadError, reloadForNewBuild } from '../chunkReload'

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
  beforeEach(() => {
    sessionStorage.clear()
    vi.stubGlobal('location', { ...window.location, assign, reload })
  })
  afterEach(() => {
    vi.unstubAllGlobals()
    assign.mockReset()
    reload.mockReset()
  })

  it('reloads once, then stays put inside the guard window', () => {
    expect(reloadForNewBuild('/keys', 1_000_000)).toBe(true)
    expect(assign).toHaveBeenCalledWith('/keys')
    expect(reloadForNewBuild('/keys', 1_005_000)).toBe(false)
    expect(assign).toHaveBeenCalledTimes(1)
    expect(reloadForNewBuild(undefined, 1_011_000)).toBe(true)
    expect(reload).toHaveBeenCalledTimes(1)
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
