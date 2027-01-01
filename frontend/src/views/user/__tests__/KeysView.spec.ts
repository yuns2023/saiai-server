import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { defineComponent, h, ref, type PropType } from 'vue'
import type { ApiKey, Group } from '@/types'
import { antigravityPlatformEnabled, grokPlatformEnabled } from '@/utils/platforms'
import KeysView from '../KeysView.vue'

const mocks = vi.hoisted(() => ({
  list: vi.fn(), create: vi.fn(), update: vi.fn(), toggleStatus: vi.fn(), deleteKey: vi.fn(),
  getAvailable: vi.fn(), getUserGroupRates: vi.fn(), getPublicSettings: vi.fn(), getUsage: vi.fn(),
  showSuccess: vi.fn(), showError: vi.fn(), copyToClipboard: vi.fn(),
  isCurrentStep: vi.fn(), nextStep: vi.fn()
}))
const appState = vi.hoisted(() => ({
  antigravityUserVisibleEnabled: null as ReturnType<typeof ref<boolean>> | null,
  grokUserVisibleEnabled: null as ReturnType<typeof ref<boolean>> | null
}))

vi.mock('@/api', () => ({
  keysAPI: { list: mocks.list, create: mocks.create, update: mocks.update, toggleStatus: mocks.toggleStatus, delete: mocks.deleteKey },
  userGroupsAPI: { getAvailable: mocks.getAvailable, getUserGroupRates: mocks.getUserGroupRates },
  authAPI: { getPublicSettings: mocks.getPublicSettings },
  usageAPI: { getDashboardApiKeysUsage: mocks.getUsage }
}))
vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showSuccess: mocks.showSuccess,
    showError: mocks.showError,
    fetchPublicSettings: mocks.getPublicSettings,
    get antigravityUserVisibleEnabled() {
      return appState.antigravityUserVisibleEnabled?.value ?? false
    },
    get grokUserVisibleEnabled() {
      return appState.grokUserVisibleEnabled?.value ?? false
    }
  })
}))
vi.mock('@/stores/auth', () => ({ useAuthStore: () => ({ user: { concurrency: 3 } }) }))
vi.mock('@/stores/onboarding', () => ({ useOnboardingStore: () => ({ isCurrentStep: mocks.isCurrentStep, nextStep: mocks.nextStep }) }))
vi.mock('@/composables/useClipboard', () => ({ useClipboard: () => ({ copyToClipboard: mocks.copyToClipboard }) }))
vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return { ...actual, useI18n: () => ({ t: (key: string) => key }) }
})

const groups = [
  { id: 1, name: 'Claude', platform: 'anthropic', status: 'active', subscription_type: 'payg', rate_multiplier: 1 },
  { id: 2, name: 'Codex', platform: 'openai', status: 'active', subscription_type: 'payg', rate_multiplier: 1 }
] as Group[]

function makeKey(overrides: Partial<ApiKey> = {}): ApiKey {
  return {
    id: 10, user_id: 1, name: 'Existing', key: 'TEST_ONLY_EXISTING_KEY', group_id: 1, group: groups[0],
    status: 'active', ip_whitelist: [], ip_blacklist: [], quota: 0, quota_used: 0, max_concurrency: 5,
    rate_limit_5h: 0, rate_limit_1d: 0, rate_limit_7d: 0, usage_5h: 0, usage_1d: 0, usage_7d: 0,
    window_5h_start: null, window_1d_start: null, window_7d_start: null,
    reset_5h_at: null, reset_1d_at: null, reset_7d_at: null,
    last_used_at: null, expires_at: null, created_at: '2026-01-01T00:00:00Z', updated_at: '2026-01-01T00:00:00Z',
    ...overrides
  }
}

