/**
 * The key form a first-time user can fill in: the 最高价 starts at the plan maximum (with a disclosure while
 * that default applies), shows its percent of the list price, warns above the plan maximum without blocking,
 * plan lines say what differs between plans, a disabled button always has its reason on screen, and the
 * resale choice sits under 可选限制 without ever being folded away while it matters.
 */
import { afterEach, describe, expect, it } from 'vitest'
import { enableAutoUnmount, mount } from '@vue/test-utils'
import { createPinia } from 'pinia'
import { i18n } from '@/i18n'
import KeyForm, { type KeyFormError, type KeyFormValue } from '../KeyForm.vue'
import type { ApiKey, Group } from '@/types'

const askBase = { platform: 'anthropic', rate_multiplier: 1, market_pricing: 'ask', market_ask_min: '0.0300', market_ask_max: '0.3000', market_ask_step: '0.0100', subscription_type: 'standard' }
const pro = { id: 1, name: 'Pro/Standard', ...askBase, model_rate_multipliers: {} } as unknown as Group
const max = { id: 2, name: 'Max/Premium', ...askBase, model_rate_multipliers: { 'claude-fable-*': 2.5 } } as unknown as Group
const wide = { id: 3, name: 'Wide', ...askBase, market_ask_max: '0.6000', model_rate_multipliers: {} } as unknown as Group
/** An ask plan whose range is not readable yet (a later plan read brings it). */
const noRange = { id: 4, name: 'Later', ...askBase, market_ask_min: null, market_ask_max: null, market_ask_step: null } as unknown as Group
const fixed = { id: 5, name: 'Fixed', platform: 'anthropic', rate_multiplier: 1, subscription_type: 'standard' } as unknown as Group

function key(over: Partial<ApiKey> = {}): ApiKey {
  return {
    id: 9, name: 'laptop', key: 'TEST_ONLY_' + 'AOG_KEY_9', group_id: 1, group: pro, status: 'active', quota: 0, quota_used: 0, max_concurrency: 5,
    rate_limit_5h: 0, rate_limit_1d: 0, rate_limit_7d: 0, ip_whitelist: [], ip_blacklist: [], market_max_rate: '0.1000', resale_rate: null,
    ...over
  } as unknown as ApiKey
}

enableAutoUnmount(afterEach)

function mountForm(
  opts: { groups?: Group[]; initial?: ApiKey; locale?: 'en' | 'zh'; resaleEnabled?: boolean; error?: KeyFormError | null; userDiscount?: boolean } = {}
) {
  i18n.global.locale.value = opts.locale ?? 'en'
  return mount(KeyForm, {
    props: {
      groups: opts.groups ?? [pro, max, wide, noRange, fixed],
      rates: {},
      initial: opts.initial,
      resaleEnabled: opts.resaleEnabled,
      error: opts.error ?? null,
      userDiscount: opts.userDiscount
    },
    // KeyForm sits in KeysView, which has the stores (the no-plan line links the help channel).
    global: { plugins: [i18n, createPinia()] },
    attachTo: document.body
  })
}
type W = ReturnType<typeof mountForm>
const capValue = (w: W) => (w.get('[data-testid=key-cap-input]').element as HTMLInputElement).value
const pick = (w: W, id: number) => w.get(`input[type=radio][value="${id}"]`).setValue(true)
const note = (w: W) => w.find('[data-testid=key-cap-default-note]')
const submitBtn = (w: W) => w.get('button[type=submit]').element as HTMLButtonElement
const limitsVisible = (w: W) => (w.get('[data-testid=key-limits]').element as HTMLElement).style.display !== 'none'
async function submit(w: W): Promise<KeyFormValue | undefined> {
  await w.get('form').trigger('submit')
  const e = w.emitted('submit')
  return e ? (e[e.length - 1][0] as KeyFormValue) : undefined
}

