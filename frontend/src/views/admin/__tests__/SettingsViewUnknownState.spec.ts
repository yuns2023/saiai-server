import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'

import en from '@/i18n/locales/en'
import zh from '@/i18n/locales/zh'

const settingsApi = vi.hoisted(() => ({
  getSettings: vi.fn(),
  updateSettings: vi.fn(),
  getAdminApiKey: vi.fn(),
  createAdminApiKey: vi.fn(),
  regenerateAdminApiKey: vi.fn(),
  deleteAdminApiKey: vi.fn(),
  getOverloadCooldownSettings: vi.fn(),
  updateOverloadCooldownSettings: vi.fn(),
  getStatusNotice: vi.fn()
}))
const app = vi.hoisted(() => ({ showError: vi.fn(), showSuccess: vi.fn(), fetchPublicSettings: vi.fn() }))
const adminStore = vi.hoisted(() => ({ fetch: vi.fn() }))

vi.mock('@/api', () => ({
  adminAPI: {
    settings: settingsApi,
    groups: { getAll: vi.fn().mockResolvedValue([]) },
    proxies: { getAll: vi.fn().mockResolvedValue([]) }
  }
}))
vi.mock('@/stores', () => ({ useAppStore: () => app }))
vi.mock('@/stores/adminSettings', () => ({ useAdminSettingsStore: () => adminStore }))
vi.mock('@/composables/useClipboard', () => ({ useClipboard: () => ({ copyToClipboard: vi.fn() }) }))
vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return { ...actual, useI18n: () => ({ t: (key: string, args?: Record<string, unknown>) => (args ? `${key} ${JSON.stringify(args)}` : key) }) }
})

import SettingsView from '../SettingsView.vue'
import { requiredSettingsAnswer } from './settingsAnswerFixture'
import { FULL_SAVE_REQUIRED_KEYS, missingFullSaveKeys } from '../settingsFullSave'
import { isDefiniteRejection } from '@/utils/writeOutcome'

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
  StatusNoticeSettings: true,
  BackupSettings: true,
  RouterLink: true
}

function stored(over: Record<string, unknown> = {}) {
  return { ...requiredSettingsAnswer(), site_name: 'Stored site', ...over }
}

function deferred<T>() {
  let resolve!: (v: T) => void
  let reject!: (e: unknown) => void
  const promise = new Promise<T>((res, rej) => {
    resolve = res
    reject = rej
  })
  return { promise, resolve, reject }
}

let confirmSpy: ReturnType<typeof vi.spyOn>

async function mountView() {
  const w = mount(SettingsView, { global: { stubs } })
  await flushPromises()
  return w
}
const has = (w: VueWrapper, id: string) => w.find(`[data-testid=${id}]`).exists()
const saveButton = (w: VueWrapper) => w.find('[data-testid=settings-save]').element as HTMLButtonElement
async function submit(w: VueWrapper) {
  await w.find('form').trigger('submit')
  await flushPromises()
}
async function click(w: VueWrapper, id: string) {
  await w.find(`[data-testid=${id}]`).trigger('click')
  await flushPromises()
}
const siteNameInput = (w: VueWrapper) =>
  w.findAll('input').find((i) => (i.element as HTMLInputElement).value === 'Stored site')!

beforeEach(() => {
  vi.clearAllMocks()
  confirmSpy = vi.spyOn(window, 'confirm').mockReturnValue(true)
  settingsApi.getSettings.mockResolvedValue(stored())
  settingsApi.updateSettings.mockImplementation(async (payload) => ({ ...stored(), ...payload }))
  settingsApi.getAdminApiKey.mockResolvedValue({ exists: false, masked_key: '' })
  settingsApi.getOverloadCooldownSettings.mockResolvedValue({ enabled: true, cooldown_minutes: 15 })
  settingsApi.getStatusNotice.mockResolvedValue(null)
})
afterEach(() => confirmSpy.mockRestore())

