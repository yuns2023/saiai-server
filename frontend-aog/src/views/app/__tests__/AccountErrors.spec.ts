import { afterEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { i18n } from '@/i18n'
import { useAppStore } from '@/stores/app'
import { useAuthStore } from '@/stores/auth'
import type { User } from '@/types'

const api = vi.hoisted(() => ({ updateProfile: vi.fn(), changePassword: vi.fn() }))
vi.mock('@/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api')>()
  return { ...actual, userApi: api }
})

import AccountView from '../AccountView.vue'

enableAutoUnmount(afterEach)
afterEach(() => {
  i18n.global.locale.value = 'en'
})

async function mountAccount() {
  setActivePinia(createPinia())
  i18n.global.locale.value = 'zh'
  const auth = useAuthStore()
  auth.$patch({ user: { id: 1, email: 'a@example.com', username: 'old', role: 'user', concurrency: 5 } as unknown as User })
  const refresh = vi.spyOn(auth, 'refreshUser')
  const notify = vi.spyOn(useAppStore(), 'notify')
  api.updateProfile.mockReset()
  api.changePassword.mockReset()
  const w = mount(AccountView, { global: { plugins: [i18n], stubs: { AccountTwoFactor: true } } })
  await flushPromises()
  return { w, refresh, notify }
}

describe('AccountView username save', () => {
  it('saved but the re-read failed: 已保存 plus a separate refresh note, never 保存失败', async () => {
    const { w, refresh, notify } = await mountAccount()
    api.updateProfile.mockResolvedValueOnce({})
    refresh.mockRejectedValueOnce({ status: 0, code: 'NETWORK', message: 'network' })
    await w.get('[data-testid=account-username]').setValue('new name')
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(notify.mock.calls).toEqual([
      ['ok', '已保存'],
      ['error', i18n.global.t('account.refreshFailed')]
    ])
    expect(notify.mock.calls.flat()).not.toContain(i18n.global.t('common.saveFailed'))
  })

  it('no answer: may be saved, says to check, reads the profile again; a refusal says the fallback, not the server text', async () => {
    const { w, refresh, notify } = await mountAccount()
    refresh.mockResolvedValue(undefined as never)
    await w.get('[data-testid=account-username]').setValue('new name')
    api.updateProfile.mockRejectedValueOnce({ status: 502, message: 'Bad Gateway' })
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(notify).toHaveBeenLastCalledWith('error', i18n.global.t('account.saveUnknown'))
    expect(refresh).toHaveBeenCalledTimes(1)

    api.updateProfile.mockRejectedValueOnce({ status: 400, reason: 'SOMETHING_NEW', message: 'raw english' })
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(notify).toHaveBeenLastCalledWith('error', i18n.global.t('common.saveFailed'))
    expect(refresh).toHaveBeenCalledTimes(1)
  })

  it('counts characters: 100 CJK is fine, 101 shows the field error; USERNAME_TOO_LONG from the server is said there too', async () => {
    const { w } = await mountAccount()
    const input = w.get('[data-testid=account-username]')
    await input.setValue('中'.repeat(100))
    expect(w.find('[data-testid=account-username-error]').exists()).toBe(false)
    await input.setValue('中'.repeat(101))
    expect(w.get('[data-testid=account-username-error]').text()).toBe('用户名最多 100 个字符。')
    await w.get('form').trigger('submit')
    expect(api.updateProfile).not.toHaveBeenCalled()

    await input.setValue('中'.repeat(50))
    api.updateProfile.mockRejectedValueOnce({ status: 400, reason: 'USERNAME_TOO_LONG', metadata: { max: '100' }, message: 'username must be at most 100 characters' })
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(w.get('[data-testid=account-username-error]').text()).toBe('用户名最多 100 个字符。')
  })
})

describe('AccountView password change', () => {
  it('a wrong current password is said as such; no answer says the password may have changed', async () => {
    const { w } = await mountAccount()
    const forms = w.findAll('form')
    const pw = forms[1].findAll('input[type=password]')
    await pw[0].setValue('old-secret')
    await pw[1].setValue('new-secret')
    await pw[2].setValue('new-secret')
    api.changePassword.mockRejectedValueOnce({ status: 400, reason: 'PASSWORD_INCORRECT', message: 'current password is incorrect' })
    await forms[1].trigger('submit')
    await flushPromises()
    expect(forms[1].get('[role=alert]').text()).toBe('当前密码不正确。')
    api.changePassword.mockRejectedValueOnce({ status: 0, code: 'NETWORK', message: 'network' })
    await forms[1].trigger('submit')
    await flushPromises()
    expect(forms[1].get('[role=alert]').text()).toBe(i18n.global.t('account.passwordUnknown'))

    // Editing any password field clears the previous error.
    await pw[0].setValue('other')
    expect(forms[1].find('[role=alert]').exists()).toBe(false)
  })

  it('flags a short new password only after blur', async () => {
    const { w } = await mountAccount()
    const pw = w.findAll('form')[1].findAll('input[type=password]')
    await pw[1].setValue('123')
    expect(pw[1].attributes('aria-invalid')).toBeUndefined()
    await pw[1].trigger('blur')
    expect(pw[1].attributes('aria-invalid')).toBe('true')
    expect(w.get('[data-testid=account-newpw-hint]').classes()).toContain('text-seal')
  })

  it('shows the role row only for administrators', async () => {
    const { w } = await mountAccount()
    expect(w.find('[data-testid=account-role-label]').exists()).toBe(false)
    useAuthStore().$patch({ user: { id: 1, email: 'a@example.com', username: 'old', role: 'admin', concurrency: 5 } as unknown as User })
    await flushPromises()
    expect(w.get('[data-testid=account-role-label]').text()).toBe('身份')
    expect(w.get('[data-testid=account-role-value]').text()).toBe('管理员')
  })
})
