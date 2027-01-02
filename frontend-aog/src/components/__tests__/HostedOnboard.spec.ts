import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { i18n } from '@/i18n'
import type { HostedApplication, SelfOnboardConfig } from '@/api'

const hosted = vi.hoisted(() => ({ createAuthUrl: vi.fn(), submitApplication: vi.fn(), listApplications: vi.fn(), listOwnedAccounts: vi.fn() }))
vi.mock('@/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api')>()
  return { ...actual, hostedApi: hosted }
})

import HostedOnboard from '../HostedOnboard.vue'
import { useHostedStore } from '@/stores/hosted'

const LINK = { session_id: 's-1', auth_url: 'https://claude.ai/oauth/authorize?x=1', expires_at: '' }
const APP: HostedApplication = {
  id: 9,
  status: 'pending',
  display_name: '我的 Max 号',
  upstream_email: 'me@example.com',
  proxy_display: '',
  reject_reason: '',
  account_id: null,
  created_at: '2026-11-18T01:00:00Z',
  reviewed_at: null
}

function config(over: Partial<SelfOnboardConfig> = {}): SelfOnboardConfig {
  return { enabled: true, exchange_proxy_configured: true, max_pending: 3, auto_approve_enabled: false, fee_rate: null, ...over }
}

/** Mounted and (by default) past the risk screen, as an owner who accepted it. */
async function mountForm(cfg = config(), pendingCount: number | null = 0, acknowledge = true) {
  setActivePinia(createPinia())
  i18n.global.locale.value = 'zh'
  const w = mount(HostedOnboard, { props: { config: cfg, pendingCount }, global: { plugins: [i18n] } })
  await flushPromises()
  if (acknowledge) await acceptRisk(w)
  return w
}

async function acceptRisk(w: ReturnType<typeof mount>) {
  await w.get('[data-testid=onboard-risk-accept]').setValue(true)
  await w.get('[data-testid=onboard-risk-continue]').trigger('click')
  await flushPromises()
}

async function generate(w: Awaited<ReturnType<typeof mountForm>>) {
  hosted.createAuthUrl.mockResolvedValue({ ...LINK, expires_at: new Date(Date.now() + 10 * 60_000).toISOString() })
  await w.get('[data-testid=onboard-generate]').trigger('click')
  await flushPromises()
}

/** The real plan (required); Max unless told otherwise. */
async function pickKind(w: Awaited<ReturnType<typeof mountForm>>, kind = 'max') {
  await w.get(`[data-testid=onboard-kind-${kind}]`).setValue(true)
}

function code(w: Awaited<ReturnType<typeof mountForm>>): HTMLInputElement {
  return w.get('[data-testid=onboard-code]').element as HTMLInputElement
}

enableAutoUnmount(afterEach)

