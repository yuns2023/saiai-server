import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { i18n } from '@/i18n'
import type { ApiKey, UsageStatsResponse } from '@/types'

const api = vi.hoisted(() => ({
  keysList: vi.fn(),
  query: vi.fn(),
  stats: vi.fn(),
  models: vi.fn()
}))
vi.mock('@/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api')>()
  return {
    ...actual,
    keysApi: { ...actual.keysApi, list: api.keysList },
    usageApi: { ...actual.usageApi, query: api.query, stats: api.stats, models: api.models }
  }
})

import UsageView from '../UsageView.vue'

enableAutoUnmount(afterEach)

function deferred<T>() {
  let resolve!: (v: T) => void
  let reject!: (e: unknown) => void
  const promise = new Promise<T>((res, rej) => ((resolve = res), (reject = rej)))
  return { promise, resolve, reject }
}

const statsOk: UsageStatsResponse = {
  total_requests: 12,
  total_tokens: 5000,
  total_cost: 2.5,
  total_actual_cost: 0.4
} as UsageStatsResponse

describe('UsageView', () => {
  beforeEach(() => {
    api.keysList.mockReset().mockResolvedValue({
      items: [
        { id: 1, name: 'Laptop', group: { platform: 'anthropic' } } as ApiKey,
        { id: 2, name: 'Laptop', group: { platform: 'openai' } } as ApiKey
      ]
    })
    api.query.mockReset().mockResolvedValue({ items: [], total: 0, page: 1, pages: 1 })
    api.stats.mockReset().mockResolvedValue(statsOk)
    api.models.mockReset().mockResolvedValue([])
  })

  it('distinguishes keys by platform badge, omits charge.rowHint, and dims totals smoothly while filtering', async () => {
    const pinia = createPinia()
    setActivePinia(pinia)
    i18n.global.locale.value = 'zh'
    const w = mount(UsageView, { global: { plugins: [pinia, i18n], stubs: { ChargeTable: true, Pager: true } } })
    await flushPromises()

    expect(w.text()).not.toContain(i18n.global.t('charge.rowHint'))
    const keyOptions = w.findAll('select')[0].findAll('option').map((o) => o.text())
    expect(keyOptions).toEqual(['全部 Key', 'Laptop (Claude)', 'Laptop (Codex)'])

    // Switching filters keeps previous totals dimly visible instead of flashing "—", and falls back to "—" only on error.
    const nextStats = deferred<UsageStatsResponse>()
    const nextQuery = deferred<unknown>()
    api.stats.mockReturnValueOnce(nextStats.promise)
    api.query.mockReturnValueOnce(nextQuery.promise)
    await w.findAll('button').find((b) => b.text() === '今天')!.trigger('click')
    expect(w.get('dl').classes()).toContain('opacity-60')
    expect(w.get('dl').text()).toContain('$0.4000')

    nextStats.reject({ status: 500 })
    nextQuery.reject({ status: 500 })
    await flushPromises()
    expect(w.get('dl').text()).not.toContain('$0.4000')
    expect(w.find('[role=alert]').exists()).toBe(true)
  })
})
