import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { i18n } from '@/i18n'
import type { HostedApplication, OwnedAccount, SelfOnboardConfig } from '@/api'

const hosted = vi.hoisted(() => ({
  listOwnedAccounts: vi.fn(),
  listOwnedAccountUsage: vi.fn(),
  selfOnboardConfig: vi.fn(),
  listApplications: vi.fn(),
  cancelApplication: vi.fn(),
  setOwnerState: vi.fn(),
  createAuthUrl: vi.fn(),
  submitApplication: vi.fn()
}))
vi.mock('@/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api')>()
  return { ...actual, hostedApi: hosted }
})

// No sharing market on this server (404): the page must look exactly as before.
// The 提现到钱包 section reads its own endpoints; here the server has none (404), so it stays hidden.
vi.mock('@/api/payouts', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api/payouts')>()
  const none = () => Promise.reject({ status: 404, message: 'not found' })
  return { ...actual, payoutsApi: { ...actual.payoutsApi, config: vi.fn(none), destinations: vi.fn(none), list: vi.fn(none) } }
})
vi.mock('@/api/market', () => {
  const notFound = () => Promise.reject({ status: 404, message: 'not found' })
  return { marketApi: { getListing: notFound, setListing: notFound, earnings: notFound, entries: notFound, convert: notFound } }
})

import HostedView from '../HostedView.vue'
import { useHostedStore } from '@/stores/hosted'
import { hostedRouter } from './hostedTestRouter'

