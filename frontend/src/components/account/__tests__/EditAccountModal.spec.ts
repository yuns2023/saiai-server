import { describe, expect, it, vi } from 'vitest'
import { antigravityPlatformEnabled } from '@/utils/platforms'
import { defineComponent } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'

const { updateAccountMock, checkMixedChannelRiskMock, listClaudeCarpoolDevicesMock } = vi.hoisted(() => ({
  updateAccountMock: vi.fn(),
  // Sentinel only: the retired pre-check must never be called.
  checkMixedChannelRiskMock: vi.fn(),
  listClaudeCarpoolDevicesMock: vi.fn()
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showError: vi.fn(),
    showSuccess: vi.fn(),
    showInfo: vi.fn()
  })
}))

vi.mock('@/stores/auth', () => ({
  useAuthStore: () => ({
    isSimpleMode: true
  })
}))

vi.mock('@/api/admin', () => ({
  adminAPI: {
    accounts: {
      update: updateAccountMock,
      checkMixedChannelRisk: checkMixedChannelRiskMock,
      listClaudeCarpoolDevices: listClaudeCarpoolDevicesMock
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

import EditAccountModal from '../EditAccountModal.vue'

const BaseDialogStub = defineComponent({
  name: 'BaseDialog',
  props: {
    show: {
      type: Boolean,
      default: false
    }
  },
  template: '<div v-if="show"><slot /><slot name="footer" /></div>'
})

const ModelWhitelistSelectorStub = defineComponent({
  name: 'ModelWhitelistSelector',
  props: {
    modelValue: {
      type: Array,
      default: () => []
    }
  },
  emits: ['update:modelValue'],
  template: `
    <div>
      <button
        type="button"
        data-testid="rewrite-to-snapshot"
        @click="$emit('update:modelValue', ['gpt-5.2-2025-12-11'])"
      >
        rewrite
      </button>
      <span data-testid="model-whitelist-value">
        {{ Array.isArray(modelValue) ? modelValue.join(',') : '' }}
      </span>
    </div>
  `
})

function buildAccount() {
  return {
    id: 1,
    name: 'Anthropic Key',
    notes: '',
    platform: 'anthropic',
    type: 'apikey',
    credentials: {
      api_key: 'sk-ant-test',
      base_url: 'https://api.anthropic.com',
      model_mapping: {
        'claude-sonnet-4-5': 'claude-sonnet-4-5'
      }
    },
    extra: {},
    proxy_id: null,
    concurrency: 1,
    priority: 1,
    rate_multiplier: 1,
    status: 'active',
    group_ids: [],
    expires_at: null,
    auto_pause_on_expired: false
  } as any
}

function mountModal(account = buildAccount()) {
  return mount(EditAccountModal, {
    props: {
      show: true,
      account,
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
        ModelWhitelistSelector: ModelWhitelistSelectorStub
      }
    }
  })
}

describe('EditAccountModal', () => {
  it('reopening the same account rehydrates the model whitelist from props', async () => {
    const account = buildAccount()
    updateAccountMock.mockReset()
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)

    expect(wrapper.get('[data-testid="model-whitelist-value"]').text()).toBe('claude-sonnet-4-5')

    await wrapper.get('[data-testid="rewrite-to-snapshot"]').trigger('click')
    expect(wrapper.get('[data-testid="model-whitelist-value"]').text()).toBe('gpt-5.2-2025-12-11')

    await wrapper.setProps({ show: false })
    await wrapper.setProps({ show: true })

    expect(wrapper.get('[data-testid="model-whitelist-value"]').text()).toBe('claude-sonnet-4-5')

    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.credentials?.model_mapping).toEqual({
      'claude-sonnet-4-5': 'claude-sonnet-4-5'
    })
  })

  it('saves without the retired mixed-channel pre-check or its risk flag', async () => {
    const account = { ...buildAccount(), group_ids: [3] }
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    // Even if an old server still answered the pre-check with a risk, the UI never asks it.
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: true })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(checkMixedChannelRiskMock).not.toHaveBeenCalled()
    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]).not.toHaveProperty('confirm_mixed_channel_risk')
    expect(wrapper.emitted('updated')).toHaveLength(1)
  })

  it('saves only the admin bindings of a listed account, never its market listing group', async () => {
    updateAccountMock.mockReset()
    const account = {
      ...buildAccount(),
      group_ids: [3],
      groups: [{ id: 3, name: 'admin group', platform: 'anthropic' }],
      market_listing: { group_id: 7, status: 'listed', ask_rate: '0.04' }
    } as any
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    const payload = updateAccountMock.mock.calls[0]?.[1]
    expect(payload?.group_ids).toEqual([3])
    expect(payload).not.toHaveProperty('market_listing')
  })

  function buildOpenAIOAuthAccount(extra: Record<string, unknown>) {
    return {
      ...buildAccount(),
      name: 'OpenAI OAuth',
      platform: 'openai',
      type: 'oauth',
      credentials: { access_token: 'at', refresh_token: 'rt' },
      extra
    } as any
  }

  it('saves an OpenAI OAuth account without WS settings as passthrough', async () => {
    updateAccountMock.mockReset()
    const account = buildOpenAIOAuthAccount({})
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra).toMatchObject({
      openai_oauth_responses_websockets_v2_mode: 'passthrough',
      openai_oauth_responses_websockets_v2_enabled: true
    })
  })

  it('keeps an explicitly disabled OpenAI OAuth WS mode off', async () => {
    updateAccountMock.mockReset()
    const account = buildOpenAIOAuthAccount({
      openai_oauth_responses_websockets_v2_mode: 'off',
      openai_oauth_responses_websockets_v2_enabled: false
    })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock.mock.calls[0]?.[1]?.extra).toMatchObject({
      openai_oauth_responses_websockets_v2_mode: 'off',
      openai_oauth_responses_websockets_v2_enabled: false
    })
  })

  it.each([
    'openai_oauth_responses_websockets_v2_enabled',
    'responses_websockets_v2_enabled',
    'openai_ws_enabled'
  ])('keeps OpenAI OAuth WS off when only %s is false', async (key) => {
    updateAccountMock.mockReset()
    const account = buildOpenAIOAuthAccount({ [key]: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock.mock.calls[0]?.[1]?.extra).toMatchObject({
      openai_oauth_responses_websockets_v2_mode: 'off',
      openai_oauth_responses_websockets_v2_enabled: false
    })
  })

  it('shows the most recent user and Key on recorded and overflow carpool devices', async () => {
    const account = { ...buildAccount(), type: 'oauth', credentials: {}, extra: { claude_oauth_mode: 'carpool' }, claude_oauth_mode: 'carpool' } as any
    listClaudeCarpoolDevicesMock.mockResolvedValue({
      unlimited_devices: false, recorded_limit: 5, recorded_count: 1, overflow_count: 1,
      recorded_items: [{ device_key: 'recorded', original_device_id: 'original', public_device_id: 'public', created_at: 100, last_seen_at: 200,
        last_owner: { user_id: 1, username: 'alice', email: 'alice@example.com', api_key_id: 2, api_key_name: 'work laptop' } }],
      overflow_items: [{ device_key: 'overflow', original_device_id: 'other', first_rejected_at: 100, last_rejected_at: 200, reject_count: 1,
        last_owner: { user_id: 3, email: 'bob@example.com', api_key_id: 4, api_key_name: 'home desktop' } }]
    })
    const wrapper = mountModal(account)
    await flushPromises()
    expect(wrapper.text()).toContain('alice (#1)')
    expect(wrapper.text()).toContain('work laptop (#2)')
    expect(wrapper.text()).toContain('bob@example.com (#3)')
    expect(wrapper.text()).toContain('home desktop (#4)')
    wrapper.unmount()
  })

  it('round-trips the carpool key allowlist as key IDs', async () => {
    const account = {
      ...buildAccount(),
      type: 'oauth',
      credentials: { access_token: 'test-token' },
      extra: { claude_oauth_mode: 'carpool', claude_oauth_carpool_users_only: true },
      claude_oauth_mode: 'carpool',
      carpool_user_ids: [7],
      carpool_api_keys: [{ id: 30, user_id: 8, name: 'team-a' }, { id: 31, user_id: 8, name: 'team-b' }]
    } as any

    updateAccountMock.mockReset()
    listClaudeCarpoolDevicesMock.mockReset()
    updateAccountMock.mockResolvedValue(account)
    listClaudeCarpoolDevicesMock.mockResolvedValue({ unlimited_devices: false, recorded_limit: 5, recorded_count: 0, overflow_count: 0, recorded_items: [], overflow_items: [] })

    const wrapper = mountModal(account)
    await flushPromises()

    const chips = wrapper.findAll('[data-testid="carpool-key-chip"]')
    expect(chips).toHaveLength(2)
    await chips[1].get('button').trigger('click')

    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    const payload = updateAccountMock.mock.calls[0]?.[1]
    expect(payload.carpool_user_ids).toEqual([7])
    expect(payload.carpool_api_key_ids).toEqual([30])
    expect(payload.extra).toMatchObject({ claude_oauth_carpool_users_only: true })
  })

  it('persists unlimited carpool devices and hides the bounded registry', async () => {
    const account = {
      ...buildAccount(),
      type: 'oauth',
      credentials: { access_token: 'test-token' },
      extra: {
        claude_oauth_mode: 'carpool',
        claude_oauth_carpool_device_limit: 5
      },
      claude_oauth_mode: 'carpool',
      claude_oauth_carpool_device_limit: 5,
      claude_oauth_carpool_unlimited_devices: false
    } as any

    updateAccountMock.mockReset()
    listClaudeCarpoolDevicesMock.mockReset()
    updateAccountMock.mockResolvedValue(account)
    listClaudeCarpoolDevicesMock.mockResolvedValue({
      unlimited_devices: false,
      recorded_limit: 5,
      recorded_count: 0,
      overflow_count: 0,
      recorded_items: [],
      overflow_items: []
    })

    const wrapper = mountModal(account)
    await flushPromises()

    const unlimitedToggle = wrapper.get('[data-testid="carpool-unlimited-devices"]')
    expect((unlimitedToggle.element as HTMLInputElement).checked).toBe(false)
    expect(wrapper.find('[data-testid="claude-oauth-current-limit"]').exists()).toBe(true)

    await unlimitedToggle.setValue(true)
    await flushPromises()

    expect(wrapper.find('[data-testid="claude-oauth-current-limit"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="carpool-auto-expand"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="carpool-unlimited-summary"]').exists()).toBe(true)

    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra).toMatchObject({
      claude_oauth_mode: 'carpool',
      claude_oauth_carpool_device_limit: 5,
      claude_oauth_carpool_unlimited_devices: true
    })
  })

  it('persists periodic carpool admission budgets', async () => {
    const account = {
      ...buildAccount(),
      type: 'oauth',
      credentials: { access_token: 'test-token' },
      extra: {
        claude_oauth_mode: 'carpool',
        claude_oauth_carpool_device_limit: 20,
        claude_oauth_carpool_auto_expand_enabled: false,
        claude_oauth_carpool_auto_maintenance_target: 24
      },
      claude_oauth_mode: 'carpool',
      claude_oauth_carpool_device_limit: 20,
      claude_oauth_carpool_unlimited_devices: false,
      claude_oauth_carpool_auto_expand_enabled: false,
      claude_oauth_carpool_auto_maintenance_target: 24
    } as any

    updateAccountMock.mockReset()
    listClaudeCarpoolDevicesMock.mockReset()
    updateAccountMock.mockResolvedValue(account)
    listClaudeCarpoolDevicesMock.mockResolvedValue({
      unlimited_devices: false,
      recorded_limit: 20,
      recorded_count: 20,
      overflow_count: 0,
      recorded_items: [],
      overflow_items: []
    })

    const wrapper = mountModal(account)
    await flushPromises()

    const autoExpandToggle = wrapper.get('[data-testid="carpool-auto-expand"]')
    expect((autoExpandToggle.element as HTMLInputElement).checked).toBe(false)
    expect(wrapper.find('[data-testid="carpool-maintenance-interval"]').exists()).toBe(false)
    await autoExpandToggle.setValue(true)
    const targetInput = wrapper.get('[data-testid="carpool-maintenance-interval"]')
    expect((targetInput.element as HTMLInputElement).value).toBe('24')
    await targetInput.setValue(6)
    await wrapper.get('[data-testid="carpool-admissions-per-cycle"]').setValue(2)
    expect(wrapper.get('[data-testid="carpool-next-maintenance"]').text()).toContain('保存后约一分钟内进行首轮调整')

    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra).toMatchObject({
      claude_oauth_mode: 'carpool',
      claude_oauth_carpool_device_limit: 20,
      claude_oauth_carpool_auto_expand_enabled: true,
      claude_oauth_carpool_maintenance_interval_hours: 6,
      claude_oauth_carpool_maintenance_admissions_per_cycle: 2,
      claude_oauth_carpool_maintenance_evict_idle_hours: 24
    })
  })

  it('defaults cycle admissions to zero and saves unlimited without converting it to one', async () => {
    updateAccountMock.mockReset()
    const account = {
      ...buildAccount(), type: 'oauth', credentials: { access_token: 'test-token' },
      extra: { claude_oauth_mode: 'carpool', claude_oauth_carpool_auto_expand_enabled: true }
    } as any
    updateAccountMock.mockResolvedValue(account)
    listClaudeCarpoolDevicesMock.mockResolvedValue({
      unlimited_devices: false, recorded_limit: 9, recorded_count: 8, overflow_count: 0,
      recorded_items: [], overflow_items: [], maintenance_enabled: true, admissions_remaining: -1
    })
    const wrapper = mountModal(account)
    await flushPromises()
    const input = wrapper.get('[data-testid="carpool-admissions-per-cycle"]')
    expect((input.element as HTMLInputElement).value).toBe('0')
    expect(input.attributes('min')).toBe('0')
    expect(wrapper.get('[data-testid="carpool-admissions-remaining"]').text()).toContain('不限')
    await input.setValue(0)
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra.claude_oauth_carpool_maintenance_admissions_per_cycle).toBe(0)
  })

  it('loads the idle-eviction threshold with a 24-hour default and saves an explicit zero', async () => {
    updateAccountMock.mockReset()
    const account = {
      ...buildAccount(), type: 'oauth', credentials: { access_token: 'test-token' },
      extra: { claude_oauth_mode: 'carpool', claude_oauth_carpool_auto_expand_enabled: true }
    } as any
    updateAccountMock.mockResolvedValue(account)
    listClaudeCarpoolDevicesMock.mockResolvedValue({
      unlimited_devices: false, recorded_limit: 9, recorded_count: 8, overflow_count: 0,
      recorded_items: [], overflow_items: [], maintenance_enabled: true, admissions_remaining: 1
    })
    const wrapper = mountModal(account)
    await flushPromises()
    const input = wrapper.get('[data-testid="carpool-evict-idle-hours"]')
    expect((input.element as HTMLInputElement).value).toBe('24')
    await input.setValue(0)
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra.claude_oauth_carpool_maintenance_evict_idle_hours).toBe(0)
  })

  it('shows remaining cycle admissions and the next adjustment time when viewing devices', async () => {
    const account = {
      ...buildAccount(), type: 'oauth', credentials: { access_token: 'test-token' },
      claude_oauth_mode: 'carpool', claude_oauth_carpool_device_limit: 10,
      extra: { claude_oauth_mode: 'carpool', claude_oauth_carpool_auto_expand_enabled: true }
    } as any
    listClaudeCarpoolDevicesMock.mockResolvedValue({
      unlimited_devices: false, recorded_limit: 10, recorded_count: 0, overflow_count: 0,
      recorded_items: [], overflow_items: [], maintenance_enabled: true,
      admissions_remaining: 2, next_maintenance_at: '2026-10-20T16:30:00Z'
    })
    const wrapper = mountModal(account)
    await flushPromises()
    expect(wrapper.get('[data-testid="carpool-admissions-remaining"]').text()).toBe('2')
    expect(wrapper.get('[data-testid="carpool-cycle-next-at"]').text()).toBe(new Date('2026-10-20T16:30:00Z').toLocaleString())
  })

  it('removes a stale account UUID from setup-token single-device accounts', async () => {
    const account = {
      ...buildAccount(),
      type: 'setup-token',
      credentials: { access_token: 'test-token' },
      extra: {
        account_uuid: 'stale-account-uuid',
        claude_oauth_mode: 'single_device',
        claude_oauth_fixed_device_id: 'fixed-device-id'
      },
      claude_oauth_mode: 'single_device'
    } as any

    updateAccountMock.mockReset()
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)
    await flushPromises()

    const accountUUIDInput = wrapper.get('[data-testid="claude-oauth-fixed-account-uuid"]')
    expect((accountUUIDInput.element as HTMLInputElement).disabled).toBe(true)
    expect((accountUUIDInput.element as HTMLInputElement).value).toBe('stale-account-uuid')

    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra).not.toHaveProperty('account_uuid')
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra).toMatchObject({
      claude_oauth_mode: 'single_device',
      claude_oauth_fixed_device_id: 'fixed-device-id'
    })
  })

  it('keeps legacy fixed headers enabled and saves separate incoming device controls', async () => {
    const account = {
      ...buildAccount(),
      type: 'setup-token',
      credentials: { access_token: 'test-token' },
      extra: {
        claude_oauth_mode: 'single_device',
        claude_oauth_fixed_device_id: 'fixed-device-id',
        claude_oauth_fixed_headers_enabled: true,
        claude_oauth_fixed_headers_text: 'X-Stainless-Lang: js'
      },
      claude_oauth_mode: 'single_device'
    } as any
    updateAccountMock.mockReset()
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)
    await flushPromises()
    const fixedToggle = wrapper.get('[data-testid="single-device-fixed-headers-enabled"]')
    expect((fixedToggle.element as HTMLInputElement).checked).toBe(true)
    await fixedToggle.setValue(false)
    await wrapper.get('[data-testid="single-device-admission-enabled"]').setValue(true)
    await wrapper.get('[data-testid="single-device-admission-auto-expand"]').setValue(true)
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra).toMatchObject({
      claude_oauth_fixed_headers_enabled: false,
      claude_oauth_fixed_headers_saved_text: 'X-Stainless-Lang: js',
      claude_oauth_single_device_admission_enabled: true,
      claude_oauth_single_device_admission_limit: 5,
      claude_oauth_single_device_admission_auto_expand_enabled: true,
      claude_oauth_single_device_admission_target: 16
    })
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra).not.toHaveProperty('claude_oauth_fixed_headers_text')
  })

  it('persists an account model denylist for a setup-token account', async () => {
    const account = {
      ...buildAccount(),
      id: 253,
      type: 'setup-token',
      credentials: { access_token: 'test-token' },
      extra: {
        claude_oauth_mode: 'carpool',
        blocked_model_patterns: ['claude-fable-*']
      },
      claude_oauth_mode: 'carpool'
    } as any

    updateAccountMock.mockReset()
    listClaudeCarpoolDevicesMock.mockReset()
    updateAccountMock.mockResolvedValue(account)
    listClaudeCarpoolDevicesMock.mockResolvedValue({
      unlimited_devices: false,
      recorded_limit: 5,
      recorded_count: 0,
      overflow_count: 0,
      recorded_items: [],
      overflow_items: []
    })

    const wrapper = mountModal(account)
    await flushPromises()

    const denylist = wrapper.get('[data-testid="account-blocked-model-patterns"]')
    expect((denylist.element as HTMLTextAreaElement).value).toBe('claude-fable-*')
    await denylist.setValue(' Claude-Fable-* \nclaude-fable-*\nclaude-mythos-*')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra).toMatchObject({
      claude_oauth_mode: 'carpool',
      blocked_model_patterns: ['claude-fable-*', 'claude-mythos-*']
    })
  })
})


