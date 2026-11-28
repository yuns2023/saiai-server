import { describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import GroupRateMultipliersModal from '../GroupRateMultipliersModal.vue'
import type { AdminGroup } from '@/types'

const api = vi.hoisted(() => ({ get: vi.fn(), save: vi.fn(), users: vi.fn() }))
vi.mock('@/api/admin', () => ({ adminAPI: {
  groups: { getGroupRateMultipliers: api.get, batchSetGroupRateMultipliers: api.save },
  users: { list: api.users }
} }))
vi.mock('@/stores/app', () => ({ useAppStore: () => ({ showError: vi.fn(), showSuccess: vi.fn() }) }))
vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))

async function open(group: Partial<AdminGroup>) {
  api.get.mockResolvedValue([])
  const wrapper = mount(GroupRateMultipliersModal, {
    props: { show: false, group: { id: 31, name: 'T3', platform: 'anthropic', rate_multiplier: 1, ...group } as AdminGroup },
    global: { stubs: { BaseDialog: { template: '<div><slot /></div>' }, Pagination: true, PlatformIcon: true, Icon: true } }
  })
  await wrapper.setProps({ show: true })
  await flushPromises()
  return wrapper
}

describe('GroupRateMultipliersModal on a free-price tier', () => {
  it('explains that overrides are refused there and offers no way to add one', async () => {
    const ask = await open({ market_tier: true, market_pricing: 'ask', market_ask_min: '0.2', market_ask_max: '0.6', market_ask_step: '0.05' })
    expect(ask.get('[data-testid=ask-override-disabled]').text()).toBe('market.groupTier.askOverrideDisabled')
    expect(ask.get('[data-testid=group-rate]').text()).toContain('—')
    expect(ask.findAll('button').some((b) => b.text() === 'common.add')).toBe(false)
    ask.unmount()

    const fixed = await open({ market_tier: true, market_pricing: 'fixed' })
    expect(fixed.find('[data-testid=ask-override-disabled]').exists()).toBe(false)
    expect(fixed.findAll('button').some((b) => b.text() === 'common.add')).toBe(true)
    fixed.unmount()
  })
})
