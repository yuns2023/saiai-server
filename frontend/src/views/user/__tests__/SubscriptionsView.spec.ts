import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { antigravityPlatformEnabled, antigravityUserVisibleEnabled } from '@/utils/platforms'
import GroupBadge from '@/components/common/GroupBadge.vue'
import PlatformIcon from '@/components/common/PlatformIcon.vue'

const mocks = vi.hoisted(() => ({
  getMySubscriptions: vi.fn(),
  showError: vi.fn()
}))

vi.mock('@/api/subscriptions', () => ({
  default: { getMySubscriptions: mocks.getMySubscriptions }
}))
vi.mock('@/stores/app', () => ({
  useAppStore: () => ({ showError: mocks.showError })
}))
vi.mock('vue-i18n', async () => ({
  ...(await vi.importActual<typeof import('vue-i18n')>('vue-i18n')),
  useI18n: () => ({ t: (key: string) => key })
}))

import SubscriptionsView from '../SubscriptionsView.vue'

describe('user SubscriptionsView', () => {
  afterEach(() => {
    antigravityPlatformEnabled.value = false
    antigravityUserVisibleEnabled.value = false
    vi.clearAllMocks()
  })

  it('renders GroupBadge with scope="user" so admin switch never leaks into user page', async () => {
    antigravityPlatformEnabled.value = true
    antigravityUserVisibleEnabled.value = false
    mocks.getMySubscriptions.mockResolvedValue([
      {
        id: 1,
        group_id: 9,
        status: 'active',
        expires_at: null,
        group: { id: 9, name: 'AGY Plan', platform: 'antigravity', subscription_type: 'subscription' }
      }
    ])
    const w = mount(SubscriptionsView, {
      global: { stubs: { AppLayout: { template: '<div><slot /></div>' }, Icon: true } }
    })
    await flushPromises()

    const badge = w.findComponent(GroupBadge)
    expect(badge.exists()).toBe(true)
    expect(badge.props('scope')).toBe('user')
    expect(badge.classes()).toContain('bg-gray-100')
    expect(w.findComponent(PlatformIcon).find('[data-platform-icon="antigravity"]').exists()).toBe(false)

    antigravityUserVisibleEnabled.value = true
    await flushPromises()
    expect(badge.classes()).toContain('bg-sky-100')
    expect(w.findComponent(PlatformIcon).find('[data-platform-icon="antigravity"]').exists()).toBe(true)
  })
})
