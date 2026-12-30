import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { grokPlatformEnabled } from '@/utils/platforms'
import {
  loadGrokPlatformSwitch,
  refreshGrokPlatformSwitch
} from '@/composables/useGrokSwitch'

const mocks = vi.hoisted(() => ({
  get: vi.fn(),
  put: vi.fn(),
  showSuccess: vi.fn(),
  showError: vi.fn(),
  fetchPublicSettings: vi.fn()
}))

vi.mock('@/api/client', () => ({ apiClient: { get: mocks.get, put: mocks.put } }))
vi.mock('@/stores', () => ({
  useAppStore: () => ({
    showSuccess: mocks.showSuccess,
    showError: mocks.showError,
    fetchPublicSettings: mocks.fetchPublicSettings
  })
}))
vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  return { ...actual, useI18n: () => ({ t: (key: string) => key }) }
})

import GrokSwitchesSettings from '../GrokSwitchesSettings.vue'

const allOff = {
  platform_enabled: false,
  user_visible_enabled: false,
  scheduling_enabled: false,
  gateway_enabled: false
}

let wrapper: VueWrapper | undefined
afterEach(() => {
  wrapper?.unmount()
  wrapper = undefined
  grokPlatformEnabled.value = false
  vi.restoreAllMocks()
})

beforeEach(() => {
  vi.clearAllMocks()
  grokPlatformEnabled.value = false
})

describe('GrokSwitchesSettings', () => {
  it('loads from /admin/settings/grok-switches, renders 4 switches, and saves only changed keys', async () => {
    mocks.get.mockResolvedValue({
      data: {
        stored: { ...allOff, gateway_enabled: true },
        effective: { ...allOff }
      }
    })
    mocks.put.mockResolvedValue({
      data: {
        stored: { ...allOff, platform_enabled: true, gateway_enabled: true },
        effective: { ...allOff, platform_enabled: true }
      }
    })

    wrapper = mount(GrokSwitchesSettings)
    await flushPromises()

    expect(mocks.get).toHaveBeenCalledWith('/admin/settings/grok-switches')
    expect(wrapper.find('[data-testid="grok-switch-blocked-gateway_enabled"]').exists()).toBe(true)

    await wrapper.find('[data-testid="grok-switch-toggle-platform_enabled"]').trigger('click')
    await wrapper.find('[data-testid="grok-switches-save"]').trigger('click')
    await flushPromises()

    expect(mocks.put).toHaveBeenCalledWith('/admin/settings/grok-switches', {
      platform_enabled: true
    })
    expect(grokPlatformEnabled.value).toBe(true)
    expect(mocks.fetchPublicSettings).toHaveBeenCalledWith(true)
  })

  it('fails closed on incomplete payload', async () => {
    grokPlatformEnabled.value = true
    mocks.get.mockResolvedValue({
      data: {
        stored: { platform_enabled: true },
        effective: allOff
      }
    })

    wrapper = mount(GrokSwitchesSettings)
    await flushPromises()

    expect(wrapper.find('[data-testid="grok-switches-load-failed"]').exists()).toBe(true)
    expect(grokPlatformEnabled.value).toBe(false)
  })

  it('loadGrokPlatformSwitch and refreshGrokPlatformSwitch sync grokPlatformEnabled', async () => {
    mocks.get.mockResolvedValueOnce({
      data: {
        stored: { ...allOff, platform_enabled: true },
        effective: { ...allOff, platform_enabled: true }
      }
    })
    expect(await loadGrokPlatformSwitch()).toBe(true)
    expect(grokPlatformEnabled.value).toBe(true)

    mocks.get.mockRejectedValueOnce(new Error('network'))
    expect(await refreshGrokPlatformSwitch()).toBe(false)
    expect(grokPlatformEnabled.value).toBe(false)
  })
})
