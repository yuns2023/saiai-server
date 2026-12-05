import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { i18n, intlLocale } from '@/i18n'
import type { PayoutConfig, PayoutDestination, PayoutRequest } from '@/api/payouts'
import { whenWithRelative } from '@/lib/format'

const payouts = vi.hoisted(() => ({
  config: vi.fn(),
  destinations: vi.fn(),
  setDestination: vi.fn(),
  revokeDestination: vi.fn(),
  list: vi.fn(),
  create: vi.fn(),
  cancel: vi.fn()
}))
vi.mock('@/api/payouts', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api/payouts')>()
  return { ...actual, payoutsApi: payouts }
})

import HostedPayouts from '../HostedPayouts.vue'
import { useHostedStore } from '@/stores/hosted'

const UUID_RE = /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/i
const TX = `0x${'ab'.repeat(32)}`
const SIG = '5'.repeat(88)

function cfg(over: Partial<PayoutConfig> = {}): PayoutConfig {
  // Not the code defaults: the page must show what the server sends.
  return { requests_open: true, min_usd: '12.50', max_usd: '150.00', daily_cap_usd: '275.00', networks: ['arbitrum-one', 'solana-mainnet'], assets: ['USDC', 'USDT'], ...over }
}

function dest(over: Partial<PayoutDestination> = {}): PayoutDestination {
  return {
    id: 1,
    network: 'arbitrum-one',
    asset: 'USDC',
    address: '0x52908400098527886E0F7030069857D2E4169EE7',
    token_account: null,
    created_at: '2026-12-01T00:00:00Z',
    usable_at: '2026-12-02T00:00:00Z',
    usable: true,
    ...over
  }
}

function req(over: Partial<PayoutRequest> = {}): PayoutRequest {
  return {
    id: 7,
    request_id: '11111111-2222-4333-8444-555555555555',
    network: 'arbitrum-one',
    asset: 'USDC',
    address: '0x52908400098527886E0F7030069857D2E4169EE7',
    amount: '40.00',
    status: 'queued',
    final_tx_id: null,
    created_at: '2026-12-05T01:00:00Z',
    updated_at: '2026-12-05T01:00:00Z',
    paid_at: null,
    refunded_at: null,
    cancelled_at: null,
    replayed: false,
    ...over
  }
}

function deferred<T>() {
  let resolve!: (v: T) => void
  let reject!: (e: unknown) => void
  const promise = new Promise<T>((res, rej) => {
    resolve = res
    reject = rej
  })
  return { promise, resolve, reject }
}

function setup(opts: { config?: PayoutConfig; dests?: PayoutDestination[]; requests?: PayoutRequest[] } = {}) {
  payouts.config.mockResolvedValue(opts.config ?? cfg())
  payouts.destinations.mockResolvedValue({ items: opts.dests ?? [dest()], as_of: '2026-12-05T02:00:00Z' })
  payouts.list.mockResolvedValue({ items: opts.requests ?? [], next_cursor: null })
}

async function mountIt(available: string | null = '120.456', locale: 'zh' | 'en' = 'zh') {
  i18n.global.locale.value = locale
  const w = mount(HostedPayouts, { props: { available }, global: { plugins: [i18n] }, attachTo: document.body })
  await flushPromises()
  return w
}

function input(w: ReturnType<typeof mount>, id: string): HTMLInputElement {
  return w.get(`[data-testid=${id}]`).element as HTMLInputElement
}

/** The confirm button of the open <dialog> whose text contains `title`. */
async function confirmDialog(title: string) {
  const dialog = [...document.querySelectorAll('dialog')].find((d) => d.open && d.textContent?.includes(title))
  if (!dialog) throw new Error(`no open dialog "${title}"`)
  const buttons = dialog.querySelectorAll('button')
  ;(buttons[buttons.length - 1] as HTMLButtonElement).click()
  await flushPromises()
}

enableAutoUnmount(afterEach)

