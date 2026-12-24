import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { antigravityPlatformEnabled } from '@/utils/platforms'
import {
  beginAntigravitySwitchWrite,
  forceAntigravityPlatformDisabled,
  loadAntigravityPlatformSwitch,
  refreshAntigravityPlatformSwitch
} from '@/composables/useAntigravitySwitch'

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

import AntigravitySwitchesSettings from '../AntigravitySwitchesSettings.vue'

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
  antigravityPlatformEnabled.value = false
  vi.restoreAllMocks()
})

beforeEach(() => {
  vi.clearAllMocks()
  antigravityPlatformEnabled.value = false
})

describe('AntigravitySwitchesSettings', () => {
  it('renders without nested <form> and every button has type="button"', async () => {
    mocks.get.mockResolvedValue({ data: { stored: allOff, effective: allOff } })
    wrapper = mount(AntigravitySwitchesSettings)
    await flushPromises()

    expect(wrapper.find('form').exists()).toBe(false)
    for (const btn of wrapper.findAll('button')) {
      expect(btn.attributes('type')).toBe('button')
    }
  })

  it.each([
    ['stored.platform_enabled missing', { stored: { user_visible_enabled: false, scheduling_enabled: false, gateway_enabled: false }, effective: allOff }],
    ['stored.user_visible_enabled non-boolean', { stored: { ...allOff, user_visible_enabled: 1 }, effective: allOff }],
    ['stored.scheduling_enabled missing', { stored: { platform_enabled: false, user_visible_enabled: false, gateway_enabled: false }, effective: allOff }],
    ['stored.gateway_enabled non-boolean', { stored: { ...allOff, gateway_enabled: 'false' }, effective: allOff }],
    ['effective.platform_enabled non-boolean', { stored: { ...allOff, platform_enabled: true }, effective: { ...allOff, platform_enabled: 'true' } }],
    ['effective.user_visible_enabled missing', { stored: allOff, effective: { platform_enabled: false, scheduling_enabled: false, gateway_enabled: false } }],
    ['effective.scheduling_enabled non-boolean', { stored: allOff, effective: { ...allOff, scheduling_enabled: null } }],
    ['effective.gateway_enabled missing', { stored: allOff, effective: { platform_enabled: false, user_visible_enabled: false, scheduling_enabled: false } }]
  ])('fails closed when %s', async (_label, data) => {
    antigravityPlatformEnabled.value = true
    mocks.get.mockResolvedValue({ data })
    wrapper = mount(AntigravitySwitchesSettings)
    await flushPromises()

    expect(wrapper.find('[data-testid="antigravity-switches-load-failed"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="antigravity-switches-save"]').exists()).toBe(false)
    expect(antigravityPlatformEnabled.value).toBe(false)
  })

  it('shows amber inactive notice when stored is true but effective is false and saves only changed keys', async () => {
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

    wrapper = mount(AntigravitySwitchesSettings)
    await flushPromises()

    expect(wrapper.find('[data-testid="antigravity-switch-blocked-gateway_enabled"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="antigravity-switch-blocked-platform_enabled"]').exists()).toBe(false)

    await wrapper.get('[data-testid="antigravity-switch-toggle-platform_enabled"]').trigger('click')
    await wrapper.get('[data-testid="antigravity-switches-save"]').trigger('click')
    await flushPromises()

    expect(mocks.put).toHaveBeenCalledWith('/admin/settings/antigravity', { platform_enabled: true })
    expect(antigravityPlatformEnabled.value).toBe(true)
    expect(mocks.showSuccess).toHaveBeenCalledWith('admin.settings.antigravitySwitches.saved')
  })

  it('freezes toggles and reload button while PUT is in flight', async () => {
    mocks.get.mockResolvedValue({ data: { stored: allOff, effective: allOff } })
    let resolvePut: (v: unknown) => void = () => {}
    mocks.put.mockReturnValue(new Promise((r) => { resolvePut = r }))

    wrapper = mount(AntigravitySwitchesSettings)
    await flushPromises()

    await wrapper.get('[data-testid="antigravity-switch-toggle-platform_enabled"]').trigger('click')
    await wrapper.get('[data-testid="antigravity-switches-save"]').trigger('click')

    expect((wrapper.get('[data-testid="antigravity-switch-toggle-platform_enabled"]').element as HTMLButtonElement).disabled).toBe(true)
    expect((wrapper.get('[data-testid="antigravity-switches-reload"]').element as HTMLButtonElement).disabled).toBe(true)

    resolvePut({
      data: {
        stored: { ...allOff, platform_enabled: true },
        effective: { ...allOff, platform_enabled: true }
      }
    })
    await flushPromises()

    expect((wrapper.get('[data-testid="antigravity-switch-toggle-platform_enabled"]').element as HTMLButtonElement).disabled).toBe(false)
    expect(antigravityPlatformEnabled.value).toBe(true)
  })

  it('locks the card on unknown outcome (500) until explicit reload with confirm when dirty', async () => {
    mocks.get
      .mockResolvedValueOnce({ data: { stored: allOff, effective: allOff } })
      .mockResolvedValueOnce({ data: { stored: { ...allOff, platform_enabled: true }, effective: { ...allOff, platform_enabled: true } } })
      .mockResolvedValueOnce({ data: { stored: { ...allOff, platform_enabled: true }, effective: { ...allOff, platform_enabled: true } } })
    mocks.put.mockRejectedValue({ status: 500, message: 'internal error' })
    const confirmSpy = vi.spyOn(window, 'confirm').mockReturnValueOnce(false).mockReturnValueOnce(true)

    wrapper = mount(AntigravitySwitchesSettings)
    await flushPromises()

    await wrapper.get('[data-testid="antigravity-switch-toggle-platform_enabled"]').trigger('click')
    await wrapper.get('[data-testid="antigravity-switches-save"]').trigger('click')
    await flushPromises()

    // Background refresh ran without clearing saveUnknown lock.
    expect(wrapper.find('[data-testid="antigravity-switches-save-unknown"]').exists()).toBe(true)
    expect((wrapper.get('[data-testid="antigravity-switches-save"]').element as HTMLButtonElement).disabled).toBe(true)
    expect((wrapper.get('[data-testid="antigravity-switch-toggle-platform_enabled"]').element as HTMLButtonElement).disabled).toBe(true)

    // Cancel confirm keeps lock.
    await wrapper.get('[data-testid="antigravity-switches-reload"]').trigger('click')
    await flushPromises()
    expect(confirmSpy).toHaveBeenCalledTimes(1)
    expect(wrapper.find('[data-testid="antigravity-switches-save-unknown"]').exists()).toBe(true)

    // Accept confirm reloads and clears lock.
    await wrapper.get('[data-testid="antigravity-switches-reload"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="antigravity-switches-save-unknown"]').exists()).toBe(false)
    expect(antigravityPlatformEnabled.value).toBe(true)
  })

  it('blocks a newly mounted Card B load() behind Card A pending PUT barrier and never supersedes Card A PUT', async () => {
    const enabledState = { ...allOff, platform_enabled: true }
    mocks.get.mockResolvedValueOnce({ data: { stored: enabledState, effective: enabledState } })
    let resolvePut: (v: unknown) => void = () => {}
    mocks.put.mockReturnValue(new Promise((r) => { resolvePut = r }))

    const cardA = mount(AntigravitySwitchesSettings)
    await flushPromises()
    expect(antigravityPlatformEnabled.value).toBe(true)

    await cardA.get('[data-testid="antigravity-switch-toggle-platform_enabled"]').trigger('click')
    await cardA.get('[data-testid="antigravity-switches-save"]').trigger('click')
    cardA.unmount()

    // Card B mounts while Card A's PUT is still in flight; its GET must wait!
    mocks.get.mockResolvedValueOnce({ data: { stored: allOff, effective: allOff } })
    const cardB = mount(AntigravitySwitchesSettings)
    await flushPromises()
    expect(mocks.get).toHaveBeenCalledTimes(1)

    // Card A's PUT finishes turning platform OFF.
    resolvePut({ data: { stored: allOff, effective: allOff } })
    await flushPromises()
    await flushPromises()

    expect(mocks.get).toHaveBeenCalledTimes(2)
    expect(antigravityPlatformEnabled.value).toBe(false)
    cardB.unmount()
  })

  it('serializes concurrent GETs behind active write barrier', async () => {
    const order: string[] = []
    mocks.get.mockImplementation(async () => {
      order.push('get')
      return { data: { stored: { ...allOff, platform_enabled: true }, effective: { ...allOff, platform_enabled: true } } }
    })

    const write = beginAntigravitySwitchWrite()
    const pendingRefresh = refreshAntigravityPlatformSwitch()
    const pendingLoad = loadAntigravityPlatformSwitch()

    expect(mocks.get).not.toHaveBeenCalled()
    order.push('write-finish')
    write.finish()

    await Promise.all([pendingRefresh, pendingLoad])
    expect(order[0]).toBe('write-finish')
    expect(order.slice(1)).toEqual(['get', 'get'])
  })

  it('refreshAntigravityPlatformSwitch does not eagerly flip true to false while in flight', async () => {
    antigravityPlatformEnabled.value = true
    let resolveGet: (v: unknown) => void = () => {}
    mocks.get.mockReturnValue(new Promise((r) => { resolveGet = r }))

    const pending = refreshAntigravityPlatformSwitch()
    expect(antigravityPlatformEnabled.value).toBe(true)

    resolveGet({ data: { stored: { ...allOff, platform_enabled: true }, effective: { ...allOff, platform_enabled: true } } })
    expect(await pending).toBe(true)
    expect(antigravityPlatformEnabled.value).toBe(true)
  })

  it('does not override public visibility on admin load and refreshes authoritative public settings on committed save', async () => {
    mocks.get.mockResolvedValue({
      data: {
        stored: { ...allOff, platform_enabled: true, user_visible_enabled: true },
        effective: { ...allOff, platform_enabled: true, user_visible_enabled: true }
      }
    })
    mocks.put.mockResolvedValue({
      data: {
        stored: { ...allOff, platform_enabled: true, user_visible_enabled: false },
        effective: { ...allOff, platform_enabled: true, user_visible_enabled: false }
      }
    })
    mocks.fetchPublicSettings.mockResolvedValue({ antigravity_user_visible_enabled: false })
    wrapper = mount(AntigravitySwitchesSettings)
    await flushPromises()
    expect(mocks.fetchPublicSettings).not.toHaveBeenCalled()

    await wrapper.get('[data-testid="antigravity-switch-toggle-user_visible_enabled"]').trigger('click')
    await wrapper.get('[data-testid="antigravity-switches-save"]').trigger('click')
    await flushPromises()
    expect(mocks.fetchPublicSettings).toHaveBeenCalledTimes(1)
    expect(mocks.fetchPublicSettings).toHaveBeenCalledWith(true)
  })

  it('drops late successful PUT commit and public refresh after unmount or logout', async () => {
    mocks.get.mockResolvedValue({ data: { stored: { ...allOff }, effective: { ...allOff } } })
    let resolvePut: (v: unknown) => void = () => {}
    mocks.put.mockReturnValue(new Promise((r) => { resolvePut = r }))

    wrapper = mount(AntigravitySwitchesSettings)
    await flushPromises()
    await wrapper.get('[data-testid="antigravity-switch-toggle-platform_enabled"]').trigger('click')
    await wrapper.get('[data-testid="antigravity-switches-save"]').trigger('click')

    // Simulate leaving /admin or logging out while PUT is still in flight.
    forceAntigravityPlatformDisabled()
    wrapper.unmount()
    wrapper = undefined

    resolvePut({
      data: {
        stored: { ...allOff, platform_enabled: true, user_visible_enabled: true },
        effective: { ...allOff, platform_enabled: true, user_visible_enabled: true }
      }
    })
    await flushPromises()

    expect(antigravityPlatformEnabled.value).toBe(false)
    expect(mocks.fetchPublicSettings).not.toHaveBeenCalled()
  })

  it('does not launch background switch refresh after unmount or logout during failed PUT', async () => {
    mocks.get.mockResolvedValue({ data: { stored: { ...allOff }, effective: { ...allOff } } })
    let rejectPut: (err: unknown) => void = () => {}
    mocks.put.mockReturnValue(new Promise((_resolve, reject) => { rejectPut = reject }))

    wrapper = mount(AntigravitySwitchesSettings)
    await flushPromises()
    expect(mocks.get).toHaveBeenCalledTimes(1)

    await wrapper.get('[data-testid="antigravity-switch-toggle-platform_enabled"]').trigger('click')
    await wrapper.get('[data-testid="antigravity-switches-save"]').trigger('click')

    forceAntigravityPlatformDisabled()
    wrapper.unmount()
    wrapper = undefined

    rejectPut(new Error('network lost'))
    await flushPromises()
    await flushPromises()

    expect(mocks.get).toHaveBeenCalledTimes(1)
    expect(antigravityPlatformEnabled.value).toBe(false)
  })
})
