import { afterEach, describe, expect, it } from 'vitest'
import {
  SUPPORTED_PLATFORMS,
  antigravityPlatformEnabled,
  groupWritablePlatforms,
  isGroupWritablePlatform,
  isSupportedPlatform,
  platformLabel
} from '../platforms'

describe('platforms', () => {
  it('only anthropic and openai can be written', () => {
    expect([...SUPPORTED_PLATFORMS]).toEqual(['anthropic', 'openai'])
    for (const p of ['gemini', 'antigravity', 'sora', '', null, undefined, 'Anthropic']) {
      expect(isSupportedPlatform(p)).toBe(false)
    }
  })

  it('labels unknown platforms with the raw value', () => {
    expect(platformLabel('anthropic')).toBe('Anthropic')
    expect(platformLabel('openai')).toBe('OpenAI')
    expect(platformLabel('gemini')).toBe('gemini')
    expect(platformLabel(null)).toBe('')
  })
})

describe('antigravity platform switch', () => {
  afterEach(() => {
    antigravityPlatformEnabled.value = false
  })

  it('is off by default: antigravity stays a retired raw value', () => {
    expect(antigravityPlatformEnabled.value).toBe(false)
    expect(isGroupWritablePlatform('antigravity')).toBe(false)
    expect(groupWritablePlatforms()).toEqual(['anthropic', 'openai'])
    expect(platformLabel('antigravity')).toBe('antigravity')
  })

  it('with the switch on, groups may use antigravity; accounts/whitelist stay unchanged', () => {
    antigravityPlatformEnabled.value = true
    expect(isGroupWritablePlatform('antigravity')).toBe(true)
    expect(groupWritablePlatforms()).toEqual(['anthropic', 'openai', 'antigravity'])
    expect(platformLabel('antigravity')).toBe('Antigravity')
    expect(isSupportedPlatform('antigravity')).toBe(false)
    for (const p of ['gemini', 'sora', '', null, undefined]) {
      expect(isGroupWritablePlatform(p)).toBe(false)
    }
  })
})
