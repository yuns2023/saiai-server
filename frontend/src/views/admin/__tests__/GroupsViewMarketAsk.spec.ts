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
  Select: {
    props: ['modelValue', 'options', 'disabled'],
    emits: ['update:modelValue'],
    template:
      '<select class="select-stub" :value="modelValue ?? \'\'" :disabled="disabled" @change="$emit(\'update:modelValue\', $event.target.value)"><option v-for="o in (options || [])" :key="String(o.value)" :value="o.value">{{ o.label }}</option></select>'
  },
  PlatformIcon: true,
  Icon: true,
  GroupRateMultipliersModal: true,
  ModerationPolicyEditor: true,
  ClaudeEntrypointPolicyEditor: true,
  GroupCapacityBadge: true,
  VueDraggable: true,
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

const ASK = group({ id: 31, name: 'T3-自由', rate_multiplier: 1, market_pricing: 'ask', market_ask_min: '0.2000', market_ask_max: '0.6000', market_ask_step: '0.0500' })

async function mountView(rows = [group(), ASK]) {
  groupsApi.list.mockResolvedValue({ items: rows, total: rows.length, page: 1, page_size: 20, pages: 1 })
  const w = mount(GroupsView, { global: { stubs } })
  await flushPromises()
  return w
}

type W = Awaited<ReturnType<typeof mountView>>
const row = (w: W, id: number) => w.get(`.row[data-id="${id}"]`)

async function openEdit(w: W, id: number) {
  const edit = row(w, id).findAll('button').find((b) => b.text().includes('common.edit'))
  await edit!.trigger('click')
  await flushPromises()
}

async function openCreateAsk(w: W) {
  const createButton = w.findAll('button').find((b) => b.text().includes('admin.groups.createGroup'))
  await createButton!.trigger('click')
  await w.get('#create-group-form [data-tour=group-form-name]').setValue('T3-自由')
  await w.get('#create-group-form [data-testid=market-tier-checkbox]').setValue(true)
  await w.get('#create-group-form [data-testid=market-pricing-ask]').setValue(true)
}

