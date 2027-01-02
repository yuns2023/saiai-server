/** Buyer pages after the simplification: first-time key path, English-only copy, overview order. */
import { afterEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount, RouterLinkStub } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { i18n } from '@/i18n'
import type { ApiKey, Group, PublicSettings, UsageLog, User } from '@/types'

const api = vi.hoisted(() => ({
  list: vi.fn(),
  available: vi.fn(),
  rates: vi.fn(),
  create: vi.fn(),
  installCode: vi.fn(),
  update: vi.fn(),
  dashboard: vi.fn(),
  stats: vi.fn(),
  query: vi.fn(),
  me: vi.fn(),
  invites: vi.fn()
}))
vi.mock('@/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api')>()
  return {
    ...actual,
    keysApi: { ...actual.keysApi, list: api.list, create: api.create, update: api.update, remove: vi.fn(), installCode: api.installCode },
    groupsApi: { available: api.available, rates: api.rates },
    usageApi: { ...actual.usageApi, dashboard: api.dashboard, stats: api.stats, query: api.query },
    authApi: { ...actual.authApi, me: api.me },
    invitesApi: { ...actual.invitesApi, overview: api.invites }
  }
})
vi.mock('vue-router', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-router')>()
  return { ...actual, useRoute: () => ({ query: { new: '1' } }), useRouter: () => ({ replace: vi.fn(), push: vi.fn() }) }
})

import KeysView from '../KeysView.vue'
import OverviewView from '../OverviewView.vue'
import { useAppStore } from '@/stores/app'
import { useAuthStore } from '@/stores/auth'
import { useHostedStore } from '@/stores/hosted'

/** CJK ideographs, kana, full-width forms and curly quotes: none may appear in English main content. */
const NOT_ENGLISH = /[‘’“”　-ヿ㐀-鿿＀-￯]/

const ask = { id: 12, name: 'Max', platform: 'anthropic', rate_multiplier: 1, market_pricing: 'ask', market_ask_min: '0.0300', market_ask_max: '0.3000', market_ask_step: '0.0100' } as Group
const fixed = { id: 4, name: 'Claude', platform: 'anthropic', rate_multiplier: 1 } as Group
const USER = { id: 5, email: 'a@example.com', username: 'amanda', balance: 10 } as User

function key(over: Partial<ApiKey> = {}): ApiKey {
  return {
    id: 21, name: 'Work laptop', key: 'TEST_ONLY_' + 'AOG_KEY_21', group_id: 12, group: ask, status: 'active', quota: 0, quota_used: 1.2, max_concurrency: 5,
    rate_limit_5h: 0, rate_limit_1d: 0, rate_limit_7d: 0, ip_whitelist: [], ip_blacklist: [], market_max_rate: '0.1000', last_used_at: null,
    ...over
  } as unknown as ApiKey
}

enableAutoUnmount(afterEach)

async function mountKeys(opts: { codes?: boolean; locale?: 'en' | 'zh'; items?: ApiKey[]; baseUrl?: string } = {}) {
  const items = opts.items ?? [key()]
  api.installCode.mockReset().mockResolvedValue({ code: 'Q7M2K9XW4TRB', expires_at: new Date(Date.now() + 600_000).toISOString() })
  api.list.mockReset().mockResolvedValue({ items, page: 1, pages: 1, total: items.length })
  api.available.mockReset().mockResolvedValue([ask, fixed])
  api.rates.mockReset().mockResolvedValue({})
  const pinia = createPinia()
  setActivePinia(pinia)
  useAppStore().settings = { aitp_install_code_enabled: opts.codes ?? true, api_base_url: opts.baseUrl ?? 'https://ccyou.dev' } as PublicSettings
  i18n.global.locale.value = opts.locale ?? 'en'
  const w = mount(KeysView, { attachTo: document.body, global: { plugins: [pinia, i18n], stubs: { RouterLink: RouterLinkStub, Pager: true } } })
  await flushPromises()
  return w
}