describe('最高价 default (plan maximum) for a new key', () => {
  it('starts at the plan maximum, follows the picked plan while unedited, and is sent normalised', async () => {
    const w = mountForm()
    expect(capValue(w)).toBe('0.3')
    await pick(w, 3)
    expect(capValue(w)).toBe('0.6')
    await pick(w, 1)
    expect(capValue(w)).toBe('0.3')
    expect((await submit(w))?.market_max_rate).toBe('0.3')
  })

  it('an edit stops the default: another plan keeps the typed value', async () => {
    const w = mountForm()
    await w.get('[data-testid=key-cap-input]').setValue('0.2')
    await pick(w, 3)
    expect(capValue(w)).toBe('0.2')
    // A later plan read does not move it either.
    await w.setProps({ groups: [pro, max, { ...wide, market_ask_max: '0.9000' } as Group, noRange, fixed] })
    expect(capValue(w)).toBe('0.2')
  })

  it('typing the same value as the maximum still counts as edited (the default note goes away)', async () => {
    const w = mountForm()
    await w.get('[data-testid=key-cap-input]').setValue('0.30')
    expect(note(w).exists()).toBe(false)
    await pick(w, 3)
    expect(capValue(w)).toBe('0.30')
  })

  it('clearing counts as edited: it stays empty, says why at once, and the save is blocked', async () => {
    const w = mountForm()
    await w.get('[data-testid=key-cap-input]').setValue('')
    expect(w.get('[data-testid=key-cap-error]').text()).toBe('Enter a max price.')
    expect(submitBtn(w).disabled).toBe(true)
    await pick(w, 3)
    expect(capValue(w)).toBe('')
    await w.setProps({ groups: [pro, max, { ...wide, market_ask_max: '0.5000' } as Group, noRange, fixed] })
    expect(capValue(w)).toBe('')
    expect(await submit(w)).toBeUndefined()
  })

  it('a plan without a readable range leaves the field empty and says why at once (no silent disabled button)', async () => {
    const w = mountForm()
    await pick(w, 4)
    expect(capValue(w)).toBe('')
    expect(w.get('[data-testid=key-cap-error]').text()).toBe('Enter a max price.')
    expect(submitBtn(w).disabled).toBe(true)
    expect(note(w).exists()).toBe(false)
  })

  it('a plan read for an old plan never fills the newly picked plan; a late read for the same plan fills it while unedited', async () => {
    const w = mountForm()
    expect(capValue(w)).toBe('0.3')
    await pick(w, 4)
    expect(capValue(w)).toBe('')
    // The old plan (1) changes its maximum: the field of plan 4 stays as it is.
    await w.setProps({ groups: [{ ...pro, market_ask_max: '0.5000' } as Group, max, wide, noRange, fixed] })
    expect(capValue(w)).toBe('')
    // Plan 4's own range arrives: unedited, so it fills.
    const later = { ...noRange, market_ask_min: '0.0300', market_ask_max: '0.4000', market_ask_step: '0.0100' } as Group
    await w.setProps({ groups: [{ ...pro, market_ask_max: '0.5000' } as Group, max, wide, later, fixed] })
    expect(capValue(w)).toBe('0.4')
    expect(note(w).exists()).toBe(true)
    // Same plan, maximum raised again while still unedited: follows it.
    await w.setProps({ groups: [pro, max, wide, { ...later, market_ask_max: '0.4500' } as Group, fixed] })
    expect(capValue(w)).toBe('0.45')
  })

  it('a fixed plan and back: the default comes back while unedited', async () => {
    const w = mountForm()
    await pick(w, 5)
    expect(w.find('[data-testid=key-cap]').exists()).toBe(false)
    expect(note(w).exists()).toBe(false)
    expect((await submit(w))?.market_max_rate).toBeNull()
    await pick(w, 2)
    expect(capValue(w)).toBe('0.3')
  })
})

