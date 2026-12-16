import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { defineComponent, h } from 'vue'
import { flushPromises, shallowMount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'

const mocks = vi.hoisted(() => ({
  list: vi.fn(),
  listWithEtag: vi.fn(),
  getById: vi.fn(),
  getBatchTodayStats: vi.fn(),
  setSchedulable: vi.fn(),
  proxiesGetAll: vi.fn(),
  groupsGetAll: vi.fn()
}))

vi.mock('@/api/admin', () => ({
  adminAPI: {
    accounts: {
      list: mocks.list, listWithEtag: mocks.listWithEtag, getById: mocks.getById,
      getBatchTodayStats: mocks.getBatchTodayStats, setSchedulable: mocks.setSchedulable
    },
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

// Renders only the schedulable cell of every row.
const DataTableStub = defineComponent({
  name: 'DataTable',
  props: ['columns', 'data', 'loading', 'serverSideSort', 'sortStorageKey', 'defaultSortKey', 'defaultSortOrder', 'rowKey'],
  setup(props, { slots }) {
    return () => h('div', (props.data as Array<Record<string, unknown>> ?? []).map((row) =>
      h('div', { class: 'row', 'data-id': row.id }, slots['cell-schedulable']?.({ row, value: row.schedulable }))))
  }
})
const SlotLayout = defineComponent({
  setup(_, { slots }) { return () => h('div', [slots.default?.(), slots.filters?.(), slots.table?.(), slots.pagination?.()]) }
})

const row = (id: number, platform: string) => ({
  id, name: `acc-${id}`, platform, type: 'oauth', status: 'active', schedulable: true,
  updated_at: '2026-12-01T00:00:00Z', last_used_at: null, group_ids: [], groups: []
})
const page = (items: unknown[]) => ({ items, total: items.length, page: 1, page_size: 20, pages: 1 })

let wrapper: VueWrapper | undefined
afterEach(() => { wrapper?.unmount(); wrapper = undefined })

beforeEach(() => {
  setActivePinia(createPinia())
  localStorage.clear()
  vi.clearAllMocks()
  mocks.list.mockResolvedValue(page([row(1, 'anthropic'), row(2, 'gemini')]))
  mocks.getBatchTodayStats.mockResolvedValue({ stats: {} })
  mocks.proxiesGetAll.mockResolvedValue([])
  mocks.groupsGetAll.mockResolvedValue([])
  mocks.setSchedulable.mockResolvedValue({ schedulable: false })
})

describe('AccountsView: retired-platform rows are read-only', () => {
  it('disables the schedulable toggle for a gemini row and never submits it', async () => {
    wrapper = shallowMount(AccountsView, { global: { stubs: { DataTable: DataTableStub, AppLayout: SlotLayout, TablePageLayout: SlotLayout } } })
    await flushPromises()
    const toggle = (id: number) => wrapper!.get(`.row[data-id="${id}"] [data-testid="schedulable-toggle"]`)
    expect((toggle(2).element as HTMLButtonElement).disabled).toBe(true)
    expect((toggle(1).element as HTMLButtonElement).disabled).toBe(false)

    // Even if the click reaches the handler (e.g. the disabled state is bypassed), nothing is written.
    const vm = wrapper.vm as unknown as { handleToggleSchedulable: (a: unknown) => Promise<void> }
    await vm.handleToggleSchedulable(row(2, 'gemini'))
    expect(mocks.setSchedulable).not.toHaveBeenCalled()

    await toggle(1).trigger('click')
    await flushPromises()
    expect(mocks.setSchedulable).toHaveBeenCalledWith(1, false)
  })
})
