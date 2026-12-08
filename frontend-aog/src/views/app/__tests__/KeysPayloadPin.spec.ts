/**
 * Pins the exact create / update request bodies KeysView sends for given form inputs. Written so it runs
 * unchanged against the layout before the buyer-side simplification (group <select>, limits next to the name)
 * and after it (plan radios, every limit behind "Optional limits"): the bodies must be identical.
 */
import { afterEach, describe, expect, it, vi } from 'vitest'
import { DOMWrapper, enableAutoUnmount, flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { i18n } from '@/i18n'
import type { ApiKey, Group } from '@/types'

const api = vi.hoisted(() => ({ list: vi.fn(), available: vi.fn(), rates: vi.fn(), create: vi.fn(), update: vi.fn() }))
vi.mock('@/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api')>()
  return {
    ...actual,
    keysApi: { list: api.list, create: api.create, update: api.update, remove: vi.fn() },
    groupsApi: { available: api.available, rates: api.rates }
  }
})
vi.mock('vue-router', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-router')>()
  return { ...actual, useRoute: () => ({ query: {} }), useRouter: () => ({ replace: vi.fn(), push: vi.fn() }) }
})

import KeysView from '../KeysView.vue'

const fixed = { id: 4, name: 'Claude', platform: 'anthropic', rate_multiplier: 1 } as Group
const ask = { id: 12, name: 'Max', platform: 'anthropic', rate_multiplier: 1, market_pricing: 'ask', market_ask_min: '0.0300', market_ask_max: '0.3000', market_ask_step: '0.0100' } as Group

function key(over: Partial<ApiKey> = {}): ApiKey {
  return {
    id: 9, name: 'laptop', key: 'TEST_ONLY_' + 'AOG_KEY_9', group_id: 12, group: ask, status: 'active', quota: 50, quota_used: 0, max_concurrency: 5,
    rate_limit_5h: 3, rate_limit_1d: 0, rate_limit_7d: 0, ip_whitelist: ['1.2.3.4'], ip_blacklist: [], market_max_rate: '0.1000',
    ...over
  } as unknown as ApiKey
}

enableAutoUnmount(afterEach)

async function mountKeys(items: ApiKey[] = []) {
  api.list.mockReset().mockResolvedValue({ items, page: 1, pages: 1, total: items.length })
  api.available.mockReset().mockResolvedValue([fixed, ask])
  api.rates.mockReset().mockResolvedValue({})
  api.create.mockReset().mockResolvedValue(key({ id: 30 }))
  api.update.mockReset().mockImplementation(async (_id: number, _req: unknown) => key())
  setActivePinia(createPinia())
  i18n.global.locale.value = 'en'
  const w = mount(KeysView, { global: { plugins: [i18n], stubs: { RouterLink: true, Pager: true, ConnectPanel: true } } })
  await flushPromises()
  return w
}

/** Picks a group whether the form offers a <select> or radios. */
async function pickGroup(form: DOMWrapper<Element>, id: number): Promise<void> {
  const radio = form.find(`input[type=radio][value="${id}"]`)
  if (radio.exists()) await radio.setValue(true)
  else await form.get('select').setValue(String(id))
}

/** Opens the limits section if it is closed (the only aria-expanded button in the form). */
async function openLimits(form: DOMWrapper<Element>): Promise<void> {
  const b = form.get('button[aria-expanded]')
  if (b.attributes('aria-expanded') !== 'true') await b.trigger('click')
}

async function openCreate(w: VueWrapper): Promise<DOMWrapper<Element>> {
  await w.findAll('button').find((b) => b.text().includes('New key'))!.trigger('click')
  return w.findAll('form')[0]
}

function numberInputs(form: DOMWrapper<Element>) {
  // Same order in both layouts: spending cap, expires in (create only), concurrency, 5h, daily, 7-day.
  return form.findAll('input[type=number]')
}

/** Disable / Enable and Delete live in the key row's More menu: open it, then pick the item. */
async function menuItem(w: VueWrapper, label: string | RegExp): Promise<DOMWrapper<Element>> {
  await w.get('button[aria-haspopup=menu]').trigger('click')
  const item = w.findAll('[role=menuitem]').find((b) => (typeof label === 'string' ? b.text() === label : label.test(b.text())))
  if (!item) throw new Error(`no menu item ${label}`)
  return item
}