describe('HostedPayouts (提现到钱包)', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    for (const f of Object.values(payouts)) f.mockReset()
    HTMLDialogElement.prototype.showModal ??= function (this: HTMLDialogElement) {
      this.open = true
    }
    HTMLDialogElement.prototype.close ??= function (this: HTMLDialogElement) {
      this.open = false
    }
  })
  afterEach(() => {
    i18n.global.locale.value = 'zh'
  })

  it('not open yet: a notice instead of the form, the limits from the server, address setup still usable', async () => {
    setup({ config: cfg({ requests_open: false }), dests: [] })
    const w = await mountIt()
    expect(w.get('[data-testid=payouts-not-open]').text()).toContain('提现即将开放')
    expect(w.find('[data-testid=payouts-form]').exists()).toBe(false)
    const limits = w.get('[data-testid=payouts-limits]').text()
    expect(limits).toContain('$12.50')
    expect(limits).toContain('$150.00')
    expect(limits).toContain('$275.00')
    expect(limits).toContain('UTC')
    expect(w.get('[data-testid=payouts-addresses-empty]').text()).toContain('还没有设置收款地址')
    // The guide (numbered steps + the warning) is open while there is no address.
    expect(w.get('[data-testid=payouts-guide]').attributes('open')).toBeDefined()
    expect(w.get('[data-testid=payouts-guide-warning]').text()).toContain('助记词')
    expect((w.get('[data-testid=payouts-add-address]').element as HTMLButtonElement).disabled).toBe(false)
  })

  it('no address for the chosen network and coin: the form says so and cannot be sent', async () => {
    setup({ dests: [] })
    const w = await mountIt()
    expect(w.get('[data-testid=payouts-blocked]').text()).toContain('还没有 Arbitrum One USDC 的收款地址')
    expect((w.get('[data-testid=payouts-submit]').element as HTMLButtonElement).disabled).toBe(true)
  })

  it('a cooling address: shown with its usable-from time in local time; the form waits for it', async () => {
    const usableAt = new Date(Date.now() + 5 * 3600_000).toISOString()
    setup({ dests: [dest({ usable: false, usable_at: usableAt })] })
    const w = await mountIt()
    const local = whenWithRelative(usableAt, intlLocale(), i18n.global.t)
    expect(w.get('[data-testid=payouts-usable-from]').text()).toContain(local)
    expect(w.get('[data-testid=payouts-blocked]').text()).toContain(local)
    expect((w.get('[data-testid=payouts-submit]').element as HTMLButtonElement).disabled).toBe(true)
  })

  it('Solana without a token account: the server reason is explained for that coin; one snapshot is sent; everything is read again', async () => {
    setup({ dests: [] })
    const w = await mountIt()
    const hosted = useHostedStore()
    payouts.setDestination.mockRejectedValue({ status: 400, reason: 'OWNER_PAYOUT_TOKEN_ACCOUNT_MISSING', message: 'x' })
    await w.get('[data-testid=payouts-add-address]').trigger('click')
    await w.get('[data-testid=payouts-address-network]').setValue('solana-mainnet')
    await w.get('[data-testid=payouts-address-asset]').setValue('USDT')
    expect(w.get('[data-testid=payouts-solana-note]').text()).toContain('USDT')
    await w.get('[data-testid=payouts-address-input]').setValue('  So1anaWa11etAddre55xxxxxxxxxxxxxxxxxxxxxxx  ')
    await w.get('[data-testid=payouts-password]').setValue('pw')
    await w.get('[data-testid=payouts-totp]').setValue(' 123456 ')
    const before = hosted.payoutSeq
    const reads = payouts.destinations.mock.calls.length
    await confirmDialog('设置收款地址')
    expect(payouts.setDestination).toHaveBeenCalledTimes(1)
    expect(payouts.setDestination).toHaveBeenCalledWith({
      network: 'solana-mainnet',
      asset: 'USDT',
      address: 'So1anaWa11etAddre55xxxxxxxxxxxxxxxxxxxxxxx',
      password: 'pw',
      totp_code: '123456'
    })
    const err = w.get('[data-testid=payouts-address-error]').text()
    expect(err).toContain('这个 Solana 地址还没有 USDT 的代币账户')
    expect(err).toContain('改用 Arbitrum')
    // Error outcome too: the write is counted and the views are read again.
    expect(hosted.payoutSeq).toBe(before + 1)
    expect(payouts.destinations.mock.calls.length).toBe(reads + 1)
    expect(hosted.payoutBusy).toBeNull()
  })

  it('saving an address shows the usable-from time the server answered', async () => {
    setup({ dests: [] })
    const w = await mountIt()
    const usableAt = new Date(Date.now() + 24 * 3600_000).toISOString()
    payouts.setDestination.mockResolvedValue(dest({ usable: false, usable_at: usableAt }))
    const notify = vi.spyOn((await import('@/stores/app')).useAppStore(), 'notify')
    await w.get('[data-testid=payouts-add-address]').trigger('click')
    await w.get('[data-testid=payouts-address-input]').setValue('0x52908400098527886E0F7030069857D2E4169EE7')
    await w.get('[data-testid=payouts-password]').setValue('pw')
    await confirmDialog('设置收款地址')
    expect(notify).toHaveBeenCalledWith('ok', expect.stringContaining(whenWithRelative(usableAt, intlLocale(), i18n.global.t)))
  })

  it('提取全部: min(available, max single) floored to cents; below the minimum it is disabled and says why', async () => {
    setup()
    let w = await mountIt('250.129')
    await w.get('[data-testid=payouts-all]').trigger('click')
    expect(input(w, 'payouts-amount').value).toBe('150.00')
    w.unmount()
    w = await mountIt('37.019')
    await w.get('[data-testid=payouts-all]').trigger('click')
    expect(input(w, 'payouts-amount').value).toBe('37.01')
    w.unmount()
    w = await mountIt('12.499')
    expect((w.get('[data-testid=payouts-all]').element as HTMLButtonElement).disabled).toBe(true)
    expect(w.get('[data-testid=payouts-all-below-min]').text()).toContain('$12.49')
    expect(w.get('[data-testid=payouts-all-below-min]').text()).toContain('$12.50')
  })

  it('more than 2 decimals is refused, never rounded; nothing is sent', async () => {
    setup()
    const w = await mountIt()
    await w.get('[data-testid=payouts-amount]').setValue('20.555')
    await w.get('[data-testid=payouts-form]').trigger('submit')
    await flushPromises()
    expect(w.get('[data-testid=payouts-form-error]').text()).toContain('最多两位小数')
    expect(payouts.create).not.toHaveBeenCalled()
  })

  it('a request: confirm shows the exact amount and address; one UUID per submission; every view and the summary are read again', async () => {
    setup()
    const w = await mountIt()
    const hosted = useHostedStore()
    payouts.create.mockResolvedValue(req({ amount: '20.50' }))
    await w.get('[data-testid=payouts-amount]').setValue('20.5')
    await w.get('[data-testid=payouts-form]').trigger('submit')
    await flushPromises()
    const body = [...document.querySelectorAll('dialog')].find((d) => d.open)?.textContent ?? ''
    expect(body).toContain('$20.50')
    expect(body).toContain('0x52908400098527886E0F7030069857D2E4169EE7')
    const counts = [payouts.config, payouts.destinations, payouts.list].map((f) => f.mock.calls.length)
    payouts.list.mockResolvedValue({ items: [req({ amount: '20.50' })], next_cursor: null })
    await confirmDialog('确认提现')
    expect(payouts.create).toHaveBeenCalledTimes(1)
    const sent = payouts.create.mock.calls[0][0]
    expect(sent).toMatchObject({ network: 'arbitrum-one', asset: 'USDC', amount: '20.5' })
    expect(sent.request_id).toMatch(UUID_RE)
    expect([payouts.config, payouts.destinations, payouts.list].map((f) => f.mock.calls.length)).toEqual(counts.map((n) => n + 1))
    expect(hosted.pendingPayout).toBeNull()
    // The new request is open: the form gives way to it.
    expect(w.find('[data-testid=payouts-form]').exists()).toBe(false)
    expect(w.get('[data-testid=payouts-open-status]').text()).toBe('排队中')
  })

  it('a lost answer keeps the submission: the retry reuses the same id and payload, a double click sends once', async () => {
    setup()
    const w = await mountIt()
    const hosted = useHostedStore()
    payouts.create.mockRejectedValueOnce({ status: 0, code: 'NETWORK', message: 'network' })
    await w.get('[data-testid=payouts-amount]').setValue('30')
    await w.get('[data-testid=payouts-form]').trigger('submit')
    await flushPromises()
    await confirmDialog('确认提现')
    const first = payouts.create.mock.calls[0][0]
    expect(hosted.pendingPayout).toEqual({ requestId: first.request_id, network: 'arbitrum-one', asset: 'USDC', amount: '30' })
    expect(w.get('[data-testid=payouts-pending]').text()).toContain('$30.00')
    const gate = deferred<PayoutRequest>()
    payouts.create.mockReturnValueOnce(gate.promise)
    const retry = w.get('[data-testid=payouts-retry]')
    await retry.trigger('click')
    await retry.trigger('click')
    expect(payouts.create).toHaveBeenCalledTimes(2)
    expect(payouts.create.mock.calls[1][0]).toEqual(first)
    gate.resolve(req({ request_id: first.request_id, amount: '30.00', replayed: true }))
    await flushPromises()
    expect(hosted.pendingPayout).toBeNull()
  })

  it('a definite refusal ends the submission (no retry with that id); the server reason is shown', async () => {
    setup()
    const w = await mountIt()
    const hosted = useHostedStore()
    payouts.create.mockRejectedValue({ status: 409, reason: 'OWNER_PAYOUT_DAILY_CAP', message: 'x' })
    await w.get('[data-testid=payouts-amount]').setValue('30')
    await w.get('[data-testid=payouts-form]').trigger('submit')
    await flushPromises()
    await confirmDialog('确认提现')
    expect(hosted.pendingPayout).toBeNull()
    const text = w.get('[data-testid=payouts-form-error]').text()
    expect(text).toContain('全站提现额度已用完')
    expect(text).toContain('下一个 UTC 日')
  })

  it('the endpoint still closed (403 OWNER_PAYOUT_NOT_AVAILABLE) is a definite answer', async () => {
    setup()
    const w = await mountIt()
    payouts.create.mockRejectedValue({ status: 403, reason: 'OWNER_PAYOUT_NOT_AVAILABLE', message: 'x' })
    await w.get('[data-testid=payouts-amount]').setValue('30')
    await w.get('[data-testid=payouts-form]').trigger('submit')
    await flushPromises()
    await confirmDialog('确认提现')
    expect(useHostedStore().pendingPayout).toBeNull()
    expect(w.get('[data-testid=payouts-form-error]').text()).toContain('提现还没有开放')
  })

  it('an open queued request replaces the form and can be cancelled; processing cannot', async () => {
    setup({ requests: [req()] })
    const w = await mountIt()
    expect(w.find('[data-testid=payouts-form]').exists()).toBe(false)
    expect(w.get('[data-testid=payouts-open]').text()).toContain('同一时间只能有一笔提现')
    expect(w.get('[data-testid=payouts-open-amount]').text()).toBe('$40.00')
    payouts.cancel.mockResolvedValue(req({ status: 'cancelled' }))
    payouts.list.mockResolvedValue({ items: [req({ status: 'cancelled', cancelled_at: '2026-12-05T02:00:00Z' })], next_cursor: null })
    await w.get('[data-testid=payouts-cancel]').trigger('click')
    await confirmDialog('取消这笔提现')
    expect(payouts.cancel).toHaveBeenCalledWith(7)
    expect(w.find('[data-testid=payouts-open]').exists()).toBe(false)
    expect(w.get('[data-testid=payouts-row-returned]').text()).toContain('已退回可用收益')
    w.unmount()

    for (const status of ['reserved', 'signed', 'confirming']) {
      setup({ requests: [req({ status })] })
      const p = await mountIt()
      expect(p.get('[data-testid=payouts-open-status]').text()).toBe('处理中')
      expect(p.find('[data-testid=payouts-cancel]').exists()).toBe(false)
      p.unmount()
    }
    setup({ requests: [req({ status: 'review' })] })
    const r = await mountIt()
    expect(r.get('[data-testid=payouts-open-status]').text()).toBe('人工核对中')
    expect(r.find('[data-testid=payouts-cancel]').exists()).toBe(false)
  })

  it('paid: an explorer link per network; refunded: back in available', async () => {
    setup({
      requests: [
        req({ id: 3, status: 'paid', final_tx_id: TX, paid_at: '2026-12-05T03:00:00Z' }),
        req({ id: 2, status: 'paid', network: 'solana-mainnet', final_tx_id: SIG, paid_at: '2026-12-04T03:00:00Z' }),
        req({ id: 1, status: 'refunded', refunded_at: '2026-12-03T03:00:00Z' })
      ]
    })
    const w = await mountIt()
    const links = w.findAll('[data-testid=payouts-row-tx]').map((a) => a.attributes('href'))
    expect(links).toEqual([`https://arbiscan.io/tx/${TX}`, `https://solscan.io/tx/${SIG}`])
    expect(w.findAll('[data-testid=payouts-row-status]').map((s) => s.text())).toEqual(['已到账', '已到账', '已退回'])
    expect(w.get('[data-testid=payouts-row-returned]').text()).toContain('已退回可用收益')
    // Every request is final: the form is back.
    expect(w.find('[data-testid=payouts-form]').exists()).toBe(true)
  })

  it('a read sent before a write finished never replaces newer state nor clears the unknown marker', async () => {
    setup({ requests: [req()] })
    const w = await mountIt()
    const old = deferred<{ items: PayoutRequest[]; next_cursor: null }>()
    payouts.list.mockReturnValueOnce(old.promise)
    // A manual re-read is in flight…
    void (w.vm as unknown as { loadRequests: (more: boolean) => Promise<void> }).loadRequests(false)
    // …when a cancel ends without an answer: unknown until a read sent after it answers.
    payouts.cancel.mockRejectedValue({ status: 0, code: 'NETWORK', message: 'network' })
    const fresh = deferred<{ items: PayoutRequest[]; next_cursor: null }>()
    payouts.list.mockReturnValueOnce(fresh.promise)
    await w.get('[data-testid=payouts-cancel]').trigger('click')
    await confirmDialog('取消这笔提现')
    expect(w.find('[data-testid=payouts-requests-unknown]').text()).toContain('正在确认最新的提现状态')
    // The old read answers late (queued): dropped — still unknown.
    old.resolve({ items: [req()], next_cursor: null })
    await flushPromises()
    expect(w.find('[data-testid=payouts-requests-unknown]').exists()).toBe(true)
    expect(w.find('[data-testid=payouts-open]').exists()).toBe(false)
    // The read sent after the write: cancelled.
    fresh.resolve({ items: [req({ status: 'cancelled' })], next_cursor: null })
    await flushPromises()
    expect(w.find('[data-testid=payouts-requests-unknown]').exists()).toBe(false)
    expect(w.find('[data-testid=payouts-form]').exists()).toBe(true)
  })

  it('absent values are unknown ("—"), never 0; unknown limits or availability block the form', async () => {
    setup({ config: cfg({ min_usd: null, max_usd: null, daily_cap_usd: null }), dests: [dest({ usable: null })], requests: [req({ status: 'paid', amount: null })] })
    const w = await mountIt(null)
    expect(w.get('[data-testid=payouts-limits]').text()).toContain('—')
    expect(w.get('[data-testid=payouts-limits]').text()).not.toContain('$0')
    expect(w.get('[data-testid=payouts-history]').text()).toContain('—')
    expect(w.get('[data-testid=payouts-blocked]').text()).toContain('暂时无法确认这个收款地址是否可用')
    expect(w.get('[data-testid=payouts-form-hint]').text()).toContain('现在可用 —')
    expect((w.get('[data-testid=payouts-all]').element as HTMLButtonElement).disabled).toBe(true)
    expect((w.get('[data-testid=payouts-submit]').element as HTMLButtonElement).disabled).toBe(true)
  })

  it('a failed request list is unknown, not "no open request": no form', async () => {
    setup()
    payouts.list.mockRejectedValue({ status: 500, message: 'x' })
    const w = await mountIt()
    expect(w.find('[data-testid=payouts-form]').exists()).toBe(false)
    expect(w.get('[data-testid=payouts-requests-unknown]').text()).toContain('提现记录读取失败')
  })

  it('a server without payouts (404): the section is not shown', async () => {
    payouts.config.mockRejectedValue({ status: 404 })
    payouts.destinations.mockRejectedValue({ status: 404 })
    payouts.list.mockRejectedValue({ status: 404 })
    const w = await mountIt()
    expect(w.find('[data-testid=payouts]').exists()).toBe(false)
  })

  it('removing an address needs the password and re-reads the list', async () => {
    setup()
    const w = await mountIt()
    payouts.revokeDestination.mockResolvedValue(undefined)
    await w.get('[data-testid=payouts-remove-arbitrum-one-USDC]').trigger('click')
    expect(w.get('[data-testid=payouts-remove-body]').text()).toContain('0x52908400098527886E0F7030069857D2E4169EE7')
    await confirmDialog('删除收款地址')
    expect(payouts.revokeDestination).not.toHaveBeenCalled()
    expect(w.get('[data-testid=payouts-address-error]').text()).toContain('请输入登录密码')
    await w.get('[data-testid=payouts-password]').setValue('pw')
    payouts.destinations.mockResolvedValue({ items: [], as_of: '2026-12-05T02:00:00Z' })
    await confirmDialog('删除收款地址')
    expect(payouts.revokeDestination).toHaveBeenCalledWith({ network: 'arbitrum-one', asset: 'USDC', password: 'pw', totp_code: '' })
    expect(w.get('[data-testid=payouts-addresses-empty]').exists()).toBe(true)
  })

  it('English: no CJK in the section', async () => {
    setup({ requests: [req({ status: 'paid', final_tx_id: TX })] })
    const w = await mountIt('120', 'en')
    expect(w.get('[data-testid=payouts]').text()).not.toMatch(/[‘’“”　-〿㐀-鿿＀-￯]/)
    expect(w.get('[data-testid=payouts-guide]').text()).toContain('Phantom')
  })
})
