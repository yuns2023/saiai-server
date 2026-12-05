import { beforeEach, describe, expect, it, vi } from 'vitest'

const http = vi.hoisted(() => ({ get: vi.fn(), put: vi.fn(), post: vi.fn() }))
vi.mock('../client', () => ({ api: http }))

import { payoutsApi } from '../payouts'

describe('payoutsApi', () => {
  beforeEach(() => {
    for (const f of Object.values(http)) f.mockReset()
  })

  it('config: requests_open, amounts and option lists the server did not send are unknown (null), never closed / 0 / all', async () => {
    http.get.mockResolvedValue({ data: { requests_open: false, min_usd: '10.00', max_usd: '200.00', daily_cap_usd: '300.00', networks: ['arbitrum-one', 'solana-mainnet'], assets: ['USDC', 'USDT'] } })
    expect(await payoutsApi.config()).toEqual({ requests_open: false, min_usd: '10.00', max_usd: '200.00', daily_cap_usd: '300.00', networks: ['arbitrum-one', 'solana-mainnet'], assets: ['USDC', 'USDT'] })
    expect(http.get).toHaveBeenCalledWith('/hosted/payouts/config')
    http.get.mockResolvedValue({ data: { requests_open: 'true', min_usd: 'x' } })
    expect(await payoutsApi.config()).toEqual({ requests_open: null, min_usd: null, max_usd: null, daily_cap_usd: null, networks: null, assets: null })
  })

  it('destinations: keeps the usable flag and time; absent ones are unknown; a missing list is unreadable', async () => {
    http.get.mockResolvedValue({
      data: {
        items: [
          { id: 3, network: 'solana-mainnet', asset: 'USDC', address: 'abc', token_account: 'ata', created_at: '2026-12-05T00:00:00Z', usable_at: '2026-12-06T00:00:00Z', usable: false },
          { id: 4, network: 'arbitrum-one', asset: 'USDT', address: '0x1' }
        ],
        as_of: '2026-12-05T01:00:00Z'
      }
    })
    const d = await payoutsApi.destinations()
    expect(d.items[0]).toEqual({ id: 3, network: 'solana-mainnet', asset: 'USDC', address: 'abc', token_account: 'ata', created_at: '2026-12-05T00:00:00Z', usable_at: '2026-12-06T00:00:00Z', usable: false })
    expect(d.items[1]).toMatchObject({ usable: null, usable_at: null, token_account: null })
    http.get.mockResolvedValue({ data: {} })
    await expect(payoutsApi.destinations()).rejects.toMatchObject({ code: 'MALFORMED' })
    http.get.mockResolvedValue({ data: { items: [{ network: 'x' }] } })
    await expect(payoutsApi.destinations()).rejects.toMatchObject({ code: 'MALFORMED' })
  })

  it('set / revoke send exactly the snapshot given', async () => {
    http.put.mockResolvedValue({ data: { id: 9, network: 'arbitrum-one', asset: 'USDC', address: '0xA', token_account: null, created_at: '2026-12-05T00:00:00Z', usable_at: '2026-12-06T00:00:00Z', usable: false } })
    const body = { network: 'arbitrum-one', asset: 'USDC', address: '0xA', password: 'pw', totp_code: '' }
    expect((await payoutsApi.setDestination(body))?.usable_at).toBe('2026-12-06T00:00:00Z')
    expect(http.put).toHaveBeenCalledWith('/hosted/payouts/destinations', body)
    http.post.mockResolvedValue({ data: {} })
    await payoutsApi.revokeDestination({ network: 'arbitrum-one', asset: 'USDC', destination_id: 9, password: 'pw', totp_code: '1' })
    expect(http.post).toHaveBeenCalledWith('/hosted/payouts/destinations/revoke', { network: 'arbitrum-one', asset: 'USDC', destination_id: 9, password: 'pw', totp_code: '1' })
  })

  it('list pages by cursor; an absent amount is unknown; create carries the request id; cancel by id', async () => {
    http.get.mockResolvedValue({ data: { items: [{ id: 5, request_id: 'r', network: 'arbitrum-one', asset: 'USDC', address: '0x1', status: 'paid', final_tx_id: '0xabc' }], next_cursor: 5 } })
    const page = await payoutsApi.list(9, 20)
    expect(http.get).toHaveBeenCalledWith('/hosted/payouts', { params: { limit: 20, cursor: 9 } })
    expect(page.next_cursor).toBe(5)
    expect(page.items[0]).toMatchObject({ amount: null, final_tx_id: '0xabc', paid_at: null, quota_day: null, claimed_quota_day: null, replayed: false })
    http.get.mockResolvedValue({ data: { items: null } })
    await expect(payoutsApi.list(null)).rejects.toMatchObject({ code: 'MALFORMED' })

    http.post.mockResolvedValue({ data: { id: 6, request_id: 'u', network: 'arbitrum-one', asset: 'USDC', address: '0x1', amount: '12.50', status: 'queued', replayed: true } })
    const created = await payoutsApi.create({ request_id: 'u', network: 'arbitrum-one', asset: 'USDC', amount: '12.5', destination_id: 3 })
    expect(http.post).toHaveBeenCalledWith('/hosted/payouts', { request_id: 'u', network: 'arbitrum-one', asset: 'USDC', amount: '12.5', destination_id: 3 })
    expect(created).toMatchObject({ amount: '12.50', replayed: true })
    await payoutsApi.cancel(6)
    expect(http.post).toHaveBeenLastCalledWith('/hosted/payouts/6/cancel')
  })

  it('quota days: YYYY-MM-DD kept; absent or unreadable is null (never a guessed day)', async () => {
    const row = { id: 5, request_id: 'r', network: 'arbitrum-one', asset: 'USDC', address: '0x1', status: 'queued' }
    http.get.mockResolvedValue({
      data: {
        items: [
          { ...row, quota_day: '2026-12-05', claimed_quota_day: '2026-12-06' },
          { ...row, id: 4, quota_day: '12/05/2026', claimed_quota_day: '' },
          { ...row, id: 3, quota_day: 20261205, claimed_quota_day: null },
          { ...row, id: 2, quota_day: '2027-02-30', claimed_quota_day: '2026-13-01' }
        ],
        next_cursor: null
      }
    })
    const page = await payoutsApi.list(null)
    expect(page.items.map((r) => [r.quota_day, r.claimed_quota_day])).toEqual([
      ['2026-12-05', '2026-12-06'],
      [null, null],
      [null, null],
      [null, null]
    ])
  })
})
