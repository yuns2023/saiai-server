import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'

const settingsApi = vi.hoisted(() => ({
  getSettings: vi.fn(),
  updateSettings: vi.fn(),
  getAdminApiKey: vi.fn(),
  getOverloadCooldownSettings: vi.fn(),
  updateOverloadCooldownSettings: vi.fn()
}))
const proxiesApi = vi.hoisted(() => ({ getAll: vi.fn() }))
const appStore = vi.hoisted(() => ({ showError: vi.fn(), showSuccess: vi.fn(), fetchPublicSettings: vi.fn() }))

vi.mock('@/api', () => ({
  adminAPI: {
    settings: settingsApi,
    proxies: proxiesApi,
    groups: { getAll: vi.fn().mockResolvedValue([]) }
  }
}))

vi.mock('@/stores', () => ({ useAppStore: () => appStore }))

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
  Select: { props: ['modelValue', 'options'], template: '<div class="select-stub" :data-value="modelValue">{{ options.map((o) => o.label).join("|") }}</div>' },
  GroupBadge: true,
  GroupOptionItem: true,
  Toggle: { props: ['modelValue'], emits: ['update:modelValue'], template: '<input type="checkbox" :checked="modelValue" @change="$emit(\'update:modelValue\', $event.target.checked)" />' },
  SocialOAuthSettingsCard: true,
  ImageUpload: true,
  AntigravitySwitchesSettings: true,
  ChatGPTBillingSettings: true,
  JevSettings: true,
  BackupSettings: true,
  RouterLink: true
}

function stored(over: Record<string, unknown> = {}) {
  return {
    ...requiredSettingsAnswer(),
    registration_email_suffix_whitelist: [],
    default_subscriptions: [],
    custom_menu_items: [],
    api_endpoints: [],
    invite_reward_enabled: false,
    invite_reward_amount_usd: 1,
    invite_reward_threshold_usd: 0.5,
    invite_reward_inviter_monthly_cap: 10,
    invite_reward_since: null,
    ...over
  }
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

const rewardKeys = (payload: Record<string, unknown>) => Object.fromEntries(Object.entries(payload).filter(([k]) => k.startsWith('invite_reward_')))

describe('admin settings: invite rewards', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    settingsApi.getAdminApiKey.mockResolvedValue({ exists: false })
    settingsApi.getOverloadCooldownSettings.mockResolvedValue({ enabled: false, cooldown_minutes: 10 })
    proxiesApi.getAll.mockResolvedValue([])
  })

  it('sends only edited values, never the start; shows the start the server stamped', async () => {
    settingsApi.getSettings.mockResolvedValue(stored())
    settingsApi.updateSettings.mockImplementation(async (payload) => ({
      ...stored(),
      ...payload,
      invite_reward_since: payload.invite_reward_enabled ? '2026-12-13T08:00:00Z' : null
    }))
    const w = await mountView()
    const block = w.get('[data-testid=invite-reward-settings]')
    expect(block.get('[data-testid=invite-reward-since]').text()).toBe('admin.settings.registration.inviteRewardSinceNone')

    // Saving other settings never writes the reward values back (another tab may have changed them).
    await save(w)
    expect(rewardKeys(settingsApi.updateSettings.mock.calls[0][0])).toEqual({})

    await block.get('input[type=checkbox]').setValue(true)
    await save(w)
    expect(rewardKeys(settingsApi.updateSettings.mock.calls[1][0])).toEqual({ invite_reward_enabled: true })
    expect(w.get('[data-testid=invite-reward-since]').text()).toBe('admin.settings.registration.inviteRewardSince')

    // After the save the new values are the baseline: an unchanged form sends nothing again.
    await save(w)
    expect(rewardKeys(settingsApi.updateSettings.mock.calls[2][0])).toEqual({})
  })

  it('an edited invalid value blocks the save with a message', async () => {
    settingsApi.getSettings.mockResolvedValue(stored({ invite_reward_enabled: true, invite_reward_since: '2026-12-13T08:00:00Z' }))
    const w = await mountView()
    const inputs = w.get('[data-testid=invite-reward-settings]').findAll('input[type=number]')
    await inputs[0].setValue('1.005')
    await save(w)
    expect(settingsApi.updateSettings).not.toHaveBeenCalled()
    expect(appStore.showError).toHaveBeenCalledWith('admin.settings.registration.inviteRewardInvalid')

    await inputs[0].setValue('2')
    await inputs[2].setValue('3')
    settingsApi.updateSettings.mockImplementation(async (payload) => ({ ...stored(), ...payload }))
    await save(w)
    expect(rewardKeys(settingsApi.updateSettings.mock.calls[0][0])).toEqual({ invite_reward_amount_usd: 2, invite_reward_inviter_monthly_cap: 3 })
  })

  it('keys missing from the answer are unknown: nothing editable, a save sends no reward key', async () => {
    const answer: Record<string, unknown> = stored()
    delete answer.invite_reward_enabled
    delete answer.invite_reward_since
    settingsApi.getSettings.mockResolvedValue(answer)
    settingsApi.updateSettings.mockImplementation(async (payload) => ({ ...answer, ...payload }))
    const w = await mountView()
    const block = w.get('[data-testid=invite-reward-settings]')
    expect(block.find('[data-testid=invite-reward-unknown]').exists()).toBe(true)
    expect(block.find('[data-testid=invite-reward-since]').exists()).toBe(false)
    expect(block.find('input[type=checkbox]').exists()).toBe(false)
    await save(w)
    expect(rewardKeys(settingsApi.updateSettings.mock.calls[0][0])).toEqual({})
  })
})
