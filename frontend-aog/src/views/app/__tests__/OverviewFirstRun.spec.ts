/** Overview first run: top-up step first unless credit is on hand, one 新建 Key link, and the zero-balance hint only when it is true. */
import { afterEach, describe, expect, it, vi } from 'vitest'
import { nextTick } from 'vue'
import { enableAutoUnmount, flushPromises, mount, RouterLinkStub } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { i18n } from '@/i18n'
import type { ApiKey, Group, PublicSettings, User, UserSubscription } from '@/types'

const api = vi.hoisted(() => ({ list: vi.fn(), dashboard: vi.fn(), stats: vi.fn(), query: vi.fn(), me: vi.fn(), invites: vi.fn() }))
vi.mock('@/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api')>()
  return {
    ...actual,
    keysApi: { ...actual.keysApi, list: api.list },
    usageApi: { ...actual.usageApi, dashboard: api.dashboard, stats: api.stats, query: api.query },
    authApi: { ...actual.authApi, me: api.me },
    invitesApi: { ...actual.invitesApi, overview: api.invites }
  }
})

import OverviewView from '../OverviewView.vue'
import { useAppStore } from '@/stores/app'
import { useAuthStore } from '@/stores/auth'

const standard = { id: 1, name: 'Pro', platform: 'anthropic', rate_multiplier: 1, hosted_usage_enabled: false, subscription_type: 'standard' } as Group
const freeHosted = { ...standard, id: 2, rate_multiplier: 0, hosted_usage_enabled: true } as Group
const subPlan = { ...standard, id: 3, subscription_type: 'subscription' } as Group
const USER = { id: 5, email: 'a@b.c', username: 'a', balance: 10, run_mode: 'standard' } as User

function key(id: number, group: Group): ApiKey {
  return { id, user_id: 5, name: `k${id}`, key: `sk-test-${id}`, group_id: group.id, group, status: 'active' } as unknown as ApiKey
}

function deferred<T>() {
  let resolve!: (v: T) => void
  let reject!: (e: unknown) => void
  const promise = new Promise<T>((res, rej) => ((resolve = res), (reject = rej)))
  return { promise, resolve, reject }
}

enableAutoUnmount(afterEach)

async function mountOverview(opts: { keys?: ApiKey[]; total?: number; me?: Partial<User> | 'fail'; mePromise?: Promise<User>; keysPromise?: Promise<unknown>; stored?: Partial<User>; locale?: 'zh' | 'en' } = {}) {
  const items = opts.keys ?? []
  api.list.mockReset().mockResolvedValue({ items, total: opts.total ?? items.length, page: 1, page_size: 20, pages: 1 })
  if (opts.keysPromise) api.list.mockReturnValueOnce(opts.keysPromise)
  api.dashboard.mockReset().mockResolvedValue({ today_actual_cost: 0, today_requests: 0 })
  api.stats.mockReset().mockResolvedValue({ total_actual_cost: 0 })
  api.query.mockReset().mockResolvedValue({ items: [], total: 0, page: 1, page_size: 8, pages: 0 })
  if (opts.me === 'fail') api.me.mockReset().mockRejectedValue({ status: 0, code: 'NETWORK' })
  else api.me.mockReset().mockResolvedValue({ ...USER, ...opts.me })
  if (opts.mePromise) api.me.mockReturnValueOnce(opts.mePromise)
  api.invites.mockReset().mockResolvedValue(null)
  const pinia = createPinia()
  setActivePinia(pinia)
  useAppStore().settings = { user_invite_enabled: false } as PublicSettings
  const auth = useAuthStore()
  auth.token = 'token'
  auth.user = { ...USER, ...opts.stored } as User
  i18n.global.locale.value = opts.locale ?? 'zh'
  const w = mount(OverviewView, { global: { plugins: [pinia, i18n], stubs: { RouterLink: RouterLinkStub, ChargeTable: true } } })
  await flushPromises()
  return w
}

const linkTo = (w: Awaited<ReturnType<typeof mountOverview>>, sel: string) => w.get(sel).findComponent(RouterLinkStub).props('to')

