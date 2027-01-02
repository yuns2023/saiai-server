import { describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { i18n } from '@/i18n'
import KeyForm, { type KeyFormValue } from '../KeyForm.vue'
import { useAppStore } from '@/stores/app'
import type { ApiKey, Group, PublicSettings } from '@/types'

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
  it('keeps a flat layout when all offered plans share one platform', () => {
    const w = mountForm()
    const options = planOptions(w)
    expect(options).toHaveLength(1)
    expect(options[0]).toMatch(/^Claude · /)
    expect(options[0]).not.toMatch(/anthropic/i)
    expect(w.findAll('[data-testid^=key-plan-section-header-]')).toHaveLength(0)
    expect(w.findAll('input[type=radio]')).toHaveLength(1)
  })

  it('groups plans under a platform segmented control in PLATFORM_ORDER when 2+ platforms are offered, links default name until edited, and keeps edited key platform selected', async () => {
    const groups = [
      { id: 10, name: 'Grok Std', platform: 'grok', rate_multiplier: 1 },
      { id: 11, name: 'Codex Std', platform: 'openai', rate_multiplier: 1 },
      { id: 12, name: 'Claude Std', platform: 'anthropic', rate_multiplier: 1 },
      { id: 13, name: 'AGY Std', platform: 'antigravity', rate_multiplier: 1 }
    ] as Group[]
    const w = mount(KeyForm, { props: { groups, rates: {} }, global: { plugins: [i18n] } })
    const buttons = w.findAll('[data-testid^=key-plan-platform-]')
    expect(buttons.map((el) => el.text())).toEqual(['Claude Code', 'Codex', 'Antigravity', 'Grok'])
    // Only the active platform's plans are rendered.
    expect(planOptions(w)).toHaveLength(1)
    expect(planOptions(w)[0]).toMatch(/^Claude Std · /)
    expect((w.get('[data-testid=key-name]').element as HTMLInputElement).value).toBe('Claude Key')

    // Switching platform switches visible plans, selects its first plan, and updates the untouched default name.
    await w.get('[data-testid=key-plan-platform-openai]').trigger('click')
    expect(planOptions(w)[0]).toMatch(/^Codex Std · /)
    expect((w.get('[data-testid=key-name]').element as HTMLInputElement).value).toBe('Codex Key')

    // Once the user edits the name, switching platforms keeps the typed name.
    await w.get('[data-testid=key-name]').setValue('My Custom Key')
    await w.get('[data-testid=key-plan-platform-grok]').trigger('click')
    expect(planOptions(w)[0]).toMatch(/^Grok Std · /)
    expect((w.get('[data-testid=key-name]').element as HTMLInputElement).value).toBe('My Custom Key')

    // Editing an existing key opens on its own platform and keeps its name.
    const editKey = { ...existing, name: 'my-codex', group_id: 11, group: groups[1] } as unknown as ApiKey
    const edit = mount(KeyForm, { props: { groups, rates: {}, initial: editKey }, global: { plugins: [i18n] } })
    expect(edit.get('[data-testid=key-plan-platform-openai]').attributes('aria-pressed')).toBe('true')
    expect(planOptions(edit)[0]).toMatch(/^Codex Std · /)
    expect((edit.get('[data-testid=key-name]').element as HTMLInputElement).value).toBe('my-codex')
  })

  it('keeps a key bound to a disabled or retired platform on a neutral otherGroup option when saving', async () => {
    const pinia = createPinia()
    setActivePinia(pinia)
    useAppStore().settings = { antigravity_user_visible_enabled: false } as PublicSettings
    const other = { ...existing, group_id: 5, group: { id: 5, name: 'AGY Secret', platform: 'antigravity' } } as unknown as ApiKey
    const w = mount(KeyForm, { props: { groups: [group], rates: {}, initial: other }, global: { plugins: [pinia, i18n] } })
    expect(planOptions(w)[0]).toBe(i18n.global.t('keys.otherGroup'))
    expect((w.find('input[type=radio][value="5"]').element as HTMLInputElement).checked).toBe(true)
    expect(w.text()).not.toContain('AGY Secret')
    await w.find('form').trigger('submit')
    const [value] = w.emitted('submit')![0] as [KeyFormValue]
    expect(value.group_id).toBe(5)

    // Turning the switch on lets an off-list Antigravity group keep its own name.
    useAppStore().settings = { antigravity_user_visible_enabled: true } as PublicSettings
    await w.vm.$nextTick()
    expect(planOptions(w)[0]).toBe('AGY Secret')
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
