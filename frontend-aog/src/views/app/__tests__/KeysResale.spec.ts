/**
 * Resale keys on the Keys page: the create / update bodies (a normal key never carries resale_rate; a resale key
 * sends its multiple as a string; an edit sends it only when changed and never null), when the choice is offered,
 * the server refusals and what is read again after them, and the row meta.
 */
import { afterEach, describe, expect, it, vi } from 'vitest'
import { type DOMWrapper, enableAutoUnmount, flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { i18n } from '@/i18n'
import { useAppStore } from '@/stores/app'
import type { ApiKey, Group, PublicSettings } from '@/types'

const api = vi.hoisted(() => ({ list: vi.fn(), available: vi.fn(), rates: vi.fn(), create: vi.fn(), update: vi.fn(), settings: vi.fn() }))
vi.mock('@/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api')>()
  return {
    ...actual,
    authApi: { ...actual.authApi, publicSettings: api.settings },
    keysApi: { list: api.list, create: api.create, update: api.update, remove: vi.fn() },
    groupsApi: { available: api.available, rates: api.rates }
  }
})
vi.mock('vue-router', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-router')>()
  return { ...actual, useRoute: () => ({ query: {} }), useRouter: () => ({ replace: vi.fn(), push: vi.fn() }) }
})

import KeysView from '../KeysView.vue'

const wallet = { id: 4, name: 'Max', platform: 'anthropic', rate_multiplier: 1, subscription_type: 'standard', model_rate_multipliers: { 'claude-fable-*': 2.5 } } as unknown as Group
const plain = { id: 6, name: 'Pro', platform: 'anthropic', rate_multiplier: 1, subscription_type: 'standard', model_rate_multipliers: {} } as unknown as Group
const sub = { id: 5, name: 'Monthly', platform: 'anthropic', rate_multiplier: 1, subscription_type: 'subscription' } as unknown as Group

function key(over: Partial<ApiKey> = {}): ApiKey {
  return {
    id: 9, name: 'laptop', key: 'TEST_ONLY_' + 'AOG_KEY_9', group_id: 4, group: wallet, status: 'active', quota: 0, quota_used: 0, max_concurrency: 5,
    rate_limit_5h: 0, rate_limit_1d: 0, rate_limit_7d: 0, ip_whitelist: [], ip_blacklist: [], resale_rate: null,
    ...over
  } as unknown as ApiKey
}
function deferred<T>() {
  let resolve!: (v: T) => void
  const promise = new Promise<T>((r) => (resolve = r))
  return { promise, resolve }
}

enableAutoUnmount(afterEach)

async function mountKeys(opts: { items?: ApiKey[]; resale?: boolean | undefined; locale?: 'en' | 'zh'; groups?: Group[] } = {}) {
  const items = opts.items ?? []
  api.list.mockReset().mockResolvedValue({ items, page: 1, pages: 1, total: items.length })
  api.available.mockReset().mockResolvedValue(opts.groups ?? [wallet, sub, plain])
  api.rates.mockReset().mockResolvedValue({})
  api.create.mockReset().mockResolvedValue(key({ id: 30 }))
  api.update.mockReset().mockImplementation(async (_id: number, _req: unknown) => key())
  api.settings.mockReset()
  setActivePinia(createPinia())
  const app = useAppStore()
  app.settings = ('resale' in opts ? (opts.resale === undefined ? {} : { key_resale_enabled: opts.resale }) : { key_resale_enabled: true }) as PublicSettings
  i18n.global.locale.value = opts.locale ?? 'en'
  const w = mount(KeysView, { global: { plugins: [i18n], stubs: { RouterLink: true, Pager: true, ConnectPanel: true } } })
  await flushPromises()
  return { w, app }
}

