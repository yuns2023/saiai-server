import { afterEach, describe, expect, it } from 'vitest'
import {
  SUPPORTED_PLATFORMS,
  antigravityPlatformEnabled,
  antigravityUserVisibleEnabled,
  groupWritablePlatforms,
  isAntigravityDisplayVisible,
  isAntigravityKeySetupEligible,
  isGrokKeySetupEligible,
  isGroupWritablePlatform,
  isSupportedPlatform,
  platformLabel,
  resolveAntigravityKeyGroup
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

describe('antigravity user display scope and key setup eligibility', () => {
  afterEach(() => {
    antigravityPlatformEnabled.value = false
    antigravityUserVisibleEnabled.value = false
  })

  it('scopes display visibility independently for admin vs user', () => {
    antigravityPlatformEnabled.value = true
    antigravityUserVisibleEnabled.value = false
    expect(isAntigravityDisplayVisible('admin')).toBe(true)
    expect(isAntigravityDisplayVisible('user')).toBe(false)
    expect(platformLabel('antigravity', 'admin')).toBe('Antigravity')
    expect(platformLabel('antigravity', 'user')).toBe('antigravity')

    antigravityPlatformEnabled.value = false
    antigravityUserVisibleEnabled.value = true
    expect(isAntigravityDisplayVisible('admin')).toBe(false)
    expect(isAntigravityDisplayVisible('user')).toBe(true)
    expect(platformLabel('antigravity', 'admin')).toBe('antigravity')
    expect(platformLabel('antigravity', 'user')).toBe('Antigravity')
  })

  it('resolves complete group strictly and enforces active self-use + subscription membership', () => {
    const selfUse = {
      id: 10, platform: 'antigravity', status: 'active' as const,
      market_tier: false, hosted_usage_enabled: false, subscription_type: 'standard' as const
    }
    const subGroup = {
      id: 11, platform: 'antigravity', status: 'active' as const,
      market_tier: false, hosted_usage_enabled: false, subscription_type: 'subscription' as const
    }
    const marketGroup = { ...selfUse, id: 12, market_tier: true }
    const hostedGroup = { ...selfUse, id: 13, hosted_usage_enabled: true }
    const inactiveGroup = { ...selfUse, id: 14, status: 'inactive' as const }

    // Hidden when public flag is false
    expect(isAntigravityKeySetupEligible({ group_id: 10, group: selfUse as any }, [selfUse], false)).toBe(false)

    // Eligible standard key
    expect(isAntigravityKeySetupEligible({ group_id: 10, group: selfUse as any }, [selfUse], true)).toBe(true)

    // Newly created key without embedded group falls back to availableGroups
    expect(resolveAntigravityKeyGroup({ group_id: 10, group: undefined }, [selfUse])).toEqual(selfUse)
    expect(isAntigravityKeySetupEligible({ group_id: 10, group: undefined }, [selfUse], true)).toBe(true)

    // Incomplete embedded group falls back to availableGroups
    expect(isAntigravityKeySetupEligible(
      { group_id: 10, group: { id: 10, platform: 'antigravity' } as any },
      [selfUse],
      true
    )).toBe(true)

    // Incomplete embedded group with NO available fallback fails closed (missing flags)
    expect(isAntigravityKeySetupEligible(
      { group_id: 10, group: { id: 10, platform: 'antigravity', status: 'active' } as any },
      [],
      true
    )).toBe(false)

    // Contradictory embedded vs available group fails closed
    expect(resolveAntigravityKeyGroup({ group_id: 10, group: { ...selfUse, market_tier: true } as any }, [selfUse])).toBeNull()
    expect(isAntigravityKeySetupEligible({ group_id: 10, group: { ...selfUse, status: 'inactive' } as any }, [selfUse], true)).toBe(false)

    // Market, inactive, invalid group_id fail closed; hosted self-use group is eligible
    expect(isAntigravityKeySetupEligible({ group_id: 12, group: marketGroup as any }, [marketGroup], true)).toBe(false)
    expect(isAntigravityKeySetupEligible({ group_id: 13, group: hostedGroup as any }, [hostedGroup], true)).toBe(true)
    expect(isAntigravityKeySetupEligible({ group_id: 14, group: inactiveGroup as any }, [inactiveGroup], true)).toBe(false)
    expect(isAntigravityKeySetupEligible({ group_id: 0, group: { ...selfUse, id: 0 } as any }, [], true)).toBe(false)

    // Subscription group requires presence in loaded availableGroups
    expect(isAntigravityKeySetupEligible({ group_id: 11, group: subGroup as any }, [], true)).toBe(false)
    expect(isAntigravityKeySetupEligible({ group_id: 11, group: subGroup as any }, [subGroup], true)).toBe(true)
  })

  it('enforces Grok key setup eligibility strictly with fail-closed gates', () => {
    const grokSelfUse = {
      id: 20, platform: 'grok', status: 'active' as const,
      market_tier: false, hosted_usage_enabled: false, subscription_type: 'standard' as const
    }
    const grokSub = {
      id: 21, platform: 'grok', status: 'active' as const,
      market_tier: false, hosted_usage_enabled: false, subscription_type: 'subscription' as const
    }
    const grokMarket = { ...grokSelfUse, id: 22, market_tier: true }
    const grokHosted = { ...grokSelfUse, id: 23, hosted_usage_enabled: true }
    const grokInactive = { ...grokSelfUse, id: 24, status: 'inactive' as const }
    const agySelfUse = { ...grokSelfUse, id: 25, platform: 'antigravity' }

    expect(isGrokKeySetupEligible({ group_id: 20, group: grokSelfUse as any }, [grokSelfUse], false)).toBe(false)
    expect(isGrokKeySetupEligible({ group_id: 20, group: grokSelfUse as any }, [grokSelfUse], true)).toBe(true)
    expect(isGrokKeySetupEligible({ group_id: 20, group: undefined }, [grokSelfUse], true)).toBe(true)
    expect(isGrokKeySetupEligible({ group_id: 20, group: { id: 20, platform: 'grok' } as any }, [grokSelfUse], true)).toBe(true)
    expect(isGrokKeySetupEligible({ group_id: 20, group: { id: 20, platform: 'grok', status: 'active' } as any }, [], true)).toBe(false)
    expect(isGrokKeySetupEligible({ group_id: 20, group: { ...grokSelfUse, market_tier: true } as any }, [grokSelfUse], true)).toBe(false)
    expect(isGrokKeySetupEligible({ group_id: 22, group: grokMarket as any }, [grokMarket], true)).toBe(false)
    expect(isGrokKeySetupEligible({ group_id: 23, group: grokHosted as any }, [grokHosted], true)).toBe(true)
    expect(isGrokKeySetupEligible({ group_id: 24, group: grokInactive as any }, [grokInactive], true)).toBe(false)
    expect(isGrokKeySetupEligible({ group_id: 25, group: agySelfUse as any }, [agySelfUse], true)).toBe(false)
    expect(isGrokKeySetupEligible({ group_id: 0, group: { ...grokSelfUse, id: 0 } as any }, [], true)).toBe(false)
    expect(isGrokKeySetupEligible({ group_id: 21, group: grokSub as any }, [], true)).toBe(false)
    expect(isGrokKeySetupEligible({ group_id: 21, group: grokSub as any }, [grokSub], true)).toBe(true)
  })
})
