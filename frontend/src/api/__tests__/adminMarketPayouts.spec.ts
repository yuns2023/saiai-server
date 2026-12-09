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
    expect(page.items[0]).toMatchObject({
      owner_email: null,
      amount: null,
      approval_threshold_at_create: null,
      approval_decision: null,
      decided_by_admin_id: null,
      decided_by_admin_email: null,
      decided_at: null,
      decision_note: null
    })
    expect(page.items[0]).not.toHaveProperty('claimed_quota_day')
    expect(page.next_cursor).toBe(3)
    http.get.mockResolvedValue({ data: { items: [{ id: 1, user_id: 7, network: 'arbitrum-one' }, { id: 2, user_id: 7, revoked_at: null, owner_email: 'o@example.com' }], next_cursor: null } })
    const d = await marketAPI.payoutDestinations()
    expect(d.items[0].revoked_at).toBeUndefined()
    expect(d.items[0].owner_email).toBeNull()
    expect(d.items[1].revoked_at).toBeNull()
    expect(d.items[1].owner_email).toBe('o@example.com')
  })

  it('settings: every field required in the answer; PUT sends exactly enabled, min and the threshold', async () => {
    http.get.mockResolvedValue({ data: { enabled: false, min_usd: '10.00', max_usd: '200.00' } })
    await expect(marketAPI.payoutSettings()).rejects.toMatchObject({ code: 'MALFORMED' })
    // A form object carrying a stale extra field never sends it (the server refuses unknown fields).
    const body = { enabled: true, min_usd: '10', approval_threshold_usd: '250', max_usd: '200' } as unknown as Parameters<typeof marketAPI.updatePayoutSettings>[0]
    http.put.mockResolvedValue({ data: { enabled: true, min_usd: '10.00', approval_threshold_usd: '250.00' } })
    expect(await marketAPI.updatePayoutSettings(body)).toEqual({ enabled: true, min_usd: '10.00', approval_threshold_usd: '250.00' })
    expect(http.put).toHaveBeenCalledWith('/admin/market/payouts/settings', { enabled: true, min_usd: '10', approval_threshold_usd: '250' })
  })

  it('decisions: approve / reject by id; the answer is the request as it is now, with replayed', async () => {
    http.post.mockResolvedValue({
      data: {
        id: 12,
        status: 'queued',
        amount: '250.00',
        approval_threshold_at_create: '200.00',
        approval_decision: 'approved',
        decided_by_admin_id: 3,
        decided_by_admin_email: 'a@example.com',
        decided_at: '2026-12-09T01:00:00Z',
        replayed: true
      }
    })
    const res = await marketAPI.decidePayout(12, 'approved')
    expect(http.post).toHaveBeenCalledWith('/admin/market/payouts/12/approve', {})
    expect(res).toMatchObject({ id: 12, status: 'queued', approval_decision: 'approved', decided_by_admin_id: 3, approval_threshold_at_create: '200.00', replayed: true })
    http.post.mockResolvedValue({ data: { id: 13, status: 'cancelled', approval_decision: 'maybe' } })
    const rej = await marketAPI.decidePayout(13, 'rejected')
    expect(http.post).toHaveBeenLastCalledWith('/admin/market/payouts/13/reject', {})
    expect(rej.approval_decision).toBeNull()
    expect(rej.replayed).toBe(false)
    http.post.mockResolvedValue({ data: null })
    await expect(marketAPI.decidePayout(14, 'rejected')).rejects.toMatchObject({ code: 'MALFORMED' })
  })
})
