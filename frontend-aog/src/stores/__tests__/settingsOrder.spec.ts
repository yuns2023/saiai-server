import { afterEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import type { PublicSettings } from '@/types'

const api = vi.hoisted(() => ({ publicSettings: vi.fn() }))
vi.mock('@/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api')>()
  return { ...actual, authApi: { ...actual.authApi, publicSettings: api.publicSettings } }
})

import { useAppStore } from '../app'

function deferred<T>() {
  let resolve!: (v: T) => void
  let reject!: (e: unknown) => void
  const promise = new Promise<T>((r, j) => ((resolve = r), (reject = j)))
  return { promise, resolve, reject }
}
const settings = (on: boolean) => ({ site_name: 'x', key_resale_enabled: on }) as unknown as PublicSettings

afterEach(() => api.publicSettings.mockReset())

describe('app store: forced settings reads finishing out of order', () => {
  it('an older answer arriving after a newer one does not overwrite it', async () => {
    setActivePinia(createPinia())
    const app = useAppStore()
    app.settings = settings(true)
    const older = deferred<PublicSettings>()
    const newer = deferred<PublicSettings>()
    api.publicSettings.mockReturnValueOnce(older.promise).mockReturnValueOnce(newer.promise)
    const a = app.loadSettings(true)
    const b = app.loadSettings(true)
    newer.resolve(settings(false))
    await b
    older.resolve(settings(true))
    await a
    expect(app.keyResaleEnabled).toBe(false)
  })

  it('an older failure arriving after a newer success changes nothing', async () => {
    setActivePinia(createPinia())
    const app = useAppStore()
    app.settings = null
    const older = deferred<PublicSettings>()
    const newer = deferred<PublicSettings>()
    api.publicSettings.mockReturnValueOnce(older.promise).mockReturnValueOnce(newer.promise)
    const a = app.loadSettings(true)
    const b = app.loadSettings(true)
    newer.resolve(settings(true))
    await b
    older.reject(new Error('network'))
    await a
    expect(app.keyResaleEnabled).toBe(true)
    expect(app.settingsFailed).toBe(false)
  })
})
