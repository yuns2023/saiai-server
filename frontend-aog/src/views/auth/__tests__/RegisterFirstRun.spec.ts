/** Sign-up for the first run: invitation code first, its refusal under it, the code notice under its field, then the overview. */
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount, RouterLinkStub } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createMemoryHistory, createRouter } from 'vue-router'
import { i18n } from '@/i18n'
import type { PublicSettings } from '@/types'

const api = vi.hoisted(() => ({
  register: vi.fn(),
  sendVerifyCode: vi.fn(),
  exchangeOAuthHandoff: vi.fn(),
  completeOAuthRegistration: vi.fn(),
  me: vi.fn()
}))
vi.mock('@/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api')>()
  return { ...actual, authApi: { ...actual.authApi, ...api } }
})

import RegisterView from '../RegisterView.vue'
import OAuthCallbackView from '../OAuthCallbackView.vue'
import SocialSignIn from '@/components/SocialSignIn.vue'
import { useAppStore } from '@/stores/app'

const USER = { id: 7, email: 'new@ccyou.local', username: 'new', role: 'user', balance: 0, concurrency: 1, status: 'active' }
const AUTH = { access_token: 'a', refresh_token: 'r', expires_in: 3600, user: USER }

function deferred<T>() {
  let resolve!: (v: T) => void
  let reject!: (e: unknown) => void
  const promise = new Promise<T>((res, rej) => ((resolve = res), (reject = rej)))
  return { promise, resolve, reject }
}

function makeRouter() {
  const page = (name: string) => ({ template: `<div>${name}</div>` })
  return createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/register', component: RegisterView },
      { path: '/auth/oauth/:provider/callback', component: OAuthCallbackView },
      { path: '/dashboard', component: page('dashboard') },
      { path: '/keys', component: page('keys') },
      { path: '/billing', component: page('billing') },
      { path: '/login', component: page('login') }
    ]
  })
}

async function mountRegister(settings: Partial<PublicSettings> = {}, url = '/register', locale: 'zh' | 'en' = 'zh') {
  const pinia = createPinia()
  setActivePinia(pinia)
  useAppStore().settings = { registration_enabled: true, ...settings } as PublicSettings
  i18n.global.locale.value = locale
  const router = makeRouter()
  await router.push(url)
  await router.isReady()
  const w = mount(RegisterView, {
    attachTo: document.body,
    global: { plugins: [pinia, i18n, router], stubs: { RouterLink: RouterLinkStub, TurnstileBox: true, InviteHint: true } }
  })
  await flushPromises()
  return { w, router }
}

async function fill(w: Awaited<ReturnType<typeof mountRegister>>['w'], opts: { invite?: string } = {}) {
  if (opts.invite !== undefined) await w.get('[data-testid=register-invite]').setValue(opts.invite)
  await w.get('[data-testid=register-email]').setValue('new@ccyou.local')
  const pw = w.findAll('input[type=password]')
  await pw[0].setValue('secret-123')
  await pw[1].setValue('secret-123')
}

/** Document order of elements. */
function inOrder(els: Element[]): boolean {
  return els.every((el, i) => i === 0 || !!(els[i - 1].compareDocumentPosition(el) & Node.DOCUMENT_POSITION_FOLLOWING))
}

enableAutoUnmount(afterEach)
beforeEach(() => {
  Object.values(api).forEach((fn) => fn.mockReset())
  localStorage.clear()
})

