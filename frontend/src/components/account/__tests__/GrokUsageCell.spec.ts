import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import AccountUsageCell from '../AccountUsageCell.vue'
import { grokPlatformEnabled } from '@/utils/platforms'
import { clearAccountUsageCache, invalidateAllAntigravityUsage } from '@/utils/accountUsageCache'
import type { Account } from '@/types'

const mockGetUsage = vi.fn()

vi.mock('@/api/admin', () => ({
  adminAPI: {
    accounts: {
      getUsage: (...args: unknown[]) => mockGetUsage(...args)
    }
  }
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

function makeGrokAccount(overrides: Partial<Account> = {}): Account {
  return {
    id: 25,
    name: 'test',
    platform: 'grok',
    type: 'oauth',
    status: 'active',
    schedulable: true,
    concurrency: 5,
    priority: 1,
    credentials: {
      grok_v1: true,
      _token_version: 1
    },
    extra: {},
    created_at: '2026-12-30T00:00:00Z',
    updated_at: '2026-12-31T00:00:00Z',
    ...overrides
  } as Account
}

describe('AccountUsageCell (Grok OAuth)', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    clearAccountUsageCache()
    grokPlatformEnabled.value = true
  })

  it('loads passive snapshot on mount and triggers active query on click', async () => {
    mockGetUsage
      .mockResolvedValueOnce({
        source: 'passive',
        updated_at: null,
        five_hour: null,
        seven_day: null,
        seven_day_sonnet: null,
        grok: null
      })
      .mockResolvedValueOnce({
        source: 'active',
        updated_at: '2026-12-31T17:00:00Z',
        five_hour: null,
        seven_day: null,
        seven_day_sonnet: null,
        grok: {
          period_type: 'weekly',
          utilization: 9,
          period_start: '2026-12-30T05:59:33Z',
          resets_at: '2027-01-06T05:59:33Z',
          product_usage: [
            { product: 'Cursor', usage_percent: 7 },
            { product: 'GrokChat', usage_percent: 2 }
          ],
          unified_billing: true
        }
      })

    const wrapper = mount(AccountUsageCell, {
      props: { account: makeGrokAccount() }
    })
    await flushPromises()

    expect(mockGetUsage).toHaveBeenCalledWith(25, 'passive')
    expect(wrapper.find('[data-testid="grok-usage-missing"]').exists()).toBe(true)

    await wrapper.find('[data-testid="grok-query-quota"]').trigger('click')
    await flushPromises()

    expect(mockGetUsage).toHaveBeenCalledWith(25, 'active')
    expect(wrapper.find('[data-testid="grok-usage-data"]').exists()).toBe(true)
    expect(wrapper.text()).toContain('7d')
    expect(wrapper.text()).toContain('9%')
    wrapper.unmount()
  })

  it('renders readonly dash when grok platform switch is off', async () => {
    grokPlatformEnabled.value = false
    const wrapper = mount(AccountUsageCell, {
      props: { account: makeGrokAccount() }
    })
    await flushPromises()

    expect(mockGetUsage).not.toHaveBeenCalled()
    expect(wrapper.find('[data-testid="grok-usage-readonly"]').exists()).toBe(true)
    wrapper.unmount()
  })

  it('localizes grok_quota_account_auth_revoked and ignores antigravity cache invalidation', async () => {
    mockGetUsage
      .mockResolvedValueOnce({
        source: 'passive',
        updated_at: '2026-12-31T17:00:00Z',
        five_hour: null,
        seven_day: null,
        seven_day_sonnet: null,
        grok: {
          period_type: 'weekly',
          utilization: 12,
          resets_at: '2027-01-06T05:59:33Z'
        }
      })
      .mockResolvedValueOnce({
        source: 'active',
        updated_at: '2026-12-31T17:05:00Z',
        five_hour: null,
        seven_day: null,
        seven_day_sonnet: null,
        grok: null,
        error: 'grok_quota_account_auth_revoked'
      })

    const wrapper = mount(AccountUsageCell, {
      props: { account: makeGrokAccount() }
    })
    await flushPromises()
    expect(mockGetUsage).toHaveBeenCalledTimes(1)

    // Invalidating Antigravity cache must NOT trigger a Grok reload.
    invalidateAllAntigravityUsage()
    await flushPromises()
    expect(mockGetUsage).toHaveBeenCalledTimes(1)

    // Clicking refresh shows specific revoked-auth message while keeping existing snapshot.
    await wrapper.find('[data-testid="grok-query-quota"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="grok-usage-degraded"]').text()).toBe(
      'admin.accounts.grok.quota.degradedErrors.grok_quota_account_auth_revoked'
    )
    expect(wrapper.find('[data-testid="grok-usage-data"]').exists()).toBe(true)
    wrapper.unmount()
  })
})