function account(over: Partial<OwnedAccount> = {}): OwnedAccount {
  return {
    account_id: 12,
    current: true,
    display_name: '我的 Max 号',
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

function application(over: Partial<HostedApplication> = {}): HostedApplication {
  return {
    id: 1,
    status: 'pending',
    display_name: '申请 1',
    upstream_email: 'me@example.com',
    proxy_display: 'socks5h://proxy.example.com:1080',
    reject_reason: '',
    account_id: null,
    created_at: '2026-11-18T01:00:00Z',
    reviewed_at: null,
    ...over
  }
}

const ON: SelfOnboardConfig = { enabled: true, exchange_proxy_configured: true, max_pending: 3, auto_approve_enabled: false }
const OFF: SelfOnboardConfig = { enabled: false, exchange_proxy_configured: false, max_pending: 3, auto_approve_enabled: false }
const AUTO: SelfOnboardConfig = { ...ON, auto_approve_enabled: true }

async function mountView(opts: { accounts?: OwnedAccount[]; apps?: HostedApplication[]; config?: SelfOnboardConfig; query?: Record<string, string> } = {}) {
  hosted.listOwnedAccounts.mockResolvedValue(opts.accounts ?? [])
  hosted.listApplications.mockResolvedValue(opts.apps ?? [])
  hosted.selfOnboardConfig.mockResolvedValue(opts.config ?? ON)
  setActivePinia(createPinia())
  i18n.global.locale.value = 'zh'
  const w = mount(HostedView, { global: { plugins: [i18n, await hostedRouter(opts.query)] }, attachTo: document.body })
  await flushPromises()
  return w
}

/** Mounted with stubs set up by the test itself. */
async function mountBare() {
  setActivePinia(createPinia())
  const w = mount(HostedView, { global: { plugins: [i18n, await hostedRouter()] } })
  await flushPromises()
  return w
}

/** Opens an account card's 更多 menu (its rare actions are only in there). */
async function openMore(w: ReturnType<typeof mount>, id: number) {
  const btn = w.get(`[data-testid=hosted-more-${id}]`)
  if (btn.attributes('aria-expanded') !== 'true') await btn.trigger('click')
  await flushPromises()
}

async function acceptRisk(w: ReturnType<typeof mount>) {
  await w.get('[data-testid=onboard-risk-accept]').setValue(true)
  await w.get('[data-testid=onboard-risk-continue]').trigger('click')
  await flushPromises()
}

enableAutoUnmount(afterEach)

describe('HostedView self-onboarding', () => {
  beforeEach(() => {
    Object.values(hosted).forEach((f) => f.mockReset())
    hosted.listOwnedAccountUsage.mockResolvedValue({ items: [], next_cursor: null })
    // jsdom has no <dialog> methods.
    HTMLDialogElement.prototype.showModal ??= function (this: HTMLDialogElement) {
      this.open = true
    }
    HTMLDialogElement.prototype.close ??= function (this: HTMLDialogElement) {
      this.open = false
    }
  })

  it('switch on, no accounts: shows the onboard form directly without a redundant empty banner', async () => {
    const w = await mountView()
    expect(w.find('[data-testid=hosted-empty]').exists()).toBe(false)
    expect(w.find('[data-testid=hosted-tabs]').exists()).toBe(false)
    expect(w.find('[data-testid=onboard]').exists()).toBe(true)
    expect(w.get('[data-testid=onboard-fee]').text()).toContain('倍率由本站设定')
    expect(w.find('[data-testid=apps]').exists()).toBe(false)
  })

  it('switch on, no accounts, with earnings tab: shows platform-neutral empty copy without referencing Claude or a tab name', async () => {
    const w = await mountView({ query: { tab: 'earnings' } })
    const empty = w.get('[data-testid=hosted-empty]').text()
    expect(empty).toContain('你名下还没有托管号')
    expect(empty).not.toContain('Claude')
    expect(empty).not.toContain('添加新号')
  })

  it('switch off: no form, the old empty text', async () => {
    const w = await mountView({ config: OFF })
    expect(w.find('[data-testid=onboard]').exists()).toBe(false)
    expect(w.get('[data-testid=hosted-empty]').text()).toContain('管理员把你的账号分配给你之后')
  })

  it('a server without self-onboarding counts as off', async () => {
    hosted.listOwnedAccounts.mockResolvedValue([])
    hosted.listApplications.mockRejectedValue({ status: 404 })
    hosted.selfOnboardConfig.mockRejectedValue({ status: 404 })
    const w = await mountBare()
    expect(w.find('[data-testid=onboard]').exists()).toBe(false)
    expect(w.find('[data-testid=apps-error]').exists()).toBe(false)
  })

  it('lists applications with status, proxy and reject reason; cancels a pending one after confirming', async () => {
    const apps = [
      application({ id: 1, status: 'pending', created_at: '2026-11-18T03:00:00Z' }),
      application({ id: 2, status: 'approved', account_id: 12, proxy_display: '', reviewed_at: '2026-11-17T05:00:00Z', created_at: '2026-11-17T01:00:00Z' }),
      application({ id: 3, status: 'rejected', reject_reason: '代理连不上', created_at: '2026-11-16T01:00:00Z' }),
      application({ id: 4, status: 'cancelled', created_at: '2026-11-15T01:00:00Z' }),
      application({ id: 5, status: 'expired', created_at: '2026-11-14T01:00:00Z' })
    ]
    const w = await mountView({ apps })
    const ids = () => w.findAll('[data-testid^=app-]').map((r) => r.attributes('data-testid') ?? '').filter((id) => /^app-\d+$/.test(id))
    // The form comes first, the applications below it; approved and cancelled ones fold behind one button.
    const panel = w.get('[data-testid=hosted-panel-add]').element
    expect(panel.firstElementChild?.getAttribute('data-testid')).toBe('onboard')
    expect(ids()).toEqual(['app-1', 'app-3', 'app-5'])
    const more = w.get('[data-testid=apps-show-done]')
    expect(more.text()).toBe('显示已通过和已取消的申请（2）')
    expect(more.attributes('aria-expanded')).toBe('false')
    await more.trigger('click')
    expect(ids()).toEqual(['app-1', 'app-2', 'app-3', 'app-4', 'app-5'])
    expect(w.get('[data-testid=apps-show-done]').text()).toBe('收起这些申请')
    const rows = w.findAll('[data-testid^=app-]').filter((r) => /^app-\d+$/.test(r.attributes('data-testid') ?? ''))
    expect(rows.map((r) => r.get('[data-testid=app-status]').text())).toEqual(['待审核', '已通过', '已驳回', '已取消', '已过期'])
    expect(w.get('[data-testid=app-1]').get('[data-testid=app-proxy]').text()).toBe('代理：socks5h://proxy.example.com:1080')
    expect(w.get('[data-testid=app-2]').get('[data-testid=app-proxy]').text()).toContain('使用站点代理')
    expect(w.get('[data-testid=app-3]').get('[data-testid=app-reason]').text()).toBe('驳回原因：代理连不上')
    // Only the pending one can be cancelled.
    expect(w.findAll('[data-testid^=app-cancel-]').map((b) => b.attributes('data-testid'))).toEqual(['app-cancel-1'])

    hosted.cancelApplication.mockResolvedValue(application({ id: 1, status: 'cancelled' }))
    hosted.listApplications.mockResolvedValue([application({ id: 1, status: 'cancelled' })])
    await w.get('[data-testid=app-cancel-1]').trigger('click')
    await flushPromises()
    expect(hosted.cancelApplication).not.toHaveBeenCalled()
    const dialog = document.querySelector('dialog[open]') as HTMLDialogElement
    // Named, and no two "cancel" buttons: 返回 keeps it, 取消申请 cancels it.
    expect(dialog.querySelector('[data-testid=confirm-dialog-title]')?.textContent).toBe('取消申请「申请 1」？')
    expect(dialog.querySelector('[data-testid=confirm-dialog-dismiss]')?.textContent).toBe('返回')
    const confirm = dialog.querySelector('[data-testid=confirm-dialog-confirm]') as HTMLButtonElement
    expect(confirm.textContent).toBe('取消申请')
    confirm.click()
    await flushPromises()
    expect(hosted.cancelApplication).toHaveBeenCalledWith(1)
    expect(w.get('[data-testid=app-1]').get('[data-testid=app-status]').text()).toBe('已取消')
  })

  it('applications: an approved one carries no note (the tag says it); only approved ones folded says 已通过', async () => {
    const w = await mountView({ apps: [application({ id: 2, status: 'approved', account_id: 12 })] })
    expect(w.find('[data-testid=app-2]').exists()).toBe(false)
    expect(w.get('[data-testid=apps-show-done]').text()).toBe('显示已通过的申请（1）')
    await w.get('[data-testid=apps-show-done]').trigger('click')
    expect(w.get('[data-testid=app-2]').text()).not.toContain('见「我的号」')
  })

  it('shows the cancelled state right away, even if the refresh is slow', async () => {
    const w = await mountView({ apps: [application({ id: 1, status: 'pending' })] })
    hosted.cancelApplication.mockResolvedValue(application({ id: 1, status: 'cancelled' }))
    hosted.listApplications.mockReturnValue(new Promise(() => undefined))
    await w.get('[data-testid=app-cancel-1]').trigger('click')
    await flushPromises()
    const dialog = document.querySelector('dialog[open]') as HTMLDialogElement
    ;(dialog.querySelector('[data-testid=confirm-dialog-confirm]') as HTMLButtonElement).click()
    await flushPromises()
    // Cancelled: folded away with the approved ones, still reachable.
    expect(w.find('[data-testid=app-cancel-1]').exists()).toBe(false)
    await w.get('[data-testid=apps-show-done]').trigger('click')
    expect(w.get('[data-testid=app-1]').get('[data-testid=app-status]').text()).toBe('已取消')
  })

  it('offers a retry when the list fails, also with the switch off', async () => {
    hosted.listOwnedAccounts.mockResolvedValue([])
    hosted.listApplications.mockRejectedValue({ status: 500 })
    hosted.selfOnboardConfig.mockResolvedValue(OFF)
    const w = await mountBare()
    expect(w.find('[data-testid=apps-error]').exists()).toBe(true)
  })

  it('applications stay visible with the switch off', async () => {
    const w = await mountView({ config: OFF, apps: [application({ status: 'pending' })] })
    expect(w.find('[data-testid=apps]').exists()).toBe(true)
    expect(w.find('[data-testid=app-cancel-1]').exists()).toBe(true)
    expect(w.find('[data-testid=onboard]').exists()).toBe(false)
  })

  it('pauses, resumes and requests take-down (with a confirmation)', async () => {
    const w = await mountView({ accounts: [account({ owner_paused: false, withdraw_requested: false })] })
    const row = () => w.get('[data-testid=hosted-account-12]')
    // The rare actions live in the card's 更多 menu (closed at first), each with a one-line meaning.
    expect(row().find('[data-testid=hosted-pause]').exists()).toBe(false)
    expect(w.get('[data-testid=hosted-rule-owner]').text()).toContain('更多')
    expect(w.get('[data-testid=hosted-terms-link]').attributes('href')).toBe('/terms')
    await openMore(w, 12)
    expect(row().get('[data-testid=hosted-pause]').text()).toContain('恢复前不接新请求')
    expect(row().get('[data-testid=hosted-withdraw]').text()).toContain('申请停止托管')
    expect(row().get('[data-testid=hosted-withdraw]').text()).toContain('不能撤销')

    hosted.setOwnerState.mockResolvedValueOnce({ id: 12, owner_paused: true, withdraw_requested: false })
    // The server's view after the pause, fetched again by the page.
    hosted.listOwnedAccounts.mockResolvedValue([account({ status: 'paused', owner_paused: true, withdraw_requested: false })])
    const listCalls = hosted.listOwnedAccounts.mock.calls.length
    await row().get('[data-testid=hosted-pause]').trigger('click')
    await flushPromises()
    expect(hosted.setOwnerState).toHaveBeenLastCalledWith(12, 'pause')
    expect(hosted.listOwnedAccounts.mock.calls.length).toBe(listCalls + 1)
    expect(row().get('[data-testid=hosted-owner-paused]').text()).toBe('你已暂停')
    // One clear label: no "已暂停" / "可用" next to it.
    expect(row().find('[data-testid=hosted-status]').exists()).toBe(false)
    await openMore(w, 12)
    expect(row().find('[data-testid=hosted-pause]').exists()).toBe(false)

    hosted.setOwnerState.mockResolvedValueOnce({ id: 12, owner_paused: false, withdraw_requested: false })
    hosted.listOwnedAccounts.mockResolvedValue([account({ owner_paused: false, withdraw_requested: false })])
    await row().get('[data-testid=hosted-resume]').trigger('click')
    await flushPromises()
    expect(hosted.setOwnerState).toHaveBeenLastCalledWith(12, 'resume')
    expect(row().find('[data-testid=hosted-owner-paused]').exists()).toBe(false)
    expect(row().get('[data-testid=hosted-status]').text()).toBe('正常')

    await openMore(w, 12)
    await row().get('[data-testid=hosted-withdraw]').trigger('click')
    await flushPromises()
    expect(hosted.setOwnerState).toHaveBeenCalledTimes(2)
    const dialog = document.querySelector('dialog[open]') as HTMLDialogElement
    expect(dialog.querySelector('[data-testid=confirm-dialog-title]')?.textContent).toBe('停止托管「托管号 #12」？')
    // Leads with what cannot be undone, says it takes the account off the site, and that it is not "stop sharing".
    expect(dialog.textContent).toContain('提交后不能撤销。')
    expect(dialog.textContent).toContain('从本站移除')
    expect(dialog.textContent).toContain('切回自用')
    expect(dialog.textContent).toContain('不能撤销')
    hosted.setOwnerState.mockResolvedValueOnce({ id: 12, owner_paused: false, withdraw_requested: true })
    hosted.listOwnedAccounts.mockResolvedValue([account({ status: 'paused', owner_paused: false, withdraw_requested: true })])
    const confirm = [...dialog.querySelectorAll('button')].find((b) => b.textContent?.includes('确认停止托管')) as HTMLButtonElement
    confirm.click()
    await flushPromises()
    expect(hosted.setOwnerState).toHaveBeenLastCalledWith(12, 'withdraw')
    expect(row().get('[data-testid=hosted-withdraw-requested]').text()).toBe('已申请停止托管')
    // Not revocable: no buttons any more (the menu keeps only 查看调用记录).
    await openMore(w, 12)
    expect(row().find('[data-testid=hosted-view-usage-12]').exists()).toBe(true)
    expect(row().find('[data-testid=hosted-pause]').exists()).toBe(false)
    expect(row().find('[data-testid=hosted-withdraw]').exists()).toBe(false)
    expect(row().get('[data-testid=hosted-withdraw-pending]').text()).toBe('不再接新请求，等管理员从本站移除。')
  })

  it('keeps a real problem status next to the owner label', async () => {
    const w = await mountView({ accounts: [account({ status: 'needs_attention', owner_paused: true, withdraw_requested: false })] })
    expect(w.get('[data-testid=hosted-status]').text()).toBe('需处理')
    expect(w.get('[data-testid=hosted-owner-paused]').text()).toBe('你已暂停')
  })

  it('at max_pending the form says so; a cancel re-enables generating a link', async () => {
    const pending = [1, 2, 3].map((id) => application({ id, status: 'pending', created_at: `2026-11-18T0${id}:00:00Z` }))
    const w = await mountView({ apps: pending })
    // No account and no earnings: 添加新号 is the only place (no tab bar).
    expect(w.find('[data-testid=hosted-tabs]').exists()).toBe(false)
    // Said already on the risk screen, then on step 1.
    expect(w.find('[data-testid=onboard-pending-full]').exists()).toBe(true)
    await acceptRisk(w)
    expect(w.find('[data-testid=onboard-pending-full]').exists()).toBe(true)
    expect((w.get('[data-testid=onboard-generate]').element as HTMLButtonElement).disabled).toBe(true)

    hosted.cancelApplication.mockResolvedValue(application({ id: 1, status: 'cancelled', created_at: '2026-11-18T01:00:00Z' }))
    hosted.listApplications.mockReturnValue(new Promise(() => undefined))
    await w.get('[data-testid=app-cancel-1]').trigger('click')
    await flushPromises()
    const dialog = document.querySelector('dialog[open]') as HTMLDialogElement
    ;(dialog.querySelector('[data-testid=confirm-dialog-confirm]') as HTMLButtonElement).click()
    await flushPromises()
    expect(w.find('[data-testid=onboard-pending-full]').exists()).toBe(false)
    expect((w.get('[data-testid=onboard-generate]').element as HTMLButtonElement).disabled).toBe(false)
  })

  it('a failed applications read is not "0 pending": no limit message, retry offered', async () => {
    hosted.listOwnedAccounts.mockResolvedValue([])
    hosted.listApplications.mockRejectedValue({ status: 500 })
    hosted.selfOnboardConfig.mockResolvedValue(ON)
    const w = await mountBare()
    expect(w.find('[data-testid=apps-error]').exists()).toBe(true)
    expect(w.find('[data-testid=onboard-pending-full]').exists()).toBe(false)
  })

  it('shows no owner controls for servers without the owner flags or for past accounts', async () => {
    const w = await mountView({ accounts: [account(), account({ account_id: 7, current: false, status: null, owner_paused: false, withdraw_requested: false })] })
    // Opened: each menu offers only 查看调用记录.
    await openMore(w, 12)
    expect(w.find('[data-testid=hosted-view-usage-12]').exists()).toBe(true)
    expect(w.find('[data-testid=hosted-owner-12]').exists()).toBe(false)
    await openMore(w, 7)
    expect(w.find('[data-testid=hosted-view-usage-7]').exists()).toBe(true)
    expect(w.find('[data-testid=hosted-owner-7]').exists()).toBe(false)
  })

  /* ---------- Real plan + automatic approval ---------- */

  async function submitForm(w: ReturnType<typeof mount>, answer: HostedApplication) {
    await acceptRisk(w)
    hosted.createAuthUrl.mockResolvedValue({ session_id: 's-1', auth_url: 'https://claude.ai/x', expires_at: new Date(Date.now() + 600_000).toISOString() })
    await w.get('[data-testid=onboard-generate]').trigger('click')
    await flushPromises()
    hosted.submitApplication.mockResolvedValue(answer)
    await w.get('[data-testid=onboard-code]').setValue('abc#xyz')
    await w.get('[data-testid=onboard-name]').setValue('Team 号')
    await w.get('[data-testid=onboard-kind-team_standard]').setValue(true)
    await w.get('[data-testid=onboard-proxy-host]').setValue('proxy.example.com')
    await w.get('[data-testid=onboard-proxy-port]').setValue('1080')
    await w.get('form').trigger('submit')
    await flushPromises()
  }

  it('an automatically approved submission shows at once and brings the new account in, after a list read sent before it', async () => {
    // The first accounts read is still out when the submission answers (sent before it: empty).
    let oldList: (v: OwnedAccount[]) => void = () => undefined
    hosted.listOwnedAccounts.mockReturnValueOnce(new Promise<OwnedAccount[]>((r) => (oldList = r)))
    hosted.listApplications.mockResolvedValue([])
    hosted.selfOnboardConfig.mockResolvedValue(AUTO)
    setActivePinia(createPinia())
    i18n.global.locale.value = 'zh'
    const w = mount(HostedView, { global: { plugins: [i18n, await hostedRouter({ tab: 'add' })] }, attachTo: document.body })
    await flushPromises()

    const approved = application({ id: 5, status: 'approved', account_id: 31, plan_kind: 'team_standard', display_name: 'Team 号', reviewed_at: '2026-12-08T01:00:00Z' })
    const reads = hosted.listOwnedAccounts.mock.calls.length
    hosted.listOwnedAccounts.mockResolvedValue([account({ account_id: 31, claude_plan_kind: 'team_standard', market_plan: 'pro', market_status: 'unlisted' })])
    hosted.listApplications.mockResolvedValue([approved])
    await submitForm(w, approved)
    expect(hosted.submitApplication.mock.calls[0][0]).toMatchObject({ plan_kind: 'team_standard', proxy: { host: 'proxy.example.com', port: 1080 } })
    expect(w.get('[data-testid=onboard-done]').text()).toContain('已开通。下一步：到「我的号」定卖价并共享')
    expect(w.find('[data-testid=onboard-go-accounts]').exists()).toBe(true)
    await w.get('[data-testid=apps-show-done]').trigger('click')
    expect(w.get('[data-testid=app-5]').text()).toContain('已通过')
    expect(w.get('[data-testid=app-5] [data-testid=app-kind]').text()).toBe('订阅类型：Team Standard')
    // An approved application does not count towards the pending limit.
    expect(w.find('[data-testid=onboard-pending-full]').exists()).toBe(false)

    // The read sent before the submission answers late with the old (empty) list: it is not the last word.
    oldList([])
    await flushPromises()
    expect(hosted.listOwnedAccounts.mock.calls.length).toBeGreaterThan(reads)
    await w.get('[data-testid=hosted-tab-accounts]').trigger('click')
    await flushPromises()
    expect(w.get('[data-testid=hosted-account-31] [data-testid=hosted-kind]').text()).toBe('Team Standard 订阅 · 在 Pro/Standard 套餐出售')
  })

  it('an unknown outcome keeps the receipt and 刷新状态 reads the applications and accounts again', async () => {
    const w = await mountView({ config: AUTO, query: { tab: 'add' } })
    const unknown = application({ id: 6, status: 'pending', result_pending: true })
    await submitForm(w, unknown)
    expect(w.get('[data-testid=onboard-done]').text()).toContain('自动开通的结果还没确认')
    const apps = hosted.listApplications.mock.calls.length
    const accs = hosted.listOwnedAccounts.mock.calls.length
    hosted.listApplications.mockResolvedValue([application({ id: 6, status: 'approved', account_id: 40 })])
    await w.get('[data-testid=onboard-refresh]').trigger('click')
    await flushPromises()
    expect(hosted.listApplications.mock.calls.length).toBeGreaterThan(apps)
    expect(hosted.listOwnedAccounts.mock.calls.length).toBeGreaterThan(accs)
    await w.get('[data-testid=apps-show-done]').trigger('click')
    expect(w.get('[data-testid=app-6]').text()).toContain('已通过')
    expect(w.find('[data-testid=onboard-done]').exists()).toBe(true)
  })

  it('applications and cards say 未标注 when the kind is unknown (old rows, older servers), never hide it', async () => {
    const w = await mountView({
      accounts: [account({ account_id: 12, claude_plan_kind: null, market_plan: null }), account({ account_id: 13 })],
      apps: [application({ id: 1, plan_kind: null }), application({ id: 2, status: 'rejected' })],
      config: ON
    })
    expect(w.get('[data-testid=hosted-account-12] [data-testid=hosted-kind]').text()).toBe('订阅类型未标注')
    expect(w.get('[data-testid=hosted-account-13] [data-testid=hosted-kind]').text()).toBe('订阅类型未标注')
    await w.get('[data-testid=hosted-tab-add]').trigger('click')
    await flushPromises()
    expect(w.get('[data-testid=app-1] [data-testid=app-kind]').text()).toBe('订阅类型：未标注')
    expect(w.get('[data-testid=app-2] [data-testid=app-kind]').text()).toBe('订阅类型：未标注')
  })

  it('the card names the plan the listing really sells under, not one derived from the kind', async () => {
    const w = await mountView({ accounts: [account({ account_id: 12, claude_plan_kind: 'team_premium', market_plan: 'pro', market_status: 'listed' })] })
    expect(w.get('[data-testid=hosted-account-12] [data-testid=hosted-kind]').text()).toBe('Team Premium 订阅 · 在 Pro/Standard 套餐出售')
  })

  it('first account from the default tab: the receipt stays on screen while the page reads again', async () => {
    hosted.listOwnedAccounts.mockResolvedValue([])
    const w = await mountView({ config: AUTO })
    expect(w.find('[data-testid=onboard]').exists()).toBe(true)
    let accounts: (v: OwnedAccount[]) => void = () => undefined
    hosted.listOwnedAccounts.mockReturnValue(new Promise<OwnedAccount[]>((r) => (accounts = r)))
    await submitForm(w, application({ id: 9, status: 'pending' }))
    // While the accounts read is out, the form and its receipt are still there.
    expect(w.get('[data-testid=onboard-done]').text()).toContain('等待管理员审核')
    accounts([])
    await flushPromises()
    expect(w.get('[data-testid=onboard-done]').text()).toContain('等待管理员审核')
  })

  it('an unknown outcome is not counted as pending until the list says so', async () => {
    const w = await mountView({ config: { ...AUTO, max_pending: 1 }, query: { tab: 'add' } })
    hosted.listApplications.mockReturnValue(new Promise(() => undefined)) // the list read after submitting stays out
    await submitForm(w, application({ id: 9, status: 'pending', result_pending: true }))
    expect(w.find('[data-testid=app-9]').exists()).toBe(false)
    expect(w.find('[data-testid=onboard-pending-full]').exists()).toBe(false)
  })

  it('an unknown outcome drops a list read sent before the submission (it cannot show the old pending state)', async () => {
    const w = await mountView({ config: AUTO, query: { tab: 'add' } })
    let before: (v: HostedApplication[]) => void = () => undefined
    hosted.listApplications.mockReturnValueOnce(new Promise<HostedApplication[]>((r) => (before = r)))
    // A list read sent before the submission (e.g. a background refresh) is still out.
    void useHostedStore().fetchApplications(true).catch(() => undefined)
    hosted.listApplications.mockReturnValue(new Promise(() => undefined))
    await submitForm(w, application({ id: 9, status: 'pending', result_pending: true }))
    before([application({ id: 9, status: 'pending' })])
    await flushPromises()
    expect(w.get('[data-testid=onboard-done]').text()).toContain('自动开通的结果还没确认')
  })

  it('order: an old list read lands (pending) → the answer is unknown → the new read fails ⇒ still unconfirmed', async () => {
    const w = await mountView({ config: AUTO, query: { tab: 'add' } })
    // A read sent while the submission is out lands first and already sees the stored row as pending.
    let old: (v: HostedApplication[]) => void = () => undefined
    hosted.listApplications.mockReturnValueOnce(new Promise<HostedApplication[]>((r) => (old = r)))
    void useHostedStore().fetchApplications(true).catch(() => undefined)
    let answer: (a: HostedApplication) => void = () => undefined
    hosted.submitApplication.mockReturnValueOnce(new Promise<HostedApplication>((r) => (answer = r)))
    await acceptRisk(w)
    hosted.createAuthUrl.mockResolvedValue({ session_id: 's-1', auth_url: 'https://claude.ai/x', expires_at: new Date(Date.now() + 600_000).toISOString() })
    await w.get('[data-testid=onboard-generate]').trigger('click')
    await flushPromises()
    await w.get('[data-testid=onboard-code]').setValue('abc#xyz')
    await w.get('[data-testid=onboard-name]').setValue('Team 号')
    await w.get('[data-testid=onboard-kind-team_standard]').setValue(true)
    await w.get('[data-testid=onboard-proxy-host]').setValue('proxy.example.com')
    await w.get('[data-testid=onboard-proxy-port]').setValue('1080')
    await w.get('form').trigger('submit')
    old([application({ id: 9, status: 'pending' })])
    await flushPromises()
    // The answer: stored, outcome unknown; the read after it fails.
    hosted.listApplications.mockRejectedValue({ status: 500, message: 'x' })
    answer(application({ id: 9, status: 'pending', result_pending: true }))
    await flushPromises()
    const done = w.get('[data-testid=onboard-done]')
    expect(done.text()).toContain('已提交（申请 #9）。自动开通的结果还没确认')
    expect(done.find('[data-testid=onboard-refresh]').exists()).toBe(true)
  })
})
