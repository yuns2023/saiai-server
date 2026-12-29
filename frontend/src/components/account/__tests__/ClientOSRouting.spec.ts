import { beforeEach, describe, expect, it, vi } from 'vitest'
import { defineComponent } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'

const { updateAccountMock, bulkUpdateMock, showErrorMock } = vi.hoisted(() => ({
  updateAccountMock: vi.fn(),
  bulkUpdateMock: vi.fn(),
  showErrorMock: vi.fn()
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({ showError: showErrorMock, showSuccess: vi.fn(), showInfo: vi.fn() })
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
import AccountClientOSRoutingBadge from '../AccountClientOSRoutingBadge.vue'

const BaseDialogStub = defineComponent({
  props: ['show'],
  template: '<div v-if="show"><slot /><slot name="footer" /></div>'
})

function makeAccount(platform: 'anthropic' | 'openai', type: string, extra: Record<string, unknown> = {}) {
  return {
    id: 77,
    name: `${platform}-${type}`,
    platform,
    type,
    status: 'active',
    concurrency: 5,
    priority: 1,
    rate_multiplier: 1,
    credentials: {},
    extra,
    group_ids: []
  } as any
}

describe('Client OS routing UI', () => {
  beforeEach(() => {
    updateAccountMock.mockReset().mockResolvedValue({ id: 77 })
    bulkUpdateMock.mockReset().mockResolvedValue({ success: 2, failed: 0 })
    showErrorMock.mockReset()
  })

  it('edits Anthropic OAuth client OS routing and deletes keys when set back to off', async () => {
    const wrapper = mount(EditAccountModal, {
      props: { show: false, account: null, proxies: [], groups: [] },
      global: {
        stubs: {
          BaseDialog: BaseDialogStub,
          Select: true,
          Icon: true,
          ProxySelector: true,
          GroupSelector: true,
          ModelWhitelistSelector: true,
          QuotaLimitCard: true,
          CarpoolUserSelector: true,
          CarpoolAPIKeySelector: true,
          AccountDenyListSection: true
        }
      }
    })
    await wrapper.setProps({
      show: true,
      account: makeAccount('anthropic', 'oauth', {
        client_os_routing_mode: 'prefer',
        client_os_routing_targets: ['windows']
      })
    })
    await flushPromises()

    const select = wrapper.get('[data-testid="client-os-routing-mode-select"]')
    expect((select.element as HTMLSelectElement).value).toBe('prefer')

    await select.setValue('strict')
    await wrapper.get('[data-testid="client-os-routing-target-macos"]').trigger('change')
    await wrapper.get('#edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(updateAccountMock).toHaveBeenLastCalledWith(
      77,
      expect.objectContaining({
        extra: expect.objectContaining({
          client_os_routing_mode: 'strict',
          client_os_routing_targets: ['windows', 'macos']
        })
      })
    )

    await select.setValue('off')
    await wrapper.get('#edit-account-form').trigger('submit.prevent')
    await flushPromises()
    const lastPayload = updateAccountMock.mock.calls[updateAccountMock.mock.calls.length - 1][1]
    expect(lastPayload.extra).not.toHaveProperty('client_os_routing_mode')
    expect(lastPayload.extra).not.toHaveProperty('client_os_routing_targets')
    wrapper.unmount()
  })

  it('blocks saving when prefer/strict has no OS targets selected', async () => {
    const wrapper = mount(EditAccountModal, {
      props: { show: false, account: null, proxies: [], groups: [] },
      global: {
        stubs: {
          BaseDialog: BaseDialogStub,
          Select: true,
          Icon: true,
          ProxySelector: true,
          GroupSelector: true,
          ModelWhitelistSelector: true,
          QuotaLimitCard: true,
          CarpoolUserSelector: true,
          CarpoolAPIKeySelector: true,
          AccountDenyListSection: true
        }
      }
    })
    await wrapper.setProps({
      show: true,
      account: makeAccount('openai', 'oauth', {})
    })
    await flushPromises()

    await wrapper.get('[data-testid="client-os-routing-mode-select"]').setValue('strict')
    await wrapper.get('#edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(showErrorMock).toHaveBeenCalledWith('admin.accounts.clientOSRouting.targetsRequired')
    expect(updateAccountMock).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('bulk edits client OS routing for OpenAI OAuth accounts', async () => {
    const wrapper = mount(BulkEditAccountModal, {
      props: {
        show: true,
        accountIds: [1, 2],
        selectedPlatforms: ['openai'],
        selectedTypes: ['oauth'],
        proxies: [],
        groups: []
      },
      global: {
        stubs: {
          BaseDialog: BaseDialogStub,
          Select: true,
          Icon: true,
          ProxySelector: true,
          GroupSelector: true,
          ModelWhitelistSelector: true
        }
      }
    })
    await flushPromises()

    await wrapper.get('[data-testid="bulk-edit-client-os-routing-checkbox"]').setValue(true)
    await wrapper.get('[data-testid="client-os-routing-mode-select"]').setValue('prefer')
    await wrapper.get('[data-testid="client-os-routing-target-linux"]').trigger('change')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(bulkUpdateMock).toHaveBeenCalledWith(
      [1, 2],
      expect.objectContaining({
        extra: expect.objectContaining({
          client_os_routing_mode: 'prefer',
          client_os_routing_targets: ['linux']
        })
      })
    )

    await wrapper.get('[data-testid="client-os-routing-mode-select"]').setValue('off')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(bulkUpdateMock).toHaveBeenLastCalledWith(
      [1, 2],
      expect.objectContaining({
        extra: expect.objectContaining({
          client_os_routing_mode: 'off'
        })
      })
    )
    wrapper.unmount()
  })

  it('renders AccountClientOSRoutingBadge only when active', () => {
    const active = mount(AccountClientOSRoutingBadge, {
      props: {
        account: {
          client_os_routing_mode: 'strict',
          client_os_routing_targets: ['windows', 'linux']
        }
      }
    })
    expect(active.find('[data-testid="account-client-os-routing-badge"]').exists()).toBe(true)
    active.unmount()

    const inactive = mount(AccountClientOSRoutingBadge, {
      props: {
        account: {
          client_os_routing_mode: 'off',
          client_os_routing_targets: []
        }
      }
    })
    expect(inactive.find('[data-testid="account-client-os-routing-badge"]').exists()).toBe(false)
    inactive.unmount()
  })
})
