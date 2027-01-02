import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { i18n } from '@/i18n'
import type { InviteRewardInfo, PublicSettings, UserInviteOverview } from '@/types'

const api = vi.hoisted(() => ({ overview: vi.fn(), create: vi.fn(), revoke: vi.fn() }))
vi.mock('@/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api')>()
  return { ...actual, invitesApi: api }
})

import InvitesView from '../InvitesView.vue'
import { useAppStore } from '@/stores/app'

const reward: InviteRewardInfo = {
  enabled: true,
  amount_usd: 1,
  threshold_usd: 0.5,
  inviter_cap: 10,
  window_days: 30,
  slots_used: 10,
  granted_30d: 9,
  granted_total: 12,
  mine: 'none'
}

const used = (code: string, reward_status?: string) => ({
  code,
  status: 'used',
  created_at: '2026-12-13T00:00:00Z',
  used_at: '2026-12-13T01:00:00Z',
  invitee_email: 'a***@qq.com',
  ...(reward_status ? { reward_status } : {})
})

const base: UserInviteOverview = {
  enabled: true,
  eligible: true,
  max_unused: 5,
  max_total: 0,
  unused: 0,
  invited: 6,
  daily_limit_reached: false,
  max_per_week: 0,
  created_this_week: 0,
  weekly_limit_reached: false,
  can_create: true,
  codes: [
    used('c1', 'pending'),
    used('c2', 'granted'),
    used('c3', 'capped'),
    used('c4', 'inviter_inactive'),
    used('c5', 'not_applicable'),
    used('c6')
  ],
  pagination: { total: 6, page: 1, page_size: 20, pages: 1 },
  reward
}

async function mountView(over: Partial<UserInviteOverview>, locale: 'zh' | 'en' = 'zh', replace = false, settings: Partial<PublicSettings> = { invitation_code_enabled: true }) {
  api.overview.mockResolvedValue(replace ? over : { ...base, ...over })
  setActivePinia(createPinia())
  useAppStore().settings = settings as PublicSettings
  i18n.global.locale.value = locale
  const w = mount(InvitesView, { global: { plugins: [i18n], stubs: { RouterLink: true, Pager: true } } })
  await flushPromises()
  return w
}

describe('InvitesView invite reward', () => {
  beforeEach(() => api.overview.mockReset())

  it('states the rule with the server values and places the log footnote below the list', async () => {
    const w = await mountView({})
    expect(w.find('[data-testid=invite-reward-rule]').text()).toBe('好友累计用掉 $0.5 后，你们各得 $1；每 30 天最多 10 次。')
    expect(w.find('[data-testid=invite-reward-logs]').text()).toBe('按结算时仍保留的用量记录计算；记录缺失或过期可能推迟发放，也可能不发。')
    // Received (9) and slots used (10, an inactive-inviter settlement included) are different numbers.
    expect(w.find('[data-testid=invite-reward-used]').text()).toBe('近 30 天已得奖励 9 次；名额已用 10 / 10')
  })

  it('uses whatever the server sends', async () => {
    const w = await mountView({ reward: { ...reward, amount_usd: 2.5, threshold_usd: 1, inviter_cap: 3 } }, 'en')
    expect(w.find('[data-testid=invite-reward-rule]').text()).toContain('When a friend you invited has used $1, you both get $2.5. Up to 3 times every 30 days.')
    expect(w.find('[data-testid=invite-reward-logs]').text()).toContain('missing or expired records can delay it or mean it is never paid')
  })

  it('open registration (production today): no promise for new invites, a plain note instead; existing links keep their states', async () => {
    const w = await mountView({}, 'zh', false, { invitation_code_enabled: false })
    expect(w.find('[data-testid=invite-reward-rule]').exists()).toBe(false)
    expect(w.text()).not.toContain('你们各得')
    expect(w.find('[data-testid=invite-reward-open-signup]').text()).toBe('现在注册不需要邀请码，新注册的人不会关联到你，也没有邀请奖励。')
    expect(w.findAll('[data-testid=invite-reward-status]')).toHaveLength(5)
    expect(w.find('[data-testid=invite-reward-used]').exists()).toBe(true)
  })

  it('registration switch unknown: neither the promise nor the note', async () => {
    const w = await mountView({}, 'zh', false, {})
    expect(w.find('[data-testid=invite-reward-rule]').exists()).toBe(false)
    expect(w.find('[data-testid=invite-reward-open-signup]').exists()).toBe(false)
  })

  it('paused (switch off, still counts) is not "never"', async () => {
    const w = await mountView({ reward: { ...reward, enabled: false }, codes: [used('c1', 'paused'), used('c2', 'not_applicable')] })
    expect(w.findAll('[data-testid=invite-reward-status]').map((n) => n.text())).toEqual(['奖励暂停中；恢复后这次注册仍会计入', '这次注册不参与奖励'])
  })

  it('labels each used code; a code without a state shows nothing', async () => {
    const w = await mountView({})
    const lines = w.findAll('[data-testid=invite-reward-status]').map((n) => n.text())
    expect(lines).toEqual([
      '对方用满 $0.5 后发奖励',
      '奖励已发给你们双方',
      '超过每 30 天上限，这次你们双方都没有奖励',
      '好友已得奖励；你的账户当时不可用，没有发给你',
      '这次注册不参与奖励'
    ])
  })

  it('rewards off: no rule, no count; settled rows still say what happened', async () => {
    const w = await mountView({ reward: { ...reward, enabled: false }, codes: [used('c2', 'granted')] })
    expect(w.find('[data-testid=invite-reward-rule]').exists()).toBe(false)
    expect(w.find('[data-testid=invite-reward-used]').exists()).toBe(false)
    expect(w.find('[data-testid=invite-reward-status]').text()).toBe('奖励已发给你们双方')
  })

  it('no reward block (unknown): nothing about rewards at all', async () => {
    const over = { ...base, codes: [used('c1')] } as Partial<UserInviteOverview>
    delete (over as Record<string, unknown>).reward
    const w = await mountView(over, 'zh', true)
    expect(w.find('[data-testid=invite-reward-rule]').exists()).toBe(false)
    expect(w.find('[data-testid=invite-reward-used]').exists()).toBe(false)
    expect(w.find('[data-testid=invite-reward-status]').exists()).toBe(false)
  })

  it('after a failed re-read the count on hand shows "—"', async () => {
    const w = await mountView({})
    api.overview.mockRejectedValueOnce({ status: 0, code: 'NETWORK' })
    api.create.mockRejectedValueOnce({ status: 0, code: 'NETWORK', message: 'network' })
    await w.findAll('button').find((b) => b.text().includes('生成邀请码'))!.trigger('click')
    await flushPromises()
    expect(w.find('[data-testid=invite-reward-used]').text()).toBe('近 30 天已得奖励 — 次；名额已用 — / 10')
  })
})
