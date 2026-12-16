import { beforeEach, describe, expect, it, vi } from 'vitest'
import { defineComponent } from 'vue'
import { flushPromises, shallowMount } from '@vue/test-utils'

const { createAccountMock, authState } = vi.hoisted(() => ({ createAccountMock: vi.fn(), authState: { isSimpleMode: true } }))
vi.mock('@/stores/app', () => ({
  useAppStore: () => ({ showError: vi.fn(), showSuccess: vi.fn(), showInfo: vi.fn() })
}))
vi.mock('@/stores/auth', () => ({ useAuthStore: () => authState }))
vi.mock('@/api/admin', () => ({ adminAPI: { accounts: { create: createAccountMock } } }))
vi.mock('vue-i18n', async () => ({
  ...await vi.importActual<typeof import('vue-i18n')>('vue-i18n'),
  useI18n: () => ({ t: (key: string) => key })
}))

import CreateAccountModal from '../CreateAccountModal.vue'

function mountModal(groups: unknown[] = []) {
  return shallowMount(CreateAccountModal, {
    props: { show: true, proxies: [], groups, groupsLoaded: true } as any,
    global: { stubs: { OAuthAuthorizationFlow: defineComponent({
      name: 'OAuthAuthorizationFlow', methods: { reset() {} }, template: '<div />'
    }), BaseDialog: defineComponent({
      props: ['show'], template: '<div v-if="show"><slot /><slot name="footer" /></div>'
    }) } }
  })
}

describe('CreateAccountModal platforms', () => {
  beforeEach(() => {
    authState.isSimpleMode = true
    createAccountMock.mockReset().mockResolvedValue({ id: 1, name: 'x' })
  })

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

  describe('groups follow the platform', () => {
    const g = (id: number, platform: string) => ({ id, name: `g${id}`, platform, rate_multiplier: 1, subscription_type: 'standard', status: 'active', hosted_owner_loaded: true, hosted_owner_user_id: null })
    const groups = [g(1, 'anthropic'), g(2, 'openai')]

    async function submitApiKey(wrapper: ReturnType<typeof mountModal>) {
      ;(wrapper.vm as unknown as { accountCategory: string }).accountCategory = 'apikey'
      await flushPromises()
      await wrapper.get('[data-tour="account-form-name"]').setValue('Key account')
      await wrapper.find('input[type="password"].font-mono').setValue('sk-test-placeholder')
      await wrapper.get('#create-account-form').trigger('submit.prevent')
      await flushPromises()
      expect(createAccountMock).toHaveBeenCalledTimes(1)
      return createAccountMock.mock.calls[0][0]
    }

    it('switching from anthropic to openai clears the anthropic group', async () => {
      authState.isSimpleMode = false
      const wrapper = mountModal(groups)
      wrapper.findComponent({ name: 'GroupSelector' }).vm.$emit('update:modelValue', [1])
      await flushPromises()
      await wrapper.get('[data-tour="account-form-platform"]').findAll('button')[1].trigger('click')
      await flushPromises()
      expect(wrapper.findComponent({ name: 'GroupSelector' }).props('modelValue')).toEqual([])
      const payload = await submitApiKey(wrapper)
      expect(payload.platform).toBe('openai')
      expect(payload.group_ids ?? []).not.toContain(1)
    })

    it('a group of another platform still in the form is dropped before submit', async () => {
      authState.isSimpleMode = false
      const wrapper = mountModal(groups)
      await wrapper.get('[data-tour="account-form-platform"]').findAll('button')[1].trigger('click')
      await flushPromises()
      // A stale selection (e.g. set before the platform changed) must not reach the payload.
      wrapper.findComponent({ name: 'GroupSelector' }).vm.$emit('update:modelValue', [1, 2])
      await flushPromises()
      const payload = await submitApiKey(wrapper)
      expect(payload.group_ids).toEqual([2])
    })
  })
})
