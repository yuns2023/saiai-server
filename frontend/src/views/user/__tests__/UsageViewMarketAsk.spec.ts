import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { nextTick } from 'vue'

import UsageView from '../UsageView.vue'

const { query, getStatsByDateRange, getUsageGroups, list } = vi.hoisted(() => ({
  query: vi.fn(),
  getStatsByDateRange: vi.fn(),
  getUsageGroups: vi.fn(),
  list: vi.fn()
}))

vi.mock('@/api', () => ({ usageAPI: { query, getStatsByDateRange, getUsageGroups }, keysAPI: { list } }))
vi.mock('@/stores/app', () => ({ useAppStore: () => ({ showError: vi.fn(), showWarning: vi.fn(), showSuccess: vi.fn(), showInfo: vi.fn() }) }))
vi.mock('vue-router', async () => {
  const actual = await vi.importActual<typeof import('vue-router')>('vue-router')
  return { ...actual, useRoute: () => ({ query: {} }) }
})
vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return { ...actual, useI18n: () => ({ t: (key: string) => key }) }
})

const base = {
  actual_cost: 0.1, billing_type: 0, subscription_id: null, total_cost: 0.2, model_rate_multiplier: 1,
  input_cost: 0.1, output_cost: 0.1, cache_creation_cost: 0, cache_creation_5m_cost: 0, cache_creation_1h_cost: 0, cache_read_cost: 0,
  input_tokens: 10, output_tokens: 10, cache_creation_tokens: 0, cache_read_tokens: 0, cache_creation_5m_tokens: 0, cache_creation_1h_tokens: 0,
  image_count: 0, image_size: null, first_token_ms: null, duration_ms: 1, created_at: '2026-11-28T00:00:00Z', model: 'claude'
}

describe('user UsageView: lines sold on a free-price tier', () => {
  beforeEach(() => {
    query.mockReset()
    getUsageGroups.mockResolvedValue([])
    getStatsByDateRange.mockResolvedValue({ total_requests: 1, total_tokens: 20, total_cost: 0.2, avg_duration_ms: 1 })
    list.mockResolvedValue({ items: [] })
    vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockReturnValue({ x: 0, y: 0, top: 20, left: 20, right: 120, bottom: 40, width: 100, height: 20, toJSON: () => ({}) } as DOMRect)
    ;(globalThis as any).ResizeObserver = class {
      observe() {}
      disconnect() {}
    }
  })

  it('an ask line shows the multiplier with 4 decimals labelled 成交价; other lines keep 2 decimals and 倍率', async () => {
    query.mockResolvedValue({ items: [{ ...base, request_id: 'r1', rate_multiplier: 0.125, market_pricing_mode: 'ask' }], total: 1, pages: 1 })
    const wrapper = mount(UsageView, {
      global: { stubs: { AppLayout: { template: '<div><slot /></div>' }, TablePageLayout: { template: '<div><slot name="actions" /><slot name="filters" /><slot name="table" /><slot /></div>' }, Pagination: true, EmptyState: true, Select: true, DateRangePicker: true, Icon: true, Teleport: true } }
    })
    await flushPromises()
    const state = (wrapper.vm as any).$?.setupState
    state.tooltipData = { ...base, request_id: 'r1', rate_multiplier: 0.125, market_pricing_mode: 'ask' }
    state.tooltipVisible = true
    await nextTick()
    expect(wrapper.get('[data-testid=usage-rate-label]').text()).toBe('usage.dealPrice')
    expect(wrapper.get('[data-testid=usage-rate-value]').text()).toBe('0.1250x')

    for (const mode of ['fixed', null, undefined]) {
      state.tooltipData = { ...base, request_id: 'r2', rate_multiplier: 1.6, market_pricing_mode: mode }
      await nextTick()
      expect(wrapper.get('[data-testid=usage-rate-label]').text()).toBe('usage.rate')
      expect(wrapper.get('[data-testid=usage-rate-value]').text()).toBe('1.60x')
    }
  })
})