async function openCreate(w: VueWrapper): Promise<DOMWrapper<Element>> {
  await w.findAll('button').find((b) => b.text().includes('New key') || b.text().includes('新建 Key'))!.trigger('click')
  return w.findAll('form')[0]
}
async function pickGroup(form: DOMWrapper<Element>, id: number): Promise<void> {
  await form.get(`input[type=radio][value="${id}"]`).setValue(true)
}
async function pickResale(form: DOMWrapper<Element>, rate: string): Promise<void> {
  await form.get('[data-testid=key-mode-resale]').setValue(true)
  await form.get('[data-testid=key-resale-input]').setValue(rate)
}
async function submit(form: DOMWrapper<Element>): Promise<void> {
  await form.trigger('submit')
  await flushPromises()
}
function apiError(reason: string, status = 400) {
  return { status, reason, message: `server says ${reason}` }
}

describe('KeysView resale: create', () => {
  it('a normal key never carries resale_rate (default "Use it myself")', async () => {
    const { w } = await mountKeys()
    const form = await openCreate(w)
    expect((form.get('[data-testid=key-mode-self]').element as HTMLInputElement).checked).toBe(true)
    expect(form.find('[data-testid=key-resale]').exists()).toBe(false)
    await submit(form)
    expect(api.create.mock.calls[0][0]).toStrictEqual({ name: 'My key', group_id: 4 })
  })

  it('a resale key sends its multiple as a string (trimmed and normalised)', async () => {
    const { w } = await mountKeys()
    const form = await openCreate(w)
    await pickResale(form, ' 0.3000 ')
    await submit(form)
    expect(api.create.mock.calls[0][0]).toStrictEqual({ name: 'My key', group_id: 4, resale_rate: '0.3' })
    expect(typeof api.create.mock.calls[0][0].resale_rate).toBe('string')
  })

  it('picking resale and then "Use it myself" again sends nothing', async () => {
    const { w } = await mountKeys()
    const form = await openCreate(w)
    await pickResale(form, '0.3')
    await form.get('[data-testid=key-mode-self]').setValue(true)
    await submit(form)
    expect(api.create.mock.calls[0][0]).toStrictEqual({ name: 'My key', group_id: 4 })
  })

  it('an invalid multiple blocks the save and says why', async () => {
    const { w } = await mountKeys()
    const form = await openCreate(w)
    await pickResale(form, '0.00001')
    await submit(form)
    expect(api.create).not.toHaveBeenCalled()
    expect(form.get('[data-testid=key-resale-error]').text()).toBe('At most 4 decimal places.')
    await form.get('[data-testid=key-resale-input]').setValue('12')
    expect(form.get('[data-testid=key-resale-error]').text()).toBe('The resale price must be from 0.0001 to 10.')
    await form.get('[data-testid=key-resale-input]').setValue('')
    expect(form.get('[data-testid=key-resale-error]').text()).toBe('Enter a resale price, e.g. 0.3.')
  })

  it('switch off (false or absent on an older server): no choice, nothing sent', async () => {
    for (const resale of [false, undefined]) {
      const { w } = await mountKeys({ resale })
      const form = await openCreate(w)
      expect(form.find('[data-testid=key-mode]').exists()).toBe(false)
      expect(form.find('[data-testid=key-resale]').exists()).toBe(false)
      await submit(form)
      expect(api.create.mock.calls[0][0]).toStrictEqual({ name: 'My key', group_id: 4 })
      w.unmount()
    }
  })

  it('a subscription plan hides the choice; with resale picked the save is blocked until the owner picks "Use it myself"', async () => {
    const { w } = await mountKeys()
    const form = await openCreate(w)
    await pickGroup(form, 5)
    expect(form.find('[data-testid=key-mode]').exists()).toBe(false)
    expect(form.find('[data-testid=key-resale-blocked]').exists()).toBe(false) // never picked: nothing to explain
    await pickGroup(form, 4)
    await pickResale(form, '0.3')
    await pickGroup(form, 5)
    expect(form.find('[data-testid=key-mode]').exists()).toBe(false)
    expect(form.find('[data-testid=key-resale]').exists()).toBe(false)
    expect(form.get('[data-testid=key-resale-blocked]').text()).toContain('Subscription plans cannot be resold. Pick another plan, or create this key for your own use.')
    // Never a silent downgrade to a normal key.
    await submit(form)
    expect(api.create).not.toHaveBeenCalled()
    expect((form.get('button[type=submit]').element as HTMLButtonElement).disabled).toBe(true)
    // Only an explicit "Use it myself" creates a normal key.
    await form.get('[data-testid=key-resale-use-self]').trigger('click')
    expect(form.find('[data-testid=key-resale-blocked]').exists()).toBe(false)
    await submit(form)
    expect(api.create).toHaveBeenCalledTimes(1)
    expect(api.create.mock.calls[0][0]).toStrictEqual({ name: 'My key', group_id: 5 })
  })

  it('back on a wallet plan the earlier resale pick and multiple come back', async () => {
    const { w } = await mountKeys()
    const form = await openCreate(w)
    await pickResale(form, '0.25')
    await pickGroup(form, 5)
    await pickGroup(form, 6)
    expect((form.get('[data-testid=key-resale-input]').element as HTMLInputElement).value).toBe('0.25')
    await submit(form)
    expect(api.create.mock.calls[0][0]).toStrictEqual({ name: 'My key', group_id: 6, resale_rate: '0.25' })
  })

  it('the switch going off while the form is open blocks the save, then "Use it myself" creates a normal key', async () => {
    const { w, app } = await mountKeys()
    const form = await openCreate(w)
    await pickResale(form, '0.3')
    app.settings = { key_resale_enabled: false } as PublicSettings
    await flushPromises()
    expect(form.get('[data-testid=key-resale-blocked]').text()).toContain('Resale is not available right now, so this key cannot be created for resale.')
    await submit(form)
    expect(api.create).not.toHaveBeenCalled()
    await form.get('[data-testid=key-resale-use-self]').trigger('click')
    await submit(form)
    expect(api.create.mock.calls[0][0]).toStrictEqual({ name: 'My key', group_id: 4 })
  })

  it('the switch coming back on keeps the earlier resale pick (no POST while it was off)', async () => {
    const { w, app } = await mountKeys()
    const form = await openCreate(w)
    await pickResale(form, '0.3')
    app.settings = { key_resale_enabled: false } as PublicSettings
    await flushPromises()
    await submit(form)
    expect(api.create).not.toHaveBeenCalled()
    app.settings = { key_resale_enabled: true } as PublicSettings
    await flushPromises()
    await submit(form)
    expect(api.create.mock.calls[0][0]).toStrictEqual({ name: 'My key', group_id: 4, resale_rate: '0.3' })
  })

  it('help text, worked example from the plan multiples, and buyer-amount limit labels', async () => {
    const { w } = await mountKeys()
    const form = await openCreate(w)
    expect(form.findAll('[data-testid=key-limit-buyer]')).toHaveLength(0)
    await pickResale(form, '0.3')
    expect(form.get('[data-testid=key-resale-help]').text()).toBe(
      "The buyer's amount = standard price × model multiplier × resale price. They see only that amount: never your balance or your matched price. We don't handle payment between you and the buyer. To end a handover, disable the key."
    )
    expect(form.get('[data-testid=key-resale-example]').text()).toBe('e.g. $100 at standard price → $30 (Fable models: $75)')
    await pickGroup(form, 6)
    expect(form.get('[data-testid=key-resale-example]').text()).toBe('e.g. $100 at standard price → $30')
    await form.get('[data-testid=key-resale-input]').setValue('abc')
    expect(form.find('[data-testid=key-resale-example]').exists()).toBe(false)
    const labels = form.findAll('[data-testid=key-limit-buyer]')
    // Said once, under the spending limit, for all four limits.
    expect(labels).toHaveLength(1)
    expect(labels[0].text()).toBe('The spending limit and the limits count the amount shown to the buyer.')
  })

  it('choosing resale opens the limits with the total-limit advice; "Use it myself" does not force them open; advice does not block', async () => {
    const { w } = await mountKeys()
    const form = await openCreate(w)
    const limits = () => (form.get('[data-testid=key-limits]').element as HTMLElement).style.display !== 'none'
    expect(limits()).toBe(false)
    await form.get('[data-testid=key-mode-self]').setValue(true)
    expect(limits()).toBe(false)
    expect(form.find('[data-testid=key-resale-cap-hint]').exists()).toBe(false)
    await pickResale(form, '0.3')
    expect(limits()).toBe(true)
    expect(form.get('[data-testid=key-resale-cap-hint]').text()).toBe('Set a spending limit: without one, the holder can spend until your balance runs out.')
    // Advice only: create without a total limit still goes through.
    await submit(form)
    expect(api.create.mock.calls[0][0]).toStrictEqual({ name: 'My key', group_id: 4, resale_rate: '0.3' })
  })

  it('ZH total-limit advice', async () => {
    const { w } = await mountKeys({ locale: 'zh' })
    const form = await openCreate(w)
    await pickResale(form, '0.3')
    expect(form.get('[data-testid=key-resale-cap-hint]').text()).toBe('建议设一个总额度：不设的话，拿到 Key 的人可以一直用到你的余额用完。')
  })

  it('editing a resale key shows no creation advice', async () => {
    const { w } = await mountKeys({ items: [key({ resale_rate: '0.3000' })] })
    await w.findAll('button').find((b) => b.text() === 'Edit')!.trigger('click')
    expect(w.find('[data-testid=key-resale-cap-hint]').exists()).toBe(false)
  })

  it('ZH wording', async () => {
    const { w } = await mountKeys({ locale: 'zh' })
    const form = await openCreate(w)
    expect(form.get('[data-testid=key-mode]').text()).toContain('用途')
    expect(form.get('[data-testid=key-mode]').text()).toContain('自用')
    expect(form.get('[data-testid=key-mode]').text()).toContain('转卖')
    await pickResale(form, '0.3')
    expect(form.get('[data-testid=key-resale-help]').text()).toBe(
      '对方看到的金额 = 标准价 × 模型倍率 × 转卖价。对方只看到这个金额，看不到你的余额和你的成交价。你们之间的收款我们不参与。结束转交请停用这个 Key。'
    )
    expect(form.get('[data-testid=key-resale-example]').text()).toBe('例：标准价 $100 → $30（Fable 系列：$75）')
    expect(form.get('[data-testid=key-limit-buyer]').text()).toBe('总额度和限额都按对方看到的金额计。')
  })

  it('the request uses the values as submitted, even if the form changes while it is in flight', async () => {
    const { w } = await mountKeys()
    const d = deferred<ApiKey>()
    api.create.mockReturnValueOnce(d.promise)
    const form = await openCreate(w)
    await pickResale(form, '0.3')
    await form.trigger('submit')
    await form.get('[data-testid=key-resale-input]').setValue('0.9')
    await pickGroup(form, 5)
    d.resolve(key({ id: 30, resale_rate: '0.3000' }))
    await flushPromises()
    expect(api.create).toHaveBeenCalledTimes(1)
    expect(api.create.mock.calls[0][0]).toStrictEqual({ name: 'My key', group_id: 4, resale_rate: '0.3' })
  })
})

