import { afterEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import type { User } from '@/types'

const api = vi.hoisted(() => ({ me: vi.fn() }))
vi.mock('@/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api')>()
  return { ...actual, authApi: { ...actual.authApi, me: api.me } }
})

import { useAuthStore } from '../auth'
import { readUser } from '@/api/session'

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

  it('an OAuth sign-in read answering after a newer refresh keeps the newer user (memory and storage)', async () => {
    setActivePinia(createPinia())
    const auth = useAuthStore()
    const older = deferred<User>()
    api.me.mockReturnValueOnce(older.promise).mockResolvedValueOnce(user(20))
    const signIn = auth.adoptTokens('acc', 'ref', 3600)
    await auth.refreshUser()
    older.resolve(user(1))
    await signIn
    expect(auth.user?.balance).toBe(20)
    expect(readUser<User>()?.balance).toBe(20)
  })
})