describe('trusted-only carpool management', () => {
  it.each(['oauth', 'setup-token'])('loads, disables, and enables the restriction for %s', async (type) => {
    const account = { ...buildAccount(), type, credentials: { access_token: 'test-token' },
      carpool_user_ids: [7], claude_oauth_mode: 'carpool', extra: { claude_oauth_mode: 'carpool', claude_oauth_carpool_trusted_only: true, unrelated_setting: 'keep' } }
    updateAccountMock.mockReset().mockResolvedValue(account)
    listClaudeCarpoolDevicesMock.mockResolvedValue({ recorded_items: [], overflow_items: [] })
    const wrapper = mountModal(account)
    await flushPromises()
    await wrapper.get('[data-testid="carpool-users-only"]').setValue(true)
    const toggle = wrapper.get('[data-testid="carpool-trusted-only"]')
    expect((toggle.element as HTMLInputElement).checked).toBe(true)
    for (const trusted of [false, true]) {
      await toggle.setValue(trusted)
      await wrapper.get('form#edit-account-form').trigger('submit.prevent')
      await flushPromises()
      const extra = updateAccountMock.mock.lastCall?.[1].extra
      expect(extra.claude_oauth_carpool_trusted_only === true).toBe(trusted)
      expect(extra.unrelated_setting).toBe('keep')
      expect(extra.claude_oauth_carpool_users_only).toBe(true)
      expect(updateAccountMock.mock.lastCall?.[1].carpool_user_ids).toEqual([7])
    }
    const shared = wrapper.findAll('button').find(button => button.text() === 'shared')!
    await shared.trigger('click')
    expect(wrapper.find('[data-testid="carpool-trusted-only"]').exists()).toBe(false)
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(updateAccountMock.mock.lastCall?.[1].extra.claude_oauth_carpool_trusted_only).toBeUndefined()
    wrapper.unmount()
  })
})

