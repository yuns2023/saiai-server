import { afterEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import type { User } from '@/types'

const api = vi.hoisted(() => ({ me: vi.fn() }))
vi.mock('@/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api')>()
  return { ...actual, authApi: { ...actual.authApi, me: api.me } }
})

import { useAuthStore } from '../auth'

function deferred<T>() {
  let resolve!: (v: T) => void
  const promise = new Promise<T>((r) => (resolve = r))
  return { promise, resolve }
}
const user = (balance: number) => ({ id: 7, email: 'u@example.test', role: 'user', balance }) as unknown as User

afterEach(() => {
  api.me.mockReset()
  localStorage.clear()
})

describe('auth.refreshUser: an older /auth/me answering late', () => {
  it('does not overwrite the newer balance', async () => {
    setActivePinia(createPinia())
    const auth = useAuthStore()
    auth.token = 'tok'
    auth.user = user(1)
    const older = deferred<User>()
    api.me.mockReturnValueOnce(older.promise).mockResolvedValueOnce(user(20))
    const first = auth.refreshUser()
    await auth.refreshUser()
    expect(auth.user?.balance).toBe(20)
    older.resolve(user(1))
    // The caller still gets its own answer; the store keeps the newer one.
    expect((await first).balance).toBe(1)
    expect(auth.user?.balance).toBe(20)
  })

  it('in order, the later answer wins', async () => {
    setActivePinia(createPinia())
    const auth = useAuthStore()
    auth.token = 'tok'
    api.me.mockResolvedValueOnce(user(1)).mockResolvedValueOnce(user(5))
    await auth.refreshUser()
    await auth.refreshUser()
    expect(auth.user?.balance).toBe(5)
  })
})