describe('KeysView first-time path', () => {
  it('?new=1 opens the create form; after creating, focus lands on the next step above the setup panel', async () => {
    const w = await mountKeys({ items: [] })
    const form = w.get('form')
    expect(form.get('[data-testid=key-more]').attributes('aria-expanded')).toBe('false')
    const created = key({ id: 30, name: 'My key', key: 'TEST_ONLY_' + 'AOG_KEY_30' })
    api.create.mockResolvedValue(created)
    api.list.mockResolvedValue({ items: [created], page: 1, pages: 1, total: 1 })
    api.installCode.mockResolvedValue({ code: 'Q7M2K9XW4TRB', expires_at: new Date(Date.now() + 600_000).toISOString() })
    await form.get('[data-testid=key-cap-input]').setValue('0.1')
    await form.trigger('submit')
    await flushPromises()
    expect(api.create).toHaveBeenCalledWith({ name: 'My key', group_id: 12, market_max_rate: '0.1' })
    const next = w.get('[data-testid=key-created-next]')
    expect(next.text()).toBe(i18n.global.t('keys.createdNextCode', { cmd: 'claude' }))
    expect(document.activeElement).toBe(next.element)
    // The real setup panel for this key is open and its install command was generated without a click (once).
    // With install codes on the panel shows no key-bearing command; the full key stays behind More → show full key.
    expect(api.installCode).toHaveBeenCalledTimes(1)
    expect(w.get('[data-testid=connect-code-command] pre').text()).toContain('/i/Q7M2K9XW4TRB')
    expect(w.text()).not.toContain('TEST_ONLY_AOG_KEY_30')
  })

  it('without install codes the next step says to copy the command', async () => {
    const w = await mountKeys({ items: [], codes: false })
    const created = key({ id: 31 })
    api.create.mockResolvedValue(created)
    api.list.mockResolvedValue({ items: [created], page: 1, pages: 1, total: 1 })
    await w.get('form [data-testid=key-cap-input]').setValue('0.1')
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(w.get('[data-testid=key-created-next]').text()).toBe(i18n.global.t('keys.createdNext', { cmd: 'claude' }))
    expect(w.find('[data-testid=connect-install]').exists()).toBe(true)
  })

  it('install codes on but the site address is misconfigured: the next step does not point at a missing button', async () => {
    const w = await mountKeys({ items: [], baseUrl: 'ftp://ccyou.dev' })
    const created = key({ id: 32 })
    api.create.mockResolvedValue(created)
    api.list.mockResolvedValue({ items: [created], page: 1, pages: 1, total: 1 })
    await w.get('form [data-testid=key-cap-input]').setValue('0.1')
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(w.get('[data-testid=key-created-next]').text()).toBe(i18n.global.t('keys.createdNextNone'))
    expect(w.find('[data-testid=connect-code-generate]').exists()).toBe(false)
    expect(w.find('[data-testid=connect-no-oneline]').exists()).toBe(true)
  })

  it('a refused limit (concurrency 1001) opens the limits in the form and keeps the message there, not only in a toast', async () => {
    const w = await mountKeys({ items: [] })
    const notify = vi.spyOn(useAppStore(), 'notify')
    api.create.mockRejectedValueOnce({ status: 400, reason: 'API_KEY_MAX_CONCURRENCY_INVALID', message: 'max_concurrency must be between 1 and 1000', metadata: { max: '1000' } })
    const form = w.get('form')
    await form.get('[data-testid=key-cap-input]').setValue('0.1')
    await form.get('[data-testid=key-more]').trigger('click')
    await form.findAll('[data-testid=key-limits] input[type=number]')[2].setValue('1001')
    await form.get('[data-testid=key-more]').trigger('click') // collapsed again before saving
    await form.trigger('submit')
    await flushPromises()
    expect(api.create).toHaveBeenCalledWith({ name: 'My key', group_id: 12, max_concurrency: 1001, market_max_rate: '0.1' })
    expect(notify).toHaveBeenLastCalledWith('error', 'Max concurrency must be between 1 and 1000.')
    expect(form.get('[data-testid=key-more]').attributes('aria-expanded')).toBe('true')
    expect(form.get('[data-testid=key-limits] [data-testid=key-server-error]').text()).toBe('Max concurrency must be between 1 and 1000.')
    // A new attempt clears it; an invalid IP list is said under the lists.
    api.create.mockRejectedValueOnce({ status: 400, reason: 'INVALID_IP_PATTERN', message: 'invalid IP or CIDR pattern' })
    await form.trigger('submit')
    await flushPromises()
    expect(form.findAll('[data-testid=key-server-error]').map((e) => e.text())).toEqual([i18n.global.t('keys.errors.ip')])
  })

  it('a refused edit stays in that edit form', async () => {
    const w = await mountKeys()
    w.findAll('form').length && (await w.findAll('button').find((b) => b.text() === 'Cancel')!.trigger('click'))
    await w.findAll('button').find((b) => b.text() === 'Edit')!.trigger('click')
    // A refusal without a known reason: the localized fallback, never the server's text.
    api.update.mockRejectedValueOnce({ status: 400, reason: 'SOMETHING_NEW', message: 'boom' })
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(w.get('form [data-testid=key-server-error]').text()).toBe(i18n.global.t('common.saveFailed'))
    // No answer / a server failure: it may have been saved, so it says to check, not to retry.
    api.update.mockRejectedValueOnce({ status: 500, message: 'boom' })
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(w.get('form [data-testid=key-server-error]').text()).toBe(i18n.global.t('keys.saveUnknown'))
    // Opening another row's action clears it.
    await w.findAll('button').find((b) => b.text() === 'Edit')!.trigger('click')
    await w.findAll('button').find((b) => b.text() === 'Edit')!.trigger('click')
    expect(w.find('form [data-testid=key-server-error]').exists()).toBe(false)
  })

  it('a refused create keeps the form (and its inputs) and shows the plain error', async () => {
    const w = await mountKeys({ items: [] })
    const notify = vi.spyOn(useAppStore(), 'notify')
    api.create.mockRejectedValueOnce({ status: 400, reason: 'MARKET_CAP_BELOW_MIN', message: 'x', metadata: { min: '0.0300' } })
    await w.get('form [data-testid=key-cap-input]').setValue('0.1')
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(notify).toHaveBeenLastCalledWith('error', 'The max price cannot be below the lowest price in this plan (0.03).')
    expect(w.get('form [data-testid=key-cap] [data-testid=key-server-error]').text()).toBe('The max price cannot be below the lowest price in this plan (0.03).')
    expect((w.get('form [data-testid=key-cap-input]').element as HTMLInputElement).value).toBe('0.1')
    expect(w.find('[data-testid=key-created-next]').exists()).toBe(false)
  })
})

