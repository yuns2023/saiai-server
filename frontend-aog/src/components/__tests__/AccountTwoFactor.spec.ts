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

  it('renders nothing while the site switch is off', async () => {
    api.status.mockResolvedValue({ ...off, feature_enabled: false })
    const w = await mountCard()
    expect(w.find('[data-testid=account-totp]').exists()).toBe(false)
  })

  it('treats a malformed status as a failed read with a retry', async () => {
    api.status.mockResolvedValueOnce({ enabled: 'yes', feature_enabled: true }).mockResolvedValueOnce(off)
    const w = await mountCard()
    expect(w.text()).toContain('Could not load the two-factor status.')
    await button(w, 'Retry').trigger('click')
    await flushPromises()
    expect(w.get('[data-testid=totp-state]').text()).toBe('Off')
  })

  it('turns it on with an email code, then a code from the app', async () => {
    api.status.mockResolvedValueOnce(off).mockResolvedValueOnce(on)
    api.sendCode.mockResolvedValue(undefined)
    api.setup.mockResolvedValue(setupRes)
    api.enable.mockResolvedValue(undefined)
    const w = await mountCard()

    await button(w, 'Turn on').trigger('click')
    await button(w, 'Send code').trigger('click')
    await flushPromises()
    expect(api.sendCode).toHaveBeenCalledTimes(1)
    expect(w.text()).toMatch(/Resend in \d+s/)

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
    api.disable.mockResolvedValue(undefined)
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

  it('drops a status read that was overtaken by a write', async () => {
    let resolveSlow: (v: unknown) => void = () => {}
    api.status
      .mockResolvedValueOnce(on)
      .mockImplementationOnce(() => new Promise((r) => (resolveSlow = r)))
      .mockResolvedValueOnce(off)
    api.disable.mockResolvedValue(undefined)
    api.verificationMethod.mockResolvedValue({ method: 'password' })
    const w = await mountCard()
    // A manual re-read that hangs, then a write that finishes first.
    ;(w.vm as unknown as { $: { setupState: { load: () => Promise<void> } } }).$.setupState.load()
    await button(w, 'Turn off').trigger('click')
    await w.get('input[type=password]').setValue('pw')
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(w.get('[data-testid=totp-state]').text()).toBe('Off')
    resolveSlow(on)
    await flushPromises()
    expect(w.get('[data-testid=totp-state]').text()).toBe('Off')
  })
})