describe('HostedOnboard', () => {
  beforeEach(() => {
    hosted.createAuthUrl.mockReset()
    hosted.submitApplication.mockReset()
    hosted.listApplications.mockReset().mockResolvedValue([])
    hosted.listOwnedAccounts.mockReset().mockResolvedValue([])
  })

  it('asks to accept the sharing risk before anything can be created; the box must be ticked to continue', async () => {
    const w = await mountForm(config(), 0, false)
    const risk = w.get('[data-testid=onboard-risk]')
    expect(risk.get('[data-testid=onboard-risk-body]').text()).toContain('Anthropic 可能限制或封停共享的账号')
    expect(risk.get('[data-testid=onboard-terms-link]').attributes('href')).toBe('/terms')
    // No step is reachable yet: nothing can generate a link (the first thing that creates anything).
    expect(w.find('[data-testid=onboard-form]').exists()).toBe(false)
    expect(w.find('[data-testid=onboard-generate]').exists()).toBe(false)
    const cont = w.get('[data-testid=onboard-risk-continue]')
    expect((cont.element as HTMLButtonElement).disabled).toBe(true)
    await cont.trigger('click')
    await flushPromises()
    expect(w.find('[data-testid=onboard-form]').exists()).toBe(false)
    await w.get('[data-testid=onboard-risk-accept]').setValue(true)
    expect((cont.element as HTMLButtonElement).disabled).toBe(false)
    await w.get('[data-testid=onboard-risk-accept]').setValue(false)
    expect((cont.element as HTMLButtonElement).disabled).toBe(true)
    await acceptRisk(w)
    expect(w.find('[data-testid=onboard-risk]').exists()).toBe(false)
    expect(w.find('[data-testid=onboard-generate]').exists()).toBe(true)
    expect(hosted.createAuthUrl).not.toHaveBeenCalled()
  })

  it('asks again every time the form is opened (the acknowledgement is not kept)', async () => {
    const first = await mountForm()
    expect(first.find('[data-testid=onboard-form]').exists()).toBe(true)
    first.unmount()
    const again = await mountForm(config(), 0, false)
    expect(again.find('[data-testid=onboard-risk]').exists()).toBe(true)
    expect((again.get('[data-testid=onboard-risk-accept]').element as HTMLInputElement).checked).toBe(false)
    expect(again.find('[data-testid=onboard-form]').exists()).toBe(false)
  })

  it('states the risk in English too, with plain apostrophes', async () => {
    const w = await mountForm(config(), 0, false)
    i18n.global.locale.value = 'en'
    await flushPromises()
    try {
      const body = w.get('[data-testid=onboard-risk-body]').text()
      expect(body).toContain('Anthropic may limit or suspend any account that is shared.')
      expect(body).toContain("That risk is yours; we don't compensate for it.")
      expect(body).toContain('we never connect to your account directly from our servers')
      expect(body).toContain('requests can go through your own proxy')
      expect(body).toContain('each account serves a limited number of devices')
      // No promise to buyers here (it is in the terms and the FAQ).
      expect(body).not.toContain('buyers')
      expect(body).not.toContain("aren't affected")
      expect(w.get('[data-testid=onboard-risk]').text()).not.toMatch(/[\u2018\u2019\u201c\u201d\u3400-\u9fff]/)
      expect(w.get('[data-testid=onboard-risk]').text()).toContain('I understand and accept this risk')
    } finally {
      i18n.global.locale.value = 'zh'
    }
  })

  it('cannot submit before a link exists; the code field is disabled', async () => {
    const w = await mountForm()
    expect(code(w).disabled).toBe(true)
    expect((w.get('[data-testid=onboard-submit]').element as HTMLButtonElement).disabled).toBe(true)
  })

  it('offers only a copy button for the link (no link to open) and shows a countdown', async () => {
    const writeText = vi.fn().mockResolvedValue(undefined)
    Object.defineProperty(navigator, 'clipboard', { value: { writeText }, configurable: true })
    try {
      const w = await mountForm()
      await generate(w)
      const btn = w.get('[data-testid=onboard-link]')
      expect(btn.element.tagName).toBe('BUTTON')
      expect(btn.text()).toBe('复制授权链接')
      expect(w.find(`a[href="${LINK.auth_url}"]`).exists()).toBe(false)
      expect(w.html()).not.toContain(LINK.auth_url)
      await btn.trigger('click')
      await flushPromises()
      expect(writeText).toHaveBeenCalledWith(LINK.auth_url)
      expect(w.get('[data-testid=onboard-countdown]').text()).toMatch(/^(10:00|9:5\d) 后失效$/)
    } finally {
      Reflect.deleteProperty(navigator, 'clipboard')
    }
  })

  it('keeps showing the countdown after generating', async () => {
    const w = await mountForm()
    await generate(w)
    expect(w.get('[data-testid=onboard-countdown]').text()).toMatch(/^(10:00|9:5\d) 后失效$/)
  })

  it('shows that the link expired once the countdown ends', async () => {
    vi.useFakeTimers()
    try {
      const w = await mountForm()
      hosted.createAuthUrl.mockResolvedValue({ ...LINK, expires_at: new Date(Date.now() + 3000).toISOString() })
      await w.get('[data-testid=onboard-generate]').trigger('click')
      await flushPromises()
      expect(w.find('[data-testid=onboard-countdown]').exists()).toBe(true)
      await w.get('[data-testid=onboard-code]').setValue('abc#xyz')
      await vi.advanceTimersByTimeAsync(4000)
      expect(code(w).value).toBe('')
      expect(w.find('[data-testid=onboard-expired]').exists()).toBe(true)
      expect(code(w).disabled).toBe(true)
    } finally {
      vi.useRealTimers()
    }
  })

  it('does not copy a link that expired between countdown ticks', async () => {
    vi.useFakeTimers()
    const writeText = vi.fn().mockResolvedValue(undefined)
    Object.defineProperty(navigator, 'clipboard', { value: { writeText }, configurable: true })
    try {
      const w = await mountForm()
      hosted.createAuthUrl.mockResolvedValue({ ...LINK, expires_at: new Date(Date.now() + 3000).toISOString() })
      await w.get('[data-testid=onboard-generate]').trigger('click')
      await flushPromises()
      // Move only the system clock past the expiry: the countdown has not ticked yet.
      vi.setSystemTime(Date.now() + 3500)
      await w.get('[data-testid=onboard-link]').trigger('click')
      await flushPromises()
      expect(writeText).not.toHaveBeenCalled()
    } finally {
      Reflect.deleteProperty(navigator, 'clipboard')
      vi.useRealTimers()
    }
  })

  it('submits code, name and proxy, then clears the code and the form', async () => {
    const w = await mountForm()
    await generate(w)
    hosted.submitApplication.mockResolvedValue(APP)
    await w.get('[data-testid=onboard-code]').setValue(' abc#xyz ')
    await w.get('[data-testid=onboard-name]').setValue('我的 Max 号')
    await pickKind(w)
    await w.get('[data-testid=onboard-proxy-protocol]').setValue('http')
    await w.get('[data-testid=onboard-proxy-host]').setValue('proxy.example.com')
    await w.get('[data-testid=onboard-proxy-port]').setValue('8080')
    await w.get('[data-testid=onboard-proxy-username]').setValue('u')
    await w.get('[data-testid=onboard-proxy-password]').setValue('p')
    await w.get('form').trigger('submit')
    await flushPromises()

    expect(hosted.submitApplication).toHaveBeenCalledWith({
      session_id: 's-1',
      code: 'abc#xyz',
      display_name: '我的 Max 号',
      proxy: { protocol: 'http', host: 'proxy.example.com', port: 8080, username: 'u', password: 'p' },
      plan_kind: 'max'
    })
    expect(w.emitted('submitted')?.[0]).toEqual([APP])
    // Done is said on the risk screen, which comes back for the next account.
    expect(w.get('[data-testid=onboard-done]').text()).toContain('等待管理员审核')
    expect(w.find('[data-testid=onboard-risk]').exists()).toBe(true)
    await acceptRisk(w)
    expect(code(w).value).toBe('')
    expect((w.get('[data-testid=onboard-name]').element as HTMLInputElement).value).toBe('')
    expect((w.get('[data-testid=onboard-proxy-password]').element as HTMLInputElement).value).toBe('')
    expect(w.find('[data-testid=onboard-link]').exists()).toBe(false)
  })

  it('after a successful submission the risk must be accepted again before another link; a failed one keeps it', async () => {
    const w = await mountForm()
    await generate(w)
    // Failed: the acknowledgement stays, the owner can retry right away.
    hosted.submitApplication.mockRejectedValueOnce({ status: 400, reason: 'SELF_ONBOARD_EXCHANGE_FAILED', message: 'x' })
    await w.get('[data-testid=onboard-code]').setValue('abc#xyz')
    await w.get('[data-testid=onboard-name]').setValue('n')
    await pickKind(w)
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(w.find('[data-testid=onboard-risk]').exists()).toBe(false)
    expect(w.find('[data-testid=onboard-generate]').exists()).toBe(true)

    await generate(w)
    hosted.submitApplication.mockResolvedValueOnce(APP)
    await w.get('[data-testid=onboard-code]').setValue('abc#xyz')
    await w.get('[data-testid=onboard-name]').setValue('n')
    await pickKind(w)
    await w.get('form').trigger('submit')
    await flushPromises()
    const links = hosted.createAuthUrl.mock.calls.length
    // Succeeded: back to the risk screen, unticked; nothing can generate a link until it is accepted again.
    expect(w.find('[data-testid=onboard-generate]').exists()).toBe(false)
    expect((w.get('[data-testid=onboard-risk-accept]').element as HTMLInputElement).checked).toBe(false)
    expect((w.get('[data-testid=onboard-risk-continue]').element as HTMLButtonElement).disabled).toBe(true)
    await w.get('[data-testid=onboard-risk-continue]').trigger('click')
    await flushPromises()
    expect(w.find('[data-testid=onboard-generate]').exists()).toBe(false)
    expect(hosted.createAuthUrl.mock.calls.length).toBe(links)
    await acceptRisk(w)
    await generate(w)
    expect(hosted.createAuthUrl.mock.calls.length).toBe(links + 1)
  })

  it('leaves the proxy out when it is optional and blank', async () => {
    const w = await mountForm()
    await generate(w)
    hosted.submitApplication.mockResolvedValue(APP)
    await w.get('[data-testid=onboard-code]').setValue('abc#xyz')
    await w.get('[data-testid=onboard-name]').setValue('n')
    await pickKind(w)
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(hosted.submitApplication.mock.calls[0][0]).toEqual({ session_id: 's-1', code: 'abc#xyz', display_name: 'n', proxy: undefined, plan_kind: 'max' })
  })

  it('requires a proxy when the site has no exchange proxy', async () => {
    const w = await mountForm(config({ exchange_proxy_configured: false }))
    expect(w.get('[data-testid=onboard-step-proxy] h3').text()).toContain('代理（必填）')
    expect(w.get('[data-testid=onboard-proxy-why]').text()).toBe('本站没有公共代理，也从不用服务器直连你的账号。')
    await generate(w)
    await w.get('[data-testid=onboard-code]').setValue('abc#xyz')
    await w.get('[data-testid=onboard-name]').setValue('n')
    await pickKind(w)
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(hosted.submitApplication).not.toHaveBeenCalled()
    expect(w.get('[data-testid=onboard-proxy-error]').text()).toContain('本站需要填写代理')
    // A blocked submission sends nothing, so the code stays for the user to finish the form.
    expect(code(w).value).toBe('abc#xyz')
  })

  it('blocks a half-filled proxy and an invalid port before sending', async () => {
    const w = await mountForm()
    await generate(w)
    await w.get('[data-testid=onboard-code]').setValue('abc#xyz')
    await w.get('[data-testid=onboard-name]').setValue('n')
    await pickKind(w)
    await w.get('[data-testid=onboard-proxy-host]').setValue('proxy.example.com')
    await w.get('[data-testid=onboard-proxy-port]').setValue('70000')
    await w.get('[data-testid=onboard-proxy-username]').setValue('u')
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(hosted.submitApplication).not.toHaveBeenCalled()
    expect(w.get('[data-testid=onboard-proxy-error]').text()).toContain('1–65535')
    expect(w.get('[data-testid=onboard-auth-hint]').text()).toContain('要么都填，要么都不填')
  })

  it('on SESSION_INVALID asks for a new link, clears the code and keeps name and proxy', async () => {
    const w = await mountForm()
    await generate(w)
    hosted.submitApplication.mockRejectedValue({ status: 400, code: 400, reason: 'SELF_ONBOARD_SESSION_INVALID', message: 'x' })
    await w.get('[data-testid=onboard-code]').setValue('abc#xyz')
    await w.get('[data-testid=onboard-name]').setValue('我的号')
    await pickKind(w)
    await w.get('[data-testid=onboard-proxy-host]').setValue('proxy.example.com')
    await w.get('[data-testid=onboard-proxy-port]').setValue('1080')
    await w.get('[data-testid=onboard-proxy-username]').setValue('u')
    await w.get('[data-testid=onboard-proxy-password]').setValue('secret')
    await w.get('form').trigger('submit')
    await flushPromises()

    const err = w.get('[data-testid=onboard-error]').text()
    expect(err).toContain('授权链接已失效或已用过')
    expect(err).toContain('请重新生成授权链接')
    expect(code(w).value).toBe('')
    expect(code(w).disabled).toBe(true)
    expect(w.find('[data-testid=onboard-link]').exists()).toBe(false)
    expect((w.get('[data-testid=onboard-name]').element as HTMLInputElement).value).toBe('我的号')
    expect((w.get('[data-testid=onboard-proxy-host]').element as HTMLInputElement).value).toBe('proxy.example.com')
    // The proxy password is a secret too: it goes with the used link; the username stays.
    expect((w.get('[data-testid=onboard-proxy-username]').element as HTMLInputElement).value).toBe('u')
    expect((w.get('[data-testid=onboard-proxy-password]').element as HTMLInputElement).value).toBe('')
    expect(w.get('[data-testid=onboard-error]').text()).toContain('代理密码需要重新填写')
  })

  it('regenerating drops the old link and its code, and cannot run while a submission is out', async () => {
    const w = await mountForm()
    await generate(w)
    await w.get('[data-testid=onboard-code]').setValue('abc#xyz')
    hosted.createAuthUrl.mockReturnValue(new Promise(() => undefined))
    await w.get('[data-testid=onboard-generate]').trigger('click')
    await flushPromises()
    expect(code(w).value).toBe('')
    expect(w.find('[data-testid=onboard-link]').exists()).toBe(false)
  })

  it('locks the code field and the generate button while submitting', async () => {
    const w = await mountForm()
    await generate(w)
    let finish!: (v: unknown) => void
    hosted.submitApplication.mockReturnValue(new Promise((r) => { finish = r }))
    await w.get('[data-testid=onboard-code]').setValue('abc#xyz')
    await w.get('[data-testid=onboard-name]').setValue('n')
    await pickKind(w)
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(code(w).disabled).toBe(true)
    expect((w.get('[data-testid=onboard-generate]').element as HTMLButtonElement).disabled).toBe(true)
    finish(APP)
    await flushPromises()
    // Accepted: back to the risk screen; past it the code field is empty.
    await acceptRisk(w)
    expect(code(w).value).toBe('')
  })

  it('on EXCHANGE_FAILED also needs a new link', async () => {
    const w = await mountForm()
    await generate(w)
    hosted.submitApplication.mockRejectedValue({ status: 400, reason: 'SELF_ONBOARD_EXCHANGE_FAILED', metadata: { correlation_id: '9f2c4e1ab03d7781' } })
    await w.get('[data-testid=onboard-code]').setValue('abc#xyz')
    await w.get('[data-testid=onboard-name]').setValue('n')
    await pickKind(w)
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(w.get('[data-testid=onboard-error]').text()).toContain('授权失败，请重新生成链接')
    expect(w.get('[data-testid=onboard-correlation]').text()).toContain('9f2c4e1ab03d7781')
    expect(w.find('[data-testid=onboard-link]').exists()).toBe(false)
    expect(code(w).value).toBe('')
  })

  it('on PROXY_INVALID keeps the link but still clears the code', async () => {
    const w = await mountForm()
    await generate(w)
    hosted.submitApplication.mockRejectedValue({ status: 400, reason: 'SELF_ONBOARD_PROXY_INVALID' })
    await w.get('[data-testid=onboard-code]').setValue('abc#xyz')
    await w.get('[data-testid=onboard-name]').setValue('n')
    await pickKind(w)
    await w.get('[data-testid=onboard-proxy-host]').setValue('10.0.0.1')
    await w.get('[data-testid=onboard-proxy-port]').setValue('1080')
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(w.get('[data-testid=onboard-error]').text()).toContain('只接受公网地址')
    expect(w.get('[data-testid=onboard-error]').text()).not.toContain('请重新生成授权链接')
    expect(w.find('[data-testid=onboard-link]').exists()).toBe(true)
    expect(code(w).value).toBe('')
  })

  it('on PROXY_UNAVAILABLE keeps the link and the proxy password (raised before the link is used)', async () => {
    const w = await mountForm()
    await generate(w)
    hosted.submitApplication.mockRejectedValue({ status: 400, reason: 'SELF_ONBOARD_PROXY_UNAVAILABLE' })
    await w.get('[data-testid=onboard-code]').setValue('abc#xyz')
    await w.get('[data-testid=onboard-name]').setValue('n')
    await pickKind(w)
    await w.get('[data-testid=onboard-proxy-host]').setValue('proxy.example.com')
    await w.get('[data-testid=onboard-proxy-port]').setValue('1080')
    await w.get('[data-testid=onboard-proxy-username]').setValue('u')
    await w.get('[data-testid=onboard-proxy-password]').setValue('secret')
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(w.find('[data-testid=onboard-link]').exists()).toBe(true)
    expect((w.get('[data-testid=onboard-proxy-password]').element as HTMLInputElement).value).toBe('secret')
    expect(w.get('[data-testid=onboard-error]').text()).not.toContain('请重新生成授权链接')
    expect(code(w).value).toBe('')
  })

  it('on PENDING_LIMIT treats the link as used up', async () => {
    const w = await mountForm()
    await generate(w)
    hosted.submitApplication.mockRejectedValue({ status: 409, reason: 'SELF_ONBOARD_PENDING_LIMIT' })
    await w.get('[data-testid=onboard-code]').setValue('abc#xyz')
    await w.get('[data-testid=onboard-name]').setValue('n')
    await pickKind(w)
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(w.find('[data-testid=onboard-link]').exists()).toBe(false)
    expect(w.get('[data-testid=onboard-error]').text()).toContain('请重新生成授权链接')
    expect(code(w).value).toBe('')
  })

  it('at max_pending says so and cannot generate a link', async () => {
    const w = await mountForm(config({ max_pending: 3 }), 3)
    expect(w.get('[data-testid=onboard-pending-full]').text()).toContain('已有 3 条待审核申请')
    expect((w.get('[data-testid=onboard-generate]').element as HTMLButtonElement).disabled).toBe(true)
    await w.get('[data-testid=onboard-generate]').trigger('click')
    expect(hosted.createAuthUrl).not.toHaveBeenCalled()
    await w.setProps({ pendingCount: 2 })
    expect(w.find('[data-testid=onboard-pending-full]').exists()).toBe(false)
    expect((w.get('[data-testid=onboard-generate]').element as HTMLButtonElement).disabled).toBe(false)
  })

  it('an unknown pending count is not zero: no limit message; while it loads, no link', async () => {
    const w = await mountForm(config({ max_pending: 3 }), null)
    expect(w.find('[data-testid=onboard-pending-full]').exists()).toBe(false)
    expect((w.get('[data-testid=onboard-generate]').element as HTMLButtonElement).disabled).toBe(false)
    await w.setProps({ pendingLoading: true })
    expect((w.get('[data-testid=onboard-generate]').element as HTMLButtonElement).disabled).toBe(true)
  })

  it('PENDING_LIMIT asks the page to refresh the applications', async () => {
    const w = await mountForm()
    await generate(w)
    hosted.submitApplication.mockRejectedValue({ status: 409, reason: 'SELF_ONBOARD_PENDING_LIMIT' })
    await w.get('[data-testid=onboard-code]').setValue('abc#xyz')
    await w.get('[data-testid=onboard-name]').setValue('n')
    await pickKind(w)
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(w.emitted('pendingLimit')).toHaveLength(1)
  })

  it('does not submit once the limit is known to be reached, even with a live link', async () => {
    const w = await mountForm(config({ max_pending: 3 }), 2)
    await generate(w)
    await w.get('[data-testid=onboard-code]').setValue('abc#xyz')
    await w.get('[data-testid=onboard-name]').setValue('n')
    await pickKind(w)
    await w.setProps({ pendingCount: 3 })
    expect((w.get('[data-testid=onboard-submit]').element as HTMLButtonElement).disabled).toBe(true)
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(hosted.submitApplication).not.toHaveBeenCalled()
  })

  it('shows the pending limit with the configured number and ALREADY_HOSTED in plain words', async () => {
    const w = await mountForm(config({ max_pending: 3 }))
    await generate(w)
    hosted.submitApplication.mockRejectedValueOnce({ status: 429, reason: 'SELF_ONBOARD_PENDING_LIMIT' })
    await w.get('[data-testid=onboard-code]').setValue('abc#xyz')
    await w.get('[data-testid=onboard-name]').setValue('n')
    await pickKind(w)
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(w.get('[data-testid=onboard-error]').text()).toContain('你已有 3 个待审核的申请')

    hosted.submitApplication.mockRejectedValueOnce({ status: 409, reason: 'SELF_ONBOARD_ALREADY_HOSTED' })
    // The pending-limit failure used up the link: generate a new one first.
    await generate(w)
    await w.get('[data-testid=onboard-code]').setValue('abc#xyz')
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(w.get('[data-testid=onboard-error]').text()).toContain('这个账号已在托管中或审核中。请联系站点管理员。')
  })

  it('never shows the server message text for an unknown failure', async () => {
    const w = await mountForm()
    await generate(w)
    hosted.submitApplication.mockRejectedValue({ status: 400, message: 'dial tcp 10.1.2.3:1080: refused' })
    await w.get('[data-testid=onboard-code]').setValue('abc#xyz')
    await w.get('[data-testid=onboard-name]').setValue('n')
    await pickKind(w)
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(w.get('[data-testid=onboard-error]').text()).not.toContain('10.1.2.3')
    expect(w.get('[data-testid=onboard-error]').text()).toContain('没有成功，请再试一次。')
    // A 5xx without a code may have stored the application: an unconfirmed receipt, never the server text.
    await generate(w)
    hosted.submitApplication.mockRejectedValue({ status: 500, message: 'dial tcp 10.1.2.3:1080: refused' })
    await w.get('[data-testid=onboard-code]').setValue('abc#xyz')
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(w.text()).not.toContain('10.1.2.3')
    // Never "failed": the outcome is being checked against my applications.
    expect(w.get('[data-testid=onboard-done]').text()).toContain('结果未知，正在核对…')
  })

  it('rejects a malformed code without sending it', async () => {
    const w = await mountForm()
    await generate(w)
    await w.get('[data-testid=onboard-code]').setValue('just-a-code')
    await w.get('[data-testid=onboard-name]').setValue('n')
    await pickKind(w)
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(hosted.submitApplication).not.toHaveBeenCalled()
    expect(w.text()).toContain('授权码格式不对')
  })

  /* ---------- Real plan + automatic approval ---------- */

  async function fillAndSubmit(w: Awaited<ReturnType<typeof mountForm>>, kind: string | null = 'team_standard', withProxy = true) {
    await w.get('[data-testid=onboard-code]').setValue('abc#xyz')
    await w.get('[data-testid=onboard-name]').setValue('n')
    if (kind) await pickKind(w, kind)
    if (withProxy) {
      await w.get('[data-testid=onboard-proxy-host]').setValue('proxy.example.com')
      await w.get('[data-testid=onboard-proxy-port]').setValue('1080')
    }
    await w.get('form').trigger('submit')
    await flushPromises()
  }

  it('requires the real plan: five choices, the Team hint, nothing sent without one', async () => {
    const w = await mountForm()
    await generate(w)
    const kinds = w.get('[data-testid=onboard-kind]')
    expect(kinds.text()).toContain('Team 席位选 Team Standard / Team Premium')
    for (const [k, name] of [['pro', 'Pro'], ['team_standard', 'Team Standard'], ['max', 'Max'], ['team_premium', 'Team Premium'], ['ultra', 'Ultra']]) {
      expect(kinds.get(`[data-testid=onboard-kind-${k}]`).element.closest('label')?.textContent?.trim()).toBe(name)
    }
    await fillAndSubmit(w, null)
    expect(hosted.submitApplication).not.toHaveBeenCalled()
    expect(w.get('[data-testid=onboard-kind-error]').text()).toBe('请选择订阅类型。')
    expect(code(w).value).toBe('abc#xyz')
    await pickKind(w, 'team_premium')
    hosted.submitApplication.mockResolvedValue(APP)
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(hosted.submitApplication.mock.calls[0][0].plan_kind).toBe('team_premium')
  })

  it('sends the plan picked when submitting, not one changed while the request is out', async () => {
    const w = await mountForm()
    await generate(w)
    let answer: (a: HostedApplication) => void = () => undefined
    hosted.submitApplication.mockReturnValue(new Promise<HostedApplication>((r) => (answer = r)))
    await fillAndSubmit(w, 'ultra')
    await pickKind(w, 'pro')
    answer(APP)
    await flushPromises()
    expect(hosted.submitApplication).toHaveBeenCalledTimes(1)
    expect(hosted.submitApplication.mock.calls[0][0].plan_kind).toBe('ultra')
  })

  it('explains the proxy by the automatic approval and the site proxy', async () => {
    const cases: Array<[Partial<SelfOnboardConfig>, string[], string[]]> = [
      // Auto on, site proxy available: own proxy → automatic, empty → manual review.
      [{ auto_approve_enabled: true }, ['提交后会尝试自动开通（通常几秒），结果以申请状态为准', '可留空，使用平台代理换取授权，需人工审核后开通'], ['本站没有公共代理']],
      // Auto on, no site proxy: own proxy required (one paragraph), never "leave empty".
      [{ auto_approve_enabled: true, exchange_proxy_configured: false }, ['本站没有公共代理，也从不用服务器直连你的账号。提交后通常几秒内自动开通，结果以申请状态为准。'], ['可留空']],
      // Auto off: today's text only.
      [{}, ['建议填你自己的代理'], ['自动开通', '可留空']],
      [{ exchange_proxy_configured: false }, ['本站没有公共代理'], ['自动开通', '可留空']]
    ]
    for (const [over, has, hasNot] of cases) {
      const w = await mountForm(config(over))
      const text = w.get('[data-testid=onboard-proxy]').text()
      for (const x of has) expect(text, JSON.stringify(over)).toContain(x)
      for (const x of hasNot) expect(text, JSON.stringify(over)).not.toContain(x)
      w.unmount()
    }
  })

  it('keeps the answer as a receipt: activated, waiting, another state, or unknown with a refresh', async () => {
    const cases: Array<[HostedApplication, string, boolean]> = [
      [{ ...APP, status: 'approved', account_id: 31, plan_kind: 'team_standard' }, '已开通。下一步：到「我的号」定卖价并共享，或者直接用你的 Key 自用。', false],
      [{ ...APP, status: 'pending' }, '已提交，等待管理员审核。', false],
      [{ ...APP, status: 'rejected' }, '已提交，当前状态：已驳回。', false],
      [{ ...APP, status: 'pending', result_pending: true }, '自动开通的结果还没确认', true]
    ]
    for (const [answer, text, refresh] of cases) {
      const w = await mountForm(config({ auto_approve_enabled: true }))
      await generate(w)
      hosted.submitApplication.mockResolvedValueOnce(answer)
      await fillAndSubmit(w)
      expect(w.emitted('submitted')?.[0]).toEqual([answer])
      const done = w.get('[data-testid=onboard-done]')
      expect(done.text()).toContain(text)
      expect(done.text()).not.toContain(answer.status === 'approved' ? '等待管理员审核' : '已开通')
      expect(w.find('[data-testid=onboard-refresh]').exists()).toBe(refresh)
      if (refresh) {
        await w.get('[data-testid=onboard-refresh]').trigger('click')
        expect(w.emitted('refresh')).toHaveLength(1)
        // The receipt stays after asking for a refresh.
        expect(w.find('[data-testid=onboard-done]').exists()).toBe(true)
      }
      w.unmount()
    }
  })

  it('acknowledging risk for the next account clears the last receipt without showing duplicate receipts or riskAgain inside the form', async () => {
    const w = await mountForm(config({ auto_approve_enabled: true }))
    await generate(w)
    hosted.submitApplication.mockResolvedValueOnce({ ...APP, status: 'approved', account_id: 31 })
    await fillAndSubmit(w)
    expect(w.findAll('[data-testid=onboard-done]')).toHaveLength(1)
    expect(w.get('[data-testid=onboard-done]').text()).toContain('请重新确认风险')
    await acceptRisk(w)
    expect(w.find('[data-testid=onboard-form]').exists()).toBe(true)
    expect(w.find('[data-testid=onboard-done]').exists()).toBe(false)
    expect(w.text()).not.toContain('请重新确认风险')
  })

  it('a new link clears the last receipt', async () => {
    const w = await mountForm(config({ auto_approve_enabled: true }))
    await generate(w)
    hosted.submitApplication.mockResolvedValueOnce({ ...APP, status: 'approved', account_id: 31 })
    await fillAndSubmit(w)
    expect(w.find('[data-testid=onboard-done]').exists()).toBe(true)
    await acceptRisk(w)
    await generate(w)
    expect(w.find('[data-testid=onboard-done]').exists()).toBe(false)
  })

  it('the receipt follows the application once a list read started after the answer has it', async () => {
    const w = await mountForm(config({ auto_approve_enabled: true }))
    await generate(w)
    hosted.submitApplication.mockResolvedValueOnce({ ...APP, id: 9, status: 'pending', result_pending: true })
    await fillAndSubmit(w)
    expect(w.get('[data-testid=onboard-done]').text()).toContain('已提交（申请 #9）。自动开通的结果还没确认')
    hosted.listApplications.mockResolvedValueOnce([{ ...APP, id: 9, status: 'approved', account_id: 31 }])
    await useHostedStore().fetchApplications(true)
    await flushPromises()
    expect(w.get('[data-testid=onboard-done]').text()).toContain('已开通')
    expect(w.find('[data-testid=onboard-refresh]').exists()).toBe(false)
  })

  it('no answer (network, timeout): "结果未知，正在核对…", a re-read, then what the list says; never sent again', async () => {
    const w = await mountForm(config({ auto_approve_enabled: true }))
    await generate(w)
    // An application already in my list (same name) is never taken for this one.
    hosted.listApplications.mockResolvedValueOnce([{ ...APP, id: 3, display_name: 'n', plan_kind: 'team_standard', created_at: '2026-01-01T00:00:00Z' }])
    await useHostedStore().fetchApplications(true)
    hosted.submitApplication.mockRejectedValueOnce({ status: 0, message: 'timeout of 60000ms exceeded' })
    await fillAndSubmit(w)
    expect(w.emitted('refresh')).toHaveLength(1)
    expect(w.find('[data-testid=onboard-error]').exists()).toBe(false)
    const done = () => w.get('[data-testid=onboard-done]')
    expect(done().text()).toContain('结果未知，正在核对…')
    // The page's re-read (issued after the failure) has nothing new: not in the list yet (the request may still be
    // running), with 刷新状态.
    hosted.listApplications.mockResolvedValueOnce([{ ...APP, id: 3, display_name: 'n', plan_kind: 'team_standard', created_at: '2026-01-01T00:00:00Z' }])
    await useHostedStore().fetchApplications(true)
    await flushPromises()
    expect(done().text()).toContain('申请记录里还没有这次提交。刚才的请求可能还在处理')
    // 刷新状态: the page reads again; one application with the same name and plan, made within two minutes, is there.
    // It is only a candidate: named with its status for the owner to check, never this submission's receipt.
    await done().get('[data-testid=onboard-refresh]').trigger('click')
    expect(w.emitted('refresh')).toHaveLength(2)
    expect(done().text()).toContain('结果未知，正在核对…')
    const created = new Date().toISOString()
    hosted.listApplications.mockResolvedValueOnce([
      { ...APP, id: 12, display_name: 'n', plan_kind: 'team_standard', status: 'approved', account_id: 31, created_at: created },
      { ...APP, id: 3, display_name: 'n', plan_kind: 'team_standard', created_at: '2026-01-01T00:00:00Z' }
    ])
    await useHostedStore().fetchApplications(true)
    await flushPromises()
    expect(done().text()).toContain('申请记录里有一条同名申请 #12（状态：已通过，提交于')
    expect(done().text()).toContain('请确认是不是这次提交。')
    expect(done().text()).not.toContain('已开通')
    expect(w.find('[data-testid=onboard-go-accounts]').exists()).toBe(false)
    expect(w.find('[data-testid=onboard-view-apps]').exists()).toBe(true)
    expect(w.find('[data-testid=onboard-refresh]').exists()).toBe(true)
    // Not taken as the answer: the page is not told "submitted", the form is not cleared.
    expect(w.emitted('submitted')).toBeUndefined()
    expect((w.get('[data-testid=onboard-name]').element as HTMLInputElement).value).toBe('n')
    expect(hosted.submitApplication).toHaveBeenCalledTimes(1)
  })

  it('no answer and the re-read fails: still unknown (never "failed"), with 刷新状态', async () => {
    const w = await mountForm(config({ auto_approve_enabled: true }))
    await generate(w)
    hosted.submitApplication.mockRejectedValueOnce({ status: 502, message: 'bad gateway' })
    await fillAndSubmit(w)
    hosted.listApplications.mockRejectedValueOnce({ status: 503, message: 'x' })
    await useHostedStore().fetchApplications(true).catch(() => undefined)
    await flushPromises()
    const done = w.get('[data-testid=onboard-done]')
    expect(done.text()).toContain('提交结果未确认，请稍后在「申请记录」里查看。')
    expect(done.find('[data-testid=onboard-refresh]').exists()).toBe(true)
    // A refusal that proves nothing was stored is an error, not a receipt.
    await generate(w)
    hosted.submitApplication.mockRejectedValueOnce({ status: 400, reason: 'SELF_ONBOARD_EXCHANGE_FAILED', message: 'x' })
    await w.get('[data-testid=onboard-code]').setValue('abc#xyz')
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(w.emitted('refresh')).toHaveLength(1)
    expect(w.get('[data-testid=onboard-error]').text()).toContain('授权失败')
    expect(w.find('[data-testid=onboard-done]').exists()).toBe(false)
  })

  it('a 5xx with a code is unknown too; two new applications of the same name are not told apart; a 404 list ends the check', async () => {
    const w = await mountForm(config({ auto_approve_enabled: true }))
    await generate(w)
    hosted.submitApplication.mockRejectedValueOnce({ status: 503, reason: 'SELF_ONBOARD_UNAVAILABLE', message: 'x' })
    await fillAndSubmit(w)
    expect(w.find('[data-testid=onboard-error]').exists()).toBe(false)
    expect(w.get('[data-testid=onboard-done]').text()).toContain('结果未知，正在核对…')
    const now = new Date().toISOString()
    hosted.listApplications.mockResolvedValueOnce([
      { ...APP, id: 21, display_name: 'n', plan_kind: 'team_standard', created_at: now },
      { ...APP, id: 22, display_name: 'n', plan_kind: 'team_standard', created_at: now }
    ])
    await useHostedStore().fetchApplications(true)
    await flushPromises()
    // Two candidates: cannot tell (never "not in the list yet"), with the way to 申请记录.
    expect(w.get('[data-testid=onboard-done]').text()).toContain('申请记录里有几条可能是这次提交的申请，无法确定是哪一条，请查看申请记录。')
    expect(w.find('[data-testid=onboard-view-apps]').exists()).toBe(true)
    expect(w.emitted('submitted')).toBeUndefined()
    // 刷新状态 on a server answering 404 (no list): the check ends instead of spinning.
    await w.get('[data-testid=onboard-refresh]').trigger('click')
    hosted.listApplications.mockRejectedValueOnce({ status: 404, message: 'x' })
    await useHostedStore().fetchApplications(true).catch(() => undefined)
    await flushPromises()
    expect(w.get('[data-testid=onboard-done]').text()).toContain('申请记录里还没有这次提交')
  })

  it('the candidate window is bounded on both sides; an application without a plan cannot be compared', async () => {
    const w = await mountForm(config({ auto_approve_enabled: true }))
    await generate(w)
    hosted.submitApplication.mockRejectedValueOnce({ status: 502, message: 'bad gateway' })
    await fillAndSubmit(w)
    // Made three minutes after the submission (e.g. a later submit in another tab): not a candidate.
    hosted.listApplications.mockResolvedValueOnce([{ ...APP, id: 31, display_name: 'n', plan_kind: 'team_standard', status: 'approved', created_at: new Date(Date.now() + 180_000).toISOString() }])
    await useHostedStore().fetchApplications(true)
    await flushPromises()
    expect(w.get('[data-testid=onboard-done]').text()).toContain('申请记录里还没有这次提交')
    // Same name, no plan to compare: cannot tell.
    await w.get('[data-testid=onboard-refresh]').trigger('click')
    hosted.listApplications.mockResolvedValueOnce([{ ...APP, id: 32, display_name: 'n', plan_kind: null, created_at: new Date().toISOString() }])
    await useHostedStore().fetchApplications(true)
    await flushPromises()
    expect(w.get('[data-testid=onboard-done]').text()).toContain('无法确定是哪一条')
  })

  it('English: the outcome check', async () => {
    const w = await mountForm(config({ auto_approve_enabled: true }))
    i18n.global.locale.value = 'en'
    await generate(w)
    hosted.submitApplication.mockRejectedValueOnce({ status: 0, message: 'timeout' })
    await fillAndSubmit(w)
    expect(w.get('[data-testid=onboard-done]').text()).toContain('Result unknown; checking…')
    await useHostedStore().fetchApplications(true)
    await flushPromises()
    expect(w.get('[data-testid=onboard-done]').text()).toContain('This submission is not in your applications yet.')
    i18n.global.locale.value = 'zh'
  })

  it('an answer that arrives after the form was closed still makes the lists read again (through the store)', async () => {
    const w = await mountForm(config({ auto_approve_enabled: true }))
    await generate(w)
    let answer: (a: HostedApplication) => void = () => undefined
    hosted.submitApplication.mockReturnValue(new Promise<HostedApplication>((r) => (answer = r)))
    await fillAndSubmit(w)
    w.unmount()
    answer({ ...APP, status: 'approved', account_id: 31 })
    await flushPromises()
    expect(hosted.listApplications).toHaveBeenCalled()
    expect(hosted.listOwnedAccounts).toHaveBeenCalled()
  })
  describe('order and copy (batch 4a)', () => {
    it('steps: name and subscription type, proxy, then authorisation (link + code); submit has no step number', async () => {
      const w = await mountForm()
      const steps = w.findAll('[data-testid^=onboard-step-]').map((x) => x.attributes('data-testid'))
      expect(steps).toEqual(['onboard-step-name', 'onboard-step-proxy', 'onboard-step-auth', 'onboard-step-submit'])
      expect(w.findAll('ol > li h3').map((h) => h.text())).toEqual(['1 · 名称和订阅类型', '2 · 代理（推荐）', '3 · 授权'])
      expect(w.get('[data-testid=onboard-step-submit]').text()).not.toMatch(/^\d/)
      expect(w.get('[data-testid=onboard-submit]').text()).toBe('提交')
      // The countdown is announced before the link exists.
      expect(w.get('[data-testid=onboard-step-auth]').text()).toContain('生成后开始倒计时')
      expect(w.find('[data-testid=onboard-countdown]').exists()).toBe(false)
      // The generate button comes after the name and proxy fields in the tab order.
      const order = [...w.element.querySelectorAll('[data-testid]')].map((e) => e.getAttribute('data-testid'))
      expect(order.indexOf('onboard-name')).toBeLessThan(order.indexOf('onboard-proxy-host'))
      expect(order.indexOf('onboard-proxy-host')).toBeLessThan(order.indexOf('onboard-generate'))
      expect(order.indexOf('onboard-generate')).toBeLessThan(order.indexOf('onboard-code'))
    })

    it('plan kinds: the individual plans first, then the Team seats', async () => {
      const w = await mountForm()
      expect(w.findAll('[data-testid^=onboard-kind-]').map((x) => x.attributes('data-testid')).filter((id) => /^onboard-kind-[a-z_]+$/.test(id ?? '') && id !== 'onboard-kind-hint' && id !== 'onboard-kind-error')).toEqual([
        'onboard-kind-pro',
        'onboard-kind-max',
        'onboard-kind-ultra',
        'onboard-kind-team_standard',
        'onboard-kind-team_premium'
      ])
    })

    it('what is needed is said before the risk is accepted (own proxy only when the site has none)', async () => {
      const w = await mountForm(config({ exchange_proxy_configured: false }), 0, false)
      expect(w.get('[data-testid=onboard-need]').text()).toBe('需要准备：能登录这个 Claude 号的浏览器，和一个你自己的代理（socks5 或 http）。')
      w.unmount()
      const v = await mountForm(config(), 0, false)
      expect(v.get('[data-testid=onboard-need]').text()).toBe('需要准备：能登录这个 Claude 号的浏览器。')
      expect(v.get('[data-testid=onboard-risk] h3').text()).toBe('风险')
    })

    it('the username / password rule is shown only as an error', async () => {
      const w = await mountForm()
      expect(w.find('[data-testid=onboard-auth-hint]').exists()).toBe(false)
      await w.get('[data-testid=onboard-proxy-host]').setValue('proxy.example.com')
      await w.get('[data-testid=onboard-proxy-port]').setValue('1080')
      await w.get('[data-testid=onboard-proxy-username]').setValue('u')
      await generate(w)
      await w.get('form').trigger('submit')
      await flushPromises()
      expect(w.get('[data-testid=onboard-auth-hint]').text()).toBe('用户名和密码要么都填，要么都不填。')
      expect(w.get('[data-testid=onboard-auth-hint]').classes()).toContain('text-seal')
    })

    it('an activated account: the receipt says the next step and offers 我的号', async () => {
      const w = await mountForm(config({ auto_approve_enabled: true }))
      await generate(w)
      hosted.submitApplication.mockResolvedValueOnce({ ...APP, status: 'approved', account_id: 31 })
      await fillAndSubmit(w)
      expect(w.get('[data-testid=onboard-done]').text()).toContain('下一步：到「我的号」定卖价并共享')
      await w.get('[data-testid=onboard-go-accounts]').trigger('click')
      // With the new account's id: the page reads the list for it before switching.
      expect(w.emitted('goAccounts')).toEqual([[31]])
      await w.setProps({ goState: 'loading' })
      expect(w.get('[data-testid=onboard-go-loading]').text()).toBe('正在读取「我的号」…')
      expect((w.get('[data-testid=onboard-go-accounts]').element as HTMLButtonElement).disabled).toBe(true)
      await w.setProps({ goState: 'failed' })
      expect(w.get('[data-testid=onboard-go-failed]').text()).toBe('「我的号」没有读到。')
      expect(w.get('[data-testid=onboard-go-accounts]').text()).toBe('重试')
      w.unmount()
      // Waiting for review: no such button.
      const p = await mountForm(config({ auto_approve_enabled: true }))
      await generate(p)
      hosted.submitApplication.mockResolvedValueOnce({ ...APP, status: 'pending' })
      await fillAndSubmit(p)
      expect(p.find('[data-testid=onboard-go-accounts]').exists()).toBe(false)
    })
  })
})

describe('HostedOnboard fee line', () => {
  it.each([
    [0.01, '自己用时收托管服务费：标准价 × 0.01（即标准价的 1%）。'],
    [0.0125, '自己用时收托管服务费：标准价 × 0.0125（即标准价的 1.25%）。'],
    [0, '自己用时不收托管服务费。'],
    [null, '自己用时按 标准价 × 托管服务费倍率 计费；倍率由本站设定，显示在你的 Key 上。']
  ])('fee_rate %s', async (rate, text) => {
    const w = await mountForm(config({ fee_rate: rate }), 0, false)
    expect(w.get('[data-testid="onboard-fee"]').text()).toBe(text)
  })
})
