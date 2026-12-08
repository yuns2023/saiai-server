import { afterEach, describe, expect, it } from 'vitest'
import { defineComponent } from 'vue'
import { enableAutoUnmount, mount } from '@vue/test-utils'
import { i18n } from '@/i18n'
import KeyForm, { type KeyFormError, type KeyFormValue } from '../KeyForm.vue'
import type { ApiKey, Group } from '@/types'

const fixed = { id: 4, name: 'Claude', platform: 'anthropic', rate_multiplier: 1 } as Group
const ask = { id: 12, name: 'Max', platform: 'anthropic', rate_multiplier: 1, market_pricing: 'ask', market_ask_min: '0.0300', market_ask_max: '0.3000', market_ask_step: '0.0100' } as Group

function key(over: Partial<ApiKey> = {}): ApiKey {
  return {
    id: 9, name: 'laptop', key: 'TEST_ONLY_' + 'AOG_KEY_9', group_id: 4, group: fixed, status: 'active', quota: 0, quota_used: 0, max_concurrency: 5,
    rate_limit_5h: 0, rate_limit_1d: 0, rate_limit_7d: 0, ip_whitelist: [], ip_blacklist: [], market_max_rate: null,
    ...over
  } as unknown as ApiKey
}

enableAutoUnmount(afterEach)

function mountForm(initial?: ApiKey, groups: Group[] = [ask, fixed], locale: 'en' | 'zh' = 'en', error: KeyFormError | null = null) {
  i18n.global.locale.value = locale
  return mount(KeyForm, { props: { groups, rates: {}, initial, error }, global: { plugins: [i18n] }, attachTo: document.body })
}

const limits = (w: ReturnType<typeof mountForm>) => w.get('[data-testid=key-limits]')
const toggle = (w: ReturnType<typeof mountForm>) => w.get('[data-testid=key-more]')

