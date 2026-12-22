import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { defineComponent } from 'vue'
import { flushPromises, mount, shallowMount } from '@vue/test-utils'
import { antigravityPlatformEnabled } from '@/utils/platforms'
import { clearAccountUsageCache, getCachedAccountUsage } from '@/utils/accountUsageCache'

const mocks = vi.hoisted(() => ({
  getUsage: vi.fn(),
  getById: vi.fn(),
  update: vi.fn(),
  bulkUpdate: vi.fn(),
  generateAuthUrl: vi.fn(),
  createFromOAuth: vi.fn(),
  reauthAccount: vi.fn(),
  showSuccess: vi.fn(),
  showError: vi.fn(),
  showWarning: vi.fn(),
  showInfo: vi.fn(),
  authState: { isSimpleMode: false }
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showSuccess: mocks.showSuccess,
    showError: mocks.showError,
    showWarning: mocks.showWarning,
    showInfo: mocks.showInfo
  })
}))
vi.mock('@/stores/auth', () => ({ useAuthStore: () => mocks.authState }))
vi.mock('@/api/admin', () => ({
  adminAPI: {
    accounts: {
      getUsage: mocks.getUsage,
      getById: mocks.getById,
      update: mocks.update,
      bulkUpdate: mocks.bulkUpdate,
      create: vi.fn(),
      exchangeCode: vi.fn(),
      clearError: vi.fn()
    },
    antigravity: {
      generateAuthUrl: mocks.generateAuthUrl,
      createFromOAuth: mocks.createFromOAuth,
      reauthAccount: mocks.reauthAccount
    }
  }
}))
vi.mock('@/api/admin/antigravity', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api/admin/antigravity')>()
  return {
    ...actual,
    antigravityAPI: {
      generateAuthUrl: mocks.generateAuthUrl,
      createFromOAuth: mocks.createFromOAuth,
      reauthAccount: mocks.reauthAccount
    }
  }
})
vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  return { ...actual, useI18n: () => ({ t: (key: string) => key }) }
})

import CreateAccountModal from '../CreateAccountModal.vue'
import EditAccountModal from '../EditAccountModal.vue'
import BulkEditAccountModal from '../BulkEditAccountModal.vue'
import AccountUsageCell from '../AccountUsageCell.vue'
import ReAuthAccountModal from '@/components/admin/account/ReAuthAccountModal.vue'
import OAuthAuthorizationFlow from '../OAuthAuthorizationFlow.vue'

const BaseDialogStub = defineComponent({
  props: ['show'],
  template: '<div v-if="show"><slot /><slot name="footer" /></div>'
})

const selfUseGroup = {
  id: 101,
  name: 'ag-self',
  platform: 'antigravity',
  market_tier: false,
  hosted_usage_enabled: false,
  rate_multiplier: 1,
  subscription_type: 'standard',
  status: 'active'
}
const marketGroup = {
  id: 102,
  name: 'ag-market',
  platform: 'antigravity',
  market_tier: true,
  hosted_usage_enabled: false,
  rate_multiplier: 1,
  subscription_type: 'standard',
  status: 'active'
}
const hostedGroup = {
  id: 103,
  name: 'ag-hosted',
  platform: 'antigravity',
  market_tier: false,
  hosted_usage_enabled: true,
  rate_multiplier: 1,
  subscription_type: 'standard',
  status: 'active'
}
const agAccount = (overrides: Record<string, unknown> = {}) => ({
  id: 77,
  name: 'AG One',
  notes: 'note',
  platform: 'antigravity',
  type: 'oauth',
  status: 'active',
  schedulable: true,
  proxy_id: null,
  concurrency: 5,
  load_factor: null,
  priority: 1,
  rate_multiplier: 1,
  group_ids: [101],
  credentials: { agy_v2: true, _token_version: 2 },
  extra: {},
  ...overrides
})

beforeEach(() => {
  vi.clearAllMocks()
  clearAccountUsageCache()
  antigravityPlatformEnabled.value = true
  mocks.authState.isSimpleMode = false
})

afterEach(() => {
  antigravityPlatformEnabled.value = false
  clearAccountUsageCache()
})

