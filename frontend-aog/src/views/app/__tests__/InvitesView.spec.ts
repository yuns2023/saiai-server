import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { i18n } from '@/i18n'
import type { UserInviteOverview } from '@/types'

const api = vi.hoisted(() => ({ overview: vi.fn(), create: vi.fn(), revoke: vi.fn() }))
vi.mock('@/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api')>()
  return { ...actual, invitesApi: api }
})

import InvitesView from '../InvitesView.vue'

const base: UserInviteOverview = {
  enabled: true,
  eligible: true,
  max_unused: 5,
  max_total: 0,
  unused: 1,
  invited: 2,
  daily_limit_reached: false,
  max_per_week: 0,
  created_this_week: 0,
  weekly_limit_reached: false,
  can_create: true,
  codes: [],
  pagination: { total: 0, page: 1, page_size: 20, pages: 1 }
}

async function mountView(over: Partial<UserInviteOverview>) {
  api.overview.mockResolvedValue({ ...base, ...over })
  setActivePinia(createPinia())
  i18n.global.locale.value = 'zh'
  const w = mount(InvitesView, { global: { plugins: [i18n], stubs: { RouterLink: true, Pager: true } } })
  await flushPromises()
  return w
}

describe('InvitesView weekly cap', () => {
  beforeEach(() => api.overview.mockReset())

  it('hides the weekly line when the site sets no cap', async () => {
    const w = await mountView({})
    expect(w.find('[data-testid=invite-week-left]').exists()).toBe(false)
  })

  it('shows what is left in the rolling 7 days', async () => {
    const w = await mountView({ max_per_week: 5, created_this_week: 2 })
    expect(w.find('[data-testid=invite-week-left]').text()).toBe('近 7 天剩余 3 / 5')
  })

  it('an answer without created_this_week shows "—", never the full cap', async () => {
    const over = { ...base, max_per_week: 5 } as Partial<UserInviteOverview>
    delete (over as Record<string, unknown>).created_this_week
    api.overview.mockResolvedValue(over)
    setActivePinia(createPinia())
    i18n.global.locale.value = 'zh'
    const w = mount(InvitesView, { global: { plugins: [i18n], stubs: { RouterLink: true, Pager: true } } })
    await flushPromises()
    const line = w.find('[data-testid=invite-week-left]').text()
    expect(line).toContain('—')
    expect(line).not.toContain('5 个')
  })

  it('after a failed re-read the counts on hand show "—" (a write may have landed meanwhile)', async () => {
    const w = await mountView({ max_per_week: 5, created_this_week: 2 })
    api.overview.mockRejectedValueOnce({ status: 0, code: 'NETWORK' })
    api.create.mockRejectedValueOnce({ status: 0, code: 'NETWORK', message: 'network' })
    await w.findAll('button').find((b) => b.text().includes('生成邀请码'))!.trigger('click')
    await flushPromises()
    expect(w.find('[data-testid=invite-week-left]').text()).not.toContain('3 个')
    expect(w.find('[data-testid=invite-week-left]').text()).toContain('—')
    expect(w.find('[data-testid=invite-summary]').text()).toContain('未使用 — / 5')
  })

  it('while a retry after a failed read is pending, the counts stay "—"', async () => {
    const w = await mountView({ max_per_week: 5, created_this_week: 2 })
    api.overview.mockRejectedValueOnce({ status: 0, code: 'NETWORK' })
    api.revoke.mockReset()
    api.create.mockRejectedValueOnce({ status: 0, code: 'NETWORK', message: 'network' })
    await w.findAll('button').find((b) => b.text().includes('生成邀请码'))!.trigger('click')
    await flushPromises()
    let answer!: (v: unknown) => void
    api.overview.mockReturnValueOnce(new Promise((r) => (answer = r)))
    await w.find('[role=alert] button').trigger('click')
    expect(w.find('[data-testid=invite-week-left]').text()).toContain('—')
    answer({ ...base, max_per_week: 5, created_this_week: 3 })
    await flushPromises()
    expect(w.find('[data-testid=invite-week-left]').text()).toBe('近 7 天剩余 2 / 5')
  })

  it('keeps the existing list visible when a refresh fails', async () => {
    const w = await mountView({
      codes: [{ code: 'INV-KEEP', status: 'unused', created_at: '2026-12-01T00:00:00Z' }],
      pagination: { total: 1, page: 1, page_size: 20, pages: 1 }
    })
    expect(w.text()).toContain('INV-KEEP')
    api.overview.mockRejectedValueOnce({ status: 0, code: 'NETWORK' })
    api.create.mockRejectedValueOnce({ status: 0, code: 'NETWORK' })
    await w.findAll('button').find((b) => b.text().includes('生成邀请码'))!.trigger('click')
    await flushPromises()
    expect(w.find('[role=alert]').exists()).toBe(true)
    expect(w.text()).toContain('INV-KEEP')
  })

  it('explains a reached weekly cap', async () => {
    const w = await mountView({ max_per_week: 2, created_this_week: 2, weekly_limit_reached: true, can_create: false })
    expect(w.find('[data-testid=invite-week-left]').text()).toContain('0')
    expect(w.find('[data-testid=invite-blocker]').text()).toContain('最近 7 天')
  })
})