describe('admin API key: never act on an unknown status', () => {
  it('a failed status read shows only a retry (no create, no regenerate)', async () => {
    settingsApi.getAdminApiKey.mockRejectedValueOnce({ status: 0, message: 'Network error' })
    const w = await mountView()
    expect(has(w, 'admin-api-key-unknown')).toBe(true)
    expect(has(w, 'admin-api-key-retry')).toBe(true)
    expect(has(w, 'admin-api-key-create')).toBe(false)
    expect(has(w, 'admin-api-key-regenerate')).toBe(false)

    settingsApi.getAdminApiKey.mockResolvedValueOnce({ exists: true, masked_key: 'admin-abcd...wxyz' })
    await click(w, 'admin-api-key-retry')
    expect(has(w, 'admin-api-key-configured')).toBe(true)
    expect(w.text()).toContain('admin-abcd...wxyz')
    expect(settingsApi.createAdminApiKey).not.toHaveBeenCalled()
    expect(settingsApi.regenerateAdminApiKey).not.toHaveBeenCalled()
  })

  it('an answer without "exists" is unknown, not "not configured"', async () => {
    settingsApi.getAdminApiKey.mockResolvedValueOnce({})
    const w = await mountView()
    expect(has(w, 'admin-api-key-unknown')).toBe(true)
    expect(has(w, 'admin-api-key-create')).toBe(false)
  })

  it('create (server said: none) uses the create-only call; a 409 re-reads the status', async () => {
    const w = await mountView()
    settingsApi.createAdminApiKey.mockRejectedValueOnce({ status: 409, code: 'ADMIN_API_KEY_EXISTS', message: 'exists' })
    settingsApi.getAdminApiKey.mockResolvedValueOnce({ exists: true, masked_key: 'admin-1111...2222' })
    await click(w, 'admin-api-key-create')
    expect(settingsApi.createAdminApiKey).toHaveBeenCalledTimes(1)
    expect(settingsApi.regenerateAdminApiKey).not.toHaveBeenCalled()
    expect(app.showError).toHaveBeenCalledWith('admin.settings.adminApiKey.alreadyExists')
    expect(has(w, 'admin-api-key-configured')).toBe(true)
    expect(w.text()).toContain('admin-1111...2222')
  })

  it('create success shows the new key once', async () => {
    const w = await mountView()
    settingsApi.createAdminApiKey.mockResolvedValueOnce({ key: 'admin-0123456789abcdef' })
    await click(w, 'admin-api-key-create')
    expect(has(w, 'admin-api-key-configured')).toBe(true)
    expect(w.text()).toContain('admin-0123456789abcdef')
  })

  it('regenerate (key configured) needs a confirm', async () => {
    settingsApi.getAdminApiKey.mockResolvedValue({ exists: true, masked_key: 'admin-abcd...wxyz' })
    const w = await mountView()
    confirmSpy.mockReturnValueOnce(false)
    await click(w, 'admin-api-key-regenerate')
    expect(settingsApi.regenerateAdminApiKey).not.toHaveBeenCalled()

    settingsApi.regenerateAdminApiKey.mockResolvedValueOnce({ key: 'admin-ffffffffffffffff' })
    await click(w, 'admin-api-key-regenerate')
    expect(confirmSpy).toHaveBeenCalledTimes(2)
    expect(settingsApi.regenerateAdminApiKey).toHaveBeenCalledTimes(1)
    expect(w.text()).toContain('admin-ffffffffffffffff')
  })

  it('regenerate / delete without a definite answer: status unknown, retry only', async () => {
    settingsApi.getAdminApiKey.mockResolvedValue({ exists: true, masked_key: 'admin-abcd...wxyz' })
    for (const [action, api] of [
      ['admin-api-key-regenerate', settingsApi.regenerateAdminApiKey],
      ['admin-api-key-delete', settingsApi.deleteAdminApiKey]
    ] as const) {
      const w = await mountView()
      api.mockRejectedValueOnce({ status: 502, message: 'Bad Gateway' })
      await click(w, action)
      expect(has(w, 'admin-api-key-unknown')).toBe(true)
      expect(w.text()).toContain('admin.settings.adminApiKey.outcomeUnknown')
      expect(has(w, 'admin-api-key-create')).toBe(false)
      expect(has(w, 'admin-api-key-regenerate')).toBe(false)
      w.unmount()
    }
  })

  it('a refused regenerate (4xx) keeps the configured state', async () => {
    settingsApi.getAdminApiKey.mockResolvedValue({ exists: true, masked_key: 'admin-abcd...wxyz' })
    const w = await mountView()
    settingsApi.regenerateAdminApiKey.mockRejectedValueOnce({ status: 403, message: 'forbidden' })
    await click(w, 'admin-api-key-regenerate')
    expect(has(w, 'admin-api-key-configured')).toBe(true)
    expect(app.showError).toHaveBeenCalledWith('forbidden')
  })

  it('an older status read never overwrites a newer one', async () => {
    settingsApi.getAdminApiKey.mockRejectedValueOnce({ status: 0 })
    const w = await mountView()
    const older = deferred<unknown>()
    const newer = deferred<unknown>()
    settingsApi.getAdminApiKey.mockReturnValueOnce(older.promise).mockReturnValueOnce(newer.promise)
    await w.find('[data-testid=admin-api-key-retry]').trigger('click')
    // A second read (e.g. a second retry) starts before the first one answered.
    void (w.vm as unknown as { loadAdminApiKey: () => Promise<void> }).loadAdminApiKey()
    newer.resolve({ exists: true, masked_key: 'admin-new...1111' })
    await flushPromises()
    older.resolve({ exists: false, masked_key: '' })
    await flushPromises()
    expect(settingsApi.getAdminApiKey).toHaveBeenCalledTimes(3)
    expect(has(w, 'admin-api-key-configured')).toBe(true)
    expect(has(w, 'admin-api-key-create')).toBe(false)
  })
})

