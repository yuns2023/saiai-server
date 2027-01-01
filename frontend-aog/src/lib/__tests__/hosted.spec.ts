import { beforeAll, describe, expect, it } from 'vitest'
import {
  PLAN_KINDS_BY_PLATFORM,
  feeRate,
  groupLabel,
  groupRate,
  groupRateText,
  isHostedGroup,
  localMidnight,
  planKindName,
  planKindsForPlatform,
  rangeProblem,
  rfc3339,
  sellPlanName,
  utcWindow
} from '../hosted'

/** Runs the block with the process time zone switched (Node re-reads TZ on assignment). */
function inZone(zone: string, fn: () => void): () => void {
  return () => {
    const saved = process.env.TZ
    process.env.TZ = zone
    try {
      fn()
    } finally {
      if (saved === undefined) delete process.env.TZ
      else process.env.TZ = saved
    }
  }
}

describe('hosted date range', () => {
  let zoneWorks = false
  beforeAll(inZone('Asia/Shanghai', () => {
    zoneWorks = new Date(2026, 10, 10).getTimezoneOffset() === -480
  }))

  it('time zone switching is available in this runner', () => {
    expect(zoneWorks).toBe(true)
  })

  it('rejects malformed and impossible dates', () => {
    expect(localMidnight('2026-02-30')).toBeNull()
    expect(localMidnight('2026/11/10')).toBeNull()
    expect(localMidnight('')).toBeNull()
    expect(rangeProblem('', '2026-11-10')).toBe('invalid')
  })

  it('formats RFC3339 without fractional seconds', () => {
    expect(rfc3339(new Date(Date.UTC(2026, 10, 9, 16, 0, 0, 0)))).toBe('2026-11-09T16:00:00Z')
  })

  it(
    'turns local days into a half-open UTC window (UTC+8)',
    inZone('Asia/Shanghai', () => {
      expect(utcWindow('2026-11-10', '2026-11-16')).toEqual({ start: '2026-11-09T16:00:00Z', end: '2026-11-16T16:00:00Z' })
      // A single day is one whole local day.
      expect(utcWindow('2026-11-16', '2026-11-16')).toEqual({ start: '2026-11-15T16:00:00Z', end: '2026-11-16T16:00:00Z' })
    })
  )

  it(
    'keeps local midnights across a DST change (America/New_York, 2026-11-01)',
    inZone('America/New_York', () => {
      expect(utcWindow('2026-10-31', '2026-11-01')).toEqual({ start: '2026-10-31T04:00:00Z', end: '2026-11-02T05:00:00Z' })
    })
  )

  it(
    'allows at most 31 days and never an inverted range',
    inZone('Asia/Shanghai', () => {
      expect(rangeProblem('2026-10-17', '2026-11-16')).toBeNull() // 31 days
      expect(rangeProblem('2026-10-16', '2026-11-16')).toBe('tooLong') // 32 days
      expect(utcWindow('2026-10-16', '2026-11-16')).toBeNull()
      expect(rangeProblem('2026-11-16', '2026-11-15')).toBe('inverted')
    })
  )

  it(
    'rejects 31 calendar days that are 31 days + 1 hour long (DST fall-back)',
    inZone('America/New_York', () => {
      // 2026-10-15..2026-11-14 spans the 2026-11-01 fall-back: 31 days and one hour.
      expect(rangeProblem('2026-10-15', '2026-11-14')).toBe('tooLong')
      expect(rangeProblem('2026-10-16', '2026-11-14')).toBeNull()
    })
  )
})

