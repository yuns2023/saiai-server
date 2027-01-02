import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { i18n } from '@/i18n'
import type { OwnerMarketView } from '@/api/market'

const market = vi.hoisted(() => ({
  getListing: vi.fn(),
  setListing: vi.fn(),
  changePlan: vi.fn(),
  earnings: vi.fn(),
  entries: vi.fn(),
  convert: vi.fn(),
  daily: vi.fn()
}))
vi.mock('@/api/market', () => ({ marketApi: market }))

import HostedMarket from '../HostedMarket.vue'

enableAutoUnmount(afterEach)

function makeView(over: Partial<OwnerMarketView> = {}): OwnerMarketView {
  return {
    account_id: 21,
    market_enabled: true,
    status: 'unlisted',
    selected_group_id: null,
    version: 2,
    plan: 'agy_pro',
    mode: 'self_use',
    cooldown_hours: 24,
    next_switch_at: null,
    allowed_tiers: [{ group_id: 20, name: 'Antigravity Pro', rate_multiplier: 1, available: true, admin_member: false, pricing: 'ask', ask_min: '0.03', ask_max: '0.30', ask_step: '0.01' }],
    unavailable_reasons: [],
    can_list: true,
    can_unlist: false,
    upstream_windows: [],
    free_pricing_enabled: true,
    plan_locked: false,
    plan_change_cooldown_hours: 24,
    next_plan_change_at: null,
    can_change_plan: true,
    available_plan_kinds: [
      { kind: 'agy_standard', market_plan: 'agy_standard' },
      { kind: 'agy_pro', market_plan: 'agy_pro' },
      { kind: 'agy_ultra', market_plan: 'agy_ultra' }
    ],
    ...over
  }
}

beforeEach(() => {
  setActivePinia(createPinia())
  i18n.global.locale.value = 'zh'
  vi.clearAllMocks()
  HTMLDialogElement.prototype.showModal ??= function (this: HTMLDialogElement) {
    this.open = true
  }
  HTMLDialogElement.prototype.close ??= function (this: HTMLDialogElement) {
    this.open = false
  }
})

