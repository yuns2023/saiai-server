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
// Two-step verification status (read when the address dialog opens): unknown by default (the code field stays).
const totp = vi.hoisted(() => ({ status: vi.fn() }))
vi.mock('@/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api')>()
  return { ...actual, totpApi: { ...actual.totpApi, status: totp.status } }
})

import HostedPayouts from '../HostedPayouts.vue'
import { useAuthStore } from '@/stores/auth'
import { useHostedStore } from '@/stores/hosted'
import { useAppStore } from '@/stores/app'
import type { PublicSettings } from '@/types'

const OWNER_ID = 7
const PENDING_KEY = `ccyou.payouts.pending.${OWNER_ID}`

const UUID_RE = /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/i
const TX = `0x${'ab'.repeat(32)}`
const SIG = '5'.repeat(88)

function cfg(over: Partial<PayoutConfig> = {}): PayoutConfig {
  // Not the code defaults: the page must show what the server sends.
  return { requests_open: true, min_usd: '12.50', networks: ['arbitrum-one', 'solana-mainnet'], assets: ['USDT'], ...over }
}

function dest(over: Partial<PayoutDestination> = {}): PayoutDestination {
  return {
    id: 1,
    network: 'arbitrum-one',
    asset: 'USDT',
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
    asset: 'USDT',
    address: '0x52908400098527886E0F7030069857D2E4169EE7',
    amount: '40.00',
    status: 'queued',
    can_cancel: null,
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
  useAuthStore().user = { id: OWNER_ID, username: 'o', email: 'o@example.com', role: 'user', balance: 0, concurrency: 1, status: 'active', allowed_groups: null, created_at: '', updated_at: '' }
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
    localStorage.clear()
    for (const f of Object.values(payouts)) f.mockReset()
    totp.status.mockReset()
    totp.status.mockRejectedValue({ status: 0, message: 'offline' })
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

  it('not open yet: a notice instead of the form, the minimum from the server, address setup still usable', async () => {
    setup({ config: cfg({ requests_open: false }), dests: [] })
    const w = await mountIt()
    expect(w.get('[data-testid=payouts-not-open]').text()).toContain('提现暂未开放')
    expect(w.find('[data-testid=payouts-form]').exists()).toBe(false)
    // The minimum and the fee in the lead (said once); no maximum and no daily limit anywhere.
    const lead = w.get('[data-testid=payouts-lead]').text()
    expect(lead).toContain('每笔最少 $12.50')
    expect(lead).toContain('手续费平台出')
    expect(w.find('[data-testid=payouts-limits]').exists()).toBe(false)
    expect(w.get('[data-testid=payouts-addresses-empty]').text()).toContain('还没有设置收款地址')
    // The guide (numbered steps + the warning) is open while there is no address.
    expect(w.get('[data-testid=payouts-guide]').attributes('open')).toBeDefined()
    expect(w.get('[data-testid=payouts-guide-warning]').text()).toContain('助记词')
    expect((w.get('[data-testid=payouts-add-address]').element as HTMLButtonElement).disabled).toBe(false)
  })

  it('no address for the chosen network and coin: the form says so and cannot be sent', async () => {
    setup({ dests: [] })
    const w = await mountIt()
    expect(w.get('[data-testid=payouts-blocked]').text()).toContain('还没有 Arbitrum One USDT 的收款地址')
    expect((w.get('[data-testid=payouts-submit]').element as HTMLButtonElement).disabled).toBe(true)
  })

  it('USDT only (config.assets = [USDT]): no coin selector, no USDC anywhere, the request carries USDT', async () => {
    setup({ dests: [dest({ id: 3 })] })
    const w = await mountIt()
    expect(w.find('[data-testid=payouts-asset]').exists()).toBe(false)
    expect(w.get('[data-testid=payouts-asset-fixed]').text()).toBe('USDT')
    expect(w.html()).not.toContain('USDC')
    payouts.create.mockResolvedValue(req({ id: 9, amount: '20.00' }))
    await w.get('[data-testid=payouts-amount]').setValue('20')
    await w.get('[data-testid=payouts-form]').trigger('submit')
    await confirmDialog('确认提现')
    expect(payouts.create).toHaveBeenCalledTimes(1)
    expect(payouts.create.mock.calls[0][0]).toMatchObject({ network: 'arbitrum-one', asset: 'USDT', amount: '20', destination_id: 3 })
  })

  it('Solana only (config.networks = [solana-mainnet]): no network selector, no Arbitrum anywhere, the request carries solana-mainnet', async () => {
    const SOL = 'So1anaWa11etAddre55xxxxxxxxxxxxxxxxxxxxxxx'
    setup({ config: cfg({ networks: ['solana-mainnet'] }), dests: [dest({ id: 3, network: 'solana-mainnet', address: SOL, token_account: 'ata' })] })
    const w = await mountIt()
    expect(w.find('[data-testid=payouts-network]').exists()).toBe(false)
    expect(w.get('[data-testid=payouts-network-fixed]').text()).toBe('Solana')
    expect(w.html()).not.toContain('Arbitrum')
    expect(w.html()).not.toContain('arbitrum')
    payouts.create.mockResolvedValue(req({ id: 9, network: 'solana-mainnet', address: SOL, amount: '20.00' }))
    await w.get('[data-testid=payouts-amount]').setValue('20')
    await w.get('[data-testid=payouts-form]').trigger('submit')
    await confirmDialog('确认提现')
    expect(payouts.create).toHaveBeenCalledTimes(1)
    expect(payouts.create.mock.calls[0][0]).toMatchObject({ network: 'solana-mainnet', asset: 'USDT', amount: '20', destination_id: 3 })
  })

  it('Solana only: the address dialog shows the network as a fixed label and sends solana-mainnet', async () => {
    setup({ config: cfg({ networks: ['solana-mainnet'] }), dests: [] })
    const w = await mountIt()
    payouts.setDestination.mockRejectedValue({ status: 400, reason: 'OWNER_PAYOUT_TOKEN_ACCOUNT_MISSING', message: 'x' })
    await w.get('[data-testid=payouts-add-address]').trigger('click')
    expect(w.find('[data-testid=payouts-address-network]').exists()).toBe(false)
    expect(w.get('[data-testid=payouts-address-network-fixed]').text()).toBe('Solana')
    expect(w.get('[data-testid=payouts-solana-note]').text()).not.toContain('Arbitrum')
    await w.get('[data-testid=payouts-address-input]').setValue('So1anaWa11etAddre55xxxxxxxxxxxxxxxxxxxxxxx')
    await w.get('[data-testid=payouts-password]').setValue('pw')
    await confirmDialog('设置收款地址')
    expect(payouts.setDestination).toHaveBeenCalledWith({ network: 'solana-mainnet', asset: 'USDT', address: 'So1anaWa11etAddre55xxxxxxxxxxxxxxxxxxxxxxx', password: 'pw', totp_code: '' })
  })

  it('Solana only: an existing Arbitrum address is listed, cannot be changed, can still be removed', async () => {
    const legacy = dest({ id: 6 })
    setup({ config: cfg({ networks: ['solana-mainnet'] }), dests: [legacy] })
    const w = await mountIt()
    expect(w.get('[data-testid=payouts-address-arbitrum-one-USDT]').text()).toContain(legacy.address)
    expect((w.get('[data-testid=payouts-change-arbitrum-one-USDT]').element as HTMLButtonElement).disabled).toBe(true)
    await w.get('[data-testid=payouts-change-arbitrum-one-USDT]').trigger('click')
    expect(payouts.setDestination).not.toHaveBeenCalled()
    // The form is for Solana: it has no Solana address yet.
    expect(w.get('[data-testid=payouts-blocked]').text()).toContain('还没有 Solana USDT 的收款地址')
    payouts.revokeDestination.mockResolvedValue({ ...legacy, revoked_at: '2026-12-06T00:00:00Z' })
    await w.get('[data-testid=payouts-remove-arbitrum-one-USDT]').trigger('click')
    expect(w.get('[data-testid=payouts-remove-body]').text()).toContain('已不再支持提现')
    await w.get('[data-testid=payouts-password]').setValue('pw')
    await confirmDialog('删除收款地址')
    expect(payouts.revokeDestination).toHaveBeenCalledWith({ network: 'arbitrum-one', asset: 'USDT', destination_id: 6, password: 'pw', totp_code: '' })
  })

  it('the config drops the network of an open "set address" dialog: the dialog closes and nothing is sent', async () => {
    setup({ dests: [] })
    const w = await mountIt()
    const hosted = useHostedStore()
    await w.get('[data-testid=payouts-add-address]').trigger('click')
    expect((w.get('[data-testid=payouts-address-network]').element as HTMLSelectElement).value).toBe('arbitrum-one')
    await w.get('[data-testid=payouts-address-input]').setValue('0x52908400098527886E0F7030069857D2E4169EE7')
    payouts.config.mockResolvedValue(cfg({ networks: ['solana-mainnet'] }))
    hosted.notePayoutWritten()
    await flushPromises()
    expect([...document.querySelectorAll('dialog')].some((d) => d.open)).toBe(false)
    expect(payouts.setDestination).not.toHaveBeenCalled()
    // Opened again: Solana, empty address.
    await w.get('[data-testid=payouts-add-address]').trigger('click')
    expect(w.get('[data-testid=payouts-address-network-fixed]').text()).toBe('Solana')
    expect(input(w, 'payouts-address-input').value).toBe('')
  })

  it('a failed config refresh: no new address can be set on the older list', async () => {
    setup({ dests: [] })
    const w = await mountIt()
    const hosted = useHostedStore()
    payouts.config.mockRejectedValue({ status: 500, message: 'x' })
    hosted.notePayoutWritten()
    await flushPromises()
    expect(w.get('[data-testid=payouts-config-error]').exists()).toBe(true)
    expect((w.get('[data-testid=payouts-add-address]').element as HTMLButtonElement).disabled).toBe(true)
    await w.get('[data-testid=payouts-add-address]').trigger('click')
    expect([...document.querySelectorAll('dialog')].some((d) => d.open)).toBe(false)
    expect(payouts.setDestination).not.toHaveBeenCalled()
  })

  it('the config cannot be read: removing an address uses the plain text, never "no longer supported"', async () => {
    setup({ dests: [dest({ id: 4, network: 'solana-mainnet', address: 'So1anaWa11etAddre55xxxxxxxxxxxxxxxxxxxxxxx', token_account: 'ata' })] })
    payouts.config.mockRejectedValue({ status: 500, message: 'x' })
    const w = await mountIt()
    expect(w.get('[data-testid=payouts-config-error]').exists()).toBe(true)
    await w.get('[data-testid=payouts-remove-solana-mainnet-USDT]').trigger('click')
    const body = w.get('[data-testid=payouts-remove-body]').text()
    expect(body).toContain('之后要提现到这个网络和币种，需要重新设置并重新冷却')
    expect(body).not.toContain('已不再支持提现')
  })

  it('before the config answers: no built-in network or coin is shown or offered', async () => {
    const later = deferred<PayoutConfig>()
    setup({ dests: [] })
    payouts.config.mockReturnValueOnce(later.promise)
    const w = await mountIt()
    expect(w.find('[data-testid=payouts-network]').exists()).toBe(false)
    expect(w.find('[data-testid=payouts-network-fixed]').exists()).toBe(false)
    expect((w.get('[data-testid=payouts-add-address]').element as HTMLButtonElement).disabled).toBe(true)
    later.resolve(cfg({ networks: ['solana-mainnet'] }))
    await flushPromises()
    expect(w.get('[data-testid=payouts-network-fixed]').text()).toBe('Solana')
  })

  it('the coin stops being offered before the submission is recorded: refused under the lock, no record, no POST', async () => {
    setup({ dests: [dest({ id: 3 })] })
    const w = await mountIt()
    const hosted = useHostedStore()
    const real = hosted.beginPayout
    let result: Awaited<ReturnType<typeof real>> | null = null
    vi.spyOn(hosted, 'beginPayout').mockImplementation(async (make, check) => {
      // The config is read again (after another write) and now offers another coin only, before the lock check.
      payouts.config.mockResolvedValue(cfg({ assets: ['DAI'] }))
      hosted.notePayoutWritten()
      await flushPromises()
      result = await real(make, check)
      return result
    })
    await w.get('[data-testid=payouts-amount]').setValue('20')
    await w.get('[data-testid=payouts-form]').trigger('submit')
    await confirmDialog('确认提现')
    await flushPromises()
    expect(result).toMatchObject({ result: 'invalid', record: null })
    expect(payouts.create).not.toHaveBeenCalled()
    expect(hosted.pendingPayout).toBeNull()
    expect(localStorage.getItem(PENDING_KEY)).toBeNull()
    expect(w.get('[data-testid=payouts-form-error]').text()).not.toBe('')
  })

  it('a coin list of several: the selector offers exactly the server list, in its order', async () => {
    setup({ config: cfg({ assets: ['USDT', 'USDC'] }) })
    const w = await mountIt()
    const options = w.get('[data-testid=payouts-asset]').findAll('option').map((o) => o.text())
    expect(options).toEqual(['USDT', 'USDC'])
    expect((w.get('[data-testid=payouts-asset]').element as HTMLSelectElement).value).toBe('USDT')
  })

  it('an existing address of a coin no longer offered (USDC): listed, cannot be changed, can still be removed', async () => {
    const legacy = dest({ id: 6, asset: 'USDC' })
    setup({ dests: [legacy] })
    const w = await mountIt()
    expect(w.get('[data-testid=payouts-address-arbitrum-one-USDC]').text()).toContain(legacy.address)
    expect((w.get('[data-testid=payouts-change-arbitrum-one-USDC]').element as HTMLButtonElement).disabled).toBe(true)
    await w.get('[data-testid=payouts-change-arbitrum-one-USDC]').trigger('click')
    expect(payouts.setDestination).not.toHaveBeenCalled()
    // The form is for USDT: it has no USDT address yet.
    expect(w.get('[data-testid=payouts-blocked]').text()).toContain('还没有 Arbitrum One USDT 的收款地址')
    payouts.revokeDestination.mockResolvedValue({ ...legacy, revoked_at: '2026-12-06T00:00:00Z' })
    await w.get('[data-testid=payouts-remove-arbitrum-one-USDC]').trigger('click')
    await w.get('[data-testid=payouts-password]').setValue('pw')
    await confirmDialog('删除收款地址')
    expect(payouts.revokeDestination).toHaveBeenCalledWith({ network: 'arbitrum-one', asset: 'USDC', destination_id: 6, password: 'pw', totp_code: '' })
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

  it('an address change refused because the account may not withdraw ends with the admin contact', async () => {
    setup({ dests: [] })
    const w = await mountIt()
    payouts.setDestination.mockRejectedValue({ status: 403, reason: 'OWNER_PAYOUT_OWNER_DISABLED', message: 'x' })
    await w.get('[data-testid=payouts-add-address]').trigger('click')
    await w.get('[data-testid=payouts-address-network]').setValue('solana-mainnet')
    await w.get('[data-testid=payouts-address-input]').setValue('So1anaWa11etAddre55xxxxxxxxxxxxxxxxxxxxxxx')
    await w.get('[data-testid=payouts-password]').setValue('pw')
    await confirmDialog('设置收款地址')
    expect(w.get('[data-testid=payouts-address-error]').text()).toBe('你的账户暂时不能提现。请联系站点管理员。')
  })

  it('no password yet: points at Forgot password only where the site offers it, else at an administrator', async () => {
    for (const [reset, want] of [
      [true, '你的账户还没有登录密码（用第三方登录注册的账户没有）。请先在登录页用「忘记密码」设置一个密码。'],
      [false, '你的账户还没有登录密码（用第三方登录注册的账户没有），本站也没有开启自助找回密码。请联系站点管理员。']
    ] as const) {
      setup({ dests: [] })
      const w = await mountIt()
      useAppStore().settings = { password_reset_enabled: reset } as PublicSettings
      payouts.setDestination.mockRejectedValue({ status: 400, reason: 'OWNER_PAYOUT_PASSWORD_NOT_SET', message: 'x' })
      await w.get('[data-testid=payouts-add-address]').trigger('click')
      await w.get('[data-testid=payouts-address-network]').setValue('solana-mainnet')
      await w.get('[data-testid=payouts-address-input]').setValue('So1anaWa11etAddre55xxxxxxxxxxxxxxxxxxxxxxx')
      await w.get('[data-testid=payouts-password]').setValue('pw')
      await confirmDialog('设置收款地址')
      expect(w.get('[data-testid=payouts-address-error]').text(), String(reset)).toBe(want)
      w.unmount()
    }
  })

  it('Solana without a token account: the server reason is explained for that coin; one snapshot is sent; everything is read again', async () => {
    setup({ dests: [] })
    const w = await mountIt()
    const hosted = useHostedStore()
    payouts.setDestination.mockRejectedValue({ status: 400, reason: 'OWNER_PAYOUT_TOKEN_ACCOUNT_MISSING', message: 'x' })
    await w.get('[data-testid=payouts-add-address]').trigger('click')
    await w.get('[data-testid=payouts-address-network]').setValue('solana-mainnet')
    // One coin offered: a fixed label, no selector.
    expect(w.find('[data-testid=payouts-address-asset]').exists()).toBe(false)
    expect(w.get('[data-testid=payouts-address-asset-fixed]').text()).toBe('USDT')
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
    expect(err).toContain('先在 Solana 上往这个地址收一笔 USDT')
    expect(err).not.toContain('Arbitrum')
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

  it('提取全部: available floored to cents (no maximum); below the minimum it is disabled and says why', async () => {
    setup()
    let w = await mountIt('250.129')
    await w.get('[data-testid=payouts-all]').trigger('click')
    expect(input(w, 'payouts-amount').value).toBe('250.12')
    w.unmount()
    w = await mountIt('1000000.009')
    await w.get('[data-testid=payouts-all]').trigger('click')
    expect(input(w, 'payouts-amount').value).toBe('1000000.00')
    w.unmount()
    w = await mountIt('37.019')
    await w.get('[data-testid=payouts-all]').trigger('click')
    expect(input(w, 'payouts-amount').value).toBe('37.01')
    w.unmount()
    // Under the minimum: one sentence instead of a form that cannot be sent (the address section stays).
    w = await mountIt('12.499')
    expect(w.find('[data-testid=payouts-form]').exists()).toBe(false)
    expect(w.get('[data-testid=payouts-all-below-min]').text()).toBe('可用收益满 $12.50 才能提现，现在是 $12.49。')
    expect(w.find('[data-testid=payouts-addresses]').exists()).toBe(true)
    w.unmount()
    // Exactly the minimum: the form.
    w = await mountIt('12.50')
    expect(w.find('[data-testid=payouts-all-below-min]').exists()).toBe(false)
    expect(w.find('[data-testid=payouts-form]').exists()).toBe(true)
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
    payouts.create.mockImplementation((b: { request_id: string }) => Promise.resolve(req({ request_id: b.request_id, amount: '20.50' })))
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
    expect(sent).toEqual({ request_id: expect.any(String), network: 'arbitrum-one', asset: 'USDT', amount: '20.5', destination_id: 1 })
    expect(sent.request_id).toMatch(UUID_RE)
    // Read again after the write (also when the record appeared and ended): at least once each.
    const after = [payouts.config, payouts.destinations, payouts.list].map((f) => f.mock.calls.length)
    after.forEach((n, i) => expect(n).toBeGreaterThan(counts[i]))
    expect(hosted.pendingPayout).toBeNull()
    expect(localStorage.getItem(PENDING_KEY)).toBeNull()
    // The new request is open: the form gives way to it.
    expect(w.find('[data-testid=payouts-form]').exists()).toBe(false)
    expect(w.get('[data-testid=payouts-open-status]').text()).toBe('排队中')
  })

  it('a lost answer is recorded across a reload; the retry (after a confirmation) reuses the same id and payload; a double click sends once', async () => {
    setup()
    let w = await mountIt()
    payouts.create.mockRejectedValueOnce({ status: 0, code: 'NETWORK', message: 'network' })
    await w.get('[data-testid=payouts-amount]').setValue('30')
    await w.get('[data-testid=payouts-form]').trigger('submit')
    await flushPromises()
    await confirmDialog('确认提现')
    const first = payouts.create.mock.calls[0][0]
    const stored = JSON.parse(localStorage.getItem(PENDING_KEY) ?? 'null')
    expect(stored).toMatchObject({ requestId: first.request_id, network: 'arbitrum-one', asset: 'USDT', amount: '30', destinationId: 1 })
    // A reload (new store, new mount): still there, and no form to start another one.
    w.unmount()
    setActivePinia(createPinia())
    w = await mountIt()
    expect(useHostedStore().pendingPayout?.requestId).toBe(first.request_id)
    expect(w.get('[data-testid=payouts-pending]').text()).toContain('$30.00')
    expect(w.find('[data-testid=payouts-form]').exists()).toBe(false)
    expect(w.find('[data-testid=payouts-discard]').exists()).toBe(false)
    const gate = deferred<PayoutRequest>()
    payouts.create.mockReturnValueOnce(gate.promise)
    await w.get('[data-testid=payouts-retry]').trigger('click')
    const dialog = [...document.querySelectorAll('dialog')].find((d) => d.open && d.textContent?.includes('按原样重试'))!
    const yes = [...dialog.querySelectorAll('button')].pop() as HTMLButtonElement
    yes.click()
    yes.click()
    await flushPromises()
    expect(payouts.create).toHaveBeenCalledTimes(2)
    expect(payouts.create.mock.calls[1][0]).toEqual(first)
    gate.resolve(req({ request_id: first.request_id, amount: '30.00', replayed: true }))
    await flushPromises()
    expect(useHostedStore().pendingPayout).toBeNull()
    expect(localStorage.getItem(PENDING_KEY)).toBeNull()
  })

  it('the recorded address was replaced (待核对): no retry with that id, a list without it clears nothing; only an explicit drop ends it', async () => {
    localStorage.setItem(PENDING_KEY, JSON.stringify({ requestId: '11111111-2222-4333-8444-555555555555', network: 'arbitrum-one', asset: 'USDT', amount: '30', destinationId: 1, address: '0xOLD' }))
    setup({ dests: [dest({ id: 2, address: '0xNEW' })], requests: [] })
    const w = await mountIt()
    expect(w.get('[data-testid=payouts-pending-address-changed]').text()).toContain('收款地址已变更，请先刷新提现记录确认上一笔是否已提交')
    expect(w.get('[data-testid=payouts-pending-address-changed]').text()).toContain('待核对')
    expect((w.get('[data-testid=payouts-retry]').element as HTMLButtonElement).disabled).toBe(true)
    // The list (page 1) does not have it: that proves nothing — the record stays.
    await w.get('[data-testid=payouts-pending-refresh]').trigger('click')
    await flushPromises()
    expect(useHostedStore().pendingPayout).not.toBeNull()
    expect(localStorage.getItem(PENDING_KEY)).not.toBeNull()
    // Explicit drop, after a confirmation.
    await w.get('[data-testid=payouts-pending-discard]').trigger('click')
    await confirmDialog('放弃这笔待定申请')
    expect(useHostedStore().pendingPayout).toBeNull()
    expect(localStorage.getItem(PENDING_KEY)).toBeNull()
    expect(payouts.create).not.toHaveBeenCalled()
    await flushPromises()
    expect(w.find('[data-testid=payouts-form]').exists()).toBe(true)
  })

  it('a record restored from another tab while its POST may be in flight: no clear, no retry until fresh reads; a later page shows it → settled', async () => {
    setup()
    const w = await mountIt()
    const rec = { requestId: '33333333-2222-4333-8444-555555555555', network: 'arbitrum-one', asset: 'USDT', amount: '30', destinationId: 1, address: '0x52908400098527886E0F7030069857D2E4169EE7' }
    const dests = deferred<{ items: PayoutDestination[]; as_of: string }>()
    const list = deferred<{ items: PayoutRequest[]; next_cursor: number | null }>()
    payouts.destinations.mockReturnValueOnce(dests.promise)
    payouts.list.mockReturnValueOnce(list.promise)
    const reads = [payouts.destinations.mock.calls.length, payouts.list.mock.calls.length]
    // Tab A records and sends; tab B (this one) hears about it.
    localStorage.setItem(PENDING_KEY, JSON.stringify(rec))
    window.dispatchEvent(new StorageEvent('storage', { key: PENDING_KEY }))
    await flushPromises()
    expect([payouts.destinations.mock.calls.length, payouts.list.mock.calls.length]).toEqual([reads[0] + 1, reads[1] + 1])
    expect(w.get('[data-testid=payouts-pending]').exists()).toBe(true)
    expect((w.get('[data-testid=payouts-retry]').element as HTMLButtonElement).disabled).toBe(true)
    // Page 1 answers without that id (A's POST not stored yet): nothing is cleared.
    dests.resolve({ items: [dest()], as_of: '2026-12-05T02:00:00Z' })
    list.resolve({ items: [req({ id: 5, request_id: 'other', status: 'paid' })], next_cursor: 5 })
    await flushPromises()
    expect(useHostedStore().pendingPayout?.requestId).toBe(rec.requestId)
    expect(localStorage.getItem(PENDING_KEY)).not.toBeNull()
    expect(payouts.create).not.toHaveBeenCalled()
    // Both fresh reads answered: a retry is now possible (same address).
    expect((w.get('[data-testid=payouts-retry]').element as HTMLButtonElement).disabled).toBe(false)
    // A later page has it: it was stored — settled without a retry.
    payouts.list.mockResolvedValueOnce({ items: [req({ id: 4, request_id: rec.requestId, status: 'queued' })], next_cursor: null })
    await w.get('[data-testid=payouts-more]').trigger('click')
    await flushPromises()
    expect(useHostedStore().pendingPayout).toBeNull()
  })

  it('the drop dialog is pinned to the record it was opened for: a different record closes it and is never dropped', async () => {
    const X = { requestId: '11111111-2222-4333-8444-555555555555', network: 'arbitrum-one', asset: 'USDT', amount: '30', destinationId: 1, address: '0xOLD' }
    const Y = { ...X, requestId: '66666666-2222-4333-8444-555555555555', amount: '12' }
    localStorage.setItem(PENDING_KEY, JSON.stringify(X))
    setup({ dests: [dest({ id: 2, address: '0xNEW' })] })
    const w = await mountIt()
    await w.get('[data-testid=payouts-pending-discard]').trigger('click')
    expect([...document.querySelectorAll('dialog')].some((d) => d.open && d.textContent?.includes('放弃这笔待定申请'))).toBe(true)
    localStorage.setItem(PENDING_KEY, JSON.stringify(Y))
    window.dispatchEvent(new StorageEvent('storage', { key: PENDING_KEY }))
    await flushPromises()
    expect([...document.querySelectorAll('dialog')].some((d) => d.open && d.textContent?.includes('放弃这笔待定申请'))).toBe(false)
    expect(JSON.parse(localStorage.getItem(PENDING_KEY) ?? 'null').requestId).toBe(Y.requestId)
  })

  it('settling compares and deletes: another tab\'s newer record is never removed', async () => {
    const X = { requestId: '11111111-2222-4333-8444-555555555555', network: 'arbitrum-one', asset: 'USDT', amount: '30', destinationId: 1, address: '0x1' }
    const Y = { ...X, requestId: '77777777-2222-4333-8444-555555555555' }
    const tab = useHostedStore(createPinia())
    localStorage.setItem(PENDING_KEY, JSON.stringify(X))
    tab.loadPendingPayout(OWNER_ID)
    localStorage.setItem(PENDING_KEY, JSON.stringify(Y))
    await tab.settlePendingPayout(X.requestId)
    expect(JSON.parse(localStorage.getItem(PENDING_KEY) ?? 'null').requestId).toBe(Y.requestId)
    expect(tab.pendingPayout?.requestId).toBe(Y.requestId)
    await tab.settlePendingPayout(Y.requestId)
    expect(localStorage.getItem(PENDING_KEY)).toBeNull()
  })

  it('a new payout is checked again once the lock is held: available dropped meanwhile → nothing recorded or sent', async () => {
    setup()
    const w = await mountIt('120')
    let release!: () => void
    const gate = new Promise<void>((r) => (release = r))
    Object.defineProperty(navigator, 'locks', { value: { request: async (_n: string, fn: () => unknown) => { await gate; return fn() } }, configurable: true })
    try {
      await w.get('[data-testid=payouts-amount]').setValue('100')
      await w.get('[data-testid=payouts-form]').trigger('submit')
      await flushPromises()
      await confirmDialog('确认提现')
      await w.setProps({ available: '40' })
      release()
      await flushPromises()
    } finally {
      Reflect.deleteProperty(navigator, 'locks')
    }
    expect(payouts.create).not.toHaveBeenCalled()
    expect(localStorage.getItem(PENDING_KEY)).toBeNull()
    expect(w.get('[data-testid=payouts-form-error]').text()).toContain('超过可用收益')
  })

  it('a retry whose network is no longer offered: not sent, the record kept, the reason shown', async () => {
    localStorage.setItem(PENDING_KEY, JSON.stringify({ requestId: '11111111-2222-4333-8444-555555555555', network: 'arbitrum-one', asset: 'USDT', amount: '30', destinationId: 1, address: '0x52908400098527886E0F7030069857D2E4169EE7' }))
    setup()
    const w = await mountIt()
    await w.get('[data-testid=payouts-retry]').trigger('click')
    payouts.config.mockResolvedValue(cfg({ networks: ['solana-mainnet'] }))
    await (w.vm as unknown as { loadConfig: () => Promise<void> }).loadConfig()
    await flushPromises()
    await confirmDialog('按同一笔重试')
    expect(payouts.create).not.toHaveBeenCalled()
    expect(useHostedStore().pendingPayout).not.toBeNull()
    expect(w.get('[data-testid=payouts-form-error]').text()).toContain('暂时读不到支持的网络和币种')
  })

  it('two tabs starting at the same moment: the per-user lock lets only one generate and record a request id', async () => {
    // A lock implementation that serialises callbacks per name, like navigator.locks.
    const chains = new Map<string, Promise<unknown>>()
    const request = vi.fn((name: string, fn: () => unknown) => {
      const run = (chains.get(name) ?? Promise.resolve()).then(() => fn())
      chains.set(name, run.catch(() => undefined))
      return run
    })
    Object.defineProperty(navigator, 'locks', { value: { request }, configurable: true })
    try {
      const make = (id: string) => () => ({ requestId: id, network: 'arbitrum-one', asset: 'USDT', amount: '30', destinationId: 1, address: '0x1' })
      const tabA = useHostedStore(createPinia())
      const tabB = useHostedStore(createPinia())
      tabA.loadPendingPayout(OWNER_ID)
      tabB.loadPendingPayout(OWNER_ID)
      const [a, b] = await Promise.all([
        tabA.beginPayout(make('44444444-2222-4333-8444-555555555555')),
        tabB.beginPayout(make('55555555-2222-4333-8444-555555555555'))
      ])
      expect(request).toHaveBeenCalledWith(`ccyou-payout-${OWNER_ID}`, expect.any(Function))
      expect([a.result, b.result]).toEqual(['started', 'pending'])
      expect(b.record?.requestId).toBe('44444444-2222-4333-8444-555555555555')
      expect(JSON.parse(localStorage.getItem(PENDING_KEY) ?? 'null').requestId).toBe('44444444-2222-4333-8444-555555555555')
    } finally {
      Reflect.deleteProperty(navigator, 'locks')
    }
  })

  it('a retry waits for a fresh address list and names the current address', async () => {
    localStorage.setItem(PENDING_KEY, JSON.stringify({ requestId: '11111111-2222-4333-8444-555555555555', network: 'arbitrum-one', asset: 'USDT', amount: '30', destinationId: 1, address: '0x52908400098527886E0F7030069857D2E4169EE7' }))
    setup()
    payouts.destinations.mockRejectedValue({ status: 500, message: 'x' })
    const w = await mountIt()
    expect((w.get('[data-testid=payouts-retry]').element as HTMLButtonElement).disabled).toBe(true)
    expect(w.get('[data-testid=payouts-pending-waiting]').text()).toContain('收款地址读取失败')
    payouts.destinations.mockResolvedValue({ items: [dest()], as_of: '2026-12-05T02:00:00Z' })
    await w.get('[data-testid=payouts-pending-waiting] button').trigger('click')
    await flushPromises()
    await flushPromises()
    expect((w.get('[data-testid=payouts-retry]').element as HTMLButtonElement).disabled).toBe(false)
    await w.get('[data-testid=payouts-retry]').trigger('click')
    const body = [...document.querySelectorAll('dialog')].find((d) => d.open)?.textContent ?? ''
    expect(body).toContain('0x52908400098527886E0F7030069857D2E4169EE7')
  })

  it('another tab recorded a payout: submitting restores it instead of creating a second; the storage event shows it', async () => {
    setup()
    const w = await mountIt()
    const other = { requestId: '22222222-2222-4333-8444-555555555555', network: 'arbitrum-one', asset: 'USDT', amount: '15', destinationId: 1, address: '0x52908400098527886E0F7030069857D2E4169EE7' }
    localStorage.setItem(PENDING_KEY, JSON.stringify(other))
    await w.get('[data-testid=payouts-amount]').setValue('30')
    await w.get('[data-testid=payouts-form]').trigger('submit')
    await flushPromises()
    expect([...document.querySelectorAll('dialog')].some((d) => d.open)).toBe(false)
    expect(w.get('[data-testid=payouts-pending]').text()).toContain('$15.00')
    expect(payouts.create).not.toHaveBeenCalled()
    // Settled in the other tab: the storage event clears it here.
    localStorage.removeItem(PENDING_KEY)
    window.dispatchEvent(new StorageEvent('storage', { key: PENDING_KEY }))
    await flushPromises()
    expect(w.find('[data-testid=payouts-pending]').exists()).toBe(false)
    localStorage.setItem(PENDING_KEY, JSON.stringify(other))
    window.dispatchEvent(new StorageEvent('storage', { key: PENDING_KEY }))
    await flushPromises()
    expect(w.find('[data-testid=payouts-pending]').exists()).toBe(true)
  })

  it('the final confirmation re-checks the amount against the latest available figure', async () => {
    setup()
    const w = await mountIt('120.456')
    await w.get('[data-testid=payouts-amount]').setValue('100')
    await w.get('[data-testid=payouts-form]').trigger('submit')
    await flushPromises()
    await w.setProps({ available: '50' })
    await confirmDialog('确认提现')
    expect(payouts.create).not.toHaveBeenCalled()
    expect(w.get('[data-testid=payouts-form-error]').text()).toContain('超过可用收益')
  })

  it('replacing an address: the new version shows at once; delete / change stay off until a fresh list read, also when it fails', async () => {
    setup()
    const w = await mountIt()
    const B = '0x8ba1f109551bD432803012645Ac136ddd64DBA72'
    payouts.setDestination.mockResolvedValue(dest({ id: 2, address: B, usable: false, usable_at: new Date(Date.now() + 86_400_000).toISOString() }))
    const later = deferred<{ items: PayoutDestination[]; as_of: string }>()
    payouts.destinations.mockReturnValueOnce(later.promise)
    await w.get('[data-testid=payouts-change-arbitrum-one-USDT]').trigger('click')
    await w.get('[data-testid=payouts-address-input]').setValue(B)
    await w.get('[data-testid=payouts-password]').setValue('pw')
    await confirmDialog('更换收款地址')
    expect(w.get('[data-testid=payouts-address-arbitrum-one-USDT]').text()).toContain(B)
    const remove = () => w.get('[data-testid=payouts-remove-arbitrum-one-USDT]').element as HTMLButtonElement
    const change = () => w.get('[data-testid=payouts-change-arbitrum-one-USDT]').element as HTMLButtonElement
    expect(remove().disabled).toBe(true)
    expect(change().disabled).toBe(true)
    later.reject({ status: 500, message: 'x' })
    await flushPromises()
    expect(remove().disabled).toBe(true)
    expect(change().disabled).toBe(true)
    expect(w.get('[data-testid=payouts-addresses-stale]').text()).toContain('收款地址需要重新读取')
    expect(w.get('[data-testid=payouts-addresses-error] button').exists()).toBe(true)
    await w.get('[data-testid=payouts-remove-arbitrum-one-USDT]').trigger('click')
    expect(payouts.revokeDestination).not.toHaveBeenCalled()
  })

  it('requests_open not sent: "status unknown", not "opening soon"; no networks sent: nothing offered', async () => {
    setup({ config: { ...cfg(), requests_open: null, networks: null, assets: null } })
    const w = await mountIt()
    expect(w.get('[data-testid=payouts-not-open]').text()).toContain('暂时无法确认提现是否已开放')
    expect(w.get('[data-testid=payouts-options-unknown]').exists()).toBe(true)
    expect((w.get('[data-testid=payouts-add-address]').element as HTMLButtonElement).disabled).toBe(true)
  })

  it('open, but no network / coin list: the form is blocked and nothing can be sent', async () => {
    setup({ config: { ...cfg(), networks: null } })
    const w = await mountIt()
    expect(w.get('[data-testid=payouts-blocked]').text()).toContain('暂时读不到支持的网络和币种')
    expect((w.get('[data-testid=payouts-submit]').element as HTMLButtonElement).disabled).toBe(true)
  })

  it('a paid request without paid_at shows "—"; a Solana address without a token account shows "—"', async () => {
    setup({ dests: [dest({ network: 'solana-mainnet', address: 'So1ana', token_account: null })], requests: [req({ status: 'paid', paid_at: null })] })
    const w = await mountIt()
    expect(w.get('[data-testid=payouts-row-final-at]').text()).toBe('—')
    expect(w.get('[data-testid=payouts-token-account]').text()).toContain('—')
  })

  it('a 2xx without a readable answer, or a 5xx with a known reason, keeps the submission', async () => {
    setup()
    const w = await mountIt()
    payouts.create.mockResolvedValueOnce(null)
    await w.get('[data-testid=payouts-amount]').setValue('30')
    await w.get('[data-testid=payouts-form]').trigger('submit')
    await flushPromises()
    await confirmDialog('确认提现')
    expect(useHostedStore().pendingPayout).not.toBeNull()
    payouts.create.mockRejectedValueOnce({ status: 503, reason: 'OWNER_PAYOUT_INSUFFICIENT', message: 'x' })
    await w.get('[data-testid=payouts-retry]').trigger('click')
    await confirmDialog('按同一笔重试')
    expect(useHostedStore().pendingPayout).not.toBeNull()
  })

  it('the request list shows the recorded request: it is settled without a retry', async () => {
    localStorage.setItem(PENDING_KEY, JSON.stringify({ requestId: '11111111-2222-4333-8444-555555555555', network: 'arbitrum-one', asset: 'USDT', amount: '40', destinationId: 1, address: '0x1' }))
    setup({ requests: [req()] })
    const w = await mountIt()
    expect(useHostedStore().pendingPayout).toBeNull()
    expect(localStorage.getItem(PENDING_KEY)).toBeNull()
    expect(w.find('[data-testid=payouts-open]').exists()).toBe(true)
  })

  it('an address replaced while the confirmation was open: nothing is sent', async () => {
    setup()
    const w = await mountIt()
    await w.get('[data-testid=payouts-amount]').setValue('30')
    await w.get('[data-testid=payouts-form]').trigger('submit')
    await flushPromises()
    payouts.destinations.mockResolvedValue({ items: [dest({ id: 5, address: '0xNEW' })], as_of: '2026-12-05T02:00:00Z' })
    await (w.vm as unknown as { loadDestinations: () => Promise<void> }).loadDestinations()
    await flushPromises()
    await confirmDialog('确认提现')
    expect(payouts.create).not.toHaveBeenCalled()
    expect(w.get('[data-testid=payouts-form-error]').text()).toContain('收款地址刚刚变了')
  })

  it('a storage that refuses the record: nothing is sent', async () => {
    setup()
    const w = await mountIt()
    const spy = vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => {
      throw new Error('full')
    })
    try {
      await w.get('[data-testid=payouts-amount]').setValue('30')
      await w.get('[data-testid=payouts-form]').trigger('submit')
      await flushPromises()
      await confirmDialog('确认提现')
    } finally {
      spy.mockRestore()
    }
    expect(payouts.create).not.toHaveBeenCalled()
    expect(w.get('[data-testid=payouts-form-error]').text()).toContain('没有发送')
  })

  it('a definite refusal ends the submission (no retry with that id); the server reason is shown', async () => {
    setup()
    const w = await mountIt()
    const hosted = useHostedStore()
    payouts.create.mockRejectedValue({ status: 409, reason: 'OWNER_PAYOUT_INSUFFICIENT', message: 'x' })
    await w.get('[data-testid=payouts-amount]').setValue('30')
    await w.get('[data-testid=payouts-form]').trigger('submit')
    await flushPromises()
    await confirmDialog('确认提现')
    expect(hosted.pendingPayout).toBeNull()
    const text = w.get('[data-testid=payouts-form-error]').text()
    expect(text).toContain('超过可用收益')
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

  it('closed after an unconfirmed attempt: the retry answered NOT_AVAILABLE keeps the record (the gate never read it)', async () => {
    setup()
    const w = await mountIt()
    payouts.create.mockResolvedValueOnce(null)
    await w.get('[data-testid=payouts-amount]').setValue('30')
    await w.get('[data-testid=payouts-form]').trigger('submit')
    await flushPromises()
    await confirmDialog('确认提现')
    const first = payouts.create.mock.calls[0][0]
    expect(useHostedStore().pendingPayout?.requestId).toBe(first.request_id)
    payouts.create.mockRejectedValueOnce({ status: 403, reason: 'OWNER_PAYOUT_NOT_AVAILABLE', message: 'x' })
    await w.get('[data-testid=payouts-retry]').trigger('click')
    await confirmDialog('按同一笔重试')
    expect(payouts.create).toHaveBeenCalledTimes(2)
    expect(payouts.create.mock.calls[1][0]).toEqual(first)
    expect(useHostedStore().pendingPayout?.requestId).toBe(first.request_id)
    expect(JSON.parse(localStorage.getItem(PENDING_KEY) ?? 'null')).toMatchObject({ requestId: first.request_id })
  })

  it('the cancel dialog offers 返回 and 取消提现 (never two "cancel" buttons); Esc does nothing while the cancel is out', async () => {
    setup({ requests: [req()] })
    const w = await mountIt()
    await w.get('[data-testid=payouts-cancel]').trigger('click')
    const d = [...document.querySelectorAll('dialog')].find((x) => x.open) as HTMLDialogElement
    expect(document.getElementById(d.getAttribute('aria-labelledby') ?? '')?.textContent).toBe('取消这笔提现？')
    expect(d.querySelector('[data-testid=confirm-dialog-dismiss]')?.textContent).toBe('返回')
    expect(d.querySelector('[data-testid=confirm-dialog-confirm]')?.textContent).toBe('取消提现')
    const later = deferred<PayoutRequest>()
    payouts.cancel.mockReturnValueOnce(later.promise)
    ;(d.querySelector('[data-testid=confirm-dialog-confirm]') as HTMLButtonElement).click()
    await flushPromises()
    d.dispatchEvent(new Event('cancel', { cancelable: true }))
    await flushPromises()
    expect(d.open).toBe(true)
    later.resolve(req({ status: 'cancelled' }))
    await flushPromises()
    expect(d.open).toBe(false)
    w.unmount()
    // English.
    setup({ requests: [req()] })
    const en = await mountIt('120.456', 'en')
    await en.get('[data-testid=payouts-cancel]').trigger('click')
    const e = [...document.querySelectorAll('dialog')].find((x) => x.open) as HTMLDialogElement
    expect(e.querySelector('[data-testid=confirm-dialog-dismiss]')?.textContent).toBe('Keep it')
    expect(e.querySelector('[data-testid=confirm-dialog-confirm]')?.textContent).toBe('Cancel withdrawal')
  })

  it('an open queued request replaces the form and can be cancelled; processing cannot', async () => {
    setup({ requests: [req()] })
    const w = await mountIt()
    expect(w.find('[data-testid=payouts-form]').exists()).toBe(false)
    expect(w.get('[data-testid=payouts-open]').text()).toContain('同时只能有一笔')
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

  it('absent values are unknown ("—"), never 0; an unknown minimum or availability blocks the form', async () => {
    setup({ config: cfg({ min_usd: null }), dests: [dest({ usable: null })], requests: [req({ status: 'paid', amount: null })] })
    const w = await mountIt(null)
    expect(w.get('[data-testid=payouts-lead]').text()).toContain('—')
    expect(w.get('[data-testid=payouts-lead]').text()).not.toContain('$0')
    expect(w.get('[data-testid=payouts-history]').text()).toContain('—')
    expect(w.get('[data-testid=payouts-blocked]').text()).toContain('暂时无法确认这个收款地址是否可用')
    expect(w.get('[data-testid=payouts-form-hint]').text()).toBe('可用 —。')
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

  it('an address save without an answer closes the dialog (no second Save), says "结果未知，正在核对…", then what the list shows', async () => {
    setup({ dests: [] })
    const w = await mountIt()
    const notify = vi.spyOn(useAppStore(), 'notify')
    payouts.setDestination.mockRejectedValue({ status: 0, code: 'NETWORK', message: 'network' })
    const later = deferred<{ items: PayoutDestination[]; as_of: string }>()
    await w.get('[data-testid=payouts-add-address]').trigger('click')
    await w.get('[data-testid=payouts-address-input]').setValue('0x52908400098527886E0F7030069857D2E4169EE7')
    await w.get('[data-testid=payouts-password]').setValue('pw')
    payouts.destinations.mockReturnValueOnce(later.promise)
    await confirmDialog('设置收款地址')
    expect([...document.querySelectorAll('dialog')].some((d) => d.open)).toBe(false)
    // Never "failed": the outcome is checked against the list read after the write.
    expect(notify).toHaveBeenCalledWith('info', '结果未知，正在核对…')
    expect(notify).not.toHaveBeenCalledWith('error', expect.anything())
    expect(w.get('[data-testid=payouts-address-check]').text()).toBe('结果未知，正在核对…')
    later.resolve({ items: [dest({ usable: false, usable_at: '2099-01-01T00:00:00Z' })], as_of: '2026-12-05T02:00:00Z' })
    await flushPromises()
    // The address is in the list: it was saved (with its cooling time), said as the real outcome.
    expect(w.get('[data-testid=payouts-address-check]').text()).toBe(`收款地址已保存，${whenWithRelative('2099-01-01T00:00:00Z', intlLocale(), i18n.global.t)} 起可用于提现。`)
    expect(w.find('[data-testid=payouts-address-check-refresh]').exists()).toBe(false)
    expect(w.find('[data-testid=payouts-addresses-unsure]').exists()).toBe(false)
    expect(payouts.setDestination).toHaveBeenCalledTimes(1)
  })

  it('an address save with a 5xx that the list does not show: "not in the list yet", a refresh, never a second Save', async () => {
    setup({ dests: [] })
    const w = await mountIt()
    payouts.setDestination.mockRejectedValueOnce({ status: 502, message: 'bad gateway' })
    await w.get('[data-testid=payouts-add-address]').trigger('click')
    await w.get('[data-testid=payouts-address-input]').setValue('0x52908400098527886E0F7030069857D2E4169EE7')
    await w.get('[data-testid=payouts-password]').setValue('pw')
    await confirmDialog('设置收款地址')
    expect(w.get('[data-testid=payouts-address-check]').text()).toBe('列表里还没有这个地址。刚才的请求可能还在处理：稍后刷新再看，确认没有再重新设置。 刷新收款地址')
    // The refresh re-reads; once the late write shows up, the line says it was saved.
    payouts.destinations.mockResolvedValueOnce({ items: [dest({ usable: false, usable_at: null })], as_of: 'x' })
    await w.get('[data-testid=payouts-address-check-refresh]').trigger('click')
    await flushPromises()
    expect(w.get('[data-testid=payouts-address-check]').text()).toBe('收款地址已保存，冷却期过后可用于提现。')
    expect(payouts.setDestination).toHaveBeenCalledTimes(1)
  })

  it('saving the current address again without an answer, read back as the same version: "unchanged", never "set it again"', async () => {
    setup({ dests: [dest({ id: 4 })] })
    const w = await mountIt()
    payouts.setDestination.mockRejectedValueOnce({ status: 502, message: 'bad gateway' })
    await w.get('[data-testid=payouts-add-address]').trigger('click')
    await w.get('[data-testid=payouts-address-input]').setValue('0x52908400098527886E0F7030069857D2E4169EE7')
    await w.get('[data-testid=payouts-password]').setValue('pw')
    await confirmDialog('收款地址')
    expect(w.get('[data-testid=payouts-address-check]').text()).toContain('这个地址还是列表里原来那一版，这次保存还没有生效。')
    expect(w.get('[data-testid=payouts-address-check]').text()).not.toContain('重新设置')
  })

  it('an address removal without an answer, while another tab set a new address: "replaced", re-read on every list', async () => {
    setup({ dests: [dest({ id: 4 })] })
    const w = await mountIt()
    payouts.revokeDestination.mockRejectedValueOnce({ status: 504, message: 'gateway timeout' })
    payouts.destinations.mockResolvedValueOnce({ items: [], as_of: 'x' })
    await w.get('[data-testid=payouts-remove-arbitrum-one-USDT]').trigger('click')
    await w.get('[data-testid=payouts-password]').setValue('pw')
    await confirmDialog('删除收款地址')
    expect(w.get('[data-testid=payouts-address-check]').text()).toBe('收款地址已删除。')
    // A later read shows a new address for that network and coin: the line follows it.
    payouts.destinations.mockResolvedValueOnce({ items: [dest({ id: 9, address: '0x1111111111111111111111111111111111111111' })], as_of: 'x' })
    await useHostedStore().notePayoutWritten()
    await flushPromises()
    expect(w.get('[data-testid=payouts-address-check]').text()).toContain('这个网络和币种已换成新的收款地址')
  })

  it('an address removal without an answer: removed, or still there (with a refresh), or the list unreadable', async () => {
    for (const [after, text] of [
      [{ items: [] as PayoutDestination[], as_of: 'x' }, '收款地址已删除。'],
      [{ items: [dest({ id: 4 })], as_of: 'x' }, '这个地址还在列表里。刚才的请求可能还在处理：稍后刷新再看，还在的话再删除。 刷新收款地址'],
      [null, '没有读到收款地址列表，结果仍未知。刷新列表核对后，再决定是否重新操作。 刷新收款地址']
    ] as const) {
      setup({ dests: [dest({ id: 4 })] })
      const w = await mountIt()
      payouts.revokeDestination.mockRejectedValueOnce({ status: 504, message: 'gateway timeout' })
      if (after) payouts.destinations.mockResolvedValueOnce(after)
      else payouts.destinations.mockRejectedValueOnce({ status: 503, message: 'x' })
      await w.get('[data-testid=payouts-remove-arbitrum-one-USDT]').trigger('click')
      await w.get('[data-testid=payouts-password]').setValue('pw')
      await confirmDialog('删除收款地址')
      expect(w.get('[data-testid=payouts-address-check]').text()).toBe(text)
      expect(payouts.revokeDestination).toHaveBeenCalledTimes(1)
      payouts.revokeDestination.mockReset()
      w.unmount()
    }
  })

  it('removing an address sends the version shown; a newer version on the server (DESTINATION_CHANGED) is reported and the list re-read', async () => {
    setup({ dests: [dest({ id: 4 })] })
    const w = await mountIt()
    payouts.revokeDestination.mockRejectedValueOnce({ status: 409, reason: 'OWNER_PAYOUT_DESTINATION_CHANGED', message: 'x' })
    const reads = payouts.destinations.mock.calls.length
    await w.get('[data-testid=payouts-remove-arbitrum-one-USDT]').trigger('click')
    await w.get('[data-testid=payouts-password]').setValue('pw')
    payouts.destinations.mockResolvedValue({ items: [dest({ id: 5, address: '0x8ba1f109551bD432803012645Ac136ddd64DBA72' })], as_of: '2026-12-05T03:00:00Z' })
    await confirmDialog('删除收款地址')
    expect(payouts.revokeDestination).toHaveBeenCalledWith({ network: 'arbitrum-one', asset: 'USDT', destination_id: 4, password: 'pw', totp_code: '' })
    expect(w.get('[data-testid=payouts-address-error]').text()).toContain('收款地址刚刚被修改')
    expect(payouts.destinations.mock.calls.length).toBeGreaterThan(reads)
    expect(w.get('[data-testid=payouts-address-arbitrum-one-USDT]').text()).toContain('0x8ba1f109551bD432803012645Ac136ddd64DBA72')
  })

  it('a request waiting beyond the queue: a neutral 处理中 that can still be cancelled; nothing names a limit or a review', async () => {
    setup({ requests: [req({ status: 'processing', can_cancel: true, amount: '250.00' })] })
    const w = await mountIt('500')
    expect(w.get('[data-testid=payouts-open-status]').text()).toBe('处理中')
    expect(w.get('[data-testid=payouts-open-hint]').text()).toBe('正在处理，开始转账前还可以取消。')
    expect(w.find('[data-testid=payouts-cancel]').exists()).toBe(true)
    // Cancelled from there: the answer and every view are read again.
    payouts.cancel.mockResolvedValue(req({ status: 'cancelled', amount: '250.00', can_cancel: false }))
    payouts.list.mockResolvedValue({ items: [req({ status: 'cancelled', amount: '250.00', can_cancel: false, cancelled_at: '2026-12-05T02:00:00Z' })], next_cursor: null })
    const reads = [payouts.config, payouts.destinations, payouts.list].map((f) => f.mock.calls.length)
    await w.get('[data-testid=payouts-cancel]').trigger('click')
    await confirmDialog('取消这笔提现')
    expect(payouts.cancel).toHaveBeenCalledWith(7)
    ;[payouts.config, payouts.destinations, payouts.list].forEach((f, i) => expect(f.mock.calls.length).toBeGreaterThan(reads[i]))
    expect(w.find('[data-testid=payouts-open]').exists()).toBe(false)
    w.unmount()
    // Once the transfer starts the server says no more cancel.
    setActivePinia(createPinia())
    setup({ requests: [req({ status: 'processing', can_cancel: false })] })
    const p = await mountIt()
    expect(p.get('[data-testid=payouts-open-hint]').text()).toBe('正在处理，已经不能取消。')
    expect(p.find('[data-testid=payouts-cancel]').exists()).toBe(false)
    p.unmount()
    // A queued request the server no longer lets the owner cancel (claimed meanwhile): no button.
    setActivePinia(createPinia())
    setup({ requests: [req({ status: 'queued', can_cancel: false })] })
    const q = await mountIt()
    expect(q.find('[data-testid=payouts-cancel]').exists()).toBe(false)
  })

  it('a request the platform did not send reads as returned to available earnings; the cancel answer says so too', async () => {
    setup({ requests: [req({ id: 4, status: 'refunded', amount: '250.00', refunded_at: '2026-12-05T03:00:00Z' })] })
    const w = await mountIt()
    expect(w.get('[data-testid=payouts-row-status]').text()).toBe('已退回')
    expect(w.get('[data-testid=payouts-row-returned]').text()).toContain('已退回可用收益')
    expect(w.get('[data-testid=payouts-row-final-at]').text()).not.toBe('—')
    w.unmount()
    // The owner cancels while it was not sent meanwhile: the answer is "refunded", said as returned, never an error.
    setActivePinia(createPinia())
    setup({ requests: [req({ status: 'processing', can_cancel: true, amount: '250.00' })] })
    const c = await mountIt()
    const notify = vi.spyOn(useAppStore(), 'notify')
    payouts.cancel.mockResolvedValue(req({ status: 'refunded', amount: '250.00', replayed: true }))
    await c.get('[data-testid=payouts-cancel]').trigger('click')
    await confirmDialog('取消这笔提现')
    expect(notify).toHaveBeenCalledWith('ok', '这笔提现没有发出，$250.00 已退回可用收益。')
  })

  it('no cap, threshold, review or quota text ever renders for the owner (zh and en, every state)', async () => {
    const states = [
      req({ status: 'processing', can_cancel: true, amount: '250.00' }),
      req({ status: 'processing', can_cancel: false, amount: '250.00' }),
      req({ status: 'queued', can_cancel: true }),
      req({ status: 'refunded', amount: '250.00', refunded_at: '2026-12-05T03:00:00Z' })
    ]
    const forbidden = {
      zh: ['上限', '最多', '限额', '额度', '审核', '审批', '批准', '拒绝', '阈值', '超过 $', 'UTC'],
      en: ['maximum', 'limit', 'cap', 'review', 'approv', 'reject', 'threshold', 'UTC', 'at most']
    }
    for (const locale of ['zh', 'en'] as const) {
      for (const r of states) {
        setActivePinia(createPinia())
        setup({ requests: [r, req({ id: 2, status: 'paid', final_tx_id: TX, paid_at: '2026-12-04T03:00:00Z' })] })
        const w = await mountIt('500', locale)
        const text = w.text()
        for (const word of forbidden[locale]) expect(text.toLowerCase(), `${locale} ${r.status} ${word}`).not.toContain(word.toLowerCase())
        w.unmount()
      }
      // The empty form too (a large amount typed: only "more than available" can be said).
      setActivePinia(createPinia())
      setup()
      const f = await mountIt('500', locale)
      await f.get('[data-testid=payouts-amount]').setValue('100000')
      await f.get('[data-testid=payouts-form]').trigger('submit')
      await flushPromises()
      const text = f.text()
      for (const word of forbidden[locale]) expect(text.toLowerCase(), `${locale} form ${word}`).not.toContain(word.toLowerCase())
      f.unmount()
    }
  })

  it('a recorded submission without its address version cannot be retried (the server needs the version)', async () => {
    localStorage.setItem(PENDING_KEY, JSON.stringify({ requestId: '11111111-2222-4333-8444-555555555555', network: 'arbitrum-one', asset: 'USDT', amount: '30', address: '0x52908400098527886E0F7030069857D2E4169EE7' }))
    setup({ requests: [] })
    const w = await mountIt()
    expect(w.find('[data-testid=payouts-pending-address-changed]').exists()).toBe(true)
    expect((w.get('[data-testid=payouts-retry]').element as HTMLButtonElement).disabled).toBe(true)
    expect(payouts.create).not.toHaveBeenCalled()
  })

  it('removing an address needs the password and re-reads the list', async () => {
    setup()
    const w = await mountIt()
    payouts.revokeDestination.mockResolvedValue(undefined)
    await w.get('[data-testid=payouts-remove-arbitrum-one-USDT]').trigger('click')
    expect(w.get('[data-testid=payouts-remove-body]').text()).toContain('0x52908400098527886E0F7030069857D2E4169EE7')
    await confirmDialog('删除收款地址')
    expect(payouts.revokeDestination).not.toHaveBeenCalled()
    expect(w.get('[data-testid=payouts-address-error]').text()).toContain('请输入登录密码')
    await w.get('[data-testid=payouts-password]').setValue('pw')
    payouts.destinations.mockResolvedValue({ items: [], as_of: '2026-12-05T02:00:00Z' })
    await confirmDialog('删除收款地址')
    expect(payouts.revokeDestination).toHaveBeenCalledWith({ network: 'arbitrum-one', asset: 'USDT', destination_id: 1, password: 'pw', totp_code: '' })
    expect(w.get('[data-testid=payouts-addresses-empty]').exists()).toBe(true)
  })

  it('English: no CJK in the section', async () => {
    setup({ requests: [req({ status: 'paid', final_tx_id: TX })] })
    const w = await mountIt('120', 'en')
    expect(w.get('[data-testid=payouts]').text()).not.toMatch(/[‘’“”　-〿㐀-鿿＀-￯]/)
    expect(w.get('[data-testid=payouts-guide]').text()).toContain('Phantom')
  })
  describe('owner-page polish (batch 4a)', () => {
    it('the summary of a single offer: no section 设置 button once that network and coin has an address (its row has 更换)', async () => {
      setup({ config: cfg({ networks: ['solana-mainnet'] }), dests: [dest({ network: 'solana-mainnet', address: 'So1anaWa11etAddre55xxxxxxxxxxxxxxxxxxxxxxx' })] })
      const w = await mountIt()
      expect(w.find('[data-testid=payouts-add-address]').exists()).toBe(false)
      expect(w.find('[data-testid=payouts-change-solana-mainnet-USDT]').exists()).toBe(true)
      w.unmount()
      // No address yet: the button is there, and the guide is open.
      setup({ config: cfg({ networks: ['solana-mainnet'] }), dests: [] })
      const empty = await mountIt()
      expect(empty.find('[data-testid=payouts-add-address]').exists()).toBe(true)
      expect(empty.get('[data-testid=payouts-guide]').attributes('open')).toBeDefined()
      expect(empty.get('[data-testid=payouts-guide] summary').text()).toBe('怎么得到收款地址')
      // The guide no longer repeats the token-account and cooling notes (they are in the dialog).
      expect(empty.get('[data-testid=payouts-guide]').text()).not.toMatch(/代币账户|冷却/)
    })

    it('change mode says only that it replaces (and cools again); set mode says the cooling; notes sit under the field, the warning in amber', async () => {
      setup({ config: cfg({ networks: ['solana-mainnet'] }), dests: [dest({ network: 'solana-mainnet', address: 'So1anaWa11etAddre55xxxxxxxxxxxxxxxxxxxxxxx' })] })
      const w = await mountIt()
      await w.get('[data-testid=payouts-change-solana-mainnet-USDT]').trigger('click')
      await flushPromises()
      const dialog = w.get('[data-testid=payouts-address-dialog]')
      expect(dialog.get('[data-testid=payouts-replaces]').text()).toContain('新地址要重新冷却')
      expect(dialog.find('[data-testid=payouts-cooling-note]').exists()).toBe(false)
      // Field, then the token-account note, then the standing warning (amber, not the red of a rejected input).
      const order = [...dialog.element.querySelectorAll('[data-testid]')].map((e) => e.getAttribute('data-testid'))
      expect(order.indexOf('payouts-address-input')).toBeLessThan(order.indexOf('payouts-solana-note'))
      expect(order.indexOf('payouts-solana-note')).toBeLessThan(order.indexOf('payouts-wrong-address-warn'))
      const warn = dialog.get('[data-testid=payouts-wrong-address-warn]')
      expect(warn.classes()).toContain('border-warn')
      expect(warn.classes()).not.toContain('text-seal')
      expect(dialog.get('[data-testid=payouts-solana-note]').text()).toBe('这个地址要已经开通 USDT（有 USDT 代币账户），平台不会替你开通。最简单的办法：先往这个地址转入任意金额的 Solana USDT。')
      w.unmount()

      setup({ config: cfg({ networks: ['solana-mainnet'] }), dests: [] })
      const fresh = await mountIt()
      await fresh.get('[data-testid=payouts-add-address]').trigger('click')
      await flushPromises()
      expect(fresh.find('[data-testid=payouts-replaces]').exists()).toBe(false)
      expect(fresh.get('[data-testid=payouts-cooling-note]').text()).toContain('冷却期')
    })

    it('the two-step code field shows unless the account status says it is off; a TOTP_REQUIRED answer brings it back', async () => {
      // Unknown (status read failed): the field stays.
      setup({ dests: [] })
      let w = await mountIt()
      await w.get('[data-testid=payouts-add-address]').trigger('click')
      await flushPromises()
      expect(w.find('[data-testid=payouts-totp]').exists()).toBe(true)
      w.unmount()
      // On: stays.
      totp.status.mockResolvedValue({ enabled: true, enabled_at: 1, feature_enabled: true })
      setup({ dests: [] })
      w = await mountIt()
      await w.get('[data-testid=payouts-add-address]').trigger('click')
      await flushPromises()
      expect(w.find('[data-testid=payouts-totp]').exists()).toBe(true)
      w.unmount()
      // Off: no field.
      totp.status.mockResolvedValue({ enabled: false, enabled_at: null, feature_enabled: true })
      setup({ dests: [] })
      w = await mountIt()
      await w.get('[data-testid=payouts-add-address]').trigger('click')
      await flushPromises()
      expect(w.find('[data-testid=payouts-totp]').exists()).toBe(false)
      // The server asks for a code anyway (status changed meanwhile): the field comes back.
      payouts.setDestination.mockRejectedValue({ status: 400, reason: 'OWNER_PAYOUT_TOTP_REQUIRED', message: 'x' })
      await w.get('[data-testid=payouts-address-input]').setValue('0x52908400098527886E0F7030069857D2E4169EE7')
      await w.get('[data-testid=payouts-password]').setValue('pw')
      await confirmDialog('设置收款地址')
      expect(w.get('[data-testid=payouts-address-error]').text()).toContain('两步验证码')
      expect(w.find('[data-testid=payouts-totp]').exists()).toBe(true)
    })

    it('fee said once (lead), no fee note under the form; the amount input is narrow; the confirm says full amount', async () => {
      setup()
      const w = await mountIt()
      expect(w.get('[data-testid=payouts-lead]').text()).toContain('手续费平台出')
      expect(w.get('[data-testid=payouts-form]').text()).not.toContain('手续费')
      expect(w.get('[data-testid=payouts-amount]').classes()).toContain('w-[10rem]')
      expect(w.get('[data-testid=payouts-form-hint]').text()).toBe('可用 $120.45。')
      await w.get('[data-testid=payouts-amount]').setValue('20')
      await w.get('[data-testid=payouts-form]').trigger('submit')
      await flushPromises()
      const dialog = [...document.querySelectorAll('dialog')].find((d) => d.open)
      expect(dialog?.textContent).toContain('全额到账。开始转账前可以取消。')
      expect(dialog?.textContent).not.toContain('手续费')
    })

    it('below the minimum replaces the form only on a config read after the last write (a new minimum may lower it)', async () => {
      setup({ config: cfg({ min_usd: '10.00' }) })
      const w = await mountIt('8.00')
      expect(w.get('[data-testid=payouts-all-below-min]').text()).toBe('可用收益满 $10.00 才能提现，现在是 $8.00。')
      // A write: everything is read again; the config answers last.
      const next = deferred<PayoutConfig>()
      payouts.config.mockReturnValue(next.promise)
      useHostedStore().notePayoutWritten()
      await flushPromises()
      expect(w.find('[data-testid=payouts-all-below-min]').exists()).toBe(false)
      next.resolve(cfg({ min_usd: '5.00' }))
      await flushPromises()
      expect(w.find('[data-testid=payouts-all-below-min]').exists()).toBe(false)
      expect(w.find('[data-testid=payouts-form]').exists()).toBe(true)
    })

    it('a two-step code typed before the status says "off" is cleared and never sent; "the server wants a code" lasts one opening', async () => {
      const status = deferred<{ enabled: boolean; enabled_at: number | null; feature_enabled: boolean }>()
      totp.status.mockReturnValue(status.promise)
      setup({ dests: [] })
      const w = await mountIt()
      await w.get('[data-testid=payouts-add-address]').trigger('click')
      await w.get('[data-testid=payouts-totp]').setValue('123456')
      status.resolve({ enabled: false, enabled_at: null, feature_enabled: true })
      await flushPromises()
      expect(w.find('[data-testid=payouts-totp]').exists()).toBe(false)
      payouts.setDestination.mockRejectedValue({ status: 400, reason: 'OWNER_PAYOUT_TOTP_REQUIRED', message: 'x' })
      await w.get('[data-testid=payouts-address-input]').setValue('0x52908400098527886E0F7030069857D2E4169EE7')
      await w.get('[data-testid=payouts-password]').setValue('pw')
      await confirmDialog('设置收款地址')
      expect(payouts.setDestination.mock.calls[0][0].totp_code).toBe('')
      expect(w.find('[data-testid=payouts-totp]').exists()).toBe(true)
      // Closed and opened again: asked again (the status still says off: no field).
      totp.status.mockResolvedValue({ enabled: false, enabled_at: null, feature_enabled: true })
      ;([...document.querySelectorAll('dialog')].find((d) => d.open)?.querySelector('.btn-line') as HTMLButtonElement | null)?.click()
      await flushPromises()
      await w.get('[data-testid=payouts-add-address]').trigger('click')
      await flushPromises()
      expect(w.find('[data-testid=payouts-totp]').exists()).toBe(false)
    })

    it('says that the section is present (for the summary\'s 提现 button), and not on a server without withdrawals', async () => {
      setup()
      const w = await mountIt()
      expect(w.emitted('present')?.at(-1)).toEqual([true])
      expect(w.get('#payouts').exists()).toBe(true)
      w.unmount()
      payouts.config.mockRejectedValue({ status: 404, message: 'nf' })
      payouts.destinations.mockRejectedValue({ status: 404, message: 'nf' })
      payouts.list.mockRejectedValue({ status: 404, message: 'nf' })
      const gone = await mountIt()
      expect(gone.emitted('present')?.at(-1)).toEqual([false])
    })
  })
})
