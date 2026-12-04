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

function mountRegister() {
  const pinia = createPinia()
  setActivePinia(pinia)
  useAppStore().settings = { registration_enabled: true } as PublicSettings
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
})
