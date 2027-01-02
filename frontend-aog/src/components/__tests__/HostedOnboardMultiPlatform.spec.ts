import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { i18n } from '@/i18n'
import type { HostedApplication, SelfOnboardAuthUrl, SelfOnboardConfig } from '@/api'

const hosted = vi.hoisted(() => ({
  createAuthUrl: vi.fn(),
  submitApplication: vi.fn(),
  listApplications: vi.fn(),
  listOwnedAccounts: vi.fn()
}))
vi.mock('@/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api')>()
  return { ...actual, hostedApi: hosted }
})

import HostedOnboard from '../HostedOnboard.vue'

const ALL_PLATFORMS = ['anthropic', 'openai', 'antigravity', 'grok']

function makeConfig(over: Partial<SelfOnboardConfig> = {}): SelfOnboardConfig {
  return {
    enabled: true,
    exchange_proxy_configured: true,
    max_pending: 3,
    auto_approve_enabled: false,
    fee_rate: 0.01,
    platforms: ALL_PLATFORMS,
    fee_rates_by_platform: { anthropic: 0.01, openai: 0.02, antigravity: 0, grok: 0.05 },
    ...over
  }
}

function makeApp(over: Partial<HostedApplication> = {}): HostedApplication {
  return {
    id: 41,
    status: 'pending',
    display_name: 'My Account',
    platform: 'openai',
    upstream_email: 'owner@example.com',
    proxy_display: 'socks5h://proxy.example.com:1080',
    reject_reason: '',
    account_id: null,
    created_at: '2026-11-18T01:00:00Z',
    reviewed_at: null,
    plan_kind: 'codex_pro',
    ...over
  }
}

async function mountMulti(cfg = makeConfig(), acknowledge = true, locale: 'zh' | 'en' = 'zh') {
  setActivePinia(createPinia())
  i18n.global.locale.value = locale
  const w = mount(HostedOnboard, { props: { config: cfg, pendingCount: 0 }, global: { plugins: [i18n] } })
  await flushPromises()
  if (acknowledge) {
    await w.get('[data-testid=onboard-risk-accept]').setValue(true)
    await w.get('[data-testid=onboard-risk-continue]').trigger('click')
    await flushPromises()
  }
  return w
}

enableAutoUnmount(afterEach)