describe('Overview first-run steps', () => {
  it('balance 0: top up, then create a key, then plain-text install guidance (no dead /keys link)', async () => {
    const w = await mountOverview({ me: { balance: 0 } })
    const steps = [1, 2, 3].map((n) => w.get(`[data-testid=overview-step-${n}]`))
    expect(steps.map((s) => s.text())).toEqual([
      '1充值余额 去充值',
      '2创建 API Key 新建 Key',
      '3复制安装命令，在终端运行一次，然后按提示启动对应工具。'
    ])
    expect(linkTo(w, '[data-testid=overview-step-1]')).toBe('/billing')
    expect(linkTo(w, '[data-testid=overview-step-2]')).toEqual({ path: '/keys', query: { new: '1' } })
    expect(w.get('[data-testid=overview-step-3]').findComponent(RouterLinkStub).exists()).toBe(false)
  })

  it('English steps in the same order', async () => {
    const w = await mountOverview({ locale: 'en', me: { balance: 0 } })
    expect(w.get('[data-testid=overview-step-1]').text()).toContain('Top up your balance')
    expect(w.get('[data-testid=overview-step-2]').text()).toContain('Create an API key')
    expect(w.get('[data-testid=overview-step-3]').text()).toContain('Copy the install command, run it once in a terminal, then launch your tool.')
    expect(w.get('[data-testid=overview-step-3]').findComponent(RouterLinkStub).exists()).toBe(false)
  })

  it('credit on hand (the sign-up $1 included): no top-up step, two steps, the balance said under them with a top-up link', async () => {
    const w = await mountOverview({ me: { balance: 1 } })
    expect(w.get('[data-testid=overview-first-run] h2').text()).toBe('两步开始使用')
    expect(w.get('[data-testid=overview-step-1]').text()).toBe('1创建 API Key 新建 Key')
    expect(linkTo(w, '[data-testid=overview-step-1]')).toEqual({ path: '/keys', query: { new: '1' } })
    expect(w.get('[data-testid=overview-step-2]').text()).toBe('2复制安装命令，在终端运行一次，然后按提示启动对应工具。')
    expect(w.get('[data-testid=overview-step-2]').findComponent(RouterLinkStub).exists()).toBe(false)
    expect(w.find('[data-testid=overview-step-3]').exists()).toBe(false)
    expect(w.get('[data-testid=overview-first-run-credit]').text()).toBe('当前余额 $1.00。 去充值')
    expect(linkTo(w, '[data-testid=overview-first-run-credit]')).toBe('/billing')
    w.unmount()
    const en = await mountOverview({ me: { balance: 1 }, locale: 'en' })
    expect(en.get('[data-testid=overview-first-run] h2').text()).toBe('Get started in two steps')
    expect(en.get('[data-testid=overview-first-run-credit]').text()).toBe('Current balance: $1.00. Top up')
  })

  it('a tiny positive balance is said with its digits, never as $0.00', async () => {
    const w = await mountOverview({ me: { balance: 0.004 } })
    expect(w.get('[data-testid=overview-first-run-credit]').text()).toBe('当前余额 $0.004。 去充值')
  })

  it('a balance read that failed or was not adopted keeps the top-up step (unknown is never credit)', async () => {
    const failed = await mountOverview({ me: 'fail', stored: { balance: 5 } })
    expect(failed.get('[data-testid=overview-step-1]').text()).toContain('充值余额')
    expect(failed.find('[data-testid=overview-first-run-credit]').exists()).toBe(false)
    failed.unmount()
    const negative = await mountOverview({ me: { balance: -0.5 } })
    expect(negative.get('[data-testid=overview-step-1]').text()).toContain('充值余额')
    expect(negative.find('[data-testid=overview-first-run-credit]').exists()).toBe(false)
  })

  it('on first run 新建 Key appears once (the step); with keys the header button is back', async () => {
    const first = await mountOverview()
    const newKey = i18n.global.t('overview.newKey')
    expect(first.text().split(newKey).length - 1).toBe(1)
    expect(first.find('[data-testid=overview-new-key]').exists()).toBe(false)
    first.unmount()
    const later = await mountOverview({ keys: [key(1, standard)] })
    expect(later.find('[data-testid=overview-first-run]').exists()).toBe(false)
    expect(later.find('[data-testid=overview-new-key]').exists()).toBe(true)
    expect(linkTo(later, '[data-testid=overview-keys-link]')).toBe('/keys')
  })
})

