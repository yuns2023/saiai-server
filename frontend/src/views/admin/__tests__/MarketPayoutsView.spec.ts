import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'

const market = vi.hoisted(() => ({ payoutRequests: vi.fn(), payoutDestinations: vi.fn(), payoutSettings: vi.fn(), updatePayoutSettings: vi.fn(), decidePayout: vi.fn() }))
const appStore = vi.hoisted(() => ({ showError: vi.fn(), showSuccess: vi.fn(), showInfo: vi.fn() }))
const clipboard = vi.hoisted(() => ({ copyToClipboard: vi.fn() }))
vi.mock('@/api/admin', () => ({ adminAPI: { market } }))
vi.mock('@/api/client', () => ({ apiClient: {} }))
vi.mock('@/stores/app', () => ({ useAppStore: () => appStore }))
vi.mock('@/composables/useClipboard', () => ({ useClipboard: () => clipboard }))
vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  return { ...actual, useI18n: () => ({ t: (key: string, p?: Record<string, unknown>) => (p ? `${key}:${JSON.stringify(p)}` : key), te: () => false }) }
})

import MarketPayoutsView from '../MarketPayoutsView.vue'
import { payoutSettingsWrites } from '@/composables/payoutSettingsWrites'

const stubs = {
  AppLayout: { template: '<div><slot /></div>' },
  RouterLink: { props: ['to'], template: '<a :href="to"><slot /></a>' },
  Icon: true,
  Toggle: {
    props: ['modelValue'],
    emits: ['update:modelValue'],
    template: '<button type="button" data-testid="toggle" :aria-checked="modelValue" @click="$emit(\'update:modelValue\', !modelValue)" />'
  },
  DataTable: {
    props: ['columns', 'data', 'loading'],
    template: `<table><tbody>
      <tr v-for="row in data" :key="row.id" data-testid="row">
        <td v-for="c in columns" :key="c.key"><slot :name="'cell-' + c.key" :row="row" :value="row[c.key]">{{ row[c.key] }}</slot></td>
      </tr>
      <tr v-if="!data.length"><td><slot name="empty" /></td></tr>
    </tbody></table>`
  },
  ConfirmDialog: { props: ['show', 'message'], emits: ['confirm', 'cancel'], template: '<div v-if="show" data-testid="confirm">{{ message }}<button data-testid="confirm-yes" @click="$emit(\'confirm\')" /></div>' }
}

const TX = `0x${'cd'.repeat(32)}`
const SETTINGS = { enabled: false, min_usd: '10.00', approval_threshold_usd: '200.00' }
const request = (id: number, over: Record<string, unknown> = {}) => ({
  id,
  owner_user_id: 7,
  owner_email: 'o@example.com',
  request_id: 'r',
  network: 'arbitrum-one',
  asset: 'USDC',
  address: '0x52908400098527886E0F7030069857D2E4169EE7',
  token_account: null,
  amount: '40.00',
  status: 'queued',
  approval_threshold_at_create: '200.00',
  approval_decision: null,
  decided_by_admin_id: null,
  decided_by_admin_email: null,
  decided_at: null,
  decision_note: null,
  final_tx_id: null,
  created_at: '2026-12-05T01:00:00Z',
  updated_at: '2026-12-05T01:00:00Z',
  paid_at: null,
  refunded_at: null,
  cancelled_at: null,
  ...over
})

function deferred<T>() {
  let resolve!: (v: T) => void
  let reject!: (e: unknown) => void
  const promise = new Promise<T>((res, rej) => {
    resolve = res
    reject = rej
  })
  return { promise, resolve, reject }
}

async function mountView() {
  const w = mount(MarketPayoutsView, { global: { stubs } })
  await flushPromises()
  return w
}

function disabled(w: Awaited<ReturnType<typeof mountView>>): boolean {
  return (w.get('[data-testid=settings-form] fieldset').element as HTMLFieldSetElement).disabled
}

enableAutoUnmount(afterEach)

