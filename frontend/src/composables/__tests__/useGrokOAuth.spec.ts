import { beforeEach, describe, expect, it, vi } from 'vitest'
import { grokPlatformEnabled } from '@/utils/platforms'

const mocks = vi.hoisted(() => ({
  post: vi.fn()
}))

vi.mock('@/api/client', () => ({ apiClient: { post: mocks.post } }))
vi.mock('@/i18n', () => ({
  i18n: {
    global: {
      t: (key: string) => key
    }
  }
}))

import { useGrokOAuth } from '../useGrokOAuth'

describe('useGrokOAuth', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    grokPlatformEnabled.value = true
  })

  it('starts device code and preserves session on authorization_pending without clearing code', async () => {
    const flow = useGrokOAuth()
    mocks.post.mockResolvedValueOnce({
      data: {
        session_id: 'sess-1',
        user_code: 'ABCD-1234',
        verification_uri: 'https://accounts.x.ai/oauth2/device',
        verification_uri_complete: 'https://accounts.x.ai/oauth2/device?user_code=ABCD-1234',
        expires_in: 1800,
        interval: 5,
        expires_at: '2026-12-30T17:00:00Z'
      }
    })

    const started = await flow.startDeviceCode(3)
    expect(started).toBe(true)
    expect(mocks.post).toHaveBeenCalledWith('/admin/grok/device-code', { proxy_id: 3 })
    expect(flow.sessionId.value).toBe('sess-1')
    expect(flow.userCode.value).toBe('ABCD-1234')

    // Pending approval: keeps sessionId & userCode intact, sets pendingHint.
    mocks.post.mockRejectedValueOnce({
      reason: 'GROK_AUTHORIZATION_PENDING',
      response: { status: 409, data: { reason: 'GROK_AUTHORIZATION_PENDING' } }
    })

    const pendingRes = await flow.createAccount({ session_id: 'sess-1', name: 'SuperGrok' })
    expect(pendingRes?.status).toBe('pending')
    expect(flow.sessionId.value).toBe('sess-1')
    expect(flow.userCode.value).toBe('ABCD-1234')
    expect(flow.pendingHint.value).toBe('admin.accounts.grok.errors.GROK_AUTHORIZATION_PENDING')
    expect(flow.error.value).toBe('')

    // Subsequent attempt succeeds.
    mocks.post.mockResolvedValueOnce({
      data: {
        account: { id: 9, name: 'SuperGrok', platform: 'grok', type: 'oauth' },
        subscription_tier: 'GrokPro'
      }
    })
    const okRes = await flow.createAccount({
      session_id: 'sess-1',
      name: 'SuperGrok',
      carpool_users_only: true,
      carpool_user_ids: [1, 2],
      carpool_api_key_ids: [10]
    })
    expect(okRes?.status).toBe('ok')
    expect(mocks.post).toHaveBeenLastCalledWith('/admin/grok/create-from-device', {
      session_id: 'sess-1',
      name: 'SuperGrok',
      carpool_users_only: true,
      carpool_user_ids: [1, 2],
      carpool_api_key_ids: [10]
    })
  })

  it('clears device session when expired_token is returned', async () => {
    const flow = useGrokOAuth()
    mocks.post.mockResolvedValueOnce({
      data: {
        session_id: 'sess-2',
        user_code: 'WXYZ-9999',
        verification_uri: 'https://accounts.x.ai/oauth2/device',
        verification_uri_complete: 'https://accounts.x.ai/oauth2/device?user_code=WXYZ-9999',
        expires_in: 1800,
        interval: 5
      }
    })
    await flow.startDeviceCode()

    mocks.post.mockRejectedValueOnce({
      reason: 'GROK_DEVICE_CODE_EXPIRED',
      response: { status: 400, data: { reason: 'GROK_DEVICE_CODE_EXPIRED' } }
    })
    const res = await flow.createAccount({ session_id: 'sess-2' })
    expect(res?.status).toBe('error')
    expect(flow.sessionId.value).toBe('')
    expect(flow.userCode.value).toBe('')
    expect(flow.error.value).toBe('admin.accounts.grok.errors.GROK_DEVICE_CODE_EXPIRED')
  })
})