describe('KeysView resale: server refusals', () => {
  const cases: [string, string][] = [
    ['KEY_RESALE_RATE_INVALID', 'Invalid resale price: enter a number from 0.0001 to 10 with at most 4 decimal places.'],
    ['KEY_RESALE_GROUP_UNSUPPORTED', 'A key for resale cannot use a subscription plan. Pick another plan.'],
    ['KEY_RESALE_MODE_IMMUTABLE', "A key's mode is fixed when it is created. To end a handover, disable the key; for a new buyer, create a new key."]
  ]
  for (const [code, text] of cases) {
    it(`${code} is said next to the resale field`, async () => {
      const { w, app } = await mountKeys()
      api.create.mockRejectedValueOnce(apiError(code))
      const notify = vi.spyOn(app, 'notify')
      const form = await openCreate(w)
      await pickResale(form, '0.3')
      await submit(form)
      const err = form.get('[data-testid=key-resale] [data-testid=key-server-error]')
      expect(err.text()).toBe(text)
      // Said once in the form (not again above the buttons), and in the toast.
      expect(form.findAll('[data-testid=key-server-error]')).toHaveLength(1)
      expect(notify).toHaveBeenCalledWith('error', text)
    })
  }

  it('KEY_RESALE_DISABLED reads the public settings again; the choice then goes away with the reason and the refusal', async () => {
    const { w, app } = await mountKeys()
    api.create.mockRejectedValueOnce(apiError('KEY_RESALE_DISABLED', 403))
    api.settings.mockResolvedValueOnce({ key_resale_enabled: false })
    const form = await openCreate(w)
    await pickResale(form, '0.3')
    await submit(form)
    expect(api.settings).toHaveBeenCalledTimes(1)
    expect(app.keyResaleEnabled).toBe(false)
    expect(form.find('[data-testid=key-mode]').exists()).toBe(false)
    const blocked = form.get('[data-testid=key-resale-blocked]')
    expect(blocked.text()).toContain('Resale is not available right now, so this key cannot be created for resale.')
    expect(blocked.get('[data-testid=key-server-error]').text()).toBe(
      'Resale is turned off on this site, so the key was not created. Choose Use it myself, or try again later.'
    )
    // No second POST until the owner explicitly picks "Use it myself".
    await submit(form)
    expect(api.create).toHaveBeenCalledTimes(1)
    await form.get('[data-testid=key-resale-use-self]').trigger('click')
    await submit(form)
    expect(api.create).toHaveBeenCalledTimes(2)
    expect(api.create.mock.calls[1][0]).toStrictEqual({ name: 'My key', group_id: 4 })
  })

  it('KEY_RESALE_GROUP_UNSUPPORTED reads the plans again (a plan may have become a subscription plan)', async () => {
    const { w } = await mountKeys()
    api.create.mockRejectedValueOnce(apiError('KEY_RESALE_GROUP_UNSUPPORTED'))
    const form = await openCreate(w)
    api.available.mockResolvedValueOnce([{ ...wallet, subscription_type: 'subscription' }, sub, plain])
    await pickResale(form, '0.3')
    await submit(form)
    expect(api.available).toHaveBeenCalledTimes(2)
    expect(form.find('[data-testid=key-mode]').exists()).toBe(false)
    expect(form.get('[data-testid=key-resale-blocked] [data-testid=key-server-error]').text()).toBe(
      'A key for resale cannot use a subscription plan. Pick another plan.'
    )
  })

  it('a refused or unanswered create reads the key list again (it may have gone through)', async () => {
    const { w } = await mountKeys()
    api.create.mockRejectedValueOnce({ status: 0, message: 'network' })
    const created = key({ id: 31, name: 'resold', resale_rate: '0.3000' })
    const form = await openCreate(w)
    await pickResale(form, '0.3')
    api.list.mockResolvedValueOnce({ items: [created], page: 1, pages: 1, total: 1 })
    await submit(form)
    expect(api.list).toHaveBeenCalledTimes(2)
    expect(w.get('[data-testid=key-resale-meta]').text()).toBe('Resale price: standard price ×0.3')
  })

  it('plan reads after two refusals finishing out of order: the older answer does not overwrite the newer', async () => {
    const { w } = await mountKeys()
    api.create.mockRejectedValue(apiError('KEY_RESALE_GROUP_UNSUPPORTED'))
    const older = deferred<Group[]>()
    const newer = deferred<Group[]>()
    api.available.mockReturnValueOnce(older.promise).mockReturnValueOnce(newer.promise)
    const form = await openCreate(w)
    await pickResale(form, '0.3')
    await submit(form)
    // A plan refusal is lifted only by another plan: the second refusal comes for Pro, then Max is picked again.
    await pickGroup(form, 6)
    await submit(form)
    await pickGroup(form, 4)
    expect(api.available).toHaveBeenCalledTimes(3)
    // Newer read: Max is now a subscription plan. Older read (still wallet) finishes after it.
    newer.resolve([{ ...wallet, subscription_type: 'subscription' }, sub, plain])
    await flushPromises()
    older.resolve([wallet, sub, plain])
    await flushPromises()
    expect(form.find('[data-testid=key-mode]').exists()).toBe(false)
    expect(form.find('[data-testid=key-resale-blocked]').exists()).toBe(true)
  })

  it('other refusals keep their own handling (concurrency next to its field)', async () => {
    const { w } = await mountKeys()
    api.create.mockRejectedValueOnce({ status: 400, reason: 'API_KEY_MAX_CONCURRENCY_INVALID', message: 'must be between 1 and 20', metadata: { max: '20' } })
    const form = await openCreate(w)
    await pickResale(form, '0.3')
    await submit(form)
    expect(form.get('[data-testid=key-limits] [data-testid=key-server-error]').text()).toBe('Max concurrency must be between 1 and 20.')
  })
})

