import { describe, expect, it } from 'vitest'
import { parseSnapshot, type PriceStep, type StatusResult } from '@/api/status'
import { capSupply, LADDER_STALE_AFTER_MS, planSupply } from '../statusLadder'

const ladder = (...pairs: [string, PriceStep['state']][]): PriceStep[] => pairs.map(([max_rate, state]) => ({ max_rate, state }))

// 3 / 10 / 15 / 20 / 30 % of the official price.
const steps = ladder(['0.0300', 'none'], ['0.1000', 'tight'], ['0.1500', 'tight'], ['0.2000', 'ample'], ['0.3000', 'ample'])

describe('capSupply', () => {
  it('a cap on a step reads that step', () => {
    expect(capSupply(steps, '0.03')).toEqual({ kind: 'exact', state: 'none' })
    expect(capSupply(steps, '0.15')).toEqual({ kind: 'exact', state: 'tight' })
    expect(capSupply(steps, '0.1500')).toEqual({ kind: 'exact', state: 'tight' })
    expect(capSupply(steps, '0.2')).toEqual({ kind: 'exact', state: 'ample' })
  })

  it('a cap at or above the highest step reads the highest step', () => {
    expect(capSupply(steps, '0.30')).toEqual({ kind: 'exact', state: 'ample' })
    expect(capSupply(steps, '0.99')).toEqual({ kind: 'exact', state: 'ample' })
    expect(capSupply(ladder(['0.0300', 'none'], ['0.3000', 'none']), '5')).toEqual({ kind: 'exact', state: 'none' })
  })

  it('between two steps of the same known state: that state (supply only grows with the price)', () => {
    expect(capSupply(steps, '0.12')).toEqual({ kind: 'exact', state: 'tight' })
    expect(capSupply(steps, '0.25')).toEqual({ kind: 'exact', state: 'ample' })
    expect(capSupply(ladder(['0.0300', 'none'], ['0.1000', 'none'], ['0.3000', 'tight']), '0.05')).toEqual({ kind: 'exact', state: 'none' })
  })

  it('between steps of different states: the highest step below, only when it has room', () => {
    expect(capSupply(steps, '0.17')).toEqual({ kind: 'reference', step: '0.1500', state: 'tight' })
    // A cheaper step's "none" is never claimed for a higher cap.
    expect(capSupply(steps, '0.05')).toEqual({ kind: 'unknown' })
    // An unknown step below, or an unknown step above with room below.
    expect(capSupply(ladder(['0.0300', 'unknown'], ['0.1000', 'ample']), '0.05')).toEqual({ kind: 'unknown' })
    expect(capSupply(ladder(['0.0300', 'tight'], ['0.1000', 'unknown']), '0.05')).toEqual({ kind: 'reference', step: '0.0300', state: 'tight' })
  })

  it('an unknown step is never a state', () => {
    expect(capSupply(ladder(['0.0300', 'none'], ['0.1000', 'unknown']), '0.10')).toEqual({ kind: 'unknown' })
    expect(capSupply(ladder(['0.0300', 'none'], ['0.1000', 'unknown']), '0.50')).toEqual({ kind: 'unknown' })
  })

  it('empty, invalid, below the lowest step or no ladder: unknown', () => {
    for (const cap of [null, '', 'abc', '0', '-0.1', '0.12345', '0.02']) expect(capSupply(steps, cap), String(cap)).toEqual({ kind: 'unknown' })
    expect(capSupply(undefined, '0.15')).toEqual({ kind: 'unknown' })
    expect(capSupply([], '0.15')).toEqual({ kind: 'unknown' })
  })
})

