import { beforeEach, describe, expect, it, vi } from 'vitest'

const http = vi.hoisted(() => ({ get: vi.fn(), post: vi.fn() }))
vi.mock('../client', () => ({ api: http }))

import { hostedApi } from '../hosted'

describe('hostedApi', () => {
  beforeEach(() => {
    http.get.mockReset()
    http.post.mockReset()
  })

  it('GET /hosted/owned-accounts returns the items (null-safe)', async () => {
    http.get.mockResolvedValue({ data: { items: null } })
    expect(await hostedApi.listOwnedAccounts()).toEqual([])
    expect(http.get).toHaveBeenCalledWith('/hosted/owned-accounts')

    http.get.mockResolvedValue({ data: { items: [{ account_id: 3, current: false, windows: null }] } })
    const [a] = await hostedApi.listOwnedAccounts()
    expect(a.account_id).toBe(3)
    expect(a.windows).toEqual([])
  })

  it('GET /hosted/owned-accounts/:id/usage sends the window, limit and cursor', async () => {
    http.get.mockResolvedValue({ data: { items: [], next_cursor: 'c2' } })
    const page = await hostedApi.listOwnedAccountUsage(12, { start: '2026-11-09T16:00:00Z', end: '2026-11-16T16:00:00Z', limit: 50, cursor: 'c1' })
    expect(http.get).toHaveBeenCalledWith('/hosted/owned-accounts/12/usage', {
      params: { start: '2026-11-09T16:00:00Z', end: '2026-11-16T16:00:00Z', limit: 50, cursor: 'c1' },
      signal: undefined
    })
    expect(page.next_cursor).toBe('c2')
  })

  it('leaves out an empty cursor and normalises the last page', async () => {
    http.get.mockResolvedValue({ data: { items: null, next_cursor: '' } })
    const page = await hostedApi.listOwnedAccountUsage(12, { start: 'a', end: 'b', cursor: null })
    expect(http.get.mock.calls[0][1].params).toEqual({ start: 'a', end: 'b' })
    expect(page).toEqual({ items: [], next_cursor: null })
  })

  it('self-onboarding config defaults to off', async () => {
    http.get.mockResolvedValue({ data: null })
    expect(await hostedApi.selfOnboardConfig()).toEqual({ enabled: false, exchange_proxy_configured: false, max_pending: 3, auto_approve_enabled: false, fee_rate: null })
    expect(http.get).toHaveBeenCalledWith('/hosted/self-onboard/config')
    http.get.mockResolvedValue({ data: { enabled: true, exchange_proxy_configured: true, max_pending: 2 } })
    expect(await hostedApi.selfOnboardConfig()).toEqual({ enabled: true, exchange_proxy_configured: true, max_pending: 2, auto_approve_enabled: false, fee_rate: null })
    // Only an explicit true turns the automatic approval on.
    http.get.mockResolvedValue({ data: { enabled: true, exchange_proxy_configured: true, max_pending: 2, auto_approve_enabled: 'true' } })
    expect((await hostedApi.selfOnboardConfig()).auto_approve_enabled).toBe(false)
    http.get.mockResolvedValue({ data: { enabled: true, exchange_proxy_configured: true, max_pending: 2, auto_approve_enabled: true } })
    expect((await hostedApi.selfOnboardConfig()).auto_approve_enabled).toBe(true)
    // The fee is a number ≥ 0 or unknown (null); zero is kept, junk is dropped.
    for (const [raw, want] of [[0.01, 0.01], [0, 0], ['0.01', null], [-1, null], [Number.NaN, null], [undefined, null]] as const) {
      http.get.mockResolvedValue({ data: { enabled: true, fee_rate: raw } })
      expect((await hostedApi.selfOnboardConfig()).fee_rate).toBe(want)
    }
  })

  it('posts to the application endpoints of the contract', async () => {
    http.post.mockResolvedValue({ data: { id: 1 } })
    await hostedApi.createAuthUrl()
    expect(http.post).toHaveBeenLastCalledWith('/hosted/applications/auth-url')
    const body = { session_id: 's', code: 'a#b', display_name: 'n', proxy: { protocol: 'socks5h' as const, host: 'h', port: 1 }, plan_kind: 'team_standard' as const }
    await hostedApi.submitApplication(body)
    // Longer than the default 30 s: the server may exchange the code and approve before answering.
    expect(http.post).toHaveBeenLastCalledWith('/hosted/applications', body, { timeout: 60_000 })
    await hostedApi.cancelApplication(7)
    expect(http.post).toHaveBeenLastCalledWith('/hosted/applications/7/cancel')
    for (const action of ['pause', 'resume', 'withdraw'] as const) {
      await hostedApi.setOwnerState(12, action)
      expect(http.post).toHaveBeenLastCalledWith(`/hosted/owned-accounts/12/${action}`)
    }
    http.get.mockResolvedValue({ data: { items: null } })
    expect(await hostedApi.listApplications()).toEqual([])
    expect(http.get).toHaveBeenLastCalledWith('/hosted/applications')
  })

  it('parses multi-platform config fields safely and posts platform/proxy to /hosted/self-onboard/auth-url', async () => {
    http.get.mockResolvedValue({
      data: {
        enabled: true,
        exchange_proxy_configured: false,
        max_pending: 3,
        auto_approve_enabled: true,
        fee_rate: 0.01,
        platforms: ['anthropic', 'openai', 'antigravity', 'grok', '', 42],
        fee_rates_by_platform: {
          anthropic: 0.01,
          openai: 0.02,
          grok: 0,
          bad_neg: -1,
          bad_str: '0.05',
          constructor: 0.99
        }
      }
    })
    const cfg = await hostedApi.selfOnboardConfig()
    expect(cfg).toEqual({
      enabled: true,
      exchange_proxy_configured: false,
      max_pending: 3,
      auto_approve_enabled: true,
      fee_rate: 0.01,
      platforms: ['anthropic', 'openai', 'antigravity', 'grok'],
      fee_rates_by_platform: { anthropic: 0.01, openai: 0.02, grok: 0 }
    })

    http.post.mockResolvedValue({ data: { session_id: 'g-1', platform: 'grok', auth_flow: 'device_code', user_code: 'ABCD-1234', expires_at: '2026-11-18T02:00:00Z' } })
    const proxy = { protocol: 'socks5h' as const, host: 'proxy.example.com', port: 1080 }
    await hostedApi.createAuthUrl({ platform: 'grok', proxy })
    expect(http.post).toHaveBeenLastCalledWith('/hosted/self-onboard/auth-url', { platform: 'grok', proxy })

    const grokSubmit = { platform: 'grok', session_id: 'g-1', display_name: 'My Grok', proxy, plan_kind: 'grok_pro' as const }
    await hostedApi.submitApplication(grokSubmit)
    expect(http.post).toHaveBeenLastCalledWith('/hosted/applications', grokSubmit, { timeout: 60_000 })
  })
})