describe('KeyForm: the default view asks only name, plan and max price', () => {
  it('a new key: optional limits are collapsed, the toggle is a button tied to the region', () => {
    const w = mountForm()
    const b = toggle(w)
    expect(b.element.tagName).toBe('BUTTON')
    expect(b.attributes('type')).toBe('button')
    expect(b.attributes('aria-expanded')).toBe('false')
    expect(b.attributes('aria-controls')).toBe(limits(w).attributes('id'))
    expect(limits(w).isVisible()).toBe(false)
    // Visible by default: the name, the plan radios and (first plan is priced by owners) the max price.
    expect(w.get('[data-testid=key-name]').isVisible()).toBe(true)
    expect(w.findAll('input[type=radio]').every((r) => r.isVisible())).toBe(true)
    expect(w.get('[data-testid=key-cap-input]').isVisible()).toBe(true)
    // Every limit field is inside the collapsed region, none outside it.
    expect(limits(w).findAll('input[type=number]')).toHaveLength(6)
    expect(limits(w).findAll('textarea')).toHaveLength(2)
    expect(w.findAll('input[type=number]').filter((i) => i.isVisible())).toHaveLength(0)
  })

  it('opens and closes with the button; values typed there are submitted even after closing it', async () => {
    const w = mountForm(undefined, [fixed])
    await toggle(w).trigger('click')
    expect(toggle(w).attributes('aria-expanded')).toBe('true')
    expect(limits(w).isVisible()).toBe(true)
    const n = limits(w).findAll('input[type=number]')
    await n[0].setValue('20')
    await n[1].setValue('7')
    await n[2].setValue('2')
    await n[3].setValue('1.5')
    await n[4].setValue('4')
    await n[5].setValue('9')
    await limits(w).findAll('textarea')[0].setValue('1.2.3.4')
    await limits(w).findAll('textarea')[1].setValue('5.6.7.8')
    await toggle(w).trigger('click')
    expect(limits(w).isVisible()).toBe(false)
    await w.get('form').trigger('submit')
    const [v] = w.emitted('submit')![0] as [KeyFormValue]
    expect(v).toEqual({
      name: 'My key', group_id: 4, quota: 20, expires_in_days: 7, max_concurrency: 2, rate_limit_5h: 1.5, rate_limit_1d: 4, rate_limit_7d: 9,
      ip_whitelist: '1.2.3.4', ip_blacklist: '5.6.7.8', market_max_rate: null, resale_rate: null
    })
  })

  it('a new key starts with a usable name (one less decision); EN and ZH', async () => {
    const w = mountForm(undefined, [fixed])
    expect((w.get('[data-testid=key-name]').element as HTMLInputElement).value).toBe('My key')
    await w.get('form').trigger('submit')
    expect((w.emitted('submit')![0] as [KeyFormValue])[0].name).toBe('My key')
    w.unmount()
    const z = mountForm(undefined, [fixed], 'zh')
    expect((z.get('[data-testid=key-name]').element as HTMLInputElement).value).toBe('我的 Key')
  })

  it('an invalid value in the limits opens them and is never hidden', async () => {
    const w = mountForm(undefined, [fixed])
    await toggle(w).trigger('click')
    await limits(w).findAll('input[type=number]')[2].setValue('2.5') // concurrency must be whole
    await toggle(w).trigger('click')
    expect(toggle(w).attributes('aria-expanded')).toBe('true')
    expect(limits(w).isVisible()).toBe(true)
    await w.get('form').trigger('submit')
    expect(w.emitted('submit')).toBeUndefined()
  })

  it('max price: one plain sentence tied to the input, plan range, no recommended value prefilled', async () => {
    const w = mountForm()
    const input = w.get('[data-testid=key-cap-input]')
    expect((input.element as HTMLInputElement).value).toBe('')
    const described = (input.attributes('aria-describedby') ?? '').split(' ')
    expect(w.get(`#${described[0]}`).text()).toBe(
      "Only accounts at or below your max price can serve this key. The charge uses the matched account's rate and any applicable model multiplier."
    )
    // The range (and, once shown, the error) are tied to the input too.
    expect(described[1]).toBe(w.get('[data-testid=key-cap-range]').attributes('id'))
    expect(w.get('[data-testid=key-cap-range]').text()).toBe('Owners in this plan can set prices from 0.03× to 0.30×.')
    await input.setValue('0.01')
    expect((input.attributes('aria-describedby') ?? '').split(' ')).toContain(w.get('[data-testid=key-cap-error]').attributes('id'))
    await input.setValue('')
    // Plans are named with their price in plain words; no market jargon.
    expect(w.findAll('[data-testid=key-plan-price]').map((p) => p.text())).toEqual(['Owners price accounts from 0.03× to 0.30× the standard price', 'Fixed price: 1× the standard price'])
    expect(w.text()).not.toMatch(/\b(ask|tier|group|rate factor|free price)\b/i)
    // A fixed-price plan needs no max price.
    await w.get('input[type=radio][value="4"]').setValue(true)
    expect(w.find('[data-testid=key-cap]').exists()).toBe(false)
  })

  it('two forms on one page keep separate radio groups (create + edit open together)', () => {
    i18n.global.locale.value = 'en'
    const Both = defineComponent({
      components: { KeyForm },
      setup: () => ({ groups: [ask, fixed], edited: key() }),
      template: '<div><KeyForm :groups="groups" :rates="{}" /><KeyForm :groups="groups" :rates="{}" :initial="edited" /></div>'
    })
    const w = mount(Both, { global: { plugins: [i18n] } })
    const forms = w.findAll('form')
    const nameA = forms[0].get('input[type=radio]').attributes('name')
    const nameB = forms[1].get('input[type=radio]').attributes('name')
    expect(nameA).toBeTruthy()
    expect(nameA).not.toBe(nameB)
    expect(forms[0].get('[data-testid=key-more]').attributes('aria-controls')).not.toBe(forms[1].get('[data-testid=key-more]').attributes('aria-controls'))
  })
})

