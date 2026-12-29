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
  return { ...actual, useI18n: () => ({ t: (key: string) => key, te: () => false }) }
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
  VueDraggable: true,
  RouterLink: true
}

function makeGroup(over: Record<string, unknown> = {}) {
  return {
    id: 1,
    name: 'Claude-Group',
    description: '',
    platform: 'anthropic',
    rate_multiplier: 1,
    is_exclusive: false,
    hosted_usage_enabled: false,
    market_tier: false,
    market_plan: null,
    show_account_quota: false,
    status: 'active',
    required_level_id: null,
    subscription_type: 'standard',
    claude_code_only: false,
    allow_claude_context_1m_beta: false,
    claude_oauth_request_gate_disabled: false,
    disable_long_session_failover: false,
    claude_environment_mode: 'off',
    claude_environment_rewrite: false,
    fallback_group_id: null,
    fallback_group_id_on_invalid_request: null,
    model_routing: null,
    ...over
  }
}

describe('GroupsView: disable_long_session_failover toggle', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    groupsApi.getUsageSummary.mockResolvedValue([])
    groupsApi.getCapacitySummary.mockResolvedValue([])
    groupsApi.getAll.mockResolvedValue([])
    groupsApi.update.mockResolvedValue(makeGroup())
  })

  it('shows toggle for anthropic group edit and submits toggled value', async () => {
    groupsApi.list.mockResolvedValue({
      items: [makeGroup({ id: 10, disable_long_session_failover: false })],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1
    })
    const w = mount(GroupsView, { global: { stubs } })
    await flushPromises()

    const editBtn = w.get('.row[data-id="10"]').findAll('button').find((b) => b.text().includes('common.edit'))
    await editBtn!.trigger('click')
    await flushPromises()

    const toggle = w.get('[data-testid="edit-disable-long-session-failover"]')
    expect(toggle.attributes('aria-pressed')).toBe('false')
    await toggle.trigger('click')
    expect(toggle.attributes('aria-pressed')).toBe('true')

    const form = w.get('.dialog form')
    await form.trigger('submit')
    await flushPromises()

    expect(groupsApi.update).toHaveBeenCalledTimes(1)
    expect(groupsApi.update.mock.calls[0][1]).toMatchObject({ disable_long_session_failover: true })
  })

  it('hides toggle for openai group edit', async () => {
    groupsApi.list.mockResolvedValue({
      items: [makeGroup({ id: 11, platform: 'openai', disable_long_session_failover: false })],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1
    })
    const w = mount(GroupsView, { global: { stubs } })
    await flushPromises()

    const editBtn = w.get('.row[data-id="11"]').findAll('button').find((b) => b.text().includes('common.edit'))
    await editBtn!.trigger('click')
    await flushPromises()

    expect(w.find('[data-testid="edit-disable-long-session-failover"]').exists()).toBe(false)
  })
})
