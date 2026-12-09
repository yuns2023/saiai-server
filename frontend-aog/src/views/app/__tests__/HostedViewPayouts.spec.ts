import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { i18n } from '@/i18n'
import type { OwnedAccount } from '@/api'
import type { OwnerEarnings } from '@/api/market'

const hosted = vi.hoisted(() => ({
  listOwnedAccounts: vi.fn(),
  listOwnedAccountUsage: vi.fn(),
  selfOnboardConfig: vi.fn(),
  listApplications: vi.fn(),
  setOwnerState: vi.fn()
}))
const market = vi.hoisted(() => ({ getListing: vi.fn(), setListing: vi.fn(), earnings: vi.fn(), entries: vi.fn(), convert: vi.fn(), daily: vi.fn() }))
const payouts = vi.hoisted(() => ({
  config: vi.fn(),
  destinations: vi.fn(),
  setDestination: vi.fn(),
  revokeDestination: vi.fn(),
  list: vi.fn(),
  create: vi.fn(),
  cancel: vi.fn()
}))
vi.mock('@/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api')>()
  return { ...actual, hostedApi: hosted }
})
vi.mock('@/api/market', () => ({ marketApi: market }))
vi.mock('@/api/payouts', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api/payouts')>()
  return { ...actual, payoutsApi: payouts }
})

import HostedView from '../HostedView.vue'
import { hostedRouter } from './hostedTestRouter'
import { useAuthStore } from '@/stores/auth'
import { useHostedStore } from '@/stores/hosted'

const SUMMARY: OwnerEarnings = { frozen: '1.5', available: '80.257', converted_total: '10', min_convert: '1', as_of: '2026-12-05T00:00:00Z', payout_total: '40' }

function account(): OwnedAccount {
  return {
    account_id: 12,
    current: true,
    display_name: 'Max main',
    platform: 'anthropic',
    type: 'setup-token',
    status: 'available',
    updated_at: null,
    stale: false,
    windows: [],
    last_24h: null,
    last_7d: null
  }
}

function deferred<T>() {
  let resolve!: (v: T) => void
  const promise = new Promise<T>((res) => (resolve = res))
  return { promise, resolve }
}

async function mountView() {
  hosted.listOwnedAccounts.mockResolvedValue([account()])
  hosted.listApplications.mockResolvedValue([])
  hosted.selfOnboardConfig.mockResolvedValue({ enabled: false, exchange_proxy_configured: true, max_pending: 3 })
  market.getListing.mockRejectedValue({ status: 404 })
  market.earnings.mockResolvedValue(SUMMARY)
  market.entries.mockResolvedValue({
    items: [
      { id: 2, kind: 'payout', amount: '-40.00', status: 'payout_pending', available_at: null, created_at: '2026-12-05T01:00:00Z', account_id: null, model: null, payout_request_id: 7 },
      { id: 1, kind: 'payout_refund', amount: '5.00', status: 'refund', available_at: null, created_at: '2026-12-04T01:00:00Z', account_id: null, model: null, payout_request_id: 6 }
    ],
    next_cursor: null
  })
  // No table by day on this server: the per-entry ledger is open from the start.
  market.daily.mockRejectedValue({ status: 404 })
  payouts.config.mockResolvedValue({ requests_open: true, min_usd: '10.00', max_usd: '200.00', daily_cap_usd: '300.00', networks: ['arbitrum-one', 'solana-mainnet'], assets: ['USDT'] })
  payouts.destinations.mockResolvedValue({
    items: [{ id: 1, network: 'arbitrum-one', asset: 'USDT', address: '0x52908400098527886E0F7030069857D2E4169EE7', token_account: null, created_at: null, usable_at: '2026-12-01T00:00:00Z', usable: true }],
    as_of: '2026-12-05T00:00:00Z'
  })
  payouts.list.mockResolvedValue({ items: [], next_cursor: null })
  setActivePinia(createPinia())
  useAuthStore().user = { id: 7, username: 'o', email: 'o@example.com', role: 'user', balance: 0, concurrency: 1, status: 'active', allowed_groups: null, created_at: '', updated_at: '' }
  i18n.global.locale.value = 'zh'
  const router = await hostedRouter({ tab: 'earnings' })
  const w = mount(HostedView, { global: { plugins: [i18n, router] }, attachTo: document.body })
  await flushPromises()
  return w
}

enableAutoUnmount(afterEach)

