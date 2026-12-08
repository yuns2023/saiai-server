import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { router } from '@/router'

describe('router: missing page chunk after a deploy', () => {
  const assign = vi.fn()
  const reload = vi.fn()
  beforeEach(async () => {
    setActivePinia(createPinia())
    sessionStorage.clear()
    vi.stubGlobal('location', Object.assign(new URL('https://ccyou.dev/status'), { assign, reload }))
    await router.push('/status').catch(() => undefined)
    router.addRoute({ path: '/gone', component: () => Promise.reject(new TypeError('Failed to fetch dynamically imported module: https://ccyou.dev/_aog/Gone-AbCdEfGh.js')) })
    router.addRoute({ path: '/broken', component: () => Promise.reject(new TypeError('x is not a function')) })
  })
  afterEach(() => {
    vi.unstubAllGlobals()
    assign.mockReset()
    reload.mockReset()
  })

  it('opens the target page (not the current one) as a full page once', async () => {
    await router.push('/gone?x=1').catch(() => undefined)
    expect(assign).toHaveBeenCalledWith('https://ccyou.dev/gone?x=1')
    expect(reload).not.toHaveBeenCalled()
  })

  it('leaves other module errors to the normal error path', async () => {
    await router.push('/broken').catch(() => undefined)
    expect(assign).not.toHaveBeenCalled()
    expect(reload).not.toHaveBeenCalled()
  })
})