const DataTableStub = defineComponent({
  props: {
    columns: { type: Array as PropType<{ key: string; label: string }[]>, required: true },
    data: { type: Array as PropType<ApiKey[]>, required: true }
  },
  setup(props, { slots }) {
    return () => h('table', [
      h('thead', h('tr', props.columns.map((column) => h('th', column.label)))),
      h('tbody', props.data.map((row) => h('tr', props.columns.map((column) => h('td',
        slots[`cell-${column.key}`]?.({ row, value: row[column.key as keyof ApiKey] }) ?? String(row[column.key as keyof ApiKey] ?? '')
      )))))
    ])
  }
})

const SelectStub = defineComponent({
  props: {
    modelValue: [String, Number, Boolean],
    options: { type: Array as PropType<{ value: string | number; label: string }[]>, default: () => [] }
  },
  emits: ['update:modelValue'],
  setup(props, { emit }) {
    return () => h('select', {
      value: String(props.modelValue ?? ''),
      onChange: (event: Event) => {
        const value = (event.target as HTMLSelectElement).value
        emit('update:modelValue', props.options.find((option) => String(option.value) === value)?.value ?? null)
      }
    }, [h('option', { value: '' }, 'Select'), ...props.options.map((option) => h('option', { value: option.value }, option.label))])
  }
})

const wrappers: VueWrapper[] = []
async function mountView() {
  const wrapper = mount(KeysView, {
    global: {
      stubs: {
        AppLayout: { template: '<div><slot /></div>' },
        TablePageLayout: { template: '<div><slot name="filters" /><slot name="actions" /><slot name="table" /><slot name="pagination" /></div>' },
        BaseDialog: { props: ['show'], template: '<div v-if="show" role="dialog"><slot /><slot name="footer" /></div>' },
        DataTable: DataTableStub, Select: SelectStub,
        Icon: true, GroupBadge: true, GroupOptionItem: true, Pagination: true,
        SearchInput: true, EmptyState: true, ConfirmDialog: true
      }
    }
  })
  wrappers.push(wrapper)
  await flushPromises()
  return wrapper
}

function buttonWithText(wrapper: VueWrapper, text: string) {
  const button = wrapper.findAll('button').find((candidate) => candidate.text() === text)
  if (!button) throw new Error(`Missing button: ${text}`)
  return button
}

async function fillCreateForm(wrapper: VueWrapper, groupId = 1) {
  await wrapper.find('[data-tour="keys-create-btn"]').trigger('click')
  await wrapper.find('[data-tour="key-form-name"]').setValue('New key')
  await wrapper.find('[data-tour="key-form-group"]').setValue(String(groupId))
}

