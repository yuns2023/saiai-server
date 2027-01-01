import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import HostedApplicationsView from '../HostedApplicationsView.vue'

const { list, approve, reject, getAll, groupsGetAll, getSettings, showError, showSuccess, store } = vi.hoisted(() => ({
  list: vi.fn(),
  approve: vi.fn(),
  reject: vi.fn(),
  getAll: vi.fn(),
  groupsGetAll: vi.fn(),
  getSettings: vi.fn(),
  showError: vi.fn(),
  showSuccess: vi.fn(),
  store: { hostedSelfOnboardEnabled: true }
}))
vi.mock('@/api/client', () => ({ apiClient: {} }))
vi.mock('@/components/layout/AppLayout.vue', () => ({ default: { template: '<div><slot /></div>' } }))
vi.mock('@/components/layout/TablePageLayout.vue', () => ({ default: { template: '<div><slot name="filters" /><slot name="table" /><slot name="pagination" /></div>' } }))
vi.mock('@/components/common/Pagination.vue', () => ({ default: { template: '<div />' } }))
vi.mock('@/components/icons/Icon.vue', () => ({ default: { template: '<i />' } }))
// A native <select> stand-in so tests can pick a proxy.
vi.mock('@/components/common/Select.vue', () => ({
  default: {
    props: ['modelValue', 'options'],
    emits: ['update:modelValue', 'change'],
    template:
      '<select :value="modelValue ?? \'\'" @change="$emit(\'update:modelValue\', $event.target.value === \'\' || isNaN(Number($event.target.value)) ? $event.target.value : Number($event.target.value)); $emit(\'change\')"><option value=""></option><option v-for="o in options" :key="String(o.value)" :value="o.value">{{ o.label }}</option></select>'
  }
}))
vi.mock('@/components/common/BaseDialog.vue', () => ({
  default: { props: ['show', 'title'], template: '<div v-if="show" class="dialog"><h3>{{ title }}</h3><slot /><slot name="footer" /></div>' }
}))
vi.mock('@/components/common/DataTable.vue', () => ({
  default: {
    props: ['data', 'columns', 'loading'],
    template:
      '<div><div v-for="row in data" :key="row.id" class="row" :data-id="row.id"><template v-for="col in columns" :key="col.key"><slot :name="`cell-${col.key}`" :row="row" :value="row[col.key]" /></template></div><slot v-if="!data.length" name="empty" /></div>'
  }
}))
vi.mock('@/utils/format', () => ({ formatDateTime: (s: string) => s }))
vi.mock('@/composables/usePersistedPageSize', () => ({ getPersistedPageSize: () => 20 }))
vi.mock('@/api/admin', () => ({
  adminAPI: { hostedApplications: { list, approve, reject }, proxies: { getAll }, groups: { getAll: groupsGetAll }, settings: { getSettings } }
}))
vi.mock('@/stores/app', () => ({ useAppStore: () => ({ showError, showSuccess }) }))
vi.mock('@/stores/adminSettings', () => ({ useAdminSettingsStore: () => store }))
vi.mock('vue-i18n', () => ({
  useI18n: () => ({
    t: (key: string, params?: Record<string, unknown>) => (params ? `${key} ${JSON.stringify(params)}` : key),
    te: (key: string) =>
      key.startsWith('admin.hostedApplications.statuses.') ||
      key.startsWith('admin.hostedApplications.errors.SELF_ONBOARD_') ||
      key.startsWith('admin.hostedApplications.errors.UPSTREAM_') ||
      key.startsWith('admin.hostedApplications.errors.GROUP_PLATFORM_') ||
      key.startsWith('admin.hostedApplications.errors.MARKET_PLAN_')
  })
}))

const withProxy = {
  id: 1, status: 'pending', display_name: '我的 Max 号', upstream_email: 'owner@example.com',
  proxy_display: 'socks5h://proxy.example.com:1080', reject_reason: '', account_id: null,
  created_at: '2026-11-18T01:00:00Z', reviewed_at: null,
  user_id: 42, user_email: 'alice@example.com', proxy_protocol: 'socks5h', proxy_host: 'proxy.example.com', proxy_port: 1080, has_proxy_auth: true
}
const withoutProxy = { ...withProxy, id: 2, proxy_display: '', proxy_protocol: '', proxy_host: '', proxy_port: 0, has_proxy_auth: false }
const approvedRow = { ...withProxy, id: 3, status: 'approved', account_id: 77, reviewed_at: '2026-11-18T02:00:00Z' }