describe('最高价 when editing a key: never overwritten', () => {
  it('keeps the stored value across plan reads and plan changes; no default note', async () => {
    const w = mountForm({ initial: key() })
    expect(capValue(w)).toBe('0.1')
    await w.setProps({ groups: [{ ...pro, market_ask_max: '0.5000' } as Group, max, wide, noRange, fixed] })
    expect(capValue(w)).toBe('0.1')
    await pick(w, 3)
    expect(capValue(w)).toBe('0.1')
    expect(note(w).exists()).toBe(false)
    // Unchanged: nothing sent for it.
    await pick(w, 1)
    expect((await submit(w))?.market_max_rate).toBeNull()
  })

  it('a key with no stored value is not filled in; the missing value is said at once', () => {
    const w = mountForm({ initial: key({ market_max_rate: null }) })
    expect(capValue(w)).toBe('')
    expect(w.get('[data-testid=key-cap-error]').text()).toBe('Enter a max price.')
    expect(submitBtn(w).disabled).toBe(true)
  })
})

describe('default note above the button', () => {
  it('shown only while the default applies (ZH and EN wording; never "the most you pay")', async () => {
    const w = mountForm({ locale: 'zh' })
    expect(note(w).text()).toBe('默认最高价涵盖本套餐所有号主定价。新会话先用便宜的号；便宜的没有空位时，也可能用到贵一些的。想省钱可以调低最高价。')
    await w.get('[data-testid=key-cap-input]').setValue('0.2')
    expect(note(w).exists()).toBe(false)
    const en = mountForm()
    expect(note(en).text()).toBe(
      'By default the max price covers every owner price in this plan. New sessions try cheaper accounts first; when those have no free slot, a pricier one may serve. Lower the max price to save money.'
    )
    expect(en.text()).not.toMatch(/most you (will )?pay/i)
  })

  it('placed above the create button', () => {
    const w = mountForm()
    const order = Array.from(w.element.querySelectorAll('[data-testid=key-cap-default-note], button[type=submit]'))
    expect(order.map((e) => (e as HTMLElement).tagName)).toEqual(['P', 'BUTTON'])
  })
})

describe('percent of the list price beside the field', () => {
  it('follows the typed multiple; nothing for empty, malformed or 0', async () => {
    const w = mountForm({ locale: 'zh' })
    const pct = () => w.find('[data-testid=key-cap-percent]')
    expect(pct().text()).toBe('= 官方价的 30%')
    await w.get('[data-testid=key-cap-input]').setValue('0.14')
    expect(pct().text()).toBe('= 官方价的 14%')
    await w.get('[data-testid=key-cap-input]').setValue('0.1234')
    expect(pct().text()).toBe('= 官方价的 12.34%')
    for (const bad of ['', 'abc', '1e3', '-0.1', '0', '0.12345']) {
      await w.get('[data-testid=key-cap-input]').setValue(bad)
      expect(pct().exists(), bad).toBe(false)
    }
    i18n.global.locale.value = 'en'
    await w.get('[data-testid=key-cap-input]').setValue('0.07')
    expect(pct().text()).toBe('= 7% of the official price')
  })

  it('the unit reads "× official price" / 「× 官方价」', () => {
    expect(mountForm().get('[data-testid=key-cap]').text()).toContain('× official price')
    expect(mountForm({ locale: 'zh' }).get('[data-testid=key-cap]').text()).toContain('× 官方价')
  })
})