describe('carpool upstream device grouping', () => {
  const carpoolAccount = (extra: Record<string, unknown>, top: Record<string, unknown> = {}) => ({
    ...buildAccount(), type: 'oauth', credentials: { access_token: 'test-token' }, claude_oauth_mode: 'carpool',
    claude_oauth_carpool_device_limit: 5, extra: { claude_oauth_mode: 'carpool', claude_oauth_carpool_device_limit: 5, ...extra }, ...top
  }) as any
  const emptyOverview = { unlimited_devices: false, recorded_limit: 5, recorded_count: 0, overflow_count: 0, recorded_items: [], overflow_items: [] }
  const reset = (account: any) => {
    updateAccountMock.mockReset().mockResolvedValue(account)
    listClaudeCarpoolDevicesMock.mockReset().mockResolvedValue(emptyOverview)
  }
  const save = async (wrapper: ReturnType<typeof mountModal>) => {
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    await flushPromises()
    return updateAccountMock.mock.lastCall?.[1].extra
  }

  it('renders an absent key as off and saves it only when enabled', async () => {
    const account = carpoolAccount({ unrelated_setting: 'keep' })
    reset(account)
    const wrapper = mountModal(account)
    await flushPromises()
    const toggle = wrapper.get('[data-testid="carpool-group-device-ids"]')
    expect((toggle.element as HTMLInputElement).checked).toBe(false)
    expect((toggle.element as HTMLInputElement).disabled).toBe(false)

    let extra = await save(wrapper)
    expect(extra).not.toHaveProperty('claude_oauth_carpool_group_device_ids')
    expect(extra.unrelated_setting).toBe('keep')

    await toggle.setValue(true)
    extra = await save(wrapper)
    expect(extra.claude_oauth_carpool_group_device_ids).toBe(true)

    await toggle.setValue(false)
    extra = await save(wrapper)
    expect(extra).not.toHaveProperty('claude_oauth_carpool_group_device_ids')
    wrapper.unmount()
  })

  it('loads an enabled switch and ignores a malformed value', async () => {
    for (const [value, checked] of [[true, true], ['true', false], [1, false]] as const) {
      const account = carpoolAccount({ claude_oauth_carpool_group_device_ids: value })
      reset(account)
      const wrapper = mountModal(account)
      await flushPromises()
      expect((wrapper.get('[data-testid="carpool-group-device-ids"]').element as HTMLInputElement).checked).toBe(checked)
      wrapper.unmount()
    }
  })

  it('cannot be enabled together with unlimited devices', async () => {
    const account = carpoolAccount({ claude_oauth_carpool_group_device_ids: true })
    reset(account)
    const wrapper = mountModal(account)
    await flushPromises()
    const toggle = wrapper.get('[data-testid="carpool-group-device-ids"]')
    expect((toggle.element as HTMLInputElement).checked).toBe(true)
    expect(wrapper.find('[data-testid="carpool-group-device-ids-needs-limit"]').exists()).toBe(false)

    await wrapper.get('[data-testid="carpool-unlimited-devices"]').setValue(true)
    await flushPromises()
    expect((toggle.element as HTMLInputElement).checked).toBe(false)
    expect((toggle.element as HTMLInputElement).disabled).toBe(true)
    expect(wrapper.find('[data-testid="carpool-group-device-ids-needs-limit"]').exists()).toBe(true)

    const extra = await save(wrapper)
    expect(extra.claude_oauth_carpool_unlimited_devices).toBe(true)
    expect(extra).not.toHaveProperty('claude_oauth_carpool_group_device_ids')
    wrapper.unmount()

    // An unlimited account that somehow carries the key loads it as off.
    const unlimited = carpoolAccount({ claude_oauth_carpool_unlimited_devices: true, claude_oauth_carpool_group_device_ids: true })
    reset(unlimited)
    const second = mountModal(unlimited)
    await flushPromises()
    const secondToggle = second.get('[data-testid="carpool-group-device-ids"]')
    expect((secondToggle.element as HTMLInputElement).checked).toBe(false)
    expect((secondToggle.element as HTMLInputElement).disabled).toBe(true)
    expect(await save(second)).not.toHaveProperty('claude_oauth_carpool_group_device_ids')
    second.unmount()
  })

  it('drops the key when the account leaves carpool mode', async () => {
    const account = carpoolAccount({ claude_oauth_carpool_group_device_ids: true })
    reset(account)
    const wrapper = mountModal(account)
    await flushPromises()
    const shared = wrapper.findAll('button').find(button => button.text() === 'shared')!
    await shared.trigger('click')
    expect(wrapper.find('[data-testid="carpool-group-device-ids"]').exists()).toBe(false)
    expect(await save(wrapper)).not.toHaveProperty('claude_oauth_carpool_group_device_ids')
    wrapper.unmount()
  })

  it('shows each device platform group and the derived upstream id', async () => {
    const account = carpoolAccount({ claude_oauth_carpool_group_device_ids: true })
    reset(account)
    listClaudeCarpoolDevicesMock.mockResolvedValue({
      ...emptyOverview, group_device_ids: true, recorded_count: 2,
      recorded_items: [
        { device_key: 'k1', original_device_id: 'o1', public_device_id: 'p1', created_at: 1, last_seen_at: 2,
          platform_family: 'macos', platform_arch: 'arm64', platform_major: '15', platform_source: 'borrowed',
          group_key: 'macos|15|arm64', derived_upstream_device_id: 'groupid', derived_grouped: true },
        { device_key: 'k2', original_device_id: 'o2', public_device_id: 'p2', created_at: 1, last_seen_at: 2,
          derived_upstream_device_id: 'p2', derived_grouped: false }
      ]
    })
    const wrapper = mountModal(account)
    await flushPromises()
    const groups = wrapper.findAll('[data-testid="carpool-device-platform-group"]').map(node => node.text())
    expect(groups[0]).toContain('macos|15|arm64')
    expect(groups[0]).toContain('admin.accounts.carpoolDevicePlatformSourceBorrowed')
    expect(groups[1]).toContain('admin.accounts.carpoolDevicePlatformUndecided')
    const derived = wrapper.findAll('[data-testid="carpool-device-derived-upstream"]').map(node => node.text())
    expect(derived[0]).toContain('groupid')
    expect(derived[0]).toContain('admin.accounts.carpoolDeviceDerivedGrouped')
    expect(derived[1]).toContain('admin.accounts.carpoolDeviceDerivedPerDevice')
    wrapper.unmount()
  })
})