/** Market tiers behind the 共享套餐 choices: only active Claude tiers with a plan count, each plan once. */
const planGroups = [
  { id: 3, name: 'T1-Pro', platform: 'anthropic', status: 'active', rate_multiplier: 1.2, market_tier: true, market_plan: 'pro' },
  { id: 4, name: 'T2-Max', platform: 'anthropic', status: 'active', rate_multiplier: 1.6, market_tier: true, market_plan: 'max' },
  { id: 5, name: 'T2-Max-B', platform: 'anthropic', status: 'active', rate_multiplier: 1.8, market_tier: true, market_plan: 'max' },
  { id: 6, name: 'T3-Ultra-off', platform: 'anthropic', status: 'inactive', rate_multiplier: 2, market_tier: true, market_plan: 'ultra' },
  { id: 7, name: 'no-plan tier', platform: 'anthropic', status: 'active', rate_multiplier: 1, market_tier: true, market_plan: null },
  { id: 8, name: 'plain', platform: 'anthropic', status: 'active', rate_multiplier: 1, market_tier: false, market_plan: 'stale' },
  { id: 9, name: 'oai', platform: 'openai', status: 'active', rate_multiplier: 1, market_tier: true, market_plan: 'oai' }
]

const settings = {
  hosted_self_onboard_enabled: true,
  hosted_self_onboard_default_concurrency: 4,
  hosted_self_onboard_default_priority: 2,
  hosted_self_onboard_default_device_limit: 6,
  hosted_self_onboard_default_admissions_per_cycle: 2,
  hosted_self_onboard_default_interval_hours: 12
}

async function mountView() {
  const w = mount(HostedApplicationsView, { global: { stubs: { RouterLink: { props: ['to'], template: '<a :href="to"><slot /></a>' } } } })
  await flushPromises()
  return w
}

function row(w: Awaited<ReturnType<typeof mountView>>, id: number) {
  return w.get(`.row[data-id="${id}"]`)
}

beforeEach(() => {
  vi.clearAllMocks()
  store.hostedSelfOnboardEnabled = true
  list.mockResolvedValue({ items: [structuredClone(withProxy), structuredClone(withoutProxy), structuredClone(approvedRow)], total: 3, page: 1, page_size: 20, pages: 1 })
  getAll.mockResolvedValue([{ id: 8, name: 'HK-1', protocol: 'socks5', host: 'hk.example.com', port: 1080, status: 'active' }])
  getSettings.mockResolvedValue(structuredClone(settings))
  groupsGetAll.mockResolvedValue(structuredClone(planGroups))
})

