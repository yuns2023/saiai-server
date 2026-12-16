import { describe, expect, it, vi, beforeEach } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import BulkEditAccountModal from '../BulkEditAccountModal.vue'
import { adminAPI } from '@/api/admin'

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showError: vi.fn(),
    showSuccess: vi.fn(),
    showInfo: vi.fn()
  })
}))

vi.mock('@/api/admin', () => ({
  adminAPI: {
    accounts: {
      bulkUpdate: vi.fn(),
      // Sentinel only: the retired pre-check must never be called.
      checkMixedChannelRisk: vi.fn()
    }
  }
}))

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string) => key
    })
  }
})

function mountModal(extraProps: Record<string, unknown> = {}) {
  return mount(BulkEditAccountModal, {
    props: {
      show: true,
      accountIds: [1, 2],
      selectedPlatforms: ['anthropic'],
      selectedTypes: ['apikey'],
      proxies: [],
      groups: [],
      ...extraProps
    } as any,
    global: {
      stubs: {
        BaseDialog: { template: '<div><slot /><slot name="footer" /></div>' },
        ConfirmDialog: true,
        Select: true,
        ProxySelector: true,
        GroupSelector: true,
        Icon: true
      }
    }
  })
}

describe('BulkEditAccountModal', () => {
  beforeEach(() => {
    vi.mocked(adminAPI.accounts.bulkUpdate).mockReset()

    vi.mocked(adminAPI.accounts.bulkUpdate).mockResolvedValue({
      success: 2,
      failed: 0,
      results: []
    } as any)
  })

  it('仅勾选模型限制且白名单留空时，应提交空 model_mapping 以支持所有模型', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['anthropic'],
      selectedTypes: ['apikey']
    })

    await wrapper.get('#bulk-edit-model-restriction-enabled').setValue(true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      credentials: {
        model_mapping: {}
      }
    })
  })

  it('changing groups saves directly, without the retired mixed-channel pre-check or risk flag', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['anthropic'],
      selectedTypes: ['oauth']
    })
    await wrapper.get('#bulk-edit-groups-enabled').setValue(true)
    wrapper.findComponent({ name: 'GroupSelector' }).vm.$emit('update:modelValue', [5])
    await flushPromises()
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(vi.mocked(adminAPI.accounts.bulkUpdate).mock.calls[0][1]).toEqual({ group_ids: [5] })
    expect((adminAPI.accounts as unknown as { checkMixedChannelRisk: ReturnType<typeof vi.fn> }).checkMixedChannelRisk).not.toHaveBeenCalled()
  })

  describe('group options', () => {
    const g = (id: number, platform: string) => ({ id, name: `g${id}`, platform, rate_multiplier: 1, subscription_type: 'standard', account_count: 0 })
    const groups = [g(1, 'anthropic'), g(2, 'openai'), g(3, 'gemini'), g(4, 'antigravity')]
    const groupOptionIds = (platforms: string[]) => {
      const wrapper = mount(BulkEditAccountModal, {
        props: { show: true, accountIds: [1, 2], selectedPlatforms: platforms, selectedTypes: ['apikey'], proxies: [], groups } as any,
        global: {
          stubs: {
            BaseDialog: { template: '<div><slot /><slot name="footer" /></div>' },
            ConfirmDialog: true, Select: true, ProxySelector: true, Icon: true, GroupBadge: true
          }
        }
      })
      return {
        wrapper,
        ids: wrapper.findAll('#bulk-edit-groups input[type="checkbox"]').map((c) => (c.element as HTMLInputElement).value)
      }
    }

    it('one selected platform: lists only that platform\'s groups', () => {
      expect(groupOptionIds(['anthropic']).ids).toEqual(['1'])
      expect(groupOptionIds(['openai']).ids).toEqual(['2'])
    })

    it('mixed platforms: keeps the warning and lists only supported-platform groups', () => {
      const { wrapper, ids } = groupOptionIds(['anthropic', 'openai'])
      expect(ids).toEqual(['1', '2'])
      expect(wrapper.text()).toContain('admin.accounts.bulkEdit.mixedPlatformWarning')
    })
  })

  it('批量设置账号模型黑名单时写入 extra', async () => {
    const wrapper = mountModal({
      accountIds: [253],
      selectedPlatforms: ['anthropic'],
      selectedTypes: ['setup-token']
    })

    await wrapper.get('#bulk-edit-blocked-models-enabled').setValue(true)
    await wrapper.get('#bulk-edit-blocked-models').setValue(' Claude-Fable-* \nclaude-fable-*')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([253], {
      extra: {
        blocked_model_patterns: ['claude-fable-*']
      }
    })
  })
})
