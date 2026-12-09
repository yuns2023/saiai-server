import { describe, expect, it, vi } from 'vitest'
import { defineComponent } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'

const { listGroupsMock } = vi.hoisted(() => ({ listGroupsMock: vi.fn() }))

vi.mock('@/stores/app', () => ({ useAppStore: () => ({ showError: vi.fn(), showSuccess: vi.fn() }) }))
vi.mock('@/api/admin', () => ({ adminAPI: { groups: { list: listGroupsMock }, users: { update: vi.fn() } } }))
vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return { ...actual, useI18n: () => ({ t: (key: string) => key }) }
})

import UserAllowedGroupsModal from '../UserAllowedGroupsModal.vue'

const BaseDialogStub = defineComponent({
  props: { show: Boolean },
  template: '<div v-if="show"><slot /><slot name="footer" /></div>'
})

const group = (id: number, over: Record<string, unknown> = {}) => ({
  id,
  name: `g${id}`,
  platform: 'anthropic',
  is_exclusive: true,
  rate_multiplier: 1,
  subscription_type: 'standard',
  status: 'active',
  hosted_usage_enabled: false,
  ...over
})

async function open(user: Record<string, unknown>) {
  listGroupsMock.mockResolvedValue({ items: [group(1), group(2), group(3), group(4, { is_exclusive: false })] })
  const w = mount(UserAllowedGroupsModal, {
    props: { show: false, user: null },
    global: { stubs: { BaseDialog: BaseDialogStub, UserIdentityTooltip: true, PlatformIcon: true } }
  })
  await w.setProps({ show: true, user: { id: 7, email: 'u@example.com', username: 'u', ...user } as never })
  await flushPromises()
  return w
}

describe('UserAllowedGroupsModal', () => {
  it('an exclusive group with a custom rate but no tick says the rate does nothing', async () => {
    // g1: ticked with a rate; g2: a rate, not ticked; g3: neither.
    const w = await open({ allowed_groups: [1], group_rates: { 1: 0.5, 2: 0.8 } })
    expect(w.find('[data-testid=exclusive-rate-unticked-1]').exists()).toBe(false)
    expect(w.get('[data-testid=exclusive-rate-unticked-2]').text()).toBe('admin.users.exclusiveRateUnticked')
    expect(w.find('[data-testid=exclusive-rate-unticked-3]').exists()).toBe(false)

    // Ticking it clears the hint; unticking a group with a rate shows it.
    const boxes = w.findAll('input[type="checkbox"]')
    await boxes[1].trigger('change')
    expect(w.find('[data-testid=exclusive-rate-unticked-2]').exists()).toBe(false)
    await boxes[0].trigger('change')
    expect(w.find('[data-testid=exclusive-rate-unticked-1]').exists()).toBe(true)

    // Typing a rate on an unticked group shows it; clearing the rate hides it.
    const rates = w.findAll('input[type="number"]')
    await rates[2].setValue('1.2')
    expect(w.find('[data-testid=exclusive-rate-unticked-3]').exists()).toBe(true)
    await rates[2].setValue('')
    expect(w.find('[data-testid=exclusive-rate-unticked-3]').exists()).toBe(false)
  })
})
