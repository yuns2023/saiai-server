import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { i18n } from '@/i18n'
import StatusAvailability from '../StatusAvailability.vue'
import { parseAvailability } from '@/api/status'

type Reply = { status: number; body?: unknown } | 'network'

const GEN = '2026-12-07T10:30:00Z'
const HOUR0 = Date.parse('2026-12-06T11:00:00Z')
const DAY0 = Date.parse('2026-11-08T00:00:00Z')

type Bucket = Record<string, unknown>

function bucket(start: number, over: Bucket = {}): Bucket {
  return {
    start: new Date(start).toISOString().replace('.000Z', 'Z'),
    partial: false,
    state: 'no_data',
    success_pct: null,
    capacity_pct: null,
    error_pct: null,
    latency_p50_ms: null,
    latency_p95_ms: null,
    ...over
  }
}

const closedOk: Bucket = { state: 'ok', success_pct: 99.5, capacity_pct: 0.3, error_pct: 0.2, latency_p50_ms: 812, latency_p95_ms: 2500 }

function tier(over: { hours?: Record<number, Bucket>; days?: Record<number, Bucket> } = {}) {
  const hours = Array.from({ length: 24 }, (_, i) => bucket(HOUR0 + i * 3_600_000, { partial: i === 23, ...(over.hours?.[i] ?? {}) }))
  const days = Array.from({ length: 30 }, (_, i) => bucket(DAY0 + i * 86_400_000, { partial: i === 29, ...(over.days?.[i] ?? {}) }))
  return { id: 12, name: 'Max', hours, days }
}

function snapshot(over: Record<string, unknown> = {}) {
  return {
    generated_at: GEN,
    coverage_start: '2026-11-01T00:00:00Z',
    tiers: [tier({ hours: { 21: { state: 'major', success_pct: 10, capacity_pct: 0, error_pct: 90, latency_p50_ms: null, latency_p95_ms: null }, 22: closedOk, 23: { state: 'degraded' } } })],
    ...over
  }
}

const ok = (data: unknown): Reply => ({ status: 200, body: { code: 0, message: 'success', data } })

function respond(r: Reply): Promise<Response> {
  if (r === 'network') return Promise.reject(new TypeError('Failed to fetch'))
  return Promise.resolve(new Response(JSON.stringify(r.body ?? {}), { status: r.status, headers: { 'Content-Type': 'application/json' } }))
}

let fetchMock: ReturnType<typeof vi.fn>
function queue(...replies: Reply[]) {
  for (const r of replies) fetchMock.mockImplementationOnce(() => respond(r))
}

const mountIt = (expected = true) => mount(StatusAvailability, { props: { expected }, global: { plugins: [i18n] } })
const bars = (w: ReturnType<typeof mountIt>, kind: 'hours' | 'days') => w.findAll(`[data-test="bars-${kind}"] [data-test="bar"]`)

enableAutoUnmount(afterEach)

