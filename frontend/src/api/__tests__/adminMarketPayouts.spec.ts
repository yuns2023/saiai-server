import { beforeEach, describe, expect, it, vi } from 'vitest'

const http = vi.hoisted(() => ({ get: vi.fn(), put: vi.fn(), post: vi.fn(), delete: vi.fn() }))
vi.mock('@/api/client', () => ({ apiClient: http }))

import { marketAPI } from '@/api/admin/market'

describe('marketAPI payouts', () => {
  beforeEach(() => {
    for (const f of Object.values(http)) f.mockReset()
  })

  it('a list without items or with unreadable rows is an error, never an empty queue', async () => {
    http.get.mockResolvedValue({ data: {} })
    await expect(marketAPI.payoutRequests()).rejects.toMatchObject({ code: 'MALFORMED' })
    http.get.mockResolvedValue({ data: { items: [{ owner_user_id: 7 }] } })
    await expect(marketAPI.payoutDestinations()).rejects.toMatchObject({ code: 'MALFORMED' })
  })

  it('absent values stay unknown: owner email, amount, removal', async () => {
    http.get.mockResolvedValue({ data: { items: [{ id: 3, owner_user_id: 7, status: 'queued' }], next_cursor: 3 } })
    const page = await marketAPI.payoutRequests({ status: 'queued', cursor: 9, limit: 50 })
    expect(http.get).toHaveBeenCalledWith('/admin/market/payouts', { params: { status: 'queued', cursor: 9, limit: 50 } })
    expect(page.items[0]).toMatchObject({ owner_email: null, amount: null, claimed_quota_day: null })
    expect(page.next_cursor).toBe(3)
    http.get.mockResolvedValue({ data: { items: [{ id: 1, user_id: 7, network: 'arbitrum-one' }, { id: 2, user_id: 7, revoked_at: null, owner_email: 'o@example.com' }], next_cursor: null } })
    const d = await marketAPI.payoutDestinations()
    expect(d.items[0].revoked_at).toBeUndefined()
    expect(d.items[0].owner_email).toBeNull()
    expect(d.items[1].revoked_at).toBeNull()
    expect(d.items[1].owner_email).toBe('o@example.com')
  })

  it('settings: every field required in the answer; PUT sends all four', async () => {
    http.get.mockResolvedValue({ data: { enabled: false, min_usd: '10.00', max_usd: '200.00' } })
    await expect(marketAPI.payoutSettings()).rejects.toMatchObject({ code: 'MALFORMED' })
    const body = { enabled: true, min_usd: '10', max_usd: '200', daily_cap_usd: '300' }
    http.put.mockResolvedValue({ data: { enabled: true, min_usd: '10.00', max_usd: '200.00', daily_cap_usd: '300.00' } })
    expect(await marketAPI.updatePayoutSettings(body)).toEqual({ enabled: true, min_usd: '10.00', max_usd: '200.00', daily_cap_usd: '300.00' })
    expect(http.put).toHaveBeenCalledWith('/admin/market/payouts/settings', body)
  })
})
