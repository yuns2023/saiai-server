import { afterEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { i18n } from '@/i18n'
import type { OwnedAccount } from '@/api'
import type { ApiKey, Group } from '@/types'

const api = vi.hoisted(() => ({ list: vi.fn(), available: vi.fn(), rates: vi.fn() }))
vi.mock('@/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api')>()
  return {
    ...actual,
    keysApi: { list: api.list, create: vi.fn(), update: vi.fn(), remove: vi.fn() },
    groupsApi: { available: api.available, rates: api.rates }
  }
})
vi.mock('vue-router', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-router')>()
  return { ...actual, useRoute: () => ({ query: {} }), useRouter: () => ({ replace: vi.fn(), push: vi.fn() }) }
})

import KeysView from '../KeysView.vue'
import { useAppStore } from '@/stores/app'
import { useHostedStore } from '@/stores/hosted'
import type { PublicSettings } from '@/types'

const normal = { id: 1, name: 'Claude', platform: 'anthropic', rate_multiplier: 1, hosted_usage_enabled: false } as Group
const charged = { id: 2, name: 'Mine', platform: 'anthropic', rate_multiplier: 1.2, hosted_usage_enabled: true } as Group
const free = { id: 3, name: 'Mine free', platform: 'anthropic', rate_multiplier: 0, hosted_usage_enabled: true } as Group

function key(id: number, group: Group): ApiKey {
  return { id, name: `k${id}`, key: `sk-test-${id}-abcdefghijkl`, group_id: group.id, group, status: 'active', quota: 0, quota_used: 0 } as unknown as ApiKey
}

enableAutoUnmount(afterEach)

describe('KeysView group rate', () => {
  it('shows the group rate (never the user override) and hosting wording for hosted groups', async () => {
    // The key list's group may omit the flag; the available-group list has it.
    const { hosted_usage_enabled: _omit, ...chargedWithoutFlag } = charged
    api.list.mockResolvedValue({ items: [key(1, normal), key(2, chargedWithoutFlag as Group), key(3, free)], page: 1, pages: 1, total: 3 })
    api.available.mockResolvedValue([normal, charged, free])
    api.rates.mockResolvedValue({ 1: 0.5, 2: 0.5, 3: 0.5 })
    setActivePinia(createPinia())
    i18n.global.locale.value = 'zh'
    const w = mount(KeysView, { global: { plugins: [i18n], stubs: { RouterLink: true, Pager: true, ConnectPanel: true } } })
    await flushPromises()
    const rates = w.findAll('[data-testid=key-group-rate]').map((r) => r.text())
    expect(rates).toEqual(['×0.5', '托管服务费 1.2× 标准价', '自有账号托管 · 不扣费'])
    // An owner's hosting group reads 我的托管号, also when only the group list carries the flag.
    expect(w.findAll('[data-testid=key-group-name]').map((n) => n.text())).toEqual(['Claude', '我的托管号', '我的托管号'])
  })
})

function owned(id: number, over: Partial<OwnedAccount> = {}): OwnedAccount {
  return {
    account_id: id,
    current: true,
    display_name: `托管号 #${id}`,
    platform: 'anthropic',
    type: 'setup-token',
    status: 'available',
    updated_at: null,
    stale: false,
    windows: [],
    last_24h: null,
    last_7d: null,
    owner_paused: false,
    withdraw_requested: false,
    market_status: 'listed',
    ...over
  }
}

describe('KeysView hosted-key notice and amounts', () => {
  async function mountKeys(accounts: OwnedAccount[], keys: ApiKey[] = [key(1, normal), key(2, charged)]) {
    api.list.mockResolvedValue({ items: keys, page: 1, pages: 1, total: keys.length })
    api.available.mockResolvedValue([normal, charged, free])
    api.rates.mockResolvedValue({})
    setActivePinia(createPinia())
    i18n.global.locale.value = 'zh'
    useHostedStore().accounts = accounts
    const w = mount(KeysView, { global: { plugins: [i18n], stubs: { RouterLink: { props: ['to'], template: '<a :data-to="JSON.stringify(to)"><slot /></a>' }, Pager: true, ConnectPanel: true } } })
    await flushPromises()
    return w
  }

  it('every current account shared (not paused / stopping): the hosting-group key says so and links to 我的号', async () => {
    const w = await mountKeys([owned(8), owned(9), owned(10, { current: false, market_status: null })])
    const notes = w.findAll('[data-testid=key-all-shared]')
    // Only on the key bound to my hosting group, never a claim that the key cannot work.
    expect(notes).toHaveLength(1)
    expect(notes[0].text()).toContain('你名下的 2 个托管号都在共享中')
    expect(notes[0].text()).not.toMatch(/用不了|不能使用|用不到/)
    expect(JSON.parse(notes[0].get('[data-testid=key-all-shared-link]').attributes('data-to') ?? '{}')).toEqual({ path: '/hosted', query: { tab: 'accounts' } })
  })

  it('no notice when one is paused, stopping, self use, or the status is unknown (older server)', async () => {
    for (const second of [
      owned(9, { owner_paused: true }),
      owned(9, { withdraw_requested: true }),
      owned(9, { market_status: 'unlisted' }),
      owned(9, { market_status: null }),
      (() => {
        const o = owned(9)
        delete (o as Partial<OwnedAccount>).market_status
        return o
      })()
    ]) {
      const w = await mountKeys([owned(8), second])
      expect(w.find('[data-testid=key-all-shared]').exists()).toBe(false)
      w.unmount()
    }
    const none = await mountKeys([])
    expect(none.find('[data-testid=key-all-shared]').exists()).toBe(false)
  })

  it('no notice while the list read failed or a listing changed since it was read', async () => {
    const w = await mountKeys([owned(8), owned(9)])
    expect(w.find('[data-testid=key-all-shared]').exists()).toBe(true)
    useHostedStore().beginListingWrite()
    await flushPromises()
    expect(w.find('[data-testid=key-all-shared]').exists()).toBe(false)
    w.unmount()
    const f = await mountKeys([owned(8), owned(9)])
    useHostedStore().failed = true
    await flushPromises()
    expect(f.find('[data-testid=key-all-shared]').exists()).toBe(false)
  })

  it('used amounts below a cent are not rounded to $0.00', async () => {
    const k = { ...key(1, normal), quota_used: 0.002445 } as ApiKey
    const zero = { ...key(2, normal), quota_used: 0 } as ApiKey
    const big = { ...key(3, normal), quota_used: 12.345, quota: 50 } as ApiKey
    const w = await mountKeys([], [k, zero, big])
    expect(w.findAll('[data-testid=key-used]').map((d) => d.text())).toEqual(['$0.002445', '$0.00', '$12.35 / $50.00'])
  })
})