describe('Overview zero-balance hint (in place of the no-requests line)', () => {
  const hint = '[data-testid=overview-zero-balance]'
  const noCalls = '[data-testid=overview-no-calls]'

  it('balance 0 on a fresh read, a key paid from the wallet: says so and links to top up', async () => {
    const w = await mountOverview({ keys: [key(1, standard)], me: { balance: 0 } })
    expect(w.get(hint).text()).toBe('余额为 $0.00，充值后才能使用。 去充值')
    expect(linkTo(w, hint)).toBe('/billing')
    expect(w.find(noCalls).exists()).toBe(false)
  })

  it('a negative balance is said as it is', async () => {
    const w = await mountOverview({ keys: [key(1, standard)], me: { balance: -0.25 }, locale: 'en' })
    expect(w.get(hint).text()).toBe('Your balance is -$0.25. Top up before using your key. Top up')
  })

  it('a balance above 0: the plain no-requests line', async () => {
    const w = await mountOverview({ keys: [key(1, standard)], me: { balance: 0.01 } })
    expect(w.find(hint).exists()).toBe(false)
    expect(w.get(noCalls).text()).toBe('还没有请求记录。 去接入')
  })

  it('the balance read failed or has no balance: unknown, never $0.00 (even when the stored copy says 0)', async () => {
    const failed = await mountOverview({ keys: [key(1, standard)], me: 'fail', stored: { balance: 0 } })
    expect(failed.find(hint).exists()).toBe(false)
    failed.unmount()
    const absent = await mountOverview({ keys: [key(1, standard)], me: { balance: undefined } })
    expect(absent.find(hint).exists()).toBe(false)
    expect(absent.find(noCalls).exists()).toBe(true)
  })

  it('keys that do not spend the wallet: free self-use hosting, a subscription plan, an active subscription', async () => {
    for (const k of [key(2, freeHosted), key(3, subPlan)]) {
      const w = await mountOverview({ keys: [k], me: { balance: 0 } })
      expect(w.find(hint).exists(), k.name).toBe(false)
      w.unmount()
    }
    const subscribed = await mountOverview({
      keys: [key(1, standard)],
      me: { balance: 0, subscriptions: [{ group_id: 1, status: 'active' } as UserSubscription] }
    })
    expect(subscribed.find(hint).exists()).toBe(false)
  })

  it('a usable free self-use key next to a paid one: the account works without a top-up, so no hint', async () => {
    const mixed = await mountOverview({ keys: [key(2, freeHosted), key(1, standard)], me: { balance: 0 } })
    expect(mixed.find(hint).exists()).toBe(false)
    expect(mixed.find(noCalls).exists()).toBe(true)
    mixed.unmount()
    // A disabled free key does not count.
    const off = { ...key(2, freeHosted), status: 'inactive' } as ApiKey
    const w = await mountOverview({ keys: [off, key(1, standard)], me: { balance: 0 } })
    expect(w.find(hint).exists()).toBe(true)
  })

  it('a key without its group, or more keys than were read: no hint', async () => {
    const bare = { ...key(1, standard), group: undefined } as ApiKey
    const w = await mountOverview({ keys: [bare], me: { balance: 0 } })
    expect(w.find(hint).exists()).toBe(false)
    w.unmount()
    const partial = await mountOverview({ keys: [key(1, standard)], total: 21, me: { balance: 0 } })
    expect(partial.find(hint).exists()).toBe(false)
  })

  it('the server runs in simple mode (no balance gate) or does not say: no hint', async () => {
    for (const run_mode of ['simple', undefined]) {
      const w = await mountOverview({ keys: [key(1, standard)], me: { balance: 0, run_mode } as Partial<User> })
      expect(w.find(hint).exists(), String(run_mode)).toBe(false)
      w.unmount()
    }
  })

  it('a balance read the store dropped (the session token changed while it ran) is not fresh', async () => {
    localStorage.setItem('auth_token', 'tok-A')
    const slowMe = deferred<User>()
    const w = await mountOverview({ keys: [key(1, standard)], mePromise: slowMe.promise, stored: { balance: 0 } })
    localStorage.setItem('auth_token', 'tok-B') // another tab signed in as someone else
    slowMe.resolve({ ...USER, balance: 0 })
    await flushPromises()
    expect(w.find(hint).exists()).toBe(false)
    localStorage.removeItem('auth_token')
  })

  it('the balance answered (adopted) but the session changed before the key list did: no hint', async () => {
    localStorage.setItem('auth_token', 'tok-A')
    const slowKeys = deferred<unknown>()
    const w = await mountOverview({ keys: [key(1, standard)], me: { balance: 0 }, keysPromise: slowKeys.promise })
    // /auth/me (A, $0) is adopted while the key list is still out; then another tab signs in as B.
    expect(api.me).toHaveBeenCalledTimes(1)
    localStorage.setItem('auth_token', 'tok-B')
    slowKeys.resolve({ items: [key(1, standard)], total: 1, page: 1, page_size: 20, pages: 1 })
    await flushPromises()
    expect(w.find('[data-testid=overview-key-count]').text()).toBe('1')
    expect(w.find(hint).exists()).toBe(false)
    localStorage.removeItem('auth_token')
  })

  it('same session throughout (token set and unchanged): the hint shows', async () => {
    localStorage.setItem('auth_token', 'tok-A')
    const w = await mountOverview({ keys: [key(1, standard)], me: { balance: 0 } })
    expect(w.find(hint).exists()).toBe(true)
    localStorage.removeItem('auth_token')
  })

  it('keys of another account (a tab switched accounts meanwhile): no hint', async () => {
    const w = await mountOverview({ keys: [key(1, standard)], me: { id: 6, balance: 0 } })
    expect(w.find(hint).exists()).toBe(false)
  })

  it('a key change elsewhere reads again; a balance read that fails in the newer round drops the hint', async () => {
    const w = await mountOverview({ keys: [key(1, standard)], me: { balance: 0 } })
    expect(w.find(hint).exists()).toBe(true)
    api.me.mockRejectedValueOnce({ status: 0, code: 'NETWORK' })
    useAppStore().noteDataChanged('keys')
    await flushPromises()
    expect(w.find(hint).exists()).toBe(false)
  })

  it('an older round answering late never brings the hint back over a newer read', async () => {
    const w = await mountOverview({ keys: [key(1, standard)], me: { balance: 5 } })
    const slowMe = deferred<User>()
    api.me.mockReturnValueOnce(slowMe.promise).mockResolvedValueOnce({ ...USER, balance: 5 })
    useAppStore().noteDataChanged('keys') // round A (slow balance read)
    await nextTick()
    useAppStore().noteDataChanged('keys') // round B
    await flushPromises()
    expect(api.me).toHaveBeenCalledTimes(3)
    slowMe.resolve({ ...USER, balance: 0 })
    await flushPromises()
    expect(useAuthStore().user?.balance).toBe(5)
    expect(w.find(hint).exists()).toBe(false)
  })
})