describe('StatusAvailability', () => {
  beforeEach(() => {
    i18n.global.locale.value = 'en'
    fetchMock = vi.fn()
    vi.stubGlobal('fetch', fetchMock)
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout', 'setInterval', 'clearInterval', 'Date'] })
    vi.setSystemTime(new Date('2026-12-07T10:33:00Z'))
  })
  afterEach(() => {
    vi.useRealTimers()
    vi.unstubAllGlobals()
  })

  it('renders 24 + 30 bars colored by state, with details on hover and focus', async () => {
    queue(ok(snapshot()))
    const w = mountIt()
    await flushPromises()
    const [url, init] = fetchMock.mock.calls[0] as [string, RequestInit]
    expect(url).toMatch(/\/status\/availability$/)
    expect(init.credentials).toBe('omit')

    const hours = bars(w, 'hours')
    expect(hours).toHaveLength(24)
    expect(bars(w, 'days')).toHaveLength(30)
    expect(hours[22].attributes('data-state')).toBe('ok')
    expect(hours[21].attributes('data-state')).toBe('major')
    expect(hours[0].attributes('data-state')).toBe('no_data')
    expect(hours[22].attributes('aria-label')).toContain('Success 99.5%')
    expect(hours[22].attributes('aria-label')).toContain('2026-12-07 09:00–10:00 UTC')

    await hours[22].trigger('mouseenter')
    const detail = w.find('[data-test="availability-detail"]').text()
    expect(detail).toContain('Normal')
    expect(detail).toContain('Success 99.5% · No free slot / crowded 0.3% · Failures 0.2%')
    expect(detail).toContain('p50 812 ms · p95 2,500 ms')

    await hours[21].trigger('focus')
    expect(w.find('[data-test="availability-numbers"]').text()).toContain('Failures 90.0%')
    expect(w.find('[data-test="availability-numbers"]').text()).toContain('not enough samples')

    expect(w.find('[data-test="availability-summary"]').text()).toBe('Last 24 h (23 full hours): 1 normal · 1 major · 21 not enough data')
    expect(w.findAll('[data-test="availability-hint"]')).toHaveLength(1)
    expect(w.find('[data-test="availability-hint"]').text()).toBe('Hover or tap a bar for details')
    expect(w.find('[data-test="availability-coverage"]').text()).toContain('Collected since')
    expect(w.find('[data-test="availability-generated"]').text()).toContain('2026-12-07 10:30')
    expect(w.find('[data-test="availability-method"]').text()).toContain('weighted per device and per minute')
  })

  it('summarizes 24h cleanly when all closed hours are normal', async () => {
    const allOk: Record<number, Bucket> = {}
    for (let i = 0; i < 23; i++) allOk[i] = closedOk
    queue(ok(snapshot({ tiers: [tier({ hours: allOk })] })))
    const w = mountIt()
    await flushPromises()
    expect(w.find('[data-test="availability-summary"]').text()).toBe('Last 24 h: 23/23 hours normal')
    i18n.global.locale.value = 'zh'
    await flushPromises()
    expect(w.find('[data-test="availability-summary"]').text()).toBe('近 24 小时：23/23 小时正常')
  })

  it('a no-data bucket says why and shows no number', async () => {
    queue(ok(snapshot()))
    const w = mountIt()
    await flushPromises()
    await bars(w, 'hours')[3].trigger('mouseenter')
    const detail = w.find('[data-test="availability-detail"]').text()
    expect(detail).toContain('Not enough data')
    expect(detail).toContain('Fewer than 3 observed devices')
    expect(detail).not.toMatch(/%|null/)
  })

  it('a partial bucket shows its color only, never a number or "null%"', async () => {
    // Even if the server sent numbers for the partial bucket, they are dropped.
    queue(ok(snapshot({ tiers: [tier({ hours: { 23: { state: 'degraded', success_pct: 97.1, capacity_pct: 1, error_pct: 1.9 } } })] })))
    const w = mountIt()
    await flushPromises()
    const current = bars(w, 'hours')[23]
    expect(current.attributes('data-partial')).toBe('true')
    expect(current.attributes('data-state')).toBe('degraded')
    expect(current.classes()).toContain('is-partial')
    expect(current.attributes('aria-label')).not.toMatch(/%|null/)
    await current.trigger('click')
    const detail = w.find('[data-test="availability-detail"]').text()
    expect(detail).toContain('Degraded · In progress')
    expect(detail).toContain('color only')
    expect(detail).not.toMatch(/%|null/)
    // Pinned: leaving the bar keeps it, tapping again releases it.
    await w.find('[data-test="availability-tier"]').trigger('mouseleave')
    expect(w.find('[data-test="availability-partial-note"]').exists()).toBe(true)
    await current.trigger('click')
    expect(w.find('[data-test="availability-detail"]').text()).toBe('')
  })

  it('a 404 clears the section, and keeps probing so re-enabling recovers', async () => {
    queue(ok(snapshot()), { status: 404, body: { code: 404 } }, ok(snapshot({ generated_at: '2026-12-07T10:42:00Z' })))
    const w = mountIt()
    await flushPromises()
    expect(bars(w, 'hours')).toHaveLength(24)
    await vi.advanceTimersByTimeAsync(5 * 60_000)
    await flushPromises()
    expect(w.find('[data-test="availability"]').exists()).toBe(false)
    await vi.advanceTimersByTimeAsync(5 * 60_000)
    await flushPromises()
    expect(bars(w, 'hours')).toHaveLength(24)
    expect(fetchMock).toHaveBeenCalledTimes(3)
  })

  it('a failed refresh keeps the old chart with its own time, then clears everything at 10 minutes', async () => {
    queue(ok(snapshot()), 'network', 'network', 'network')
    const w = mountIt()
    await flushPromises()
    await vi.advanceTimersByTimeAsync(5 * 60_000) // 10:38, data from 10:30
    await flushPromises()
    expect(w.find('[data-test="availability-stale"]').text()).toContain('Refresh failed; data from')
    expect(w.find('[data-test="availability-stale"]').text()).toContain('2026-12-07 10:30')
    expect(w.find('[data-test="availability-tier"]').classes()).toContain('is-stale')
    expect(bars(w, 'hours')).toHaveLength(24)
    // 10:40:00 = generated_at + 10 min: cleared at the deadline, not on a later tick.
    await vi.advanceTimersByTimeAsync(2 * 60_000 + 1_000)
    expect(w.findAll('[data-test="availability-tier"]')).toHaveLength(0)
    expect(w.text()).not.toContain('Max')
    expect(w.find('[data-test="availability-error"]').exists()).toBe(true)
  })

  it('a 503 at minute 11 removes all tier names', async () => {
    vi.setSystemTime(new Date('2026-12-07T10:30:30Z'))
    queue(ok(snapshot()), { status: 503, body: { code: 503, reason: 'STATUS_UNAVAILABLE' } }, { status: 503, body: { code: 503 } })
    const w = mountIt()
    await flushPromises()
    expect(w.text()).toContain('Max')
    // Hidden tab: no reads, no clock; shown again at 10:41.
    let state: DocumentVisibilityState = 'hidden'
    Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => state })
    vi.setSystemTime(new Date('2026-12-07T10:41:00Z'))
    state = 'visible'
    document.dispatchEvent(new Event('visibilitychange'))
    await flushPromises()
    expect(w.text()).not.toContain('Max')
    expect(w.findAll('[data-test="bar"]')).toHaveLength(0)
    expect(w.find('[data-test="availability-detail"]').exists()).toBe(false)
    Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => 'visible' })
  })

  it('a 200 older than 6 minutes is labelled out of date; one older than 10 minutes is not shown', async () => {
    queue(ok(snapshot({ generated_at: '2026-12-07T10:26:00Z' })))
    const w = mountIt()
    await flushPromises()
    expect(w.find('[data-test="availability-stale"]').text()).toContain('out of date')
    w.unmount()
    queue(ok(snapshot({ generated_at: '2026-12-07T10:20:00Z' })))
    const w2 = mountIt()
    await flushPromises()
    expect(w2.findAll('[data-test="availability-tier"]')).toHaveLength(0)
  })

  it('not expected by the public settings: nothing is drawn before an answer, and a 404 keeps it hidden', async () => {
    let release!: (r: Response) => void
    fetchMock.mockImplementationOnce(() => new Promise<Response>((res) => (release = res)))
    queue(ok(snapshot()))
    const w = mountIt(false)
    await flushPromises()
    expect(w.find('[data-test="availability"]').exists()).toBe(false)
    release(new Response(JSON.stringify({ code: 404 }), { status: 404 }))
    await flushPromises()
    expect(w.find('[data-test="availability"]').exists()).toBe(false)
    // Switched on later: the next poll shows it without a reload.
    await vi.advanceTimersByTimeAsync(5 * 60_000)
    await flushPromises()
    expect(bars(w, 'hours')).toHaveLength(24)
  })

  it('refreshes every 5 minutes only while the tab is visible', async () => {
    let state: DocumentVisibilityState = 'visible'
    Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => state })
    queue(ok(snapshot()), ok(snapshot()), ok(snapshot()))
    mountIt()
    await flushPromises()
    expect(fetchMock).toHaveBeenCalledTimes(1)
    state = 'hidden'
    await vi.advanceTimersByTimeAsync(5 * 60_000)
    expect(fetchMock).toHaveBeenCalledTimes(1)
    state = 'visible'
    document.dispatchEvent(new Event('visibilitychange'))
    await flushPromises()
    expect(fetchMock).toHaveBeenCalledTimes(2)
    await vi.advanceTimersByTimeAsync(4 * 60_000)
    expect(fetchMock).toHaveBeenCalledTimes(2)
    await vi.advanceTimersByTimeAsync(60_000)
    expect(fetchMock).toHaveBeenCalledTimes(3)
    Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => 'visible' })
  })

  it('a first read that fails shows an error with Retry', async () => {
    queue({ status: 503, body: { code: 503, reason: 'STATUS_UNAVAILABLE' } }, ok(snapshot()))
    const w = mountIt()
    await flushPromises()
    expect(w.find('[data-test="availability-error"]').exists()).toBe(true)
    await w.find('[data-test="availability-retry"]').trigger('click')
    await flushPromises()
    expect(bars(w, 'hours')).toHaveLength(24)
  })

  it('renders the zh copy', async () => {
    i18n.global.locale.value = 'zh'
    queue(ok(snapshot()))
    const w = mountIt()
    await flushPromises()
    expect(w.find('h2').text()).toBe('可用性')
    await bars(w, 'hours')[22].trigger('mouseenter')
    expect(w.find('[data-test="availability-detail"]').text()).toContain('暂无空位 / 拥挤被拒')
    expect(w.find('[data-test="availability-method"]').text()).toContain('按设备、按分钟加权')
  })
})

