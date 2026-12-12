import { beforeEach, describe, expect, it, vi } from 'vitest'
import { exportCodes, generate } from '../admin/redeem'

const client = vi.hoisted(() => ({ get: vi.fn(), post: vi.fn() }))
vi.mock('../client', () => ({ apiClient: client }))

describe('Admin redeem one-per-user batch API', () => {
  beforeEach(() => vi.clearAllMocks())

  it('sends one_per_user only when asked and never for invitation codes', async () => {
    client.post.mockResolvedValue({ data: [] })
    await generate(3, 'balance', 5, undefined, undefined, true)
    expect(client.post.mock.calls[0][1]).toEqual({ count: 3, type: 'balance', value: 5, one_per_user: true })

    await generate(3, 'balance', 5)
    expect(client.post.mock.calls[1][1]).toEqual({ count: 3, type: 'balance', value: 5 })

    await generate(2, 'invitation', 0, undefined, undefined, true)
    expect(client.post.mock.calls[2][1]).toEqual({ count: 2, type: 'invitation', value: 0 })
  })

  it('passes the search (batch id) filter to the CSV export', async () => {
    client.get.mockResolvedValue({ data: new Blob() })
    await exportCodes({ search: 'batch-uuid' })
    expect(client.get.mock.calls[0][1].params).toEqual({ search: 'batch-uuid' })
  })
})