describe('Overview first paint (audit P2-11)', () => {
  it('one placeholder below the receipt until the first round answers; the sections then arrive together', async () => {
    const keys = deferred<unknown>()
    const w = await mountOverview({ keysPromise: keys.promise })
    expect(w.find('[data-testid=overview-loading]').attributes('aria-busy')).toBe('true')
    for (const id of ['overview-first-run', 'overview-recent', 'overview-identity']) expect(w.find(`[data-testid=${id}]`).exists(), id).toBe(false)
    // The receipt header is already there (balance from the session, skeletons for the figures).
    expect(w.find('[data-testid=overview-balance]').exists()).toBe(true)
    keys.resolve({ items: [], total: 0, page: 1, page_size: 20, pages: 1 })
    await flushPromises()
    expect(w.find('[data-testid=overview-loading]').exists()).toBe(false)
    expect(w.find('[data-testid=overview-first-run]').exists()).toBe(true)
    // First-run with no historical requests hides the empty recent-requests block.
    expect(w.find('[data-testid=overview-recent]').exists()).toBe(false)
  })

  it('a later round (a key changed elsewhere) keeps the page instead of the placeholder', async () => {
    const w = await mountOverview({ keys: [key(1, standard)] })
    const again = deferred<unknown>()
    api.list.mockReturnValueOnce(again.promise)
    useAppStore().noteDataChanged('keys')
    await nextTick()
    expect(w.find('[data-testid=overview-loading]').exists()).toBe(false)
    expect(w.find('[data-testid=overview-recent]').exists()).toBe(true)
    again.resolve({ items: [key(1, standard)], total: 1, page: 1, page_size: 20, pages: 1 })
    await flushPromises()
  })
})
