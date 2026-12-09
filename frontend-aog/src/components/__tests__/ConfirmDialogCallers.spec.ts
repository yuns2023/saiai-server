/**
 * Every caller of the shared ConfirmDialog: which ones there are, and that each still works with the shared
 * changes (an optional dismiss label, Esc follows busy, per-instance aria ids). The callers with a mountable surface
 * of their own are driven here with the real dialog; the hosted callers are driven in their own specs
 * (HostedViewMarket*, HostedViewOnboard, HostedViewOwnerLayout, HostedPayouts).
 */
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { i18n } from '@/i18n'
import type { HostedApplication } from '@/api'
import type { ApiKey, Group, UserInviteOverview } from '@/types'

const keys = vi.hoisted(() => ({ list: vi.fn(), available: vi.fn(), rates: vi.fn(), create: vi.fn(), update: vi.fn(), remove: vi.fn() }))
const invites = vi.hoisted(() => ({ overview: vi.fn(), create: vi.fn(), revoke: vi.fn() }))
const hostedApi = vi.hoisted(() => ({ cancelApplication: vi.fn() }))
vi.mock('@/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api')>()
  return {
    ...actual,
    keysApi: { list: keys.list, create: keys.create, update: keys.update, remove: keys.remove },
    groupsApi: { available: keys.available, rates: keys.rates },
    invitesApi: invites,
    hostedApi: { ...actual.hostedApi, ...hostedApi }
  }
})
vi.mock('vue-router', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-router')>()
  return { ...actual, useRoute: () => ({ query: {} }), useRouter: () => ({ replace: vi.fn(), push: vi.fn() }) }
})

import KeysView from '@/views/app/KeysView.vue'
import InvitesView from '@/views/app/InvitesView.vue'
import HostedApplications from '../HostedApplications.vue'

enableAutoUnmount(afterEach)

const sources = import.meta.glob('/src/**/*.vue', { query: '?raw', import: 'default', eager: true }) as Record<string, string>