describe('RegisterView fields', () => {
  it('invitation code first (the gate), then e-mail, code, password; no lead sentence', async () => {
    const { w } = await mountRegister({ invitation_code_enabled: true, email_verify_enabled: true })
    const els = ['register-invite', 'register-email', 'register-code'].map((id) => w.get(`[data-testid=${id}]`).element)
    els.push(w.findAll('input[type=password]')[0].element)
    expect(inOrder(els)).toBe(true)
    expect(w.text()).not.toContain('注册后即可创建 API Key')
  })

  it('without invitation codes the e-mail comes first', async () => {
    const { w } = await mountRegister()
    expect(w.find('[data-testid=register-invite]').exists()).toBe(false)
    expect(w.get('input').attributes('data-testid')).toBe('register-email')
  })

  it('已发送到 {email}。 sits right under the code field, naming the address the code went to', async () => {
    const sent = deferred<{ countdown: number }>()
    api.sendVerifyCode.mockReturnValueOnce(sent.promise)
    const { w } = await mountRegister({ email_verify_enabled: true })
    await w.get('[data-testid=register-email]').setValue('first@ccyou.local')
    await w.findAll('button').find((b) => b.text() === '发送验证码')!.trigger('click')
    // The address is edited while the mail is on its way: the notice names the one it went to.
    await w.get('[data-testid=register-email]').setValue('second@ccyou.local')
    sent.resolve({ countdown: 60 })
    await flushPromises()
    const notice = w.get('[data-testid=register-code-sent]')
    expect(notice.text()).toBe('已发送到 first@ccyou.local。')
    expect(api.sendVerifyCode).toHaveBeenCalledWith('first@ccyou.local', undefined)
    // Under the code field, before the password, not above the submit button.
    expect(inOrder([w.get('[data-testid=register-code]').element, notice.element, w.findAll('input[type=password]')[0].element])).toBe(true)
  })

  it('a failed resend drops the earlier receipt (only this attempt says where a code went)', async () => {
    vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] })
    api.sendVerifyCode.mockResolvedValueOnce({ countdown: 1 }).mockRejectedValueOnce({ status: 0, code: 'NETWORK' })
    const { w } = await mountRegister({ email_verify_enabled: true })
    await w.get('[data-testid=register-email]').setValue('first@ccyou.local')
    const send = () => w.findAll('button').find((b) => b.text() === '发送验证码')!
    await send().trigger('click')
    await flushPromises()
    expect(w.get('[data-testid=register-code-sent]').text()).toBe('已发送到 first@ccyou.local。')
    vi.advanceTimersByTime(1500)
    await flushPromises()
    await send().trigger('click')
    await flushPromises()
    expect(w.find('[data-testid=register-code-sent]').exists()).toBe(false)
    expect(w.get('[role=alert]').text()).not.toBe('')
    vi.useRealTimers()
  })

  it('a refused invitation code is said under its field (in the page language), not as a page error', async () => {
    api.register.mockRejectedValueOnce({ status: 400, reason: 'INVITATION_CODE_INVALID', message: 'invalid or used invitation code' })
    const { w } = await mountRegister({ invitation_code_enabled: true })
    await fill(w, { invite: 'WRONG' })
    await w.get('form').trigger('submit')
    await flushPromises()
    const err = w.get('[data-testid=register-invite-error]')
    expect(err.text()).toBe('邀请码无效或已被使用。')
    expect(w.get('[data-testid=register-invite]').attributes('aria-invalid')).toBe('true')
    expect(w.get('[data-testid=register-invite]').attributes('aria-describedby')).toBe('register-invite-error')
    // Only that one message: no page-level error above the button.
    expect(w.findAll('[role=alert]')).toHaveLength(1)
    expect(w.text()).not.toContain('invalid or used')
    // Editing the code clears it.
    await w.get('[data-testid=register-invite]').setValue('OTHER')
    expect(w.find('[data-testid=register-invite-error]').exists()).toBe(false)
  })

  it('every INVITATION_CODE_* refusal goes under the field; other refusals stay above the button', async () => {
    for (const [reason, text] of [
      ['INVITATION_CODE_REQUIRED', '本站注册需要邀请码。'],
      ['INVITATION_CODE_USED', '这个邀请码已被使用。']
    ]) {
      api.register.mockRejectedValueOnce({ status: 400, reason, message: 'x' })
      const { w } = await mountRegister({ invitation_code_enabled: true })
      await fill(w, { invite: 'X' })
      await w.get('form').trigger('submit')
      await flushPromises()
      expect(w.get('[data-testid=register-invite-error]').text(), reason).toBe(text)
      w.unmount()
    }
    api.register.mockRejectedValueOnce({ status: 409, reason: 'EMAIL_EXISTS', message: 'x' })
    const { w } = await mountRegister({ invitation_code_enabled: true })
    await fill(w, { invite: 'X' })
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(w.find('[data-testid=register-invite-error]').exists()).toBe(false)
    expect(w.get('[role=alert]').text()).toBe('这个邮箱已注册，请直接登录。')
  })

  it('the code was changed while the submit ran: the refusal of the old code is dropped (not pinned to the new one, not a page error)', async () => {
    const pending = deferred<unknown>()
    api.register.mockReturnValueOnce(pending.promise)
    const { w } = await mountRegister({ invitation_code_enabled: true })
    await fill(w, { invite: 'OLD' })
    await w.get('form').trigger('submit')
    expect(api.register).toHaveBeenCalledWith(expect.objectContaining({ invitation_code: 'OLD', email: 'new@ccyou.local' }))
    await w.get('[data-testid=register-invite]').setValue('NEW')
    pending.reject({ status: 400, reason: 'INVITATION_CODE_INVALID', message: 'x' })
    await flushPromises()
    expect(w.find('[data-testid=register-invite-error]').exists()).toBe(false)
    expect(w.find('[role=alert]').exists()).toBe(false)
  })

  it('no answer or a server failure keeps the unknown-outcome text above the button, even with an invitation reason', async () => {
    for (const err of [{ status: 0, code: 'NETWORK' }, { status: 503, reason: 'INVITATION_CODE_INVALID', message: 'x' }]) {
      api.register.mockRejectedValueOnce(err)
      const { w } = await mountRegister({ invitation_code_enabled: true })
      await fill(w, { invite: 'X' })
      await w.get('form').trigger('submit')
      await flushPromises()
      expect(w.find('[data-testid=register-invite-error]').exists(), JSON.stringify(err)).toBe(false)
      expect(w.get('[role=alert]').text()).toBe('没有收到服务器的确认，账户可能已经注册成功。请先试着登录。')
      w.unmount()
    }
  })
})

