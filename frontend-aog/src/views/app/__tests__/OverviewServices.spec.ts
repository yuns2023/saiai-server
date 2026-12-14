import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount, RouterLinkStub } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { i18n } from '@/i18n'
import type { OwnedAccount } from '@/api'
import type { PublicSettings, User, UserInviteOverview } from '@/types'

const api = vi.hoisted(() => ({
  invites: { overview: vi.fn(), create: vi.fn(), revoke: vi.fn() },
  usage: {
    dashboard: vi.fn(),
    stats: vi.fn(),
    query: vi.fn()
  },
  keys: { list: vi.fn() },
  me: vi.fn()
}))
vi.mock('@/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api')>()
  return {
    ...actual,
    invitesApi: api.invites,
    usageApi: { ...actual.usageApi, ...api.usage },
    keysApi: { ...actual.keysApi, list: api.keys.list },
    authApi: { ...actual.authApi, me: api.me }
  }
})

import OverviewView from '../OverviewView.vue'
import { useAppStore } from '@/stores/app'
import { useAuthStore } from '@/stores/auth'
import { useHostedStore } from '@/stores/hosted'

const USER = { id: 5, email: 'a@b.c', username: 'a', balance: 10 } as User

const invites = (over: Partial<UserInviteOverview> = {}): UserInviteOverview => ({
  enabled: true,
  eligible: true,
  max_unused: 5,
  max_total: 0,
  unused: 0,
  invited: 0,
  daily_limit_reached: false,
  max_per_week: 5,
  created_this_week: 2,
  weekly_limit_reached: false,
  can_create: true,
  codes: [],
  pagination: { total: 0, page: 1, page_size: 1, pages: 1 },
  ...over
})

function account(over: Partial<OwnedAccount> = {}): OwnedAccount {
  return {
    account_id: 12,
    current: true,
    display_name: '托管号 #12',
    platform: 'anthropic',
    type: 'setup-token',
    status: 'available',
    updated_at: null,
    stale: false,
    windows: [],
    last_24h: null,
    last_7d: null,
    ...over
  }
}

async function mountOverview(opts: { inviteSetting?: boolean; owned?: OwnedAccount[]; locale?: 'zh' | 'en' } = {}) {
  const pinia = createPinia()
  setActivePinia(pinia)
  useAppStore().settings = { user_invite_enabled: opts.inviteSetting ?? true, invite_reward_enabled: false } as PublicSettings
  const auth = useAuthStore()
  auth.token = 'token'
  auth.user = USER
  useHostedStore().accounts = opts.owned ?? []
  i18n.global.locale.value = opts.locale ?? 'zh'
  const w = mount(OverviewView, { global: { plugins: [pinia, i18n], stubs: { RouterLink: RouterLinkStub, ChargeTable: true } } })
  await flushPromises()
  return w
}

const links = (w: Awaited<ReturnType<typeof mountOverview>>, testid: string) =>
  w.find(`[data-testid=${testid}]`).findAllComponents(RouterLinkStub).map((l) => l.props('to'))

enableAutoUnmount(afterEach)