describe('planSupply', () => {
  const now = Date.parse('2026-12-09T08:00:00Z')
  const ok = (over: Record<string, unknown> = {}): StatusResult => ({
    kind: 'ok',
    data: {
      generated_at: '2026-12-09T07:59:00Z',
      maintenance: { active: false, message: '' },
      notice: null,
      tiers: [
        { id: 7, name: 'Max', state: 'available', price_steps: steps },
        { id: 8, name: 'Max', state: 'busy', price_steps: ladder(['0.0300', 'none'], ['0.3000', 'none']) },
        { id: 9, name: 'Pro', state: 'closed' }
      ],
      ...over
    }
  })

  it('matches the plan on its group id, never its name', () => {
    expect(planSupply(ok(), 7, '0.15', now)).toEqual({ kind: 'exact', state: 'tight' })
    expect(planSupply(ok(), 8, '0.15', now)).toEqual({ kind: 'exact', state: 'none' })
  })

  it('a plan the page does not list, or lists without a ladder: unknown', () => {
    expect(planSupply(ok(), 42, '0.15', now)).toEqual({ kind: 'unknown' })
    expect(planSupply(ok(), 9, '0.15', now)).toEqual({ kind: 'unknown' })
    expect(planSupply(ok(), null, '0.15', now)).toEqual({ kind: 'unknown' })
  })

  it('maintenance says maintenance; disabled, failed, not yet read and stale say unknown', () => {
    expect(planSupply(ok({ maintenance: { active: true, message: '' } }), 7, '0.15', now)).toEqual({ kind: 'maintenance' })
    expect(planSupply({ kind: 'disabled' }, 7, '0.15', now)).toEqual({ kind: 'unknown' })
    expect(planSupply({ kind: 'error' }, 7, '0.15', now)).toEqual({ kind: 'unknown' })
    expect(planSupply(null, 7, '0.15', now)).toEqual({ kind: 'unknown' })
    const gen = Date.parse('2026-12-09T07:59:00Z')
    expect(planSupply(ok(), 7, '0.15', gen + LADDER_STALE_AFTER_MS)).toEqual({ kind: 'exact', state: 'tight' })
    expect(planSupply(ok(), 7, '0.15', gen + LADDER_STALE_AFTER_MS + 1)).toEqual({ kind: 'unknown' })
  })
})

describe('parseSnapshot price_steps', () => {
  const base = (tier: Record<string, unknown>, maintenance = false) => ({
    generated_at: '2026-12-09T07:59:00Z',
    maintenance: { active: maintenance, message: '' },
    notice: null,
    tiers: [{ id: 7, name: 'Max', state: maintenance ? 'closed' : 'available', ...tier }]
  })

  it('keeps a well-formed ladder; maps unrecognised states to unknown', () => {
    const s = parseSnapshot(base({ price_steps: [{ max_rate: '0.0300', state: 'none' }, { max_rate: '0.1000', state: 'plenty' }] }))
    expect(s?.tiers[0].price_steps).toEqual([
      { max_rate: '0.0300', state: 'none' },
      { max_rate: '0.1000', state: 'unknown' }
    ])
  })

  it('a missing ladder is no data (older server)', () => {
    const s = parseSnapshot(base({}))
    expect(s).not.toBeNull()
    expect(s?.tiers[0]).not.toHaveProperty('price_steps')
  })

  it('a malformed ladder is dropped on its own; the page still parses', () => {
    const bad: unknown[] = [
      [],
      'x',
      [{ max_rate: 0.1, state: 'none' }],
      [{ max_rate: 'abc', state: 'none' }],
      [{ max_rate: '0.1', state: 3 }],
      [{ max_rate: '0', state: 'none' }],
      [{ max_rate: '0.2', state: 'none' }, { max_rate: '0.1', state: 'none' }],
      [{ max_rate: '0.1', state: 'none' }, { max_rate: '0.1000', state: 'none' }],
      [null]
    ]
    for (const price_steps of bad) {
      const s = parseSnapshot(base({ price_steps }))
      expect(s, JSON.stringify(price_steps)).not.toBeNull()
      expect(s?.tiers[0].price_steps, JSON.stringify(price_steps)).toBeUndefined()
    }
  })

  it('a ladder sent with maintenance is ignored', () => {
    const s = parseSnapshot(base({ price_steps: [{ max_rate: '0.0300', state: 'ample' }] }, true))
    expect(s?.tiers[0].price_steps).toBeUndefined()
  })
})
