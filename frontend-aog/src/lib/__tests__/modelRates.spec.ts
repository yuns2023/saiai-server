import { describe, expect, it } from 'vitest'
import { modelRateItems, modelRateLabel, modelRateNum, modelRateShort } from '../modelRates'

describe('model rate multiples', () => {
  it('claude-<name>-* reads as the family name with its multiple', () => {
    expect(modelRateItems({ 'claude-fable-*': 2.5 })).toEqual([{ pattern: 'claude-fable-*', label: 'Fable', rate: 2.5, num: '2.5', text: '2.5×' }])
    expect(modelRateShort({ 'claude-fable-*': 2.5 })).toBe('Fable 2.5×')
    expect(modelRateLabel('claude-opus-*')).toBe('Opus')
  })

  it('a pattern of another shape is shown as written', () => {
    expect(modelRateLabel('claude-fable-5')).toBe('claude-fable-5')
    expect(modelRateLabel('claude-*')).toBe('claude-*')
    expect(modelRateLabel('gpt-6-sol')).toBe('gpt-6-sol')
    expect(modelRateShort({ 'claude-*': 0.5 })).toBe('claude-* 0.5×')
  })

  it('skips 1×, 0, negative and non-finite rates', () => {
    expect(modelRateItems({ 'claude-a-*': 1, 'claude-b-*': 0, 'claude-c-*': -2, 'claude-d-*': Number.NaN, 'claude-e-*': Number.POSITIVE_INFINITY, 'claude-f-*': '2' as unknown as number })).toEqual([])
  })

  it('an absent or empty map says nothing (unknown is never 1×)', () => {
    expect(modelRateItems(undefined)).toEqual([])
    expect(modelRateItems(null)).toEqual([])
    expect(modelRateItems({})).toEqual([])
    expect(modelRateShort(undefined)).toBe('')
  })

  it('sorts by label and trims trailing zeros, at most 2 decimals', () => {
    expect(modelRateShort({ 'claude-opus-*': 1.5, 'claude-fable-*': 2.5, 'claude-haiku-*': 3 })).toBe('Fable 2.5× · Haiku 3× · Opus 1.5×')
    expect(modelRateNum(2.5)).toBe('2.5')
    expect(modelRateNum(2.0)).toBe('2')
    expect(modelRateNum(1.25)).toBe('1.25')
    expect(modelRateNum(1.2345)).toBe('1.23')
  })
})
