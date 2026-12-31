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

describe('Codex UA policy UI (off / normalize / fixed)', () => {
  beforeEach(() => {
    updateAccountMock.mockReset().mockResolvedValue({ id: 42 })
    bulkUpdateMock.mockReset().mockResolvedValue({ success: 2, failed: 0 })
  })

  it('loads legacy normalize flag, switches to fixed preset, and clears keys on off', async () => {
    const wrapper = shallowMount(EditAccountModal, {
      props: { show: false, account: null, proxies: [], groups: [] },
      global: { stubs: { BaseDialog: BaseDialogStub } }
    })
    await wrapper.setProps({
      show: true,
      account: makeOpenAIOAuthAccount({ openai_codex_ua_normalize_enabled: true })
    })
    await flushPromises()

    const modeSelect = wrapper.get('[data-testid="codex-ua-mode-select"]')
    expect((modeSelect.element as HTMLSelectElement).value).toBe('normalize')
    expect(wrapper.find('[data-testid="codex-ua-fixed-preset-select"]').exists()).toBe(false)

    // Submit in normalize mode: migrates to openai_codex_ua_mode and cleans legacy key.
    await wrapper.get('#edit-account-form').trigger('submit.prevent')
    await flushPromises()
    let payload = updateAccountMock.mock.calls[updateAccountMock.mock.calls.length - 1][1]
    expect(payload.extra).toMatchObject({ openai_codex_ua_mode: 'normalize' })
    expect(payload.extra).not.toHaveProperty('openai_codex_ua_normalize_enabled')
    expect(payload.extra).not.toHaveProperty('openai_codex_ua_fixed_preset')

    // Switch to fixed mode and pick macos preset.
    await modeSelect.setValue('fixed')
    const presetSelect = wrapper.get('[data-testid="codex-ua-fixed-preset-select"]')
    expect((presetSelect.element as HTMLSelectElement).value).toBe('linux')
    await presetSelect.setValue('macos')
    await wrapper.get('#edit-account-form').trigger('submit.prevent')
    await flushPromises()
    payload = updateAccountMock.mock.calls[updateAccountMock.mock.calls.length - 1][1]
    expect(payload.extra).toMatchObject({
      openai_codex_ua_mode: 'fixed',
      openai_codex_ua_fixed_preset: 'macos'
    })

    // Turn off and submit: all UA policy keys are omitted.
    await modeSelect.setValue('off')
    expect(wrapper.find('[data-testid="codex-ua-fixed-preset-select"]').exists()).toBe(false)
    await wrapper.get('#edit-account-form').trigger('submit.prevent')
    await flushPromises()
    payload = updateAccountMock.mock.calls[updateAccountMock.mock.calls.length - 1][1]
    expect(payload.extra).not.toHaveProperty('openai_codex_ua_mode')
    expect(payload.extra).not.toHaveProperty('openai_codex_ua_fixed_preset')
    expect(payload.extra).not.toHaveProperty('openai_codex_ua_normalize_enabled')
    wrapper.unmount()
  })

  it('hides policy selector for non-OpenAI-OAuth accounts', async () => {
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
    expect(wrapper.find('[data-testid="codex-ua-mode-select"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('supports bulk editing fixed preset, normalize, and explicit off reset', async () => {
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

    await wrapper.get('[data-testid="bulk-edit-codex-ua-policy-checkbox"]').setValue(true)
    await wrapper.get('[data-testid="bulk-edit-codex-ua-mode-select"]').setValue('fixed')
    await wrapper.get('[data-testid="bulk-edit-codex-ua-fixed-preset-select"]').setValue('windows')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(bulkUpdateMock).toHaveBeenLastCalledWith(
      [1, 2],
      expect.objectContaining({
        extra: {
          openai_codex_ua_mode: 'fixed',
          openai_codex_ua_fixed_preset: 'windows'
        }
      })
    )

    await wrapper.get('[data-testid="bulk-edit-codex-ua-mode-select"]').setValue('normalize')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(bulkUpdateMock).toHaveBeenLastCalledWith(
      [1, 2],
      expect.objectContaining({
        extra: { openai_codex_ua_mode: 'normalize' }
      })
    )

    await wrapper.get('[data-testid="bulk-edit-codex-ua-mode-select"]').setValue('off')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(bulkUpdateMock).toHaveBeenLastCalledWith(
      [1, 2],
      expect.objectContaining({
        extra: { openai_codex_ua_mode: 'off' }
      })
    )
    wrapper.unmount()
  })
})