describe('above the plan maximum', () => {
  it('warns inline, never blocks or cuts the value', async () => {
    const w = mountForm({ locale: 'zh' })
    await w.get('[data-testid=key-cap-input]').setValue('0.5')
    expect(w.get('[data-testid=key-cap-above-max]').text()).toBe(
      '高于本套餐的号主定价上限 0.30：目前和填 0.30 效果一样；以后套餐上限调高，这个 Key 会接受不高于 0.50 的定价。'
    )
    expect(w.find('[data-testid=key-cap-error]').exists()).toBe(false)
    expect(submitBtn(w).disabled).toBe(false)
    expect((await submit(w))?.market_max_rate).toBe('0.5')
    await w.get('[data-testid=key-cap-input]').setValue('0.3')
    expect(w.find('[data-testid=key-cap-above-max]').exists()).toBe(false)
  })

  it('below the plan minimum keeps the error; an invalid number gets the plan maximum as the example', async () => {
    const w = mountForm({ locale: 'zh' })
    await w.get('[data-testid=key-cap-input]').setValue('0.01')
    expect(w.get('[data-testid=key-cap-error]').text()).toBe('最高价不能低于这个套餐的最低价 0.03。')
    await w.get('[data-testid=key-cap-input]').setValue('abc')
    expect(w.get('[data-testid=key-cap-error]').text()).toBe('请输入大于 0 的数字，例如 0.30。')
    await pick(w, 3)
    expect(w.get('[data-testid=key-cap-error]').text()).toBe('请输入大于 0 的数字，例如 0.60。')
    await pick(w, 4)
    expect(w.get('[data-testid=key-cap-error]').text()).toBe('请输入大于 0 的数字。')
  })
})

describe('plan lines say what differs', () => {
  const line = (w: W, name: string) => {
    const o = w.findAll('[data-testid=key-plan-option]').find((x) => x.find('span.font-medium').text() === name)!
    return `${o.find('span.font-medium').text()} ${o.find('span.min-w-0').text().replace(/\s+/g, ' ').trim()}`
  }

  it('range as percents; model multiples only where the plan has them, with the example on the picked plan', async () => {
    const w = mountForm({ locale: 'zh' })
    expect(line(w, 'Pro/Standard')).toBe('Pro/Standard 号主定价：官方价的 3%–30%')
    expect(line(w, 'Max/Premium')).toBe('Max/Premium 号主定价：官方价的 3%–30% · Fable 按 2.5 倍计')
    await pick(w, 2)
    expect(line(w, 'Max/Premium')).toBe('Max/Premium 号主定价：官方价的 3%–30% · Fable 按 2.5 倍计（例：30% → 75%）')
    await w.get('[data-testid=key-cap-input]').setValue('0.14')
    expect(line(w, 'Max/Premium')).toBe('Max/Premium 号主定价：官方价的 3%–30% · Fable 按 2.5 倍计（例：14% → 35%）')
    // Without a usable 最高价 there is no example (never "0%").
    await w.get('[data-testid=key-cap-input]').setValue('abc')
    expect(line(w, 'Max/Premium')).toBe('Max/Premium 号主定价：官方价的 3%–30% · Fable 按 2.5 倍计')
    expect(w.get('[data-testid=key-model-rate-help]').text()).toBe('折前金额 = 标准价 × 成交价 × 模型倍率（标准价按本站价格表计算）。成交价是实际用到的那个号的号主定价。最终扣费以用量明细为准。')
  })

  it('the multiple comes from the plan data, not from the plan name', async () => {
    const w = mountForm({ groups: [{ ...max, model_rate_multipliers: { 'claude-fable-*': 3 } } as Group, { ...pro, name: 'Max lookalike' } as Group] })
    expect(line(w, 'Max/Premium')).toBe('Max/Premium Owner price: 3%–30% of the official price · Fable models count ×3 (e.g. 30% → 90%)')
    expect(line(w, 'Max lookalike')).toBe('Max lookalike Owner price: 3%–30% of the official price')
  })

  it('the example says it leaves the user discount out when one applies', async () => {
    const w = mountForm({ locale: 'zh', userDiscount: true })
    await pick(w, 2)
    expect(line(w, 'Max/Premium')).toContain('（例：30% → 75%，未计用户折扣）')
  })

  it('fixed plans keep their own wording (no percent)', () => {
    expect(line(mountForm({ locale: 'zh' }), 'Fixed')).toBe('Fixed 固定价：标准价的 1 倍')
  })
})

describe('a disabled button always has its reason on screen', () => {
  it('an emptied name says so', async () => {
    const w = mountForm()
    await w.get('[data-testid=key-name]').setValue('  ')
    expect(w.get('[data-testid=key-name-error]').text()).toBe('Enter a name.')
    expect(submitBtn(w).disabled).toBe(true)
  })
})

