import { afterEach, describe, expect, it, vi } from 'vitest'

const client = vi.hoisted(() => ({ get: vi.fn() }))
vi.mock('@/api/client', () => ({ apiClient: client }))

import { loadAntigravityPlatformSwitch } from '../useAntigravitySwitch'
import { antigravityPlatformEnabled } from '@/utils/platforms'

const on = { platform_enabled: true, user_visible_enabled: false, scheduling_enabled: false, gateway_enabled: false }

describe('loadAntigravityPlatformSwitch', () => {
  afterEach(() => {
    antigravityPlatformEnabled.value = false
    client.get.mockReset()
  })

  it('turns on only for an effective JSON true', async () => {
    client.get.mockResolvedValue({ data: { stored: on, effective: on } })
    expect(await loadAntigravityPlatformSwitch()).toBe(true)
    expect(client.get).toHaveBeenCalledWith('/admin/settings/antigravity')
    expect(antigravityPlatformEnabled.value).toBe(true)
  })

  it.each([
    ['stored on but not effective', { stored: on, effective: { ...on, platform_enabled: false } }],
    ['string "true"', { stored: on, effective: { platform_enabled: 'true' } }],
    ['missing field', { stored: on, effective: {} }],
    ['missing effective', { stored: on }],
    ['null body', null]
  ])('%s is off', async (_name, data) => {
    antigravityPlatformEnabled.value = true
    client.get.mockResolvedValue({ data })
    expect(await loadAntigravityPlatformSwitch()).toBe(false)
    expect(antigravityPlatformEnabled.value).toBe(false)
  })

  it('a failed read is off, never the previous value', async () => {
    antigravityPlatformEnabled.value = true
    client.get.mockRejectedValue(new Error('network'))
    expect(await loadAntigravityPlatformSwitch()).toBe(false)
    expect(antigravityPlatformEnabled.value).toBe(false)
  })

  it('clears a stale true as soon as a load starts', async () => {
    antigravityPlatformEnabled.value = true
    let resolve: (v: unknown) => void = () => {}
    client.get.mockReturnValue(new Promise((r) => { resolve = r }))
    const pending = loadAntigravityPlatformSwitch()
    expect(antigravityPlatformEnabled.value).toBe(false)
    resolve({ data: { stored: on, effective: on } })
    expect(await pending).toBe(true)
  })

  it('ignores out-of-order responses when a newer load already finished', async () => {
    let resolveFirst: (v: unknown) => void = () => {}
    let resolveSecond: (v: unknown) => void = () => {}
    client.get
      .mockReturnValueOnce(new Promise((r) => { resolveFirst = r }))
      .mockReturnValueOnce(new Promise((r) => { resolveSecond = r }))

    const first = loadAntigravityPlatformSwitch()
    const second = loadAntigravityPlatformSwitch()

    resolveSecond({ data: { stored: on, effective: { ...on, platform_enabled: false } } })
    expect(await second).toBe(false)
    expect(antigravityPlatformEnabled.value).toBe(false)

    resolveFirst({ data: { stored: on, effective: on } })
    expect(await first).toBe(false)
    expect(antigravityPlatformEnabled.value).toBe(false)
  })

  it('does not overwrite state after abort (simulated unmount)', async () => {
    let resolve: (v: unknown) => void = () => {}
    client.get.mockReturnValue(new Promise((r) => { resolve = r }))
    const controller = new AbortController()

    const pending = loadAntigravityPlatformSwitch(controller.signal)
    controller.abort()

    resolve({ data: { stored: on, effective: on } })
    expect(await pending).toBe(false)
    expect(antigravityPlatformEnabled.value).toBe(false)
  })
})