describe('parseAvailability', () => {
  it('accepts the contract and maps unknown states to no_data', () => {
    const s = snapshot({ tiers: [tier({ hours: { 5: { state: 'weird', success_pct: 50 } } })] })
    const out = parseAvailability(s)
    expect(out).not.toBeNull()
    expect(out!.tiers[0].hours[5].state).toBe('no_data')
    expect(out!.tiers[0].hours[5].success_pct).toBeNull()
  })

  const bad: [string, unknown][] = [
    ['missing coverage_start', (({ coverage_start: _c, ...rest }) => rest)(snapshot())],
    ['coverage_start not a time', snapshot({ coverage_start: 'yesterday' })],
    ['23 hours', snapshot({ tiers: [{ ...tier(), hours: tier().hours.slice(1) }] })],
    ['31 days', snapshot({ tiers: [{ ...tier(), days: [...tier().days, bucket(DAY0 + 30 * 86_400_000)] }] })],
    ['pct over 100', snapshot({ tiers: [tier({ hours: { 2: { state: 'ok', success_pct: 101 } } })] })],
    ['number field missing', snapshot({ tiers: [tier({ hours: { 2: { latency_p95_ms: undefined } } })] })],
    ['partial in the middle', snapshot({ tiers: [tier({ hours: { 2: { partial: true } } })] })],
    ['out of order', snapshot({ tiers: [tier({ hours: { 2: { start: '2026-12-06T09:00:00Z' } } })] })],
    ['tier without name', snapshot({ tiers: [{ ...tier(), name: 3 }] })]
  ]
  for (const [name, raw] of bad) {
    it(`rejects ${name}`, () => {
      expect(parseAvailability(raw)).toBeNull()
    })
  }
})