describe('InvitesView failed writes', () => {
  const code = { code: 'INV-1', status: 'unused', created_at: '2026-12-01T00:00:00Z' }
  const DialogStub = {
    props: ['open'],
    emits: ['confirm', 'cancel'],
    template: '<button v-if="open" data-testid="confirm-yes" @click="$emit(\'confirm\')">yes</button>'
  }

  async function mountWithCode() {
    api.overview.mockReset().mockResolvedValue({ ...base, codes: [code], pagination: { total: 1, page: 1, page_size: 20, pages: 1 } })
    setActivePinia(createPinia())
    i18n.global.locale.value = 'zh'
    const { useAppStore } = await import('@/stores/app')
    const notify = vi.spyOn(useAppStore(), 'notify')
    const w = mount(InvitesView, { global: { plugins: [i18n], stubs: { RouterLink: true, Pager: true, ConfirmDialog: DialogStub, CopyButton: true } } })
    await flushPromises()
    return { w, notify }
  }

  it('revoke: USER_INVITE_NOT_FOUND is translated; no answer says to check the list; both read the list again', async () => {
    const { w, notify } = await mountWithCode()
    for (const [e, text] of [
      [{ status: 404, reason: 'USER_INVITE_NOT_FOUND', message: 'unused invitation code not found' }, '没有找到这个未使用的邀请码。'],
      [{ status: 503, message: 'Service Unavailable' }, i18n.global.t('invites.revokeUnknown')]
    ] as const) {
      const reads = api.overview.mock.calls.length
      api.revoke.mockRejectedValueOnce(e)
      await w.findAll('button').find((b) => b.text() === '作废')!.trigger('click')
      await w.get('[data-testid=confirm-yes]').trigger('click')
      await flushPromises()
      expect(notify).toHaveBeenLastCalledWith('error', text)
      expect(api.overview.mock.calls.length).toBeGreaterThan(reads)
    }
    expect(w.text()).not.toContain('not found')
  })

  it('create and revoke tell other pages the invitation codes changed, whatever the outcome', async () => {
    const { w } = await mountWithCode()
    const { useAppStore } = await import('@/stores/app')
    const app = useAppStore()
    const before = app.dataVersion.invites
    api.create.mockRejectedValueOnce({ status: 0, code: 'NETWORK', message: 'network' })
    await w.findAll('button').find((b) => b.text().includes('生成邀请码'))!.trigger('click')
    await flushPromises()
    expect(app.dataVersion.invites).toBe(before + 1)
    api.revoke.mockResolvedValueOnce(undefined)
    await w.findAll('button').find((b) => b.text() === '作废')!.trigger('click')
    await w.get('[data-testid=confirm-yes]').trigger('click')
    await flushPromises()
    expect(app.dataVersion.invites).toBe(before + 2)
  })

  it('a daily limit adds the wait from Retry-After', async () => {
    const { w, notify } = await mountWithCode()
    api.create.mockRejectedValueOnce({ status: 429, reason: 'USER_INVITE_DAILY_LIMIT', message: 'too many', retryAfter: 7200 })
    await w.findAll('button').find((b) => b.text().includes('生成邀请码'))!.trigger('click')
    await flushPromises()
    expect(notify).toHaveBeenLastCalledWith('error', '今天生成的邀请码太多了。2 小时后可以再试。')
    api.create.mockRejectedValueOnce({ status: 429, reason: 'USER_INVITE_DAILY_LIMIT', message: 'too many' })
    await w.findAll('button').find((b) => b.text().includes('生成邀请码'))!.trigger('click')
    await flushPromises()
    expect(notify).toHaveBeenLastCalledWith('error', i18n.global.t('invites.limitDaily'))
  })

  it('revoking a code updates its local row status even if the follow-up refresh fails', async () => {
    const { w, notify } = await mountWithCode()
    api.revoke.mockResolvedValueOnce(undefined)
    api.overview.mockRejectedValueOnce({ status: 503, message: 'Service Unavailable' })
    await w.findAll('button').find((b) => b.text() === '作废')!.trigger('click')
    await w.get('[data-testid=confirm-yes]').trigger('click')
    await flushPromises()
    expect(notify).toHaveBeenLastCalledWith('ok', i18n.global.t('invites.revoked'))
    expect(w.text()).not.toContain('复制链接')
    expect(w.findAll('button').some((b) => b.text() === '作废')).toBe(false)
    expect(w.text()).toContain('已作废')
  })

  it('create with no answer says a code may have been generated', async () => {
    const { w, notify } = await mountWithCode()
    api.create.mockRejectedValueOnce({ status: 0, code: 'NETWORK', message: 'network' })
    await w.findAll('button').find((b) => b.text().includes('生成邀请码'))!.trigger('click')
    await flushPromises()
    expect(notify).toHaveBeenLastCalledWith('error', i18n.global.t('invites.createUnknown'))
  })
})