describe('KeysView multi-platform badges and ConnectPanel platform prop', () => {
  it('shows platform badges for enabled platforms and passes platform to ConnectPanel', async () => {
    const codex = { id: 4, name: 'Codex Std', platform: 'openai', rate_multiplier: 1 } as Group
    const agy = { id: 5, name: 'AGY Std', platform: 'antigravity', rate_multiplier: 1 } as Group
    const grok = { id: 6, name: 'Grok Std', platform: 'grok', rate_multiplier: 1 } as Group
    api.list.mockResolvedValue({
      items: [key(1, normal), key(2, codex), key(3, agy), key(4, grok)],
      page: 1, pages: 1, total: 4
    })
    api.available.mockResolvedValue([normal, codex, agy, grok])
    api.rates.mockResolvedValue({})
    const pinia = createPinia()
    setActivePinia(pinia)
    useAppStore().settings = { antigravity_user_visible_enabled: true, grok_user_visible_enabled: true } as PublicSettings
    i18n.global.locale.value = 'zh'

    const w = mount(KeysView, {
      global: { plugins: [pinia, i18n], stubs: { RouterLink: true, Pager: true, ConnectPanel: true } }
    })
    await flushPromises()
    expect(w.findAll('[data-testid=key-platform-badge]').map((b) => b.text())).toEqual(['Claude', 'Codex', 'AGY', 'Grok'])

    await w.get('[data-testid=key-connect-2]').trigger('click')
    expect(w.findComponent({ name: 'ConnectPanel' }).props('platform')).toBe('openai')
    await w.get('[data-testid=key-connect-4]').trigger('click')
    expect(w.findComponent({ name: 'ConnectPanel' }).props('platform')).toBe('grok')

    // Non-empty list hides the repetitive header lead.
    expect(w.text()).not.toContain(i18n.global.t('keys.lead'))

    // Multi-platform filter bar filters by platform, search query, and status, and resets cleanly.
    expect(w.find('[data-testid=keys-filters]').exists()).toBe(true)
    await w.get('[data-testid=keys-filter-platform-openai]').trigger('click')
    expect(w.findAll('li')).toHaveLength(1)
    expect(w.get('li').text()).toContain('k2')

    await w.get('[data-testid=keys-filter-platform-all]').trigger('click')
    await w.get('[data-testid=keys-filter-search]').setValue('k4')
    expect(w.findAll('li')).toHaveLength(1)
    expect(w.get('li').text()).toContain('k4')

    await w.get('[data-testid=keys-filter-search]').setValue('nonexistent')
    expect(w.find('[data-testid=keys-filter-empty]').exists()).toBe(true)
    await w.get('[data-testid=keys-filter-reset]').trigger('click')
    expect(w.findAll('li')).toHaveLength(4)
  })

  it('filters out inactive and expired keys when hide-inactive is checked on >5 keys', async () => {
    const items = [
      key(1, normal),
      key(2, normal),
      key(3, normal),
      key(4, normal),
      { ...key(5, normal), status: 'inactive' } as ApiKey,
      { ...key(6, normal), expired: true } as ApiKey
    ]
    api.list.mockResolvedValue({ items, page: 1, pages: 1, total: items.length })
    api.available.mockResolvedValue([normal])
    api.rates.mockResolvedValue({})
    setActivePinia(createPinia())
    i18n.global.locale.value = 'zh'
    const w = mount(KeysView, { global: { plugins: [i18n], stubs: { RouterLink: true, Pager: true, ConnectPanel: true } } })
    await flushPromises()
    expect(w.find('[data-testid=keys-filters]').exists()).toBe(true)
    expect(w.find('[data-testid=keys-filter-platforms]').exists()).toBe(false)
    expect(w.findAll('li')).toHaveLength(6)
    await w.get('[data-testid=keys-filter-hide-inactive]').setValue(true)
    expect(w.findAll('li')).toHaveLength(4)
  })
})