describe('GroupsView: free-price (ask) tiers', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    groupsApi.getUsageSummary.mockResolvedValue([])
    groupsApi.getCapacitySummary.mockResolvedValue([])
    groupsApi.getAll.mockResolvedValue([])
    groupsApi.update.mockResolvedValue(group())
    groupsApi.create.mockResolvedValue(group())
  })

  it('the list badges an ask tier with its range and disables its rate overrides', async () => {
    const w = await mountView()
    expect(row(w, 31).get('[data-testid=market-ask-badge]').text()).toBe('market.groupTier.askBadge:{"min":"0.20","max":"0.60"}')
    expect(row(w, 21).find('[data-testid=market-ask-badge]').exists()).toBe(false)
    const overrides = row(w, 31).get('[data-testid=group-rate-overrides]')
    expect((overrides.element as HTMLButtonElement).disabled).toBe(true)
    expect(overrides.attributes('title')).toBe('market.groupTier.askOverrideDisabled')
    expect((row(w, 21).get('[data-testid=group-rate-overrides]').element as HTMLButtonElement).disabled).toBe(false)
  })

  it('create: the pricing choice shows only on a tier; fixed stays the default and sends no pricing fields', async () => {
    const w = await mountView()
    const createButton = w.findAll('button').find((b) => b.text().includes('admin.groups.createGroup'))
    await createButton!.trigger('click')
    await w.get('#create-group-form [data-tour=group-form-name]').setValue('T1')
    expect(w.find('#create-group-form [data-testid=market-pricing-section]').exists()).toBe(false)
    await w.get('#create-group-form [data-testid=market-tier-checkbox]').setValue(true)
    expect((w.get('#create-group-form [data-testid=market-pricing-fixed]').element as HTMLInputElement).checked).toBe(true)
    await w.get('#create-group-form [data-testid=market-plan-input]').setValue('pro')
    await w.get('#create-group-form').trigger('submit')
    await flushPromises()
    const body = groupsApi.create.mock.calls[0][0]
    expect(body).toMatchObject({ market_tier: true, market_plan: 'pro' })
    for (const k of ['market_pricing', 'market_ask_min', 'market_ask_max', 'market_ask_step']) expect(body).not.toHaveProperty(k)
  })

  it('create ask: needs a 套餐 and a valid range; sends market_pricing ask with normalised bounds and no routing', async () => {
    const w = await mountView()
    await openCreateAsk(w)
    expect(w.get('#create-group-form [data-testid=market-ask-needs-plan]').text()).toBe('market.groupTier.askNeedsPlan')
    expect(w.get('#create-group-form [data-testid=rate-ask-hint]').text()).toBe('market.groupTier.askRateIgnored')
    expect(w.get('#create-group-form [data-testid=model-routing-ask-disabled]').text()).toBe('market.groupTier.askRoutingDisabled')
    expect((w.get('#create-group-form [data-testid=model-routing-toggle]').element as HTMLButtonElement).disabled).toBe(true)

    await w.get('#create-group-form').trigger('submit')
    await flushPromises()
    expect(groupsApi.create).not.toHaveBeenCalled()
    expect(appStore.showError).toHaveBeenLastCalledWith('market.groupTier.askNeedsPlan')

    await w.get('#create-group-form [data-testid=market-plan-input]').setValue('max')
    await w.get('#create-group-form [data-testid=market-ask-min]').setValue('0.5')
    await w.get('#create-group-form [data-testid=market-ask-max]').setValue('0.2')
    await w.get('#create-group-form [data-testid=market-ask-step]').setValue('0.05')
    expect(w.get('#create-group-form [data-testid=market-ask-range-invalid]').text()).toBe('market.groupTier.askRangeOrder')
    await w.get('#create-group-form').trigger('submit')
    await flushPromises()
    expect(groupsApi.create).not.toHaveBeenCalled()

    await w.get('#create-group-form [data-testid=market-ask-max]').setValue('0.60001')
    expect(w.get('#create-group-form [data-testid=market-ask-range-invalid]').text()).toBe('market.groupTier.askRangeInvalid:{"field":"market.groupTier.askMax"}')
    await w.get('#create-group-form [data-testid=market-ask-step]').setValue('0')
    await w.get('#create-group-form [data-testid=market-ask-max]').setValue('0.6')
    expect(w.get('#create-group-form [data-testid=market-ask-range-invalid]').text()).toBe('market.groupTier.askRangeInvalid:{"field":"market.groupTier.askStep"}')

    await w.get('#create-group-form [data-testid=market-ask-min]').setValue('0.2000')
    await w.get('#create-group-form [data-testid=market-ask-step]').setValue('0.050')
    expect(w.find('#create-group-form [data-testid=market-ask-range-invalid]').exists()).toBe(false)
    await w.get('#create-group-form').trigger('submit')
    await flushPromises()
    expect(groupsApi.create).toHaveBeenCalledTimes(1)
    expect(groupsApi.create.mock.calls[0][0]).toMatchObject({
      market_tier: true,
      market_plan: 'max',
      market_pricing: 'ask',
      market_ask_min: '0.2',
      market_ask_max: '0.6',
      market_ask_step: '0.05',
      model_routing_enabled: false,
      model_routing: null,
      copy_accounts_from_group_ids: []
    })
  })

  it('edit ask: pricing is read-only, demoting and routing are disabled, only changed bounds are sent', async () => {
    const w = await mountView()
    await openEdit(w, 31)
    const pricing = w.get('#edit-group-form [data-testid=market-pricing-readonly]')
    expect((pricing.element as HTMLSelectElement).disabled).toBe(true)
    expect((pricing.element as HTMLSelectElement).value).toBe('ask')
    expect(w.get('#edit-group-form [data-testid=market-pricing-immutable]').text()).toBe('market.groupTier.pricingImmutable')
    expect(w.get('#edit-group-form [data-testid=rate-ask-hint]').text()).toBe('market.groupTier.askRateIgnored')
    expect((w.get('#edit-group-form [data-testid=market-tier-checkbox]').element as HTMLInputElement).disabled).toBe(true)
    expect(w.get('#edit-group-form [data-testid=market-ask-demote-disabled]').text()).toBe('market.groupTier.askDemoteDisabled')
    expect((w.get('#edit-group-form [data-testid=model-routing-toggle]').element as HTMLButtonElement).disabled).toBe(true)
    expect((w.get('#edit-group-form [data-testid=market-ask-min]').element as HTMLInputElement).value).toBe('0.20')

    // Unchanged: no bound and never market_pricing.
    await w.get('#edit-group-form').trigger('submit')
    await flushPromises()
    const first = groupsApi.update.mock.calls[0][1]
    for (const k of ['market_pricing', 'market_ask_min', 'market_ask_max', 'market_ask_step', 'market_tier']) expect(first).not.toHaveProperty(k)
    expect(first).toMatchObject({ model_routing_enabled: false, model_routing: null })

    await openEdit(w, 31)
    await w.get('#edit-group-form [data-testid=market-ask-max]').setValue('0.5')
    await w.get('#edit-group-form').trigger('submit')
    await flushPromises()
    const second = groupsApi.update.mock.calls[1][1]
    expect(second).toMatchObject({ market_ask_max: '0.5' })
    expect(second).not.toHaveProperty('market_ask_min')
    expect(second).not.toHaveProperty('market_ask_step')

    await openEdit(w, 31)
    await w.get('#edit-group-form [data-testid=market-ask-step]').setValue('')
    await w.get('#edit-group-form').trigger('submit')
    await flushPromises()
    expect(groupsApi.update).toHaveBeenCalledTimes(2)
    expect(appStore.showError).toHaveBeenLastCalledWith('market.groupTier.askRangeInvalid:{"field":"market.groupTier.askStep"}')
  })

  it('edit ask: the 套餐 may change but not be cleared (refused here with a plain reason)', async () => {
    const w = await mountView()
    await openEdit(w, 31)
    await w.get('#edit-group-form [data-testid=market-plan-input]').setValue('')
    expect(w.get('#edit-group-form [data-testid=market-ask-needs-plan]').text()).toBe('market.groupTier.askNeedsPlan')
    await w.get('#edit-group-form').trigger('submit')
    await flushPromises()
    expect(groupsApi.update).not.toHaveBeenCalled()
    expect(appStore.showError).toHaveBeenLastCalledWith('market.groupTier.askNeedsPlan')
    await w.get('#edit-group-form [data-testid=market-plan-input]').setValue('ultra')
    await w.get('#edit-group-form').trigger('submit')
    await flushPromises()
    expect(groupsApi.update.mock.calls[0][1]).toMatchObject({ market_plan: 'ultra' })
  })

  it('the rate column shows no rate for an ask tier', async () => {
    const w = await mountView()
    expect(row(w, 31).get('[data-testid=group-rate-ask]').text()).toBe('—')
    expect(row(w, 21).find('[data-testid=group-rate-ask]').exists()).toBe(false)
  })

  it('edit fixed tier: pricing shows read-only as fixed and the range is not offered', async () => {
    const w = await mountView()
    await openEdit(w, 21)
    expect((w.get('#edit-group-form [data-testid=market-pricing-readonly]').element as HTMLSelectElement).value).toBe('fixed')
    expect(w.find('#edit-group-form [data-testid=market-ask-min]').exists()).toBe(false)
    expect((w.get('#edit-group-form [data-testid=market-tier-checkbox]').element as HTMLInputElement).disabled).toBe(false)
    expect((w.get('#edit-group-form [data-testid=model-routing-toggle]').element as HTMLButtonElement).disabled).toBe(false)
  })

  it('server refusals of free pricing are shown in plain words', async () => {
    const w = await mountView()
    for (const reason of ['MARKET_PRICING_IMMUTABLE', 'MARKET_ASK_RANGE_INVALID', 'MARKET_ASK_ROUTING_FORBIDDEN', 'MARKET_ASK_OVERRIDE_FORBIDDEN', 'MARKET_ASK_ADMIN_MEMBER_FORBIDDEN']) {
      groupsApi.update.mockRejectedValueOnce({ status: 400, reason, message: 'x' })
      await openEdit(w, 31)
      await w.get('#edit-group-form').trigger('submit')
      await flushPromises()
      expect(appStore.showError).toHaveBeenLastCalledWith(`market.errors.${reason}`)
    }
    groupsApi.create.mockRejectedValueOnce({ status: 400, reason: 'MARKET_ASK_RANGE_INVALID', message: 'x' })
    await openCreateAsk(w)
    await w.get('#create-group-form [data-testid=market-plan-input]').setValue('max')
    await w.get('#create-group-form [data-testid=market-ask-min]').setValue('0.2')
    await w.get('#create-group-form [data-testid=market-ask-max]').setValue('0.6')
    await w.get('#create-group-form [data-testid=market-ask-step]').setValue('0.05')
    await w.get('#create-group-form').trigger('submit')
    await flushPromises()
    expect(appStore.showError).toHaveBeenLastCalledWith('market.errors.MARKET_ASK_RANGE_INVALID')
  })

  it('create ask on OpenAI/Codex: selects codex_plus preset and submits ask range cleanly', async () => {
    const w = await mountView()
    const createButton = w.findAll('button').find((b) => b.text().includes('admin.groups.createGroup'))
    await createButton!.trigger('click')
    await w.get('#create-group-form [data-tour=group-form-name]').setValue('Codex Ask')
    await w.get('#create-group-form [data-tour=group-form-platform]').setValue('openai')
    await flushPromises()
    await w.get('#create-group-form [data-testid=market-tier-checkbox]').setValue(true)
    await w.get('#create-group-form [data-testid=market-pricing-ask]').setValue(true)
    await w.get('#create-group-form [data-testid=market-plan-preset-codex_plus]').trigger('click')
    await w.get('#create-group-form [data-testid=market-ask-min]').setValue('0.10')
    await w.get('#create-group-form [data-testid=market-ask-max]').setValue('0.40')
    await w.get('#create-group-form [data-testid=market-ask-step]').setValue('0.02')
    await w.get('#create-group-form').trigger('submit')
    await flushPromises()
    expect(groupsApi.create).toHaveBeenCalledWith(
      expect.objectContaining({
        platform: 'openai',
        market_tier: true,
        market_plan: 'codex_plus',
        market_pricing: 'ask',
        market_ask_min: '0.1',
        market_ask_max: '0.4',
        market_ask_step: '0.02'
      })
    )
  })
})
