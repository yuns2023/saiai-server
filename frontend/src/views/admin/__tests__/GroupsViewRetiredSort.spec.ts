import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'

const groupsApi = vi.hoisted(() => ({
  list: vi.fn(),
  create: vi.fn(),
  update: vi.fn(),
  delete: vi.fn(),
  getAll: vi.fn(),
  getUsageSummary: vi.fn(),
  getCapacitySummary: vi.fn(),
  updateSortOrder: vi.fn()
}))
const appStore = vi.hoisted(() => ({ showError: vi.fn(), showSuccess: vi.fn() }))

vi.mock('@/api/admin', () => ({
  adminAPI: {
    groups: groupsApi,
    accessLevels: { list: vi.fn().mockResolvedValue([]) },
    accounts: { list: vi.fn().mockResolvedValue({ items: [], total: 0 }), getById: vi.fn() }
  }
}))
vi.mock('@/composables/useAntigravitySwitch', () => ({ loadAntigravityPlatformSwitch: async () => false }))
vi.mock('@/stores/app', () => ({ useAppStore: () => appStore }))
vi.mock('@/stores/onboarding', () => ({ useOnboardingStore: () => ({ isCurrentStep: () => false, nextStep: vi.fn() }) }))
vi.mock('@/composables/usePersistedPageSize', () => ({ getPersistedPageSize: () => 20 }))
vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return { ...actual, useI18n: () => ({ t: (key: string, p?: Record<string, unknown>) => (p ? `${key}:${JSON.stringify(p)}` : key), te: () => false }) }
})

import GroupsView from '../GroupsView.vue'

const stubs = {
  AppLayout: { template: '<div><slot /></div>' },
  TablePageLayout: { template: '<div><slot name="filters" /><slot name="table" /><slot name="pagination" /></div>' },
  DataTable: {
    props: ['data', 'columns', 'loading'],
    template:
      '<div><div v-for="row in data" :key="row.id" class="row" :data-id="row.id"><template v-for="col in columns" :key="col.key"><slot :name="`cell-${col.key}`" :row="row" :value="row[col.key]" /></template></div></div>'
  },
  BaseDialog: { props: ['show', 'title'], template: '<div v-if="show" class="dialog"><slot /><slot name="footer" /></div>' },
  ConfirmDialog: true,
  Pagination: true,
  EmptyState: true,
  Select: true,
  PlatformIcon: true,
  Icon: true,
  GroupRateMultipliersModal: true,
  ModerationPolicyEditor: true,
  ClaudeEntrypointPolicyEditor: true,
  GroupCapacityBadge: true,
  VueDraggable: { props: ['modelValue'], template: '<div class="draggable"><div v-for="g in modelValue" :key="g.id" class="sort-item" :data-id="g.id">{{ g.name }}</div></div>' },
  RouterLink: true
}

function group(over: Record<string, unknown> = {}) {
  return {
    id: 21,
    name: 'T2-Max',
    description: '',
    platform: 'anthropic',
    rate_multiplier: 1.6,
    is_exclusive: false,
    hosted_usage_enabled: false,
    market_tier: true,
    market_plan: 'max',
    market_pricing: 'fixed',
    market_ask_min: null,
    market_ask_max: null,
    market_ask_step: null,
    show_account_quota: false,
    status: 'active',
    required_level_id: null,
    subscription_type: 'standard',
    fallback_group_id: null,
    fallback_group_id_on_invalid_request: null,
    model_routing: null,
    model_routing_enabled: false,
    ...over
  }
}


describe('GroupsView: sort order skips retired-platform groups', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    groupsApi.list.mockResolvedValue({ items: [], total: 0, page: 1, page_size: 20, pages: 1 })
    groupsApi.getUsageSummary.mockResolvedValue([])
    groupsApi.getCapacitySummary.mockResolvedValue([])
    groupsApi.updateSortOrder.mockResolvedValue(undefined)
    groupsApi.getAll.mockResolvedValue([
      group({ id: 1, name: 'claude', platform: 'anthropic', sort_order: 30 }),
      group({ id: 2, name: 'legacy', platform: 'gemini', sort_order: 10 }),
      group({ id: 3, name: 'codex', platform: 'openai', sort_order: 20 })
    ])
  })

  it('lists only supported groups and never submits the gemini group', async () => {
    const w = mount(GroupsView, { global: { stubs } })
    await flushPromises()
    const open = w.findAll('button').find((b) => b.text().includes('admin.groups.sortOrder'))
    await open!.trigger('click')
    await flushPromises()
    expect(w.findAll('.sort-item').map((e) => e.attributes('data-id'))).toEqual(['3', '1'])
    const save = w.findAll('.dialog button').find((b) => b.text().includes('common.save'))
    await save!.trigger('click')
    await flushPromises()
    expect(groupsApi.updateSortOrder).toHaveBeenCalledTimes(1)
    const updates = groupsApi.updateSortOrder.mock.calls[0][0] as Array<{ id: number; sort_order: number }>
    expect(updates).toEqual([{ id: 3, sort_order: 0 }, { id: 1, sort_order: 10 }])
    expect(updates.some((u) => u.id === 2)).toBe(false)
  })
})