describe('KeysView resale: edit', () => {
  async function openEdit(w: VueWrapper): Promise<DOMWrapper<Element>> {
    await w.findAll('button').find((b) => b.text() === 'Edit' || b.text() === '编辑')!.trigger('click')
    return w.get('form')
  }

  it('a resale key shows its fixed mode and sends nothing about resale when the multiple is unchanged', async () => {
    const { w } = await mountKeys({ items: [key({ resale_rate: '0.3000' })] })
    const form = await openEdit(w)
    expect(form.find('[data-testid=key-mode]').exists()).toBe(false)
    expect(form.get('[data-testid=key-resale-mode]').text()).toBe('For resale · resale price: standard price ×0.3')
    expect(form.get('[data-testid=key-resale-change-note]').text()).toBe('Requests accepted after the new price takes effect use it; past records keep their price.')
    expect((form.get('[data-testid=key-resale-input]').element as HTMLInputElement).value).toBe('0.3')
    // Retyping the same value (another spelling) is not a change.
    await form.get('[data-testid=key-resale-input]').setValue('0.30')
    await submit(form)
    const req = api.update.mock.calls[0][1]
    expect('resale_rate' in req).toBe(false)
  })

  it('a changed multiple is sent as a string; the row then shows it', async () => {
    const { w } = await mountKeys({ items: [key({ resale_rate: '0.3000' })] })
    api.update.mockResolvedValueOnce(key({ resale_rate: '0.4500' }))
    const form = await openEdit(w)
    await form.get('[data-testid=key-resale-input]').setValue('0.45')
    await submit(form)
    expect(api.update.mock.calls[0][1].resale_rate).toBe('0.45')
    expect(w.get('[data-testid=key-resale-meta]').text()).toBe('Resale price: standard price ×0.45')
  })

  it('an emptied multiple is refused in the form (never sent as null)', async () => {
    const { w } = await mountKeys({ items: [key({ resale_rate: '0.3000' })] })
    const form = await openEdit(w)
    await form.get('[data-testid=key-resale-input]').setValue('')
    await submit(form)
    expect(api.update).not.toHaveBeenCalled()
    expect(form.get('[data-testid=key-resale-error]').text()).toBe('Enter a resale price, e.g. 0.3.')
  })

  it('a resale key cannot be moved to a subscription plan in the form', async () => {
    const { w } = await mountKeys({ items: [key({ resale_rate: '0.3000' })] })
    const form = await openEdit(w)
    await pickGroup(form, 5)
    expect(form.get('[data-testid=key-resale-group-error]').text()).toBe('A key for resale cannot use a subscription plan. Pick another plan.')
    await submit(form)
    expect(api.update).not.toHaveBeenCalled()
  })

  it('a resale key can still change its multiple while the site switch is off', async () => {
    const { w } = await mountKeys({ items: [key({ resale_rate: '0.3000' })], resale: false })
    const form = await openEdit(w)
    await form.get('[data-testid=key-resale-input]').setValue('0.2')
    await submit(form)
    expect(api.update.mock.calls[0][1].resale_rate).toBe('0.2')
  })

  it('a normal key has no resale controls and its edit body has no resale_rate (also null or absent)', async () => {
    for (const over of [{ resale_rate: null }, {}] as Partial<ApiKey>[]) {
      const k = key(over)
      if (!('resale_rate' in over)) delete (k as Partial<ApiKey>).resale_rate
      const { w } = await mountKeys({ items: [k] })
      const form = await openEdit(w)
      expect(form.find('[data-testid=key-mode]').exists()).toBe(false)
      expect(form.find('[data-testid=key-resale]').exists()).toBe(false)
      expect(form.findAll('[data-testid=key-limit-buyer]')).toHaveLength(0)
      await submit(form)
      expect('resale_rate' in api.update.mock.calls[0][1]).toBe(false)
      w.unmount()
    }
  })

  it('a refused save (mode immutable) is said in the form and the list is read again', async () => {
    const { w } = await mountKeys({ items: [key({ resale_rate: '0.3000' })] })
    api.update.mockRejectedValueOnce(apiError('KEY_RESALE_MODE_IMMUTABLE'))
    const form = await openEdit(w)
    await form.get('[data-testid=key-resale-input]').setValue('0.5')
    api.list.mockResolvedValueOnce({ items: [key({ resale_rate: '0.3000' })], page: 1, pages: 1, total: 1 })
    await submit(form)
    expect(form.get('[data-testid=key-resale] [data-testid=key-server-error]').text()).toContain("A key's mode is fixed when it is created.")
    expect(api.list).toHaveBeenCalledTimes(2)
  })

  it('an unanswered price change reads the list again, and the row shows what the server has', async () => {
    const { w } = await mountKeys({ items: [key({ resale_rate: '0.3000' })] })
    api.update.mockRejectedValueOnce({ status: 0, message: 'network' })
    const form = await openEdit(w)
    await form.get('[data-testid=key-resale-input]').setValue('0.5')
    api.list.mockResolvedValueOnce({ items: [key({ resale_rate: '0.5000' })], page: 1, pages: 1, total: 1 })
    await submit(form)
    expect(w.get('[data-testid=key-resale-meta]').text()).toBe('Resale price: standard price ×0.5')
  })

  it('after an unanswered change and a read showing the new price, typing the old price back is sent (compared with the stored price)', async () => {
    const { w } = await mountKeys({ items: [key({ resale_rate: '0.3000' })] })
    api.update.mockRejectedValueOnce({ status: 0, message: 'network' })
    const form = await openEdit(w)
    await form.get('[data-testid=key-resale-input]').setValue('0.5')
    api.list.mockResolvedValueOnce({ items: [key({ resale_rate: '0.5000' })], page: 1, pages: 1, total: 1 })
    await submit(form)
    // The form is still open; it now shows and compares with what the server has.
    expect(form.get('[data-testid=key-resale-mode]').text()).toBe('For resale · resale price: standard price ×0.5')
    expect((form.get('[data-testid=key-resale-input]').element as HTMLInputElement).value).toBe('0.5')
    await form.get('[data-testid=key-resale-input]').setValue('0.3')
    api.update.mockResolvedValueOnce(key({ resale_rate: '0.3000' }))
    await submit(form)
    expect(api.update).toHaveBeenCalledTimes(2)
    expect(api.update.mock.calls[1][1].resale_rate).toBe('0.3')
  })

  it('an untouched multiple follows a price changed elsewhere; saving only the name sends no resale_rate', async () => {
    const { w } = await mountKeys({ items: [key({ resale_rate: '0.3000' })] })
    // Another session changed the price; this page's list is read again (here after an unrelated refused save).
    api.update.mockRejectedValueOnce({ status: 0, message: 'network' })
    const form = await openEdit(w)
    api.list.mockResolvedValueOnce({ items: [key({ resale_rate: '0.5000' })], page: 1, pages: 1, total: 1 })
    await submit(form)
    expect((form.get('[data-testid=key-resale-input]').element as HTMLInputElement).value).toBe('0.5')
    expect(form.get('[data-testid=key-resale-mode]').text()).toBe('For resale · resale price: standard price ×0.5')
    await form.get('[data-testid=key-name]').setValue('renamed')
    api.update.mockResolvedValueOnce(key({ name: 'renamed', resale_rate: '0.5000' }))
    await submit(form)
    const req = api.update.mock.calls[1][1]
    expect(req.name).toBe('renamed')
    expect('resale_rate' in req).toBe(false)
  })

  it('an edited draft is kept when the price changes elsewhere, and is sent', async () => {
    const { w } = await mountKeys({ items: [key({ resale_rate: '0.3000' })] })
    const form = await openEdit(w)
    // The owner types 0.3 again (a draft), then the page reads the key at 0.5.
    await form.get('[data-testid=key-resale-input]').setValue('0.3')
    api.list.mockResolvedValueOnce({ items: [key({ resale_rate: '0.5000' })], page: 1, pages: 1, total: 1 })
    const vm = w.vm as unknown as { $: { setupState: { loadKeys: () => Promise<void> } } }
    await vm.$.setupState.loadKeys()
    await flushPromises()
    expect((form.get('[data-testid=key-resale-input]').element as HTMLInputElement).value).toBe('0.3')
    await submit(form)
    expect(api.update.mock.calls[0][1].resale_rate).toBe('0.3')
  })

  it('a newer stored price does not replace the unsaved input', async () => {
    const { w } = await mountKeys({ items: [key({ resale_rate: '0.3000' })] })
    api.update.mockRejectedValueOnce({ status: 0, message: 'network' })
    const form = await openEdit(w)
    await form.get('[data-testid=key-resale-input]').setValue('0.7')
    api.list.mockResolvedValueOnce({ items: [key({ resale_rate: '0.5000' })], page: 1, pages: 1, total: 1 })
    await submit(form)
    expect((form.get('[data-testid=key-resale-input]').element as HTMLInputElement).value).toBe('0.7')
  })

  it('a list read issued before a price change finished does not bring the old price back', async () => {
    const { w } = await mountKeys({ items: [key({ resale_rate: '0.3000' })] })
    const old = deferred<unknown>()
    api.list.mockReturnValueOnce(old.promise)
    // An older read (e.g. a refresh after another row's failure) starts first.
    const vm = w.vm as unknown as { $: { setupState: { loadKeys: () => Promise<void> } } }
    const pending = vm.$.setupState.loadKeys()
    api.update.mockResolvedValueOnce(key({ resale_rate: '0.4500' }))
    const form = await openEdit(w)
    await form.get('[data-testid=key-resale-input]').setValue('0.45')
    await submit(form)
    old.resolve({ items: [key({ resale_rate: '0.3000' })], page: 1, pages: 1, total: 1 })
    await pending
    await flushPromises()
    expect(w.get('[data-testid=key-resale-meta]').text()).toBe('Resale price: standard price ×0.45')
  })
})

