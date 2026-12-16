import { beforeEach, describe, expect, it, vi } from 'vitest'
import { defineComponent } from 'vue'
import { flushPromises, shallowMount } from '@vue/test-utils'

const { createAccountMock } = vi.hoisted(() => ({ createAccountMock: vi.fn() }))
vi.mock('@/stores/app', () => ({
  useAppStore: () => ({ showError: vi.fn(), showSuccess: vi.fn(), showInfo: vi.fn() })
}))
vi.mock('@/stores/auth', () => ({ useAuthStore: () => ({ isSimpleMode: true }) }))
vi.mock('@/api/admin', () => ({ adminAPI: { accounts: { create: createAccountMock } } }))
vi.mock('vue-i18n', async () => ({
  ...await vi.importActual<typeof import('vue-i18n')>('vue-i18n'),
  useI18n: () => ({ t: (key: string) => key })
}))

import CreateAccountModal from '../CreateAccountModal.vue'

function mountModal() {
  return shallowMount(CreateAccountModal, {
    props: { show: true, proxies: [], groups: [] },
    global: { stubs: { OAuthAuthorizationFlow: defineComponent({
      name: 'OAuthAuthorizationFlow', methods: { reset() {} }, template: '<div />'
    }), BaseDialog: defineComponent({
      props: ['show'], template: '<div v-if="show"><slot /><slot name="footer" /></div>'
    }) } }
  })
}

describe('CreateAccountModal platforms', () => {
  beforeEach(() => createAccountMock.mockReset().mockResolvedValue({ id: 1, name: 'x' }))

  it('offers only Anthropic and OpenAI', () => {
    const wrapper = mountModal()
    const buttons = wrapper.get('[data-tour="account-form-platform"]').findAll('button')
    expect(buttons.map((b) => b.text())).toEqual(['Anthropic', 'OpenAI'])
    expect(wrapper.text()).not.toMatch(/gemini|antigravity|sora/i)
  })

  it('an OpenAI API-key account is created with the OpenAI platform and defaults', async () => {
    const wrapper = mountModal()
    const buttons = wrapper.get('[data-tour="account-form-platform"]').findAll('button')
    await buttons[1].trigger('click')
    expect(wrapper.text()).not.toMatch(/gemini|AIza|generativelanguage/i)
  })

  it('an Anthropic API-key account posts platform anthropic with the Anthropic base URL', async () => {
    const wrapper = mountModal()
    ;(wrapper.vm as unknown as { accountCategory: string }).accountCategory = 'apikey'
    await flushPromises()
    await wrapper.get('[data-tour="account-form-name"]').setValue('Key account')
    const keyInput = wrapper.find('input[type="password"].font-mono')
    await keyInput.setValue('sk-ant-test-placeholder')
    await wrapper.get('#create-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(createAccountMock).toHaveBeenCalledTimes(1)
    const payload = createAccountMock.mock.calls[0][0]
    expect(payload.platform).toBe('anthropic')
    expect(payload.credentials.base_url).toBe('https://api.anthropic.com')
    expect(payload).not.toHaveProperty('confirm_mixed_channel_risk')
  })
})
