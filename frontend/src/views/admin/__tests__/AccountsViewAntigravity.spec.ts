import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { defineComponent, h } from 'vue'
import { flushPromises, shallowMount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { antigravityPlatformEnabled } from '@/utils/platforms'

const mocks = vi.hoisted(() => ({
  list: vi.fn(),
  listWithEtag: vi.fn(),
  getById: vi.fn(),
  getBatchTodayStats: vi.fn(),
  setSchedulable: vi.fn(),
  deleteAccount: vi.fn(),
  recoverState: vi.fn(),
  batchClearError: vi.fn(),
  batchRefresh: vi.fn(),
  bulkUpdate: vi.fn(),
  exportData: vi.fn(),
  proxiesGetAll: vi.fn(),
  groupsGetAll: vi.fn(),
  refreshAntigravity: vi.fn(),
  loadSwitch: vi.fn(),
  refreshSwitch: vi.fn(),
  showError: vi.fn(),
  showSuccess: vi.fn(),
  showWarning: vi.fn()
}))

vi.mock('@/api/admin', () => ({
  adminAPI: {
    accounts: {
      list: mocks.list,
      listWithEtag: mocks.listWithEtag,
      getById: mocks.getById,
      getBatchTodayStats: mocks.getBatchTodayStats,
      setSchedulable: mocks.setSchedulable,
      delete: mocks.deleteAccount,
      recoverState: mocks.recoverState,
      batchClearError: mocks.batchClearError,
      batchRefresh: mocks.batchRefresh,
      bulkUpdate: mocks.bulkUpdate,
      exportData: mocks.exportData
    },
    antigravity: {
      refreshAccount: mocks.refreshAntigravity
    },
    proxies: { getAll: mocks.proxiesGetAll },
    groups: { getAll: mocks.groupsGetAll }
  }
}))
vi.mock('@/composables/useAntigravitySwitch', () => ({
  loadAntigravityPlatformSwitch: mocks.loadSwitch,
  refreshAntigravityPlatformSwitch: mocks.refreshSwitch,
  forceAntigravityPlatformDisabled: () => {
    antigravityPlatformEnabled.value = false
  }
}))
vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showError: mocks.showError,
    showSuccess: mocks.showSuccess,
    showWarning: mocks.showWarning,
    showInfo: vi.fn()
  })
}))
vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  const { ref } = await import('vue')
  return { ...actual, useI18n: () => ({ locale: ref('en'), t: (key: string) => key }) }
})

import AccountsView from '../AccountsView.vue'

const DataTableStub = defineComponent({
  name: 'DataTable',
  props: ['columns', 'data', 'loading', 'serverSideSort', 'sortStorageKey', 'defaultSortKey', 'defaultSortOrder', 'rowKey'],
  setup(props, { slots }) {
    return () => h('div', (props.data as Array<Record<string, unknown>> ?? []).map((row) =>
      h('div', { class: 'row', 'data-id': row.id }, [
        slots['cell-select']?.({ row }),
        slots['cell-schedulable']?.({ row, value: row.schedulable }),
        slots['cell-actions']?.({ row })
      ])
    ))
  }
})
const SlotLayout = defineComponent({
  setup(_, { slots }) {
    return () => h('div', [slots.default?.(), slots.filters?.(), slots.table?.(), slots.pagination?.()])
  }
})

const mkRow = (id: number, platform: string, overrides: Record<string, unknown> = {}) => ({
  id,
  name: `acc-${id}`,
  platform,
  type: 'oauth',
  status: 'active',
  schedulable: true,
  updated_at: '2026-12-01T00:00:00Z',
  last_used_at: null,
  group_ids: [],
  groups: [],
  credentials: platform === 'antigravity' ? { agy_v2: true } : {},
  ...overrides
})
const mkPage = (items: unknown[]) => ({ items, total: items.length, page: 1, page_size: 20, pages: 1 })

let wrapper: VueWrapper | undefined
afterEach(() => {
  wrapper?.unmount()
  wrapper = undefined
  antigravityPlatformEnabled.value = false
  vi.restoreAllMocks()
})

