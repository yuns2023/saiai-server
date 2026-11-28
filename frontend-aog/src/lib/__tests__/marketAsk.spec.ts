import { describe, expect, it } from 'vitest'
import type { MarketTierOption, OwnerMarketView } from '@/api/market'
import { groupRateText } from '../hosted'
import {
  capBelowMin,
  checkAsk,
  checkCap,
  errorAskRange,
  errorNextAskChangeAt,
  groupAskRange,
  isAskChangeTooSoonError,
  isAskGroup,
  isAskInvalidError,
  isAskTier,
  keyMarketErrorText,
  marketErrorKey,
  mixedPricing,
  pickableTiers,
  priceText,
  rateUnits,
  samePrice,
  tierAskRange
} from '../market'

const RANGE = { min: '0.2000', max: '0.6000', step: '0.0500' }
const ASK: MarketTierOption = { group_id: 7, name: 'T3', rate_multiplier: 1, available: true, admin_member: false, pricing: 'ask', ask_min: '0.2000', ask_max: '0.6000', ask_step: '0.0500' }
const FIXED: MarketTierOption = { group_id: 4, name: 'T2', rate_multiplier: 1.6, available: true, admin_member: false }

function view(over: Partial<OwnerMarketView> = {}): OwnerMarketView {
  return {
    account_id: 1, market_enabled: true, status: 'unlisted', selected_group_id: null, version: 1, plan: 'max', mode: 'self_use', cooldown_hours: 24,
    next_switch_at: null, allowed_tiers: [FIXED, ASK], unavailable_reasons: [], can_list: true, can_unlist: false, upstream_windows: [], free_pricing_enabled: true,
    ...over
  }
}

const t = (key: string, values?: Record<string, unknown>) => (values ? `${key}:${JSON.stringify(values)}` : key)

describe('free pricing helpers (owner side)', () => {
  it('reads prices as exact 4-decimal units and shows them with at least 2 places', () => {
    expect(rateUnits('0.35')).toBe(3500)
    expect(rateUnits(' 0.3500 ')).toBe(3500)
    expect(rateUnits('1')).toBe(10000)
    expect(rateUnits('0.12345')).toBeNull()
    expect(rateUnits('-0.1')).toBeNull()
    expect(rateUnits('1e-2')).toBeNull()
    expect(rateUnits(null)).toBeNull()
    expect(priceText('0.2000')).toBe('0.20')
    expect(priceText('0.125')).toBe('0.125')
    expect(priceText('1')).toBe('1.00')
    expect(priceText('weird')).toBe('weird')
    expect(priceText(null)).toBe('—')
    expect(samePrice('0.35', '0.3500')).toBe(true)
    expect(samePrice('0.35', '0.36')).toBe(false)
    expect(samePrice('x', 'x')).toBe(false)
  })

  it('checks a sell price against range and grid (min, max on the grid, cap of 4 decimals)', () => {
    expect(checkAsk('0.2', RANGE)).toEqual({ ask: '0.2' })
    expect(checkAsk('0.6000', RANGE)).toEqual({ ask: '0.6' })
    expect(checkAsk('0.35', RANGE)).toEqual({ ask: '0.35' })
    expect(checkAsk('', RANGE)).toEqual({ problem: 'empty' })
    expect(checkAsk('0', RANGE)).toEqual({ problem: 'invalid' })
    expect(checkAsk('.5', RANGE)).toEqual({ problem: 'invalid' })
    expect(checkAsk('0.35001', RANGE)).toEqual({ problem: 'decimals' })
    expect(checkAsk('0.15', RANGE)).toEqual({ problem: 'range' })
    expect(checkAsk('0.65', RANGE)).toEqual({ problem: 'range' })
    expect(checkAsk('0.33', RANGE)).toEqual({ problem: 'grid' })
    // The width need not be a multiple of the step: the highest price is then off the grid.
    expect(checkAsk('0.5', { min: '0.2', max: '0.5', step: '0.2' })).toEqual({ problem: 'grid' })
    expect(checkAsk('0.4', { min: '0.2', max: '0.5', step: '0.2' })).toEqual({ ask: '0.4' })
    // Without a readable range only the number is checked.
    expect(checkAsk('9.99', null)).toEqual({ ask: '9.99' })
  })

  it('tier helpers: ask detection, range, mixed plans; ask tiers are not pickable while free pricing is closed', () => {
    expect(isAskTier(ASK)).toBe(true)
    expect(isAskTier(FIXED)).toBe(false)
    expect(tierAskRange(ASK)).toEqual(RANGE)
    expect(tierAskRange({ ...ASK, ask_step: null })).toBeNull()
    expect(mixedPricing(view())).toBe(true)
    expect(mixedPricing(view({ allowed_tiers: [ASK] }))).toBe(false)
    expect(pickableTiers(view()).map((x) => x.group_id)).toEqual([4, 7])
    expect(pickableTiers(view({ free_pricing_enabled: false })).map((x) => x.group_id)).toEqual([4])
    expect(pickableTiers(view({ free_pricing_enabled: undefined })).map((x) => x.group_id)).toEqual([4])
  })

  it('errors: too-soon time, refused range and their keys', () => {
    const soon = { status: 429, reason: 'MARKET_ASK_CHANGE_TOO_SOON', metadata: { next_ask_change_at: '2026-11-28T10:00:00Z' } }
    expect(isAskChangeTooSoonError(soon)).toBe(true)
    expect(isAskChangeTooSoonError({ status: 429 })).toBe(false)
    expect(errorNextAskChangeAt(soon)).toBe('2026-11-28T10:00:00Z')
    expect(errorNextAskChangeAt({ metadata: { next_ask_change_at: 'later' } })).toBeNull()
    const invalid = { status: 400, reason: 'MARKET_ASK_INVALID', metadata: { min: '0.3', max: '0.5', step: '0.1' } }
    expect(isAskInvalidError(invalid)).toBe(true)
    expect(errorAskRange(invalid)).toEqual({ min: '0.3', max: '0.5', step: '0.1' })
    expect(errorAskRange({ reason: 'MARKET_ASK_INVALID' })).toBeNull()
    expect(marketErrorKey({ reason: 'MARKET_FREE_PRICING_DISABLED' })).toBe('market.errors.MARKET_FREE_PRICING_DISABLED')
    expect(marketErrorKey({ reason: 'MARKET_ASK_CHANGE_TOO_SOON' })).toBe('market.errors.MARKET_ASK_CHANGE_TOO_SOON')
  })
})

