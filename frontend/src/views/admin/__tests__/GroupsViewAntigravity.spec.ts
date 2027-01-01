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
vi.mock('@/stores/app', () => ({ useAppStore: () => appStore }))
const switches = vi.hoisted(() => ({ load: vi.fn() }))
vi.mock('@/composables/useAntigravitySwitch', () => ({ loadAntigravityPlatformSwitch: switches.load }))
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
  Select: {
    props: ['options', 'modelValue'],
    template: '<div class="select-stub" :data-options="(options || []).map((o) => o.value).join(\',\')"></div>'
  },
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


import { antigravityPlatformEnabled } from '@/utils/platforms'

const groups = [
  group({ id: 1, name: 'claude', platform: 'anthropic', sort_order: 30 }),
  group({ id: 4, name: 'agy-self', platform: 'antigravity', sort_order: 5, market_tier: false }),
  group({ id: 3, name: 'codex', platform: 'openai', sort_order: 20 })
]

async function openSort(w: ReturnType<typeof mount>) {
  const open = w.findAll('button').find((b) => b.text().includes('admin.groups.sortOrder'))
  await open!.trigger('click')
  await flushPromises()
  return w.findAll('.sort-item').map((e) => e.attributes('data-id'))
}

describe('GroupsView: antigravity follows the server platform switch', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    antigravityPlatformEnabled.value = false
    groupsApi.list.mockResolvedValue({ items: groups, total: 3, page: 1, page_size: 20, pages: 1 })
    groupsApi.getUsageSummary.mockResolvedValue([])
    groupsApi.getCapacitySummary.mockResolvedValue([])
    groupsApi.getAll.mockResolvedValue(groups)
  })

  it('switch off (or unreadable): antigravity is not offered and its group stays read-only', async () => {
    switches.load.mockImplementation(async () => {
      antigravityPlatformEnabled.value = false
      return false
    })
    const w = mount(GroupsView, { global: { stubs } })
    await flushPromises()
    expect(switches.load).toHaveBeenCalledTimes(1)
    const options = w.findAll('.select-stub').map((e) => e.attributes('data-options'))
    expect(options.some((o) => o?.includes('antigravity'))).toBe(false)
    expect(await openSort(w)).toEqual(['3', '1'])
  })

  it('switch on: antigravity is offered for new groups and its group is sortable', async () => {
    switches.load.mockImplementation(async () => {
      antigravityPlatformEnabled.value = true
      return true
    })
    const w = mount(GroupsView, { global: { stubs } })
    await flushPromises()
    const options = w.findAll('.select-stub').map((e) => e.attributes('data-options'))
    expect(options.some((o) => o?.endsWith('anthropic,openai,antigravity'))).toBe(true)
    expect(await openSort(w)).toEqual(['4', '3', '1'])
    antigravityPlatformEnabled.value = false
  })

  it('switch on: hosted usage and market tier are both shown for antigravity groups with mutually exclusive eligibility', async () => {
    switches.load.mockImplementation(async () => {
      antigravityPlatformEnabled.value = true
      return true
    })
    const agyExclusive = group({
      id: 4,
      name: 'agy-hosted-candidate',
      platform: 'antigravity',
      is_exclusive: true,
      subscription_type: 'standard',
      rate_multiplier: 0,
      hosted_usage_enabled: false,
      market_tier: false
    })
    const agyMarketCandidate = group({
      id: 5,
      name: 'agy-market-candidate',
      platform: 'antigravity',
      is_exclusive: false,
      subscription_type: 'standard',
      rate_multiplier: 1.2,
      hosted_usage_enabled: false,
      market_tier: false,
      market_plan: null
    })
    groupsApi.list.mockResolvedValue({ items: [agyExclusive, agyMarketCandidate], total: 2, page: 1, page_size: 20, pages: 1 })
    groupsApi.getAll.mockResolvedValue([agyExclusive, agyMarketCandidate])

    const w = mount(GroupsView, { global: { stubs } })
    await flushPromises()
    const editButtons = w.findAll('button').filter((b) => b.text().includes('common.edit'))
    expect(editButtons).toHaveLength(2)

    // Rate 0 exclusive group: hosted usage enabled, market tier section visible but checkbox disabled
    await editButtons[0]!.trigger('click')
    await flushPromises()
    const hostedCheckbox = w.find('[data-testid="hosted-usage-checkbox"]')
    expect(hostedCheckbox.exists()).toBe(true)
    expect((hostedCheckbox.element as HTMLInputElement).disabled).toBe(false)
    expect(w.find('[data-testid="market-tier-section"]').exists()).toBe(true)
    expect((w.get('[data-testid="market-tier-checkbox"]').element as HTMLInputElement).disabled).toBe(true)
    await w.findAll('button').find((b) => b.text().includes('common.cancel'))!.trigger('click')
    await flushPromises()

    // Rate > 0 non-hosted standard group: market tier enabled with Antigravity plan presets
    await editButtons[1]!.trigger('click')
    await flushPromises()
    const tierCheckbox = w.get('[data-testid="market-tier-checkbox"]')
    expect((tierCheckbox.element as HTMLInputElement).disabled).toBe(false)
    await tierCheckbox.setValue(true)
    await flushPromises()
    expect(w.find('[data-testid="market-plan-preset-agy_standard"]').exists()).toBe(true)
    expect(w.find('[data-testid="market-plan-preset-agy_pro"]').exists()).toBe(true)
    expect(w.find('[data-testid="market-plan-preset-agy_ultra"]').exists()).toBe(true)
    antigravityPlatformEnabled.value = false
  })
})
