import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { defineComponent, h } from 'vue'
import { flushPromises, shallowMount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'

const mocks = vi.hoisted(() => ({
  list: vi.fn(),
  listWithEtag: vi.fn(),
  getById: vi.fn(),
  getBatchTodayStats: vi.fn(),
  proxiesGetAll: vi.fn(),
  groupsGetAll: vi.fn()
}))

vi.mock('@/api/admin', () => ({
  adminAPI: {
    accounts: { list: mocks.list, listWithEtag: mocks.listWithEtag, getById: mocks.getById, getBatchTodayStats: mocks.getBatchTodayStats },
    proxies: { getAll: mocks.proxiesGetAll },
    groups: { getAll: mocks.groupsGetAll }
  }
}))
vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  const { ref } = await import('vue')
  return { ...actual, useI18n: () => ({ locale: ref('en'), t: (key: string) => key }) }
})

import AccountsView from '../AccountsView.vue'
import { EditAccountModal } from '@/components/account'

const DataTableStub = defineComponent({
  name: 'DataTable',
  props: ['columns', 'data', 'loading', 'serverSideSort', 'sortStorageKey', 'defaultSortKey', 'defaultSortOrder', 'rowKey'],
  setup() { return () => h('div') }
})
const SlotLayout = defineComponent({
  setup(_, { slots }) { return () => h('div', [slots.default?.(), slots.filters?.(), slots.table?.(), slots.pagination?.()]) }
})

const row = (extra: Record<string, unknown> = {}) => ({
  id: 1, name: 'acc', platform: 'anthropic', type: 'apikey', status: 'active', schedulable: true,
  updated_at: '2026-12-01T00:00:00Z', last_used_at: null, group_ids: [], groups: [], ...extra
})
const page = (items: unknown[]) => ({ items, total: items.length, page: 1, page_size: 20, pages: 1 })

type VM = { accounts: Array<Record<string, unknown>>; refreshAccountsIncrementally: () => Promise<void> }

let wrapper: VueWrapper | undefined
const render = async () => {
  wrapper = shallowMount(AccountsView, { global: { stubs: { DataTable: DataTableStub, AppLayout: SlotLayout, TablePageLayout: SlotLayout } } })
  await flushPromises()
  return wrapper
}

beforeEach(() => {
  setActivePinia(createPinia())
  localStorage.clear()
  vi.clearAllMocks()
  mocks.list.mockResolvedValue(page([row({ denied_api_key_count: 1 })]))
  mocks.getBatchTodayStats.mockResolvedValue({ stats: {} })
  mocks.proxiesGetAll.mockResolvedValue([])
  mocks.groupsGetAll.mockResolvedValue([])
})
afterEach(() => { wrapper?.unmount(); wrapper = undefined })

describe('AccountsView deny-list badge', () => {
  it('takes the counts from a save response that carried the lists', async () => {
    const w = await render()
    const vm = w.vm as unknown as VM
    mocks.list.mockClear()
    w.findComponent(EditAccountModal).vm.$emit('updated', row({ denied_user_ids: [4, 5], denied_api_keys: [] }))
    await flushPromises()
    expect(vm.accounts[0].denied_user_count).toBe(2)
    expect(vm.accounts[0].denied_api_key_count).toBe(0)
    expect(mocks.list).not.toHaveBeenCalled()
  })

  it('re-reads the list when the save response could not read the lists back', async () => {
    const w = await render()
    const vm = w.vm as unknown as VM
    mocks.list.mockClear()
    mocks.list.mockResolvedValueOnce(page([row({ denied_user_count: 3 })]))
    w.findComponent(EditAccountModal).vm.$emit('updated', row())
    await flushPromises()
    expect(mocks.list).toHaveBeenCalledTimes(1)
    expect(vm.accounts[0].denied_user_count).toBe(3)
    expect(vm.accounts[0].denied_api_key_count).toBeUndefined()
  })

  it('auto refresh replaces a row whose deny counts changed without touching updated_at', async () => {
    const w = await render()
    const vm = w.vm as unknown as VM
    mocks.listWithEtag.mockResolvedValueOnce({ notModified: false, etag: '"a"', data: page([row()]) })
    await vm.refreshAccountsIncrementally()
    expect(vm.accounts[0].denied_api_key_count).toBeUndefined()
  })

  it('a failed save after the dialog was closed reloads the list', async () => {
    const w = await render()
    mocks.list.mockClear()
    w.findComponent(EditAccountModal).vm.$emit('save-failed', 1)
    await flushPromises()
    expect(mocks.list).toHaveBeenCalledTimes(1)
  })
})