describe('settings save: an unknown outcome blocks further full saves', () => {
  it('a refused save (4xx) keeps the edits and allows saving again', async () => {
    const w = await mountView()
    await siteNameInput(w).setValue('Edited site')
    settingsApi.updateSettings.mockRejectedValueOnce({ status: 400, message: 'invalid' })
    await submit(w)
    expect(app.showError).toHaveBeenCalledWith('admin.settings.failedToSave: invalid')
    expect(has(w, 'settings-save-unknown')).toBe(false)
    expect(saveButton(w).disabled).toBe(false)
    expect(w.findAll('input').some((i) => (i.element as HTMLInputElement).value === 'Edited site')).toBe(true)
    await submit(w)
    expect(settingsApi.updateSettings).toHaveBeenCalledTimes(2)
    expect(settingsApi.updateSettings.mock.calls[1][0]).toMatchObject({ site_name: 'Edited site' })
  })

  for (const [label, error] of [
    ['network error', { status: 0, message: 'Network error' }],
    ['timeout (408)', { status: 408, message: 'timeout' }],
    ['server error (500)', { status: 500, message: 'reread failed' }],
    ['no status at all', new Error('boom')]
  ] as const) {
    it(`${label}: "result unknown" banner, save disabled, reload re-reads`, async () => {
      const w = await mountView()
      await siteNameInput(w).setValue('Edited site')
      settingsApi.updateSettings.mockRejectedValueOnce(error)
      await submit(w)
      expect(has(w, 'settings-save-unknown')).toBe(true)
      expect(saveButton(w).disabled).toBe(true)
      // Derived displays (sidebar/header caches) are refreshed even though the outcome is unknown.
      expect(app.fetchPublicSettings).toHaveBeenCalledWith(true)
      expect(adminStore.fetch).toHaveBeenCalledWith(true)

      // A forced submit (Enter key) still never sends the stale form.
      await submit(w)
      expect(settingsApi.updateSettings).toHaveBeenCalledTimes(1)

      // Reload asks first (unsaved edits are replaced); a cancel keeps everything.
      confirmSpy.mockReturnValueOnce(false)
      await click(w, 'settings-reload-after-unknown')
      expect(settingsApi.getSettings).toHaveBeenCalledTimes(1)

      // Only the confirmed reload is offered (not the plain one under the form).
      expect(has(w, 'settings-load-failed')).toBe(false)

      settingsApi.getSettings.mockResolvedValueOnce(stored({ site_name: 'Edited site' }))
      app.fetchPublicSettings.mockClear()
      adminStore.fetch.mockClear()
      await click(w, 'settings-reload-after-unknown')
      // The stored values are known again: derived caches are refreshed once more.
      expect(app.fetchPublicSettings).toHaveBeenCalledWith(true)
      expect(adminStore.fetch).toHaveBeenCalledWith(true)
      expect(settingsApi.getSettings).toHaveBeenCalledTimes(2)
      expect(has(w, 'settings-save-unknown')).toBe(false)
      expect(saveButton(w).disabled).toBe(false)
    })
  }
})

