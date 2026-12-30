import { describe, it, expect, vi, beforeEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import OpsLongSessionGuardCard from '../OpsLongSessionGuardCard.vue'

const { getLongSessionGuardStatsMock } = vi.hoisted(() => ({
  getLongSessionGuardStatsMock: vi.fn()
}))

vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string) => key
    })
  }
})

vi.mock('@/api/admin/ops', () => ({
  opsAPI: {
    getLongSessionGuardStats: getLongSessionGuardStatsMock
  }
}))

describe('OpsLongSessionGuardCard', () => {
  beforeEach(() => {
    getLongSessionGuardStatsMock.mockReset()
    getLongSessionGuardStatsMock.mockResolvedValue({
      group_id: 12,
      window_24h: {
        hot_blocked: 3,
        taint_blocked: 2,
        dead_origin_blocked: 4,
        soft_origin_hit: 15
      },
      window_7d: {
        hot_blocked: 10,
        taint_blocked: 7,
        dead_origin_blocked: 9,
        soft_origin_hit: 80
      }
    })
  })

  it('loads stats with group_id, toggles 24h/7d, and emits openErrors with error type', async () => {
    const wrapper = mount(OpsLongSessionGuardCard, {
      props: {
        groupIdFilter: 12,
        refreshToken: 1
      }
    })
    await flushPromises()

    expect(getLongSessionGuardStatsMock).toHaveBeenCalledWith({ group_id: 12 })
    expect(wrapper.text()).toContain('3')
    expect(wrapper.text()).toContain('2')
    expect(wrapper.text()).toContain('4')
    expect(wrapper.text()).toContain('15')

    const buttons = wrapper.findAll('button')
    const btn7d = buttons.find((b) => b.text().includes('window7d'))
    expect(btn7d).toBeTruthy()
    await btn7d!.trigger('click')
    expect(wrapper.text()).toContain('80')

    const taintBtn = buttons.find((b) => b.text().includes('taintBlocked'))
    expect(taintBtn).toBeTruthy()
    await taintBtn!.trigger('click')
    expect(wrapper.emitted('openErrors')).toEqual([['long_session_tainted_blocked', '7d']])
  })
})
