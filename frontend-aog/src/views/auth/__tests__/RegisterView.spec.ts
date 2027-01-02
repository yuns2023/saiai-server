import { beforeEach, describe, expect, it } from 'vitest'
import { mount, RouterLinkStub } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createRouter, createMemoryHistory } from 'vue-router'
import { i18n } from '@/i18n'
import { useAppStore } from '@/stores/app'
import type { PublicSettings } from '@/types'
import RegisterView from '../RegisterView.vue'

const router = createRouter({
  history: createMemoryHistory(),
  routes: [{ path: '/', component: { template: '<div />' } }]
})

function mountRegister(extra: Partial<PublicSettings> = {}) {
  const pinia = createPinia()
  setActivePinia(pinia)
  useAppStore().settings = { registration_enabled: true, ...extra } as PublicSettings
  return mount(RegisterView, {
    global: {
      plugins: [pinia, i18n, router],
      stubs: { RouterLink: RouterLinkStub, TurnstileBox: true, SocialSignIn: true, InviteHint: true }
    }
  })
}

describe('RegisterView', () => {
  beforeEach(() => {
    i18n.global.locale.value = 'en'
  })

  it('shows a Terms agreement line that links to /terms', () => {
    const w = mountRegister()
    const terms = w.findAllComponents(RouterLinkStub).find((l) => l.props('to') === '/terms')
    expect(terms, 'a link to /terms').toBeTruthy()
    expect(w.text()).toContain('By creating an account you agree to the')
  })

  it('under the invitation code: points to the Telegram group only when the link is set', () => {
    const url = 'https://t.me/ccyou'
    const on = mountRegister({ invitation_code_enabled: true, community_url: url })
    const line = on.get('[data-testid=community-register]')
    expect(line.text()).toBe('No invitation code? Ask in our Telegram group.')
    expect(line.get('a').attributes()).toMatchObject({ href: url, target: '_blank', rel: 'noopener noreferrer' })
    // Not inside the invitation <label>, so it is not part of the input's accessible name.
    expect(line.element.closest('label')).toBeNull()
    const input = on.get('input[autocomplete=off][required]')
    expect(input.element.closest('label')!.textContent).not.toContain('Telegram')

    for (const extra of [{ community_url: '' }, { community_url: 'javascript:alert(1)' }, {}]) {
      const off = mountRegister({ invitation_code_enabled: true, ...extra })
      expect(off.find('[data-testid=community-register]').exists()).toBe(false)
      expect(off.text()).not.toContain('Telegram')
      expect(off.findAll('a').some((a) => a.attributes('href')?.startsWith('javascript'))).toBe(false)
    }
    // No invitation code asked for: nothing to say.
    expect(mountRegister({ community_url: url }).find('[data-testid=community-register]').exists()).toBe(false)
  })

  it('waits until blur (or full confirm length) before marking fields invalid, with an inline email error', async () => {
    const w = mountRegister()
    const email = w.get('[data-testid=register-email]')
    const [pw, confirm] = w.findAll('input[type=password]')

    // Typing the first character does not immediately turn the field red.
    await email.setValue('a')
    expect(email.attributes('aria-invalid')).toBeUndefined()
    expect(w.find('[data-testid=register-email-error]').exists()).toBe(false)
    await email.trigger('blur')
    expect(email.attributes('aria-invalid')).toBe('true')
    expect(w.get('[data-testid=register-email-error]').text()).toBe('This email address is not valid.')

    await pw.setValue('1')
    expect(pw.attributes('aria-invalid')).toBeUndefined()
    await pw.trigger('blur')
    expect(pw.attributes('aria-invalid')).toBe('true')

    await pw.setValue('secret1')
    await confirm.setValue('s')
    expect(confirm.attributes('aria-invalid')).toBeUndefined()
    await confirm.setValue('secret2')
    expect(confirm.attributes('aria-invalid')).toBe('true')
  })
})
