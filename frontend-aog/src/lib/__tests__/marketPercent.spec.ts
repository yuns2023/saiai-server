/**
 * Prices as percents of the list price (key form: "= 官方价的 14%", plan lines "官方价的 3%–30%", the Fable
 * example "14% → 35%"): exact decimal arithmetic on the 0.0001 units of rateUnits, never floats; anything
 * unreadable shows no percent (never "0%"). And ask ranges that make no range are refused.
 */
import { describe, expect, it } from 'vitest'
import { askPercent, groupAskRange, listPercent, listPercentTimes, tierAskRange } from '../market'

describe('listPercent', () => {
  it('converts exactly', () => {
    for (const [input, out] of [
      ['0.07', '7%'],
      ['0.0700', '7%'],
      ['0.1234', '12.34%'],
      ['0.0001', '0.01%'],
      ['1.5', '150%'],
      ['0.3', '30%'],
      ['0.03', '3%'],
      ['0.035', '3.5%'],
      [' 0.14 ', '14%'],
      ['10', '1000%'],
      // Floats would print 0.1 + 0.2 style noise here; units do not.
      ['0.29', '29%'],
      ['0.57', '57%']
    ] as const) {
      expect(listPercent(input), input).toBe(out)
    }
  })

  it('shows nothing for empty, missing or malformed values (never 0%)', () => {
    for (const input of ['', '   ', null, undefined, NaN as unknown as string, 0.14 as unknown as string, 'abc', '1e3', '-0.1', '0.12345', '0x10', '1,5', '.5', '5.', '+0.1', 'Infinity']) {
      expect(listPercent(input as string | null | undefined), String(input)).toBeNull()
    }
  })

  it('a real 0 only where a 0 price is valid', () => {
    expect(listPercent('0')).toBeNull()
    expect(listPercent('0.0000')).toBeNull()
    expect(listPercent('0', { allowZero: true })).toBe('0%')
    expect(listPercent('0.0000', { allowZero: true })).toBe('0%')
  })
})

describe('listPercentTimes (model multiplier example)', () => {
  it('multiplies exactly', () => {
    expect(listPercentTimes('0.14', '2.5')).toBe('35%')
    expect(listPercentTimes('0.3', '2.5')).toBe('75%')
    expect(listPercentTimes('0.1234', '2.5')).toBe('30.85%')
    expect(listPercentTimes('0.0001', '1.5')).toBe('0.015%')
    expect(listPercentTimes('0.1234', '1.0001')).toBe('12.341234%')
  })

  it('nothing when either side is unreadable or the price is 0', () => {
    expect(listPercentTimes('', '2.5')).toBeNull()
    expect(listPercentTimes('abc', '2.5')).toBeNull()
    expect(listPercentTimes('0', '2.5')).toBeNull()
    // A free model (multiple 0): no example, never "→ 0%".
    expect(listPercentTimes('0.03', '0')).toBeNull()
    expect(listPercentTimes('0.03', '0.0000')).toBeNull()
    expect(listPercentTimes('0.14', '1e+21')).toBeNull()
    expect(listPercentTimes('0.14', null)).toBeNull()
  })
})

describe('tierAskRange rejects bounds that make no range', () => {
  const ok = { ask_min: '0.0300', ask_max: '0.3000', ask_step: '0.0100' }
  it('accepts a real range (min = max too)', () => {
    expect(tierAskRange(ok)).toEqual({ min: '0.0300', max: '0.3000', step: '0.0100' })
    expect(tierAskRange({ ...ok, ask_max: '0.0300' })).toEqual({ min: '0.0300', max: '0.0300', step: '0.0100' })
  })
  it('refuses min <= 0, step <= 0, max < min and unreadable bounds', () => {
    expect(tierAskRange({ ...ok, ask_min: '0' })).toBeNull()
    expect(tierAskRange({ ...ok, ask_min: '0.0000' })).toBeNull()
    expect(tierAskRange({ ...ok, ask_step: '0' })).toBeNull()
    expect(tierAskRange({ ...ok, ask_step: '-0.01' })).toBeNull()
    expect(tierAskRange({ ...ok, ask_max: '0.0200' })).toBeNull()
    expect(tierAskRange({ ...ok, ask_min: '-0.03' })).toBeNull()
    expect(tierAskRange({ ...ok, ask_max: null })).toBeNull()
    expect(tierAskRange(null)).toBeNull()
  })
  it('a group with such bounds has no range (so nothing is prefilled from it)', () => {
    expect(groupAskRange({ market_pricing: 'ask', market_ask_min: '0.3', market_ask_max: '0.03', market_ask_step: '0.01' })).toBeNull()
  })
})

// Display entry point for owner prices and max prices (both must be above 0).
describe('askPercent', () => {
  it('percent for a price above 0; "—" for 0, absent, negative or unreadable (never "0%" or raw text)', () => {
    expect(askPercent('0.14')).toBe('14%')
    expect(askPercent('0.0001')).toBe('0.01%')
    for (const v of ['0', '0.0000', '', '  ', null, undefined, '-0.1', 'abc', '1e3', '0.12345']) expect(askPercent(v), String(v)).toBe('—')
  })
})
