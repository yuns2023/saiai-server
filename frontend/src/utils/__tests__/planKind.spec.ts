import { describe, expect, it } from 'vitest'
import {
  ALL_PLAN_KINDS,
  PLAN_KINDS,
  accountPlanKind,
  isPlanKind,
  kindPlanMismatch,
  marketPlanForKind,
  planKindName,
  planKindsForPlatform,
  supportsPlanKindPlatform
} from '../planKind'

describe('planKind helpers', () => {
  it('keeps PLAN_KINDS scoped to the 5 Claude kinds and exposes platform-scoped lists', () => {
    expect(PLAN_KINDS).toEqual(['pro', 'team_standard', 'max', 'team_premium', 'ultra'])
    expect(isPlanKind('team_standard')).toBe(true)
    expect(isPlanKind('codex_plus')).toBe(false)
    expect(planKindsForPlatform('anthropic')).toEqual(PLAN_KINDS)
    expect(planKindsForPlatform('openai')).toEqual(['codex_plus', 'codex_pro', 'codex_team'])
    expect(planKindsForPlatform('antigravity')).toEqual(['agy_standard', 'agy_pro', 'agy_ultra'])
    expect(planKindsForPlatform('grok')).toEqual(['grok_pro', 'grok_heavy'])
    expect(planKindsForPlatform('gemini')).toEqual([])
    expect(planKindsForPlatform('constructor')).toEqual([])
    expect(supportsPlanKindPlatform('antigravity')).toBe(true)
    expect(supportsPlanKindPlatform('grok')).toBe(true)
    expect(supportsPlanKindPlatform('gemini')).toBe(false)
    expect(accountPlanKind({ hosted_plan_kind: 'agy_ultra', claude_plan_kind: null })).toBe('agy_ultra')
    expect(accountPlanKind({ hosted_plan_kind: null, claude_plan_kind: 'max' })).toBe('max')
    expect(accountPlanKind({ hosted_plan_kind: null, claude_plan_kind: null })).toBeNull()
  })

  it('maps all 13 plan kinds to readable names and market plan slugs safely', () => {
    expect(ALL_PLAN_KINDS).toHaveLength(13)
    const cases: Array<[string, string, string]> = [
      ['pro', 'Pro', 'pro'],
      ['team_standard', 'Team Standard', 'pro'],
      ['max', 'Max', 'max'],
      ['team_premium', 'Team Premium', 'max'],
      ['ultra', 'Ultra', 'ultra'],
      ['codex_plus', 'Codex Plus', 'codex_plus'],
      ['codex_pro', 'Codex Pro', 'codex_pro'],
      ['codex_team', 'Codex Team', 'codex_team'],
      ['agy_standard', 'Antigravity Standard', 'agy_standard'],
      ['agy_pro', 'Antigravity Pro', 'agy_pro'],
      ['agy_ultra', 'Antigravity Ultra', 'agy_ultra'],
      ['grok_pro', 'Grok Pro', 'grok_pro'],
      ['grok_heavy', 'Grok Heavy', 'grok_heavy']
    ]
    for (const [kind, name, marketPlan] of cases) {
      expect(planKindName(kind), kind).toBe(name)
      expect(marketPlanForKind(kind), kind).toBe(marketPlan)
      expect(kindPlanMismatch(kind, marketPlan), kind).toBe(false)
    }
    expect(kindPlanMismatch('codex_pro', 'codex_plus')).toBe(true)
    expect(kindPlanMismatch('grok_heavy', 'grok_pro')).toBe(true)
    for (const bad of ['', 'unknown', 'constructor', 'toString', '__proto__']) {
      expect(planKindName(bad), bad).toBe('')
      expect(marketPlanForKind(bad), bad).toBe('')
    }
  })
})