describe('HostedMarket owner self-service plan change', () => {
  it('lets an owner change an unlisted account plan and applies the updated view', async () => {
    const apply = vi.fn(() => true)
    const updated = makeView({
      version: 3,
      plan: 'agy_ultra',
      next_plan_change_at: new Date(Date.now() + 24 * 3600_000).toISOString(),
      can_change_plan: false
    })
    market.changePlan.mockResolvedValueOnce(updated)

    const w = mount(HostedMarket, {
      props: { view: makeView(), apply, currentKind: 'agy_pro', name: 'test agy' },
      global: { plugins: [i18n], stubs: { Teleport: true } }
    })

    await w.get('[data-testid=market-change-plan]').trigger('click')
    expect(w.get('[data-testid=market-change-plan]').classes()).toContain('btn-quiet')
    expect(w.get('[data-testid=market-change-plan]').text()).toBe('修改订阅类型')
    expect(w.find('[data-testid=market-plan-form]').exists()).toBe(true)
    // Pre-selected current option keeps confirm disabled until a different option is picked.
    const confirmBtn = () => w.get('dialog[open] [data-testid=confirm-dialog-confirm]')
    expect(confirmBtn().attributes('disabled')).toBeDefined()

    await w.get('[data-testid=market-plan-opt-agy_ultra] input').setValue(true)
    expect(confirmBtn().attributes('disabled')).toBeUndefined()

    await confirmBtn().trigger('click')
    await flushPromises()

    expect(market.changePlan).toHaveBeenCalledWith(21, 'agy_ultra')
    expect(apply).toHaveBeenCalledWith(updated)
  })

  it('hides the change-plan button and shows the lock hint when admin-locked', () => {
    const w = mount(HostedMarket, {
      props: { view: makeView({ plan_locked: true, can_change_plan: false }), apply: () => true, currentKind: 'agy_pro', name: 'test agy' },
      global: { plugins: [i18n], stubs: { Teleport: true } }
    })
    expect(w.find('[data-testid=market-change-plan]').exists()).toBe(false)
    expect(w.get('[data-testid=market-plan-locked]').text()).toContain('锁定')
  })

  it('hides the change-plan button when only one plan option is available', () => {
    const w = mount(HostedMarket, {
      props: {
        view: makeView({ available_plan_kinds: [{ kind: 'agy_pro', market_plan: 'agy_pro' }], can_change_plan: true }),
        apply: () => true,
        currentKind: 'agy_pro',
        name: 'test agy'
      },
      global: { plugins: [i18n], stubs: { Teleport: true } }
    })
    expect(w.find('[data-testid=market-change-plan]').exists()).toBe(false)
  })

  it('hides the change-plan button without noisy unlist hint while shared, and still shows active cooldown', () => {
    const w = mount(HostedMarket, {
      props: {
        view: makeView({ status: 'listed', mode: 'shared', selected_group_id: 20, can_list: false, can_unlist: true, can_change_plan: false }),
        apply: () => true,
        currentKind: 'agy_pro',
        name: 'test agy'
      },
      global: { plugins: [i18n], stubs: { Teleport: true } }
    })
    expect(w.find('[data-testid=market-change-plan]').exists()).toBe(false)
    expect(w.find('[data-testid=market-plan-unlist-hint]').exists()).toBe(false)
    expect(w.find('[data-testid=market-next-plan-change]').exists()).toBe(false)
    w.unmount()

    const future = new Date(Date.now() + 5 * 3600_000).toISOString()
    const wCooldown = mount(HostedMarket, {
      props: {
        view: makeView({
          status: 'listed',
          mode: 'shared',
          selected_group_id: 20,
          can_list: false,
          can_unlist: true,
          can_change_plan: false,
          next_plan_change_at: future
        }),
        apply: () => true,
        currentKind: 'agy_pro',
        name: 'test agy'
      },
      global: { plugins: [i18n], stubs: { Teleport: true } }
    })
    expect(wCooldown.get('[data-testid=market-next-plan-change]').text()).toContain('下次可改套餐')
  })

  it('appends admin contact link when MARKET_PLAN_LOCKED is returned', async () => {
    market.changePlan.mockRejectedValueOnce({ status: 403, reason: 'MARKET_PLAN_LOCKED' })
    const w = mount(HostedMarket, {
      props: { view: makeView(), apply: () => true, currentKind: 'agy_pro', name: 'test agy' },
      global: { plugins: [i18n], stubs: { Teleport: true } }
    })
    await w.get('[data-testid=market-change-plan]').trigger('click')
    await w.get('[data-testid=market-plan-opt-agy_ultra] input').setValue(true)
    await w.get('dialog[open] [data-testid=confirm-dialog-confirm]').trigger('click')
    await flushPromises()
    const err = w.get('[data-testid=market-error]').text()
    expect(err).toContain('这个号的订阅类型已被锁定')
    expect(err).toContain('请联系站点管理员')
  })

  it('shows the cooldown notice while plan change is in cooldown', () => {
    const future = new Date(Date.now() + 5 * 3600_000).toISOString()
    const w = mount(HostedMarket, {
      props: {
        view: makeView({ next_plan_change_at: future, can_change_plan: false }),
        apply: () => true,
        currentKind: 'agy_pro',
        name: 'test agy'
      },
      global: { plugins: [i18n], stubs: { Teleport: true } }
    })
    expect(w.find('[data-testid=market-change-plan]').exists()).toBe(false)
    expect(w.get('[data-testid=market-next-plan-change]').text()).toContain('下次可改套餐')
  })

  it('handles 429 MARKET_PLAN_CHANGE_COOLDOWN with metadata time and triggers reload', async () => {
    const future = new Date(Date.now() + 2 * 3600_000).toISOString()
    market.changePlan.mockRejectedValueOnce({
      status: 429,
      reason: 'MARKET_PLAN_CHANGE_COOLDOWN',
      metadata: { next_plan_change_at: future, retry_after_seconds: '7200' }
    })
    const w = mount(HostedMarket, {
      props: { view: makeView(), apply: () => true, currentKind: 'agy_pro', name: 'test agy' },
      global: { plugins: [i18n], stubs: { Teleport: true } }
    })
    await w.get('[data-testid=market-change-plan]').trigger('click')
    await w.get('[data-testid=market-plan-opt-agy_ultra] input').setValue(true)
    await w.get('dialog[open] [data-testid=confirm-dialog-confirm]').trigger('click')
    await flushPromises()
    expect(w.get('[data-testid=market-error]').text()).toContain('套餐刚改过')
    expect(w.emitted('reload')).toBeTruthy()

    // Starting an unrelated market action clears the stale plan-cooldown error.
    market.setListing.mockRejectedValueOnce({ status: 409, reason: 'MARKET_DISABLED' })
    await w.get('[data-testid=market-share]').trigger('click')
    await w.get('[data-testid=market-ask-input]').setValue('0.10')
    await w.get('dialog[open] [data-testid=confirm-dialog-confirm]').trigger('click')
    await flushPromises()
    expect(w.get('[data-testid=market-error]').text()).not.toContain('套餐刚改过')
    expect(w.get('[data-testid=market-error]').text()).toContain('暂未开放')
  })

  it('keeps the change-type button when the sole available option differs from the current plan', () => {
    const w = mount(HostedMarket, {
      props: {
        view: makeView({
          plan: 'agy_pro',
          available_plan_kinds: [{ kind: 'agy_ultra', market_plan: 'agy_ultra' }]
        }),
        apply: () => true,
        currentKind: 'agy_pro',
        name: 'test agy'
      },
      global: { plugins: [i18n], stubs: { Teleport: true } }
    })
    expect(w.find('[data-testid=market-change-plan]').exists()).toBe(true)
  })

  it('reloads the market view automatically once next_plan_change_at expires', () => {
    vi.useFakeTimers()
    try {
      const now = new Date('2027-01-02T02:00:00Z')
      vi.setSystemTime(now)
      const deadline = new Date(now.getTime() + 10_000).toISOString()
      const w = mount(HostedMarket, {
        props: {
          view: makeView({ next_plan_change_at: deadline, can_change_plan: false }),
          apply: () => true,
          currentKind: 'agy_pro',
          name: 'test agy'
        },
        global: { plugins: [i18n], stubs: { Teleport: true } }
      })
      expect(w.emitted('reload')).toBeFalsy()
      vi.advanceTimersByTime(11_000)
      expect(w.emitted('reload')).toHaveLength(1)
    } finally {
      vi.useRealTimers()
    }
  })
})
