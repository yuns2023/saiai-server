import { describe, expect, it } from 'vitest'
import { checkResaleRate, isResaleKey, resaleExample, resaleGroupUnsupported, resaleRateText } from '../resale'

describe('checkResaleRate (mirrors the server: ^[0-9]{1,6}(\\.[0-9]{1,4})?$, 0.0001–10)', () => {
  const cases: [string, ReturnType<typeof checkResaleRate>][] = [
    ['0.3', { rate: '0.3' }],
    ['0.3000', { rate: '0.3' }],
    ['0.0001', { rate: '0.0001' }],
    ['10', { rate: '10' }],
    ['10.0000', { rate: '10' }],
    ['1.2345', { rate: '1.2345' }],
    ['0000001.5', { problem: 'invalid' }], // 7 integer digits: the server pattern allows at most 6
    ['00001.5', { rate: '1.5' }],
    [' 0.3 ', { rate: '0.3' }], // trimmed here; the trimmed value is what is sent
    ['', { problem: 'empty' }],
    ['   ', { problem: 'empty' }],
    ['0', { problem: 'range' }],
    ['0.0000', { problem: 'range' }],
    ['0.00001', { problem: 'decimals' }],
    ['0.30000', { problem: 'decimals' }], // the server refuses 5 decimals even when the last is 0
    ['10.0001', { problem: 'range' }],
    ['11', { problem: 'range' }],
    ['abc', { problem: 'invalid' }],
    ['1e-1', { problem: 'invalid' }],
    ['3e0', { problem: 'invalid' }],
    ['.5', { problem: 'invalid' }],
    ['1.', { problem: 'invalid' }],
    ['+0.3', { problem: 'invalid' }],
    ['-0.3', { problem: 'invalid' }],
    ['0,3', { problem: 'invalid' }],
    ['0x1', { problem: 'invalid' }],
    ['Infinity', { problem: 'invalid' }],
    ['NaN', { problem: 'invalid' }],
    ['０.３', { problem: 'invalid' }] // full-width digits
  ]
  for (const [input, want] of cases) {
    it(`${JSON.stringify(input)} → ${JSON.stringify(want)}`, () => {
      expect(checkResaleRate(input)).toEqual(want)
    })
  }

  it('null and undefined are empty', () => {
    expect(checkResaleRate(null)).toEqual({ problem: 'empty' })
    expect(checkResaleRate(undefined)).toEqual({ problem: 'empty' })
  })
})

describe('resale helpers', () => {
  it('resaleRateText trims trailing zeros and keeps unreadable text as it came', () => {
    expect(resaleRateText('0.3000')).toBe('0.3')
    expect(resaleRateText('1.0000')).toBe('1')
    expect(resaleRateText('0.0001')).toBe('0.0001')
    expect(resaleRateText('odd')).toBe('odd')
    expect(resaleRateText(null)).toBe('—')
    expect(resaleRateText(undefined)).toBe('—')
  })

  it('isResaleKey: only a non-empty resale_rate; null and absent (older server) are normal keys', () => {
    expect(isResaleKey({ resale_rate: '0.3000' })).toBe(true)
    expect(isResaleKey({ resale_rate: null })).toBe(false)
    expect(isResaleKey({})).toBe(false)
    expect(isResaleKey({ resale_rate: '' })).toBe(false)
    expect(isResaleKey(null)).toBe(false)
  })

  it('subscription groups cannot carry resale keys; others and unknown can (the server decides)', () => {
    expect(resaleGroupUnsupported({ subscription_type: 'subscription' })).toBe(true)
    expect(resaleGroupUnsupported({ subscription_type: 'standard' })).toBe(false)
    expect(resaleGroupUnsupported({})).toBe(false)
    expect(resaleGroupUnsupported(null)).toBe(false)
  })

  it('resaleExample: $100 at standard price, with each model counted at another multiple', () => {
    expect(resaleExample('0.3', {})).toEqual({ base: '$100', amount: '$30', models: [] })
    expect(resaleExample('0.3', undefined)).toEqual({ base: '$100', amount: '$30', models: [] })
    expect(resaleExample('0.3', { 'claude-fable-*': 2.5 })).toEqual({ base: '$100', amount: '$30', models: [{ label: 'Fable', amount: '$75' }] })
    // A rate of 1 next to another rule is an exception, not a different amount: left out of the example.
    expect(resaleExample('0.3', { 'claude-fable-*': 2.5, 'claude-fable-mini': 1 })?.models).toEqual([{ label: 'Fable', amount: '$75' }])
    // Only 1× rules: nothing to say.
    expect(resaleExample('0.3', { 'claude-opus-*': 1 })?.models).toEqual([])
    expect(resaleExample('0.0001', { 'claude-fable-*': 2.5 })).toEqual({ base: '$100', amount: '$0.01', models: [{ label: 'Fable', amount: '$0.025' }] })
    expect(resaleExample('10', {})?.amount).toBe('$1000')
    expect(resaleExample('1.2345', {})?.amount).toBe('$123.45')
    expect(resaleExample('0.35', { 'claude-fable-*': 2.5 })?.models).toEqual([{ label: 'Fable', amount: '$87.50' }])
    expect(resaleExample('0.001', {})?.amount).toBe('$0.10')
    expect(resaleExample('abc', {})).toBeNull()
    expect(resaleExample('', {})).toBeNull()
  })
})