describe('English buyer pages', () => {
  it('keys list, create form (limits open) and edit form contain no CJK or curly quotes', async () => {
    const w = await mountKeys({ items: [key(), key({ id: 22, group_id: 4, group: fixed, market_max_rate: null })] })
    await w.get('form [data-testid=key-more]').trigger('click')
    await w.findAll('button').find((b) => b.text() === 'Edit')!.trigger('click')
    expect(w.findAll('form')).toHaveLength(2)
    expect(w.text()).not.toMatch(NOT_ENGLISH)
    expect(w.text()).not.toMatch(/\b(ask tier|free price|rate factor|group)\b/i)
  })

  it('overview contains no CJK or curly quotes', async () => {
    const w = await mountOverview({ locale: 'en' })
    expect(w.text()).not.toMatch(NOT_ENGLISH)
  })
})

async function mountOverview(opts: { locale?: 'en' | 'zh'; keys?: number | 'fail'; logs?: UsageLog[]; owner?: boolean; recentFail?: boolean } = {}) {
  api.dashboard.mockReset().mockResolvedValue({ today_actual_cost: 0.0412, today_requests: 23 })
  api.stats.mockReset().mockResolvedValue({ total_actual_cost: 4.31 })
  api.query.mockReset().mockResolvedValue({ items: opts.logs ?? [], total: 0, page: 1, page_size: 8, pages: 0 })
  if (opts.recentFail) api.query.mockRejectedValueOnce(new Error('down'))
  if (opts.keys === 'fail') api.list.mockReset().mockRejectedValue(new Error('down'))
  else api.list.mockReset().mockResolvedValue({ items: [], total: opts.keys ?? 2, page: 1, page_size: 1, pages: 1 })
  api.me.mockReset().mockResolvedValue(USER)
  api.invites.mockReset().mockResolvedValue(null)
  const pinia = createPinia()
  setActivePinia(pinia)
  useAppStore().settings = { user_invite_enabled: false } as PublicSettings
  const auth = useAuthStore()
  auth.token = 'token'
  auth.user = USER
  useHostedStore().accounts = opts.owner
    ? [{ account_id: 8, current: true, display_name: 'x', platform: 'anthropic', type: 'setup-token', status: 'available', updated_at: null, stale: false, windows: [], last_24h: null, last_7d: null }]
    : []
  i18n.global.locale.value = opts.locale ?? 'en'
  const w = mount(OverviewView, { global: { plugins: [pinia, i18n], stubs: { RouterLink: RouterLinkStub, ChargeTable: true } } })
  await flushPromises()
  return w
}

