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

function stored(communityUrl?: string) {
  const s: Record<string, unknown> = {
    ...requiredSettingsAnswer(),
    registration_email_suffix_whitelist: [],
    default_subscriptions: [],
    custom_menu_items: [],
    api_endpoints: [],
    api_base_url: 'https://ccyou.dev'
  }
  if (communityUrl !== undefined) s.community_url = communityUrl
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

const input = (w: Awaited<ReturnType<typeof mountView>>) => w.find('[data-testid=community-url]')
const sent = (i: number) => settingsApi.updateSettings.mock.calls[i][0]

describe('admin settings: community link', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    settingsApi.getAdminApiKey.mockResolvedValue({ exists: false })
    settingsApi.getOverloadCooldownSettings.mockResolvedValue({ enabled: false, cooldown_minutes: 10 })
    settingsApi.getStatusNotice.mockResolvedValue(null)
  })

  it('shows the stored link and never sends it untouched', async () => {
    settingsApi.getSettings.mockResolvedValue(stored('https://t.me/ccyou'))
    settingsApi.updateSettings.mockImplementation(async (payload) => ({ ...stored('https://t.me/ccyou'), ...payload }))
    const w = await mountView()
    expect((input(w).element as HTMLInputElement).value).toBe('https://t.me/ccyou')
    await save(w)
    expect(sent(0)).not.toHaveProperty('community_url')
  })

  it('sends an edited link trimmed, then treats the saved value as unchanged', async () => {
    settingsApi.getSettings.mockResolvedValue(stored(''))
    settingsApi.updateSettings.mockImplementation(async (payload) => ({ ...stored(''), ...payload }))
    const w = await mountView()
    await input(w).setValue('  https://t.me/+AbC  ')
    await save(w)
    expect(sent(0)).toMatchObject({ community_url: 'https://t.me/+AbC' })
    expect((input(w).element as HTMLInputElement).value).toBe('https://t.me/+AbC')
    await save(w)
    expect(sent(1)).not.toHaveProperty('community_url')
  })

  it('clearing the field sends an empty string', async () => {
    settingsApi.getSettings.mockResolvedValue(stored('https://t.me/ccyou'))
    settingsApi.updateSettings.mockImplementation(async (payload) => ({ ...stored('https://t.me/ccyou'), ...payload }))
    const w = await mountView()
    await input(w).setValue('   ')
    await save(w)
    expect(sent(0)).toMatchObject({ community_url: '' })
  })

  it('refuses a non-https link without calling the API', async () => {
    settingsApi.getSettings.mockResolvedValue(stored(''))
    const w = await mountView()
    for (const bad of ['http://t.me/x', 'javascript:alert(1)', 't.me/x', 'https:// x']) {
      await input(w).setValue(bad)
      await save(w)
    }
    expect(settingsApi.updateSettings).not.toHaveBeenCalled()
    expect(app.showError).toHaveBeenCalledWith('admin.settings.site.communityUrlInvalid')
  })

  it('a refused save keeps the typed value and sends it again next time', async () => {
    settingsApi.getSettings.mockResolvedValue(stored('https://t.me/old'))
    // The API client rejects with { status, message }: a 4xx is a definite refusal (nothing stored).
    settingsApi.updateSettings.mockRejectedValueOnce({ status: 400, message: 'community_url must have a host' })
    settingsApi.updateSettings.mockImplementation(async (payload) => ({ ...stored('https://t.me/old'), ...payload }))
    const w = await mountView()
    await input(w).setValue('https://t.me/new')
    await save(w)
    expect(app.showError).toHaveBeenCalled()
    expect((input(w).element as HTMLInputElement).value).toBe('https://t.me/new')
    await save(w)
    expect(sent(1)).toMatchObject({ community_url: 'https://t.me/new' })
  })

  it('a failed settings read never saves (so an empty field never overwrites the stored link)', async () => {
    settingsApi.getSettings.mockRejectedValue(new Error('boom'))
    const w = await mountView()
    expect(w.find('[data-testid=settings-load-failed]').exists()).toBe(true)
    await input(w).setValue('')
    await save(w)
    expect(settingsApi.updateSettings).not.toHaveBeenCalled()
  })

  it('an older server without the field: the empty input is not sent', async () => {
    settingsApi.getSettings.mockResolvedValue(stored())
    settingsApi.updateSettings.mockImplementation(async (payload) => ({ ...stored(), ...payload }))
    const w = await mountView()
    await save(w)
    expect(sent(0)).not.toHaveProperty('community_url')
  })

  it('has English and Chinese texts', () => {
    expect(en.admin.settings.site.communityUrl).toBe('Community link (Telegram)')
    expect(en.admin.settings.site.communityUrlHint).toMatch(/^https only; empty hides the link on ccyou/)
    expect(zh.admin.settings.site.communityUrl).toBeTruthy()
    expect(zh.admin.settings.site.communityUrlHint).toBeTruthy()
    expect(zh.admin.settings.site.communityUrlInvalid).toBeTruthy()
  })
})