describe('resale choice under 可选限制', () => {
  it('a new key: the choice is inside the collapsed section, default "Use it myself"; the collapsed hint names it', async () => {
    const w = mountForm({ resaleEnabled: true })
    const mode = w.get('[data-testid=key-mode]')
    expect(w.get('[data-testid=key-limits]').element.contains(mode.element)).toBe(true)
    expect(limitsVisible(w)).toBe(false)
    expect((w.get('[data-testid=key-mode-self]').element as HTMLInputElement).checked).toBe(true)
    expect(w.text()).toContain('Who uses the key (default: you)')
    expect((await submit(w))?.resale_rate).toBeNull()
  })

  it('picking resale keeps the section open (the toggle cannot fold it away)', async () => {
    const w = mountForm({ resaleEnabled: true })
    await w.get('[data-testid=key-mode-resale]').setValue(true)
    expect(limitsVisible(w)).toBe(true)
    await w.get('[data-testid=key-more]').trigger('click')
    expect(limitsVisible(w)).toBe(true)
    expect(w.get('[data-testid=key-more]').attributes('aria-expanded')).toBe('true')
    // The missing multiple is said at once.
    expect(w.get('[data-testid=key-resale-error]').text()).toBe('Enter a resale price, e.g. 0.3.')
    expect(submitBtn(w).disabled).toBe(true)
    expect(w.get('[data-testid=key-resale]').text()).toContain('× standard price')
  })

  it('editing a resale key: the section is open with the resale block shown', () => {
    const w = mountForm({ initial: key({ resale_rate: '0.3000' }), resaleEnabled: true })
    expect(limitsVisible(w)).toBe(true)
    expect(w.get('[data-testid=key-resale]').isVisible()).toBe(true)
    expect(w.get('[data-testid=key-resale-mode]').text()).toBe('For resale · resale price: standard price ×0.3')
  })

  it('a resale plan that can no longer apply keeps the section open with the block, and blocks the save', async () => {
    const sub = { id: 6, name: 'Monthly', platform: 'anthropic', rate_multiplier: 1, subscription_type: 'subscription' } as unknown as Group
    const w = mountForm({ resaleEnabled: true, groups: [pro, sub] })
    await w.get('[data-testid=key-mode-resale]').setValue(true)
    await w.get('[data-testid=key-resale-input]').setValue('0.3')
    await w.get('[data-testid=key-more]').trigger('click')
    await pick(w, 6)
    expect(limitsVisible(w)).toBe(true)
    expect(w.get('[data-testid=key-resale-blocked]').isVisible()).toBe(true)
    expect(await submit(w)).toBeUndefined()
  })

  it('a resale refusal opens the section, is said there, and blocks sending the same again until something changes', async () => {
    const w = mountForm({ resaleEnabled: true })
    await w.get('[data-testid=key-mode-resale]').setValue(true)
    await w.get('[data-testid=key-resale-input]').setValue('0.3')
    const first = await submit(w)
    expect(first?.resale_rate).toBe('0.3')
    expect(first?.group_id).toBe(1)
    await w.setProps({ error: { field: 'resale', code: 'KEY_RESALE_RATE_INVALID', text: 'Invalid resale multiple.' } })
    expect(limitsVisible(w)).toBe(true)
    expect(w.get('[data-testid=key-resale] [data-testid=key-server-error]').text()).toBe('Invalid resale multiple.')
    expect(submitBtn(w).disabled).toBe(true)
    await w.get('form').trigger('submit')
    expect(w.emitted('submit')).toHaveLength(1)
    // The same multiple written differently is still the same request.
    await w.get('[data-testid=key-resale-input]').setValue('0.30')
    expect(submitBtn(w).disabled).toBe(true)
    // Changing the multiple (or the plan, or the mode) lifts the block; the new snapshot is what is sent.
    await w.get('[data-testid=key-resale-input]').setValue('0.4')
    expect(submitBtn(w).disabled).toBe(false)
    expect((await submit(w))?.resale_rate).toBe('0.4')
  })

  it('"resale turned off" never locks the form: sending again is allowed (the settings read decides)', async () => {
    const w = mountForm({ resaleEnabled: true })
    await w.get('[data-testid=key-mode-resale]').setValue(true)
    await w.get('[data-testid=key-resale-input]').setValue('0.3')
    await submit(w)
    await w.setProps({ error: { field: 'resale', code: 'KEY_RESALE_DISABLED', text: 'Resale is turned off.' } })
    expect(limitsVisible(w)).toBe(true)
    expect(submitBtn(w).disabled).toBe(false)
    // Still off after the read: blocked with its own reason, and never sent as a normal key.
    await w.setProps({ resaleEnabled: false })
    expect(w.get('[data-testid=key-resale-blocked]').isVisible()).toBe(true)
    expect(submitBtn(w).disabled).toBe(true)
  })

  it('a resale refusal while "Use it myself" is picked still opens the section so the choice is visible', async () => {
    const w = mountForm({ resaleEnabled: true, error: { field: 'resale', text: 'Resale is turned off.' } })
    expect(limitsVisible(w)).toBe(true)
    expect(w.get('[data-testid=key-mode]').isVisible()).toBe(true)
  })
})

