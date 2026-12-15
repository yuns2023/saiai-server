import { describe, expect, it, vi } from 'vitest'

vi.mock('@/api/admin', () => ({ adminAPI: { accounts: { getById: vi.fn() } } }))

import { readAccountDenyLists, useAccountDenyLists } from '../useAccountDenyLists'

function deferred<T>() {
  let resolve!: (v: T) => void
  let reject!: (e: unknown) => void
  const promise = new Promise<T>((res, rej) => { resolve = res; reject = rej })
  return { promise, resolve, reject }
}

describe('useAccountDenyLists', () => {
  it('submits nothing until the lists are loaded, then submits ids', async () => {
    const pending = deferred<any>()
    const lists = useAccountDenyLists(() => pending.promise)
    expect(lists.payload()).toEqual({})
    const loading = lists.load(16)
    expect(lists.state.value).toBe('loading')
    expect(lists.payload()).toEqual({}, 'an unloaded state never sends []')
    pending.resolve({ id: 16, denied_user_ids: [], denied_api_keys: [{ id: 2, user_id: 1, name: 'relay' }] })
    await loading
    expect(lists.state.value).toBe('loaded')
    expect(lists.payload()).toEqual({ denied_user_ids: [], denied_api_key_ids: [2] })
  })

  it('treats an absent field or a failed read as unknown, never as empty', async () => {
    const absent = useAccountDenyLists(async () => ({ id: 16, denied_user_ids: [4] }) as any)
    await absent.load(16)
    expect(absent.state.value).toBe('unknown')
    expect(absent.payload()).toEqual({})

    const failed = useAccountDenyLists(async () => { throw new Error('500') })
    await failed.load(16)
    expect(failed.state.value).toBe('unknown')
    expect(failed.payload()).toEqual({})
    expect(readAccountDenyLists(null)).toBeNull()
  })

  it('ignores a response for a previously opened account', async () => {
    const first = deferred<any>()
    const second = deferred<any>()
    const calls = [first, second]
    const lists = useAccountDenyLists(() => calls.shift()!.promise)
    const a = lists.load(16)
    const b = lists.load(17)
    second.resolve({ id: 17, denied_user_ids: [9], denied_api_keys: [] })
    await b
    first.resolve({ id: 16, denied_user_ids: [1], denied_api_keys: [] })
    await a
    expect(lists.userIDs.value).toEqual([9])
    lists.reset()
    expect(lists.state.value).toBe('idle')
    expect(lists.payload()).toEqual({})
  })
})
