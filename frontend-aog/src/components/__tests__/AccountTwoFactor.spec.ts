import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { i18n } from '@/i18n'

const api = vi.hoisted(() => ({
  status: vi.fn(),
  verificationMethod: vi.fn(),
  sendCode: vi.fn(),
  setup: vi.fn(),
  enable: vi.fn(),
  disable: vi.fn()
}))
vi.mock('@/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api')>()
  return { ...actual, totpApi: api }
})
vi.mock('qrcode', () => ({ default: { toDataURL: vi.fn().mockResolvedValue('data:image/png;base64,QR') } }))

import AccountTwoFactor from '../AccountTwoFactor.vue'

const off = { enabled: false, enabled_at: null, feature_enabled: true }
const on = { enabled: true, enabled_at: 1_765_000_000, feature_enabled: true }
const setupRes = { secret: 'JBSWY3DPEHPK3PXP', qr_code_url: 'otpauth://totp/x', setup_token: 'tok-1', countdown: 300 }

async function mountCard() {
  setActivePinia(createPinia())
  i18n.global.locale.value = 'en'
  const w = mount(AccountTwoFactor, { global: { plugins: [i18n], stubs: { CopyButton: true } } })
  await flushPromises()
  return w
}

function button(w: Awaited<ReturnType<typeof mountCard>>, text: string) {
  const b = w.findAll('button').find((x) => x.text() === text)
  if (!b) throw new Error(`no button "${text}" in: ${w.text()}`)
  return b
}