describe('KeysView resale: row meta', () => {
  it('resale keys say their multiple; normal keys say nothing (EN and ZH)', async () => {
    const items = [key({ id: 1, name: 'a', resale_rate: '0.3000' }), key({ id: 2, name: 'b', resale_rate: null }), key({ id: 3, name: 'c', resale_rate: '1.2500' })]
    const { w } = await mountKeys({ items })
    expect(w.findAll('[data-testid=key-resale-meta]').map((x) => x.text())).toEqual(['Resale price: standard price ×0.3', 'Resale price: standard price ×1.25'])
    w.unmount()
    const zh = await mountKeys({ items, locale: 'zh' })
    expect(zh.w.findAll('[data-testid=key-resale-meta]').map((x) => x.text())).toEqual(['转卖价：标准价 ×0.3', '转卖价：标准价 ×1.25'])
  })

  it('the used / cap text of a resale key says it is in buyer amounts; normal keys unchanged (EN and ZH)', async () => {
    const items = [key({ id: 1, name: 'a', resale_rate: '0.3000', quota: 50, quota_used: 12.5 }), key({ id: 2, name: 'b', resale_rate: null, quota: 50, quota_used: 12.5 })]
    const { w } = await mountKeys({ items })
    const used = w.findAll('[data-testid=key-used]').map((x) => x.text())
    expect(used).toEqual(['$12.50 / $50.00 (buyer amount)', '$12.50 / $50.00'])
    w.unmount()
    const zh = await mountKeys({ items, locale: 'zh' })
    expect(zh.w.findAll('[data-testid=key-used]').map((x) => x.text())).toEqual(['$12.50 / $50.00（按对方金额）', '$12.50 / $50.00'])
  })

  it('the meta line keeps the plan and model multiples next to the resale multiple', async () => {
    const { w } = await mountKeys({ items: [key({ resale_rate: '0.3000' })] })
    expect(w.get('[data-testid=key-group-name]').text()).toBe('Max')
    expect(w.get('[data-testid=key-model-rate]').text()).toBe('Fable 2.5×')
    expect(w.get('[data-testid=key-resale-meta]').text()).toBe('Resale price: standard price ×0.3')
  })
})
