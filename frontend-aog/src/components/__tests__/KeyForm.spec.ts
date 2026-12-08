import { describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'
import { i18n } from '@/i18n'
import KeyForm, { type KeyFormValue } from '../KeyForm.vue'
import type { ApiKey, Group } from '@/types'

const group = { id: 2, name: 'Claude', platform: 'anthropic', rate_multiplier: 0.8 } as Group
const existing = {
  id: 9,
  name: 'laptop',
  group_id: 2,
  quota: 50,
  max_concurrency: 5,
  rate_limit_5h: 3,
  rate_limit_1d: 0,
  rate_limit_7d: 0,
  ip_whitelist: [],
  ip_blacklist: []
} as unknown as ApiKey

/** "name · price" of every plan option (radios). */
function planOptions(w: ReturnType<typeof mountForm>): string[] {
  return w.findAll('[data-testid=key-plan-option]').map((o) => {
    const price = o.find('[data-testid=key-plan-price]')
    return price.exists() ? `${o.find('span.font-medium').text()} · ${price.text()}` : o.find('span.font-medium').text()
  })
}

function mountForm(initial?: ApiKey) {
  return mount(KeyForm, { props: { groups: [group], rates: {}, initial }, global: { plugins: [i18n] } })
}

describe('KeyForm numeric fields', () => {
  it('turns a cleared number input into null instead of an empty string', async () => {
    const w = mountForm(existing)
    const quota = w.findAll('input[type=number]')[0]
    await quota.setValue('')
    await w.find('form').trigger('submit')
    const [value] = w.emitted('submit')![0] as [KeyFormValue]
    expect(value.quota).toBeNull()
    expect(value.rate_limit_5h).toBe(3)
  })

  it('blocks submit for negative or fractional values where integers are required', async () => {
    const w = mountForm()
    await w.find('[data-testid=key-name]').setValue('k')
    const inputs = w.findAll('input[type=number]')
    await inputs[2].setValue('2.5') // max concurrency
    await w.find('form').trigger('submit')
    expect(w.emitted('submit')).toBeUndefined()
    expect(w.find('[role=alert]').exists()).toBe(true)

    await inputs[2].setValue('3')
    await inputs[0].setValue('-1') // quota
    await w.find('form').trigger('submit')
    expect(w.emitted('submit')).toBeUndefined()

    await inputs[0].setValue('12.5')
    await w.find('form').trigger('submit')
    const [value] = w.emitted('submit')![0] as [KeyFormValue]
    expect(value).toMatchObject({ name: 'k', quota: 12.5, max_concurrency: 3, expires_in_days: null })
  })
})

describe('KeyForm groups', () => {
  it('shows no platform names in the group picker', () => {
    const w = mountForm()
    const options = planOptions(w)
    expect(options).toHaveLength(1)
    expect(options[0]).toMatch(/^Claude · /)
    expect(options[0]).not.toMatch(/anthropic/i)
    expect(w.findAll('input[type=radio]')).toHaveLength(1)
  })

  it('keeps a key bound to a group outside the picker on its group when saving', async () => {
    const other = { ...existing, group_id: 5, group: { id: 5, name: 'OpenAI Codex', platform: 'openai' } } as unknown as ApiKey
    const w = mountForm(other)
    expect(planOptions(w)[0]).toBe(i18n.global.t('keys.otherGroup'))
    expect((w.find('input[type=radio][value="5"]').element as HTMLInputElement).checked).toBe(true)
    expect(w.text()).not.toMatch(/openai/i)
    await w.find('form').trigger('submit')
    const [value] = w.emitted('submit')![0] as [KeyFormValue]
    expect(value.group_id).toBe(5)
  })
})

describe('KeyForm group picker', () => {
  it('shows the hosting fee for hosted groups and ignores user overrides there', () => {
    const groups = [
      { id: 2, name: 'Claude', platform: 'anthropic', rate_multiplier: 0.8 },
      { id: 3, name: 'Mine', platform: 'anthropic', rate_multiplier: 1.2, hosted_usage_enabled: true },
      { id: 4, name: 'Mine free', platform: 'anthropic', rate_multiplier: 0, hosted_usage_enabled: true }
    ] as Group[]
    i18n.global.locale.value = 'zh'
    const w = mount(KeyForm, { props: { groups, rates: { 2: 0.5, 3: 0.5, 4: 0.5 } }, global: { plugins: [i18n] } })
    const options = planOptions(w)
    // The user override (0.5) applies to a normal group, in plain words.
    expect(options).toContain('Claude · 固定价：标准价的 0.5 倍')
    // The hosting group's real name is an admin identifier; owners see 我的托管号.
    expect(options).toContain('我的托管号 · 托管服务费 1.2× 标准价')
    expect(options).toContain('我的托管号 · 自有账号托管 · 不扣费')
    expect(options.some((o) => o.startsWith('Mine'))).toBe(false)
  })
})

describe('KeyForm name length (characters, as the server counts)', () => {
  it('accepts 100 CJK characters and 51 emoji; 101 characters shows the field error and blocks submit', async () => {
    i18n.global.locale.value = 'zh'
    const w = mountForm()
    const name = w.get('[data-testid=key-name]')
    expect(name.attributes('maxlength')).toBeUndefined() // the native limit counts UTF-16 units
    await name.setValue('中'.repeat(100))
    expect(w.find('[data-testid=key-name-error]').exists()).toBe(false)
    await w.find('form').trigger('submit')
    expect((w.emitted('submit')![0] as [KeyFormValue])[0].name).toBe('中'.repeat(100))

    await name.setValue('😀'.repeat(51)) // 102 UTF-16 units, 51 characters
    expect(w.find('[data-testid=key-name-error]').exists()).toBe(false)

    await name.setValue('中'.repeat(101))
    expect(w.get('[data-testid=key-name-error]').text()).toBe('名称最多 100 个字符。')
    expect(name.attributes('aria-invalid')).toBe('true')
    await w.find('form').trigger('submit')
    expect(w.emitted('submit')).toHaveLength(1)
    expect(w.get('button[type=submit]').attributes('disabled')).toBeDefined()
    i18n.global.locale.value = 'en'
  })

  it('a server refusal for the name is said under the name field', () => {
    const w = mount(KeyForm, {
      props: { groups: [group], rates: {}, error: { field: 'name', text: 'The name can have at most 100 characters.' } },
      global: { plugins: [i18n] }
    })
    expect(w.get('[data-testid=key-name-error]').text()).toBe('The name can have at most 100 characters.')
    expect(w.find('[data-testid=key-server-error]').exists()).toBe(false)
  })
})
