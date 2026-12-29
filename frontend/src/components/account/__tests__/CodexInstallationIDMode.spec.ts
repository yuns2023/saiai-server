import { beforeEach, describe, expect, it, vi } from 'vitest'
import { defineComponent } from 'vue'
import { flushPromises, shallowMount } from '@vue/test-utils'

const { updateAccountMock, bulkUpdateMock } = vi.hoisted(() => ({
  updateAccountMock: vi.fn(),
  bulkUpdateMock: vi.fn()
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({ showError: vi.fn(), showSuccess: vi.fn(), showInfo: vi.fn() })
}))
vi.mock('@/stores/auth', () => ({ useAuthStore: () => ({ isSimpleMode: true }) }))
vi.mock('@/api/admin', () => ({
  adminAPI: {
    accounts: {
      update: updateAccountMock,
      bulkUpdate: bulkUpdateMock
    }
  }
}))
vi.mock('vue-i18n', async () => ({
  ...(await vi.importActual<typeof import('vue-i18n')>('vue-i18n')),
  useI18n: () => ({ t: (key: string) => key })
}))

import EditAccountModal from '../EditAccountModal.vue'
import BulkEditAccountModal from '../BulkEditAccountModal.vue'

const BaseDialogStub = defineComponent({
  props: ['show'],
  template: '<div v-if="show"><slot /><slot name="footer" /></div>'
})

function makeOpenAIOAuthAccount(extra: Record<string, unknown> = {}) {
  return {
    id: 42,
    name: 'openai-oauth-1',
    platform: 'openai',
    type: 'oauth',
    status: 'active',
    concurrency: 10,
    priority: 1,
    rate_multiplier: 1,
    credentials: {},
    extra,
    group_ids: []
  } as any
}

describe('Codex installation ID mode UI', () => {
  beforeEach(() => {
    updateAccountMock.mockReset().mockResolvedValue({ id: 42 })
    bulkUpdateMock.mockReset().mockResolvedValue({ success: 2, failed: 0 })
  })

  it('shows mode selector for OpenAI OAuth, persists platform, and deletes key on passthrough', async () => {
    const wrapper = shallowMount(EditAccountModal, {
      props: { show: false, account: null, proxies: [], groups: [] },
      global: { stubs: { BaseDialog: BaseDialogStub } }
    })
    await wrapper.setProps({
      show: true,
      account: makeOpenAIOAuthAccount({ openai_codex_installation_id_mode: 'device' })
    })
    await flushPromises()

    const select = wrapper.get('[data-testid="codex-installation-id-mode-select"]')
    expect((select.element as HTMLSelectElement).value).toBe('device')

    await select.setValue('platform')
    await wrapper.get('#edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(updateAccountMock).toHaveBeenLastCalledWith(
      42,
      expect.objectContaining({
        extra: expect.objectContaining({ openai_codex_installation_id_mode: 'platform' })
      })
    )

    await select.setValue('passthrough')
    await wrapper.get('#edit-account-form').trigger('submit.prevent')
    await flushPromises()
    const payload = updateAccountMock.mock.calls[updateAccountMock.mock.calls.length - 1][1]
    expect(payload.extra).not.toHaveProperty('openai_codex_installation_id_mode')
    wrapper.unmount()
  })

  it('hides mode selector for non-OpenAI-OAuth accounts', async () => {
    const wrapper = shallowMount(EditAccountModal, {
      props: {
        show: true,
        account: { ...makeOpenAIOAuthAccount(), platform: 'anthropic' },
        proxies: [],
        groups: []
      },
      global: { stubs: { BaseDialog: BaseDialogStub } }
    })
    await flushPromises()
    expect(wrapper.find('[data-testid="codex-installation-id-mode-select"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('supports bulk editing OpenAI OAuth accounts including explicit passthrough reset', async () => {
    const wrapper = shallowMount(BulkEditAccountModal, {
      props: {
        show: true,
        accountIds: [1, 2],
        selectedPlatforms: ['openai'],
        selectedTypes: ['oauth'],
        proxies: [],
        groups: []
      },
      global: { stubs: { BaseDialog: BaseDialogStub } }
    })
    await wrapper.get('[data-testid="bulk-edit-codex-installation-id-checkbox"]').setValue(true)
    await wrapper.get('[data-testid="bulk-edit-codex-installation-id-select"]').setValue('passthrough')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(bulkUpdateMock).toHaveBeenCalledWith(
      [1, 2],
      expect.objectContaining({
        extra: { openai_codex_installation_id_mode: 'passthrough' }
      })
    )
    wrapper.unmount()
  })
})