/** Document order of the given test ids (missing ones fail). */
function order(w: Awaited<ReturnType<typeof mountOverview>>, ids: string[]): string[] {
  const els = ids.map((id) => w.get(`[data-testid=${id}]`).element)
  return [...ids].sort((a, b) => {
    const x = els[ids.indexOf(a)]
    const y = els[ids.indexOf(b)]
    return x.compareDocumentPosition(y) & Node.DOCUMENT_POSITION_FOLLOWING ? -1 : 1
  })
}

describe('OverviewView order', () => {
  it('top: balance, today, keys (count + link); then recent requests; owner lines below; no duplicate footer identity', async () => {
    const w = await mountOverview({ owner: true })
    const ids = ['overview-balance', 'overview-today', 'overview-keys', 'overview-recent', 'overview-services']
    expect(order(w, ids)).toEqual(ids)
    expect(w.find('[data-testid=overview-identity]').exists()).toBe(false)
    expect(w.get('[data-testid=overview-key-count]').text()).toBe('2')
    expect(w.get('[data-testid=overview-keys-link]').findComponent(RouterLinkStub).props('to')).toBe('/keys')
    // Requests today and this month are still shown, lower down, without the bare charge row hint.
    expect(w.get('[data-testid=overview-secondary]').text()).toContain('23')
    expect(w.get('[data-testid=overview-secondary]').text()).toContain('$4.31')
    expect(w.get('[data-testid=overview-secondary]').text()).not.toContain(i18n.global.t('charge.rowHint'))
    // Owner info is kept.
    expect(w.find('[data-testid=overview-hosted]').exists()).toBe(true)
  })

  it('no key yet and no historical requests: count 0, first-run steps shown, empty recent section hidden', async () => {
    const w = await mountOverview({ keys: 0 })
    expect(w.get('[data-testid=overview-key-count]').text()).toBe('0')
    // The steps carry the only link to the create form.
    expect(w.find('[data-testid=overview-keys-link]').exists()).toBe(false)
    expect(w.find('[data-testid=overview-new-key]').exists()).toBe(false)
    expect(w.text()).toContain(i18n.global.t('overview.firstRunTitleTwo'))
    expect(w.find('[data-testid=overview-first-run]').exists()).toBe(true)
    expect(w.find('[data-testid=overview-recent]').exists()).toBe(false)
    expect(w.find('[data-testid=overview-no-calls]').exists()).toBe(false)
  })

  it('keys but no call yet: points to the setup step', async () => {
    const w = await mountOverview({ keys: 1 })
    expect(w.get('[data-testid=overview-no-calls]').text()).toContain(i18n.global.t('overview.noCallsYet'))
    expect(w.text()).not.toContain(i18n.global.t('overview.firstRunTitleTwo'))
  })

  it('reads the key count again on every visit (a key created elsewhere meanwhile is never missed)', async () => {
    const first = await mountOverview({ keys: 0 })
    expect(first.text()).toContain(i18n.global.t('overview.firstRunTitleTwo'))
    first.unmount()
    const again = await mountOverview({ keys: 1 })
    expect(again.get('[data-testid=overview-key-count]').text()).toBe('1')
    expect(again.text()).not.toContain(i18n.global.t('overview.firstRunTitleTwo'))
  })

  it('an unreadable key count shows — (never 0) and makes no first-run or no-call claim', async () => {
    const w = await mountOverview({ keys: 'fail' })
    expect(w.get('[data-testid=overview-key-count]').text()).toBe('—')
    expect(w.text()).not.toContain(i18n.global.t('overview.firstRunTitleTwo'))
    expect(w.find('[data-testid=overview-no-calls]').exists()).toBe(false)
  })
})

