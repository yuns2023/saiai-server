/** /keys first run: one 新建 Key on the empty page, 接入 emphasis and disabled reasons, the wallet flag for the panel. */
import { afterEach, describe, expect, it, vi } from 'vitest'
import { defineComponent, h } from 'vue'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { i18n } from '@/i18n'
import type { ApiKey, Group, PublicSettings, User, UserSubscription } from '@/types'

const api = vi.hoisted(() => ({ list: vi.fn(), available: vi.fn(), rates: vi.fn(), create: vi.fn(), update: vi.fn() }))
vi.mock('@/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api')>()
  return {
    ...actual,
    keysApi: { list: api.list, create: api.create, update: api.update, remove: vi.fn() },
    groupsApi: { available: api.available, rates: api.rates }
  }
})
vi.mock('vue-router', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-router')>()
  return { ...actual, useRoute: () => ({ query: {} }), useRouter: () => ({ replace: vi.fn(), push: vi.fn() }) }
})

import KeysView from '../KeysView.vue'
import { useAppStore } from '@/stores/app'
import { useAuthStore } from '@/stores/auth'

const standard = { id: 1, name: 'Pro', platform: 'anthropic', rate_multiplier: 1, hosted_usage_enabled: false, subscription_type: 'standard' } as Group
const freeHosted = { ...standard, id: 2, name: 'Mine', rate_multiplier: 0, hosted_usage_enabled: true } as Group
const subPlan = { ...standard, id: 3, name: 'Sub', subscription_type: 'subscription' } as Group

function key(id: number, over: Partial<ApiKey> = {}): ApiKey {
  return {
    id, user_id: 5, name: `k${id}`, key: `sk-test-${id}-abcdefghijkl`, group_id: 1, group: standard, status: 'active', quota: 0, quota_used: 0,
    ip_whitelist: [], ip_blacklist: [], expires_at: null, expired: false, last_used_at: null, ...over
  } as unknown as ApiKey
}

/** Shows the props KeysView hands to the panel. */
const ConnectStub = defineComponent({
  props: { apiKeyId: Number, spendsWallet: Boolean, justCreated: Boolean, keyExpired: Boolean, keyDisabled: Boolean },
  setup: (p) => () => h('div', { 'data-testid': `connect-stub-${p.apiKeyId}`, 'data-wallet': String(p.spendsWallet), 'data-disabled': String(p.keyDisabled) })
})

enableAutoUnmount(afterEach)

async function mountKeys(items: ApiKey[], user: Partial<User> = {}) {
  api.list.mockReset().mockResolvedValue({ items, page: 1, pages: 1, total: items.length })
  api.available.mockReset().mockResolvedValue([standard, freeHosted, subPlan])
  api.rates.mockReset().mockResolvedValue({})
  const pinia = createPinia()
  setActivePinia(pinia)
  useAppStore().settings = { aitp_install_code_enabled: true, api_base_url: 'https://ccyou.dev' } as PublicSettings
  const auth = useAuthStore()
  auth.token = 'token'
  auth.user = { id: 5, email: 'a@b.c', balance: 0, ...user } as User
  i18n.global.locale.value = 'zh'
  const w = mount(KeysView, {
    attachTo: document.body,
    global: { plugins: [pinia, i18n], stubs: { RouterLink: { template: '<a><slot /></a>' }, Pager: true, ConnectPanel: ConnectStub, KeyForm: true } }
  })
  await flushPromises()
  return w
}

const newKeyButtons = (w: Awaited<ReturnType<typeof mountKeys>>) => w.findAll('button').filter((b) => b.text() === i18n.global.t('keys.new'))

describe('KeysView empty list', () => {
  it('says 还没有 Key。 and offers one 新建 Key button, which opens the form', async () => {
    const w = await mountKeys([])
    expect(w.get('[data-testid=keys-empty]').text()).toContain('还没有 Key。')
    expect(newKeyButtons(w)).toHaveLength(1)
    await newKeyButtons(w)[0].trigger('click')
    expect(w.findComponent({ name: 'KeyForm' }).exists()).toBe(true)
  })

  it('with keys: the header button is the one 新建 Key', async () => {
    const w = await mountKeys([key(1)])
    expect(w.find('[data-testid=keys-empty]').exists()).toBe(false)
    expect(newKeyButtons(w)).toHaveLength(1)
  })
})