describe('HostedOnboard multi-platform', () => {
  beforeEach(() => {
    hosted.createAuthUrl.mockReset()
    hosted.submitApplication.mockReset()
    hosted.listApplications.mockReset().mockResolvedValue([])
    hosted.listOwnedAccounts.mockReset().mockResolvedValue([])
  })

  it('gates platform picker by config.platforms and falls back to anthropic when absent', async () => {
    const legacy = await mountMulti(makeConfig({ platforms: undefined, fee_rates_by_platform: undefined }))
    expect(legacy.find('[data-testid=onboard-platform-picker]').exists()).toBe(false)
    legacy.unmount()

    const two = await mountMulti(makeConfig({ platforms: ['openai', 'anthropic', 'retired_unknown'] }))
    const buttons = two.findAll('[data-testid^=onboard-platform-]').filter((b) => b.attributes('data-testid') !== 'onboard-platform-picker')
    // Canonical order: anthropic first, then openai; unknown platforms filtered out.
    expect(buttons.map((b) => b.attributes('data-testid'))).toEqual(['onboard-platform-anthropic', 'onboard-platform-openai'])
    expect(two.get('[data-testid=onboard-platform-anthropic]').attributes('aria-checked')).toBe('true')
  })

  it('switches platforms cleanly: updates fee rate & plan kinds, resets code/link, and discards stale async responses', async () => {
    const w = await mountMulti()
    expect(w.get('[data-testid=onboard-fee]').text()).toContain('标准价 × 0.01')

    // Start an in-flight createAuthUrl on anthropic, then switch to openai before it resolves.
    let resolveStale!: (v: SelfOnboardAuthUrl) => void
    hosted.createAuthUrl.mockReturnValueOnce(new Promise<SelfOnboardAuthUrl>((r) => (resolveStale = r)))
    await w.get('[data-testid=onboard-generate]').trigger('click')
    await flushPromises()

    await w.get('[data-testid=onboard-platform-openai]').trigger('click')
    await flushPromises()
    expect(w.get('[data-testid=onboard-fee]').text()).toContain('标准价 × 0.02')
    expect(w.find('[data-testid=onboard-kind-codex_plus]').exists()).toBe(true)
    expect(w.find('[data-testid=onboard-kind-codex_pro]').exists()).toBe(true)
    expect(w.find('[data-testid=onboard-kind-codex_team]').exists()).toBe(true)
    expect(w.find('[data-testid=onboard-kind-max]').exists()).toBe(false)

    // Stale anthropic auth-url resolves late: must be ignored!
    resolveStale({ session_id: 'stale-1', auth_url: 'https://claude.ai/stale', expires_at: new Date(Date.now() + 600_000).toISOString() })
    await flushPromises()
    expect(w.find('[data-testid=onboard-link]').exists()).toBe(false)

    // Switch to antigravity (fee 0 -> free), then grok (fee 0.05 -> 5%).
    await w.get('[data-testid=onboard-platform-antigravity]').trigger('click')
    expect(w.get('[data-testid=onboard-fee]').text()).toBe('自己用时不收托管服务费。')
    expect(w.find('[data-testid=onboard-kind-agy_standard]').exists()).toBe(true)

    await w.get('[data-testid=onboard-platform-grok]').trigger('click')
    expect(w.get('[data-testid=onboard-fee]').text()).toContain('标准价 × 0.05')
    expect(w.find('[data-testid=onboard-kind-grok_pro]').exists()).toBe(true)
    expect(w.find('[data-testid=onboard-kind-grok_heavy]').exists()).toBe(true)
  })

  it('does not leak anthropic fee_rate onto another platform when fee_rates_by_platform omits that platform', async () => {
    const w = await mountMulti(makeConfig({ fee_rate: 0.01, fee_rates_by_platform: { anthropic: 0.01 } }))
    expect(w.get('[data-testid=onboard-fee]').text()).toContain('标准价 × 0.01')
    await w.get('[data-testid=onboard-platform-openai]').trigger('click')
    expect(w.get('[data-testid=onboard-fee]').text()).toContain('倍率由本站设定')
  })

  it('completes OpenAI (Codex) PKCE flow with pasted localhost callback URL and Antigravity PKCE flow', async () => {
    const w = await mountMulti()
    await w.get('[data-testid=onboard-platform-openai]').trigger('click')
    hosted.createAuthUrl.mockResolvedValueOnce({
      session_id: 'oai-1',
      platform: 'openai',
      auth_flow: 'pkce',
      auth_url: 'https://auth.openai.com/oauth/authorize?state=st1',
      expires_at: new Date(Date.now() + 600_000).toISOString()
    })
    await w.get('[data-testid=onboard-generate]').trigger('click')
    await flushPromises()
    expect(hosted.createAuthUrl).toHaveBeenCalledWith({ platform: 'openai' })
    expect(w.find('[data-testid=onboard-link]').exists()).toBe(true)

    const cbUrl = 'http://localhost:1455/auth/callback?code=ac_codex_123&state=st1'
    await w.get('[data-testid=onboard-name]').setValue('My Codex Pro')
    await w.get('[data-testid=onboard-kind-codex_pro]').setValue(true)
    await w.get('[data-testid=onboard-code]').setValue(cbUrl)

    const app = makeApp({ id: 50, platform: 'openai', plan_kind: 'codex_pro', display_name: 'My Codex Pro', status: 'pending' })
    hosted.submitApplication.mockResolvedValueOnce(app)
    await w.get('form').trigger('submit')
    await flushPromises()

    expect(hosted.submitApplication).toHaveBeenCalledWith({
      platform: 'openai',
      session_id: 'oai-1',
      code: cbUrl,
      display_name: 'My Codex Pro',
      proxy: undefined,
      plan_kind: 'codex_pro'
    })
    expect(w.emitted('submitted')?.[0]).toEqual([app])

    // Accept risk again and complete Antigravity PKCE with raw code.
    await w.get('[data-testid=onboard-risk-accept]').setValue(true)
    await w.get('[data-testid=onboard-risk-continue]').trigger('click')
    await flushPromises()
    await w.get('[data-testid=onboard-platform-antigravity]').trigger('click')

    hosted.createAuthUrl.mockResolvedValueOnce({
      session_id: 'agy-1',
      platform: 'antigravity',
      auth_flow: 'pkce',
      auth_url: 'https://accounts.google.com/o/oauth2/v2/auth?state=st2',
      expires_at: new Date(Date.now() + 600_000).toISOString()
    })
    await w.get('[data-testid=onboard-generate]').trigger('click')
    await flushPromises()
    expect(hosted.createAuthUrl).toHaveBeenLastCalledWith({ platform: 'antigravity' })

    await w.get('[data-testid=onboard-name]').setValue('My AGY Ultra')
    await w.get('[data-testid=onboard-kind-agy_ultra]').setValue(true)
    await w.get('[data-testid=onboard-code]').setValue('4/0A-raw-google-code')

    const agyApp = makeApp({ id: 51, platform: 'antigravity', plan_kind: 'agy_ultra', display_name: 'My AGY Ultra', status: 'approved', account_id: 88 })
    hosted.submitApplication.mockResolvedValueOnce(agyApp)
    await w.get('form').trigger('submit')
    await flushPromises()

    expect(hosted.submitApplication).toHaveBeenLastCalledWith({
      platform: 'antigravity',
      session_id: 'agy-1',
      code: '4/0A-raw-google-code',
      display_name: 'My AGY Ultra',
      proxy: undefined,
      plan_kind: 'agy_ultra'
    })
    expect(w.get('[data-testid=onboard-done]').text()).toContain('已开通')
  })

  it('validates proxy BEFORE starting Grok Device Code when site has no exchange proxy', async () => {
    const w = await mountMulti(makeConfig({ exchange_proxy_configured: false }))
    await w.get('[data-testid=onboard-platform-grok]').trigger('click')
    expect(w.find('[data-testid=onboard-code]').exists()).toBe(false)

    // Blank proxy -> blocked before calling createAuthUrl.
    await w.get('[data-testid=onboard-generate]').trigger('click')
    await flushPromises()
    expect(hosted.createAuthUrl).not.toHaveBeenCalled()
    expect(w.get('[data-testid=onboard-proxy-error]').text()).toContain('本站需要填写代理')

    // Valid proxy -> calls createAuthUrl with platform + proxy.
    await w.get('[data-testid=onboard-proxy-host]').setValue('proxy.example.com')
    await w.get('[data-testid=onboard-proxy-port]').setValue('1080')
    hosted.createAuthUrl.mockResolvedValueOnce({
      session_id: 'grok-1',
      platform: 'grok',
      auth_flow: 'device_code',
      verification_uri: 'https://accounts.x.ai/device',
      verification_uri_complete: 'https://accounts.x.ai/device?user_code=ABCD-1234',
      user_code: 'ABCD-1234',
      interval_seconds: 5,
      expires_at: new Date(Date.now() + 600_000).toISOString()
    })
    await w.get('[data-testid=onboard-generate]').trigger('click')
    await flushPromises()

    expect(hosted.createAuthUrl).toHaveBeenCalledWith({
      platform: 'grok',
      proxy: { protocol: 'socks5h', host: 'proxy.example.com', port: 1080 }
    })
    const openLink = w.get('[data-testid=onboard-device-open]')
    expect(openLink.attributes('href')).toBe('https://accounts.x.ai/device?user_code=ABCD-1234')
    expect(openLink.attributes('target')).toBe('_blank')
    expect(openLink.attributes('rel')).toContain('noopener')
    expect(w.get('[data-testid=onboard-device-code]').text()).toBe('ABCD-1234')
  })

  it('handles Grok SELF_ONBOARD_AUTH_PENDING auto-retry respecting retry_after_seconds, then emits receipt on approval', async () => {
    vi.useFakeTimers()
    try {
      const w = await mountMulti(makeConfig({ auto_approve_enabled: true }))
      await w.get('[data-testid=onboard-platform-grok]').trigger('click')
      await w.get('[data-testid=onboard-proxy-host]').setValue('proxy.example.com')
      await w.get('[data-testid=onboard-proxy-port]').setValue('1080')

      hosted.createAuthUrl.mockResolvedValueOnce({
        session_id: 'grok-poll-1',
        platform: 'grok',
        auth_flow: 'device_code',
        verification_uri: 'https://accounts.x.ai/device',
        verification_uri_complete: 'https://accounts.x.ai/device?user_code=WXYZ-5678',
        user_code: 'WXYZ-5678',
        interval_seconds: 5,
        expires_at: new Date(Date.now() + 600_000).toISOString()
      })
      await w.get('[data-testid=onboard-generate]').trigger('click')
      await flushPromises()

      await w.get('[data-testid=onboard-name]').setValue('My Grok Heavy')
      await w.get('[data-testid=onboard-kind-grok_heavy]').setValue(true)

      // 1st submit: SELF_ONBOARD_AUTH_PENDING with slow_down retry_after_seconds=10.
      hosted.submitApplication.mockRejectedValueOnce({
        status: 409,
        reason: 'SELF_ONBOARD_AUTH_PENDING',
        metadata: { retry_after_seconds: '10' }
      })
      await w.get('form').trigger('submit')
      await flushPromises()

      // Session is NOT discarded; calm pending status shows 10s wait.
      expect(w.find('[data-testid=onboard-device-panel]').exists()).toBe(true)
      expect(w.find('[data-testid=onboard-error]').exists()).toBe(false)
      expect(w.get('[data-testid=onboard-grok-pending]').text()).toContain('还没检测到授权，10 秒后再查…')
      expect(hosted.submitApplication).toHaveBeenCalledTimes(1)
      expect(hosted.submitApplication).toHaveBeenCalledWith({
        platform: 'grok',
        session_id: 'grok-poll-1',
        display_name: 'My Grok Heavy',
        proxy: { protocol: 'socks5h', host: 'proxy.example.com', port: 1080 },
        plan_kind: 'grok_heavy'
      })

      // Before 10s elapses, no second poll yet.
      await vi.advanceTimersByTimeAsync(9000)
      expect(hosted.submitApplication).toHaveBeenCalledTimes(1)

      // At 10s, automatic retry fires and succeeds!
      const approved = makeApp({ id: 70, platform: 'grok', plan_kind: 'grok_heavy', display_name: 'My Grok Heavy', status: 'approved', account_id: 99 })
      hosted.submitApplication.mockResolvedValueOnce(approved)
      await vi.advanceTimersByTimeAsync(1100)
      await flushPromises()

      expect(hosted.submitApplication).toHaveBeenCalledTimes(2)
      expect(w.emitted('submitted')?.[0]).toEqual([approved])
      expect(w.get('[data-testid=onboard-done]').text()).toContain('已开通')
    } finally {
      vi.useRealTimers()
    }
  })

  it('invalidates active Grok device-code session and cancels polling when proxy is edited', async () => {
    vi.useFakeTimers()
    try {
      const w = await mountMulti()
      await w.get('[data-testid=onboard-platform-grok]').trigger('click')
      await w.get('[data-testid=onboard-proxy-host]').setValue('proxy1.example.com')
      await w.get('[data-testid=onboard-proxy-port]').setValue('1080')

      hosted.createAuthUrl.mockResolvedValueOnce({
        session_id: 'grok-edit-1',
        platform: 'grok',
        auth_flow: 'device_code',
        verification_uri: 'https://accounts.x.ai/device',
        user_code: 'EDIT-1111',
        interval_seconds: 5,
        expires_at: new Date(Date.now() + 600_000).toISOString()
      })
      await w.get('[data-testid=onboard-generate]').trigger('click')
      await flushPromises()
      expect(w.find('[data-testid=onboard-device-panel]').exists()).toBe(true)

      await w.get('[data-testid=onboard-name]').setValue('My Grok')
      await w.get('[data-testid=onboard-kind-grok_pro]').setValue(true)
      hosted.submitApplication.mockRejectedValueOnce({ status: 409, reason: 'SELF_ONBOARD_AUTH_PENDING', metadata: { retry_after_seconds: '5' } })
      await w.get('form').trigger('submit')
      await flushPromises()
      expect(w.find('[data-testid=onboard-grok-pending]').exists()).toBe(true)

      // Editing proxy host immediately invalidates session and cancels polling!
      await w.get('[data-testid=onboard-proxy-host]').setValue('proxy2.example.com')
      await flushPromises()
      expect(w.find('[data-testid=onboard-device-panel]').exists()).toBe(false)
      expect(w.find('[data-testid=onboard-grok-pending]').exists()).toBe(false)
      expect(w.get('[data-testid=onboard-grok-proxy-changed]').text()).toContain('代理设置已修改')

      // Advancing past 5s must NOT fire a stale poll.
      await vi.advanceTimersByTimeAsync(10_000)
      await flushPromises()
      expect(hosted.submitApplication).toHaveBeenCalledTimes(1)
    } finally {
      vi.useRealTimers()
    }
  })

  it('stops polling cleanly on GROK_SUBSCRIPTION_REQUIRED, GROK_ACCOUNT_BLOCKED, manual stop, or unmount', async () => {
    vi.useFakeTimers()
    try {
      const w = await mountMulti()
      await w.get('[data-testid=onboard-platform-grok]').trigger('click')
      hosted.createAuthUrl.mockResolvedValue({
        session_id: 'grok-err-1',
        platform: 'grok',
        auth_flow: 'device_code',
        verification_uri: 'https://accounts.x.ai/device',
        user_code: 'ERRR-2222',
        interval_seconds: 5,
        expires_at: new Date(Date.now() + 600_000).toISOString()
      })
      await w.get('[data-testid=onboard-generate]').trigger('click')
      await flushPromises()
      await w.get('[data-testid=onboard-name]').setValue('Grok No Sub')
      await w.get('[data-testid=onboard-kind-grok_pro]').setValue(true)

      // Terminal GROK_SUBSCRIPTION_REQUIRED clears session and shows localized error.
      hosted.submitApplication.mockRejectedValueOnce({ status: 400, reason: 'GROK_SUBSCRIPTION_REQUIRED' })
      await w.get('form').trigger('submit')
      await flushPromises()
      expect(w.find('[data-testid=onboard-device-panel]').exists()).toBe(false)
      expect(w.find('[data-testid=onboard-grok-pending]').exists()).toBe(false)
      expect(w.get('[data-testid=onboard-error]').text()).toContain('没有可用的 Grok Code 订阅权限')

      // Manual "停止等待" cancels scheduled timer while keeping the device session alive.
      await w.get('[data-testid=onboard-generate]').trigger('click')
      await flushPromises()
      hosted.submitApplication.mockRejectedValueOnce({ status: 409, reason: 'SELF_ONBOARD_AUTH_PENDING', metadata: { retry_after_seconds: '5' } })
      await w.get('form').trigger('submit')
      await flushPromises()
      await w.get('[data-testid=onboard-grok-stop]').trigger('click')
      await flushPromises()
      expect(w.find('[data-testid=onboard-grok-pending]').exists()).toBe(false)
      expect(w.find('[data-testid=onboard-device-panel]').exists()).toBe(true)
      await vi.advanceTimersByTimeAsync(10_000)
      expect(hosted.submitApplication).toHaveBeenCalledTimes(2)

      // Unmounting during pending wait also cancels scheduled timer.
      hosted.submitApplication.mockRejectedValueOnce({ status: 409, reason: 'SELF_ONBOARD_AUTH_PENDING', metadata: { retry_after_seconds: '5' } })
      await w.get('form').trigger('submit')
      await flushPromises()
      w.unmount()
      await vi.advanceTimersByTimeAsync(10_000)
      expect(hosted.submitApplication).toHaveBeenCalledTimes(3)
    } finally {
      vi.useRealTimers()
    }
  })

  it('restricts legacy scalar fee_rate fallback to anthropic only when fee_rates_by_platform is absent', async () => {
    const w = await mountMulti(makeConfig({ fee_rate: 0, fee_rates_by_platform: undefined }))
    expect(w.get('[data-testid=onboard-fee]').text()).toBe('自己用时不收托管服务费。')

    await w.get('[data-testid=onboard-platform-openai]').trigger('click')
    expect(w.get('[data-testid=onboard-fee]').text()).toContain('倍率由本站设定')
    expect(w.get('[data-testid=onboard-fee]').text()).not.toContain('不收托管服务费')

    await w.get('[data-testid=onboard-platform-grok]').trigger('click')
    expect(w.get('[data-testid=onboard-fee]').text()).toContain('倍率由本站设定')
    expect(w.get('[data-testid=onboard-fee]').text()).not.toContain('不收托管服务费')
  })

  it('does not schedule Grok auto-retry with stale name or plan edited while submit is in flight', async () => {
    vi.useFakeTimers()
    try {
      const w = await mountMulti()
      await w.get('[data-testid=onboard-platform-grok]').trigger('click')
      hosted.createAuthUrl.mockResolvedValueOnce({
        session_id: 'grok-edit-inflight',
        platform: 'grok',
        auth_flow: 'device_code',
        verification_uri: 'https://accounts.x.ai/device',
        user_code: 'INFL-1111',
        interval_seconds: 5,
        expires_at: new Date(Date.now() + 600_000).toISOString()
      })
      await w.get('[data-testid=onboard-generate]').trigger('click')
      await flushPromises()

      await w.get('[data-testid=onboard-name]').setValue('Old Name')
      await w.get('[data-testid=onboard-kind-grok_pro]').setValue(true)

      let rejectFirst!: (err: unknown) => void
      hosted.submitApplication.mockReturnValueOnce(new Promise((_, rej) => (rejectFirst = rej)))
      await w.get('form').trigger('submit')
      await flushPromises()

      // User edits display name and plan while the first Grok poll is still in flight.
      await w.get('[data-testid=onboard-name]').setValue('New Name')
      await w.get('[data-testid=onboard-kind-grok_heavy]').setValue(true)

      rejectFirst({ status: 409, reason: 'SELF_ONBOARD_AUTH_PENDING', metadata: { retry_after_seconds: '5' } })
      await flushPromises()

      // Must NOT schedule an auto-retry with the stale snapshot!
      expect(w.find('[data-testid=onboard-grok-pending]').exists()).toBe(false)
      await vi.advanceTimersByTimeAsync(10_000)
      await flushPromises()
      expect(hosted.submitApplication).toHaveBeenCalledTimes(1)

      // User manually submits again: now sends the updated name and plan.
      hosted.submitApplication.mockResolvedValueOnce(makeApp({ id: 77, platform: 'grok', display_name: 'New Name', plan_kind: 'grok_heavy' }))
      await w.get('form').trigger('submit')
      await flushPromises()
      expect(hosted.submitApplication).toHaveBeenCalledTimes(2)
      expect(hosted.submitApplication).toHaveBeenLastCalledWith(
        expect.objectContaining({ platform: 'grok', session_id: 'grok-edit-inflight', display_name: 'New Name', plan_kind: 'grok_heavy' })
      )
    } finally {
      vi.useRealTimers()
    }
  })

  it('does not let a late error from a superseded Grok request cancel a newly active Grok session poll', async () => {
    vi.useFakeTimers()
    try {
      const w = await mountMulti()
      await w.get('[data-testid=onboard-platform-grok]').trigger('click')
      await w.get('[data-testid=onboard-proxy-host]').setValue('proxy1.example.com')
      await w.get('[data-testid=onboard-proxy-port]').setValue('1080')

      hosted.createAuthUrl.mockResolvedValueOnce({
        session_id: 'grok-old',
        platform: 'grok',
        auth_flow: 'device_code',
        verification_uri: 'https://accounts.x.ai/device',
        user_code: 'OLD1-1111',
        interval_seconds: 5,
        expires_at: new Date(Date.now() + 600_000).toISOString()
      })
      await w.get('[data-testid=onboard-generate]').trigger('click')
      await flushPromises()
      await w.get('[data-testid=onboard-name]').setValue('Grok Account')
      await w.get('[data-testid=onboard-kind-grok_pro]').setValue(true)

      // Start first Grok submit (stays in flight).
      let rejectOld!: (err: unknown) => void
      hosted.submitApplication.mockReturnValueOnce(new Promise((_, rej) => (rejectOld = rej)))
      await w.get('form').trigger('submit')
      await flushPromises()

      // User edits proxy -> supersedes old session, then generates a brand-new Grok device code session.
      await w.get('[data-testid=onboard-proxy-host]').setValue('proxy2.example.com')
      await flushPromises()

      hosted.createAuthUrl.mockResolvedValueOnce({
        session_id: 'grok-new',
        platform: 'grok',
        auth_flow: 'device_code',
        verification_uri: 'https://accounts.x.ai/device',
        user_code: 'NEW2-2222',
        interval_seconds: 5,
        expires_at: new Date(Date.now() + 600_000).toISOString()
      })
      await w.get('[data-testid=onboard-generate]').trigger('click')
      await flushPromises()

      // New session enters SELF_ONBOARD_AUTH_PENDING auto-poll wait (5s).
      hosted.submitApplication.mockRejectedValueOnce({ status: 409, reason: 'SELF_ONBOARD_AUTH_PENDING', metadata: { retry_after_seconds: '5' } })
      await w.get('form').trigger('submit')
      await flushPromises()
      expect(w.find('[data-testid=onboard-grok-pending]').exists()).toBe(true)

      // Now the superseded old request finally rejects with an error: must NOT cancel the new session's poll!
      rejectOld({ status: 400, reason: 'SELF_ONBOARD_EXCHANGE_FAILED' })
      await flushPromises()
      expect(w.find('[data-testid=onboard-grok-pending]').exists()).toBe(true)
      expect(w.find('[data-testid=onboard-error]').exists()).toBe(false)

      // Advancing 5s fires the new session's scheduled auto-poll and succeeds.
      const approved = makeApp({ id: 88, platform: 'grok', display_name: 'Grok Account', plan_kind: 'grok_pro', status: 'approved', account_id: 109 })
      hosted.submitApplication.mockResolvedValueOnce(approved)
      await vi.advanceTimersByTimeAsync(5100)
      await flushPromises()
      expect(hosted.submitApplication).toHaveBeenCalledTimes(3)
      expect(hosted.submitApplication).toHaveBeenLastCalledWith(expect.objectContaining({ session_id: 'grok-new' }))
      expect(w.emitted('submitted')?.[0]).toEqual([approved])
    } finally {
      vi.useRealTimers()
    }
  })

  it('uses provider-neutral wording for ALREADY_HOSTED and IDENTITY_MISSING in zh and en', async () => {
    const w = await mountMulti()
    await w.get('[data-testid=onboard-platform-openai]').trigger('click')
    hosted.createAuthUrl.mockResolvedValue({
      session_id: 'oai-dup',
      platform: 'openai',
      auth_flow: 'pkce',
      auth_url: 'https://auth.openai.com/oauth',
      expires_at: new Date(Date.now() + 600_000).toISOString()
    })
    await w.get('[data-testid=onboard-generate]').trigger('click')
    await flushPromises()
    await w.get('[data-testid=onboard-name]').setValue('Codex')
    await w.get('[data-testid=onboard-kind-codex_pro]').setValue(true)
    await w.get('[data-testid=onboard-code]').setValue('raw_code_1')
    hosted.submitApplication.mockRejectedValueOnce({ status: 409, reason: 'SELF_ONBOARD_ALREADY_HOSTED' })
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(w.get('[data-testid=onboard-error]').text()).toContain('这个账号已在托管中或审核中。')
    expect(w.get('[data-testid=onboard-error]').text()).not.toContain('Claude')

    i18n.global.locale.value = 'en'
    await w.get('[data-testid=onboard-generate]').trigger('click')
    await flushPromises()
    await w.get('[data-testid=onboard-code]').setValue('raw_code_2')
    hosted.submitApplication.mockRejectedValueOnce({ status: 400, reason: 'SELF_ONBOARD_IDENTITY_MISSING' })
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(w.get('[data-testid=onboard-error]').text()).toContain('The identity of this account could not be confirmed.')
    expect(w.get('[data-testid=onboard-error]').text()).not.toContain('Claude')
    i18n.global.locale.value = 'zh'
  })

  it('uses device-code wording on Grok expiry/failure and flat-paper bg-shell styling on the device panel', async () => {
    vi.useFakeTimers()
    try {
      const now = new Date('2027-01-02T03:00:00Z')
      vi.setSystemTime(now)
      const w = await mountMulti()
      await w.get('[data-testid=onboard-platform-grok]').trigger('click')
      expect(w.get('[data-testid=onboard-submit]').text()).toBe('已授权，提交')

      hosted.createAuthUrl.mockResolvedValueOnce({
        session_id: 'grok-exp-1',
        platform: 'grok',
        auth_flow: 'device_code',
        verification_uri: 'https://accounts.x.ai/device',
        user_code: 'EXPI-1234',
        interval_seconds: 5,
        expires_at: new Date(now.getTime() + 5000).toISOString()
      })
      await w.get('[data-testid=onboard-generate]').trigger('click')
      await flushPromises()

      const panel = w.get('[data-testid=onboard-device-panel]')
      expect(panel.classes()).toContain('bg-shell')
      expect(panel.classes()).toContain('border-y')
      expect(panel.classes()).not.toContain('bg-paper-2')
      expect(panel.classes()).not.toContain('border-l-2')

      // Expire the device code via timer: expired badge uses device-code copy, not auth link copy.
      await vi.advanceTimersByTimeAsync(6000)
      await flushPromises()
      expect(w.get('[data-testid=onboard-expired]').text()).toBe('设备码已过期，请重新获取。')
      expect(w.get('[data-testid=onboard-expired]').text()).not.toContain('授权链接')

      // Generate a fresh code and fail with SELF_ONBOARD_SESSION_INVALID: error + retry hint both use device-code wording.
      hosted.createAuthUrl.mockResolvedValueOnce({
        session_id: 'grok-exp-2',
        platform: 'grok',
        auth_flow: 'device_code',
        verification_uri: 'https://accounts.x.ai/device',
        user_code: 'FAIL-5678',
        interval_seconds: 5,
        expires_at: new Date(Date.now() + 600_000).toISOString()
      })
      await w.get('[data-testid=onboard-generate]').trigger('click')
      await flushPromises()
      await w.get('[data-testid=onboard-name]').setValue('Grok Test')
      await w.get('[data-testid=onboard-kind-grok_pro]').setValue(true)
      hosted.submitApplication.mockRejectedValueOnce({ status: 400, reason: 'SELF_ONBOARD_SESSION_INVALID' })
      await w.get('form').trigger('submit')
      await flushPromises()
      const errText = w.get('[data-testid=onboard-error]').text()
      expect(errText).toContain('设备码已失效或已用过。')
      expect(errText).toContain('请重新获取设备码并在浏览器确认后再提交')
      expect(errText).not.toContain('授权链接')

      // English Grok submit button uses American English without "review".
      i18n.global.locale.value = 'en'
      await flushPromises()
      expect(w.get('[data-testid=onboard-submit]').text()).toBe("I've authorized, submit")
      i18n.global.locale.value = 'zh'
    } finally {
      vi.useRealTimers()
    }
  })

  it('focuses the first invalid proxy input when Grok device code generation fails proxy validation', async () => {
    setActivePinia(createPinia())
    i18n.global.locale.value = 'zh'
    const w = mount(HostedOnboard, {
      props: { config: makeConfig({ exchange_proxy_configured: false }), pendingCount: 0 },
      global: { plugins: [i18n] },
      attachTo: document.body
    })
    await flushPromises()
    await w.get('[data-testid=onboard-risk-accept]').setValue(true)
    await w.get('[data-testid=onboard-risk-continue]').trigger('click')
    await flushPromises()
    await w.get('[data-testid=onboard-platform-grok]').trigger('click')

    // Missing host+port -> focuses host input.
    await w.get('[data-testid=onboard-generate]').trigger('click')
    await flushPromises()
    expect(document.activeElement).toBe(w.get('[data-testid=onboard-proxy-host]').element)

    // Host filled, port still empty -> focuses port input.
    await w.get('[data-testid=onboard-proxy-host]').setValue('proxy.example.com')
    await w.get('[data-testid=onboard-generate]').trigger('click')
    await flushPromises()
    expect(document.activeElement).toBe(w.get('[data-testid=onboard-proxy-port]').element)
  })

  it('does not fall back to Claude copy when only a single non-Claude platform is open', async () => {
    const w = await mountMulti(makeConfig({ platforms: ['openai'], fee_rates_by_platform: { openai: 0.02 } }), false, 'zh')
    expect(w.get('#onboard-title').text()).toBe('添加托管号')
    expect(w.text()).not.toContain('Claude')
    expect(w.text()).not.toContain('Anthropic')

    await w.get('[data-testid=onboard-risk-accept]').setValue(true)
    await w.get('[data-testid=onboard-risk-continue]').trigger('click')
    await flushPromises()
    expect(w.find('[data-testid=onboard-platform-picker]').exists()).toBe(false)
    expect(w.find('[data-testid=onboard-kind-codex_pro]').exists()).toBe(true)
    expect(w.get('[data-testid=onboard-proxy-why]').text()).not.toContain('Claude')

    i18n.global.locale.value = 'en'
    await flushPromises()
    expect(w.get('#onboard-title').text()).toBe('Add a hosted account')
    expect(w.get('[data-testid=onboard-proxy-why]').text()).not.toContain('Claude')
    i18n.global.locale.value = 'zh'
  })
})