describe('OverviewView account service lines', () => {
  beforeEach(() => {
    api.invites.overview.mockReset().mockResolvedValue(invites())
    api.usage.dashboard.mockReset().mockResolvedValue({ today_actual_cost: 0, today_requests: 0 })
    api.usage.stats.mockReset().mockResolvedValue({ total_actual_cost: 0 })
    api.usage.query.mockReset().mockResolvedValue({ items: [], total: 0, page: 1, page_size: 8, pages: 0 })
    api.keys.list.mockReset().mockResolvedValue({ items: [], total: 1, page: 1, page_size: 1, pages: 1 })
    api.me.mockReset().mockResolvedValue(USER)
  })

  it('shows nothing extra without hosted accounts or invitations', async () => {
    const w = await mountOverview({ inviteSetting: false })
    expect(w.find('[data-testid=overview-services]').exists()).toBe(false)
    expect(api.invites.overview).not.toHaveBeenCalled()
  })

  it('links current hosted accounts to /hosted', async () => {
    const w = await mountOverview({ inviteSetting: false, owned: [account(), account({ account_id: 13 })] })
    const row = w.find('[data-testid=overview-hosted]')
    // An older server says nothing about sharing: no count at all (not even "当前 2 个").
    expect(row.text()).not.toContain('当前')
    expect(row.find('[data-testid=overview-hosted-counts]').exists()).toBe(false)
    expect(row.text()).toContain('查看额度与用量')
    expect(links(w, 'overview-hosted')).toEqual(['/hosted'])
  })

  it('still links past-only hosted accounts, worded as history', async () => {
    const w = await mountOverview({ inviteSetting: false, owned: [account({ current: false, status: null })] })
    expect(w.find('[data-testid=overview-hosted]').text()).toContain('仅有历史记录')
    expect(w.find('[data-testid=overview-hosted]').text()).toContain('查看历史用量')
    expect(links(w, 'overview-hosted')).toEqual(['/hosted'])
  })

  it('follows the hosted store when the shell finds an account later', async () => {
    const w = await mountOverview({ inviteSetting: false })
    expect(w.find('[data-testid=overview-hosted]').exists()).toBe(false)
    useHostedStore().accounts = [account()]
    await flushPromises()
    expect(w.find('[data-testid=overview-hosted]').exists()).toBe(true)
  })

  it('asks for one invitation page and shows what is left in the rolling 7 days', async () => {
    const w = await mountOverview()
    expect(api.invites.overview).toHaveBeenCalledWith(1, 1)
    expect(w.find('[data-testid=overview-invites]').text()).toContain('近 7 天还可生成 3 个邀请码')
    expect(links(w, 'overview-invites')).toEqual(['/invites'])
  })

  it('an answer without created_this_week says the count is unknown (never "5 left")', async () => {
    const res = invites()
    delete (res as Partial<UserInviteOverview>).created_this_week
    api.invites.overview.mockResolvedValue(res)
    const w = await mountOverview()
    const text = w.find('[data-testid=overview-invites]').text()
    expect(text).toContain('近 7 天还可生成 — 个邀请码')
    expect(text).not.toContain('5 个')
  })

  it('a key or invitation write that finishes after the page opened makes it read those figures again', async () => {
    const w = await mountOverview()
    expect(w.find('[data-testid=overview-key-count]').text()).toBe('1')
    api.keys.list.mockResolvedValueOnce({ items: [], total: 2, page: 1, page_size: 1, pages: 1 })
    useAppStore().noteDataChanged('keys')
    await flushPromises()
    expect(w.find('[data-testid=overview-key-count]').text()).toBe('2')
    api.invites.overview.mockResolvedValueOnce(invites({ created_this_week: 4 }))
    useAppStore().noteDataChanged('invites')
    await flushPromises()
    expect(w.find('[data-testid=overview-invites]').text()).toContain('近 7 天还可生成 1 个邀请码')
  })

  it('without a weekly cap says codes can be generated', async () => {
    api.invites.overview.mockResolvedValue(invites({ max_per_week: 0, created_this_week: 0 }))
    const w = await mountOverview()
    expect(w.find('[data-testid=overview-invites]').text()).toContain('可以生成邀请码')
    expect(links(w, 'overview-invites')).toEqual(['/invites'])
  })

  it('says the week is used up instead of "0 left"', async () => {
    api.invites.overview.mockResolvedValue(invites({ created_this_week: 5, weekly_limit_reached: true, can_create: false }))
    const w = await mountOverview()
    const text = w.find('[data-testid=overview-invites]').text()
    expect(text).toContain('近 7 天的邀请码已用完')
    expect(text).not.toContain('0 个')
    expect(links(w, 'overview-invites')).toEqual(['/invites'])
  })

  it('does not promise a code when another limit blocks it', async () => {
    api.invites.overview.mockResolvedValue(invites({ unused: 5, can_create: false }))
    const w = await mountOverview()
    expect(w.find('[data-testid=overview-invites]').text()).toContain('现在不能生成新的邀请码')
  })

  it('sends users who have not topped up to /billing', async () => {
    api.invites.overview.mockResolvedValue(invites({ eligible: false, can_create: false }))
    const w = await mountOverview()
    expect(w.find('[data-testid=overview-invites]').text()).toContain('充值一次后即可邀请好友（用余额买的兑换码不计入）')
    expect(links(w, 'overview-invites')).toEqual(['/billing'])
  })

  it('hides the invitation line when the server reports invites off or the request fails', async () => {
    api.invites.overview.mockResolvedValue(invites({ enabled: false }))
    expect((await mountOverview()).find('[data-testid=overview-invites]').exists()).toBe(false)
    api.invites.overview.mockRejectedValue(new Error('boom'))
    const failed = await mountOverview()
    expect(failed.find('[data-testid=overview-invites]').exists()).toBe(false)
    expect(failed.find('[role=alert]').exists()).toBe(false)
  })

  it('holds the invitation row while the request is pending, then fills it', async () => {
    let resolve: (v: UserInviteOverview) => void = () => undefined
    api.invites.overview.mockReturnValue(new Promise<UserInviteOverview>((r) => (resolve = r)))
    const w = await mountOverview()
    const row = w.find('[data-testid=overview-invites]')
    expect(row.find('.skeleton').exists()).toBe(true)
    expect(row.find('dd').attributes('aria-busy')).toBe('true')
    expect(row.find('.skeleton .sr-only').text()).toBe('正在加载邀请情况…')
    resolve(invites())
    await flushPromises()
    expect(w.find('[data-testid=overview-invites] .skeleton').exists()).toBe(false)
    expect(w.find('[data-testid=overview-invites]').text()).toContain('近 7 天还可生成 3 个邀请码')
  })

  it('follows the public invite switch after mount', async () => {
    const w = await mountOverview({ inviteSetting: false })
    expect(api.invites.overview).not.toHaveBeenCalled()
    const app = useAppStore()
    app.settings = { user_invite_enabled: true, invite_reward_enabled: false } as PublicSettings
    await flushPromises()
    expect(api.invites.overview).toHaveBeenCalledTimes(1)
    expect(w.find('[data-testid=overview-invites]').exists()).toBe(true)
    app.settings = { user_invite_enabled: false, invite_reward_enabled: false } as PublicSettings
    await flushPromises()
    expect(w.find('[data-testid=overview-invites]').exists()).toBe(false)
  })

  it('drops an answer that arrives after invites were switched off', async () => {
    let resolve: (v: UserInviteOverview) => void = () => undefined
    api.invites.overview.mockReturnValue(new Promise<UserInviteOverview>((r) => (resolve = r)))
    const w = await mountOverview()
    useAppStore().settings = { user_invite_enabled: false, invite_reward_enabled: false } as PublicSettings
    await flushPromises()
    resolve(invites())
    await flushPromises()
    expect(w.find('[data-testid=overview-invites]').exists()).toBe(false)
  })

  it('shows both lines together, in English too', async () => {
    const w = await mountOverview({ owned: [account()], locale: 'en' })
    const services = w.find('[data-testid=overview-services]')
    expect(services.text()).toContain('View quota and usage')
    expect(services.text()).toContain('3 more in the last 7 days')
    i18n.global.locale.value = 'zh'
  })

  describe('hosted line with sharing state (server sends market_status)', () => {
    const sum = (owner_earning?: string) => ({ self_requests: 0, self_standard_cost: 0, others_requests: 0, others_standard_cost: 0, ...(owner_earning !== undefined ? { owner_earning } : {}) })
    const shared = (id: number, over: Partial<OwnedAccount> = {}) =>
      account({ account_id: id, market_status: 'listed', owner_paused: false, withdraw_requested: false, last_24h: sum('0'), last_7d: sum('1.25'), ...over })

    it('counts by state, 7-day sale earnings of current and past accounts (reversals included), all-shared notice', async () => {
      const w = await mountOverview({
        inviteSetting: false,
        owned: [shared(8), shared(9, { last_7d: sum('0.5') }), account({ account_id: 3, current: false, status: null, market_status: null, last_7d: sum('-0.25') })]
      })
      expect(w.get('[data-testid=overview-hosted-counts]').text()).toBe('共享中 2 · 自用 0')
      expect(w.get('[data-testid=overview-hosted-earning]').text()).toBe('我的号近 7 天出售收益（含扣回） $1.50')
      expect(w.get('[data-testid=overview-all-shared]').text()).toBe('你名下的 2 个托管号都在共享中')
      expect(links(w, 'overview-hosted')).toEqual([{ path: '/hosted', query: { tab: 'accounts' } }])
    })

    it('paused and stopping are counted apart and break "all shared"; a negative total is shown as such', async () => {
      const w = await mountOverview({
        inviteSetting: false,
        owned: [
          shared(8, { last_7d: sum('-0.4') }),
          shared(9, { owner_paused: true, last_7d: sum('0') }),
          shared(10, { withdraw_requested: true, last_7d: sum('0') }),
          shared(11, { market_status: null, last_7d: sum('0') })
        ]
      })
      expect(w.get('[data-testid=overview-hosted-counts]').text()).toBe('共享中 1 · 自用 1 · 暂停 1 · 停止托管中 1')
      expect(w.get('[data-testid=overview-hosted-earning]').text()).toContain('-$0.40')
      expect(w.find('[data-testid=overview-all-shared]').exists()).toBe(false)
      expect(links(w, 'overview-hosted')).toEqual(['/hosted'])
    })

    it('an account without the earning, or a failed list read, shows — (never $0.00)', async () => {
      const w = await mountOverview({ inviteSetting: false, owned: [shared(8), shared(9, { last_7d: sum() })] })
      expect(w.get('[data-testid=overview-hosted-earning]').text()).toBe('我的号近 7 天出售收益（含扣回） —')
      w.unmount()
      const f = await mountOverview({ inviteSetting: false, owned: [shared(8)] })
      useHostedStore().failed = true
      await flushPromises()
      expect(f.get('[data-testid=overview-hosted-earning]').text()).toContain('—')
      expect(f.get('[data-testid=overview-hosted-earning]').text()).not.toContain('$')
    })

    it('an older server (no market_status, no earning): no counts row, earnings —, no notice', async () => {
      const w = await mountOverview({ inviteSetting: false, owned: [account(), account({ account_id: 13 })] })
      expect(w.get('[data-testid=overview-hosted]').text()).not.toContain('当前')
      expect(w.find('[data-testid=overview-hosted-counts]').exists()).toBe(false)
      expect(w.get('[data-testid=overview-hosted-earning]').text()).toBe('我的号近 7 天出售收益（含扣回） —')
      expect(w.find('[data-testid=overview-all-shared]').exists()).toBe(false)
    })

    it('owner flags missing: no counts and no "all shared" (nothing unproven is claimed)', async () => {
      const w = await mountOverview({ inviteSetting: false, owned: [shared(8, { owner_paused: undefined }), shared(9)] })
      expect(w.find('[data-testid=overview-hosted-counts]').exists()).toBe(false)
      expect(w.find('[data-testid=overview-all-shared]').exists()).toBe(false)
      expect(w.get('[data-testid=overview-hosted-earning]').text()).toContain('$2.50')
    })

    it('a listing write open or not re-read yet, or a failed read: no counts and no notice', async () => {
      const w = await mountOverview({ inviteSetting: false, owned: [shared(8), shared(9)] })
      expect(w.find('[data-testid=overview-all-shared]').exists()).toBe(true)
      useHostedStore().beginListingWrite()
      await flushPromises()
      expect(w.find('[data-testid=overview-all-shared]').exists()).toBe(false)
      expect(w.find('[data-testid=overview-hosted-counts]').exists()).toBe(false)
      expect(w.get('[data-testid=overview-hosted]').text()).not.toContain('当前')
    })
    it('accounts that need attention lead the line, linking to the first one on 我的号; a failed read says unknown', async () => {
      const w = await mountOverview({
        inviteSetting: false,
        owned: [shared(8), shared(9, { status: 'needs_attention' }), shared(10, { status: 'needs_attention' }), account({ account_id: 3, current: false, status: 'needs_attention' })]
      })
      const line = w.get('[data-testid=overview-hosted-attention]')
      // Past accounts never count.
      expect(line.text()).toBe('2 个号需要处理 →')
      expect(line.findComponent(RouterLinkStub).props('to')).toEqual({ path: '/hosted', query: { tab: 'accounts', focus: '9' } })
      expect(line.classes()).toContain('max-sm:min-h-11')
      // First in the line.
      expect(w.get('[data-testid=overview-hosted] dd').element.firstElementChild?.getAttribute('data-testid')).toBe('overview-hosted-attention')
      // A failed list read is unknown, never "none".
      useHostedStore().failed = true
      await flushPromises()
      expect(w.find('[data-testid=overview-hosted-attention]').exists()).toBe(false)
      expect(w.get('[data-testid=overview-hosted-attention-unknown]').text()).toBe('需处理的号：—（号列表没有读到）')
    })

    it('no account needs attention: no line; a current account without a status: unknown', async () => {
      const w = await mountOverview({ inviteSetting: false, owned: [shared(8)] })
      expect(w.find('[data-testid=overview-hosted-attention]').exists()).toBe(false)
      expect(w.find('[data-testid=overview-hosted-attention-unknown]').exists()).toBe(false)
      w.unmount()
      const u = await mountOverview({ inviteSetting: false, owned: [shared(8, { status: null })] })
      expect(u.find('[data-testid=overview-hosted-attention-unknown]').exists()).toBe(true)
      u.unmount()
      // Only past accounts on hand and the re-read failed: unknown too (the failure is checked first).
      const p = await mountOverview({ inviteSetting: false, owned: [account({ account_id: 3, current: false, status: null })] })
      useHostedStore().failed = true
      await flushPromises()
      expect(p.find('[data-testid=overview-hosted-attention-unknown]').exists()).toBe(true)
    })

    it('the attention line in English counts one account as one', async () => {
      const w = await mountOverview({ inviteSetting: false, owned: [shared(9, { status: 'needs_attention' })], locale: 'en' })
      expect(w.get('[data-testid=overview-hosted-attention]').text()).toBe('1 account needs attention →')
      i18n.global.locale.value = 'zh'
    })
  })
})

