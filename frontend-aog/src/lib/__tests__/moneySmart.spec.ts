import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { moneySmart, whenWithRelative } from '../format'

describe('moneySmart', () => {
  it('2 decimals from one cent up, by absolute value, sign put back', () => {
    expect(moneySmart(0.01)).toBe('$0.01')
    expect(moneySmart('0.01')).toBe('$0.01')
    expect(moneySmart(64.5612)).toBe('$64.56')
    expect(moneySmart('2.81955552')).toBe('$2.82')
    expect(moneySmart('-2.81955552')).toBe('-$2.82')
    expect(moneySmart(-0.5)).toBe('-$0.50')
    expect(moneySmart('12')).toBe('$12.00')
    // Rounded half up on the exact decimal (not binary floating point).
    expect(moneySmart('0.015')).toBe('$0.02')
    expect(moneySmart('-0.015')).toBe('-$0.02')
  })

  it('below one cent: 4 significant digits, trailing zeros trimmed', () => {
    expect(moneySmart(0.0099)).toBe('$0.0099')
    expect(moneySmart('0.0099')).toBe('$0.0099')
    expect(moneySmart(0.002445)).toBe('$0.002445')
    expect(moneySmart('0.000890176')).toBe('$0.0008902')
    expect(moneySmart('-0.000890176')).toBe('-$0.0008902')
    expect(moneySmart(1e-7)).toBe('$0.0000001')
    // Rounding up to a cent reads as a cent.
    expect(moneySmart('0.0099999')).toBe('$0.01')
  })

  it('zero is $0.00 (also -0); unreadable is —', () => {
    expect(moneySmart(0)).toBe('$0.00')
    expect(moneySmart('0')).toBe('$0.00')
    expect(moneySmart('-0.000')).toBe('$0.00')
    expect(moneySmart(null)).toBe('—')
    expect(moneySmart(undefined)).toBe('—')
    expect(moneySmart('abc')).toBe('—')
    expect(moneySmart(Number.NaN)).toBe('—')
  })
})

describe('whenWithRelative', () => {
  const t = (key: string, v?: Record<string, unknown>) => `${key}:${JSON.stringify(v ?? {})}`
  let savedTZ: string | undefined
  beforeEach(() => {
    savedTZ = process.env.TZ
    process.env.TZ = 'UTC'
    vi.useFakeTimers({ toFake: ['Date'] })
    vi.setSystemTime(new Date('2026-12-01T10:00:00Z'))
  })
  afterEach(() => {
    vi.useRealTimers()
    if (savedTZ === undefined) delete process.env.TZ
    else process.env.TZ = savedTZ
  })

  it('no seconds, with how far away it is (minutes, hours, days)', () => {
    expect(whenWithRelative('2026-12-02T09:16:38Z', 'zh-CN', t)).toBe('time.withRelative:{"time":"12/02 09:16","rel":"time.inHours:{\\"n\\":23}"}')
    expect(whenWithRelative('2026-12-01T10:20:00Z', 'zh-CN', t)).toContain('time.inMinutes:{\\"n\\":20}')
    expect(whenWithRelative('2026-12-05T10:00:00Z', 'zh-CN', t)).toContain('time.inDays:{\\"n\\":4}')
  })

  it('a passed time has no relative part; another year shows the year', () => {
    expect(whenWithRelative('2026-12-01T09:00:00Z', 'zh-CN', t)).toBe('12/01 09:00')
    expect(whenWithRelative('2027-01-02T03:04:00Z', 'zh-CN', t)).toContain('2027')
    expect(whenWithRelative(null, 'zh-CN', t)).toBe('—')
    expect(whenWithRelative('nope', 'zh-CN', t)).toBe('—')
  })
})
