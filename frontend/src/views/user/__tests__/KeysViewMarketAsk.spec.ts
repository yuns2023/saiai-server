import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { defineComponent, h, type PropType } from 'vue'
import type { ApiKey, Group } from '@/types'
import KeysView from '../KeysView.vue'

const mocks = vi.hoisted(() => ({
  list: vi.fn(), create: vi.fn(), update: vi.fn(), toggleStatus: vi.fn(), deleteKey: vi.fn(),
  getAvailable: vi.fn(), getUserGroupRates: vi.fn(), getPublicSettings: vi.fn(), getUsage: vi.fn(),
  showSuccess: vi.fn(), showError: vi.fn(), showInfo: vi.fn(), copyToClipboard: vi.fn(),
  isCurrentStep: vi.fn(), nextStep: vi.fn()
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
    showInfo: mocks.showInfo,
    fetchPublicSettings: mocks.getPublicSettings,
    antigravityUserVisibleEnabled: false,
    grokUserVisibleEnabled: false
  })
}))
vi.mock('@/stores/auth', () => ({ useAuthStore: () => ({ user: { concurrency: 3 } }) }))
vi.mock('@/stores/onboarding', () => ({ useOnboardingStore: () => ({ isCurrentStep: mocks.isCurrentStep, nextStep: mocks.nextStep }) }))
vi.mock('@/composables/useClipboard', () => ({ useClipboard: () => ({ copyToClipboard: mocks.copyToClipboard }) }))
vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return { ...actual, useI18n: () => ({ t: (key: string, p?: Record<string, unknown>) => (p ? `${key}:${JSON.stringify(p)}` : key) }) }
})

const plain = { id: 1, name: 'Claude', platform: 'anthropic', status: 'active', subscription_type: 'standard', rate_multiplier: 1 } as Group
const payg = { id: 3, name: 'Claude PAYG', platform: 'anthropic', status: 'active', subscription_type: 'standard', rate_multiplier: 2 } as Group
const ask = {
  id: 7, name: 'T3-Free', platform: 'anthropic', status: 'active', subscription_type: 'standard', rate_multiplier: 1,
  market_tier: true, market_pricing: 'ask', market_ask_min: '0.2000', market_ask_max: '0.6000', market_ask_step: '0.0500'
} as Group
const groups = [plain, payg, ask]

function makeKey(overrides: Partial<ApiKey> = {}): ApiKey {
  return {
    id: 10, user_id: 1, name: 'Existing', key: 'TEST_ONLY_EXISTING_KEY', group_id: 1, group: plain,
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
      h('tbody', props.data.map((row) => h('tr', { 'data-key': row.id }, props.columns.map((column) => h('td',
        slots[`cell-${column.key}`]?.({ row, value: row[column.key as keyof ApiKey] }) ?? String(row[column.key as keyof ApiKey] ?? '')
      )))))
    ])
  }
})

const SelectStub = defineComponent({
  props: {
    modelValue: [String, Number, Boolean],
    options: { type: Array as PropType<{ value: string | number; label: string; description?: string | null }[]>, default: () => [] }
  },
  emits: ['update:modelValue'],
  setup(props, { emit }) {
    return () => h('select', {
      value: String(props.modelValue ?? ''),
      onChange: (event: Event) => {
        const value = (event.target as HTMLSelectElement).value
        emit('update:modelValue', props.options.find((option) => String(option.value) === value)?.value ?? null)
      }
    }, [h('option', { value: '' }, 'Select'), ...props.options.map((option) => h('option', { value: option.value, 'data-description': option.description ?? '' }, option.label))])
  }
})

