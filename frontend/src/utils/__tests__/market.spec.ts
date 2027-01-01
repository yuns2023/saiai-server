import { describe, expect, it } from 'vitest'
import {
  capBelowMin,
  policyBlocksAsk,
  askRateCsv,
  usagePricingCsv,
  checkAskRange,
  checkCap,
  groupAskRange,
  isAskGroup,
  isMarketTierEligible,
  keyMarketErrorText,
  MARKET_REASON_CODES,
  marketErrorCode,
  marketErrorText,
  marketPlanLabel,
  marketPlanOptions,
  marketPlanPresets,
  marketReasonText,
  normalisePrice,
  planTiers,
  priceText,
  samePrice,
  supportsMarketTier,
  usageRateText,
  validCutRate,
  validIntIn,
  validMarketPlan,
  validMinConvert
} from '../market'
import zh from '@/i18n/locales/zh'
import en from '@/i18n/locales/en'

const t = (key: string) => key

describe('market utils', () => {
  it('cut rate: 0..1, at most 4 decimals, 0 is a value', () => {
    expect(validCutRate(0)).toBe(true)
    expect(validCutRate(0.2)).toBe(true)
    expect(validCutRate(0.1234)).toBe(true)
    expect(validCutRate(1)).toBe(true)
    expect(validCutRate(0.12345)).toBe(false)
    expect(validCutRate(1.0001)).toBe(false)
    expect(validCutRate(-0.1)).toBe(false)
    expect(validCutRate('')).toBe(false)
    expect(validCutRate(NaN)).toBe(false)
    expect(validCutRate(1e-5)).toBe(false)
  })

  it('min convert: 0.01..10000 with 2 decimals; integers in range', () => {
    expect(validMinConvert(1)).toBe(true)
    expect(validMinConvert(0.01)).toBe(true)
    expect(validMinConvert(0)).toBe(false)
    expect(validMinConvert(1.005)).toBe(false)
    expect(validMinConvert(10000.01)).toBe(false)
    expect(validIntIn(0, 0, 90)).toBe(true)
    expect(validIntIn(1.5, 0, 90)).toBe(false)
    expect(validIntIn('', 0, 90)).toBe(false)
  })

  it('tier eligibility mirrors the server rule across anthropic, openai, antigravity, and grok', () => {
    const ok = { platform: 'anthropic', subscription_type: 'standard', hosted_usage_enabled: false, rate_multiplier: 1.2, fallback_group_id: null }
    for (const platform of ['anthropic', 'openai', 'antigravity', 'grok']) {
      expect(supportsMarketTier(platform), platform).toBe(true)
      expect(isMarketTierEligible({ ...ok, platform }), platform).toBe(true)
    }
    for (const platform of ['gemini', 'sora', '', undefined]) {
      expect(supportsMarketTier(platform), String(platform)).toBe(false)
      expect(isMarketTierEligible({ ...ok, platform }), String(platform)).toBe(false)
    }
    expect(isMarketTierEligible({ ...ok, subscription_type: 'subscription' })).toBe(false)
    expect(isMarketTierEligible({ ...ok, hosted_usage_enabled: true })).toBe(false)
    expect(isMarketTierEligible({ ...ok, rate_multiplier: 0 })).toBe(false)
    expect(isMarketTierEligible({ ...ok, rate_multiplier: 0.00004 })).toBe(false)
    expect(isMarketTierEligible({ ...ok, rate_multiplier: '' })).toBe(false)
    expect(isMarketTierEligible({ ...ok, fallback_group_id: 5 })).toBe(false)
  })

  it('provides per-platform market plan presets, display labels, and custom slug fallback', () => {
    expect(marketPlanPresets('anthropic').map((p) => p.slug)).toEqual(['pro', 'max', 'ultra'])
    expect(marketPlanPresets('openai').map((p) => p.slug)).toEqual(['codex_plus', 'codex_pro', 'codex_team'])
    expect(marketPlanPresets('antigravity').map((p) => p.slug)).toEqual(['agy_standard', 'agy_pro', 'agy_ultra'])
    expect(marketPlanPresets('grok').map((p) => p.slug)).toEqual(['grok_pro', 'grok_heavy'])
    expect(marketPlanPresets('gemini')).toEqual([])

    expect(marketPlanLabel('pro')).toBe('Pro/Standard')
    expect(marketPlanLabel('max')).toBe('Max/Premium')
    expect(marketPlanLabel('ultra')).toBe('Ultra')
    expect(marketPlanLabel('codex_plus')).toBe('Codex Plus')
    expect(marketPlanLabel('codex_pro')).toBe('Codex Pro')
    expect(marketPlanLabel('codex_team')).toBe('Codex Team')
    expect(marketPlanLabel('agy_standard')).toBe('Antigravity Standard')
    expect(marketPlanLabel('agy_pro')).toBe('Antigravity Pro')
    expect(marketPlanLabel('agy_ultra')).toBe('Antigravity Ultra')
    expect(marketPlanLabel('grok_pro')).toBe('Grok Pro')
    expect(marketPlanLabel('grok_heavy')).toBe('Grok Heavy')
    expect(marketPlanLabel(' custom_tier_1 ')).toBe('custom_tier_1')
    expect(marketPlanLabel('constructor')).toBe('constructor')
    expect(marketPlanLabel('toString')).toBe('toString')
    expect(marketPlanLabel('__proto__')).toBe('__proto__')
    expect(marketPlanLabel('')).toBe('')
    expect(marketPlanLabel(null)).toBe('')
  })

  it('covers all backend ineligible reasons in zh and en locales', () => {
    expect(MARKET_REASON_CODES).toContain('not_oauth')
    expect(MARKET_REASON_CODES).toContain('missing_platform_marker')
    for (const code of MARKET_REASON_CODES) {
      expect((zh.market.reasons as Record<string, unknown>)[code], `zh:${code}`).toBeTypeOf('string')
      expect((en.market.reasons as Record<string, unknown>)[code], `en:${code}`).toBeTypeOf('string')
    }
    const te = (key: string) => key === 'market.reasons.not_oauth' || key === 'market.reasons.missing_platform_marker'
    const tp = (key: string, p?: Record<string, unknown>) => (p ? `${key}:${JSON.stringify(p)}` : key)
    expect(marketReasonText('not_oauth', tp, te)).toBe('market.reasons.not_oauth')
    expect(marketReasonText('missing_platform_marker', tp, te)).toBe('market.reasons.missing_platform_marker')
    expect(marketReasonText('unknown_code', tp, te)).toBe('market.reasons.other:{"code":"unknown_code"}')
  })

  it('maps tier errors to plain text and keeps the server bound for invalid params', () => {
    expect(marketErrorCode({ reason: 'MARKET_TIER_RATE_OVERRIDE' })).toBe('MARKET_TIER_RATE_OVERRIDE')
    expect(marketErrorCode({ code: 'MARKET_TIER_FALLBACK' })).toBe('MARKET_TIER_FALLBACK')
    expect(marketErrorCode({ reason: 'OTHER' })).toBe('')
    expect(marketErrorText({ reason: 'MARKET_TIER_FALLBACK', message: 'x' }, t, 'f')).toBe('market.errors.MARKET_TIER_FALLBACK')
    expect(marketErrorText({ reason: 'MARKET_INVALID_PARAMS', message: 'reserved_concurrency must be at most the account concurrency - 1' }, t, 'f')).toBe(
      'market.errors.MARKET_INVALID_PARAMS（reserved_concurrency must be at most the account concurrency - 1）'
    )
    expect(marketErrorText({ message: 'boom' }, t, 'f')).toBe('boom')
    expect(marketErrorText(null, t, 'f')).toBe('f')
  })

  it('plan slug: the server rule ^[a-z0-9][a-z0-9_-]{0,31}$', () => {
    for (const ok of ['pro', 'max', 'ultra', 'max-2', 'a_b', '0', 'a'.repeat(32)]) expect(validMarketPlan(ok), ok).toBe(true)
    for (const bad of ['', 'Max', '-max', '_max', 'max plan', 'a'.repeat(33), ' max', null, 3]) expect(validMarketPlan(bad), String(bad)).toBe(false)
  })

  it('plan choices: distinct plans of active market tiers (per platform), sorted', () => {
    const g = (id: number, over: Record<string, unknown>) => ({ id, name: `g${id}`, platform: 'anthropic', status: 'active', rate_multiplier: 1, market_tier: true, market_plan: 'max', ...over }) as never
    const groups = [
      g(1, {}),
      g(2, { market_plan: 'pro' }),
      g(3, {}),
      g(4, { status: 'inactive', market_plan: 'ultra' }),
      g(5, { market_plan: null }),
      g(6, { market_tier: false, market_plan: 'stale' }),
      g(7, { platform: 'openai', market_plan: 'oai' })
    ]
    expect(marketPlanOptions(groups, 'anthropic')).toEqual(['max', 'pro'])
    expect(marketPlanOptions(groups)).toEqual(['max', 'oai', 'pro'])
    expect(planTiers(groups, 'anthropic').map((x: { id: number }) => x.id)).toEqual([1, 2, 3])
  })

  it('maps the plan errors', () => {
    expect(marketErrorText({ reason: 'MARKET_PLAN_REQUIRES_TIER', message: 'x' }, t, 'f')).toBe('market.errors.MARKET_PLAN_REQUIRES_TIER')
    expect(marketErrorText({ reason: 'MARKET_PLAN_UNKNOWN', message: 'x' }, t, 'f')).toBe('market.errors.MARKET_PLAN_UNKNOWN')
    expect(marketErrorText({ reason: 'MARKET_PLAN_INVALID', message: 'x' }, t, 'f')).toBe('market.errors.MARKET_PLAN_INVALID')
  })
})

