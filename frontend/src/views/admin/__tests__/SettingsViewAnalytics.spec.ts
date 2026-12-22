import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'

import en from '@/i18n/locales/en'
import zh from '@/i18n/locales/zh'

const settingsApi = vi.hoisted(() => ({
  getSettings: vi.fn(),
  updateSettings: vi.fn(),
  getAdminApiKey: vi.fn(),
  getOverloadCooldownSettings: vi.fn(),
  getStatusNotice: vi.fn(),
  updateStatusNotice: vi.fn(),
  clearStatusNotice: vi.fn()
}))
const app = vi.hoisted(() => ({ showError: vi.fn(), showSuccess: vi.fn(), fetchPublicSettings: vi.fn() }))

vi.mock('@/api', () => ({
  adminAPI: {
    settings: settingsApi,
    groups: { getAll: vi.fn().mockResolvedValue([]) }
  }
}))

vi.mock('@/stores', () => ({
  useAppStore: () => app
}))

vi.mock('@/stores/adminSettings', () => ({
  useAdminSettingsStore: () => ({ fetch: vi.fn() })
}))

vi.mock('@/composables/useClipboard', () => ({
  useClipboard: () => ({ copyToClipboard: vi.fn() })
}))

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return { ...actual, useI18n: () => ({ t: (key: string) => key }) }
})

import SettingsView from '../SettingsView.vue'
import { requiredSettingsAnswer } from './settingsAnswerFixture'

const stubs = {
  AppLayout: { template: '<div><slot /></div>' },
  Icon: true,
  Select: true,
  GroupBadge: true,
  GroupOptionItem: true,
  Toggle: true,
  SocialOAuthSettingsCard: true,
  ImageUpload: true,
  AntigravitySwitchesSettings: true,
  ChatGPTBillingSettings: true,
  JevSettings: true,
  BackupSettings: true,
  StatusNoticeSettings: true,
  RouterLink: true
}

const GA = 'G-TEST1234'
const CF = '0123456789abcdef0123456789abcdef'

function stored(analytics?: { ga?: string; cf?: string }) {
  const s: Record<string, unknown> = {
    ...requiredSettingsAnswer(),
    registration_email_suffix_whitelist: [],
    default_subscriptions: [],
    custom_menu_items: [],
    api_endpoints: [],
    api_base_url: 'https://ccyou.dev'
  }
  if (analytics?.ga !== undefined) s.analytics_ga_measurement_id = analytics.ga
  if (analytics?.cf !== undefined) s.analytics_cf_beacon_token = analytics.cf
  return s
}

async function mountView() {
  const w = mount(SettingsView, { global: { stubs } })
  await flushPromises()
  return w
}

async function save(w: Awaited<ReturnType<typeof mountView>>) {
  await w.find('form').trigger('submit')
  await flushPromises()
}

const gaInput = (w: Awaited<ReturnType<typeof mountView>>) => w.find('[data-testid=analytics-ga-id]')
const cfInput = (w: Awaited<ReturnType<typeof mountView>>) => w.find('[data-testid=analytics-cf-token]')
const sent = (i: number) => settingsApi.updateSettings.mock.calls[i][0]

describe('admin settings: visitor analytics', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    settingsApi.getAdminApiKey.mockResolvedValue({ exists: false })
    settingsApi.getOverloadCooldownSettings.mockResolvedValue({ enabled: false, cooldown_minutes: 10 })
    settingsApi.getStatusNotice.mockResolvedValue(null)
  })

  it('shows the stored values and never sends them untouched', async () => {
    settingsApi.getSettings.mockResolvedValue(stored({ ga: GA, cf: CF }))
    settingsApi.updateSettings.mockImplementation(async (payload) => ({ ...stored({ ga: GA, cf: CF }), ...payload }))
    const w = await mountView()
    expect((gaInput(w).element as HTMLInputElement).value).toBe(GA)
    expect((cfInput(w).element as HTMLInputElement).value).toBe(CF)
    await save(w)
    expect(sent(0)).not.toHaveProperty('analytics_ga_measurement_id')
    expect(sent(0)).not.toHaveProperty('analytics_cf_beacon_token')
  })

  it('sends edited values normalized like the server, then treats the saved values as unchanged', async () => {
    settingsApi.getSettings.mockResolvedValue(stored({ ga: '', cf: '' }))
    settingsApi.updateSettings.mockImplementation(async (payload) => ({ ...stored({ ga: '', cf: '' }), ...payload }))
    const w = await mountView()
    await gaInput(w).setValue('  g-test1234 ')
    await cfInput(w).setValue(` ${CF.toUpperCase()} `)
    await save(w)
    expect(sent(0)).toMatchObject({ analytics_ga_measurement_id: GA, analytics_cf_beacon_token: CF })
    await save(w)
    expect(sent(1)).not.toHaveProperty('analytics_ga_measurement_id')
    expect(sent(1)).not.toHaveProperty('analytics_cf_beacon_token')
  })

  it('sends only the edited one; clearing sends an empty string', async () => {
    settingsApi.getSettings.mockResolvedValue(stored({ ga: GA, cf: CF }))
    settingsApi.updateSettings.mockImplementation(async (payload) => ({ ...stored({ ga: GA, cf: CF }), ...payload }))
    const w = await mountView()
    await cfInput(w).setValue('  ')
    await save(w)
    expect(sent(0)).toMatchObject({ analytics_cf_beacon_token: '' })
    expect(sent(0)).not.toHaveProperty('analytics_ga_measurement_id')
  })

  it('refuses malformed values without calling the API', async () => {
    settingsApi.getSettings.mockResolvedValue(stored({ ga: '', cf: '' }))
    const w = await mountView()
    for (const bad of ['G-abc"><script>', 'UA-12345-1', 'G-ABC', 'G-TEST 1234', 'G-ABCDEFGHIJ01234567890']) {
      await gaInput(w).setValue(bad)
      await save(w)
    }
    expect(app.showError).toHaveBeenCalledWith('admin.settings.site.analyticsGaIdInvalid')
    await gaInput(w).setValue('')
    for (const bad of [CF.slice(1), CF + '0', CF.slice(1) + 'g', `${CF}"`]) {
      await cfInput(w).setValue(bad)
      await save(w)
    }
    expect(app.showError).toHaveBeenCalledWith('admin.settings.site.analyticsCfTokenInvalid')
    expect(settingsApi.updateSettings).not.toHaveBeenCalled()
  })

  it('an older server without the fields: the empty inputs are not sent', async () => {
    settingsApi.getSettings.mockResolvedValue(stored())
    settingsApi.updateSettings.mockImplementation(async (payload) => ({ ...stored(), ...payload }))
    const w = await mountView()
    await save(w)
    expect(sent(0)).not.toHaveProperty('analytics_ga_measurement_id')
    expect(sent(0)).not.toHaveProperty('analytics_cf_beacon_token')
  })

  it('has English and Chinese texts', () => {
    for (const key of ['analyticsGaId', 'analyticsGaIdHint', 'analyticsGaIdInvalid', 'analyticsCfToken', 'analyticsCfTokenHint', 'analyticsCfTokenInvalid'] as const) {
      expect(en.admin.settings.site[key], key).toBeTruthy()
      expect(zh.admin.settings.site[key], key).toBeTruthy()
    }
    expect(zh.admin.settings.site.analyticsGaId).toBe('Google Analytics 衡量 ID')
    expect(zh.admin.settings.site.analyticsCfToken).toBe('Cloudflare Web Analytics 令牌')
  })
})
