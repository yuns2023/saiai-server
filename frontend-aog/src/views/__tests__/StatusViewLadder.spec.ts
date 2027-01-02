import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount, RouterLinkStub } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { i18n } from '@/i18n'
import { useAppStore } from '@/stores/app'
import type { PublicSettings } from '@/types'
import StatusView from '../StatusView.vue'

const GEN = '2026-12-09T07:00:00Z'

const LADDER = [
  { max_rate: '0.0300', state: 'none' },
  { max_rate: '0.1000', state: 'tight' },
  { max_rate: '0.1500', state: 'tight' },
  { max_rate: '0.2000', state: 'ample' },
  { max_rate: '0.3000', state: 'unknown' }
]

function snapshot(over: Record<string, unknown> = {}) {
  return {
    generated_at: GEN,
    maintenance: { active: false, message: '' },
    notice: null,
    tiers: [
      { id: 1, name: 'Max', state: 'available', price_steps: LADDER },
      { id: 2, name: 'Pro', state: 'busy' }
    ],
    ...over
  }
}

type Reply = { status: number; body?: unknown } | 'network'
const ok = (data: unknown): Reply => ({ status: 200, body: { code: 0, message: 'success', data } })

let fetchMock: ReturnType<typeof vi.fn>
function queue(...replies: Reply[]) {
  for (const r of replies) {
    fetchMock.mockImplementationOnce(() =>
      r === 'network'
        ? Promise.reject(new TypeError('Failed to fetch'))
        : Promise.resolve(new Response(JSON.stringify(r.body ?? {}), { status: r.status, headers: { 'Content-Type': 'application/json' } }))
    )
  }
}

function mountStatus() {
  const pinia = createPinia()
  setActivePinia(pinia)
  useAppStore().settings = { site_name: 'CCYou.dev' } as PublicSettings
  return mount(StatusView, { global: { plugins: [pinia, i18n], stubs: { RouterLink: RouterLinkStub, StatusAvailability: true } } })
}

const rows = (w: ReturnType<typeof mountStatus>, tier = 0) =>
  w
    .findAll('[data-test="tier"]')
    [tier].findAll('[data-test="step"]')
    .map((r) => `${r.get('[data-test="step-cap"]').text()} · ${r.get('[data-test="step-state"]').text()}`)