describe('settings: an absent key is unknown, never a default', () => {
  it('a GET without a required key blocks saving and names the key', async () => {
    const answer = stored()
    delete (answer as Record<string, unknown>).fallback_model_openai
    delete (answer as Record<string, unknown>).maintenance_mode_enabled
    settingsApi.getSettings.mockResolvedValueOnce(answer)
    const w = await mountView()
    const banner = w.find('[data-testid=settings-missing-fields]')
    expect(banner.exists()).toBe(true)
    expect(banner.text()).toContain('fallback_model_openai')
    expect(banner.text()).toContain('maintenance_mode_enabled')
    expect(saveButton(w).disabled).toBe(true)
    await submit(w)
    expect(settingsApi.updateSettings).not.toHaveBeenCalled()
  })

  it('a null value is unknown too (except the nullable whitelist)', async () => {
    settingsApi.getSettings.mockResolvedValueOnce(stored({ registration_email_suffix_whitelist: null, default_balance: null }))
    const w = await mountView()
    const banner = w.find('[data-testid=settings-missing-fields]')
    expect(banner.text()).toContain('default_balance')
    expect(banner.text()).not.toContain('registration_email_suffix_whitelist')
  })

  it('a GET with null array fields does not break the page: values kept, keys listed, reload works', async () => {
    settingsApi.getSettings.mockResolvedValueOnce(
      stored({ api_endpoints: null, default_subscriptions: null, custom_menu_items: null, pricing_model_aliases: null })
    )
    const w = await mountView()
    const banner = w.find('[data-testid=settings-missing-fields]')
    expect(banner.exists()).toBe(true)
    for (const key of ['api_endpoints', 'default_subscriptions', 'custom_menu_items']) expect(banner.text()).toContain(key)
    // Display-only object: kept silently, never listed.
    expect(banner.text()).not.toContain('pricing_model_aliases')
    expect(saveButton(w).disabled).toBe(true)

    settingsApi.getSettings.mockResolvedValueOnce(stored())
    await banner.find('button').trigger('click')
    await flushPromises()
    expect(has(w, 'settings-missing-fields')).toBe(false)
    expect(saveButton(w).disabled).toBe(false)
  })

  it('a PUT answer with null array fields keeps the form usable and blocks the next save', async () => {
    const w = await mountView()
    settingsApi.updateSettings.mockImplementationOnce(async (payload) => ({
      ...stored(),
      ...payload,
      api_endpoints: null,
      default_subscriptions: null,
      custom_menu_items: null
    }))
    await submit(w)
    const banner = w.find('[data-testid=settings-missing-fields]')
    for (const key of ['api_endpoints', 'default_subscriptions', 'custom_menu_items']) expect(banner.text()).toContain(key)
    expect(saveButton(w).disabled).toBe(true)
    await submit(w)
    expect(settingsApi.updateSettings).toHaveBeenCalledTimes(1)
    // The reload entry still works.
    settingsApi.getSettings.mockResolvedValueOnce(stored())
    await banner.find('button').trigger('click')
    await flushPromises()
    expect(saveButton(w).disabled).toBe(false)
  })

  it('a save answer without a required key blocks the next save', async () => {
    const w = await mountView()
    settingsApi.updateSettings.mockImplementationOnce(async (payload) => {
      const answer: Record<string, unknown> = { ...stored(), ...payload }
      delete answer.default_balance
      return answer
    })
    await submit(w)
    expect(settingsApi.updateSettings).toHaveBeenCalledTimes(1)
    expect(w.find('[data-testid=settings-missing-fields]').text()).toContain('default_balance')
    expect(saveButton(w).disabled).toBe(true)
    await submit(w)
    expect(settingsApi.updateSettings).toHaveBeenCalledTimes(1)
  })

  it('the required list is exactly what an unedited full save sends (secrets aside)', async () => {
    const w = await mountView()
    await submit(w)
    const payload = settingsApi.updateSettings.mock.calls[0][0] as Record<string, unknown>
    const sent = Object.keys(payload).filter((k) => payload[k] !== undefined)
    expect(new Set(sent)).toEqual(new Set(FULL_SAVE_REQUIRED_KEYS))
  })

  it('helpers: classification and presence', () => {
    expect(isDefiniteRejection({ status: 400 })).toBe(true)
    expect(isDefiniteRejection({ status: 409 })).toBe(true)
    expect(isDefiniteRejection({ status: 408 })).toBe(false)
    expect(isDefiniteRejection({ status: 429 })).toBe(true)
    expect(isDefiniteRejection({ status: 499 })).toBe(false)
    // axios cancel: rejected as-is, no status.
    expect(isDefiniteRejection({ code: 'ERR_CANCELED', name: 'CanceledError', message: 'canceled' })).toBe(false)
    expect(isDefiniteRejection({ status: 0 })).toBe(false)
    expect(isDefiniteRejection({ status: 502 })).toBe(false)
    expect(isDefiniteRejection(new Error('x'))).toBe(false)
    expect(isDefiniteRejection(null)).toBe(false)
    expect(missingFullSaveKeys(null)).toHaveLength(FULL_SAVE_REQUIRED_KEYS.length)
    expect(missingFullSaveKeys(stored())).toEqual([])
    for (const locale of [en, zh]) {
      expect(locale.admin.settings.saveUnknown).toBeTruthy()
      expect(locale.admin.settings.missingFields).toContain('{fields}')
      expect(locale.admin.settings.adminApiKey.statusUnknown).toBeTruthy()
      expect(locale.admin.settings.overloadCooldown.saveUnknown).toBeTruthy()
    }
  })
})