describe('AccountTwoFactor', () => {
  beforeEach(() => {
    for (const fn of Object.values(api)) fn.mockReset()
    api.verificationMethod.mockResolvedValue({ method: 'email' })
  })

  it('renders nothing while loading or while the site switch is off, without asking for the method', async () => {
    api.status.mockResolvedValue({ ...off, feature_enabled: false })
    api.verificationMethod.mockRejectedValue({ status: 500, message: 'boom' })
    setActivePinia(createPinia())
    i18n.global.locale.value = 'en'
    const w = mount(AccountTwoFactor, { global: { plugins: [i18n], stubs: { CopyButton: true } } })
    expect(w.find('[data-testid=account-totp]').exists()).toBe(false)
    await flushPromises()
    expect(w.find('[data-testid=account-totp]').exists()).toBe(false)
    expect(api.verificationMethod).not.toHaveBeenCalled()
  })

  it('rejects an out-of-range enabled_at as a failed read', async () => {
    api.status.mockResolvedValue({ enabled: true, enabled_at: 1e20, feature_enabled: true })
    const w = await mountCard()
    expect(w.text()).toContain('Could not load the two-step verification status.')
  })

  it('treats a malformed status as a failed read with a retry', async () => {
    api.status.mockResolvedValueOnce({ enabled: 'yes', feature_enabled: true }).mockResolvedValueOnce(off)
    const w = await mountCard()
    expect(w.text()).toContain('Could not load the two-step verification status.')
    await button(w, 'Retry').trigger('click')
    await flushPromises()
    expect(w.get('[data-testid=totp-state]').text()).toBe('Off')
  })

  it('turns it on with an email code, then a code from the app', async () => {
    api.status.mockResolvedValueOnce(off).mockResolvedValueOnce(on)
    api.sendCode.mockResolvedValue({ success: true })
    api.setup.mockResolvedValue(setupRes)
    api.enable.mockResolvedValue({ success: true })
    const w = await mountCard()

    await button(w, 'Turn on').trigger('click')
    await button(w, 'Send code').trigger('click')
    await flushPromises()
    expect(api.sendCode).toHaveBeenCalledTimes(1)
    expect(w.text()).toMatch(/Resend in \d+ s/)

    await w.get('input[autocomplete=one-time-code]').setValue(' 123456 ')
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(api.setup).toHaveBeenCalledWith({ email_code: '123456' })
    expect(w.get('[data-testid=totp-secret]').text()).toBe('JBSWY3DPEHPK3PXP')
    expect(w.get('img').attributes('src')).toBe('data:image/png;base64,QR')

    await w.get('input[autocomplete=one-time-code]').setValue('654321')
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(api.enable).toHaveBeenCalledWith('654321', 'tok-1')
    expect(api.status).toHaveBeenCalledTimes(2)
    expect(w.get('[data-testid=totp-state]').text()).toMatch(/^On since /)
  })

  it('asks for the password when the site has no email codes, and turns it off', async () => {
    api.verificationMethod.mockResolvedValue({ method: 'password' })
    api.status.mockResolvedValueOnce(on).mockResolvedValueOnce(off)
    api.disable.mockResolvedValue({ success: true })
    const w = await mountCard()

    await button(w, 'Turn off').trigger('click')
    expect(w.text()).toContain('your password alone signs you in')
    await w.get('input[type=password]').setValue('pw')
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(api.disable).toHaveBeenCalledWith({ password: 'pw' })
    expect(w.get('[data-testid=totp-state]').text()).toBe('Off')
  })

  it('sends a fresh setup back to the identity step when it expired on the server', async () => {
    api.status.mockResolvedValue(off)
    api.setup.mockResolvedValue(setupRes)
    api.enable.mockRejectedValue({ status: 400, reason: 'TOTP_SETUP_EXPIRED', message: 'expired' })
    const w = await mountCard()
    await button(w, 'Turn on').trigger('click')
    await w.get('input[autocomplete=one-time-code]').setValue('123456')
    await w.get('form').trigger('submit')
    await flushPromises()
    await w.get('input[autocomplete=one-time-code]').setValue('654321')
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(w.text()).toContain('This setup expired. Start again.')
    expect(w.find('[data-testid=totp-secret]').exists()).toBe(false)
    expect(w.text()).toContain('Send code')
  })

  it('keeps the scan step on a wrong app code', async () => {
    api.status.mockResolvedValue(off)
    api.setup.mockResolvedValue(setupRes)
    api.enable.mockRejectedValue({ status: 400, reason: 'TOTP_INVALID_CODE', message: 'invalid' })
    const w = await mountCard()
    await button(w, 'Turn on').trigger('click')
    await w.get('input[autocomplete=one-time-code]').setValue('123456')
    await w.get('form').trigger('submit')
    await flushPromises()
    await w.get('input[autocomplete=one-time-code]').setValue('000000')
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(w.text()).toContain('That code is wrong.')
    expect(w.get('[data-testid=totp-secret]').text()).toBe('JBSWY3DPEHPK3PXP')
  })

  it('re-reads the status when the outcome of turning it on is unknown', async () => {
    api.status.mockResolvedValueOnce(off).mockResolvedValueOnce(on)
    api.setup.mockResolvedValue(setupRes)
    api.enable.mockRejectedValue({ status: 0, code: 'NETWORK', message: 'network' })
    const w = await mountCard()
    await button(w, 'Turn on').trigger('click')
    await w.get('input[autocomplete=one-time-code]').setValue('123456')
    await w.get('form').trigger('submit')
    await flushPromises()
    await w.get('input[autocomplete=one-time-code]').setValue('654321')
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(w.text()).toContain('Could not confirm the result.')
    expect(w.get('[data-testid=totp-state]').text()).toMatch(/^On since /)
  })

  it('drops a status read that was overtaken by a later read', async () => {
    let resolveSlow: (v: unknown) => void = () => {}
    api.status
      .mockResolvedValueOnce(off)
      .mockImplementationOnce(() => new Promise((r) => (resolveSlow = r)))
      .mockResolvedValueOnce(off)
    const w = await mountCard()
    const load = (w.vm as unknown as { $: { setupState: { load: () => Promise<void> } } }).$.setupState.load
    void load()
    void load()
    await flushPromises()
    expect(w.get('[data-testid=totp-state]').text()).toBe('Off')
    resolveSlow(on)
    await flushPromises()
    expect(w.get('[data-testid=totp-state]').text()).toBe('Off')
  })

  it('treats a 2xx without success:true as an unknown outcome and re-reads', async () => {
    api.verificationMethod.mockResolvedValue({ method: 'password' })
    api.status.mockResolvedValueOnce(on).mockResolvedValueOnce(on)
    api.disable.mockResolvedValue({})
    const w = await mountCard()
    await button(w, 'Turn off').trigger('click')
    await w.get('input[type=password]').setValue('pw')
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(api.status).toHaveBeenCalledTimes(2)
    expect(w.text()).toContain('Could not confirm the result.')
    expect(w.text()).not.toContain('Two-factor sign-in is off')
  })

  it('hides the old state and its buttons while re-reading after a write', async () => {
    let resolveRead: (v: unknown) => void = () => {}
    api.verificationMethod.mockResolvedValue({ method: 'password' })
    api.status.mockResolvedValueOnce(on).mockImplementationOnce(() => new Promise((r) => (resolveRead = r)))
    api.disable.mockResolvedValue({ success: true })
    const w = await mountCard()
    await button(w, 'Turn off').trigger('click')
    await w.get('input[type=password]').setValue('pw')
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(w.find('[data-testid=totp-state]').exists()).toBe(false)
    expect(w.findAll('button').some((b) => b.text() === 'Turn off')).toBe(false)
    expect(w.text()).toContain('Loading…')
    resolveRead(off)
    await flushPromises()
    expect(w.get('[data-testid=totp-state]').text()).toBe('Off')
  })

  it('clears a possibly spent email code when the setup answer is lost', async () => {
    api.status.mockResolvedValue(off)
    api.setup.mockRejectedValue({ status: 0, code: 'NETWORK', message: 'network' })
    const w = await mountCard()
    await button(w, 'Turn on').trigger('click')
    await w.get('input[autocomplete=one-time-code]').setValue('123456')
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(w.text()).toContain('The email code may already be used')
    expect((w.get('input[autocomplete=one-time-code]').element as HTMLInputElement).value).toBe('')
  })

  it('does not offer "Start again" while the confirming request is in flight', async () => {
    vi.useFakeTimers()
    try {
      let resolveEnable: (v: unknown) => void = () => {}
      api.status.mockResolvedValueOnce(off).mockResolvedValueOnce(on)
      api.setup.mockResolvedValue({ ...setupRes, countdown: 1 })
      api.enable.mockImplementation(() => new Promise((r) => (resolveEnable = r)))
      const w = await mountCard()
      await button(w, 'Turn on').trigger('click')
      await w.get('input[autocomplete=one-time-code]').setValue('123456')
      await w.get('form').trigger('submit')
      await flushPromises()
      await w.get('input[autocomplete=one-time-code]').setValue('654321')
      await w.get('form').trigger('submit')
      await vi.advanceTimersByTimeAsync(3000)
      expect(w.findAll('button').some((b) => b.text() === 'Start again')).toBe(false)
      resolveEnable({ success: true })
      await flushPromises()
      expect(w.get('[data-testid=totp-state]').text()).toMatch(/^On since /)
    } finally {
      vi.useRealTimers()
    }
  })

  it('a card mounted while a write is in flight waits for it before reading', async () => {
    let resolveDisable: (v: unknown) => void = () => {}
    api.verificationMethod.mockResolvedValue({ method: 'password' })
    api.status.mockResolvedValueOnce(on).mockResolvedValue(off)
    api.disable.mockImplementation(() => new Promise((r) => (resolveDisable = r)))
    const first = await mountCard()
    await button(first, 'Turn off').trigger('click')
    await first.get('input[type=password]').setValue('pw')
    await first.get('form').trigger('submit')
    await flushPromises()
    first.unmount()
    const second = await mountCard()
    expect(api.status).toHaveBeenCalledTimes(1)
    resolveDisable({ success: true })
    await flushPromises()
    expect(api.status).toHaveBeenCalledTimes(2)
    expect(second.get('[data-testid=totp-state]').text()).toBe('Off')
  })

  it('re-reads the method when sending a code says email codes are off', async () => {
    api.status.mockResolvedValue(off)
    api.verificationMethod.mockResolvedValueOnce({ method: 'email' }).mockResolvedValueOnce({ method: 'password' })
    api.sendCode.mockRejectedValue({ status: 400, reason: 'EMAIL_VERIFY_NOT_ENABLED', message: 'off' })
    const w = await mountCard()
    await button(w, 'Turn on').trigger('click')
    await button(w, 'Send code').trigger('click')
    await flushPromises()
    expect(w.text()).toContain('just changed. Start again.')
    await button(w, 'Turn on').trigger('click')
    expect(w.find('input[type=password]').exists()).toBe(true)
  })

  it('hides the app-list intro when two-step verification is already enabled', async () => {
    api.status.mockResolvedValueOnce(off)
    const offCard = await mountCard()
    expect(offCard.find('[data-testid=totp-intro]').exists()).toBe(true)
    offCard.unmount()

    api.status.mockResolvedValueOnce(on)
    const onCard = await mountCard()
    expect(onCard.find('[data-testid=totp-intro]').exists()).toBe(false)
  })
})