beforeEach(() => {
  setActivePinia(createPinia())
  localStorage.clear()
  vi.clearAllMocks()
  antigravityPlatformEnabled.value = true
  mocks.loadSwitch.mockResolvedValue(true)
  mocks.refreshSwitch.mockResolvedValue(true)
  mocks.getBatchTodayStats.mockResolvedValue({ stats: {} })
  mocks.proxiesGetAll.mockResolvedValue([])
  mocks.groupsGetAll.mockResolvedValue([])
})

describe('AccountsViewAntigravity', () => {
  it('treats unmarked/non-oauth antigravity rows as read-only and non-deletable while allowing agy_v2 oauth rows', async () => {
    mocks.list.mockResolvedValue(
      mkPage([
        mkRow(1, 'antigravity', { credentials: { agy_v2: true } }),
        mkRow(2, 'antigravity', { credentials: {} }),
        mkRow(3, 'antigravity', { type: 'apikey', credentials: { agy_v2: true } })
      ])
    )
    wrapper = shallowMount(AccountsView, {
      global: { stubs: { DataTable: DataTableStub, AppLayout: SlotLayout, TablePageLayout: SlotLayout } }
    })
    await flushPromises()

    const checkbox = (id: number) => wrapper!.get(`.row[data-id="${id}"] input[type="checkbox"]`).element as HTMLInputElement
    expect(checkbox(1).disabled).toBe(false)
    expect(checkbox(2).disabled).toBe(true)
    expect(checkbox(3).disabled).toBe(true)

    const vm = wrapper.vm as unknown as {
      handleDelete: (a: unknown) => void
      handleSetOwner: (a: unknown) => void
      handleRecoverState: (a: unknown) => Promise<void>
      handleRefresh: (a: unknown) => Promise<void>
      handleToggleSchedulable: (a: unknown) => Promise<void>
      showDeleteDialog: boolean
      showOwner: boolean
    }
    const unmarked = mkRow(2, 'antigravity', { credentials: {} })
    const manageable = mkRow(1, 'antigravity', { credentials: { agy_v2: true } })
    vm.handleDelete(unmarked)
    vm.handleSetOwner(unmarked)
    await vm.handleRecoverState(unmarked)
    await vm.handleRefresh(unmarked)
    await vm.handleToggleSchedulable(unmarked)
    expect(vm.showDeleteDialog).toBe(false)
    expect(vm.showOwner).toBe(false)
    expect(mocks.deleteAccount).not.toHaveBeenCalled()
    expect(mocks.recoverState).not.toHaveBeenCalled()
    expect(mocks.refreshAntigravity).not.toHaveBeenCalled()
    expect(mocks.setSchedulable).not.toHaveBeenCalled()

    // Manageable agy_v2 oauth account with switch ON CAN open set-owner modal
    vm.handleSetOwner(manageable)
    expect(vm.showOwner).toBe(true)
  })

  it('tracks cross-page selection metadata, prunes Antigravity on switch-off, and revalidates off-page Antigravity before bulk reset status', async () => {
    const agErr = mkRow(101, 'antigravity', { status: 'error' })
    const antOk = mkRow(202, 'anthropic', { status: 'active' })
    mocks.list.mockResolvedValueOnce(mkPage([agErr]))
    wrapper = shallowMount(AccountsView, {
      global: { stubs: { DataTable: DataTableStub, AppLayout: SlotLayout, TablePageLayout: SlotLayout } }
    })
    await flushPromises()

    const vm = wrapper.vm as unknown as {
      select: (id: number) => void
      selIds: number[]
      selPlatforms: string[]
      accounts: unknown[]
      handleBulkResetStatus: () => Promise<void>
    }
    vm.select(101)
    // Simulate navigating to page 2 containing only Anthropic
    vm.accounts = [antOk]
    await flushPromises()
    vm.select(202)
    expect(vm.selIds).toEqual([101, 202])
    expect([...vm.selPlatforms].sort()).toEqual(['anthropic', 'antigravity'])

    // Off-page Antigravity account actually turned inactive on server -> abort reset!
    mocks.getById.mockResolvedValueOnce(mkRow(101, 'antigravity', { status: 'inactive' }))
    await vm.handleBulkResetStatus()
    expect(mocks.getById).toHaveBeenCalledWith(101)
    expect(mocks.batchClearError).not.toHaveBeenCalled()
    expect(mocks.showError).toHaveBeenCalledWith('admin.accounts.antigravity.bulkResetStatusOnlyError')

    // Switch turns off -> prunes off-page Antigravity ID while keeping Anthropic ID
    antigravityPlatformEnabled.value = false
    await flushPromises()
    expect(vm.selIds).toEqual([202])
  })

  it('ignores delayed refresh getById when a newer refresh completed first (monotonic patchGen)', async () => {
    mocks.list.mockResolvedValue(mkPage([mkRow(11, 'antigravity', { name: 'Initial' })]))
    let resolveGetA: (v: unknown) => void = () => {}
    let resolveGetB: (v: unknown) => void = () => {}
    mocks.refreshAntigravity.mockResolvedValue({ account: { id: 11 }, outcome: 'refreshed' })
    mocks.getById
      .mockImplementationOnce(() => new Promise((r) => { resolveGetA = r }))
      .mockImplementationOnce(() => new Promise((r) => { resolveGetB = r }))

    wrapper = shallowMount(AccountsView, {
      global: { stubs: { DataTable: DataTableStub, AppLayout: SlotLayout, TablePageLayout: SlotLayout } }
    })
    await flushPromises()

    const vm = wrapper.vm as unknown as {
      handleRefresh: (a: unknown) => Promise<void>
      accounts: Array<{ id: number; name: string }>
    }
    const pA = vm.handleRefresh(mkRow(11, 'antigravity'))
    await flushPromises()
    const pB = vm.handleRefresh(mkRow(11, 'antigravity'))
    await flushPromises()

    // B resolves first, A resolves later -> A MUST NOT overwrite B!
    resolveGetB(mkRow(11, 'antigravity', { name: 'FromB' }))
    await pB
    resolveGetA(mkRow(11, 'antigravity', { name: 'FromA-stale' }))
    await pA
    await flushPromises()
    expect(vm.accounts[0].name).toBe('FromB')
  })

  it('overlapping refreshes for different accounts (A and B) both patch cleanly without B discarding A', async () => {
    mocks.list.mockResolvedValue(
      mkPage([
        mkRow(11, 'antigravity', { name: 'A-old' }),
        mkRow(22, 'antigravity', { name: 'B-old' })
      ])
    )
    let resolveGetA: (v: unknown) => void = () => {}
    let resolveGetB: (v: unknown) => void = () => {}
    mocks.refreshAntigravity
      .mockResolvedValueOnce({ account: { id: 11 }, outcome: 'refreshed' })
      .mockResolvedValueOnce({ account: { id: 22 }, outcome: 'refreshed' })
    mocks.getById
      .mockImplementationOnce(() => new Promise((r) => { resolveGetA = r }))
      .mockImplementationOnce(() => new Promise((r) => { resolveGetB = r }))

    wrapper = shallowMount(AccountsView, {
      global: { stubs: { DataTable: DataTableStub, AppLayout: SlotLayout, TablePageLayout: SlotLayout } }
    })
    await flushPromises()

    const vm = wrapper.vm as unknown as {
      handleRefresh: (a: unknown) => Promise<void>
      accounts: Array<{ id: number; name: string }>
    }
    const pA = vm.handleRefresh(mkRow(11, 'antigravity'))
    await flushPromises()
    const pB = vm.handleRefresh(mkRow(22, 'antigravity'))
    await flushPromises()

    resolveGetB(mkRow(22, 'antigravity', { name: 'B-new' }))
    await pB
    resolveGetA(mkRow(11, 'antigravity', { name: 'A-new' }))
    await pA
    await flushPromises()

    expect(vm.accounts.find(a => a.id === 11)?.name).toBe('A-new')
    expect(vm.accounts.find(a => a.id === 22)?.name).toBe('B-new')
  })

  it('falls back to reload() when parent handleAccountReloadRequired getById fails', async () => {
    mocks.list.mockResolvedValue(mkPage([mkRow(11, 'antigravity')]))
    mocks.getById.mockRejectedValueOnce({ status: 500, message: 'boom' })
    wrapper = shallowMount(AccountsView, {
      global: { stubs: { DataTable: DataTableStub, AppLayout: SlotLayout, TablePageLayout: SlotLayout } }
    })
    await flushPromises()
    const initialListCalls = mocks.list.mock.calls.length

    const vm = wrapper.vm as unknown as {
      handleAccountReloadRequired: (id: number) => Promise<void>
    }
    await vm.handleAccountReloadRequired(11)
    await flushPromises()

    expect(mocks.getById).toHaveBeenCalledWith(11)
    expect(mocks.list.mock.calls.length).toBeGreaterThan(initialListCalls)
  })

  it('aborts handleBulkResetStatus and keeps inactive metadata when account becomes inactive during revalidation getById', async () => {
    mocks.list.mockResolvedValue(mkPage([mkRow(101, 'antigravity', { status: 'error' })]))
    let resolveGet: (v: unknown) => void = () => {}
    mocks.getById.mockImplementationOnce(() => new Promise((r) => { resolveGet = r }))

    wrapper = shallowMount(AccountsView, {
      global: { stubs: { DataTable: DataTableStub, AppLayout: SlotLayout, TablePageLayout: SlotLayout } }
    })
    await flushPromises()

    const vm = wrapper.vm as unknown as {
      select: (id: number) => void
      handleAccountUpdated: (a: unknown) => void
      handleBulkResetStatus: () => Promise<void>
      selectedAccountsMeta: Map<number, { status: string }>
    }
    vm.select(101)
    const pReset = vm.handleBulkResetStatus()
    await flushPromises()

    // Concurrent patch marks account inactive before stale getById resolves error.
    vm.handleAccountUpdated(
      mkRow(101, 'antigravity', { status: 'inactive', denied_user_ids: [], denied_api_keys: [] })
    )
    resolveGet(mkRow(101, 'antigravity', { status: 'error' }))
    await pReset
    await flushPromises()

    expect(vm.selectedAccountsMeta.get(101)?.status).toBe('inactive')
    expect(mocks.batchClearError).not.toHaveBeenCalled()
    expect(mocks.showError).toHaveBeenCalledWith('admin.accounts.antigravity.bulkResetStatusRevalidateFailed')
  })

  it('keeps en.ts and zh.ts Antigravity i18n namespaces in exact key parity', async () => {
    const enMod = await import('@/i18n/locales/en')
    const zhMod = await import('@/i18n/locales/zh')
    const collectKeys = (obj: Record<string, unknown>, prefix = ''): string[] => {
      const out: string[] = []
      for (const [k, v] of Object.entries(obj)) {
        const path = prefix ? `${prefix}.${k}` : k
        if (v && typeof v === 'object' && !Array.isArray(v)) {
          out.push(...collectKeys(v as Record<string, unknown>, path))
        } else {
          out.push(path)
        }
      }
      return out.sort()
    }
    const en = enMod.default as any
    const zh = zhMod.default as any
    expect(collectKeys(en.admin.settings.antigravitySwitches)).toEqual(
      collectKeys(zh.admin.settings.antigravitySwitches)
    )
    expect(collectKeys(en.admin.accounts.oauth.antigravity)).toEqual(
      collectKeys(zh.admin.accounts.oauth.antigravity)
    )
    expect(collectKeys(en.admin.accounts.antigravity)).toEqual(
      collectKeys(zh.admin.accounts.antigravity)
    )
  })

  it('blocks selected/filtered Antigravity export and strips Antigravity from unfiltered export', async () => {
    mocks.list.mockResolvedValue(mkPage([mkRow(10, 'anthropic'), mkRow(11, 'antigravity')]))
    wrapper = shallowMount(AccountsView, {
      global: { stubs: { DataTable: DataTableStub, AppLayout: SlotLayout, TablePageLayout: SlotLayout } }
    })
    await flushPromises()

    const vm = wrapper.vm as unknown as {
      select: (id: number) => void
      openExportDataDialog: () => void
      handleExportData: () => Promise<void>
      params: Record<string, unknown>
      clearSelection: () => void
    }
    vm.select(11)
    vm.openExportDataDialog()
    expect(mocks.showError).toHaveBeenCalledWith('admin.accounts.antigravity.exportNotSupported')

    vm.clearSelection()
    mocks.showError.mockClear()
    vm.params.platform = 'antigravity'
    vm.openExportDataDialog()
    expect(mocks.showError).toHaveBeenCalledWith('admin.accounts.antigravity.exportNotSupported')

    vm.params.platform = ''
    mocks.exportData.mockResolvedValue({
      version: 1,
      accounts: [
        { name: 'a', platform: 'anthropic' },
        { name: 'b', platform: 'antigravity' }
      ]
    })
    const createObjSpy = vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:test')
    const revokeSpy = vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => {})
    const clickSpy = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {})

    await vm.handleExportData()
    expect(mocks.showWarning).toHaveBeenCalledWith('admin.accounts.antigravity.exportExcluded')
    expect(createObjSpy).toHaveBeenCalledTimes(1)
    const blob = createObjSpy.mock.calls[0][0] as Blob
    const blobText = await new Promise<string>((resolve, reject) => {
      const reader = new FileReader()
      reader.onload = () => resolve(String(reader.result ?? ''))
      reader.onerror = () => reject(reader.error)
      reader.readAsText(blob)
    })
    expect(blobText).not.toContain('antigravity')
    expect(clickSpy).toHaveBeenCalledTimes(1)
    expect(revokeSpy).toHaveBeenCalledTimes(1)
  })

  it('refuses bulk reset status when any selected Antigravity account is not in error status', async () => {
    mocks.list.mockResolvedValue(mkPage([mkRow(11, 'antigravity', { status: 'active' })]))
    wrapper = shallowMount(AccountsView, {
      global: { stubs: { DataTable: DataTableStub, AppLayout: SlotLayout, TablePageLayout: SlotLayout } }
    })
    await flushPromises()

    const vm = wrapper.vm as unknown as {
      select: (id: number) => void
      handleBulkResetStatus: () => Promise<void>
    }
    vm.select(11)
    await vm.handleBulkResetStatus()
    expect(mocks.batchClearError).not.toHaveBeenCalled()
    expect(mocks.showError).toHaveBeenCalledWith('admin.accounts.antigravity.bulkResetStatusOnlyError')
  })

  it('uses Promise.allSettled for bulk delete and keeps failed IDs selected', async () => {
    mocks.list.mockResolvedValue(mkPage([mkRow(1, 'anthropic'), mkRow(2, 'antigravity')]))
    mocks.deleteAccount.mockResolvedValueOnce({ message: 'ok' }).mockRejectedValueOnce({ status: 400, message: 'fail' })
    vi.spyOn(window, 'confirm').mockReturnValue(true)

    wrapper = shallowMount(AccountsView, {
      global: { stubs: { DataTable: DataTableStub, AppLayout: SlotLayout, TablePageLayout: SlotLayout } }
    })
    await flushPromises()

    const vm = wrapper.vm as unknown as {
      setSelectedIds: (ids: number[]) => void
      handleBulkDelete: () => Promise<void>
      selIds: number[]
    }
    vm.setSelectedIds([1, 2])
    await vm.handleBulkDelete()
    await flushPromises()

    expect(mocks.deleteAccount).toHaveBeenCalledTimes(2)
    expect(vm.selIds).toEqual([2])
    expect(mocks.showError).toHaveBeenCalledWith('admin.accounts.bulkActions.partialSuccess')
  })

  it('refreshes Antigravity via dedicated endpoint and calls refreshAntigravityPlatformSwitch on manual refresh', async () => {
    mocks.list.mockResolvedValue(mkPage([mkRow(11, 'antigravity')]))
    mocks.refreshAntigravity.mockResolvedValue({ account: { id: 11 }, outcome: 'already_refreshed' })
    mocks.getById.mockResolvedValue(mkRow(11, 'antigravity'))

    wrapper = shallowMount(AccountsView, {
      global: { stubs: { DataTable: DataTableStub, AppLayout: SlotLayout, TablePageLayout: SlotLayout } }
    })
    await flushPromises()

    const vm = wrapper.vm as unknown as {
      handleRefresh: (a: unknown) => Promise<void>
      handleManualRefresh: () => Promise<void>
    }
    await vm.handleRefresh(mkRow(11, 'antigravity'))
    expect(mocks.refreshAntigravity).toHaveBeenCalledWith(11)
    expect(mocks.showSuccess).toHaveBeenCalledWith('admin.accounts.antigravity.alreadyRefreshed')

    await vm.handleManualRefresh()
    expect(mocks.refreshSwitch).toHaveBeenCalledTimes(1)
  })
})
