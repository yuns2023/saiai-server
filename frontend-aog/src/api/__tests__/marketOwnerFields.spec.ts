import { beforeEach, describe, expect, it, vi } from 'vitest'

const http = vi.hoisted(() => ({ get: vi.fn(), put: vi.fn(), post: vi.fn() }))
vi.mock('../client', () => ({ api: http }))

import { marketApi } from '../market'

const BASE = {
  account_id: 11, market_enabled: true, status: 'listed', version: 3, plan: 'pro', mode: 'shared', cooldown_hours: 24, next_switch_at: null,
  allowed_tiers: [], unavailable_reasons: [], can_list: false, can_unlist: true, upstream_windows: [], ask_rate: '0.0400', selected_group_id: 7
}

describe('marketApi owner fields (share rate, 同档报价排名, table by day)', () => {
  beforeEach(() => {
    http.get.mockReset()
    http.put.mockReset()
  })

  it('keeps a readable share rate and a consistent rank pair (GET and PUT)', async () => {
    http.get.mockResolvedValue({ data: { ...BASE, owner_share_rate: '0.8000', ask_rank: 2, ask_rank_total: 7 } })
    const v = await marketApi.getListing(11)
    expect(v.owner_share_rate).toBe('0.8000')
    expect([v.ask_rank, v.ask_rank_total]).toEqual([2, 7])
    http.put.mockResolvedValue({ data: { ...BASE, owner_share_rate: '0.7500', ask_rank: 1, ask_rank_total: 1 } })
    const p = await marketApi.setListing(11, { listed: true, group_id: 7, ask_rate: '0.04' })
    expect(p.owner_share_rate).toBe('0.7500')
    expect([p.ask_rank, p.ask_rank_total]).toEqual([1, 1])
  })

  it('older servers (keys absent), nulls and inconsistent pairs mean "no rank / no share"', async () => {
    for (const extra of [
      {},
      { owner_share_rate: null, ask_rank: null, ask_rank_total: null },
      { owner_share_rate: 'abc', ask_rank: 3, ask_rank_total: 2 },
      { owner_share_rate: '-0.2', ask_rank: 2, ask_rank_total: null },
      { ask_rank: 0, ask_rank_total: 5 },
      { ask_rank: 1.5, ask_rank_total: 5 }
    ]) {
      http.get.mockResolvedValue({ data: { ...BASE, ...extra } })
      const v = await marketApi.getListing(11)
      expect(v.owner_share_rate).toBeNull()
      expect([v.ask_rank, v.ask_rank_total]).toEqual([null, null])
    }
  })

  it('GET /hosted/earnings/daily sends days and the time zone; [] is "no sales"; a missing count is unknown', async () => {
    http.get.mockResolvedValue({
      data: {
        as_of: '2026-12-01T02:00:00Z',
        items: [
          { date: '2026-11-30', account_id: 8, sales: 3, standard_cost: '1.5', amount: '-0.25', frozen_amount: '0', available_amount: '-0.25' },
          { date: '2026-11-29', account_id: 8, standard_cost: '1', amount: '1', frozen_amount: '1', available_amount: '0' }
        ]
      }
    })
    const d = await marketApi.daily(30, 'Europe/Berlin')
    expect(http.get).toHaveBeenCalledWith('/hosted/earnings/daily', { params: { days: 30, timezone: 'Europe/Berlin' } })
    expect(d.as_of).toBe('2026-12-01T02:00:00Z')
    expect(d.items[0]).toEqual({ date: '2026-11-30', account_id: 8, sales: 3, standard_cost: '1.5', amount: '-0.25', frozen_amount: '0', available_amount: '-0.25' })
    // No count sent: unknown (null), never 0.
    expect(d.items[1].sales).toBeNull()
    http.get.mockResolvedValue({ data: { as_of: 'x', items: [] } })
    expect((await marketApi.daily(30, 'UTC')).items).toEqual([])
  })

  it('an answer without an items array, or with a row that cannot be placed, is unreadable (not "no sales")', async () => {
    for (const data of [{ as_of: 'x' }, { as_of: 'x', items: null }, { as_of: 'x', items: [{ date: 'yesterday', account_id: 8 }] }, { as_of: 'x', items: [null] }]) {
      http.get.mockResolvedValue({ data })
      await expect(marketApi.daily(30, 'UTC')).rejects.toMatchObject({ code: 'MALFORMED' })
    }
  })
})