describe('KeysView 接入 button', () => {
  it('primary on a never-used key, line style on a used one, and primary again on the key just created', async () => {
    const w = await mountKeys([key(1), key(2, { last_used_at: '2026-12-07T10:00:00Z' })])
    expect(w.get('[data-testid=key-connect-1]').classes()).toContain('btn-primary')
    expect(w.get('[data-testid=key-connect-2]').classes()).toContain('btn-line')
    expect(w.get('[data-testid=key-connect-2]').classes()).not.toContain('btn-primary')
    // Neither is off, neither has a reason line.
    for (const id of [1, 2]) {
      expect(w.get(`[data-testid=key-connect-${id}]`).attributes('disabled')).toBeUndefined()
      expect(w.find(`[data-testid=key-connect-off-${id}]`).exists()).toBe(false)
    }
  })

  it('a key just created here is primary even if the list says it was used', async () => {
    const w = await mountKeys([])
    const created = key(9, { last_used_at: '2026-12-08T10:00:00Z' })
    api.create.mockResolvedValue(created)
    api.list.mockResolvedValue({ items: [created], page: 1, pages: 1, total: 1 })
    await newKeyButtons(w)[0].trigger('click')
    w.findComponent({ name: 'KeyForm' }).vm.$emit('submit', { name: 'k9', group_id: 1, ip_whitelist: '', ip_blacklist: '', market_max_rate: null })
    await flushPromises()
    expect(w.get('[data-testid=key-connect-9]').classes()).toContain('btn-primary')
    expect(w.find('[data-testid=connect-stub-9]').exists()).toBe(true)
  })

  it('a disabled key: off, with the reason as text and title, before any click', async () => {
    const w = await mountKeys([key(1, { status: 'inactive' })])
    const b = w.get('[data-testid=key-connect-1]')
    expect(b.attributes('disabled')).toBeDefined()
    expect(b.classes()).toContain('btn-line')
    expect(b.attributes('title')).toBe('已停用，启用后才能接入。')
    expect(w.get('[data-testid=key-connect-off-1]').text()).toBe('已停用，启用后才能接入。')
    expect(b.attributes('aria-describedby')).toBe('key-connect-off-1')
  })

  it('switched off via 更多 while its panel is open: the panel is told, the row shows the reason, 接入 still closes it', async () => {
    const w = await mountKeys([key(1)])
    await w.get('[data-testid=key-connect-1]').trigger('click')
    expect(w.get('[data-testid=connect-stub-1]').attributes('data-disabled')).toBe('false')
    api.update.mockResolvedValueOnce(key(1, { status: 'inactive' }))
    w.findComponent({ name: 'KeyMoreMenu' }).vm.$emit('toggle')
    await flushPromises()
    expect(w.get('[data-testid=connect-stub-1]').attributes('data-disabled')).toBe('true')
    expect(w.get('[data-testid=key-connect-off-1]').text()).toBe('已停用，启用后才能接入。')
    const b = w.get('[data-testid=key-connect-1]')
    expect(b.attributes('disabled')).toBeUndefined()
    await b.trigger('click')
    expect(w.find('[data-testid=connect-stub-1]').exists()).toBe(false)
    expect(w.get('[data-testid=key-connect-1]').attributes('disabled')).toBeDefined()
  })

  it('en reasons', async () => {
    const w = await mountKeys([key(1, { status: 'inactive' }), key(2, { expired: true })])
    i18n.global.locale.value = 'en'
    await flushPromises()
    expect(w.get('[data-testid=key-connect-off-1]').text()).toBe('Disabled. Enable it to set it up.')
    expect(w.get('[data-testid=key-connect-off-2]').text()).toBe('Expired. It can no longer be set up.')
  })
})

describe('KeysView hands the panel whether the key spends the wallet', () => {
  async function walletFlag(k: ApiKey, user: Partial<User> = {}) {
    const w = await mountKeys([k], user)
    await w.get(`[data-testid=key-connect-${k.id}]`).trigger('click')
    return w.get(`[data-testid=connect-stub-${k.id}]`).attributes('data-wallet')
  }

  it('standard plan: yes; free self-use hosting, subscription plan, active subscription, unknown group: no', async () => {
    expect(await walletFlag(key(1))).toBe('true')
    expect(await walletFlag(key(2, { group_id: 2, group: freeHosted }))).toBe('false')
    expect(await walletFlag(key(3, { group_id: 3, group: subPlan }))).toBe('false')
    expect(await walletFlag(key(4), { subscriptions: [{ group_id: 1, status: 'active' } as UserSubscription] })).toBe('false')
    expect(await walletFlag(key(5, { group_id: 99, group: undefined }))).toBe('false')
    // Signed in as another account than the listed keys' owner (another tab switched): no.
    expect(await walletFlag(key(7), { id: 6 })).toBe('false')
  })

  it('the key\'s group without the hosting flag takes it from the plan list (free hosting stays "no")', async () => {
    const { hosted_usage_enabled: _omit, ...noFlag } = freeHosted
    expect(await walletFlag(key(6, { group_id: 2, group: noFlag as Group }))).toBe('false')
  })
})