describe('StatusAvailability selection and freshness', () => {
  beforeEach(() => {
    i18n.global.locale.value = 'en'
    fetchMock = vi.fn()
    vi.stubGlobal('fetch', fetchMock)
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout', 'setInterval', 'clearInterval', 'Date'] })
    vi.setSystemTime(new Date('2026-12-07T10:33:00Z'))
  })
  afterEach(() => {
    vi.useRealTimers()
    vi.unstubAllGlobals()
  })

  it('a pinned period follows its start when the window moves, and is released when it leaves', async () => {
    // Next answer one hour later: every hour shifts left by one.
    const later = {
      generated_at: '2026-12-07T11:30:00Z',
      coverage_start: '2026-11-01T00:00:00Z',
      tiers: [{
        id: 12, name: 'Max',
        hours: Array.from({ length: 24 }, (_, i) => bucket(HOUR0 + (i + 1) * 3_600_000, { partial: i === 23, ...(i === 21 ? closedOk : {}) })),
        days: tier().days
      }]
    }
    queue(ok(snapshot()), ok(later))
    const w = mountIt()
    await flushPromises()
    await bars(w, 'hours')[22].trigger('pointerdown')
    await bars(w, 'hours')[22].trigger('focus')
    await bars(w, 'hours')[22].trigger('pointerup')
    await bars(w, 'hours')[22].trigger('click')
    expect(bars(w, 'hours')[22].attributes('aria-pressed')).toBe('true')
    await vi.advanceTimersByTimeAsync(5 * 60_000)
    await flushPromises()
    // 09:00 is now index 21 and still pinned.
    expect(bars(w, 'hours')[21].attributes('aria-pressed')).toBe('true')
    expect(w.find('[data-test="availability-detail"]').text()).toContain('2026-12-07 09:00–10:00 UTC')
  })

  it('pointer focus before a click on another bar moves the pin instead of releasing it', async () => {
    queue(ok(snapshot()))
    const w = mountIt()
    await flushPromises()
    await bars(w, 'hours')[22].trigger('click')
    const other = bars(w, 'hours')[21]
    await other.trigger('pointerdown')
    await other.trigger('focus')
    await other.trigger('pointerup')
    await other.trigger('click')
    expect(bars(w, 'hours')[21].attributes('aria-pressed')).toBe('true')
    expect(w.find('[data-test="availability-detail"]').text()).toContain('Major degradation')
  })

  it('an older answer never replaces a newer chart', async () => {
    const older = snapshot({ generated_at: '2026-12-07T10:20:00Z', tiers: [] })
    queue(ok(snapshot()), ok(older))
    const w = mountIt()
    await flushPromises()
    await vi.advanceTimersByTimeAsync(5 * 60_000)
    await flushPromises()
    expect(bars(w, 'hours')).toHaveLength(24)
    // 10:38: the kept 10:30 answer (now labelled out of date), not the 10:20 one.
    expect(w.find('[data-test="availability-stale"]').text()).toContain('10:30')
  })

  it('rejects a current period that is not marked partial, or misplaced periods', () => {
    const closedCurrent = snapshot({ tiers: [tier({ hours: { 23: { partial: false, ...closedOk } } })] })
    expect(parseAvailability(closedCurrent)).toBeNull()
    const shifted = snapshot({ generated_at: '2026-12-07T11:30:00Z' })
    expect(parseAvailability(shifted)).toBeNull()
    const missingRate = snapshot({ tiers: [tier({ hours: { 22: { ...closedOk, error_pct: null } } })] })
    expect(parseAvailability(missingRate)).toBeNull()
    const halfLatency = snapshot({ tiers: [tier({ hours: { 22: { ...closedOk, latency_p95_ms: null } } })] })
    expect(parseAvailability(halfLatency)).toBeNull()
  })

  it('one tab stop per row; arrows, Home and End move along it and show the details (audit P2-7)', async () => {
    queue(ok(snapshot()))
    const w = mount(StatusAvailability, { props: { expected: true }, global: { plugins: [i18n] }, attachTo: document.body })
    await flushPromises()
    const stops = (kind: 'hours' | 'days') => bars(w, kind).filter((b) => b.attributes('tabindex') === '0')
    // Nothing selected: the newest period of each row is its only stop.
    expect(stops('hours')).toHaveLength(1)
    expect(stops('days')).toHaveLength(1)
    expect(bars(w, 'hours').at(-1)!.attributes('tabindex')).toBe('0')
    expect(bars(w, 'days').at(-1)!.attributes('tabindex')).toBe('0')

    const last = bars(w, 'hours').at(-1)!
    ;(last.element as HTMLElement).focus()
    await last.trigger('keydown', { key: 'ArrowLeft' })
    expect(document.activeElement).toBe(bars(w, 'hours')[22].element)
    await flushPromises()
    // The stop follows the selection, still one per row.
    expect(stops('hours')).toHaveLength(1)
    expect(bars(w, 'hours')[22].attributes('tabindex')).toBe('0')
    expect(w.find('[data-test="availability-detail"]').text()).toContain('99.5')
    await bars(w, 'hours')[22].trigger('keydown', { key: 'Home' })
    expect(document.activeElement).toBe(bars(w, 'hours')[0].element)
    await bars(w, 'hours')[0].trigger('keydown', { key: 'ArrowLeft' })
    expect(document.activeElement).toBe(bars(w, 'hours')[0].element)
    await bars(w, 'hours')[0].trigger('keydown', { key: 'End' })
    expect(document.activeElement).toBe(bars(w, 'hours')[23].element)
    // The days row keeps its own stop.
    expect(stops('days')).toHaveLength(1)
    w.unmount()
  })

  it('groups multi-platform tiers in canonical order and rejects unsupported platforms', async () => {
    expect(parseAvailability(snapshot({ tiers: [{ ...tier(), platform: 'gemini' }] }))).toBeNull()
    queue(
      ok(
        snapshot({
          tiers: [
            { ...tier(), id: 22, platform: 'grok', name: 'Grok Pro' },
            { ...tier(), id: 12, platform: 'anthropic', name: 'Max' },
            { ...tier(), id: 16, platform: 'openai', name: 'Codex Plus' }
          ]
        })
      )
    )
    const w = mountIt()
    await flushPromises()
    const headings = w.findAll('[data-test="availability-platform-heading"]')
    expect(headings.map((h) => h.text())).toEqual(['Claude Code', 'Codex', 'Grok'])
    for (const h of headings) expect(h.classes()).not.toContain('uppercase')
    expect(w.findAll('[data-test="availability-hint"]')).toHaveLength(1)
    expect(w.findAll('[data-test="availability-tier"]').map((el) => el.find('p').text())).toEqual(['Max', 'Codex Plus', 'Grok Pro'])
  })
})
