import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import type { HostedApplication, OwnedAccount } from '@/api'

const hosted = vi.hoisted(() => ({ listOwnedAccounts: vi.fn(), listApplications: vi.fn() }))
vi.mock('@/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api')>()
  return { ...actual, hostedApi: hosted }
})

import { useHostedStore } from '../hosted'

const acct = (status: 'listed' | 'unlisted') => ({ account_id: 8, current: true, display_name: '#8', windows: [], market_status: status }) as unknown as OwnedAccount

function deferred<T>() {
  let resolve!: (v: T) => void
  const promise = new Promise<T>((res) => (resolve = res))
  return { promise, resolve }
}

describe('hosted store: listing writes and the account list', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    hosted.listOwnedAccounts.mockReset()
    hosted.listApplications.mockReset()
  })

  it('a list read started while a write is open never clears "unsure"; only a read started after the write does', async () => {
    const store = useHostedStore()
    const during = deferred<OwnedAccount[]>()
    const after = deferred<OwnedAccount[]>()
    hosted.listOwnedAccounts.mockReturnValueOnce(during.promise).mockReturnValueOnce(after.promise)
    store.beginListingWrite()
    expect(store.listingUnsure).toBe(true)
    // A shell refresh starts while the PUT is open (before it commits): it may still say "listed".
    void store.load()
    store.endListingWrite()
    during.resolve([acct('listed')])
    await flushPromises()
    expect(store.listingUnsure).toBe(true)
    // The read issued after the write answers: current again.
    expect(hosted.listOwnedAccounts).toHaveBeenCalledTimes(2)
    after.resolve([acct('unlisted')])
    await flushPromises()
    expect(store.listingUnsure).toBe(false)
    expect(store.accounts[0].market_status).toBe('unlisted')
  })

  it('a read started before a write and answered after it finished does not clear "unsure" either', async () => {
    const store = useHostedStore()
    const before = deferred<OwnedAccount[]>()
    const after = deferred<OwnedAccount[]>()
    hosted.listOwnedAccounts.mockReturnValueOnce(before.promise).mockReturnValueOnce(after.promise)
    void store.load()
    store.beginListingWrite()
    store.endListingWrite()
    before.resolve([acct('listed')])
    await flushPromises()
    expect(store.listingUnsure).toBe(true)
    after.resolve([acct('unlisted')])
    await flushPromises()
    expect(store.listingUnsure).toBe(false)
  })

  it('two overlapping writes: unsure until a read after both', async () => {
    const store = useHostedStore()
    hosted.listOwnedAccounts.mockResolvedValue([acct('listed')])
    store.beginListingWrite()
    store.beginListingWrite()
    store.endListingWrite()
    await flushPromises()
    expect(store.listingUnsure).toBe(true)
    store.endListingWrite()
    await flushPromises()
    expect(store.listingUnsure).toBe(false)
  })

  it('applications: concurrent reads share one request; a fresh one waits and reads again', async () => {
    const store = useHostedStore()
    const first = deferred<HostedApplication[]>()
    hosted.listApplications.mockReturnValueOnce(first.promise).mockResolvedValueOnce([])
    const a = store.fetchApplications()
    const b = store.fetchApplications()
    await flushPromises()
    expect(hosted.listApplications).toHaveBeenCalledTimes(1)
    const c = store.fetchApplications(true)
    first.resolve([{ id: 1 } as HostedApplication])
    expect(await a).toHaveLength(1)
    expect(await b).toHaveLength(1)
    expect(await c).toEqual([])
    expect(hosted.listApplications).toHaveBeenCalledTimes(2)
    expect(store.hasApplications).toBe(false)
  })
})