describe('free pricing helpers (buyer side)', () => {
  const askGroup = { id: 7, rate_multiplier: 1, market_pricing: 'ask', market_ask_min: '0.2000', market_ask_max: '0.6000', market_ask_step: '0.0500' }

  it('a 最高价 must be > 0 with ≤ 4 decimals and not below the lowest sell price (above max / off grid is fine)', () => {
    expect(checkCap('0.2', '0.2000')).toEqual({ cap: '0.2' })
    expect(checkCap('0.9', '0.2000')).toEqual({ cap: '0.9' })
    expect(checkCap('0.33', '0.2000')).toEqual({ cap: '0.33' })
    expect(checkCap('0.1999', '0.2000')).toEqual({ problem: 'belowMin' })
    expect(checkCap('', '0.2')).toEqual({ problem: 'empty' })
    expect(checkCap('0.12345', '0.2')).toEqual({ problem: 'decimals' })
    expect(checkCap('abc', '0.2')).toEqual({ problem: 'invalid' })
    expect(checkCap('0.05', null)).toEqual({ cap: '0.05' })
  })

  it('groups: ask detection and range; the group price text shows the sellers range, never a rate', () => {
    expect(isAskGroup(askGroup)).toBe(true)
    expect(isAskGroup({ market_pricing: 'fixed' })).toBe(false)
    expect(isAskGroup({})).toBe(false)
    expect(groupAskRange(askGroup)).toEqual(RANGE)
    expect(groupAskRange({ ...askGroup, market_pricing: 'fixed' })).toBeNull()
    expect(groupRateText(askGroup, { 7: 0.5 }, t)).toBe('keys.market.askGroupRate:{"min":"0.20","max":"0.60"}')
    expect(groupRateText({ ...askGroup, market_ask_min: null }, {}, t)).toBe('keys.market.askGroupRateNoRange:{}')
    expect(groupRateText({ id: 1, rate_multiplier: 0.8 }, {}, t)).toBe('×0.8')
  })

  it('a stored cap below the tier minimum is detected', () => {
    expect(capBelowMin('0.15', askGroup)).toBe(true)
    expect(capBelowMin('0.2', askGroup)).toBe(false)
    expect(capBelowMin(null, askGroup)).toBe(false)
    expect(capBelowMin('0.15', { market_pricing: 'fixed' })).toBe(false)
    expect(keyMarketErrorText({ reason: 'MARKET_ASK_SMART_SWITCH_FORBIDDEN' }, t)).toBe('keys.market.errors.MARKET_ASK_SMART_SWITCH_FORBIDDEN')
  })

  it('key save refusals get plain texts; MARKET_CAP_BELOW_MIN names the lowest price when given', () => {
    expect(keyMarketErrorText({ reason: 'MARKET_CAP_REQUIRED' }, t)).toBe('keys.market.errors.MARKET_CAP_REQUIRED')
    expect(keyMarketErrorText({ reason: 'MARKET_CAP_INVALID' }, t)).toBe('keys.market.errors.MARKET_CAP_INVALID')
    expect(keyMarketErrorText({ reason: 'MARKET_CAP_BELOW_MIN', metadata: { min: '0.2500' } }, t)).toBe('keys.market.errors.MARKET_CAP_BELOW_MIN:{"min":"0.25"}')
    expect(keyMarketErrorText({ reason: 'MARKET_CAP_BELOW_MIN' }, t)).toBe('keys.market.errors.MARKET_CAP_BELOW_MIN_NO_MIN')
    expect(keyMarketErrorText({ reason: 'SOMETHING_ELSE' }, t)).toBe('')
  })
})
