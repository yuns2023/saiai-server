import { describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'

import UsageFilters from '../UsageFilters.vue'

const { listGroups, getModelStats } = vi.hoisted(() => ({
  listGroups: vi.fn(),
  getModelStats: vi.fn(),
}))

vi.mock('@/api/admin', () => ({
  adminAPI: {
    groups: { list: listGroups },
    dashboard: { getModelStats },
    usage: {
      searchUsers: vi.fn(),
      searchApiKeys: vi.fn(),
      searchAccounts: vi.fn(),
    },
  },
}))

vi.mock('vue-i18n', () => ({
  useI18n: () => ({ t: (key: string) => key }),
}))

describe('UsageFilters', () => {
  it('preserves user and time when toggling alerts and hides unsupported cleanup', async () => {
    listGroups.mockResolvedValue({ items: [] })
    getModelStats.mockResolvedValue({ models: [] })
    const modelValue: Record<string, unknown> = { user_id: 42, model: 'test-model' }
    const wrapper = mount(UsageFilters, {
      props: { modelValue, exporting: false, startDate: '2026-09-18', endDate: '2026-10-18' },
      global: { stubs: { Select: true } }
    })
    await flushPromises()
    await wrapper.get('input[aria-label="admin.groups.inputModeration.onlyAlerts"]').setValue(true)
    expect(modelValue).toMatchObject({ moderation_flagged: true, user_id: 42, model: 'test-model', start_date: '2026-09-18', end_date: '2026-10-18' })
    expect(wrapper.text()).not.toContain('admin.usage.cleanup.button')
    expect(wrapper.emitted('change')).toBeTruthy()
    await wrapper.setProps({ showSessionDiagnostics: false })
    expect(wrapper.find('input[aria-label="admin.groups.inputModeration.onlyAlerts"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('uses a configurable $2 default for high-cost request records', async () => {
    listGroups.mockResolvedValue({ items: [] })
    getModelStats.mockResolvedValue({ models: [] })
    const modelValue: Record<string, unknown> = {}
    const wrapper = mount(UsageFilters, {
      props: {
        modelValue,
        exporting: false,
        startDate: '2026-09-18',
        endDate: '2026-09-19',
        showActions: false,
      },
      global: { stubs: { Select: true } },
    })
    await flushPromises()

    const enabled = wrapper.get('input[type="checkbox"][aria-label="admin.usage.highCostOnly"]')
    const amount = wrapper.get('#usage-total-cost-threshold')
    expect((amount.element as HTMLInputElement).value).toBe('2')
    await enabled.setValue(true)
    expect(modelValue.total_cost_gt).toBe(2)
    await amount.setValue('3.5')
    expect(modelValue.total_cost_gt).toBe(3.5)
    await enabled.setValue(false)
    expect(modelValue.total_cost_gt).toBeUndefined()
    wrapper.unmount()
  })

  it('identifies active user and Key filters from a ranking deep link', async () => {
    listGroups.mockResolvedValue({ items: [] })
    getModelStats.mockResolvedValue({ models: [] })
    const wrapper = mount(UsageFilters, {
      props: { modelValue: { user_id: 42, api_key_id: 11 }, exporting: false, showActions: false },
      global: { stubs: { Select: true } },
    })
    await flushPromises()
    const inputs = wrapper.findAll('input')
    expect(inputs[0].attributes('placeholder')).toBe('#42')
    expect(inputs[1].attributes('placeholder')).toBe('Key #11')
    wrapper.unmount()
  })

  it('keeps precise timestamps exclusive from legacy calendar dates', async () => {
    listGroups.mockResolvedValue({ items: [] })
    getModelStats.mockResolvedValue({ models: [] })
    const modelValue: Record<string, unknown> = {
      start_date: '2026-09-01',
      end_date: '2026-09-02',
      start_time: '2026-09-18T14:00:00Z',
      end_time: '2026-09-19T14:00:00Z',
    }

    const wrapper = mount(UsageFilters, {
      props: {
        modelValue,
        exporting: false,
        startDate: '2026-09-18',
        endDate: '2026-09-19',
        startTime: modelValue.start_time as string,
        endTime: modelValue.end_time as string,
        showActions: false,
      },
      global: {
        stubs: { Select: true },
      },
    })

    await flushPromises()
    expect(modelValue.start_date).toBeUndefined()
    expect(modelValue.end_date).toBeUndefined()
    expect(getModelStats).toHaveBeenCalledWith({
      start_date: undefined,
      end_date: undefined,
      start_time: '2026-09-18T14:00:00Z',
      end_time: '2026-09-19T14:00:00Z',
    })

    await wrapper.setProps({ startTime: undefined, endTime: undefined })
    expect(modelValue.start_date).toBe('2026-09-18')
    expect(modelValue.end_date).toBe('2026-09-19')
  })

  it('filters by serving account platform and hides the control for cleanup', async () => {
    listGroups.mockResolvedValue({ items: [] })
    getModelStats.mockResolvedValue({ models: [] })
    const modelValue: Record<string, unknown> = { group_id: 3 }
    const wrapper = mount(UsageFilters, {
      props: { modelValue, exporting: false, startDate: '2026-09-18', endDate: '2026-09-19', showActions: false },
      global: { stubs: { Select: true } },
    })
    await flushPromises()

    const platformField = wrapper.get('[data-testid="usage-filter-platform"]')
    expect(platformField.text()).toContain('admin.usage.platform')
    const select = platformField.findComponent({ name: 'Select' })
    expect((select.props('options') as Array<{ value: unknown }>).map(option => option.value)).toEqual([
      null, 'anthropic', 'openai', 'gemini', 'antigravity', 'sora', 'grok',
    ])
    expect(select.props('options')[0].label).toBe('admin.usage.allPlatforms')

    select.vm.$emit('update:modelValue', 'gemini')
    select.vm.$emit('change', 'gemini')
    expect(modelValue).toMatchObject({ platform: 'gemini', group_id: 3 })
    expect(wrapper.emitted('change')).toHaveLength(1)

    await wrapper.setProps({ showPlatformFilter: false })
    expect(wrapper.find('[data-testid="usage-filter-platform"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('toggles refusal-only filter and sets stop_reason=refusal', async () => {
    listGroups.mockResolvedValue({ items: [] })
    getModelStats.mockResolvedValue({ models: [] })
    const modelValue: Record<string, unknown> = {}
    const wrapper = mount(UsageFilters, {
      props: { modelValue, exporting: false, startDate: '2026-09-18', endDate: '2026-09-19', showActions: true },
      global: { stubs: { Select: true } },
    })
    await flushPromises()

    const checkbox = wrapper.get('[data-testid="usage-filter-refusal-only"]')
    expect(wrapper.find('button.btn-danger').exists()).toBe(true)
    await checkbox.trigger('change')
    expect(modelValue.stop_reason).toBe('refusal')
    expect(wrapper.emitted('change')).toHaveLength(1)
    expect(wrapper.find('button.btn-danger').exists()).toBe(false)

    await checkbox.trigger('change')
    expect(modelValue.stop_reason).toBeUndefined()
    expect(wrapper.emitted('change')).toHaveLength(2)
    expect(wrapper.find('button.btn-danger').exists()).toBe(true)
    wrapper.unmount()
  })
})
