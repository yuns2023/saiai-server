import { describe, expect, it } from 'vitest'
import {
  allowedGroups,
  isAllowedPlatform,
  isSupportedPlatform,
  PLATFORM_META,
  PLATFORM_ORDER,
  platformMeta,
  visiblePlatforms
} from '../platforms'

describe('platforms', () => {
  it('defines canonical order and metadata for all four supported platforms', () => {
    expect(PLATFORM_ORDER).toEqual(['anthropic', 'openai', 'antigravity', 'grok'])
    expect(PLATFORM_META.anthropic).toMatchObject({ displayName: 'Claude Code', badge: 'Claude', launchCommand: 'claude' })
    expect(PLATFORM_META.openai).toMatchObject({ displayName: 'Codex', badge: 'Codex', launchCommand: 'codex', aitpLaunchCommand: 'aitp codex' })
    expect(PLATFORM_META.antigravity).toMatchObject({ displayName: 'Antigravity', badge: 'AGY', launchCommand: 'agy', aitpLaunchCommand: 'aitp agy' })
    expect(PLATFORM_META.grok).toMatchObject({ displayName: 'Grok', badge: 'Grok', launchCommand: 'grok', aitpLaunchCommand: 'aitp grok' })
    expect(isSupportedPlatform('anthropic')).toBe(true)
    expect(isSupportedPlatform('openai')).toBe(true)
    expect(isSupportedPlatform('antigravity')).toBe(true)
    expect(isSupportedPlatform('grok')).toBe(true)
    expect(isSupportedPlatform('gemini')).toBe(false)
    expect(platformMeta('openai')?.badge).toBe('Codex')
    expect(platformMeta('gemini')).toBeNull()
  })

  it('allows anthropic and openai by default and fails closed for antigravity, grok, retired and unknown platforms', () => {
    expect(isAllowedPlatform('anthropic')).toBe(true)
    expect(isAllowedPlatform('openai')).toBe(true)
    for (const p of ['antigravity', 'grok', 'gemini', 'sora', '', null, undefined]) {
      expect(isAllowedPlatform(p), String(p)).toBe(false)
    }
    expect(visiblePlatforms()).toEqual(['anthropic', 'openai'])
  })

  it('gates antigravity and grok strictly behind their visibility switches', () => {
    expect(isAllowedPlatform('antigravity', { antigravity: false })).toBe(false)
    expect(isAllowedPlatform('antigravity', { antigravity: true })).toBe(true)
    expect(isAllowedPlatform('grok', { grok: false })).toBe(false)
    expect(isAllowedPlatform('grok', { grok: true })).toBe(true)
    expect(isAllowedPlatform('gemini', { antigravity: true, grok: true })).toBe(false)

    expect(visiblePlatforms({ antigravity: true })).toEqual(['anthropic', 'openai', 'antigravity'])
    expect(visiblePlatforms({ grok: true })).toEqual(['anthropic', 'openai', 'grok'])
    expect(visiblePlatforms({ antigravity: true, grok: true })).toEqual(['anthropic', 'openai', 'antigravity', 'grok'])
  })

  it('filters groups according to visibility', () => {
    const groups = [
      { id: 1, platform: 'anthropic' },
      { id: 2, platform: 'openai' },
      { id: 3, platform: 'gemini' },
      { id: 4, platform: 'antigravity' },
      { id: 5, platform: 'grok' },
      { id: 6, platform: null }
    ]
    expect(allowedGroups(groups).map((g) => g.id)).toEqual([1, 2])
    expect(allowedGroups(groups, { antigravity: true }).map((g) => g.id)).toEqual([1, 2, 4])
    expect(allowedGroups(groups, { grok: true }).map((g) => g.id)).toEqual([1, 2, 5])
    expect(allowedGroups(groups, { antigravity: true, grok: true }).map((g) => g.id)).toEqual([1, 2, 4, 5])
  })
})
