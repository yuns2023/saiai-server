import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import AccountGroupsCell from '../AccountGroupsCell.vue'
import GroupBadge from '@/components/common/GroupBadge.vue'
import type { AccountMarketListing, Group } from '@/types'

const messages: Record<string, string> = {
  'admin.accounts.marketListingTag': '{name} · 共享 {rate}',
  'admin.accounts.marketListingTagFixed': '{name} · 共享',
  'admin.accounts.marketListingHint': '号主挂出的共享，在「共享设置」里管理',
  'admin.accounts.groupFallbackName': '分组 #{id}'
}
vi.mock('vue-i18n', () => ({
  useI18n: () => ({
    t: (key: string, params?: Record<string, unknown>) =>
      (messages[key] ?? key).replace(/\{(\w+)\}/g, (_, name: string) => String(params?.[name] ?? `{${name}}`))
  })
}))
const groups = Array.from({ length: 8 }, (_, id) => ({ id, name: `Full group name ${id} with a long suffix`, platform: 'anthropic' })) as Group[]
const catalog = [{ id: 21, name: 'Pro/Standard' }, { id: 22, name: 'Max/Premium' }]
const askListing: AccountMarketListing = { group_id: 21, status: 'listed', ask_rate: '0.04' }
const tag = (wrapper: ReturnType<typeof mount>) => wrapper.find('[data-testid="account-market-listing"]')

describe('AccountGroupsCell', () => {
  it('shows every group and allows full names to wrap in account management', () => {
    const wrapper = mount(AccountGroupsCell, { props: { groups, showAll: true } })
    expect(wrapper.findAllComponents(GroupBadge)).toHaveLength(8)
    for (const group of groups) expect(wrapper.text()).toContain(group.name)
    expect(wrapper.findAllComponents(GroupBadge).every(badge => badge.props('wrapName'))).toBe(true)
    expect(wrapper.find('.overflow-hidden').exists()).toBe(false)
    expect(wrapper.find('button').exists()).toBe(false)
    expect(tag(wrapper).exists()).toBe(false)
  })
  it('preserves compact display for other callers', () => {
    const wrapper = mount(AccountGroupsCell, { props: { groups } })
    expect(wrapper.findAllComponents(GroupBadge)).toHaveLength(3)
    expect(wrapper.find('button').text()).toBe('+5')
  })

  it('adds a read-only listing tag next to the admin groups', () => {
    const wrapper = mount(AccountGroupsCell, {
      props: { groups: groups.slice(0, 2), marketListing: askListing, groupCatalog: catalog, showAll: true }
    })
    expect(wrapper.findAllComponents(GroupBadge)).toHaveLength(2)
    expect(tag(wrapper).text()).toBe('Pro/Standard · 共享 0.04')
    // The full label (the cell may truncate it) plus where to manage it.
    expect(tag(wrapper).attributes('title')).toBe('Pro/Standard · 共享 0.04\n号主挂出的共享，在「共享设置」里管理')
    // Distinct from the admin group badges and not interactive.
    expect(tag(wrapper).classes()).toContain('border-dashed')
    expect(tag(wrapper).element.tagName).toBe('SPAN')
    expect(wrapper.find('button').exists()).toBe(false)
  })

  it('shows a listing without any admin group, and the fixed-price form', () => {
    const wrapper = mount(AccountGroupsCell, {
      props: { groups: [], marketListing: { group_id: 22, status: 'listed', ask_rate: null }, groupCatalog: catalog, showAll: true }
    })
    expect(wrapper.text()).not.toBe('-')
    expect(wrapper.findAllComponents(GroupBadge)).toHaveLength(0)
    expect(tag(wrapper).text()).toBe('Max/Premium · 共享')

    const noGroups = mount(AccountGroupsCell, { props: { groups: undefined, marketListing: askListing, groupCatalog: catalog } })
    expect(tag(noGroups).text()).toBe('Pro/Standard · 共享 0.04')
  })

  it('falls back to the group id when the name is not loaded', () => {
    for (const groupCatalog of [undefined, null, [], [{ id: 99, name: 'other' }]]) {
      const wrapper = mount(AccountGroupsCell, { props: { groups: [], marketListing: askListing, groupCatalog } })
      expect(tag(wrapper).text()).toBe('分组 #21 · 共享 0.04')
    }
  })

  it('keeps the listing visible when the admin groups collapse', () => {
    const wrapper = mount(AccountGroupsCell, { props: { groups, marketListing: askListing, groupCatalog: catalog } })
    // The tag fills the first of the two visible lines; the second holds one
    // group and the "+N" button, so nothing is clipped without being counted.
    expect(tag(wrapper).exists()).toBe(true)
    expect(wrapper.findAllComponents(GroupBadge)).toHaveLength(1)
    expect(wrapper.find('button').text()).toBe('+7')
    // The tag comes first so the two-line clamp never hides it.
    const row = wrapper.find('.max-h-14')
    expect(row.element.firstElementChild?.getAttribute('data-testid')).toBe('account-market-listing')

    const two = mount(AccountGroupsCell, { props: { groups: groups.slice(0, 2), marketListing: askListing, groupCatalog: catalog } })
    expect(two.findAllComponents(GroupBadge)).toHaveLength(2)
    expect(two.find('button').exists()).toBe(false)

    const three = mount(AccountGroupsCell, { props: { groups: groups.slice(0, 3), marketListing: askListing, groupCatalog: catalog } })
    expect(three.findAllComponents(GroupBadge)).toHaveLength(1)
    expect(three.find('button').text()).toBe('+2')
  })

  it('renders nothing for no groups and no listing (or a non-listed value)', () => {
    for (const marketListing of [undefined, null, { group_id: 21, status: 'unlisted', ask_rate: null } as unknown as AccountMarketListing]) {
      const wrapper = mount(AccountGroupsCell, { props: { groups: [], marketListing, groupCatalog: catalog } })
      expect(tag(wrapper).exists()).toBe(false)
      expect(wrapper.text()).toBe('-')
    }
  })
})