describe('independent review fixes', () => {
  const line = (w: W, name: string) => {
    const o = w.findAll('[data-testid=key-plan-option]').find((x) => x.find('span.font-medium').text() === name)!
    return `${o.find('span.font-medium').text()} ${o.find('span.min-w-0').text().replace(/\s+/g, ' ').trim()}`
  }
  async function refuse(w: W, code: string) {
    await w.setProps({ error: { field: 'resale', code, text: `refused ${code}` } })
  }
  async function resaleSent(w: W, rate = '0.3') {
    await w.get('[data-testid=key-mode-resale]').setValue(true)
    await w.get('[data-testid=key-resale-input]').setValue(rate)
    expect((await submit(w))?.resale_rate).toBe(rate)
  }
  const refusalText = (w: W) => w.findAll('[data-testid=key-server-error]').map((e) => e.text())

  it('KEY_RESALE_GROUP_UNSUPPORTED: only another plan (or "Use it myself") lifts it; a new multiple does not', async () => {
    const w = mountForm({ resaleEnabled: true })
    await resaleSent(w)
    await refuse(w, 'KEY_RESALE_GROUP_UNSUPPORTED')
    await w.get('[data-testid=key-resale-input]').setValue('0.4')
    expect(submitBtn(w).disabled).toBe(true)
    expect(refusalText(w)).toContain('refused KEY_RESALE_GROUP_UNSUPPORTED')
    await pick(w, 2)
    expect(submitBtn(w).disabled).toBe(false)
    expect(refusalText(w)).not.toContain('refused KEY_RESALE_GROUP_UNSUPPORTED')
    await pick(w, 1)
    await w.get('[data-testid=key-mode-self]').setValue(true)
    expect(submitBtn(w).disabled).toBe(false)
    expect(refusalText(w)).toEqual([])
  })

  it('KEY_RESALE_RATE_INVALID: only another multiple (or "Use it myself") lifts it; another plan does not', async () => {
    const w = mountForm({ resaleEnabled: true })
    await resaleSent(w)
    await refuse(w, 'KEY_RESALE_RATE_INVALID')
    await pick(w, 2)
    expect(submitBtn(w).disabled).toBe(true)
    expect(refusalText(w)).toContain('refused KEY_RESALE_RATE_INVALID')
    await w.get('[data-testid=key-resale-input]').setValue('0.30')
    expect(submitBtn(w).disabled).toBe(true)
    await w.get('[data-testid=key-resale-input]').setValue('0.4')
    expect(submitBtn(w).disabled).toBe(false)
    expect(refusalText(w)).toEqual([])
  })

  it('KEY_RESALE_DISABLED: blocked while the page holds resale off (checking / failed with 重试); lifted only when it says on', async () => {
    const w = mountForm({ resaleEnabled: true, locale: 'zh' })
    await resaleSent(w)
    await refuse(w, 'KEY_RESALE_DISABLED')
    await w.setProps({ resaleEnabled: false, resaleHold: 'checking' })
    expect(w.get('[data-testid=key-resale-hold]').text()).toBe('正在重新确认本站是否开放转卖…')
    expect(submitBtn(w).disabled).toBe(true)
    await w.setProps({ resaleHold: 'failed' })
    expect(w.get('[data-testid=key-resale-hold]').text()).toContain('没能确认本站是否开放转卖')
    await w.get('[data-testid=key-resale-recheck]').trigger('click')
    expect(w.emitted('recheck-resale')).toHaveLength(1)
    expect(submitBtn(w).disabled).toBe(true)
    // A successful read says on: the refusal is gone and the same request may be sent again.
    await w.setProps({ resaleEnabled: true, resaleHold: null })
    expect(refusalText(w)).toEqual([])
    expect((await submit(w))?.resale_rate).toBe('0.3')
  })

  it('a free model (multiple 0) keeps its line but gets no "→ 0%" example', async () => {
    const free = { ...max, id: 8, name: 'Free', model_rate_multipliers: { 'claude-fable-*': 2.5, 'claude-haiku-*': 0 } } as unknown as Group
    const w = mountForm({ groups: [free], locale: 'zh' })
    expect(line(w, 'Free')).toBe('Free 号主定价：官方价的 3%–30% · Fable 按 2.5 倍计（例：30% → 75%） · Haiku 按 0 倍计')
    expect(w.text()).not.toContain('0%）')
  })

  it('a max price above the plan maximum: the example uses the price the key can actually meet; the field and the request keep the typed value', async () => {
    const w = mountForm({ locale: 'zh' })
    await pick(w, 2)
    await w.get('[data-testid=key-cap-input]').setValue('1')
    expect(line(w, 'Max/Premium')).toBe('Max/Premium 号主定价：官方价的 3%–30% · Fable 按 2.5 倍计（例：30% → 75%）')
    expect(w.get('[data-testid=key-cap-percent]').text()).toBe('= 官方价的 100%')
    expect((w.get('[data-testid=key-cap-input]').element as HTMLInputElement).value).toBe('1')
    expect((await submit(w))?.market_max_rate).toBe('1')
  })

  it('the picked plan going away blocks creating with "pick again"; an empty list says no plan; picking again restores the draft', async () => {
    const w = mountForm({ resaleEnabled: true, locale: 'zh' })
    await pick(w, 2)
    await w.get('[data-testid=key-cap-input]').setValue('0.2')
    await w.get('[data-testid=key-mode-resale]').setValue(true)
    await w.get('[data-testid=key-resale-input]').setValue('0.3')
    await w.setProps({ groups: [pro, wide] })
    expect(w.get('[data-testid=key-plan-missing]').text()).toBe('这个套餐已不在列表里，请重新选择套餐。')
    expect(w.get('[data-testid=key-resale-blocked]').text()).toContain('请先重新选择套餐；这个 Key 仍按转卖创建。')
    expect(await submit(w)).toBeUndefined()
    await w.setProps({ groups: [] })
    expect(w.get('[data-testid=key-plan-missing]').text()).toBe('当前没有可用的套餐。请联系站点管理员。')
    expect(submitBtn(w).disabled).toBe(true)
    await w.setProps({ groups: [pro, max] })
    expect(w.find('[data-testid=key-plan-missing]').exists()).toBe(false)
    const v = await submit(w)
    expect(v).toMatchObject({ group_id: 2, market_max_rate: '0.2', resale_rate: '0.3' })
  })

  it('an edited key on a plan off the list (kept as its own option) is not "missing"', () => {
    const gone = { ...pro, id: 40, name: 'Gone' } as Group
    const w = mountForm({ groups: [pro], initial: key({ group_id: 40, group: gone }) })
    expect(w.find('[data-testid=key-plan-missing]').exists()).toBe(false)
    expect(submitBtn(w).disabled).toBe(false)
  })

  it('a new key waits for the plan rates: loading says so, a failure offers 重试; an edit is not held', async () => {
    const w = mountForm({ locale: 'zh' })
    await w.setProps({ ratesState: 'loading' })
    expect(w.get('[data-testid=key-rates-state]').text()).toBe('正在读取你的套餐倍率…')
    expect(submitBtn(w).disabled).toBe(true)
    await w.setProps({ ratesState: 'failed' })
    expect(w.get('[data-testid=key-rates-state]').text()).toContain('没能读取你的套餐倍率，暂时不能创建。')
    await w.get('[data-testid=key-rates-retry]').trigger('click')
    expect(w.emitted('retry-rates')).toHaveLength(1)
    await w.setProps({ ratesState: 'ok' })
    expect(w.find('[data-testid=key-rates-state]').exists()).toBe(false)
    expect(submitBtn(w).disabled).toBe(false)
    const edit = mountForm({ initial: key() })
    await edit.setProps({ ratesState: 'failed' })
    expect(edit.find('[data-testid=key-rates-state]').exists()).toBe(false)
  })

  it('a page-wide save in progress says so on the button', async () => {
    const w = mountForm({ locale: 'zh' })
    await w.setProps({ busy: true })
    expect(w.get('button[type=submit]').text()).toBe('正在保存…')
    expect(submitBtn(w).disabled).toBe(true)
  })

  it('the 可选限制 toggle is disabled while the section is held open (no dead control)', async () => {
    const w = mountForm({ initial: key({ resale_rate: '0.3000' }) })
    const t = w.get('[data-testid=key-more]')
    expect((t.element as HTMLButtonElement).disabled).toBe(true)
    expect(t.attributes('aria-expanded')).toBe('true')
    const n = mountForm()
    expect((n.get('[data-testid=key-more]').element as HTMLButtonElement).disabled).toBe(false)
  })
})