describe('KeyForm editing', () => {
  it('a key without limits opens collapsed and saves unchanged values', async () => {
    const w = mountForm(key())
    expect(toggle(w).attributes('aria-expanded')).toBe('false')
    expect((w.get('[data-testid=key-name]').element as HTMLInputElement).value).toBe('laptop')
    expect((w.get('input[type=radio][value="4"]').element as HTMLInputElement).checked).toBe(true)
    // No expiry field when editing (as before).
    expect(limits(w).findAll('input[type=number]')).toHaveLength(5)
    await w.get('form').trigger('submit')
    const [v] = w.emitted('submit')![0] as [KeyFormValue]
    expect(v).toEqual({
      name: 'laptop', group_id: 4, quota: null, expires_in_days: null, max_concurrency: 5, rate_limit_5h: null, rate_limit_1d: null, rate_limit_7d: null,
      ip_whitelist: '', ip_blacklist: '', market_max_rate: null, resale_rate: null
    })
  })

  it('a key with a spending cap, a window cap or an IP list opens with its limits shown', () => {
    for (const over of [{ quota: 50 }, { max_concurrency: 2 }, { rate_limit_5h: 3 }, { rate_limit_1d: 1 }, { rate_limit_7d: 2 }, { ip_whitelist: ['1.2.3.4'] }, { ip_blacklist: ['5.6.7.8'] }]) {
      const w = mountForm(key(over as Partial<ApiKey>))
      expect(toggle(w).attributes('aria-expanded')).toBe('true')
      expect(limits(w).isVisible()).toBe(true)
      w.unmount()
    }
  })

  it('a key without a name (null from the server) opens with an empty name, not "null" or the default', () => {
    const w = mountForm(key({ name: null as unknown as string }))
    expect((w.get('[data-testid=key-name]').element as HTMLInputElement).value).toBe('')
  })

  it('the collapsed hint does not list expiry when editing (it cannot be changed there)', () => {
    const w = mountForm(key())
    expect(w.text()).toContain('Spending caps, concurrency and IP lists.')
    expect(w.text()).not.toMatch(/expiry/i)
    w.unmount()
    expect(mountForm().text()).toContain('expiry')
  })

  it('the default concurrency (5) alone keeps the limits collapsed', () => {
    const w = mountForm(key({ max_concurrency: 5 }))
    expect(toggle(w).attributes('aria-expanded')).toBe('false')
  })

  it('a fixed plan without a readable rate says — instead of failing', () => {
    const w = mountForm(undefined, [{ id: 4, name: 'Claude', platform: 'anthropic' } as Group])
    expect(w.get('[data-testid=key-plan-price]').text()).toBe('Fixed price: —× the standard price')
  })

  it('a stored value that fails its check (concurrency 0) opens the limits at once', () => {
    const w = mountForm(key({ max_concurrency: 0 }))
    expect(toggle(w).attributes('aria-expanded')).toBe('true')
    expect(w.find('[role=alert]').exists()).toBe(true)
  })
})

describe('KeyForm server refusals', () => {
  it('a refused concurrency opens the limits and says it next to the field (persistent alert, tied to the input)', () => {
    const w = mountForm(key(), [ask, fixed], 'en', { field: 'max_concurrency', text: 'Max concurrency must be between 1 and 1000.' })
    expect(toggle(w).attributes('aria-expanded')).toBe('true')
    expect(limits(w).isVisible()).toBe(true)
    const alert = limits(w).get('[data-testid=key-server-error]')
    expect(alert.attributes('role')).toBe('alert')
    expect(alert.text()).toBe('Max concurrency must be between 1 and 1000.')
    const input = limits(w).findAll('input[type=number]')[1] // spending cap, concurrency (no expiry when editing)
    expect(input.attributes('aria-invalid')).toBe('true')
    expect(input.attributes('aria-describedby')).toBe(alert.attributes('id'))
  })

  it('a refused IP list opens the limits and says it under the lists', () => {
    const w = mountForm(undefined, [fixed], 'en', { field: 'ip', text: 'bad ip' })
    expect(toggle(w).attributes('aria-expanded')).toBe('true')
    expect(limits(w).get('[data-testid=key-server-error]').text()).toBe('bad ip')
  })

  it('a refusal without a field is said above the buttons; a max price one next to the max price', () => {
    const a = mountForm(undefined, [fixed], 'en', { field: null, text: 'server said no' })
    expect(a.get('[data-testid=key-server-error]').text()).toBe('server said no')
    expect(toggle(a).attributes('aria-expanded')).toBe('false')
    a.unmount()
    const b = mountForm(undefined, [ask], 'en', { field: 'cap', text: 'too low' })
    expect(b.get('[data-testid=key-cap] [data-testid=key-server-error]').text()).toBe('too low')
    expect(b.get('[data-testid=key-cap-input]').attributes('aria-invalid')).toBe('true')
  })
})