describe('HostedView 收益 + 提现到钱包', () => {
  beforeEach(() => {
    localStorage.clear()
    for (const f of [...Object.values(hosted), ...Object.values(market), ...Object.values(payouts)]) f.mockReset()
    HTMLDialogElement.prototype.showModal ??= function (this: HTMLDialogElement) {
      this.open = true
    }
    HTMLDialogElement.prototype.close ??= function (this: HTMLDialogElement) {
      this.open = false
    }
  })

  it('the summary counts what was withdrawn; the ledger names payout rows in plain words', async () => {
    const w = await mountView()
    // 1.5 + 80.257 + 10 + 40
    expect(w.get('[data-testid=earnings-total]').text()).toBe('$131.76')
    expect(w.get('[data-testid=earnings-payout-total]').text()).toBe('$40.00')
    const rows = w.get('[data-testid=earnings-table]').text()
    expect(rows).toContain('提现')
    expect(rows).toContain('提现处理中')
    expect(rows).toContain('提现退回')
    expect(rows).not.toContain('payout')
  })

  it('a summary without payout_total (older server): the total is unknown, never computed as if 0', async () => {
    const w = await mountView()
    w.unmount()
    const { payout_total: _gone, ...older } = SUMMARY
    market.earnings.mockResolvedValue(older)
    setActivePinia(createPinia())
    const router = await hostedRouter({ tab: 'earnings' })
    const again = mount(HostedView, { global: { plugins: [i18n, router] }, attachTo: document.body })
    await flushPromises()
    expect(again.get('[data-testid=earnings-total]').text()).toBe('—')
    expect(again.get('[data-testid=earnings-payout-total]').text()).toBe('—')
  })

  it('an open 转入余额 dialog: a payout write elsewhere makes available unknown — no "all", confirm off with the reason, submit re-checks', async () => {
    const w = await mountView()
    await w.get('[data-testid=earnings-convert]').trigger('click')
    await w.get('[data-testid=earnings-amount]').setValue('5')
    const next = deferred<OwnerEarnings>()
    market.earnings.mockImplementation(() => next.promise)
    // A payout write ends (e.g. on another visit of the payout section).
    useHostedStore().notePayoutWritten()
    await flushPromises()
    expect(w.get('[data-testid=earnings-available-unsure]').text()).toContain('核对')
    expect((w.get('[data-testid=earnings-all]').element as HTMLButtonElement).disabled).toBe(true)
    const dialog = [...document.querySelectorAll('dialog')].find((d) => d.open)!
    const confirm = dialog.querySelector('[data-testid=confirm-dialog-confirm]') as HTMLButtonElement
    expect(confirm.disabled).toBe(true)
    // Submitting the form anyway (Enter) is re-checked: nothing is sent.
    dialog.querySelector('form')!.dispatchEvent(new Event('submit', { cancelable: true }))
    await flushPromises()
    expect(market.convert).not.toHaveBeenCalled()
    next.resolve({ ...SUMMARY, available: '30.10' })
    await flushPromises()
    expect(confirm.disabled).toBe(false)
  })

  it('a 转入余额 is checked again once the lock is held: a payout write meanwhile → nothing recorded or sent', async () => {
    const w = await mountView()
    await w.get('[data-testid=earnings-convert]').trigger('click')
    await w.get('[data-testid=earnings-amount]').setValue('5')
    let release!: () => void
    const gate = new Promise<void>((r) => (release = r))
    Object.defineProperty(navigator, 'locks', { value: { request: async (_n: string, fn: () => unknown) => { await gate; return fn() } }, configurable: true })
    const next = deferred<OwnerEarnings>()
    market.earnings.mockImplementation(() => next.promise)
    try {
      const dialog = [...document.querySelectorAll('dialog')].find((d) => d.open)!
      ;(dialog.querySelector('[data-testid=confirm-dialog-confirm]') as HTMLButtonElement).click()
      await flushPromises()
      useHostedStore().notePayoutWritten()
      await flushPromises()
      release()
      await flushPromises()
    } finally {
      Reflect.deleteProperty(navigator, 'locks')
    }
    expect(market.convert).not.toHaveBeenCalled()
    expect(localStorage.getItem('ccyou.market.pendingConvert.7')).toBeNull()
    expect(w.get('[data-testid=earnings-convert-error]').text()).toContain('核对')
  })

  it('a payout write (any outcome) reads the earnings summary and the open ledger again; available is unknown until then', async () => {
    const w = await mountView()
    // Available in cents (floored: what can be withdrawn), never ten decimals.
    expect(w.get('[data-testid=payouts-form-hint]').text()).toBe('可用 $80.25。')
    const summaries = market.earnings.mock.calls.length
    const ledgers = market.entries.mock.calls.length
    // Every summary read after the write answers together, later.
    const next = deferred<OwnerEarnings>()
    market.earnings.mockImplementation(() => next.promise)
    payouts.create.mockRejectedValue({ status: 409, reason: 'OWNER_PAYOUT_INSUFFICIENT', message: 'x' })
    await w.get('[data-testid=payouts-amount]').setValue('50')
    await w.get('[data-testid=payouts-form]').trigger('submit')
    await flushPromises()
    const dialog = [...document.querySelectorAll('dialog')].find((d) => d.open)
    const buttons = dialog!.querySelectorAll('button')
    ;(buttons[buttons.length - 1] as HTMLButtonElement).click()
    await flushPromises()
    expect(payouts.create).toHaveBeenCalledTimes(1)
    expect(market.earnings.mock.calls.length).toBeGreaterThan(summaries)
    expect(market.entries.mock.calls.length).toBeGreaterThan(ledgers)
    // Until the new summary answers, the available figure is not offered for a payout.
    expect(w.get('[data-testid=payouts-form-hint]').text()).toBe('可用 —。')
    expect((w.get('[data-testid=payouts-all]').element as HTMLButtonElement).disabled).toBe(true)
    // The earnings card shares that trust state: no stale figure, no transfer to balance.
    expect(w.get('[data-testid=earnings-available]').text()).toBe('—')
    expect(w.get('[data-testid=earnings-total]').text()).toBe('—')
    expect((w.get('[data-testid=earnings-convert]').element as HTMLButtonElement).disabled).toBe(true)
    next.resolve({ ...SUMMARY, available: '30.10' })
    await flushPromises()
    expect(w.get('[data-testid=payouts-form-hint]').text()).toContain('$30.10')
    expect(w.get('[data-testid=earnings-available]').text()).toBe('$30.10')
    expect((w.get('[data-testid=earnings-convert]').element as HTMLButtonElement).disabled).toBe(false)
  })
})