describe('confirm-round fixes', () => {
  it('an existing key never bound to a plan can still be saved with no plan listed; a new key with no plan is still blocked', async () => {
    const w = mountForm({ groups: [], initial: key({ group_id: null, group: null, market_max_rate: null }) as ApiKey })
    await w.get('[data-testid=key-name]').setValue('renamed')
    expect(w.find('[data-testid=key-plan-missing]').exists()).toBe(false)
    expect(submitBtn(w).disabled).toBe(false)
    expect(await submit(w)).toMatchObject({ name: 'renamed', group_id: null, market_max_rate: null })
    const n = mountForm({ groups: [], locale: 'zh' })
    expect(n.get('[data-testid=key-plan-missing]').text()).toBe('当前没有可用的套餐。请联系站点管理员。')
    expect(await submit(n)).toBeUndefined()
  })

  it('a fresh form while resale is held says why the choice is missing (outside the fold) and offers 重试 after a failed read', async () => {
    const w = mountForm({ resaleEnabled: false, locale: 'zh' })
    await w.setProps({ resaleHold: 'failed' } as never)
    expect(w.find('[data-testid=key-mode]').exists()).toBe(false)
    const hold = w.get('[data-testid=key-resale-hold]')
    expect(hold.isVisible()).toBe(true)
    expect(w.get('[data-testid=key-limits]').element.contains(hold.element)).toBe(false)
    expect(hold.text()).toContain('没能确认本站是否开放转卖')
    await w.get('[data-testid=key-resale-recheck]').trigger('click')
    expect(w.emitted('recheck-resale')).toHaveLength(1)
    // A normal key can still be created meanwhile.
    expect(submitBtn(w).disabled).toBe(false)
  })
})