describe('StatusView price ladder', () => {
  enableAutoUnmount(afterEach)
  beforeEach(() => {
    i18n.global.locale.value = 'zh'
    fetchMock = vi.fn()
    vi.stubGlobal('fetch', fetchMock)
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout', 'setInterval', 'clearInterval', 'Date'] })
    vi.setSystemTime(new Date('2026-12-09T07:01:00Z'))
  })
  afterEach(() => {
    vi.useRealTimers()
    vi.unstubAllGlobals()
  })

  it('renders each step under its plan as percent of the official price, unknown as "—"', async () => {
    queue(ok(snapshot()))
    const w = mountStatus()
    await flushPromises()
    expect(rows(w)).toEqual([
      '最高价 官方价的 3% · 没有空号',
      '最高价 官方价的 10% · 空位少',
      '最高价 官方价的 15% · 空位少',
      '最高价 官方价的 20% · 充足',
      '最高价 官方价的 30% · —'
    ])
    expect(w.findAll('[data-test="tier"]')[0].get('[data-test="ladder"]').attributes('aria-label')).toBe('Max：按最高价')
    expect(w.get('[data-test="ladder-note"]').text()).toBe('按普通新设备估算；个别模型另有限制。 最高价只限制号主定价；扣费还要乘模型倍率，Claude Fable 系列按 2.5 倍计。')
    // No counts, no owner prices: only configured caps and states are drawn.
    expect(w.text()).not.toMatch(/\d+ ?(个|accounts?)/)
  })

  it('a plan without a ladder (older server or no valid range) draws none, the chip stays', async () => {
    queue(ok(snapshot()))
    const w = mountStatus()
    await flushPromises()
    const pro = w.findAll('[data-test="tier"]')[1]
    expect(pro.find('[data-test="ladder"]').exists()).toBe(false)
    expect(pro.get('[data-test="chip"]').attributes('data-state')).toBe('busy')
  })

  it('no plan has a ladder: no ladder note either', async () => {
    queue(ok(snapshot({ tiers: [{ id: 2, name: 'Pro', state: 'busy' }] })))
    const w = mountStatus()
    await flushPromises()
    expect(w.find('[data-test="ladder"]').exists()).toBe(false)
    expect(w.find('[data-test="ladder-note"]').exists()).toBe(false)
  })

  it('English', async () => {
    i18n.global.locale.value = 'en'
    queue(ok(snapshot()))
    const w = mountStatus()
    await flushPromises()
    expect(rows(w)).toEqual([
      'Max price 3% of the official price · no account available',
      'Max price 10% of the official price · little room',
      'Max price 15% of the official price · little room',
      'Max price 20% of the official price · plenty of room',
      'Max price 30% of the official price · —'
    ])
    expect(w.get('[data-test="ladder-note"]').text()).toBe(
      'Estimated for an ordinary new device; some models have their own limits. The max price limits the owner price only; charges also apply the model multiplier (Claude Fable models ×2.5).'
    )
  })

  it('404: the page is off, no ladder', async () => {
    queue({ status: 404, body: { code: 404, message: 'not found' } })
    const w = mountStatus()
    await flushPromises()
    expect(w.find('[data-test="disabled"]').exists()).toBe(true)
    expect(w.find('[data-test="step"]').exists()).toBe(false)
  })

  it('maintenance: no ladder even if one was sent', async () => {
    queue(ok(snapshot({ maintenance: { active: true, message: '' }, tiers: [{ id: 1, name: 'Max', state: 'closed', price_steps: LADDER }] })))
    const w = mountStatus()
    await flushPromises()
    expect(w.find('[data-test="maintenance"]').exists()).toBe(true)
    expect(w.find('[data-test="step"]').exists()).toBe(false)
  })

  it('a failed refresh shows every step as "—": an old 没有空号 is never read as current', async () => {
    queue(ok(snapshot()), 'network')
    const w = mountStatus()
    await flushPromises()
    expect(w.get('[data-test="step"]').attributes('data-stale')).toBeUndefined()
    expect(rows(w)[0]).toBe('最高价 官方价的 3% · 没有空号')
    await vi.advanceTimersByTimeAsync(60_000)
    await flushPromises()
    for (const r of w.findAll('[data-test="step"]')) {
      expect(r.attributes('data-stale')).toBe('true')
      expect(r.get('[data-test="step-state"]').text()).toBe('—')
      expect(r.get('[data-test="step-state"]').classes()).toContain('text-ink-3')
    }
  })

  it('turns "—" exactly when the sample reaches 5 minutes, not on the next clock tick', async () => {
    // Every refresh answers with the same 07:00 sample.
    queue(...Array.from({ length: 8 }, () => ok(snapshot())))
    const w = mountStatus()
    await flushPromises()
    expect(rows(w)[1]).toBe('最高价 官方价的 10% · 空位少')
    // Sampled 07:00, now 07:01: four minutes left; the 30 s clock would tick at 07:05:00.5 at the earliest.
    await vi.advanceTimersByTimeAsync(4 * 60_000)
    expect(rows(w)[1]).toBe('最高价 官方价的 10% · 空位少')
    await vi.advanceTimersByTimeAsync(2)
    expect(w.findAll('[data-test="step-state"]').map((s) => s.text())).toEqual(['—', '—', '—', '—', '—'])
  })

  it('a sample older than 5 minutes shows every step as "—"', async () => {
    queue(ok(snapshot({ generated_at: '2026-12-09T06:50:00Z' })))
    const w = mountStatus()
    await flushPromises()
    expect(w.findAll('[data-test="step-state"]').map((s) => s.text())).toEqual(['—', '—', '—', '—', '—'])
  })

  it('a malformed ladder is dropped for that plan only', async () => {
    queue(ok(snapshot({ tiers: [{ id: 1, name: 'Max', state: 'available', price_steps: [{ max_rate: 'x', state: 'ample' }] }] })))
    const w = mountStatus()
    await flushPromises()
    expect(w.get('[data-test="chip"]').attributes('data-state')).toBe('available')
    expect(w.find('[data-test="step"]').exists()).toBe(false)
  })
})
