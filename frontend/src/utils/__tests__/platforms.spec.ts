import { describe, expect, it } from 'vitest'
import { SUPPORTED_PLATFORMS, isSupportedPlatform, platformLabel } from '../platforms'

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
