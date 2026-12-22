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

vi.mock('@/api', () => ({
  adminAPI: {
    settings: settingsApi,
    groups: { getAll: vi.fn().mockResolvedValue([]) }
  }
}))

vi.mock('@/stores', () => ({
  useAppStore: () => ({ showError: vi.fn(), showSuccess: vi.fn(), fetchPublicSettings: vi.fn() })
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
  RouterLink: true
}

function storedSettings(keyResale: boolean) {
  return {
    ...requiredSettingsAnswer(),
    registration_email_suffix_whitelist: [],
    default_subscriptions: [],
    custom_menu_items: [],
    api_endpoints: [],
    api_base_url: 'https://ccyou.dev',
    key_resale_enabled: keyResale
  }
}

async function mountView() {
  const w = mount(SettingsView, { global: { stubs } })
  await flushPromises()
  return w
}

describe('admin settings: per-key resale switch', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    settingsApi.getAdminApiKey.mockResolvedValue({ exists: false })
    settingsApi.getOverloadCooldownSettings.mockResolvedValue({ enabled: false, cooldown_minutes: 10 })
    settingsApi.getStatusNotice.mockResolvedValue(null)
  })

  it('reflects the stored value and sends the switch only when changed', async () => {
    settingsApi.getSettings.mockResolvedValue(storedSettings(true))
    settingsApi.updateSettings.mockImplementation(async (payload) => ({ ...storedSettings(true), ...payload }))
    const w = await mountView()
    const box = w.find('[data-testid=key-resale-enabled]')
    expect((box.element as HTMLInputElement).checked).toBe(true)

    await w.find('form').trigger('submit')
    await flushPromises()
    // Unchanged: not sent (the server keeps an omitted switch).
    expect(settingsApi.updateSettings.mock.calls[0][0]).not.toHaveProperty('key_resale_enabled')

    await box.setValue(false)
    await w.find('form').trigger('submit')
    await flushPromises()
    expect(settingsApi.updateSettings.mock.calls[1][0]).toMatchObject({ key_resale_enabled: false })
  })

  it('has English and Chinese texts', () => {
    expect(en.admin.settings.site.keyResale).toBeTruthy()
    expect(en.admin.settings.site.keyResaleHint).toBeTruthy()
    expect(zh.admin.settings.site.keyResale).toBeTruthy()
    expect(zh.admin.settings.site.keyResaleHint).toBeTruthy()
  })
})
