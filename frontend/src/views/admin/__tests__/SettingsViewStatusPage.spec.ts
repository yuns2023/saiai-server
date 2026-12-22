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

function storedSettings(statusPage: boolean) {
  return {
    ...requiredSettingsAnswer(),
    registration_email_suffix_whitelist: [],
    default_subscriptions: [],
    custom_menu_items: [],
    api_endpoints: [],
    api_base_url: 'https://ccyou.dev',
    status_page_enabled: statusPage
  }
}

async function mountView() {
  const w = mount(SettingsView, { global: { stubs } })
  await flushPromises()
  return w
}

describe('admin settings: public status page', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    settingsApi.getAdminApiKey.mockResolvedValue({ exists: false })
    settingsApi.getOverloadCooldownSettings.mockResolvedValue({ enabled: false, cooldown_minutes: 10 })
    settingsApi.getStatusNotice.mockResolvedValue(null)
    settingsApi.updateSettings.mockImplementation(async (payload) => ({ ...storedSettings(false), ...payload }))
  })

  it('sends the switch only when it changed', async () => {
    settingsApi.getSettings.mockResolvedValue(storedSettings(true))
    settingsApi.updateSettings.mockImplementation(async (payload) => ({ ...storedSettings(true), ...payload }))
    const w = await mountView()
    const box = w.find('[data-testid=status-page-enabled]')
    expect((box.element as HTMLInputElement).checked).toBe(true)

    await w.find('form').trigger('submit')
    await flushPromises()
    // Unchanged: not sent (the server keeps an omitted switch).
    expect(settingsApi.updateSettings.mock.calls[0][0]).not.toHaveProperty('status_page_enabled')

    await box.setValue(false)
    await w.find('form').trigger('submit')
    await flushPromises()
    expect(settingsApi.updateSettings.mock.calls[1][0]).toMatchObject({ status_page_enabled: false })
    // The notice has its own route: the settings save never sends it.
    expect(settingsApi.updateSettings.mock.calls[1][0]).not.toHaveProperty('status_notice')
    expect(settingsApi.updateStatusNotice).not.toHaveBeenCalled()
  })

  it('sends the availability switch only when it changed', async () => {
    settingsApi.getSettings.mockResolvedValue({ ...storedSettings(true), status_availability_enabled: false })
    settingsApi.updateSettings.mockImplementation(async (payload) => ({ ...storedSettings(true), status_availability_enabled: false, ...payload }))
    const w = await mountView()
    const box = w.find('[data-testid=status-availability-enabled]')
    expect((box.element as HTMLInputElement).checked).toBe(false)
    await w.find('form').trigger('submit')
    await flushPromises()
    expect(settingsApi.updateSettings.mock.calls[0][0]).not.toHaveProperty('status_availability_enabled')
    await box.setValue(true)
    await w.find('form').trigger('submit')
    await flushPromises()
    expect(settingsApi.updateSettings.mock.calls[1][0]).toMatchObject({ status_availability_enabled: true })
    expect(en.admin.settings.site.statusAvailability).toBeTruthy()
    expect(zh.admin.settings.site.statusAvailabilityHint).toBeTruthy()
  })

  it('publishes a notice with its window in UTC, then clears it', async () => {
    settingsApi.getSettings.mockResolvedValue(storedSettings(false))
    const saved = { text: 'Planned work', starts_at: new Date('2026-12-05T08:00').toISOString().replace('.000', ''), ends_at: null }
    settingsApi.updateStatusNotice.mockResolvedValue(saved)
    settingsApi.clearStatusNotice.mockResolvedValue(undefined)
    const w = await mountView()

    expect((w.find('[data-testid=status-notice-clear]').element as HTMLButtonElement).disabled).toBe(true)
    await w.find('[data-testid=status-notice-text]').setValue('  Planned work  ')
    await w.find('[data-testid=status-notice-starts-at]').setValue('2026-12-05T08:00')
    await w.find('[data-testid=status-notice-save]').trigger('click')
    await flushPromises()
    expect(settingsApi.updateStatusNotice).toHaveBeenCalledWith({
      text: 'Planned work',
      starts_at: saved.starts_at,
      ends_at: null
    })
    expect(settingsApi.updateSettings).not.toHaveBeenCalled()

    await w.find('[data-testid=status-notice-clear]').trigger('click')
    await flushPromises()
    expect(settingsApi.clearStatusNotice).toHaveBeenCalledTimes(1)
    expect((w.find('[data-testid=status-notice-text]').element as HTMLTextAreaElement).value).toBe('')
  })

  it('refuses an empty text or a reversed window without calling the API', async () => {
    settingsApi.getSettings.mockResolvedValue(storedSettings(false))
    const w = await mountView()
    await w.find('[data-testid=status-notice-save]').trigger('click')
    await flushPromises()
    expect(w.find('[data-testid=status-notice-error]').text()).toBe('admin.settings.site.statusNoticeTextRequired')

    await w.find('[data-testid=status-notice-text]').setValue('x')
    await w.find('[data-testid=status-notice-starts-at]').setValue('2026-12-05T10:00')
    await w.find('[data-testid=status-notice-ends-at]').setValue('2026-12-05T09:00')
    await w.find('[data-testid=status-notice-save]').trigger('click')
    await flushPromises()
    expect(w.find('[data-testid=status-notice-error]').text()).toBe('admin.settings.site.statusNoticeWindowInvalid')
    expect(settingsApi.updateStatusNotice).not.toHaveBeenCalled()
  })

  it('shows a stored notice and blocks editing when it cannot be read', async () => {
    settingsApi.getSettings.mockResolvedValue(storedSettings(false))
    settingsApi.getStatusNotice.mockResolvedValueOnce({ text: 'Stored', starts_at: null, ends_at: null })
    let w = await mountView()
    expect((w.find('[data-testid=status-notice-text]').element as HTMLTextAreaElement).value).toBe('Stored')
    expect((w.find('[data-testid=status-notice-clear]').element as HTMLButtonElement).disabled).toBe(false)
    w.unmount()

    settingsApi.getStatusNotice.mockRejectedValueOnce(new Error('boom'))
    w = await mountView()
    expect(w.find('[data-testid=status-notice-load-failed]').exists()).toBe(true)
    expect(w.find('[data-testid=status-notice-save]').exists()).toBe(false)
  })

  it('editing only the text keeps the stored bounds to the second', async () => {
    settingsApi.getSettings.mockResolvedValue(storedSettings(false))
    const stored = { text: 'Old', starts_at: '2026-12-05T08:00:30Z', ends_at: '2026-12-05T08:00:45Z' }
    settingsApi.getStatusNotice.mockResolvedValueOnce(stored)
    settingsApi.updateStatusNotice.mockImplementation(async (n) => n)
    const w = await mountView()
    await w.find('[data-testid=status-notice-text]').setValue('New')
    await w.find('[data-testid=status-notice-save]').trigger('click')
    await flushPromises()
    expect(settingsApi.updateStatusNotice).toHaveBeenCalledWith({ text: 'New', starts_at: stored.starts_at, ends_at: stored.ends_at })
  })

  it('offers Remove for a stored notice that does not decode', async () => {
    settingsApi.getSettings.mockResolvedValue(storedSettings(false))
    settingsApi.getStatusNotice.mockRejectedValueOnce({ status: 409, reason: 'STATUS_NOTICE_CORRUPT', message: 'bad' })
    settingsApi.clearStatusNotice.mockResolvedValue(undefined)
    const w = await mountView()
    expect(w.find('[data-testid=status-notice-corrupt]').exists()).toBe(true)
    expect(w.find('[data-testid=status-notice-load-failed]').exists()).toBe(false)
    await w.find('[data-testid=status-notice-remove-corrupt]').trigger('click')
    await flushPromises()
    expect(settingsApi.clearStatusNotice).toHaveBeenCalledTimes(1)
    expect(w.find('[data-testid=status-notice-corrupt]').exists()).toBe(false)
    expect(w.find('[data-testid=status-notice-save]').exists()).toBe(true)
  })

  it('limits the text to 500 characters, not UTF-16 units', async () => {
    settingsApi.getSettings.mockResolvedValue(storedSettings(false))
    const w = await mountView()
    const box = w.find('[data-testid=status-notice-text]')
    await box.setValue('😀'.repeat(400))
    await flushPromises()
    expect([...(box.element as HTMLTextAreaElement).value].length).toBe(400)
    await box.setValue('a'.repeat(501))
    await flushPromises()
    expect((box.element as HTMLTextAreaElement).value.length).toBe(500)
  })

  it('has English and Chinese texts', () => {
    expect(en.admin.settings.site.statusNotice).toBe('Published on the public status page')
    expect(zh.admin.settings.site.statusNotice).toBeTruthy()
    expect(en.admin.settings.site.statusPage).toBeTruthy()
    expect(zh.admin.settings.site.statusPageHint).toBeTruthy()
  })
})
