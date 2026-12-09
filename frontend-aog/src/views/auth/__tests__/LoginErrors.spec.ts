import { afterEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { i18n } from '@/i18n'
import { useAuthStore } from '@/stores/auth'

vi.mock('vue-router', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-router')>()
  return { ...actual, useRoute: () => ({ query: {} }), useRouter: () => ({ replace: vi.fn(), push: vi.fn() }) }
})

import LoginView from '../LoginView.vue'

enableAutoUnmount(afterEach)
afterEach(() => {
  i18n.global.locale.value = 'en'
})

async function mountLogin() {
  setActivePinia(createPinia())
  i18n.global.locale.value = 'zh'
  const auth = useAuthStore()
  const login = vi.spyOn(auth, 'login')
  const login2FA = vi.spyOn(auth, 'login2FA')
  const w = mount(LoginView, { global: { plugins: [i18n], stubs: { RouterLink: true, SocialSignIn: true, TurnstileBox: true, AuthFrame: { template: '<div><slot /></div>' } } } })
  await flushPromises()
  return { w, login, login2FA }
}

describe('LoginView errors', () => {
  it('a wrong password is said in the user language, never the server text', async () => {
    const { w, login } = await mountLogin()
    login.mockRejectedValueOnce({ status: 401, reason: 'INVALID_CREDENTIALS', message: 'invalid email or password' })
    await w.get('input[type=email]').setValue('a@example.com')
    await w.get('input[type=password]').setValue('x')
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(w.get('[role=alert]').text()).toBe('邮箱或密码不正确。')
    expect(w.text()).not.toContain('invalid email')
  })

  it('an expired two-step session goes back to the password step and says why; a wrong code stays', async () => {
    const { w, login, login2FA } = await mountLogin()
    login.mockResolvedValue({ requires_2fa: true, temp_token: 'tmp', user_email_masked: 'a***@example.com' } as never)
    await w.get('input[type=email]').setValue('a@example.com')
    await w.get('input[type=password]').setValue('x')
    await w.get('form').trigger('submit')
    await flushPromises()
    const codeInput = () => w.find('input[autocomplete=one-time-code]')
    expect(codeInput().exists()).toBe(true)

    login2FA.mockRejectedValueOnce({ status: 400, reason: 'TOTP_INVALID_CODE', message: 'invalid totp code' })
    await codeInput().setValue('123456')
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(codeInput().exists()).toBe(true)
    expect(w.get('[role=alert]').text()).toBe('验证码不正确，请输入验证器里当前的 6 位数字。')

    login2FA.mockRejectedValueOnce({ status: 400, reason: 'TOTP_LOGIN_SESSION_INVALID', message: 'invalid or expired 2FA session' })
    await codeInput().setValue('654321')
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(codeInput().exists()).toBe(false)
    expect(w.find('input[type=password]').exists()).toBe(true)
    expect(w.get('[role=alert]').text()).toBe('这次登录已过期，请重新输入邮箱和密码。')

    // A session store failure (5xx, no reason) is not "expired": the code step stays.
    await w.get('form').trigger('submit')
    await flushPromises()
    login2FA.mockRejectedValueOnce({ status: 500, message: 'Failed to read 2FA session' })
    await codeInput().setValue('111111')
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(codeInput().exists()).toBe(true)
    expect(w.get('[role=alert]').text()).toBe(i18n.global.t('auth.serverFailed'))
  })
})

describe('ForgotPasswordView', () => {
  it('no answer: the mail may have been sent, check the inbox first; a refusal is translated', async () => {
    const { authApi } = await import('@/api')
    const forgot = vi.spyOn(authApi, 'forgotPassword')
    const { useAppStore } = await import('@/stores/app')
    const { default: ForgotPasswordView } = await import('../ForgotPasswordView.vue')
    setActivePinia(createPinia())
    i18n.global.locale.value = 'zh'
    useAppStore().$patch({ settings: { password_reset_enabled: true } as never })
    const w = mount(ForgotPasswordView, { global: { plugins: [i18n], stubs: { RouterLink: true, TurnstileBox: true, AuthFrame: { template: '<div><slot /></div>' } } } })
    await flushPromises()
    await w.get('input[type=email]').setValue('a@example.com')
    forgot.mockRejectedValueOnce({ status: 502, message: 'Bad Gateway' })
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(w.get('[role=alert]').text()).toBe(i18n.global.t('auth.mailUnknown'))
    forgot.mockRejectedValueOnce({ status: 403, reason: 'PASSWORD_RESET_DISABLED', message: 'password reset is not enabled' })
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(w.get('[role=alert]').text()).toBe('本站没有开启自助找回密码。请联系站点管理员。')
  })
})
