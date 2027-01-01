import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { defineComponent, h } from 'vue'
import { flushPromises, shallowMount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { antigravityPlatformEnabled, grokPlatformEnabled } from '@/utils/platforms'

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
    accounts: {
      list: mocks.list,
      listWithEtag: mocks.listWithEtag,
      getById: mocks.getById,
      getBatchTodayStats: mocks.getBatchTodayStats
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

vi.mock('@/composables/useAntigravitySwitch', () => ({
  loadAntigravityPlatformSwitch: async () => antigravityPlatformEnabled.value,
  refreshAntigravityPlatformSwitch: async () => antigravityPlatformEnabled.value,
  forceAntigravityPlatformDisabled: () => { antigravityPlatformEnabled.value = false }
}))
vi.mock('@/composables/useGrokSwitch', () => ({
  loadGrokPlatformSwitch: async () => grokPlatformEnabled.value,
  refreshGrokPlatformSwitch: async () => grokPlatformEnabled.value,
  forceGrokPlatformDisabled: () => { grokPlatformEnabled.value = false }
}))

import AccountsView from '../AccountsView.vue'
import AccountActionMenu from '@/components/admin/account/AccountActionMenu.vue'
import AccountOwnerModal from '@/components/admin/account/AccountOwnerModal.vue'
import AccountMarketModal from '@/components/admin/account/AccountMarketModal.vue'
import AccountPlanKindModal from '@/components/admin/account/AccountPlanKindModal.vue'

const DataTableStub = defineComponent({
  name: 'DataTable',
  props: ['columns', 'data', 'loading', 'serverSideSort', 'sortStorageKey', 'defaultSortKey', 'defaultSortOrder', 'rowKey'],
  setup() {
    return () => h('div', { class: 'data-table-stub' })
  }
})
const SlotLayout = defineComponent({
  setup(_, { slots }) {
    return () => h('div', [slots.default?.(), slots.filters?.(), slots.table?.(), slots.pagination?.()])
  }
})

const UPDATED_AT = '2026-12-01T00:00:00Z'
const row = (marketListing: unknown, over: Record<string, unknown> = {}) => ({
  id: 1, name: 'acc', platform: 'anthropic', type: 'oauth', status: 'active', schedulable: true,
  updated_at: UPDATED_AT, last_used_at: null, group_ids: [], groups: [], market_listing: marketListing,
  ...over
})
const page = (items: unknown[]) => ({ items, total: items.length, page: 1, page_size: 20, pages: 1 })

type VM = {
  refreshAccountsIncrementally: () => Promise<void>
  accounts: Array<{ id: number; market_listing: unknown }>
  params: Record<string, unknown>
}

let wrapper: VueWrapper | undefined
const render = async () => {
  wrapper = shallowMount(AccountsView, {
    global: { stubs: { DataTable: DataTableStub, AppLayout: SlotLayout, TablePageLayout: SlotLayout } }
  })
  await flushPromises()
  return wrapper
}

beforeEach(() => {
  setActivePinia(createPinia())
  localStorage.clear()
  vi.clearAllMocks()
  mocks.list.mockResolvedValue(page([row({ group_id: 21, status: 'listed', ask_rate: '0.04' })]))
  mocks.getBatchTodayStats.mockResolvedValue({ stats: {} })
  mocks.proxiesGetAll.mockResolvedValue([])
  mocks.groupsGetAll.mockResolvedValue([])
})
afterEach(() => {
  wrapper?.unmount()
  wrapper = undefined
  antigravityPlatformEnabled.value = false
  grokPlatformEnabled.value = false
})

describe('AccountsView market listing tag freshness', () => {
  it('auto refresh replaces a row whose listing changed without touching updated_at', async () => {
    const w = await render()
    const vm = w.vm as unknown as VM

    mocks.listWithEtag.mockResolvedValueOnce({ notModified: false, etag: '"a"', data: page([row({ group_id: 21, status: 'listed', ask_rate: '0.05' })]) })
    await vm.refreshAccountsIncrementally()
    expect(vm.accounts[0].market_listing).toEqual({ group_id: 21, status: 'listed', ask_rate: '0.05' })

    mocks.listWithEtag.mockResolvedValueOnce({ notModified: false, etag: '"b"', data: page([row(null)]) })
    await vm.refreshAccountsIncrementally()
    expect(vm.accounts[0].market_listing).toBeNull()

    mocks.listWithEtag.mockResolvedValueOnce({ notModified: false, etag: '"c"', data: page([row({ group_id: 22, status: 'listed', ask_rate: null })]) })
    await vm.refreshAccountsIncrementally()
    expect(vm.accounts[0].market_listing).toEqual({ group_id: 22, status: 'listed', ask_rate: null })
  })

  it('re-reads the row after a sharing change in the market dialog', async () => {
    const w = await render()
    const vm = w.vm as unknown as VM
    mocks.getById.mockResolvedValueOnce(row(null))

    w.findComponent(AccountMarketModal).vm.$emit('updated', { account_id: 1 })
    await flushPromises()

    expect(mocks.getById).toHaveBeenCalledWith(1)
    expect(vm.accounts[0].market_listing).toBeNull()
  })

  it('a list poll in flight before the save never brings the old tag back', async () => {
    const w = await render()
    const vm = w.vm as unknown as VM
    let resolveStale!: (value: unknown) => void
    mocks.listWithEtag.mockImplementationOnce(() => new Promise((resolve) => { resolveStale = resolve }))
    const polling = vm.refreshAccountsIncrementally()

    mocks.getById.mockResolvedValueOnce(row(null))
    w.findComponent(AccountMarketModal).vm.$emit('updated', { account_id: 1 })
    await flushPromises()
    expect(vm.accounts[0].market_listing).toBeNull()

    // The poll read the row before the save and answers after it.
    resolveStale({ notModified: false, etag: '"stale"', data: page([row({ group_id: 21, status: 'listed', ask_rate: '0.04' })]) })
    await polling
    await flushPromises()
    expect(vm.accounts[0].market_listing).toBeNull()
  })

  it('with a group filter, reloads the filtered page instead of patching the row', async () => {
    const w = await render()
    const vm = w.vm as unknown as VM
    vm.params.group = '21'
    mocks.list.mockClear()
    // Unlisted: the account was in group 21 only through its listing, so it leaves the page.
    mocks.list.mockResolvedValueOnce(page([]))

    w.findComponent(AccountMarketModal).vm.$emit('updated', { account_id: 1 })
    await flushPromises()

    expect(mocks.list).toHaveBeenCalledTimes(1)
    expect(mocks.list.mock.calls[0]?.[2]).toMatchObject({ group: '21' })
    expect(mocks.getById).not.toHaveBeenCalled()
    expect(vm.accounts).toEqual([])
  })

  it('refreshes non-Anthropic (openai/antigravity/grok) account rows after sharing changes', async () => {
    mocks.list.mockResolvedValueOnce(page([row(null, { id: 42, platform: 'openai', owner_user_id: 7 })]))
    const w = await render()
    const vm = w.vm as unknown as VM
    mocks.getById.mockResolvedValueOnce(row({ group_id: 51, status: 'listed', ask_rate: '0.25' }, { id: 42, platform: 'openai', owner_user_id: 7 }))

    w.findComponent(AccountMarketModal).vm.$emit('updated', { account_id: 42 })
    await flushPromises()

    expect(mocks.getById).toHaveBeenCalledWith(42)
    expect(vm.accounts[0].market_listing).toEqual({ group_id: 51, status: 'listed', ask_rate: '0.25' })
  })

  it('opens AccountOwnerModal and AccountMarketModal from AccountActionMenu for manageable OpenAI, Antigravity, and Grok accounts', async () => {
    antigravityPlatformEnabled.value = true
    grokPlatformEnabled.value = true
    const oai = row(null, { id: 42, platform: 'openai', type: 'oauth', owner_user_id: 7 })
    const agy = row(null, { id: 43, platform: 'antigravity', type: 'oauth', owner_user_id: 7, credentials: { agy_v2: true } })
    const grok = row(null, { id: 44, platform: 'grok', type: 'oauth', owner_user_id: 7, credentials: { grok_v1: true } })
    const agyUnmarked = row(null, { id: 45, platform: 'antigravity', type: 'oauth', owner_user_id: 7, credentials: {} })
    mocks.list.mockResolvedValueOnce(page([oai, agy, grok, agyUnmarked]))

    wrapper = shallowMount(AccountsView, {
      global: {
        stubs: {
          DataTable: DataTableStub,
          AppLayout: SlotLayout,
          TablePageLayout: SlotLayout,
          AccountActionMenu: false,
          Teleport: true,
          Icon: true
        }
      }
    })
    await flushPromises()
    const vm = wrapper.vm as unknown as {
      menu: { show: boolean; acc: unknown; pos: { top: number; left: number } | null }
      showOwner: boolean
      showMarket: boolean
      showPlanKind: boolean
    }

    for (const acc of [oai, agy, grok]) {
      vm.showOwner = false
      vm.showMarket = false
      vm.showPlanKind = false
      Object.assign(vm.menu, { show: true, acc, pos: { top: 0, left: 0 } })
      await flushPromises()
      await wrapper.get('[data-testid="menu-set-owner"]').trigger('click')
      await flushPromises()
      expect(wrapper.findComponent(AccountOwnerModal).props('show')).toBe(true)
      expect((wrapper.findComponent(AccountOwnerModal).props('account') as { id: number })?.id).toBe(acc.id)

      Object.assign(vm.menu, { show: true, acc, pos: { top: 0, left: 0 } })
      await flushPromises()
      await wrapper.get('[data-testid="menu-market"]').trigger('click')
      await flushPromises()
      expect(wrapper.findComponent(AccountMarketModal).props('show')).toBe(true)
      expect((wrapper.findComponent(AccountMarketModal).props('account') as { id: number })?.id).toBe(acc.id)

      Object.assign(vm.menu, { show: true, acc, pos: { top: 0, left: 0 } })
      await flushPromises()
      await wrapper.get('[data-testid="menu-plan-kind"]').trigger('click')
      await flushPromises()
      expect(wrapper.findComponent(AccountPlanKindModal).props('show')).toBe(true)
      expect((wrapper.findComponent(AccountPlanKindModal).props('account') as { id: number })?.id).toBe(acc.id)
    }

    // Unmarked Antigravity account: menu-set-owner and menu-plan-kind are hidden (read-only), while menu-market opens so admin sees eligibility
    vm.showOwner = false
    vm.showMarket = false
    vm.showPlanKind = false
    Object.assign(vm.menu, { show: true, acc: agyUnmarked, pos: { top: 0, left: 0 } })
    await flushPromises()
    expect(wrapper.find('[data-testid="menu-set-owner"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="menu-plan-kind"]').exists()).toBe(false)
    await wrapper.get('[data-testid="menu-market"]').trigger('click')
    await flushPromises()
    expect(wrapper.findComponent(AccountMarketModal).props('show')).toBe(true)
    expect((wrapper.findComponent(AccountMarketModal).props('account') as { id: number })?.id).toBe(45)
    expect(wrapper.findComponent(AccountActionMenu).exists()).toBe(true)
  })

  it('clamps AccountActionMenu within the viewport and enables vertical scrolling when taller than the assumed height', async () => {
    const prevHeight = window.innerHeight
    Object.defineProperty(window, 'innerHeight', { configurable: true, value: 600 })
    const rectSpy = vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockReturnValue({
      x: 0,
      y: 0,
      top: 0,
      left: 0,
      bottom: 340,
      right: 208,
      width: 208,
      height: 340,
      toJSON: () => ({})
    } as DOMRect)
    try {
      const oai = row(null, { id: 42, platform: 'openai', type: 'oauth', owner_user_id: 7 })
      const menuWrapper = shallowMount(AccountActionMenu, {
        props: { show: true, account: oai as never, position: { top: 400, left: 100 } },
        global: { stubs: { Teleport: true, Icon: true } }
      })
      await flushPromises()
      const el = menuWrapper.get('.action-menu-content')
      expect(el.classes()).toContain('overflow-y-auto')
      expect(el.classes()).toContain('max-h-[calc(100vh-16px)]')
      // 600 - 340 - 8 = 252 (clamped upward from 400 so bottom actions stay reachable)
      expect((el.element as HTMLElement).style.top).toBe('252px')
      menuWrapper.unmount()
    } finally {
      rectSpy.mockRestore()
      Object.defineProperty(window, 'innerHeight', { configurable: true, value: prevHeight })
    }
  })
})