describe('AntigravityAccountFlows', () => {
  it('CreateAccountModal shows Antigravity only when switch is ON and filters self-use groups', async () => {
    antigravityPlatformEnabled.value = false
    const wOff = shallowMount(CreateAccountModal, {
      props: { show: true, proxies: [], groups: [selfUseGroup, marketGroup, hostedGroup] as any, groupsLoadState: 'loaded' },
      global: { stubs: { BaseDialog: BaseDialogStub } }
    })
    expect(wOff.find('[data-testid="platform-antigravity"]').exists()).toBe(false)
    wOff.unmount()

    antigravityPlatformEnabled.value = true
    const w = shallowMount(CreateAccountModal, {
      props: { show: true, proxies: [], groups: [selfUseGroup, marketGroup, hostedGroup] as any, groupsLoadState: 'loaded' },
      global: { stubs: { BaseDialog: BaseDialogStub } }
    })
    await w.get('[data-testid="platform-antigravity"]').trigger('click')
    await flushPromises()
    expect(w.find('[data-testid="antigravity-oauth-only-notice"]').exists()).toBe(true)
    const gs = w.findComponent({ name: 'GroupSelector' })
    expect((gs.props('groups') as Array<{ id: number }>).map(g => g.id)).toEqual([101])
    w.unmount()
  })

  it('OAuthAuthorizationFlow disables Regenerate while loading and shows inline parse error without mutating input', async () => {
    const w = mount(OAuthAuthorizationFlow, {
      props: {
        addMethod: 'oauth',
        platform: 'antigravity',
        authUrl: 'https://accounts.google.com/o/oauth2/auth?x=1',
        sessionId: 's1',
        loading: true,
        showCookieOption: false
      },
      global: { stubs: { Icon: true } }
    })
    const regen = w.findAll('button').find(b => b.text().includes('admin.accounts.oauth.regenerate'))!
    expect((regen.element as HTMLButtonElement).disabled).toBe(true)

    const textarea = w.get('textarea')
    const bad = 'https://antigravity.google/oauth-callback?code=a&code=&state=b'
    await textarea.setValue(bad)
    await flushPromises()
    expect((textarea.element as HTMLTextAreaElement).value).toBe(bad)
    expect(w.find('[data-testid="antigravity-callback-error"]').exists()).toBe(true)
    w.unmount()
  })

  it('ReAuthAccountModal emits reauthorized(full) on getById ok and reauthorized-reload on getById failure or ambiguous error', async () => {
    mocks.generateAuthUrl.mockResolvedValue({ auth_url: 'https://g/auth', session_id: 's-reauth' })
    mocks.reauthAccount.mockResolvedValueOnce({ account: { id: 77 }, warnings: ['userinfo_unavailable'] })
    mocks.getById.mockResolvedValueOnce(agAccount({ name: 'AG Refreshed' }))

    const w = mount(ReAuthAccountModal, {
      props: { show: true, account: agAccount() as any },
      global: { stubs: { BaseDialog: BaseDialogStub, Icon: true } }
    })
    await flushPromises()
    const vm = w.vm as unknown as {
      handleGenerateUrl: () => Promise<void>
      handleExchangeCode: () => Promise<void>
    }
    await vm.handleGenerateUrl()
    await w.get('textarea').setValue('https://antigravity.google/oauth-callback?code=c1&state=st1')
    await vm.handleExchangeCode()
    await flushPromises()
    expect(mocks.showWarning).toHaveBeenCalledTimes(1)
    expect(w.emitted('reauthorized')?.[0]?.[0]).toMatchObject({ id: 77, name: 'AG Refreshed' })
    w.unmount()

    // Ambiguous 500 error triggers reauthorized-reload
    mocks.reauthAccount.mockRejectedValueOnce({ status: 500, message: 'timeout' })
    const w2 = mount(ReAuthAccountModal, {
      props: { show: true, account: agAccount() as any },
      global: { stubs: { BaseDialog: BaseDialogStub, Icon: true } }
    })
    const vm2 = w2.vm as unknown as {
      handleGenerateUrl: () => Promise<void>
      handleExchangeCode: () => Promise<void>
    }
    await vm2.handleGenerateUrl()
    await w2.get('textarea').setValue('https://antigravity.google/oauth-callback?code=c2&state=st2')
    await vm2.handleExchangeCode()
    await flushPromises()
    expect(w2.emitted('reauthorized-reload')).toEqual([[77]])
    w2.unmount()
  })

  it('EditAccountModal never sends credentials/type/extra, omits unchanged group_ids, and preserves unavailable bound IDs', async () => {
    mocks.update.mockResolvedValue(agAccount())
    const w = shallowMount(EditAccountModal, {
      props: {
        show: true,
        account: agAccount({ group_ids: [101, 999] }) as any,
        proxies: [],
        groups: [selfUseGroup, marketGroup] as any,
        groupsLoadState: 'loaded'
      },
      global: { stubs: { BaseDialog: BaseDialogStub } }
    })
    await flushPromises()
    expect(w.find('[data-testid="unavailable-group-chip-999"]').exists()).toBe(true)

    await w.get('#edit-account-form').trigger('submit.prevent')
    await flushPromises()
    const payload = mocks.update.mock.calls[0][1]
    expect(payload).not.toHaveProperty('credentials')
    expect(payload).not.toHaveProperty('type')
    expect(payload).not.toHaveProperty('extra')
    expect(payload).not.toHaveProperty('group_ids')

    await w.get('[data-testid="remove-unavailable-group-999"]').trigger('click')
    await w.get('#edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(mocks.update.mock.calls[1][1].group_ids).toEqual([101])
    w.unmount()
  })

  it('BulkEditAccountModal blocks mixed Antigravity groups, requires confirm for unavailable groups, and emits ambiguous', async () => {
    const wMixed = shallowMount(BulkEditAccountModal, {
      props: {
        show: true,
        accountIds: [1, 77],
        selectedPlatforms: ['anthropic', 'antigravity'],
        selectedTypes: ['oauth'],
        proxies: [],
        groups: [selfUseGroup] as any,
        groupsLoadState: 'loaded'
      },
      global: { stubs: { BaseDialog: BaseDialogStub } }
    })
    expect(wMixed.find('[data-testid="bulk-edit-antigravity-mixed-groups"]').exists()).toBe(true)
    expect((wMixed.get('#bulk-edit-groups-enabled').element as HTMLInputElement).disabled).toBe(true)
    wMixed.unmount()

    mocks.bulkUpdate.mockRejectedValueOnce({ status: 500, message: 'boom' })
    const wOnly = shallowMount(BulkEditAccountModal, {
      props: {
        show: true,
        accountIds: [77],
        selectedPlatforms: ['antigravity'],
        selectedTypes: ['oauth'],
        proxies: [],
        groups: [selfUseGroup] as any,
        groupsLoadState: 'loaded',
        hasUnavailableAntigravityGroups: true
      },
      global: { stubs: { BaseDialog: BaseDialogStub } }
    })
    await wOnly.get('#bulk-edit-groups-enabled').setValue(true)
    await wOnly.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(mocks.bulkUpdate).not.toHaveBeenCalled()

    await wOnly.get('[data-testid="bulk-edit-confirm-replace-unavailable"]').setValue(true)
    await wOnly.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(mocks.bulkUpdate).toHaveBeenCalledWith([77], { group_ids: [] })
    expect(wOnly.emitted('ambiguous')).toEqual([[[77]]])
    wOnly.unmount()
  })

  it('AccountUsageCell never auto-fetches Antigravity, distinguishes null vs 0, and invalidates shared cache on failure', async () => {
    const w = mount(AccountUsageCell, {
      props: { account: agAccount() as any, manualRefreshToken: 0 }
    })
    await flushPromises()
    expect(mocks.getUsage).not.toHaveBeenCalled()

    await w.setProps({ manualRefreshToken: 1 })
    await flushPromises()
    expect(mocks.getUsage).not.toHaveBeenCalled()

    mocks.getUsage.mockResolvedValueOnce({
      source: 'active',
      updated_at: '2026-12-22T00:00:00Z',
      five_hour: null,
      seven_day: null,
      seven_day_sonnet: null,
      antigravity: {
        groups: [
          {
            display_name: 'Primary',
            buckets: [
              { bucket_id: 'b-zero', display_name: 'Zero', window: '5h', utilization: 0, remaining_seconds: 0 },
              { bucket_id: 'b-null', display_name: 'Unknown', window: '7d', utilization: null, remaining_seconds: null }
            ]
          }
        ]
      }
    })
    await w.get('[data-testid="antigravity-query-quota"]').trigger('click')
    await flushPromises()
    expect(mocks.getUsage).toHaveBeenCalledWith(77, 'active')
    expect(w.get('[data-testid="antigravity-bucket-b-zero"] [data-testid="antigravity-bucket-percent"]').text()).toBe('0%')
    expect(w.get('[data-testid="antigravity-bucket-b-zero"] [data-testid="antigravity-bucket-remaining"]').text()).toBe('0s')
    expect(w.get('[data-testid="antigravity-bucket-b-zero"] [data-testid="antigravity-bucket-bar"]').exists()).toBe(true)

    expect(w.get('[data-testid="antigravity-bucket-b-null"] [data-testid="antigravity-bucket-percent"]').text()).toBe('—')
    expect(w.get('[data-testid="antigravity-bucket-b-null"] [data-testid="antigravity-bucket-remaining"]').text()).toBe('—')
    expect(w.find('[data-testid="antigravity-bucket-b-null"] [data-testid="antigravity-bucket-bar"]').exists()).toBe(false)

    // Subsequent failure invalidates shared cache so remount cannot restore stale data.
    mocks.getUsage.mockRejectedValueOnce({ status: 500, message: 'boom' })
    await w.get('[data-testid="antigravity-query-quota"]').trigger('click')
    await flushPromises()
    expect(getCachedAccountUsage(77, 0, 'antigravity:77:2:1')).toBeNull()
    expect(w.find('[data-testid="antigravity-usage-error"]').exists()).toBe(true)
    w.unmount()
  })
})
