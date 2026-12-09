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
  const range = { min: '0.0300', max: '0.3000', step: '0.0100' }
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
  const at = (res: StatusResult | null, id: number | null, cap: string | null, r: typeof range | null = range, t = now, got = now) =>
    planSupply(res, id, cap, r, t, got)

  it('matches the plan on its group id, never its name', () => {
    expect(at(ok(), 7, '0.15')).toEqual({ kind: 'exact', state: 'tight' })
    expect(at(ok(), 8, '0.15')).toEqual({ kind: 'exact', state: 'none' })
  })

  it('reads the highest owner price the cap meets on the grid', () => {
    // 3.5% only meets the 3% sellers: exactly the 3% step.
    expect(at(ok(), 7, '0.035')).toEqual({ kind: 'exact', state: 'none' })
    expect(at(ok(), 7, '0.1599')).toEqual({ kind: 'exact', state: 'tight' })
    expect(at(ok(), 7, '0.17')).toEqual({ kind: 'reference', step: '0.1500', state: 'tight' })
    expect(at(ok(), 7, '5')).toEqual({ kind: 'exact', state: 'ample' })
    // Off-grid maximum: the highest valid ask is 0.27 on a 0.04 grid.
    const offGrid = { min: '0.0300', max: '0.3000', step: '0.0400' }
    const l = ladder(['0.0300', 'none'], ['0.0700', 'tight'], ['0.1500', 'tight'], ['0.1900', 'ample'], ['0.2700', 'ample'])
    expect(at(ok({ tiers: [{ id: 7, name: 'Max', state: 'available', price_steps: l }] }), 7, '0.30', offGrid)).toEqual({ kind: 'exact', state: 'ample' })
    expect(at(ok({ tiers: [{ id: 7, name: 'Max', state: 'available', price_steps: l }] }), 7, '0.10', offGrid)).toEqual({ kind: 'exact', state: 'tight' })
  })

  it('a ladder that does not span the range the form shows is unknown (one of them is out of date)', () => {
    // The plan maximum was raised to 40%: the ladder still ends at 30%.
    expect(at(ok(), 7, '0.40', { min: '0.0300', max: '0.4000', step: '0.0100' })).toEqual({ kind: 'unknown' })
    expect(at(ok(), 7, '0.15', { min: '0.0500', max: '0.3000', step: '0.0100' })).toEqual({ kind: 'unknown' })
    expect(at(ok(), 7, '0.15', null)).toEqual({ kind: 'unknown' })
  })

  it('a plan the page does not list, or lists without a ladder: unknown', () => {
    expect(at(ok(), 42, '0.15')).toEqual({ kind: 'unknown' })
    expect(at(ok(), 9, '0.15')).toEqual({ kind: 'unknown' })
    expect(at(ok(), null, '0.15')).toEqual({ kind: 'unknown' })
    expect(at(ok(), 7, null)).toEqual({ kind: 'unknown' })
  })

  it('maintenance says maintenance; disabled, failed, not yet read and stale say unknown', () => {
    expect(at(ok({ maintenance: { active: true, message: '' } }), 7, '0.15')).toEqual({ kind: 'maintenance' })
    expect(at({ kind: 'disabled' }, 7, '0.15')).toEqual({ kind: 'unknown' })
    expect(at({ kind: 'error' }, 7, '0.15')).toEqual({ kind: 'unknown' })
    expect(at(null, 7, '0.15')).toEqual({ kind: 'unknown' })
    const gen = Date.parse('2026-12-09T07:59:00Z')
    expect(at(ok(), 7, '0.15', range, gen + LADDER_STALE_AFTER_MS, gen + LADDER_STALE_AFTER_MS)).toEqual({ kind: 'exact', state: 'tight' })
    expect(at(ok(), 7, '0.15', range, gen + LADDER_STALE_AFTER_MS + 1, gen + LADDER_STALE_AFTER_MS)).toEqual({ kind: 'unknown' })
  })

  it('an answer held longer than the limit is not shown, maintenance included (a tab back after hours)', () => {
    const maint = ok({ maintenance: { active: true, message: '' } })
    expect(at(maint, 7, '0.15', range, now + LADDER_STALE_AFTER_MS, now)).toEqual({ kind: 'maintenance' })
    expect(at(maint, 7, '0.15', range, now + LADDER_STALE_AFTER_MS + 1, now)).toEqual({ kind: 'unknown' })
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