describe('user KeysView setup guidance', () => {
  beforeEach(() => {
    Object.values(mocks).forEach((mock) => mock.mockReset())
    mocks.list.mockResolvedValue({ items: [makeKey()], total: 1, pages: 1 })
    mocks.getAvailable.mockResolvedValue(groups)
    mocks.getUserGroupRates.mockResolvedValue({})
    mocks.getPublicSettings.mockResolvedValue({ api_base_url: 'https://example.com' })
    mocks.getUsage.mockResolvedValue({ stats: {} })
    mocks.copyToClipboard.mockResolvedValue(true)
    mocks.isCurrentStep.mockReturnValue(false)
    mocks.create.mockResolvedValue(makeKey({ id: 99, name: 'New key', key: 'TEST_ONLY_CREATED_KEY' }))
    mocks.update.mockResolvedValue(makeKey())
  })

  afterEach(() => {
    wrappers.splice(0).forEach((wrapper) => wrapper.unmount())
    vi.restoreAllMocks()
  })

  it('keeps missing hosted reference data unavailable and ordinary charges unchanged', async () => {
    const group = { ...groups[1], rate_multiplier: 0, hosted_usage_enabled: true }
    mocks.list.mockResolvedValue({ items: [makeKey({ group, group_id: group.id })], total: 1, page: 1, page_size: 20, pages: 1 })
    mocks.getUsage.mockResolvedValue({ stats: { 10: { api_key_id: 10, today_actual_cost: 0, total_actual_cost: 0 } } })
    let wrapper = await mountView()
    expect(wrapper.text()).toContain('—')
    expect(wrapper.text()).not.toContain('$0.0000')
    wrapper.unmount()
    mocks.list.mockResolvedValue({ items: [makeKey()], total: 1, page: 1, page_size: 20, pages: 1 })
    mocks.getUsage.mockResolvedValue({ stats: { 10: { api_key_id: 10, today_actual_cost: 2, total_actual_cost: 3, today_usage_cost: 10, total_usage_cost: 40 } } })
    wrapper = await mountView()
    expect(wrapper.text()).toContain('$2.0000')
    expect(wrapper.text()).not.toContain('$10.0000')
  })

  it('shows reference usage and limits for hosted Keys without presenting a wallet charge', async () => {
    const group = { ...groups[1], rate_multiplier: 0, hosted_usage_enabled: true }
    mocks.list.mockResolvedValue({ items: [makeKey({ group_id: group.id, group, rate_limit_5h: 200, usage_5h: 10 })], total: 1, pages: 1 })
    mocks.getUsage.mockResolvedValue({ stats: { 10: { today_actual_cost: 0, total_actual_cost: 0, today_usage_cost: 10, total_usage_cost: 40 } } })
    const wrapper = await mountView()
    expect(wrapper.get('[data-testid="hosted-fee-badge"]').text()).toBe('hostedUsage.badgeFree')
    expect(wrapper.text()).toContain('hostedUsage.reference')
    expect(wrapper.text()).toContain('hostedUsage.windowLimit')
    expect(wrapper.text()).toContain('$10.0000')
    expect(wrapper.text()).toContain('$40.0000')
    expect(wrapper.text()).toContain('$10.00/$200.00')
  })

  it('shows the hosted group rate as the service fee and never the user override', async () => {
    const group = { ...groups[1], rate_multiplier: 0.1, hosted_usage_enabled: true }
    mocks.getAvailable.mockResolvedValue([groups[0], group])
    mocks.getUserGroupRates.mockResolvedValue({ [group.id]: 0.5 })
    mocks.list.mockResolvedValue({ items: [makeKey({ group_id: group.id, group })], total: 1, pages: 1 })
    const wrapper = await mountView()
    const badge = wrapper.findComponent({ name: 'GroupBadge' })
    expect(badge.props('rateMultiplier')).toBe(0.1)
    expect(badge.props('userRateMultiplier')).toBeNull()
    expect(wrapper.get('[data-testid="hosted-fee-badge"]').text()).toBe('hostedUsage.badgeFee')
  })

  it('keeps the user override for ordinary groups', async () => {
    mocks.getUserGroupRates.mockResolvedValue({ 1: 0.5 })
    const wrapper = await mountView()
    expect(wrapper.findComponent({ name: 'GroupBadge' }).props('userRateMultiplier')).toBe(0.5)
    expect(wrapper.find('[data-testid="hosted-fee-badge"]').exists()).toBe(false)
  })

  it('removes the raw-key column and makes Use Key primary', async () => {
    const wrapper = await mountView()
    expect(wrapper.findAll('th').map((header) => header.text())).not.toContain('keys.apiKey')
    expect(wrapper.text()).not.toContain('TEST_ONLY_EXISTING_KEY')
    expect(buttonWithText(wrapper, 'keys.useKey').classes()).toContain('btn-primary')
    expect(mocks.copyToClipboard).not.toHaveBeenCalled()
  })

  it('opens setup for the create response even when the refreshed list does not contain it', async () => {
    const wrapper = await mountView()
    await fillCreateForm(wrapper)
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(wrapper.find('form').exists()).toBe(false)
    expect(wrapper.find('pre code').text()).toContain('TEST_ONLY_CREATED_KEY')
    expect(wrapper.text()).toContain('keys.useKeyModal.createdTitle')
    expect(wrapper.find('pre code').text()).not.toContain('TEST_ONLY_EXISTING_KEY')
    expect(mocks.copyToClipboard).not.toHaveBeenCalled()
  })

  it('resolves the created key platform from available groups when the response omits group details', async () => {
    mocks.create.mockResolvedValue(makeKey({ id: 99, key: 'TEST_ONLY_CODEX_KEY', group_id: 2, group: undefined }))
    const wrapper = await mountView()
    await fillCreateForm(wrapper, 2)
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(wrapper.find('pre code').text()).toContain("init-codex 'https://example.com/v1' 'TEST_ONLY_CODEX_KEY'")
    expect(wrapper.text()).not.toContain('keys.useKeyModal.noGroupTitle')
  })

  it('advances an active creation tour to the displayed setup command', async () => {
    mocks.isCurrentStep.mockReturnValue(true)
    const wrapper = await mountView()
    await fillCreateForm(wrapper)
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(mocks.nextStep).toHaveBeenCalledWith(500)
    expect(wrapper.find('[data-tour="key-setup-command"]').exists()).toBe(true)
  })

  it('keeps the create form open on failure without opening setup or advancing the tour', async () => {
    mocks.create.mockRejectedValue({ response: { data: { detail: 'TEST_ONLY_CREATE_FAILED' } } })
    mocks.isCurrentStep.mockReturnValue(true)
    const wrapper = await mountView()
    await fillCreateForm(wrapper)
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(wrapper.find('form').exists()).toBe(true)
    expect(wrapper.find('pre').exists()).toBe(false)
    expect(mocks.showError).toHaveBeenCalledWith('TEST_ONLY_CREATE_FAILED')
    expect(mocks.nextStep).not.toHaveBeenCalled()
  })

  it('does not open setup after editing an existing key', async () => {
    const wrapper = await mountView()
    await buttonWithText(wrapper, 'common.edit').trigger('click')
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(mocks.update).toHaveBeenCalled()
    expect(mocks.create).not.toHaveBeenCalled()
    expect(wrapper.find('pre').exists()).toBe(false)
  })

  it('omits an untouched smart switching placeholder on ordinary saves', async () => {
    // The API returns a disabled placeholder for Keys without a stored policy.
    mocks.list.mockResolvedValue({ items: [makeKey({ smart_switch: { enabled: false, group_ids: [], payg_confirmed: false, version: 0 } })], total: 1, page: 1, page_size: 10, pages: 1 })
    const wrapper = await mountView()
    await buttonWithText(wrapper, 'common.edit').trigger('click')
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(mocks.update).toHaveBeenCalledWith(10, expect.objectContaining({ smart_switch: undefined }))
  })

  it('turns smart switching off for a Key whose group was deleted', async () => {
    // Group deletion clears group_id but keeps the stored policy.
    const policy = { enabled: true, group_ids: [1], payg_confirmed: true, version: 2 }
    mocks.list.mockResolvedValue({ items: [makeKey({ group_id: null, group: undefined, smart_switch: policy })], total: 1, page: 1, page_size: 10, pages: 1 })
    const wrapper = await mountView()
    await buttonWithText(wrapper, 'common.edit').trigger('click')
    const toggle = wrapper.find('fieldset label input[type="checkbox"]')
    expect((toggle.element as HTMLInputElement).disabled).toBe(false)
    await toggle.setValue(false)
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(mocks.update).toHaveBeenCalledWith(10, expect.objectContaining({ group_id: null, smart_switch: { ...policy, enabled: false } }))
  })

  it('creates a key with the default max concurrency of 5', async () => {
    const wrapper = await mountView()
    await fillCreateForm(wrapper)
    const input = wrapper.find('[data-testid="key-max-concurrency"]')
    expect((input.element as HTMLInputElement).value).toBe('5')
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(mocks.create.mock.calls[0][7]).toEqual(expect.objectContaining({ max_concurrency: 5 }))
  })

  it('saves an edited max concurrency above the account total', async () => {
    mocks.list.mockResolvedValue({ items: [makeKey({ max_concurrency: 4 })], total: 1, page: 1, page_size: 10, pages: 1 })
    const wrapper = await mountView()
    await buttonWithText(wrapper, 'common.edit').trigger('click')
    const input = wrapper.find('[data-testid="key-max-concurrency"]')
    expect((input.element as HTMLInputElement).value).toBe('4')
    await input.setValue('12')
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(mocks.update).toHaveBeenCalledWith(10, expect.objectContaining({ max_concurrency: 12 }))
  })

  it.each(['0', '1001', '2.5', ''])('rejects max concurrency %j without saving', async (value) => {
    const wrapper = await mountView()
    await buttonWithText(wrapper, 'common.edit').trigger('click')
    await wrapper.find('[data-testid="key-max-concurrency"]').setValue(value)
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(mocks.showError).toHaveBeenCalledWith('keys.maxConcurrencyInvalid')
    expect(mocks.update).not.toHaveBeenCalled()
  })

  it('shows each key max concurrency in the list', async () => {
    mocks.list.mockResolvedValue({ items: [makeKey({ max_concurrency: 7 })], total: 1, page: 1, page_size: 10, pages: 1 })
    const wrapper = await mountView()
    expect(wrapper.find('thead').text()).toContain('keys.maxConcurrencyColumn')
    expect(wrapper.find('tbody').text()).toContain('7')
  })

  it('omits a disabled smart switching policy when creating a key', async () => {
    const wrapper = await mountView()
    await fillCreateForm(wrapper)
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(mocks.create.mock.calls[0][8]).toBeUndefined()
  })

  it('keeps raw reveal and copy behind More actions', async () => {
    const wrapper = await mountView()
    await buttonWithText(wrapper, 'keys.moreActions').trigger('click')
    expect(wrapper.text()).not.toContain('TEST_ONLY_EXISTING_KEY')
    await buttonWithText(wrapper, 'keys.copyKey').trigger('click')
    await flushPromises()
    expect(mocks.copyToClipboard).toHaveBeenCalledWith('TEST_ONLY_EXISTING_KEY', 'keys.copied')
    await buttonWithText(wrapper, 'keys.showKey').trigger('click')
    expect(wrapper.text()).toContain('TEST_ONLY_EXISTING_KEY')
    await buttonWithText(wrapper, 'common.close').trigger('click')
    expect(wrapper.text()).not.toContain('TEST_ONLY_EXISTING_KEY')
  })

  it('does not show a creation banner when reopening setup for an existing key', async () => {
    const wrapper = await mountView()
    await buttonWithText(wrapper, 'keys.useKey').trigger('click')
    expect(wrapper.find('pre code').text()).toContain('TEST_ONLY_EXISTING_KEY')
    expect(wrapper.text()).not.toContain('keys.useKeyModal.createdTitle')
  })

  it('passes antigravityEnabled only for eligible active self-use keys when public visibility is true', async () => {
    appState.antigravityUserVisibleEnabled = ref(true)
    antigravityPlatformEnabled.value = false
    const agySelfUse = {
      id: 30, name: 'AGY Self Use', platform: 'antigravity', status: 'active',
      subscription_type: 'standard', rate_multiplier: 1, market_tier: false, hosted_usage_enabled: false
    } as Group
    const agySub = {
      id: 31, name: 'AGY Sub', platform: 'antigravity', status: 'active',
      subscription_type: 'subscription', rate_multiplier: 1, market_tier: false, hosted_usage_enabled: false
    } as Group
    const agySubMissing = {
      id: 32, name: 'AGY Sub Missing', platform: 'antigravity', status: 'active',
      subscription_type: 'subscription', rate_multiplier: 1, market_tier: false, hosted_usage_enabled: false
    } as Group
    const agyMarket = {
      id: 33, name: 'AGY Market', platform: 'antigravity', status: 'active',
      subscription_type: 'standard', rate_multiplier: 1, market_tier: true, hosted_usage_enabled: false
    } as Group
    const agyImpossible = {
      id: 34, name: 'AGY Impossible', platform: 'antigravity', status: 'active',
      subscription_type: 'standard', rate_multiplier: 1, market_tier: true, hosted_usage_enabled: true
    } as Group

    mocks.getAvailable.mockResolvedValue([agySelfUse, agySub, agyMarket, agyImpossible])
    mocks.getPublicSettings.mockResolvedValue({
      api_base_url: 'https://gw.example.com',
      api_endpoints: [],
      antigravity_user_visible_enabled: true
    })
    mocks.list.mockResolvedValue({
      items: [
        makeKey({ id: 101, name: 'AGY OK', group_id: 30, group: agySelfUse }),
        makeKey({ id: 102, name: 'AGY Sub OK', group_id: 31, group: agySub }),
        makeKey({ id: 103, name: 'AGY Sub Missing', group_id: 32, group: agySubMissing }),
        makeKey({ id: 104, name: 'AGY Market', group_id: 33, group: agyMarket }),
        makeKey({ id: 105, name: 'AGY Impossible', group_id: 34, group: agyImpossible })
      ],
      total: 5, page: 1, page_size: 10, pages: 1
    })

    const wrapper = await mountView()
    const useButtons = wrapper.findAll('button').filter((b) => b.text() === 'keys.useKey')
    expect(useButtons).toHaveLength(5)

    await useButtons[0].trigger('click')
    expect(wrapper.find('pre code').text()).toContain("init-antigravity 'https://gw.example.com'")
    await buttonWithText(wrapper, 'common.close').trigger('click')

    await useButtons[1].trigger('click')
    expect(wrapper.find('pre code').text()).toContain("init-antigravity 'https://gw.example.com'")
    await buttonWithText(wrapper, 'common.close').trigger('click')

    await useButtons[2].trigger('click')
    expect(wrapper.find('[data-testid="retired-platform-notice"]').exists()).toBe(true)
    await buttonWithText(wrapper, 'common.close').trigger('click')

    // Active market tier group is now eligible for Antigravity setup
    await useButtons[3].trigger('click')
    expect(wrapper.find('pre code').text()).toContain("init-antigravity 'https://gw.example.com'")
    await buttonWithText(wrapper, 'common.close').trigger('click')

    // Impossible (market_tier && hosted_usage_enabled) still fails closed
    await useButtons[4].trigger('click')
    expect(wrapper.find('[data-testid="retired-platform-notice"]').exists()).toBe(true)

    appState.antigravityUserVisibleEnabled.value = false
  })

  it('fails closed when only admin antigravityPlatformEnabled is true on user KeysView', async () => {
    appState.antigravityUserVisibleEnabled = ref(false)
    antigravityPlatformEnabled.value = true
    const agySelfUse = {
      id: 30, name: 'AGY Self Use', platform: 'antigravity', status: 'active',
      subscription_type: 'standard', rate_multiplier: 1, market_tier: false, hosted_usage_enabled: false
    } as Group
    mocks.getAvailable.mockResolvedValue([agySelfUse])
    mocks.getPublicSettings.mockResolvedValue(null)
    mocks.list.mockResolvedValue({
      items: [makeKey({ id: 201, name: 'AGY AdminLeak', group_id: 30, group: agySelfUse })],
      total: 1, page: 1, page_size: 10, pages: 1
    })
    const wrapper = await mountView()
    await buttonWithText(wrapper, 'keys.useKey').trigger('click')
    expect(wrapper.find('[data-testid="retired-platform-notice"]').exists()).toBe(true)
    antigravityPlatformEnabled.value = false
  })

  it('passes grokEnabled only for eligible active self-use keys when public visibility is true', async () => {
    appState.grokUserVisibleEnabled = ref(true)
    grokPlatformEnabled.value = false
    const grokSelfUse = {
      id: 40, name: 'Grok Self Use', platform: 'grok', status: 'active',
      subscription_type: 'standard', rate_multiplier: 1, market_tier: false, hosted_usage_enabled: false
    } as Group
    const grokSub = {
      id: 41, name: 'Grok Sub', platform: 'grok', status: 'active',
      subscription_type: 'subscription', rate_multiplier: 1, market_tier: false, hosted_usage_enabled: false
    } as Group
    const grokSubMissing = {
      id: 42, name: 'Grok Sub Missing', platform: 'grok', status: 'active',
      subscription_type: 'subscription', rate_multiplier: 1, market_tier: false, hosted_usage_enabled: false
    } as Group
    const grokMarket = {
      id: 43, name: 'Grok Market', platform: 'grok', status: 'active',
      subscription_type: 'standard', rate_multiplier: 1, market_tier: true, hosted_usage_enabled: false
    } as Group
    const grokImpossible = {
      id: 44, name: 'Grok Impossible', platform: 'grok', status: 'active',
      subscription_type: 'standard', rate_multiplier: 1, market_tier: true, hosted_usage_enabled: true
    } as Group

    mocks.getAvailable.mockResolvedValue([grokSelfUse, grokSub, grokMarket, grokImpossible])
    mocks.getPublicSettings.mockResolvedValue({
      api_base_url: 'https://gw.example.com',
      api_endpoints: [],
      grok_user_visible_enabled: true
    })
    mocks.list.mockResolvedValue({
      items: [
        makeKey({ id: 301, name: 'Grok OK', group_id: 40, group: grokSelfUse }),
        makeKey({ id: 302, name: 'Grok Sub OK', group_id: 41, group: grokSub }),
        makeKey({ id: 303, name: 'Grok Sub Missing', group_id: 42, group: grokSubMissing }),
        makeKey({ id: 304, name: 'Grok Market', group_id: 43, group: grokMarket }),
        makeKey({ id: 305, name: 'Grok Impossible', group_id: 44, group: grokImpossible })
      ],
      total: 5, page: 1, page_size: 10, pages: 1
    })

    const wrapper = await mountView()
    const useButtons = wrapper.findAll('button').filter((b) => b.text() === 'keys.useKey')
    expect(useButtons).toHaveLength(5)

    await useButtons[0].trigger('click')
    expect(wrapper.find('pre code').text()).toContain("init-grok 'https://gw.example.com'")
    await buttonWithText(wrapper, 'common.close').trigger('click')

    await useButtons[1].trigger('click')
    expect(wrapper.find('pre code').text()).toContain("init-grok 'https://gw.example.com'")
    await buttonWithText(wrapper, 'common.close').trigger('click')

    await useButtons[2].trigger('click')
    expect(wrapper.find('[data-testid="retired-platform-notice"]').exists()).toBe(true)
    await buttonWithText(wrapper, 'common.close').trigger('click')

    // Active market tier group is now eligible for Grok setup
    await useButtons[3].trigger('click')
    expect(wrapper.find('pre code').text()).toContain("init-grok 'https://gw.example.com'")
    await buttonWithText(wrapper, 'common.close').trigger('click')

    // Impossible (market_tier && hosted_usage_enabled) still fails closed
    await useButtons[4].trigger('click')
    expect(wrapper.find('[data-testid="retired-platform-notice"]').exists()).toBe(true)

    appState.grokUserVisibleEnabled.value = false
  })

  it('fails closed when only admin grokPlatformEnabled is true on user KeysView', async () => {
    appState.grokUserVisibleEnabled = ref(false)
    grokPlatformEnabled.value = true
    const grokSelfUse = {
      id: 40, name: 'Grok Self Use', platform: 'grok', status: 'active',
      subscription_type: 'standard', rate_multiplier: 1, market_tier: false, hosted_usage_enabled: false
    } as Group
    mocks.getAvailable.mockResolvedValue([grokSelfUse])
    mocks.getPublicSettings.mockResolvedValue(null)
    mocks.list.mockResolvedValue({
      items: [makeKey({ id: 401, name: 'Grok AdminLeak', group_id: 40, group: grokSelfUse })],
      total: 1, page: 1, page_size: 10, pages: 1
    })
    const wrapper = await mountView()
    await buttonWithText(wrapper, 'keys.useKey').trigger('click')
    expect(wrapper.find('[data-testid="retired-platform-notice"]').exists()).toBe(true)
    grokPlatformEnabled.value = false
  })
})