describe('MarketPayoutsView', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    payoutSettingsWrites.saving = false
    payoutSettingsWrites.deciding = null
    market.payoutSettings.mockResolvedValue(SETTINGS)
    market.payoutRequests.mockResolvedValue({ items: [request(3, { status: 'paid', final_tx_id: TX, paid_at: '2026-12-06T01:00:00Z' }), request(2, { owner_email: null })], next_cursor: 2 })
    market.payoutDestinations.mockResolvedValue({
      items: [
        { id: 9, user_id: 7, owner_email: 'o@example.com', network: 'solana-mainnet', asset: 'USDT', address: 'So1ana', token_account: 'Ata1', created_at: '2026-12-05T00:00:00Z', usable_at: '2999-01-01T00:00:00Z', revoked_at: null },
        { id: 8, user_id: 7, owner_email: null, network: 'arbitrum-one', asset: 'USDC', address: '0xabc', token_account: null, created_at: '2026-12-01T00:00:00Z', usable_at: '2026-12-02T00:00:00Z', revoked_at: '2026-12-03T00:00:00Z' }
      ],
      next_cursor: null
    })
  })

  it('lists the queue (email, amount, network, short address with copy, state, tx link) and pages by keyset', async () => {
    const w = await mountView()
    const text = w.get('[data-testid=payout-requests]').text()
    expect(text).toContain('o@example.com')
    expect(text).toContain('$40.00')
    expect(text).toContain('USDC · Arbitrum One')
    expect(text).toContain('0x5290…9EE7')
    // No quota day any more; the review column says "—" when nothing was decided, with the threshold it was created under.
    expect(text).not.toContain('quota')
    expect(w.get('[data-testid=decision-3]').text()).toContain('—')
    expect(w.get('[data-testid=decision-3]').text()).toContain('"amount":"$200.00"')
    expect(w.get('[data-testid=request-tx]').attributes('href')).toBe(`https://arbiscan.io/tx/${TX}`)
    // An absent email is unknown, shown "—" (never hidden).
    expect(w.findAll('[data-testid=row]')[1].text()).toContain('—')
    await w.get('[data-testid=copy-request-3]').trigger('click')
    expect(clipboard.copyToClipboard).toHaveBeenCalledWith('0x52908400098527886E0F7030069857D2E4169EE7')
    market.payoutRequests.mockResolvedValueOnce({ items: [request(1)], next_cursor: null })
    await w.get('[data-testid=requests-more]').trigger('click')
    await flushPromises()
    expect(market.payoutRequests).toHaveBeenLastCalledWith({ ownerUserId: undefined, status: undefined, cursor: 2, limit: 50 })
    expect(w.find('[data-testid=requests-more]').exists()).toBe(false)
  })

  it('filters by status and owner', async () => {
    const w = await mountView()
    await w.get('[data-testid=status-filter]').setValue('review')
    await flushPromises()
    expect(market.payoutRequests).toHaveBeenLastCalledWith({ ownerUserId: undefined, status: 'review', cursor: null, limit: 50 })
    await w.get('[data-testid=owner-filter-input]').setValue('7')
    await w.get('[data-testid=requests-filter]').trigger('submit')
    await flushPromises()
    expect(market.payoutRequests).toHaveBeenLastCalledWith({ ownerUserId: 7, status: 'review', cursor: null, limit: 50 })
    expect(market.payoutDestinations).toHaveBeenLastCalledWith({ ownerUserId: 7, cursor: null, limit: 50 })
  })

  it('lists address versions with their state', async () => {
    const w = await mountView()
    expect(w.findAll('[data-testid=destination-state]').map((c) => c.text())).toEqual(['market.payouts.dest_cooling', 'market.payouts.dest_revoked'])
    expect(w.get('[data-testid=payout-destinations]').text()).toContain('USDT · Solana')
    // The owner's email when the server sent one; absent is "—", never hidden.
    expect(w.findAll('[data-testid=destination-owner-email]').map((c) => c.text())).toEqual(['o@example.com', '—'])
  })

  it('a failed settings read disables saving: defaults are never written', async () => {
    market.payoutSettings.mockRejectedValue({ status: 500, message: 'db down' })
    const w = await mountView()
    expect(w.find('[data-testid=settings-error]').exists()).toBe(true)
    expect(disabled(w)).toBe(true)
    await w.get('[data-testid=settings-form]').trigger('submit')
    await flushPromises()
    expect(market.updatePayoutSettings).not.toHaveBeenCalled()
    // A retry that succeeds enables the form with the server values.
    market.payoutSettings.mockResolvedValue({ ...SETTINGS, min_usd: '12.50' })
    await w.get('[data-testid=settings-error] button').trigger('click')
    await flushPromises()
    expect(disabled(w)).toBe(false)
    expect((w.get('[data-testid=settings-min]').element as HTMLInputElement).value).toBe('12.50')
  })

  it('validates like the server: ≤ 2 decimals, 0.01–100000, min ≤ threshold', async () => {
    const w = await mountView()
    await w.get('[data-testid=settings-min]').setValue('10.555')
    await w.get('[data-testid=settings-form]').trigger('submit')
    expect(w.get('[data-testid=settings-invalid]').text()).toBe('market.payouts.invalid_min')
    await w.get('[data-testid=settings-min]').setValue('250')
    await w.get('[data-testid=settings-form]').trigger('submit')
    expect(w.get('[data-testid=settings-invalid]').text()).toBe('market.payouts.invalid_order')
    expect(market.updatePayoutSettings).not.toHaveBeenCalled()
  })

  it('turning payouts on asks first, then saves every field; the queue and settings are read again', async () => {
    const w = await mountView()
    await w.get('[data-testid=settings-enabled]').trigger('click')
    await w.get('[data-testid=settings-threshold]').setValue('500')
    await w.get('[data-testid=settings-form]').trigger('submit')
    expect(w.get('[data-testid=confirm]').text()).toContain('market.payouts.enableConfirmBody')
    expect(market.updatePayoutSettings).not.toHaveBeenCalled()
    market.updatePayoutSettings.mockResolvedValue({ ...SETTINGS, enabled: true, approval_threshold_usd: '500.00' })
    const reads = [market.payoutSettings.mock.calls.length, market.payoutRequests.mock.calls.length]
    await w.get('[data-testid=confirm-yes]').trigger('click')
    await flushPromises()
    expect(market.updatePayoutSettings).toHaveBeenCalledWith({ enabled: true, min_usd: '10.00', approval_threshold_usd: '500' })
    // One read right before the PUT (nothing changed meanwhile), one after it; the queue and the pending count after it.
    expect([market.payoutSettings.mock.calls.length, market.payoutRequests.mock.calls.length]).toEqual([reads[0] + 2, reads[1] + 2])
    expect(appStore.showSuccess).toHaveBeenCalled()
  })

  it('a save without a known result: saving stays off until a read sent after it answers; an older read is dropped', async () => {
    const w = await mountView()
    const old = deferred<typeof SETTINGS>()
    market.payoutSettings.mockReturnValueOnce(old.promise)
    // A refresh is in flight…
    await w.get('[data-testid=refresh]').trigger('click')
    await w.get('[data-testid=settings-threshold]').setValue('150')
    // …the form is disabled while it reads, so the save is sent after it (simulated by awaiting its answer only later).
    const fresh = deferred<typeof SETTINGS>()
    market.payoutSettings.mockReturnValueOnce(fresh.promise)
    market.updatePayoutSettings.mockRejectedValue({ status: 0, message: 'Network error' })
    ;(w.vm as unknown as { save: (b: typeof SETTINGS) => Promise<void> }).save({ ...SETTINGS, approval_threshold_usd: '150' })
    await flushPromises()
    expect(w.get('[data-testid=settings-save-error]').text()).toBe('market.payouts.saveUnconfirmed')
    expect(disabled(w)).toBe(true)
    // The read sent before the save answers late with the old values: dropped, still unknown.
    old.resolve(SETTINGS)
    await flushPromises()
    expect(w.find('[data-testid=settings-unsure]').exists()).toBe(true)
    expect(disabled(w)).toBe(true)
    // The read sent after the save: the saved value.
    fresh.resolve({ ...SETTINGS, approval_threshold_usd: '150.00' })
    await flushPromises()
    expect(w.find('[data-testid=settings-unsure]').exists()).toBe(false)
    expect(disabled(w)).toBe(false)
    expect((w.get('[data-testid=settings-threshold]').element as HTMLInputElement).value).toBe('150.00')
  })

  it('a save still running when the page is left and opened again: the new page stays disabled, then reads the saved values', async () => {
    const first = await mountView()
    const put = deferred<typeof SETTINGS>()
    market.updatePayoutSettings.mockReturnValue(put.promise)
    await first.get('[data-testid=settings-threshold]').setValue('150')
    await first.get('[data-testid=settings-form]').trigger('submit')
    first.unmount()
    // The new visit reads the old values while the save is still running.
    const second = await mountView()
    expect(disabled(second)).toBe(true)
    market.payoutSettings.mockResolvedValue({ ...SETTINGS, approval_threshold_usd: '150.00' })
    const reads = market.payoutSettings.mock.calls.length
    put.resolve({ ...SETTINGS, approval_threshold_usd: '150.00' })
    await flushPromises()
    expect(market.payoutSettings.mock.calls.length).toBe(reads + 1)
    expect(disabled(second)).toBe(false)
    expect((second.get('[data-testid=settings-threshold]').element as HTMLInputElement).value).toBe('150.00')
  })

  it('the enable confirmation sends the values it was asked on; newer settings read meanwhile cancel it', async () => {
    const w = await mountView()
    await w.get('[data-testid=settings-enabled]').trigger('click')
    await w.get('[data-testid=settings-form]').trigger('submit')
    // Settings change on the server and are read while the dialog is open.
    market.payoutSettings.mockResolvedValue({ ...SETTINGS, min_usd: '20.00' })
    await w.get('[data-testid=refresh]').trigger('click')
    await flushPromises()
    await w.get('[data-testid=confirm-yes]').trigger('click')
    await flushPromises()
    expect(market.updatePayoutSettings).not.toHaveBeenCalled()
  })

  it('a stale tab: someone else changed the settings (payer switched off) — nothing is saved, the form reloads and says so', async () => {
    market.payoutSettings.mockResolvedValue({ ...SETTINGS, enabled: true })
    const w = await mountView()
    // Another admin turns the payer off; this tab still shows "on" and saves a limit change.
    market.payoutSettings.mockResolvedValue({ ...SETTINGS, enabled: false })
    await w.get('[data-testid=settings-threshold]').setValue('150')
    await w.get('[data-testid=settings-form]').trigger('submit')
    await flushPromises()
    expect(market.updatePayoutSettings).not.toHaveBeenCalled()
    expect(w.get('[data-testid=settings-save-error]').text()).toBe('market.payouts.changedElsewhere')
    expect(w.get('[data-testid=settings-enabled]').attributes('aria-checked')).toBe('false')
    expect((w.get('[data-testid=settings-threshold]').element as HTMLInputElement).value).toBe('200.00')
    // Saving the reloaded values works (nothing changed since).
    market.updatePayoutSettings.mockResolvedValue({ ...SETTINGS, approval_threshold_usd: '150.00' })
    await w.get('[data-testid=settings-threshold]').setValue('150')
    await w.get('[data-testid=settings-form]').trigger('submit')
    await flushPromises()
    expect(market.updatePayoutSettings).toHaveBeenCalledWith({ enabled: false, min_usd: '10.00', approval_threshold_usd: '150' })
  })

  it('a stale pre-save read ("on") answering after a refresh showed "off" never saves', async () => {
    market.payoutSettings.mockResolvedValue({ ...SETTINGS, enabled: true })
    const w = await mountView()
    const check = deferred<typeof SETTINGS>()
    market.payoutSettings.mockReturnValueOnce(check.promise)
    await w.get('[data-testid=settings-threshold]').setValue('150')
    await w.get('[data-testid=settings-form]').trigger('submit')
    // Refresh is off while the save (and its check) runs.
    expect((w.get('[data-testid=refresh]').element as HTMLButtonElement).disabled).toBe(true)
    // A later settings read (e.g. after another visit's save) shows the payer off.
    market.payoutSettings.mockResolvedValue({ ...SETTINGS, enabled: false })
    await (w.vm as unknown as { loadSettings: () => Promise<void> }).loadSettings()
    await flushPromises()
    expect(w.get('[data-testid=settings-enabled]').attributes('aria-checked')).toBe('false')
    // The old check answers "on" (same as the form had loaded): it is stale and must not PUT.
    check.resolve({ ...SETTINGS, enabled: true })
    await flushPromises()
    expect(market.updatePayoutSettings).not.toHaveBeenCalled()
    expect(w.get('[data-testid=settings-save-error]').text()).toBe('market.payouts.saveSuperseded')
    expect(disabled(w)).toBe(false)
  })

  it('a pre-save check still running when the page is left never saves', async () => {
    const w = await mountView()
    const check = deferred<typeof SETTINGS>()
    market.payoutSettings.mockReturnValueOnce(check.promise)
    await w.get('[data-testid=settings-threshold]').setValue('150')
    await w.get('[data-testid=settings-form]').trigger('submit')
    w.unmount()
    check.resolve(SETTINGS)
    await flushPromises()
    expect(market.updatePayoutSettings).not.toHaveBeenCalled()
    expect(payoutSettingsWrites.saving).toBe(false)
  })

  it('a paid row without paid_at shows "paid —"', async () => {
    market.payoutRequests.mockResolvedValue({ items: [request(3, { status: 'paid', paid_at: null })], next_cursor: null })
    const w = await mountView()
    expect(w.get('[data-testid=request-paid-at]').text()).toContain('"time":"—"')
  })

  it('the pre-save read failing saves nothing', async () => {
    const w = await mountView()
    market.payoutSettings.mockRejectedValueOnce({ status: 500, message: 'x' })
    await w.get('[data-testid=settings-threshold]').setValue('150')
    await w.get('[data-testid=settings-form]').trigger('submit')
    await flushPromises()
    expect(market.updatePayoutSettings).not.toHaveBeenCalled()
    expect(w.get('[data-testid=settings-save-error]').text()).toBe('x')
  })

  it('missing owner ids show "—", never #NaN / #0; a Solana address without token account shows "—"', async () => {
    market.payoutRequests.mockResolvedValue({ items: [request(3, { owner_user_id: null })], next_cursor: null })
    market.payoutDestinations.mockResolvedValue({
      items: [{ id: 9, user_id: null, owner_email: null, network: 'solana-mainnet', asset: 'USDT', address: 'So1ana', token_account: null, created_at: null, usable_at: null, revoked_at: null }],
      next_cursor: null
    })
    const w = await mountView()
    expect(w.text()).not.toMatch(/#NaN|#0\b/)
    expect(w.get('[data-testid=destination-token-account]').text()).toContain('"account":"—"')
  })

  it('a refused save keeps the form usable and says why', async () => {
    const w = await mountView()
    market.updatePayoutSettings.mockRejectedValue({ status: 400, reason: 'OWNER_PAYOUT_INVALID_SETTINGS', message: 'x' })
    await w.get('[data-testid=settings-threshold]').setValue('150')
    await w.get('[data-testid=settings-form]').trigger('submit')
    await flushPromises()
    expect(w.get('[data-testid=settings-save-error]').text()).toBe('market.payouts.errors.OWNER_PAYOUT_INVALID_SETTINGS')
    expect(disabled(w)).toBe(false)
  })

  it('the settings show enabled, the minimum and the review threshold only (no cap fields)', async () => {
    const w = await mountView()
    expect((w.get('[data-testid=settings-min]').element as HTMLInputElement).value).toBe('10.00')
    expect((w.get('[data-testid=settings-threshold]').element as HTMLInputElement).value).toBe('200.00')
    expect(w.find('[data-testid=settings-max]').exists()).toBe(false)
    expect(w.find('[data-testid=settings-cap]').exists()).toBe(false)
  })

  it('待审核: the filter offers it, the count opens it; approve confirms on the row snapshot, then every view is read again', async () => {
    market.payoutRequests.mockResolvedValue({ items: [request(5, { status: 'pending_approval', amount: '250.00' }), request(4)], next_cursor: null })
    const w = await mountView()
    expect(w.findAll('[data-testid=status-filter] option').map((o) => o.attributes('value'))).toContain('pending_approval')
    expect(w.get('[data-testid=pending-count]').text()).toContain('"n":2')
    expect(w.find('[data-testid=approve-4]').exists()).toBe(false)
    await w.get('[data-testid=approve-5]').trigger('click')
    const confirm = w.get('[data-testid=confirm]').text()
    expect(confirm).toContain('market.payouts.approveBody')
    expect(confirm).toContain('"amount":"$250.00"')
    expect(confirm).toContain('0x52908400098527886E0F7030069857D2E4169EE7')
    expect(confirm).toContain('"id":5')
    const answer = deferred<Record<string, unknown>>()
    market.decidePayout.mockReturnValue(answer.promise)
    // An unsaved edit of the settings survives the decision.
    await w.get('[data-testid=settings-threshold]').setValue('150')
    const reads = [market.payoutSettings, market.payoutRequests].map((f) => f.mock.calls.length)
    await w.get('[data-testid=confirm-yes]').trigger('click')
    // In flight: every decision button is off, and another click asks nothing.
    expect((w.get('[data-testid=approve-5]').element as HTMLButtonElement).disabled).toBe(true)
    expect((w.get('[data-testid=reject-5]').element as HTMLButtonElement).disabled).toBe(true)
    await w.get('[data-testid=reject-5]').trigger('click')
    expect(w.find('[data-testid=confirm]').exists()).toBe(false)
    answer.resolve({ ...request(5, { status: 'queued', approval_decision: 'approved' }), replayed: false })
    await flushPromises()
    expect(market.decidePayout).toHaveBeenCalledTimes(1)
    expect(market.decidePayout).toHaveBeenCalledWith(5, 'approved')
    expect(appStore.showSuccess).toHaveBeenCalledWith('market.payouts.approved:{"id":5}')
    const after = [market.payoutSettings, market.payoutRequests].map((f) => f.mock.calls.length)
    expect(after[0]).toBe(reads[0])
    expect(after[1]).toBeGreaterThanOrEqual(reads[1] + 2) // the queue and the pending count
    expect((w.get('[data-testid=settings-threshold]').element as HTMLInputElement).value).toBe('150')
    // The count opens the pending filter.
    await w.get('[data-testid=pending-count]').trigger('click')
    await flushPromises()
    expect(market.payoutRequests).toHaveBeenLastCalledWith({ ownerUserId: undefined, status: 'pending_approval', cursor: null, limit: 50 })
  })

  it('a 409 or an unknown answer still re-reads; a list read sent before the decision is dropped when it lands late', async () => {
    market.payoutRequests.mockResolvedValue({ items: [request(5, { status: 'pending_approval', amount: '250.00' })], next_cursor: null })
    const w = await mountView()
    // A refresh is in flight when the decision is made…
    const old = deferred<{ items: unknown[]; next_cursor: null }>()
    market.payoutRequests.mockReturnValueOnce(old.promise)
    await w.get('[data-testid=refresh]').trigger('click')
    market.decidePayout.mockRejectedValueOnce({ status: 409, reason: 'OWNER_PAYOUT_DECISION_CONFLICT', message: 'x' })
    market.payoutRequests.mockResolvedValue({ items: [request(5, { status: 'cancelled', approval_decision: 'rejected', decided_by_admin_email: 'admin@example.com' })], next_cursor: null })
    await w.get('[data-testid=approve-5]').trigger('click')
    await w.get('[data-testid=confirm-yes]').trigger('click')
    await flushPromises()
    expect(appStore.showError).toHaveBeenCalledWith('market.payouts.errors.OWNER_PAYOUT_DECISION_CONFLICT')
    expect(w.get('[data-testid=request-status]').text()).toBe('market.payouts.statuses.rejected')
    expect(w.get('[data-testid=decision-by]').text()).toContain('admin@example.com')
    // …and answers late with the row still pending: dropped.
    old.resolve({ items: [request(5, { status: 'pending_approval' })], next_cursor: null })
    await flushPromises()
    expect(w.find('[data-testid=approve-5]').exists()).toBe(false)

    // No answer at all: said as unconfirmed, and read again.
    market.payoutRequests.mockResolvedValue({ items: [request(6, { status: 'pending_approval' })], next_cursor: null })
    await w.get('[data-testid=refresh]').trigger('click')
    await flushPromises()
    market.decidePayout.mockRejectedValueOnce({ status: 0, code: 'NETWORK', message: 'Network error' })
    const reads = market.payoutRequests.mock.calls.length
    await w.get('[data-testid=reject-6]').trigger('click')
    expect(w.get('[data-testid=confirm]').text()).toContain('market.payouts.rejectBody')
    await w.get('[data-testid=confirm-yes]').trigger('click')
    await flushPromises()
    expect(market.decidePayout).toHaveBeenLastCalledWith(6, 'rejected')
    expect(appStore.showError).toHaveBeenLastCalledWith('market.payouts.decisionUnconfirmed')
    expect(market.payoutRequests.mock.calls.length).toBeGreaterThan(reads)
  })

  it('the same decision again is said as already done; an unknown pending count shows "—", never 0', async () => {
    market.payoutRequests.mockImplementation((p: { status?: string }) =>
      p.status === 'pending_approval' ? Promise.reject({ status: 500, message: 'x' }) : Promise.resolve({ items: [request(5, { status: 'pending_approval' })], next_cursor: null })
    )
    const w = await mountView()
    expect(w.get('[data-testid=pending-count]').text()).toContain('"n":"—"')
    market.decidePayout.mockResolvedValue({ ...request(5, { status: 'paid', approval_decision: 'approved' }), replayed: true })
    await w.get('[data-testid=approve-5]').trigger('click')
    await w.get('[data-testid=confirm-yes]').trigger('click')
    await flushPromises()
    expect(appStore.showInfo).toHaveBeenCalledWith('market.payouts.decidedBefore:{"id":5}')
    // An answer about another request, or without this decision, confirms nothing.
    for (const bad of [{ ...request(9, { approval_decision: 'approved' }), replayed: false }, { ...request(5, { approval_decision: null }), replayed: false }]) {
      market.decidePayout.mockResolvedValueOnce(bad)
      await w.get('[data-testid=approve-5]').trigger('click')
      await w.get('[data-testid=confirm-yes]').trigger('click')
      await flushPromises()
      expect(appStore.showError).toHaveBeenLastCalledWith('market.payouts.decisionUnconfirmed')
    }
    expect(appStore.showSuccess).not.toHaveBeenCalled()
  })

  it('the pending count is site-wide: opening it clears the owner filter', async () => {
    const w = await mountView()
    await w.get('[data-testid=owner-filter-input]').setValue('7')
    await w.get('[data-testid=requests-filter]').trigger('submit')
    await flushPromises()
    await w.get('[data-testid=pending-count]').trigger('click')
    await flushPromises()
    expect(market.payoutRequests).toHaveBeenLastCalledWith({ ownerUserId: undefined, status: 'pending_approval', cursor: null, limit: 50 })
  })
})