describe('529 overload cooldown: same rules', () => {
  const cooldownSave = (w: VueWrapper) => w.find('[data-testid=overload-cooldown-save]')

  it('an answer without cooldown_minutes hides the form (no default shown or saved)', async () => {
    settingsApi.getOverloadCooldownSettings.mockResolvedValueOnce({ enabled: true })
    const w = await mountView()
    expect(w.find('[data-testid=overload-cooldown-missing]').text()).toContain('cooldown_minutes')
    expect(cooldownSave(w).exists()).toBe(false)

    settingsApi.getOverloadCooldownSettings.mockResolvedValueOnce({ enabled: false, cooldown_minutes: 30 })
    await click(w, 'overload-cooldown-reload')
    expect(cooldownSave(w).exists()).toBe(true)
  })

  it('a refused save (4xx) keeps the form and the edit', async () => {
    const w = await mountView()
    const minutes = w.find('input[type=number][min="1"][max="120"]')
    await minutes.setValue(200)
    settingsApi.updateOverloadCooldownSettings.mockRejectedValueOnce({ status: 400, message: 'cooldown_minutes must be between 1-120' })
    await cooldownSave(w).trigger('click')
    await flushPromises()
    expect(cooldownSave(w).exists()).toBe(true)
    expect((minutes.element as HTMLInputElement).value).toBe('200')
    expect(has(w, 'overload-cooldown-save-unknown')).toBe(false)
  })

  it('no definite answer: "result unknown", form hidden, reload (with confirm) re-reads', async () => {
    const w = await mountView()
    settingsApi.updateOverloadCooldownSettings.mockRejectedValueOnce({ status: 0, message: 'Network error' })
    await cooldownSave(w).trigger('click')
    await flushPromises()
    expect(has(w, 'overload-cooldown-save-unknown')).toBe(true)
    expect(cooldownSave(w).exists()).toBe(false)

    settingsApi.getOverloadCooldownSettings.mockResolvedValueOnce({ enabled: true, cooldown_minutes: 45 })
    await click(w, 'overload-cooldown-reload')
    expect(confirmSpy).toHaveBeenCalled()
    expect(settingsApi.getOverloadCooldownSettings).toHaveBeenCalledTimes(2)
    expect(has(w, 'overload-cooldown-save-unknown')).toBe(false)
    expect(cooldownSave(w).exists()).toBe(true)
  })

  it('a save answer without a key hides the form', async () => {
    const w = await mountView()
    settingsApi.updateOverloadCooldownSettings.mockResolvedValueOnce({ enabled: true })
    await cooldownSave(w).trigger('click')
    await flushPromises()
    expect(w.find('[data-testid=overload-cooldown-missing]').text()).toContain('cooldown_minutes')
    expect(cooldownSave(w).exists()).toBe(false)
  })
})