describe('after signing up', () => {
  it('lands on the new-key form (defaults filled in, one click to the install command)', async () => {
    api.register.mockResolvedValueOnce(AUTH)
    const { w, router } = await mountRegister()
    await fill(w)
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(router.currentRoute.value.fullPath).toBe('/keys?new=1')
  })

  it('an allowed explicit redirect still wins; an unsafe one or a sign-in page falls back to the new-key form', async () => {
    for (const [redirect, landed] of [
      ['/billing?tab=usdt', '/billing?tab=usdt'],
      ['/keys', '/keys'],
      ['/dashboard', '/dashboard'],
      ['//evil.example/x', '/keys?new=1'],
      ['https://evil.example/', '/keys?new=1'],
      ['/login', '/keys?new=1']
    ]) {
      api.register.mockResolvedValueOnce(AUTH)
      const { w, router } = await mountRegister({}, `/register?redirect=${encodeURIComponent(redirect)}`)
      await fill(w)
      await w.get('form').trigger('submit')
      await flushPromises()
      expect(router.currentRoute.value.fullPath, redirect).toBe(landed)
      w.unmount()
    }
  })
})

describe('Google / GitHub buttons', () => {
  function mountSocial(register: boolean, locale: 'zh' | 'en') {
    setActivePinia(createPinia())
    useAppStore().settings = { google_oauth_enabled: true, github_oauth_enabled: true } as PublicSettings
    i18n.global.locale.value = locale
    return mount(SocialSignIn, { props: { register }, global: { plugins: [i18n] } })
  }

  it('sign-up page: 用 Google 继续 / 用 GitHub 继续; sign-in page unchanged', () => {
    expect(mountSocial(true, 'zh').findAll('a').map((a) => a.text())).toEqual(['用 Google 继续', '用 GitHub 继续'])
    expect(mountSocial(false, 'zh').findAll('a').map((a) => a.text())).toEqual(['使用 Google 登录', '使用 GitHub 登录'])
    expect(mountSocial(true, 'en').findAll('a').map((a) => a.text())).toEqual(['Continue with Google', 'Continue with GitHub'])
  })

  it('the register page passes register mode', async () => {
    const { w } = await mountRegister({ google_oauth_enabled: true })
    expect(w.get('a[data-provider=google]').text()).toBe('用 Google 继续')
  })
})

describe('Google / GitHub sign-up', () => {
  async function finishInvite(redirect: string | undefined) {
    const pinia = createPinia()
    setActivePinia(pinia)
    i18n.global.locale.value = 'zh'
    const pending = 'b'.repeat(64)
    api.exchangeOAuthHandoff.mockResolvedValueOnce({ kind: 'invitation', pending_oauth_token: pending, ...(redirect === undefined ? {} : { redirect }) })
    api.completeOAuthRegistration.mockResolvedValueOnce(AUTH)
    window.history.replaceState(null, '', `/auth/oauth/google/callback#code=${'c'.repeat(64)}`)
    const router = makeRouter()
    await router.push('/auth/oauth/google/callback')
    await router.isReady()
    const w = mount(OAuthCallbackView, { global: { plugins: [pinia, i18n, router] } })
    await flushPromises()
    await w.get('input').setValue('INVITE')
    await w.get('form').trigger('submit')
    await flushPromises()
    // Read before unmounting: the router resets to its start once no app uses it.
    const landed = router.currentRoute.value.fullPath
    w.unmount()
    return landed
  }

  it('lands on the new-key form unless an allowed redirect was carried', async () => {
    expect(await finishInvite(undefined)).toBe('/keys?new=1')
    expect(await finishInvite('/dashboard')).toBe('/dashboard')
    expect(await finishInvite('/billing')).toBe('/billing')
    expect(await finishInvite('//evil.example')).toBe('/keys?new=1')
  })
})