/** Each `<ConfirmDialog …>` opening tag (its attributes), per file. */
function usages(): { file: string; tag: string }[] {
  const out: { file: string; tag: string }[] = []
  for (const [file, src] of Object.entries(sources)) {
    const template = src.slice(src.indexOf('<template>'))
    for (const m of template.matchAll(/<ConfirmDialog\b([\s\S]*?)\/?>/g)) out.push({ file: file.replace(/^\/src\//, ''), tag: m[1] })
  }
  return out
}

function openDialog(): HTMLDialogElement | null {
  return document.querySelector('dialog[open]')
}
function labelOf(d: HTMLDialogElement): string {
  return document.getElementById(d.getAttribute('aria-labelledby') ?? '')?.textContent ?? ''
}
function button(d: HTMLDialogElement, which: 'dismiss' | 'confirm'): HTMLButtonElement {
  return d.querySelector(`[data-testid=confirm-dialog-${which}]`) as HTMLButtonElement
}
function esc(d: HTMLDialogElement): void {
  d.dispatchEvent(new Event('cancel', { cancelable: true }))
}

beforeEach(() => {
  HTMLDialogElement.prototype.showModal ??= function (this: HTMLDialogElement) {
    this.open = true
  }
  HTMLDialogElement.prototype.close ??= function (this: HTMLDialogElement) {
    this.open = false
  }
  setActivePinia(createPinia())
  i18n.global.locale.value = 'zh'
})

describe('ConfirmDialog callers', () => {
  it('the 13 callers: every one passes busy; only the two whose confirm cancels something relabel the dismiss button (返回)', () => {
    const all = usages()
    const perFile = all.reduce<Record<string, number>>((acc, u) => ({ ...acc, [u.file]: (acc[u.file] ?? 0) + 1 }), {})
    expect(perFile).toEqual({
      'components/HostedApplications.vue': 1,
      'components/HostedEarnings.vue': 1,
      'components/HostedMarket.vue': 2,
      'components/HostedPayouts.vue': 4,
      'views/app/BillingView.vue': 2,
      'views/app/HostedView.vue': 1,
      'views/app/InvitesView.vue': 1,
      'views/app/KeysView.vue': 1
    })
    for (const u of all) expect(u.tag, u.file).toMatch(/:busy="/)
    const relabelled = all.filter((u) => /dismiss-label/.test(u.tag))
    expect(relabelled.map((u) => u.file).sort()).toEqual(['components/HostedApplications.vue', 'components/HostedPayouts.vue'])
    for (const u of relabelled) expect(u.tag).toContain(`:dismiss-label="t('common.keepIt')"`)
    // The relabelled payout dialog is the cancel one (its confirm is 取消提现).
    expect(relabelled.find((u) => u.file.endsWith('HostedPayouts.vue'))?.tag).toContain('payouts.cancelConfirm')
  })

  describe('KeysView: delete a key', () => {
    const group = { id: 1, name: 'Claude', platform: 'anthropic', rate_multiplier: 1, hosted_usage_enabled: false } as Group
    const key = (id: number) => ({ id, name: `k${id}`, key: `sk-test-${id}-abcdefghijklmnop`, group_id: 1, group, status: 'active', quota: 0, quota_used: 0, ip_whitelist: [], ip_blacklist: [] }) as unknown as ApiKey

    async function mountKeys(): Promise<VueWrapper> {
      keys.list.mockReset().mockResolvedValue({ items: [key(1)], page: 1, pages: 1, total: 1 })
      keys.available.mockReset().mockResolvedValue([group])
      keys.rates.mockReset().mockResolvedValue({})
      keys.remove.mockReset()
      const w = mount(KeysView, { attachTo: document.body, global: { plugins: [i18n], stubs: { RouterLink: { template: '<a><slot /></a>' }, Pager: true, ConnectPanel: true } } })
      await flushPromises()
      return w
    }

    it('named by the key, default 取消, Esc closes when idle, not while the delete is out; confirm deletes', async () => {
      const w = await mountKeys()
      await w.get('[data-testid=key-more-1]').trigger('click')
      await w.get('[data-testid=key-delete]').trigger('click')
      await flushPromises()
      let d = openDialog() as HTMLDialogElement
      expect(labelOf(d)).toContain('k1')
      expect(button(d, 'dismiss').textContent).toBe('取消')
      esc(d)
      await flushPromises()
      expect(openDialog()).toBeNull()

      await w.get('[data-testid=key-more-1]').trigger('click')
      await w.get('[data-testid=key-delete]').trigger('click')
      await flushPromises()
      d = openDialog() as HTMLDialogElement
      let done!: () => void
      keys.remove.mockReturnValueOnce(new Promise<void>((r) => (done = r)))
      button(d, 'confirm').click()
      await flushPromises()
      expect(keys.remove).toHaveBeenCalledWith(1)
      esc(d)
      await flushPromises()
      expect(d.open).toBe(true)
      done()
      await flushPromises()
      expect(openDialog()).toBeNull()
    })
  })

  describe('InvitesView: revoke an invite code', () => {
    const base: UserInviteOverview = {
      enabled: true,
      eligible: true,
      max_unused: 5,
      max_total: 0,
      unused: 1,
      invited: 0,
      daily_limit_reached: false,
      max_per_week: 0,
      created_this_week: 0,
      weekly_limit_reached: false,
      can_create: true,
      codes: [{ code: 'ABC123', status: 'unused', created_at: '2026-12-01T00:00:00Z' }],
      pagination: { total: 1, page: 1, page_size: 20, pages: 1 }
    }

    it('default 取消, confirm revokes, Esc does nothing while it is out', async () => {
      invites.overview.mockReset().mockResolvedValue(base)
      const w = mount(InvitesView, { attachTo: document.body, global: { plugins: [i18n], stubs: { RouterLink: true, Pager: true } } })
      await flushPromises()
      const revoke = w.findAll('button').find((b) => b.text() === '作废')
      expect(revoke).toBeTruthy()
      await revoke!.trigger('click')
      const d = openDialog() as HTMLDialogElement
      expect(labelOf(d)).toBe('作废这个邀请码？')
      expect(button(d, 'dismiss').textContent).toBe('取消')
      let done!: () => void
      invites.revoke.mockReturnValueOnce(new Promise<void>((r) => (done = r)))
      button(d, 'confirm').click()
      await flushPromises()
      expect(invites.revoke).toHaveBeenCalled()
      expect(button(d, 'dismiss').disabled).toBe(true)
      esc(d)
      await flushPromises()
      expect(d.open).toBe(true)
      done()
      await flushPromises()
      expect(openDialog()).toBeNull()
    })
  })

  describe('HostedApplications: cancel an application', () => {
    const app = (over: Partial<HostedApplication> = {}): HostedApplication => ({
      id: 5,
      status: 'pending',
      display_name: '我的 Max 号',
      upstream_email: 'me@example.com',
      proxy_display: '',
      reject_reason: '',
      account_id: null,
      created_at: '2026-12-01T00:00:00Z',
      reviewed_at: null,
      ...over
    })

    it('named by the application, 返回 / 取消申请 (never two "cancel" buttons), Esc does nothing while it is out', async () => {
      const w = mount(HostedApplications, { props: { items: [app()] }, attachTo: document.body, global: { plugins: [i18n] } })
      await w.get('[data-testid=app-cancel-5]').trigger('click')
      const d = openDialog() as HTMLDialogElement
      expect(labelOf(d)).toBe('取消申请「我的 Max 号」？')
      expect(button(d, 'dismiss').textContent).toBe('返回')
      expect(button(d, 'confirm').textContent).toBe('取消申请')
      let done!: (a: HostedApplication) => void
      hostedApi.cancelApplication.mockReturnValueOnce(new Promise<HostedApplication>((r) => (done = r)))
      button(d, 'confirm').click()
      await flushPromises()
      esc(d)
      await flushPromises()
      expect(d.open).toBe(true)
      done(app({ status: 'cancelled' }))
      await flushPromises()
      expect(openDialog()).toBeNull()
      expect(w.emitted('changed')?.[0]?.[0]).toMatchObject({ id: 5, status: 'cancelled' })
    })

    it('English: Keep it / Cancel application; an unnamed application is named by its number', async () => {
      i18n.global.locale.value = 'en'
      const w = mount(HostedApplications, { props: { items: [app({ display_name: '  ' })] }, attachTo: document.body, global: { plugins: [i18n] } })
      await w.get('[data-testid=app-cancel-5]').trigger('click')
      const d = openDialog() as HTMLDialogElement
      expect(labelOf(d)).toBe('Cancel the application "#5"?')
      expect(button(d, 'dismiss').textContent).toBe('Keep it')
      expect(button(d, 'confirm').textContent).toBe('Cancel application')
      button(d, 'dismiss').click()
      await flushPromises()
      expect(openDialog()).toBeNull()
      i18n.global.locale.value = 'zh'
    })
  })
})
