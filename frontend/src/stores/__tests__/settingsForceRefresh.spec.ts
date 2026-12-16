import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'

const authApi = vi.hoisted(() => ({ getPublicSettings: vi.fn() }))
const adminApi = vi.hoisted(() => ({
  settings: { getSettings: vi.fn() },
  cryptoPay: { getSettings: vi.fn() }
}))
vi.mock('@/api/auth', () => authApi)
vi.mock('@/api', () => ({ adminAPI: adminApi }))

import { useAppStore } from '@/stores/app'
import { useAdminSettingsStore } from '@/stores/adminSettings'

function deferred<T>() {
  let resolve!: (v: T) => void
  const promise = new Promise<T>((res) => (resolve = res))
  return { promise, resolve }
}

describe('forced settings refresh never returns a request that started before the write', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    vi.clearAllMocks()
    delete (window as any).__APP_CONFIG__
  })

  it('app store: a forced fetch during a running one waits, then fetches again (once for all waiters)', async () => {
    const first = deferred<any>()
    authApi.getPublicSettings.mockReturnValueOnce(first.promise).mockResolvedValue({ site_name: 'New name' })
    const store = useAppStore()
    const running = store.fetchPublicSettings(true)
    const forcedA = store.fetchPublicSettings(true)
    const forcedB = store.fetchPublicSettings(true)
    // A plain call still does not duplicate.
    expect(await store.fetchPublicSettings()).toBeNull()
    first.resolve({ site_name: 'Old name' })
    await running
    const [a, b] = await Promise.all([forcedA, forcedB])
    expect(authApi.getPublicSettings).toHaveBeenCalledTimes(2)
    expect(a).toEqual({ site_name: 'New name' })
    expect(b).toEqual({ site_name: 'New name' })
    expect(store.siteName).toBe('New name')
  })

  it('admin settings store: same rule', async () => {
    const first = deferred<any>()
    adminApi.cryptoPay.getSettings.mockResolvedValue({ feature_configured: false })
    adminApi.settings.getSettings
      .mockReturnValueOnce(first.promise)
      .mockResolvedValue({ market_enabled: true, custom_menu_items: [] })
    const store = useAdminSettingsStore()
    const running = store.fetch(true)
    const forced = store.fetch(true)
    await store.fetch()
    first.resolve({ market_enabled: false, custom_menu_items: [] })
    await running
    await forced
    expect(adminApi.settings.getSettings).toHaveBeenCalledTimes(2)
    expect(store.marketEnabled).toBe(true)
  })
})