describe('OverviewView load rounds', () => {
  function deferred<T>() {
    let resolve!: (v: T) => void
    let reject!: (e: unknown) => void
    const promise = new Promise<T>((res, rej) => ((resolve = res), (reject = rej)))
    return { promise, resolve, reject }
  }

  it('Retry where the key list read fails shows — (not the earlier 0)', async () => {
    const w = await mountOverview({ keys: 0, recentFail: true })
    expect(w.get('[data-testid=overview-key-count]').text()).toBe('0')
    api.list.mockRejectedValueOnce(new Error('down again'))
    await w.findAll('button').find((b) => b.text() === i18n.global.t('common.retry'))!.trigger('click')
    await flushPromises()
    expect(w.get('[data-testid=overview-key-count]').text()).toBe('—')
    expect(w.text()).not.toContain(i18n.global.t('overview.firstRunTitleTwo'))
  })

  it('an older round that answers after a newer one never writes over it', async () => {
    const w = await mountOverview({ keys: 0, recentFail: true })
    const retry = () => w.findAll('button').find((b) => b.text() === i18n.global.t('common.retry'))!
    // Round A (slow): 7 keys, today $9. Round B (fast): 3 keys, today $1.
    const slowKeys = deferred<unknown>()
    const slowDash = deferred<unknown>()
    api.list.mockReturnValueOnce(slowKeys.promise).mockResolvedValueOnce({ items: [], total: 3, page: 1, page_size: 1, pages: 1 })
    api.dashboard.mockReturnValueOnce(slowDash.promise).mockResolvedValueOnce({ today_actual_cost: 1, today_requests: 1 })
    api.query.mockRejectedValueOnce(new Error('still down')).mockResolvedValueOnce({ items: [], total: 0, page: 1, page_size: 8, pages: 0 })
    await retry().trigger('click') // round A
    await retry().trigger('click') // round B, while A is still pending
    await flushPromises()
    expect(w.get('[data-testid=overview-key-count]').text()).toBe('3')
    slowKeys.resolve({ items: [], total: 7, page: 1, page_size: 1, pages: 1 })
    slowDash.resolve({ today_actual_cost: 9, today_requests: 9 })
    await flushPromises()
    expect(w.get('[data-testid=overview-key-count]').text()).toBe('3')
    expect(w.get('[data-testid=overview-today]').text()).toContain('$1.0000')
  })
})