const wrappers: VueWrapper[] = []
async function mountView(extraStubs: Record<string, unknown> = {}) {
  const wrapper = mount(KeysView, {
    global: {
      stubs: {
        AppLayout: { template: '<div><slot /></div>' },
        TablePageLayout: { template: '<div><slot name="filters" /><slot name="actions" /><slot name="table" /><slot name="pagination" /></div>' },
        BaseDialog: { props: ['show'], template: '<div v-if="show" role="dialog"><slot /><slot name="footer" /></div>' },
        DataTable: DataTableStub, Select: SelectStub, teleport: true,
        Icon: true, GroupBadge: { props: ['showRate', 'name'], template: '<span class="badge" :data-show-rate="String(showRate)">{{ name }}</span>' },
        GroupOptionItem: { props: ['name', 'rateMultiplier'], template: '<span class="opt" :data-rate="String(rateMultiplier)">{{ name }}</span>' },
        Pagination: true, SearchInput: true, EmptyState: true, ConfirmDialog: true,
        ...extraStubs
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

const list = (items: ApiKey[]) => mocks.list.mockResolvedValue({ items, total: items.length, page: 1, page_size: 10, pages: 1 })

describe('user KeysView: 最高价 on free-price tiers', () => {
  beforeEach(() => {
    Object.values(mocks).forEach((mock) => mock.mockReset())
    list([makeKey()])
    mocks.getAvailable.mockResolvedValue(groups)
    mocks.getUserGroupRates.mockResolvedValue({ 7: 0.5 })
    mocks.getPublicSettings.mockResolvedValue({ api_base_url: 'https://example.com' })
    mocks.getUsage.mockResolvedValue({ stats: {} })
    mocks.isCurrentStep.mockReturnValue(false)
    mocks.create.mockResolvedValue(makeKey({ id: 99, name: 'New key', key: 'TEST_ONLY_CREATED_KEY' }))
    mocks.update.mockResolvedValue(makeKey())
  })

  afterEach(() => {
    wrappers.splice(0).forEach((wrapper) => wrapper.unmount())
    vi.restoreAllMocks()
  })

  it('the list shows the sellers range and the key 最高价 instead of a rate', async () => {
    list([makeKey({ group_id: 7, group: ask, market_max_rate: '0.4000' }), makeKey({ id: 11, group_id: 7, group: ask, market_max_rate: null })])
    const wrapper = await mountView()
    const badges = wrapper.findAll('[data-testid=key-ask-badge]').map((b) => b.text().replace(/\s+/g, ' '))
    expect(badges[0]).toBe('keys.market.askGroupRate:{"min":"0.20","max":"0.60"} · keys.market.capShown:{"cap":"0.40"}')
    expect(badges[1]).toContain('keys.market.capMissing')
    expect(wrapper.findAll('tr [data-show-rate]').map((b) => b.attributes('data-show-rate'))).toEqual(['false', 'false'])
  })

  it('create on an ask tier: the 最高价 is required, not below the minimum, and sent', async () => {
    const wrapper = await mountView()
    await wrapper.find('[data-tour="keys-create-btn"]').trigger('click')
    await wrapper.find('[data-tour="key-form-name"]').setValue('New key')
    expect(wrapper.find('[data-testid=key-cap]').exists()).toBe(false)
    const select = wrapper.find('[data-tour="key-form-group"]')
    expect(select.find('option[value="7"]').attributes('data-description')).toBe('keys.market.askGroupRate:{"min":"0.20","max":"0.60"}')
    await select.setValue('7')
    expect(wrapper.get('[data-testid=key-cap]').text()).toContain('keys.market.capHint')
    expect(wrapper.get('[data-testid=key-cap-range]').text()).toBe('keys.market.capRange:{"min":"0.20","max":"0.60"}')

    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(mocks.create).not.toHaveBeenCalled()
    expect(mocks.showError).toHaveBeenLastCalledWith('keys.market.cap_empty:{"min":"0.20"}')

    await wrapper.get('[data-testid=key-cap-input]').setValue('0.1')
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(mocks.create).not.toHaveBeenCalled()
    expect(mocks.showError).toHaveBeenLastCalledWith('keys.market.cap_belowMin:{"min":"0.20"}')

    await wrapper.get('[data-testid=key-cap-input]').setValue('0.9000')
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(mocks.create).toHaveBeenCalledTimes(1)
    expect(mocks.create.mock.calls[0][1]).toBe(7)
    expect(mocks.create.mock.calls[0][9]).toBe('0.9')
  })

  it('create on another group never sends a 最高价', async () => {
    const wrapper = await mountView()
    await wrapper.find('[data-tour="keys-create-btn"]').trigger('click')
    await wrapper.find('[data-tour="key-form-name"]').setValue('New key')
    await wrapper.find('[data-tour="key-form-group"]').setValue('1')
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(mocks.create.mock.calls[0][9]).toBeUndefined()
  })

  it('edit: an unchanged 最高价 is omitted (keep), a changed one is sent, other groups omit it', async () => {
    list([makeKey({ group_id: 7, group: ask, market_max_rate: '0.4000' })])
    const wrapper = await mountView()
    await buttonWithText(wrapper, 'common.edit').trigger('click')
    expect((wrapper.get('[data-testid=key-cap-input]').element as HTMLInputElement).value).toBe('0.4')
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(mocks.update.mock.calls[0][1]).not.toHaveProperty('market_max_rate')

    await buttonWithText(wrapper, 'common.edit').trigger('click')
    await wrapper.get('[data-testid=key-cap-input]').setValue('0.45')
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(mocks.update.mock.calls[1][1]).toMatchObject({ market_max_rate: '0.45' })

    await buttonWithText(wrapper, 'common.edit').trigger('click')
    await wrapper.find('[data-tour="key-form-group"]').setValue('1')
    expect(wrapper.find('[data-testid=key-cap]').exists()).toBe(false)
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(mocks.update.mock.calls[2][1]).toMatchObject({ group_id: 1 })
    expect(mocks.update.mock.calls[2][1]).not.toHaveProperty('market_max_rate')
  })

  it('maps MARKET_CAP_REQUIRED / MARKET_CAP_BELOW_MIN (metadata.min) / MARKET_CAP_INVALID / MARKET_ASK_SMART_SWITCH_FORBIDDEN', async () => {
    list([makeKey({ group_id: 7, group: ask, market_max_rate: '0.4000' })])
    const wrapper = await mountView()
    for (const [err, text] of [
      [{ status: 400, reason: 'MARKET_CAP_BELOW_MIN', message: 'x', metadata: { min: '0.2500' } }, 'keys.market.errors.MARKET_CAP_BELOW_MIN:{"min":"0.25"}'],
      [{ status: 400, reason: 'MARKET_CAP_BELOW_MIN', message: 'x' }, 'keys.market.errors.MARKET_CAP_BELOW_MIN_NO_MIN'],
      [{ status: 400, reason: 'MARKET_CAP_REQUIRED', message: 'x' }, 'keys.market.errors.MARKET_CAP_REQUIRED'],
      [{ status: 400, reason: 'MARKET_CAP_INVALID', message: 'x' }, 'keys.market.errors.MARKET_CAP_INVALID'],
      [{ status: 400, reason: 'MARKET_ASK_SMART_SWITCH_FORBIDDEN', message: 'x' }, 'keys.market.errors.MARKET_ASK_SMART_SWITCH_FORBIDDEN']
    ] as const) {
      mocks.update.mockRejectedValueOnce(err)
      await buttonWithText(wrapper, 'common.edit').trigger('click')
      await wrapper.find('form').trigger('submit')
      await flushPromises()
      expect(mocks.showError).toHaveBeenLastCalledWith(text)
    }
  })

  it('quick group switch to an ask tier without a valid 最高价 opens the edit dialog on that tier instead of failing', async () => {
    list([makeKey({ market_max_rate: null }), makeKey({ id: 12, name: 'Capped', market_max_rate: '0.3' })])
    const wrapper = await mountView()
    const groupButton = (id: number) => wrapper.get(`tr[data-key="${id}"] button[title="keys.clickToChangeGroup"]`)
    const pickAsk = async () => {
      const option = wrapper.findAll('button').find((b) => b.find('.opt').exists() && b.find('.opt').text() === ask.name)
      await option!.trigger('click')
      await flushPromises()
    }
    await groupButton(10).trigger('click')
    await pickAsk()
    expect(mocks.update).not.toHaveBeenCalled()
    expect(mocks.showInfo).toHaveBeenCalledWith('keys.market.quickSwitchNeedsCap')
    expect(wrapper.find('[role=dialog]').exists()).toBe(true)
    expect((wrapper.find('[data-tour="key-form-group"]').element as HTMLSelectElement).value).toBe('7')
    expect(wrapper.get('[data-testid=key-cap-error]').text()).toBe('keys.market.cap_empty:{"min":"0.20"}')
    await wrapper.get('[data-testid=key-cap-input]').setValue('0.5')
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(mocks.update).toHaveBeenCalledWith(10, expect.objectContaining({ group_id: 7, market_max_rate: '0.5' }))

    // A key whose cap already fits: the quick switch sends the group only.
    await groupButton(12).trigger('click')
    await pickAsk()
    expect(mocks.update).toHaveBeenLastCalledWith(12, { group_id: 7 })
  })

  it('supports buyer market_max_rate input, validation, and display on openai, antigravity, and grok ask tiers', async () => {
    const oaiAsk = {
      id: 17, name: 'Codex Free', platform: 'openai', status: 'active', subscription_type: 'standard', rate_multiplier: 1,
      market_tier: true, market_pricing: 'ask', market_ask_min: '0.1000', market_ask_max: '0.4000', market_ask_step: '0.0200'
    } as Group
    const agyAsk = {
      id: 18, name: 'AGY Free', platform: 'antigravity', status: 'active', subscription_type: 'standard', rate_multiplier: 1,
      market_tier: true, market_pricing: 'ask', market_ask_min: '0.1500', market_ask_max: '0.5000', market_ask_step: '0.0500'
    } as Group
    const grokAsk = {
      id: 19, name: 'Grok Free', platform: 'grok', status: 'active', subscription_type: 'standard', rate_multiplier: 1,
      market_tier: true, market_pricing: 'ask', market_ask_min: '0.2000', market_ask_max: '0.7000', market_ask_step: '0.0500'
    } as Group
    mocks.getAvailable.mockResolvedValue([plain, oaiAsk, agyAsk, grokAsk])
    list([
      makeKey({ id: 21, group_id: 17, group: oaiAsk, market_max_rate: '0.3000' }),
      makeKey({ id: 22, group_id: 18, group: agyAsk, market_max_rate: '0.2500' }),
      makeKey({ id: 23, group_id: 19, group: grokAsk, market_max_rate: '0.5500' })
    ])
    const wrapper = await mountView()
    const badges = wrapper.findAll('[data-testid=key-ask-badge]').map((b) => b.text().replace(/\s+/g, ' '))
    expect(badges).toEqual([
      'keys.market.askGroupRate:{"min":"0.10","max":"0.40"} · keys.market.capShown:{"cap":"0.30"}',
      'keys.market.askGroupRate:{"min":"0.15","max":"0.50"} · keys.market.capShown:{"cap":"0.25"}',
      'keys.market.askGroupRate:{"min":"0.20","max":"0.70"} · keys.market.capShown:{"cap":"0.55"}'
    ])

    await wrapper.find('[data-tour="keys-create-btn"]').trigger('click')
    await wrapper.find('[data-tour="key-form-name"]').setValue('Grok buyer key')
    await wrapper.find('[data-tour="key-form-group"]').setValue('19')
    expect(wrapper.get('[data-testid=key-cap-range]').text()).toBe('keys.market.capRange:{"min":"0.20","max":"0.70"}')
    await wrapper.get('[data-testid=key-cap-input]').setValue('0.45')
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(mocks.create).toHaveBeenCalledTimes(1)
    expect(mocks.create.mock.calls[0][1]).toBe(19)
    expect(mocks.create.mock.calls[0][9]).toBe('0.45')
  })
})

describe('user KeysView: ask tier edge cases', () => {
  beforeEach(() => {
    Object.values(mocks).forEach((mock) => mock.mockReset())
    mocks.getAvailable.mockResolvedValue(groups)
    mocks.getUserGroupRates.mockResolvedValue({})
    mocks.getPublicSettings.mockResolvedValue({ api_base_url: 'https://example.com' })
    mocks.getUsage.mockResolvedValue({ stats: {} })
    mocks.isCurrentStep.mockReturnValue(false)
    mocks.update.mockResolvedValue(makeKey())
  })

  afterEach(() => {
    wrappers.splice(0).forEach((wrapper) => wrapper.unmount())
    vi.restoreAllMocks()
  })

  it('a stored 最高价 below a raised tier minimum is flagged in the list and in the form at once; even a status change maps the refusal', async () => {
    list([makeKey({ group_id: 7, group: ask, market_max_rate: '0.1500' })])
    const wrapper = await mountView()
    expect(wrapper.get('[data-testid=key-cap-shown]').text()).toBe('keys.market.capTooLow:{"cap":"0.15","min":"0.20"}')

    mocks.toggleStatus.mockRejectedValueOnce({ status: 400, reason: 'MARKET_CAP_BELOW_MIN', message: 'x', metadata: { min: '0.2000' } })
    await buttonWithText(wrapper, 'keys.disable').trigger('click')
    await flushPromises()
    expect(mocks.showError).toHaveBeenLastCalledWith('keys.market.errors.MARKET_CAP_BELOW_MIN:{"min":"0.20"}')

    await buttonWithText(wrapper, 'common.edit').trigger('click')
    expect(wrapper.get('[data-testid=key-cap-error]').text()).toBe('keys.market.cap_belowMin:{"min":"0.20"}')
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(mocks.update).not.toHaveBeenCalled()
  })

  it('moving a key with an enabled smart switching policy to an ask tier: refused here until it is turned off, then sent disabled and empty', async () => {
    const policy = { enabled: true, group_ids: [1, 3], payg_confirmed: true, version: 4 }
    list([makeKey({ smart_switch: policy, market_max_rate: '0.4' })])
    const wrapper = await mountView()
    await buttonWithText(wrapper, 'common.edit').trigger('click')
    await wrapper.find('[data-tour="key-form-group"]').setValue('7')
    expect(wrapper.get('[data-testid=smart-switch-ask-base]').text()).toBe('keys.smartSwitch.askBase')
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(mocks.update).not.toHaveBeenCalled()
    expect(mocks.showError).toHaveBeenLastCalledWith('keys.market.smartSwitchOff')

    await wrapper.find('fieldset label input[type="checkbox"]').setValue(false)
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(mocks.update).toHaveBeenCalledWith(10, expect.objectContaining({ group_id: 7, smart_switch: { ...policy, enabled: false, group_ids: [] } }))
  })

  it('a disabled policy that still lists groups is sent empty on an ask tier (it would be refused otherwise); none is sent when there is nothing to clear', async () => {
    list([makeKey({ group_id: 7, group: ask, market_max_rate: '0.4', smart_switch: { enabled: false, group_ids: [1], payg_confirmed: true, version: 2 } }), makeKey({ id: 11, name: 'Clean', group_id: 7, group: ask, market_max_rate: '0.4', smart_switch: { enabled: false, group_ids: [], payg_confirmed: false, version: 0 } })])
    const wrapper = await mountView()
    const edits = wrapper.findAll('button').filter((b) => b.text() === 'common.edit')
    await edits[0].trigger('click')
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(mocks.update).toHaveBeenLastCalledWith(10, expect.objectContaining({ smart_switch: { enabled: false, group_ids: [], payg_confirmed: true, version: 2 } }))

    await wrapper.findAll('button').filter((b) => b.text() === 'common.edit')[1].trigger('click')
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(mocks.update).toHaveBeenLastCalledWith(11, expect.objectContaining({ smart_switch: undefined }))
  })

  it('on another group an ask candidate is dropped from a disabled policy, and blocks an enabled one', async () => {
    list([
      makeKey({ smart_switch: { enabled: false, group_ids: [3, 7], payg_confirmed: true, version: 2 } }),
      makeKey({ id: 11, name: 'On', smart_switch: { enabled: true, group_ids: [3, 7], payg_confirmed: true, version: 5 } })
    ])
    const wrapper = await mountView()
    await wrapper.findAll('button').filter((b) => b.text() === 'common.edit')[0].trigger('click')
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(mocks.update).toHaveBeenLastCalledWith(10, expect.objectContaining({ smart_switch: { enabled: false, group_ids: [3], payg_confirmed: true, version: 2 } }))

    await wrapper.findAll('button').filter((b) => b.text() === 'common.edit')[1].trigger('click')
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(mocks.update).toHaveBeenCalledTimes(1)
    expect(mocks.showError).toHaveBeenLastCalledWith('keys.market.errors.MARKET_ASK_SMART_SWITCH_FORBIDDEN')
    // Removing it in the list (×) lets the policy through.
    await wrapper.findAll('button[aria-label="keys.smartSwitch.remove"]')[1].trigger('click')
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(mocks.update).toHaveBeenLastCalledWith(11, expect.objectContaining({ smart_switch: { enabled: true, group_ids: [3], payg_confirmed: true, version: 5 } }))
  })

  it('a key refreshed while the edit dialog is open (reset rate limit) never makes an untouched 最高价 be written back', async () => {
    list([makeKey({ group_id: 7, group: ask, market_max_rate: '0.8000', rate_limit_5h: 5 })])
    const wrapper = await mountView({
      ConfirmDialog: { props: ['show'], emits: ['confirm', 'cancel'], template: '<div v-if="show"><button data-testid="confirm-yes" @click="$emit(\'confirm\')">ok</button></div>' }
    })
    await buttonWithText(wrapper, 'common.edit').trigger('click')
    // Another session lowered the cap to 0.30; the refresh after the reset brings it in.
    list([makeKey({ group_id: 7, group: ask, market_max_rate: '0.3000', rate_limit_5h: 5 })])
    await buttonWithText(wrapper, 'keys.resetRateLimitUsage').trigger('click')
    await wrapper.get('[data-testid=confirm-yes]').trigger('click')
    await flushPromises()
    expect(mocks.update).toHaveBeenLastCalledWith(10, { reset_rate_limit_usage: true })
    await wrapper.find('[data-tour="key-form-name"]').setValue('renamed')
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    const body = mocks.update.mock.calls[mocks.update.mock.calls.length - 1][1]
    expect(body).toMatchObject({ name: 'renamed' })
    expect(body).not.toHaveProperty('market_max_rate')
  })

  it('quick switch to an ask tier for a key with a smart switching policy also goes through the edit dialog', async () => {
    list([makeKey({ market_max_rate: '0.5', smart_switch: { enabled: true, group_ids: [1, 3], payg_confirmed: true, version: 1 } })])
    const wrapper = await mountView()
    await wrapper.get('tr[data-key="10"] button[title="keys.clickToChangeGroup"]').trigger('click')
    const option = wrapper.findAll('button').find((b) => b.find('.opt').exists() && b.find('.opt').text() === ask.name)
    await option!.trigger('click')
    await flushPromises()
    expect(mocks.update).not.toHaveBeenCalled()
    expect(mocks.showInfo).toHaveBeenCalledWith('keys.market.quickSwitchNeedsCap')
    expect((wrapper.find('[data-tour="key-form-group"]').element as HTMLSelectElement).value).toBe('7')
  })
})

describe('KeySmartSwitchEditor: free-price tiers', () => {
  it('excludes ask tiers from the candidates and explains an ask base group', async () => {
    const { default: Editor } = await import('@/components/keys/KeySmartSwitchEditor.vue')
    const policy = { enabled: true, group_ids: [1, 7], payg_confirmed: true, version: 2 }
    const onPlain = mount(Editor, { props: { modelValue: policy, groups, groupId: 1 } })
    expect(onPlain.find('#smart-group-7').exists()).toBe(false)
    expect(onPlain.find('#smart-group-3').exists()).toBe(true)
    expect(onPlain.get('[data-testid=smart-switch-ask-excluded]').text()).toBe('keys.smartSwitch.askExcluded')
    // A stored ask candidate is marked unavailable so it can be removed.
    expect(onPlain.findAll('li')[1].text()).toContain('T3-Free (keys.smartSwitch.unavailable)')

    const onAsk = mount(Editor, { props: { modelValue: { ...policy, enabled: false }, groups, groupId: 7 } })
    expect(onAsk.get('[data-testid=smart-switch-ask-base]').text()).toBe('keys.smartSwitch.askBase')
    expect((onAsk.get('label input[type="checkbox"]').element as HTMLInputElement).disabled).toBe(true)
    // An enabled policy on an ask base can still be turned off.
    const enabledOnAsk = mount(Editor, { props: { modelValue: policy, groups, groupId: 7 } })
    expect((enabledOnAsk.get('label input[type="checkbox"]').element as HTMLInputElement).disabled).toBe(false)
    expect(enabledOnAsk.findAll('input[id^=smart-group-]')).toHaveLength(0)
  })
})