describe('free pricing utils', () => {
  it('ask range: each bound > 0 with ≤ 4 decimals, min ≤ max (width need not fit the step); normalised', () => {
    expect(checkAskRange('0.2000', '0.6', '0.050')).toEqual({ range: { min: '0.2', max: '0.6', step: '0.05' } })
    expect(checkAskRange('0.3', '0.3', '0.1')).toEqual({ range: { min: '0.3', max: '0.3', step: '0.1' } })
    expect(checkAskRange('0.2', '0.5', '0.2')).toEqual({ range: { min: '0.2', max: '0.5', step: '0.2' } })
    expect(checkAskRange('', '0.6', '0.05')).toEqual({ problem: 'empty', field: 'min' })
    expect(checkAskRange('0', '0.6', '0.05')).toEqual({ problem: 'invalid', field: 'min' })
    expect(checkAskRange('0.2', '0.60001', '0.05')).toEqual({ problem: 'decimals', field: 'max' })
    expect(checkAskRange('0.2', '0.6', '0')).toEqual({ problem: 'invalid', field: 'step' })
    expect(checkAskRange('0.7', '0.6', '0.05')).toEqual({ problem: 'order', field: 'max' })
    expect(checkAskRange('1e-2', '0.6', '0.05')).toEqual({ problem: 'invalid', field: 'min' })
  })

  it('prices: display, normalisation, exact comparison', () => {
    expect(priceText('0.2000')).toBe('0.20')
    expect(priceText('0.125')).toBe('0.125')
    expect(priceText(null)).toBe('—')
    expect(normalisePrice('0.3500')).toBe('0.35')
    expect(normalisePrice('abc')).toBeNull()
    expect(samePrice('0.35', '0.3500')).toBe(true)
    expect(samePrice(null, null)).toBe(false)
  })

  it('groups and caps', () => {
    const ask = { market_pricing: 'ask', market_ask_min: '0.2000', market_ask_max: '0.6000', market_ask_step: '0.0500' }
    expect(isAskGroup(ask)).toBe(true)
    expect(isAskGroup({ market_pricing: 'fixed' })).toBe(false)
    expect(isAskGroup(undefined)).toBe(false)
    expect(groupAskRange(ask)).toEqual({ min: '0.2000', max: '0.6000', step: '0.0500' })
    expect(checkCap('0.2', '0.2000')).toEqual({ cap: '0.2' })
    expect(checkCap('0.99', '0.2000')).toEqual({ cap: '0.99' })
    expect(checkCap('0.19', '0.2000')).toEqual({ problem: 'belowMin' })
    expect(checkCap('', '0.2')).toEqual({ problem: 'empty' })
    expect(checkCap(null, '0.2')).toEqual({ problem: 'empty' })
  })

  it('usage CSV: ask rate with 4 decimals (empty when missing), others left to the caller; pricing label column', () => {
    expect(askRateCsv({ rate_multiplier: 0.125, market_pricing_mode: 'ask' })).toBe('0.1250')
    expect(askRateCsv({ rate_multiplier: null, market_pricing_mode: 'ask' })).toBe('')
    expect(askRateCsv({ rate_multiplier: 1.6, market_pricing_mode: 'fixed' })).toBeNull()
    expect(askRateCsv({ rate_multiplier: 1.6 })).toBeNull()
    expect(usagePricingCsv({ market_pricing_mode: 'ask' }, t)).toBe('usage.pricingAsk')
    expect(usagePricingCsv({ market_pricing_mode: 'fixed' }, t)).toBe('usage.pricingFixed')
    expect(usagePricingCsv({ market_pricing_mode: null }, t)).toBe('')
    expect(usagePricingCsv(undefined, t)).toBe('')
  })

  it('cap below a raised minimum; smart switching policies refused on an ask tier', () => {
    const ask = { market_pricing: 'ask', market_ask_min: '0.2000', market_ask_max: '0.6000', market_ask_step: '0.0500' }
    expect(capBelowMin('0.15', ask)).toBe(true)
    expect(capBelowMin('0.2', ask)).toBe(false)
    expect(capBelowMin(null, ask)).toBe(false)
    expect(capBelowMin('0.15', { market_pricing: 'fixed' })).toBe(false)
    expect(policyBlocksAsk({ enabled: true, group_ids: [] })).toBe(true)
    expect(policyBlocksAsk({ enabled: false, group_ids: [3] })).toBe(true)
    expect(policyBlocksAsk({ enabled: false, group_ids: [] })).toBe(false)
    expect(policyBlocksAsk(undefined)).toBe(false)
  })

  it('usage lines: an ask line shows 4 decimals, others 2', () => {
    expect(usageRateText({ rate_multiplier: 0.125, market_pricing_mode: 'ask' })).toEqual({ ask: true, text: '0.1250x' })
    expect(usageRateText({ rate_multiplier: 1.6, market_pricing_mode: 'fixed' })).toEqual({ ask: false, text: '1.60x' })
    expect(usageRateText({ rate_multiplier: 1.6 })).toEqual({ ask: false, text: '1.60x' })
    expect(usageRateText(null)).toEqual({ ask: false, text: '1.00x' })
    expect(usageRateText({ rate_multiplier: null, market_pricing_mode: 'ask' })).toEqual({ ask: true, text: '—' })
  })

  it('error texts: key refusals for users, and the same codes in admin calls', () => {
    const tp = (key: string, p?: Record<string, unknown>) => (p ? `${key}:${JSON.stringify(p)}` : key)
    expect(keyMarketErrorText({ reason: 'MARKET_CAP_BELOW_MIN', metadata: { min: '0.2500' } }, tp)).toBe('keys.market.errors.MARKET_CAP_BELOW_MIN:{"min":"0.25"}')
    expect(keyMarketErrorText({ reason: 'MARKET_CAP_BELOW_MIN', metadata: { min: 'x' } }, tp)).toBe('keys.market.errors.MARKET_CAP_BELOW_MIN_NO_MIN')
    expect(keyMarketErrorText({ reason: 'MARKET_ASK_SMART_SWITCH_FORBIDDEN' }, tp)).toBe('keys.market.errors.MARKET_ASK_SMART_SWITCH_FORBIDDEN')
    expect(keyMarketErrorText({ reason: 'OTHER' }, tp)).toBe('')
    for (const code of [
      'MARKET_PRICING_IMMUTABLE',
      'MARKET_ASK_RANGE_INVALID',
      'MARKET_ASK_ROUTING_FORBIDDEN',
      'MARKET_ASK_OVERRIDE_FORBIDDEN',
      'MARKET_ASK_ADMIN_MEMBER_FORBIDDEN',
      'MARKET_CAP_REQUIRED',
      'MARKET_CAP_BELOW_MIN',
      'MARKET_CAP_INVALID',
      'MARKET_ASK_SMART_SWITCH_FORBIDDEN'
    ]) {
      expect(marketErrorCode({ reason: code })).toBe(code)
      expect(marketErrorText({ reason: code, message: 'server words' }, t, 'fallback')).toBe(`market.errors.${code}`)
    }
  })
})