describe('account-level specified users and API keys allowlist across platforms', () => {
  it.each([
    {
      label: 'claude single_device',
      overrides: {
        platform: 'anthropic',
        type: 'oauth',
        claude_oauth_mode: 'single_device',
        credentials: { access_token: 'test-token' },
        extra: {
          account_uuid: '11111111-1111-4111-8111-111111111111',
          claude_oauth_mode: 'single_device',
          claude_oauth_carpool_users_only: true,
          claude_oauth_fixed_device_id: 'fixed-dev-1'
        }
      }
    },
    {
      label: 'openai oauth (codex)',
      overrides: {
        platform: 'openai',
        type: 'oauth',
        credentials: { access_token: 'test-token' },
        extra: {
          claude_oauth_carpool_users_only: true,
          openai_oauth_responses_websockets_v2_mode: 'ctx_pool'
        }
      }
    },
    {
      label: 'antigravity oauth (agy)',
      overrides: {
        platform: 'antigravity',
        type: 'oauth',
        credentials: { agy_v2: true, access_token: 'test-token' },
        extra: {
          claude_oauth_carpool_users_only: true,
          google_id: 'gid-1'
        }
      }
    }
  ])('loads and persists allowlist for $label', async ({ overrides }) => {
    const prevAntigravityEnabled = antigravityPlatformEnabled.value
    if (overrides.platform === 'antigravity') {
      antigravityPlatformEnabled.value = true
    }
    const account = {
      ...buildAccount(),
      ...overrides,
      carpool_user_ids: [7],
      carpool_api_keys: [
        { id: 30, user_id: 8, name: 'team-a' },
        { id: 31, user_id: 8, name: 'team-b' }
      ]
    } as any

    updateAccountMock.mockReset().mockResolvedValue(account)
    listClaudeCarpoolDevicesMock.mockReset().mockResolvedValue({
      unlimited_devices: false,
      recorded_limit: 5,
      recorded_count: 0,
      overflow_count: 0,
      recorded_items: [],
      overflow_items: []
    })

    const wrapper = mountModal(account)
    try {
      await flushPromises()

      const checkbox = wrapper.get('[data-testid="carpool-users-only"]')
      expect((checkbox.element as HTMLInputElement).checked).toBe(true)

      const chips = wrapper.findAll('[data-testid="carpool-key-chip"]')
      expect(chips).toHaveLength(2)
      await chips[1].get('button').trigger('click')

      await wrapper.get('form#edit-account-form').trigger('submit.prevent')
      await flushPromises()

      expect(updateAccountMock).toHaveBeenCalledTimes(1)
      const payload = updateAccountMock.mock.calls[0]?.[1]
      expect(payload.carpool_user_ids).toEqual([7])
      expect(payload.carpool_api_key_ids).toEqual([30])
      if (overrides.platform === 'antigravity') {
        expect(payload).not.toHaveProperty('extra')
        expect(payload.carpool_users_only).toBe(true)
      } else {
        expect(payload.extra).toMatchObject({ claude_oauth_carpool_users_only: true })
      }
    } finally {
      wrapper.unmount()
      antigravityPlatformEnabled.value = prevAntigravityEnabled
    }
  })
})