describe('OverviewView invite reward line', () => {
  beforeEach(() => {
    api.usage.dashboard.mockReset().mockResolvedValue({ today_actual_cost: 0, today_requests: 0 })
    api.usage.stats.mockReset().mockResolvedValue({ total_actual_cost: 0 })
    api.usage.query.mockReset().mockResolvedValue({ items: [], total: 0, page: 1, page_size: 8, pages: 0 })
    api.keys.list.mockReset().mockResolvedValue({ items: [], total: 1, page: 1, page_size: 1, pages: 1 })
    api.me.mockReset().mockResolvedValue(USER)
  })

  const reward = (mine: string, extra: Record<string, unknown> = {}) => ({
    enabled: true,
    amount_usd: 1,
    threshold_usd: 0.5,
    inviter_cap: 10,
    window_days: 30,
    slots_used: 0,
    granted_total: 0,
    mine,
    ...extra
  })

  async function mountWith(settings: Partial<PublicSettings>, answer: UserInviteOverview) {
    api.invites.overview.mockReset().mockResolvedValue(answer)
    const pinia = createPinia()
    setActivePinia(pinia)
    useAppStore().settings = settings as PublicSettings
    const auth = useAuthStore()
    auth.token = 'token'
    auth.user = USER
    useHostedStore().accounts = []
    i18n.global.locale.value = 'zh'
    const w = mount(OverviewView, { global: { plugins: [pinia, i18n], stubs: { RouterLink: RouterLinkStub, ChargeTable: true } } })
    await flushPromises()
    return w
  }

  it('an invitee waiting for the reward sees it even when inviting is off', async () => {
    const w = await mountWith(
      { user_invite_enabled: false, invite_reward_enabled: true },
      invites({ enabled: false, reward: reward('pending', { my_spent_usd: 0.12 }) })
    )
    expect(api.invites.overview).toHaveBeenCalledTimes(1)
    const row = w.find('[data-testid=overview-invite-reward]')
    expect(row.text()).toContain('累计用掉 $0.5 后再得 $1')
    expect(row.text()).toContain('已用 $0.12')
    expect(w.find('[data-testid=overview-invites]').exists()).toBe(false)
  })

  it('nothing to wait for, rewards off, or no reward block: no line', async () => {
    for (const r of [reward('paid'), reward('none'), reward('capped'), { ...reward('pending'), enabled: false }, undefined]) {
      const w = await mountWith({ user_invite_enabled: false, invite_reward_enabled: true }, invites({ enabled: false, reward: r as never }))
      expect(w.find('[data-testid=overview-invite-reward]').exists()).toBe(false)
      expect(w.find('[data-testid=overview-services]').exists()).toBe(false)
      w.unmount()
    }
  })

  it('a reward switch change alone reads the page again', async () => {
    const w = await mountWith({ user_invite_enabled: true, invite_reward_enabled: false }, invites({ reward: reward('pending') }))
    expect(api.invites.overview).toHaveBeenCalledTimes(1)
    expect(w.find('[data-testid=overview-invite-reward]').exists()).toBe(false)
    useAppStore().settings = { user_invite_enabled: true, invite_reward_enabled: true } as PublicSettings
    await flushPromises()
    expect(api.invites.overview).toHaveBeenCalledTimes(2)
    expect(w.find('[data-testid=overview-invite-reward]').exists()).toBe(true)
  })

  it('a missing reward switch is unknown, not off: the page is read and its block decides', async () => {
    const w = await mountWith({ user_invite_enabled: false }, invites({ enabled: false, reward: reward('pending', { my_spent_usd: 0.499 }) }))
    expect(api.invites.overview).toHaveBeenCalledTimes(1)
    const row = w.find('[data-testid=overview-invite-reward]')
    expect(row.text()).toContain('已用 $0.49')
    expect(row.text()).not.toContain('$0.5）')
  })

  it('the public switch off: the page is not read for the reward', async () => {
    const w = await mountWith({ user_invite_enabled: false, invite_reward_enabled: false }, invites({ reward: reward('pending') }))
    expect(api.invites.overview).not.toHaveBeenCalled()
    expect(w.find('[data-testid=overview-invite-reward]').exists()).toBe(false)
  })
})