describe('hosted group rate', () => {
  const t = (key: string, named: Record<string, unknown>) => `${key}${named.rate !== undefined ? `:${named.rate}` : ''}`
  const normal = { id: 1, rate_multiplier: 1 }
  const charged = { id: 2, rate_multiplier: 1.2, hosted_usage_enabled: true }
  const free = { id: 3, rate_multiplier: 0, hosted_usage_enabled: true }
  const overrides = { 1: 0.5, 2: 0.5, 3: 0.5 }

  it('applies user overrides to normal groups only', () => {
    expect(groupRate(normal, overrides)).toBe(0.5)
    expect(groupRate(charged, overrides)).toBe(1.2)
    expect(groupRate(free, overrides)).toBe(0)
    expect(isHostedGroup(charged)).toBe(true)
    expect(isHostedGroup(normal)).toBe(false)
    expect(isHostedGroup(null)).toBe(false)
  })

  it('labels hosted groups by their fee, never "×rate"', () => {
    expect(groupRateText(normal, overrides, t)).toBe('×0.5')
    expect(groupRateText(charged, overrides, t)).toBe('keys.hostedFee:1.2')
    expect(groupRateText(free, overrides, t)).toBe('keys.hostedFree')
    expect(feeRate(1.23456)).toBe('1.2346')
    expect(feeRate(2)).toBe('2')
  })

  it('names an owner hosting group 我的托管号 and every other group by its name', () => {
    expect(groupLabel({ ...charged, name: '托管 · alice' }, t)).toBe('keys.myHosted')
    expect(groupLabel({ ...normal, name: 'Pro/Standard' }, t)).toBe('Pro/Standard')
    expect(groupLabel({ name: 'Max', hosted_usage_enabled: false }, t)).toBe('Max')
    expect(groupLabel(null, t)).toBe('')
  })

  it('formats selling plan names across Claude, Codex, Antigravity, Grok, and custom slugs', () => {
    expect(sellPlanName('pro')).toBe('Pro/Standard')
    expect(sellPlanName('max')).toBe('Max/Premium')
    expect(sellPlanName('ultra')).toBe('Ultra')
    expect(sellPlanName('codex_plus')).toBe('Codex Plus')
    expect(sellPlanName('codex_pro')).toBe('Codex Pro')
    expect(sellPlanName('codex_team')).toBe('Codex Team')
    expect(sellPlanName('agy_standard')).toBe('Antigravity Standard')
    expect(sellPlanName('agy_pro')).toBe('Antigravity Pro')
    expect(sellPlanName('agy_ultra')).toBe('Antigravity Ultra')
    expect(sellPlanName('grok_pro')).toBe('Grok Pro')
    expect(sellPlanName('grok_heavy')).toBe('Grok Heavy')
    expect(sellPlanName('CODEX_PRO')).toBe('Codex Pro')
    expect(sellPlanName('  custom_plan_v2  ')).toBe('custom_plan_v2')
    expect(sellPlanName('constructor')).toBe('constructor')
    expect(sellPlanName('toString')).toBe('toString')
    expect(sellPlanName('__proto__')).toBe('__proto__')
    expect(sellPlanName('')).toBe('')
    expect(sellPlanName(null)).toBe('')
    expect(sellPlanName(undefined)).toBe('')
  })

  it('formats all 13 plan kinds across all 4 platforms safely (prototype-safe)', () => {
    expect(PLAN_KINDS_BY_PLATFORM).toEqual({
      anthropic: ['pro', 'max', 'ultra', 'team_standard', 'team_premium'],
      openai: ['codex_plus', 'codex_pro', 'codex_team'],
      antigravity: ['agy_standard', 'agy_pro', 'agy_ultra'],
      grok: ['grok_pro', 'grok_heavy']
    })
    expect(planKindsForPlatform('openai')).toEqual(['codex_plus', 'codex_pro', 'codex_team'])
    expect(planKindsForPlatform('antigravity')).toEqual(['agy_standard', 'agy_pro', 'agy_ultra'])
    expect(planKindsForPlatform('grok')).toEqual(['grok_pro', 'grok_heavy'])
    expect(planKindsForPlatform('unknown')).toEqual(['pro', 'max', 'ultra', 'team_standard', 'team_premium'])

    const cases: Array<[string, string]> = [
      ['pro', 'Pro'],
      ['team_standard', 'Team Standard'],
      ['max', 'Max'],
      ['team_premium', 'Team Premium'],
      ['ultra', 'Ultra'],
      ['codex_plus', 'Codex Plus'],
      ['codex_pro', 'Codex Pro'],
      ['codex_team', 'Codex Team'],
      ['agy_standard', 'Antigravity Standard'],
      ['agy_pro', 'Antigravity Pro'],
      ['agy_ultra', 'Antigravity Ultra'],
      ['grok_pro', 'Grok Pro'],
      ['grok_heavy', 'Grok Heavy']
    ]
    for (const [k, label] of cases) expect(planKindName(k), k).toBe(label)
    for (const bad of ['', 'unknown', 'constructor', 'toString', '__proto__']) expect(planKindName(bad), bad).toBe('')
    expect(planKindName(null)).toBe('')
    expect(planKindName(undefined)).toBe('')
  })
})
