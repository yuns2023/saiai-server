import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount, RouterLinkStub } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { reactive } from 'vue'
import { i18n } from '@/i18n'
import { useAppStore } from '@/stores/app'
import type { PublicSettings } from '@/types'

const routeState = reactive({ query: {} as Record<string, string> })
vi.mock('vue-router', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-router')>()
  return { ...actual, useRoute: () => routeState }
})

const resetPassword = vi.hoisted(() => vi.fn())
vi.mock('@/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api')>()
  return { ...actual, authApi: { ...actual.authApi, resetPassword } }
})

import ResetPasswordView from '../ResetPasswordView.vue'

enableAutoUnmount(afterEach)

function mountReset(query: Record<string, string>, settings: Partial<PublicSettings> = {}) {
  routeState.query = query
  const pinia = createPinia()
  setActivePinia(pinia)
  useAppStore().settings = settings as PublicSettings
  i18n.global.locale.value = 'zh'
  return mount(ResetPasswordView, {
    global: { plugins: [pinia, i18n], stubs: { RouterLink: RouterLinkStub, AuthFrame: { template: '<div><slot /></div>' } } }
  })
}

describe('ResetPasswordView', () => {
  beforeEach(() => {
    resetPassword.mockReset()
  })

  it('offers resend and back-to-login links when email or token is missing', () => {
    const w = mountReset({})
    const targets = w.findAllComponents(RouterLinkStub).map((l) => l.props('to'))
    expect(targets).toContain('/forgot-password')
    expect(targets).toContain('/login')
  })

  it('shows resend link on INVALID_RESET_TOKEN, admin link on admin-only errors, and loading label while busy', async () => {
    const w = mountReset({ email: 'a@example.com', token: 'tok-1' }, { community_url: 'https://t.me/ccyou' })
    const [pw, confirm] = w.findAll('input[type=password]')

    await pw.setValue('123')
    await pw.trigger('blur')
    expect(pw.attributes('aria-invalid')).toBe('true')

    await pw.setValue('new-secret')
    await confirm.setValue('new-secret')
    expect(pw.attributes('aria-invalid')).toBeUndefined()

    let rejectReq!: (e: unknown) => void
    resetPassword.mockReturnValueOnce(new Promise((_, rej) => (rejectReq = rej)))
    await w.get('form').trigger('submit')
    expect(w.get('button[type=submit]').text()).toBe('正在保存…')

    rejectReq({ status: 400, reason: 'INVALID_RESET_TOKEN', message: 'invalid' })
    await flushPromises()
    expect(w.get('[role=alert]').text()).toContain('重置链接已失效')
    expect(w.find('[data-testid=reset-resend]').exists()).toBe(true)

    resetPassword.mockRejectedValueOnce({ status: 403, reason: 'PASSWORD_RESET_DISABLED', message: 'disabled' })
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(w.get('[role=alert]').text()).toContain('Telegram 群')
    expect(w.get('[role=alert] a').attributes('href')).toBe('https://t.me/ccyou')
    expect(w.find('[data-testid=reset-resend]').exists()).toBe(false)
    expect(w.find('[data-testid=reset-back-login]').exists()).toBe(true)

    // Success hides the bottom back-to-login footer because the primary CTA already links to /login.
    resetPassword.mockResolvedValueOnce(undefined)
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(w.find('[data-testid=reset-back-login]').exists()).toBe(false)
    expect(w.findAllComponents(RouterLinkStub).map((l) => l.props('to'))).toContain('/login')
  })
})