describe('KeysView request bodies (pinned)', () => {
  it('create with only a name on a fixed-price group sends { name, group_id }', async () => {
    const w = await mountKeys()
    const form = await openCreate(w)
    await form.get('[data-testid=key-name]').setValue('only-name')
    await pickGroup(form, 4)
    await form.trigger('submit')
    await flushPromises()
    expect(api.create).toHaveBeenCalledTimes(1)
    expect(api.create.mock.calls[0][0]).toStrictEqual({ name: 'only-name', group_id: 4 })
  })

  it('create with a max price and every limit sends exactly these fields', async () => {
    const w = await mountKeys()
    const form = await openCreate(w)
    await form.get('[data-testid=key-name]').setValue('  full  ')
    await pickGroup(form, 12)
    await form.get('[data-testid=key-cap-input]').setValue('0.1000')
    await openLimits(form)
    const n = numberInputs(form)
    await n[0].setValue('12.5')
    await n[1].setValue('30')
    await n[2].setValue('3')
    await n[3].setValue('1')
    await n[4].setValue('2')
    await n[5].setValue('3.5')
    const areas = form.findAll('textarea')
    await areas[0].setValue('1.2.3.4\n10.0.0.0/8, 192.168.0.1')
    await areas[1].setValue('5.6.7.8')
    await form.trigger('submit')
    await flushPromises()
    expect(api.create.mock.calls[0][0]).toStrictEqual({
      name: 'full',
      group_id: 12,
      quota: 12.5,
      expires_in_days: 30,
      max_concurrency: 3,
      rate_limit_5h: 1,
      rate_limit_1d: 2,
      rate_limit_7d: 3.5,
      ip_whitelist: ['1.2.3.4', '10.0.0.0/8', '192.168.0.1'],
      ip_blacklist: ['5.6.7.8'],
      market_max_rate: '0.1'
    })
  })

  it('create with zero / empty limits omits them', async () => {
    const w = await mountKeys()
    const form = await openCreate(w)
    await form.get('[data-testid=key-name]').setValue('zeros')
    await pickGroup(form, 12)
    await form.get('[data-testid=key-cap-input]').setValue('0.3')
    await openLimits(form)
    const n = numberInputs(form)
    await n[0].setValue('0')
    await n[1].setValue('')
    await form.trigger('submit')
    await flushPromises()
    expect(api.create.mock.calls[0][0]).toStrictEqual({ name: 'zeros', group_id: 12, market_max_rate: '0.3' })
  })

  it('edit sends the full update body; an unchanged max price is omitted, a changed one is sent', async () => {
    const w = await mountKeys([key()])
    await w.findAll('button').find((b) => b.text() === 'Edit')!.trigger('click')
    let form = w.get('form')
    await form.get('[data-testid=key-name]').setValue('renamed')
    await form.trigger('submit')
    await flushPromises()
    expect(api.update.mock.calls[0][0]).toBe(9)
    expect(api.update.mock.calls[0][1]).toStrictEqual({
      name: 'renamed',
      group_id: 12,
      quota: 50,
      rate_limit_5h: 3,
      rate_limit_1d: 0,
      rate_limit_7d: 0,
      ip_whitelist: ['1.2.3.4'],
      ip_blacklist: [],
      max_concurrency: 5
    })

    await w.findAll('button').find((b) => b.text() === 'Edit')!.trigger('click')
    form = w.get('form')
    await form.get('[data-testid=key-cap-input]').setValue('0.2')
    await openLimits(form)
    const n = numberInputs(form)
    await n[0].setValue('') // spending cap cleared
    await n[1].setValue('') // concurrency cleared (no expiry field when editing)
    await n[2].setValue('7') // 5h
    await form.findAll('textarea')[0].setValue('')
    await form.trigger('submit')
    await flushPromises()
    expect(api.update.mock.calls[1][1]).toStrictEqual({
      name: 'laptop',
      group_id: 12,
      quota: 0,
      rate_limit_5h: 7,
      rate_limit_1d: 0,
      rate_limit_7d: 0,
      ip_whitelist: [],
      ip_blacklist: [],
      market_max_rate: '0.2'
    })
  })

  it('a status toggle still resends both IP lists only', async () => {
    const w = await mountKeys([key()])
    await (await menuItem(w, 'Disable')).trigger('click')
    await flushPromises()
    expect(api.update.mock.calls[0][1]).toStrictEqual({ status: 'inactive', ip_whitelist: ['1.2.3.4'], ip_blacklist: [] })
  })
})