describe('Hosting applications (admin)', () => {
  it('lists pending applications by default with applicant, proxy and result', async () => {
    const w = await mountView()
    expect(list).toHaveBeenCalledWith(1, 20, { status: 'pending' })
    expect(row(w, 1).text()).toContain('alice@example.com')
    expect(row(w, 1).text()).toContain('owner@example.com')
    expect(row(w, 1).text()).toContain('socks5h://proxy.example.com:1080')
    expect(row(w, 1).text()).toContain('admin.hostedApplications.proxyAuth')
    expect(row(w, 2).text()).toContain('admin.hostedApplications.noProxy')
    const link = row(w, 3).get('[data-testid=account-link]')
    expect(link.attributes('href')).toBe('/admin/accounts')
    expect(link.text()).toContain('77')
    // Only pending rows have actions.
    expect(row(w, 3).find('[data-testid=approve]').exists()).toBe(false)
  })

  it('prefills the approve dialog from the settings and uses the submitted proxy when there is one', async () => {
    approve.mockResolvedValue({ application: { ...withProxy, status: 'approved', account_id: 91 }, account_id: 91, group_id: 15 })
    const w = await mountView()
    await row(w, 1).get('[data-testid=approve]').trigger('click')
    expect((w.get('[data-testid=mode-submitted]').element as HTMLInputElement).checked).toBe(true)
    expect((w.get('[data-testid=field-concurrency]').element as HTMLInputElement).value).toBe('4')
    expect((w.get('[data-testid=field-carpool_interval_hours]').element as HTMLInputElement).value).toBe('12')
    await w.get('[data-testid=approve-dialog]').trigger('submit')
    await flushPromises()
    expect(approve).toHaveBeenCalledWith(1, {
      proxy_mode: 'submitted',
      concurrency: 4,
      priority: 2,
      carpool_device_limit: 6,
      carpool_admissions_per_cycle: 2,
      carpool_interval_hours: 12
    })
    const result = w.get('[data-testid=approve-result]')
    expect(result.text()).toContain('"account":91')
    expect(result.get('[data-testid=approve-result-link]').attributes('href')).toBe('/admin/accounts')
  })

  it('cannot approve without a proxy: no submitted proxy and none chosen', async () => {
    const w = await mountView()
    await row(w, 2).get('[data-testid=approve]').trigger('click')
    expect((w.get('[data-testid=mode-submitted]').element as HTMLInputElement).disabled).toBe(true)
    expect((w.get('[data-testid=mode-existing]').element as HTMLInputElement).checked).toBe(true)
    await w.get('[data-testid=approve-dialog]').trigger('submit')
    await flushPromises()
    expect(approve).not.toHaveBeenCalled()
    expect(w.find('[data-testid=proxy-error]').exists()).toBe(true)

    await w.get('[data-testid=proxy-select]').setValue('8')
    await w.get('[data-testid=approve-dialog]').trigger('submit')
    await flushPromises()
    expect(approve).toHaveBeenCalledTimes(1)
    expect(approve.mock.calls[0][1]).toMatchObject({ proxy_mode: 'existing', proxy_id: 8 })
  })

  it('blocks invalid numbers', async () => {
    const w = await mountView()
    await row(w, 1).get('[data-testid=approve]').trigger('click')
    await w.get('[data-testid=field-carpool_device_limit]').setValue('40')
    await w.get('[data-testid=approve-dialog]').trigger('submit')
    await flushPromises()
    expect(approve).not.toHaveBeenCalled()
    expect(w.find('[data-testid=number-error]').exists()).toBe(true)
  })

  it('shows a mapped error when the account is already hosted', async () => {
    approve.mockRejectedValue({ status: 409, code: 409, reason: 'SELF_ONBOARD_ALREADY_HOSTED', message: 'conflict' })
    const w = await mountView()
    await row(w, 1).get('[data-testid=approve]').trigger('click')
    await w.get('[data-testid=approve-dialog]').trigger('submit')
    await flushPromises()
    expect(showError).toHaveBeenCalledWith('admin.hostedApplications.errors.SELF_ONBOARD_ALREADY_HOSTED')
  })

  it('rejects only with a reason, which is sent to the server', async () => {
    reject.mockResolvedValue({ ...withProxy, status: 'rejected', reject_reason: '代理连不上' })
    const w = await mountView()
    await row(w, 1).get('[data-testid=reject]').trigger('click')
    await w.get('[data-testid=reject-dialog]').trigger('submit')
    await flushPromises()
    expect(reject).not.toHaveBeenCalled()
    await w.get('[data-testid=reject-reason]').setValue('  代理连不上  ')
    await w.get('[data-testid=reject-dialog]').trigger('submit')
    await flushPromises()
    expect(reject).toHaveBeenCalledWith(1, '代理连不上')
    expect(w.find('[data-testid=reject-dialog]').exists()).toBe(false)
  })

  it('switch off: approve is disabled, reject still works', async () => {
    store.hostedSelfOnboardEnabled = false
    getSettings.mockResolvedValue({ ...settings, hosted_self_onboard_enabled: false })
    const w = await mountView()
    expect(w.find('[data-testid=switch-off]').exists()).toBe(true)
    expect((row(w, 1).get('[data-testid=approve]').element as HTMLButtonElement).disabled).toBe(true)
    expect((row(w, 1).get('[data-testid=reject]').element as HTMLButtonElement).disabled).toBe(false)
  })

  it('keeps approve disabled until this page has read the settings', async () => {
    let release!: (v: unknown) => void
    getSettings.mockReturnValue(new Promise((r) => { release = r }))
    const w = mount(HostedApplicationsView, { global: { stubs: { RouterLink: true } } })
    await flushPromises()
    expect((row(w, 1).get('[data-testid=approve]').element as HTMLButtonElement).disabled).toBe(true)
    release(structuredClone(settings))
    await flushPromises()
    expect((row(w, 1).get('[data-testid=approve]').element as HTMLButtonElement).disabled).toBe(false)
  })

  it('settings read failed: approve stays off until a retry succeeds, reject still works', async () => {
    getSettings.mockRejectedValueOnce({ status: 500, message: 'boom' })
    const w = await mountView()
    expect(w.find('[data-testid=context-failed]').exists()).toBe(true)
    expect((row(w, 1).get('[data-testid=approve]').element as HTMLButtonElement).disabled).toBe(true)
    expect((row(w, 1).get('[data-testid=reject]').element as HTMLButtonElement).disabled).toBe(false)
    await w.get('[data-testid=context-failed] button').trigger('click')
    await flushPromises()
    expect(w.find('[data-testid=context-failed]').exists()).toBe(false)
    expect((row(w, 1).get('[data-testid=approve]').element as HTMLButtonElement).disabled).toBe(false)
  })

  it('a failed proxy list is an error with a retry (also via the refresh button), not "no proxies"', async () => {
    getAll.mockRejectedValueOnce({ status: 500 })
    const w = await mountView()
    await row(w, 2).get('[data-testid=approve]').trigger('click')
    expect(w.find('[data-testid=proxies-failed]').exists()).toBe(true)
    expect(w.text()).not.toContain('admin.hostedApplications.noProxies')
    await w.get('[data-testid=proxies-failed] button').trigger('click')
    await flushPromises()
    expect(getAll).toHaveBeenCalledTimes(2)
    expect(w.find('[data-testid=proxies-failed]').exists()).toBe(false)
  })

  it('the refresh button also retries a failed proxy read', async () => {
    getAll.mockRejectedValueOnce({ status: 500 })
    const w = await mountView()
    await w.get('[data-testid=refresh]').trigger('click')
    await flushPromises()
    expect(getAll).toHaveBeenCalledTimes(2)
    expect(list).toHaveBeenCalledTimes(2)
  })

  it('uses the backend bounds: priority 0 is fine, concurrency 101 is not', async () => {
    approve.mockResolvedValue({ application: { ...withProxy, status: 'approved', account_id: 91 }, account_id: 91, group_id: 15 })
    const w = await mountView()
    await row(w, 1).get('[data-testid=approve]').trigger('click')
    await w.get('[data-testid=field-concurrency]').setValue('101')
    await w.get('[data-testid=approve-dialog]').trigger('submit')
    await flushPromises()
    expect(approve).not.toHaveBeenCalled()
    await w.get('[data-testid=field-concurrency]').setValue('100')
    await w.get('[data-testid=field-priority]').setValue('0')
    await w.get('[data-testid=approve-dialog]').trigger('submit')
    await flushPromises()
    expect(approve.mock.calls[0][1]).toMatchObject({ concurrency: 100, priority: 0 })
  })

  it('takes the page size from the server', async () => {
    list.mockResolvedValueOnce({ items: [structuredClone(withProxy)], total: 45, page: 1, page_size: 10, pages: 5 })
    const w = await mountView()
    expect(list.mock.calls[0]).toEqual([1, 20, { status: 'pending' }])
    await w.get('[data-testid=status-filter]').setValue('')
    await flushPromises()
    expect(list).toHaveBeenLastCalledWith(1, 10, { status: '' })
  })

  describe('共享套餐', () => {
    const planSelect = (w: Awaited<ReturnType<typeof mountView>>) => w.get('[data-testid=market-plan-select]')

    it('defaults to 不开通共享; the choices are the distinct plans of live Claude market tiers; nothing is sent by default', async () => {
      approve.mockResolvedValue({ application: { ...withProxy, status: 'approved', account_id: 91 }, account_id: 91, group_id: 15 })
      const w = await mountView()
      await row(w, 1).get('[data-testid=approve]').trigger('click')
      const options = planSelect(w).findAll('option').map((o) => o.element.getAttribute('value') ?? '')
      // The stand-in adds an empty placeholder first; the first real option is 不开通共享 ('').
      expect(options).toEqual(['', '', 'max', 'pro'])
      expect(planSelect(w).text()).toContain('admin.hostedApplications.marketPlanNone')
      expect((planSelect(w).element as HTMLSelectElement).value).toBe('')
      await w.get('[data-testid=approve-dialog]').trigger('submit')
      await flushPromises()
      expect(approve.mock.calls[0][1]).not.toHaveProperty('market_plan')
    })

    it('a chosen plan is sent as market_plan, and the next dialog starts from 不开通共享 again', async () => {
      approve.mockResolvedValue({ application: { ...withProxy, status: 'approved', account_id: 91 }, account_id: 91, group_id: 15 })
      const w = await mountView()
      await row(w, 1).get('[data-testid=approve]').trigger('click')
      await planSelect(w).setValue('max')
      await w.get('[data-testid=approve-dialog]').trigger('submit')
      await flushPromises()
      expect(approve).toHaveBeenCalledWith(1, expect.objectContaining({ market_plan: 'max', proxy_mode: 'submitted' }))
      // Close the result, open the next approval.
      expect(w.find('[data-testid=approve-result]').exists()).toBe(true)
      await w.get('.dialog button.btn-primary').trigger('click')
      await row(w, 1).get('[data-testid=approve]').trigger('click')
      expect((planSelect(w).element as HTMLSelectElement).value).toBe('')
    })

    it('MARKET_PLAN_UNKNOWN shows its message and reads the tiers again', async () => {
      approve.mockRejectedValue({ status: 400, reason: 'MARKET_PLAN_UNKNOWN', message: 'no live, active market tier has this plan' })
      const w = await mountView()
      await row(w, 1).get('[data-testid=approve]').trigger('click')
      await planSelect(w).setValue('pro')
      expect(groupsGetAll).toHaveBeenCalledTimes(1)
      await w.get('[data-testid=approve-dialog]').trigger('submit')
      await flushPromises()
      expect(showError).toHaveBeenCalledWith('admin.hostedApplications.errors.MARKET_PLAN_UNKNOWN')
      expect(groupsGetAll).toHaveBeenCalledTimes(2)
      // The dialog stays open for another choice.
      expect(w.find('[data-testid=approve-dialog]').exists()).toBe(true)
    })

    it('MARKET_PLAN_INVALID (bad format) has its own message and also reads the tiers again', async () => {
      approve.mockRejectedValue({ status: 400, reason: 'MARKET_PLAN_INVALID', message: 'the plan must match …' })
      const w = await mountView()
      await row(w, 1).get('[data-testid=approve]').trigger('click')
      await planSelect(w).setValue('max')
      await w.get('[data-testid=approve-dialog]').trigger('submit')
      await flushPromises()
      expect(showError).toHaveBeenCalledWith('admin.hostedApplications.errors.MARKET_PLAN_INVALID')
      expect(groupsGetAll).toHaveBeenCalledTimes(2)
    })

    it('a chosen plan that disappeared on the re-read is not sent again: the admin picks again (不开通共享 still works)', async () => {
      approve.mockRejectedValueOnce({ status: 400, reason: 'MARKET_PLAN_UNKNOWN', message: 'x' })
      const w = await mountView()
      await row(w, 1).get('[data-testid=approve]').trigger('click')
      await planSelect(w).setValue('pro')
      // The re-read after the error no longer has a pro tier.
      groupsGetAll.mockResolvedValueOnce(planGroups.filter((g) => g.market_plan !== 'pro'))
      await w.get('[data-testid=approve-dialog]').trigger('submit')
      await flushPromises()
      expect(w.get('[data-testid=plan-gone]').text()).toContain('admin.hostedApplications.marketPlanGone')
      expect(w.get('[data-testid=approve-confirm]').attributes('disabled')).toBeDefined()
      await w.get('[data-testid=approve-dialog]').trigger('submit')
      await flushPromises()
      expect(approve).toHaveBeenCalledTimes(1)
      approve.mockResolvedValueOnce({ application: { ...withProxy, status: 'approved', account_id: 91 }, account_id: 91, group_id: 15 })
      await planSelect(w).setValue('')
      expect(w.get('[data-testid=approve-confirm]').attributes('disabled')).toBeUndefined()
      await w.get('[data-testid=approve-dialog]').trigger('submit')
      await flushPromises()
      expect(approve).toHaveBeenCalledTimes(2)
      expect(approve.mock.calls[1][1]).not.toHaveProperty('market_plan')
    })

    it('a failed group re-read drops the stale plans: a plan chosen before cannot be sent', async () => {
      const w = await mountView()
      await row(w, 1).get('[data-testid=approve]').trigger('click')
      await planSelect(w).setValue('max')
      groupsGetAll.mockRejectedValueOnce({ status: 500 })
      await w.get('[data-testid=refresh]').trigger('click')
      await flushPromises()
      expect(w.find('[data-testid=plan-groups-failed]').exists()).toBe(true)
      expect(w.find('[data-testid=plan-gone]').exists()).toBe(true)
      await w.get('[data-testid=approve-dialog]').trigger('submit')
      await flushPromises()
      expect(approve).not.toHaveBeenCalled()
    })

    it('a failed group read leaves only 不开通共享 (with a retry); approving still works', async () => {
      groupsGetAll.mockRejectedValueOnce({ status: 500, message: 'boom' })
      approve.mockResolvedValue({ application: { ...withProxy, status: 'approved', account_id: 91 }, account_id: 91, group_id: 15 })
      const w = await mountView()
      await row(w, 1).get('[data-testid=approve]').trigger('click')
      expect(w.get('[data-testid=plan-groups-failed]').text()).toContain('admin.hostedApplications.groupsLoadFailed')
      expect(planSelect(w).findAll('option').map((o) => o.element.getAttribute('value'))).toEqual(['', ''])
      await w.get('[data-testid=plan-groups-failed] button').trigger('click')
      await flushPromises()
      expect(w.find('[data-testid=plan-groups-failed]').exists()).toBe(false)
      expect(planSelect(w).findAll('option')).toHaveLength(4)
      await w.get('[data-testid=approve-dialog]').trigger('submit')
      await flushPromises()
      expect(approve).toHaveBeenCalledTimes(1)
    })

    it('while the plans are being read: "正在读取套餐…" and approving waits', async () => {
      let resolveGroups!: (v: unknown) => void
      groupsGetAll.mockReturnValueOnce(new Promise((r) => (resolveGroups = r)))
      const w = await mountView()
      await row(w, 1).get('[data-testid=approve]').trigger('click')
      expect(w.get('[data-testid=plan-groups-loading]').text()).toContain('admin.hostedApplications.marketPlanLoading')
      expect(w.get('[data-testid=approve-confirm]').attributes('disabled')).toBeDefined()
      await w.get('[data-testid=approve-dialog]').trigger('submit')
      await flushPromises()
      expect(approve).not.toHaveBeenCalled()
      resolveGroups(structuredClone(planGroups))
      await flushPromises()
      expect(w.find('[data-testid=plan-groups-loading]').exists()).toBe(false)
      expect(w.get('[data-testid=approve-confirm]').attributes('disabled')).toBeUndefined()
    })

    it('a failed read: approving needs an explicit 不开通共享 (the default is not a choice)', async () => {
      groupsGetAll.mockRejectedValueOnce({ status: 500, message: 'boom' })
      approve.mockResolvedValue({ application: { ...withProxy, status: 'approved', account_id: 91 }, account_id: 91, group_id: 15 })
      const w = await mountView()
      await row(w, 1).get('[data-testid=approve]').trigger('click')
      expect(w.get('[data-testid=approve-confirm]').attributes('disabled')).toBeDefined()
      await w.get('[data-testid=approve-dialog]').trigger('submit')
      await flushPromises()
      expect(approve).not.toHaveBeenCalled()
      expect(w.get('[data-testid=plan-groups-failed]').text()).toContain('admin.hostedApplications.groupsLoadFailed')
      await planSelect(w).setValue('')
      expect(w.get('[data-testid=approve-confirm]').attributes('disabled')).toBeUndefined()
      expect(w.get('[data-testid=plan-groups-failed]').text()).toContain('admin.hostedApplications.groupsLoadFailedNone')
      await w.get('[data-testid=approve-dialog]').trigger('submit')
      await flushPromises()
      expect(approve).toHaveBeenCalledTimes(1)
      expect(approve.mock.calls[0][1]).not.toHaveProperty('market_plan')
      // The next dialog starts unpicked again.
      approve.mockClear()
      await w.get('.dialog button.btn-primary').trigger('click')
      await row(w, 2).get('[data-testid=approve]').trigger('click')
      await w.get('[data-testid=proxy-select]').setValue('8')
      await w.get('[data-testid=approve-dialog]').trigger('submit')
      await flushPromises()
      expect(approve).not.toHaveBeenCalled()
    })

    it('an older group read answering last is dropped', async () => {
      let resolveFirst!: (v: unknown) => void
      groupsGetAll.mockReturnValueOnce(new Promise((r) => (resolveFirst = r)))
      const w = await mountView()
      // A refresh starts a second read that answers first.
      await w.get('[data-testid=refresh]').trigger('click')
      await flushPromises()
      await row(w, 1).get('[data-testid=approve]').trigger('click')
      expect(planSelect(w).findAll('option')).toHaveLength(4)
      resolveFirst([])
      await flushPromises()
      expect(planSelect(w).findAll('option')).toHaveLength(4)
    })

    it('no market tier with a plan: says so; only 不开通共享', async () => {
      groupsGetAll.mockResolvedValue([planGroups[4], planGroups[5]])
      const w = await mountView()
      await row(w, 1).get('[data-testid=approve]').trigger('click')
      expect(w.find('[data-testid=plan-none-available]').exists()).toBe(true)
    })
  })

  it('reloads with the chosen status filter', async () => {
    const w = await mountView()
    await w.get('[data-testid=status-filter]').setValue('')
    await flushPromises()
    expect(list).toHaveBeenLastCalledWith(1, 20, { status: '' })
  })

  describe('declared plan kind + automatic approval', () => {
    const planSelect = (w: Awaited<ReturnType<typeof mountView>>) => w.get('[data-testid=market-plan-select]')
    const teamPremium = { ...withProxy, id: 11, plan_kind: 'team_premium' }

    it('shows the kind (未标注 for old rows) and an 自动通过 badge from auto_approved', async () => {
      list.mockResolvedValue({
        items: [structuredClone(teamPremium), structuredClone(withoutProxy), { ...approvedRow, plan_kind: 'pro', auto_approved: true }, { ...approvedRow, id: 4, auto_approved: false }],
        total: 4, page: 1, page_size: 20, pages: 1
      })
      const w = await mountView()
      expect(row(w, 11).get('[data-testid=app-kind]').text()).toContain('"kind":"Team Premium"')
      expect(row(w, 2).get('[data-testid=app-kind]').text()).toContain('admin.hostedApplications.kindUnknown')
      expect(row(w, 3).get('[data-testid=auto-approved]').text()).toBe('admin.hostedApplications.autoApproved')
      expect(row(w, 4).find('[data-testid=auto-approved]').exists()).toBe(false)
      expect(row(w, 11).find('[data-testid=auto-approved]').exists()).toBe(false)
    })

    it('preselects the plan of the kind once the tiers are read, keeps the empty option and a manual choice', async () => {
      list.mockResolvedValue({ items: [structuredClone(teamPremium)], total: 1, page: 1, page_size: 20, pages: 1 })
      let resolveGroups!: (v: unknown) => void
      groupsGetAll.mockReturnValueOnce(new Promise((r) => (resolveGroups = r)))
      const w = await mountView()
      await row(w, 11).get('[data-testid=approve]').trigger('click')
      expect(w.get('[data-testid=approve-kind]').text()).toContain('Team Premium')
      expect((planSelect(w).element as HTMLSelectElement).value).toBe('')
      resolveGroups(structuredClone(planGroups))
      await flushPromises()
      // Team Premium sells as max.
      expect((planSelect(w).element as HTMLSelectElement).value).toBe('max')
      expect(w.find('[data-testid=approve-kind-mismatch]').exists()).toBe(false)
      // 不开通共享 is still a choice; picking it is kept, also when the tiers are read again.
      await planSelect(w).setValue('')
      await flushPromises()
      groupsGetAll.mockResolvedValue(structuredClone(planGroups))
      await w.get('[data-testid=refresh]').trigger('click')
      await flushPromises()
      expect((planSelect(w).element as HTMLSelectElement).value).toBe('')
      // Another plan: allowed, with a warning.
      await planSelect(w).setValue('pro')
      await flushPromises()
      expect(w.get('[data-testid=approve-kind-mismatch]').text()).toContain('"plan":"max"')
      approve.mockResolvedValue({ application: { ...teamPremium, status: 'approved', account_id: 91 }, account_id: 91, group_id: 15 })
      await w.get('[data-testid=approve-dialog]').trigger('submit')
      await flushPromises()
      expect(approve).toHaveBeenCalledWith(11, expect.objectContaining({ market_plan: 'pro' }))
    })

    it('does not preselect a plan that has no live tier, nor for applications without a kind', async () => {
      list.mockResolvedValue({ items: [{ ...withProxy, id: 12, plan_kind: 'ultra' }, structuredClone(withProxy)], total: 2, page: 1, page_size: 20, pages: 1 })
      const w = await mountView()
      await row(w, 12).get('[data-testid=approve]').trigger('click')
      await flushPromises()
      expect((planSelect(w).element as HTMLSelectElement).value).toBe('')
      await w.get('.dialog button.btn-secondary').trigger('click')
      await row(w, 1).get('[data-testid=approve]').trigger('click')
      await flushPromises()
      expect((planSelect(w).element as HTMLSelectElement).value).toBe('')
      expect(w.get('[data-testid=approve-kind]').text()).toContain('admin.hostedApplications.kindUnknown')
    })
  })

  describe('multi-platform applications', () => {
    const planSelect = (w: Awaited<ReturnType<typeof mountView>>) => w.get('[data-testid=market-plan-select]')
    const multiGroups = [
      ...planGroups,
      { id: 10, name: 'Codex Plus Tier', platform: 'openai', status: 'active', rate_multiplier: 1.2, market_tier: true, market_plan: 'codex_plus' },
      { id: 11, name: 'Codex Pro Tier', platform: 'openai', status: 'active', rate_multiplier: 1.5, market_tier: true, market_plan: 'codex_pro' },
      { id: 12, name: 'AGY Ultra Tier', platform: 'antigravity', status: 'active', rate_multiplier: 1.4, market_tier: true, market_plan: 'agy_ultra' },
      { id: 13, name: 'Grok Heavy Tier', platform: 'grok', status: 'active', rate_multiplier: 1.3, market_tier: true, market_plan: 'grok_heavy' }
    ]
    const claudeApp = { ...withProxy, id: 20, platform: 'anthropic', plan_kind: 'pro', display_name: 'Claude Pro 号' }
    const codexApp = { ...withProxy, id: 21, platform: 'openai', plan_kind: 'codex_pro', display_name: 'Codex Pro 号' }
    const agyApp = { ...withProxy, id: 22, platform: 'antigravity', plan_kind: 'agy_ultra', display_name: 'AGY Ultra 号' }
    const grokApp = { ...withProxy, id: 23, platform: 'grok', plan_kind: 'grok_heavy', display_name: 'Grok Heavy 号' }

    it('renders platform badges and localized plan kinds across all 4 platforms', async () => {
      list.mockResolvedValue({ items: [claudeApp, codexApp, agyApp, grokApp], total: 4, page: 1, page_size: 20, pages: 1 })
      groupsGetAll.mockResolvedValue(structuredClone(multiGroups))
      const w = await mountView()

      expect(row(w, 20).get('[data-testid=platform-badge]').text()).toBe('Claude')
      expect(row(w, 20).get('[data-testid=app-kind]').text()).toContain('"kind":"Pro"')
      expect(row(w, 21).get('[data-testid=platform-badge]').text()).toBe('Codex')
      expect(row(w, 21).get('[data-testid=app-kind]').text()).toContain('"kind":"Codex Pro"')
      expect(row(w, 22).get('[data-testid=platform-badge]').text()).toBe('Antigravity')
      expect(row(w, 22).get('[data-testid=app-kind]').text()).toContain('"kind":"Antigravity Ultra"')
      expect(row(w, 23).get('[data-testid=platform-badge]').text()).toBe('Grok')
      expect(row(w, 23).get('[data-testid=app-kind]').text()).toContain('"kind":"Grok Heavy"')
    })

    it('scopes market plan options, presets, and default preselection to the application platform', async () => {
      list.mockResolvedValue({ items: [codexApp, agyApp, grokApp], total: 3, page: 1, page_size: 20, pages: 1 })
      groupsGetAll.mockResolvedValue(structuredClone(multiGroups))
      const w = await mountView()

      // Open Codex approval dialog: options scoped to openai, codex_pro auto-preselected, Codex presets rendered.
      await row(w, 21).get('[data-testid=approve]').trigger('click')
      await flushPromises()
      expect(w.get('[data-testid=approve-platform-badge]').text()).toBe('Codex')
      expect((planSelect(w).element as HTMLSelectElement).value).toBe('codex_pro')
      expect(w.find('[data-testid=market-plan-preset-codex_plus]').exists()).toBe(true)
      expect(w.find('[data-testid=market-plan-preset-codex_pro]').exists()).toBe(true)
      expect(w.find('[data-testid=market-plan-preset-codex_team]').attributes('disabled')).toBeDefined()
      expect(w.find('[data-testid=market-plan-preset-pro]').exists()).toBe(false)

      // Clicking Codex Plus preset switches plan and shows mismatch warning against declared codex_pro.
      await w.get('[data-testid=market-plan-preset-codex_plus]').trigger('click')
      expect((planSelect(w).element as HTMLSelectElement).value).toBe('codex_plus')
      expect(w.get('[data-testid=approve-kind-mismatch]').text()).toContain('"plan":"codex_pro"')

      approve.mockResolvedValueOnce({ application: { ...codexApp, status: 'approved', account_id: 201 }, account_id: 201, group_id: 51 })
      await w.get('[data-testid=approve-dialog]').trigger('submit')
      await flushPromises()
      expect(approve).toHaveBeenCalledWith(21, expect.objectContaining({ market_plan: 'codex_plus', proxy_mode: 'submitted' }))
      await w.get('.dialog button.btn-primary').trigger('click')

      // Open Antigravity approval dialog: agy_ultra auto-preselected, AGY presets shown.
      await row(w, 22).get('[data-testid=approve]').trigger('click')
      await flushPromises()
      expect(w.get('[data-testid=approve-platform-badge]').text()).toBe('Antigravity')
      expect((planSelect(w).element as HTMLSelectElement).value).toBe('agy_ultra')
      expect(w.find('[data-testid=market-plan-preset-agy_ultra]').attributes('disabled')).toBeUndefined()
      expect(w.find('[data-testid=market-plan-preset-agy_pro]').attributes('disabled')).toBeDefined()
      await w.get('.dialog button.btn-secondary').trigger('click')

      // Open Grok approval dialog: grok_heavy auto-preselected, Grok presets shown.
      await row(w, 23).get('[data-testid=approve]').trigger('click')
      await flushPromises()
      expect(w.get('[data-testid=approve-platform-badge]').text()).toBe('Grok')
      expect((planSelect(w).element as HTMLSelectElement).value).toBe('grok_heavy')
      expect(w.find('[data-testid=market-plan-preset-grok_heavy]').attributes('disabled')).toBeUndefined()
      expect(w.find('[data-testid=market-plan-preset-grok_pro]').attributes('disabled')).toBeDefined()

      // GROUP_PLATFORM_NOT_AVAILABLE refusal maps cleanly.
      approve.mockRejectedValueOnce({ status: 400, reason: 'GROUP_PLATFORM_NOT_AVAILABLE', message: 'hidden' })
      await w.get('[data-testid=approve-dialog]').trigger('submit')
      await flushPromises()
      expect(showError).toHaveBeenCalledWith('admin.hostedApplications.errors.GROUP_PLATFORM_NOT_AVAILABLE')
    })

    it('reject flow works cleanly for non-Anthropic applications', async () => {
      list.mockResolvedValue({ items: [grokApp], total: 1, page: 1, page_size: 20, pages: 1 })
      reject.mockResolvedValueOnce({ ...grokApp, status: 'rejected', reject_reason: '无有效订阅' })
      const w = await mountView()
      await row(w, 23).get('[data-testid=reject]').trigger('click')
      await w.get('[data-testid=reject-reason]').setValue('无有效订阅')
      await w.get('[data-testid=reject-dialog]').trigger('submit')
      await flushPromises()
      expect(reject).toHaveBeenCalledWith(23, '无有效订阅')
    })
  })
})
