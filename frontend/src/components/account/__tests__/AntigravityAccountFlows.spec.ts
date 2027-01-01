import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { defineComponent } from 'vue'
import { flushPromises, mount, shallowMount } from '@vue/test-utils'
import { antigravityPlatformEnabled } from '@/utils/platforms'
import { forceAntigravityPlatformDisabled } from '@/composables/useAntigravitySwitch'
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
      generateAuthUrl: mocks.generateAuthUrl,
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
  it('CreateAccountModal shows Antigravity only when switch is ON and filters bindable groups (excluding ask tiers and impossible flags)', async () => {
    const impossibleGroup = { ...marketGroup, id: 104, name: 'ag-invalid', hosted_usage_enabled: true }
    const askMarketGroup = { ...marketGroup, id: 105, name: 'ag-ask-market', market_pricing: 'ask' }
    antigravityPlatformEnabled.value = false
    const wOff = shallowMount(CreateAccountModal, {
      props: { show: true, proxies: [], groups: [selfUseGroup, marketGroup, hostedGroup, impossibleGroup, askMarketGroup] as any, groupsLoadState: 'loaded' },
      global: { stubs: { BaseDialog: BaseDialogStub } }
    })
    expect(wOff.find('[data-testid="platform-antigravity"]').exists()).toBe(false)
    wOff.unmount()

    antigravityPlatformEnabled.value = true
    const w = shallowMount(CreateAccountModal, {
      props: { show: true, proxies: [], groups: [selfUseGroup, marketGroup, hostedGroup, impossibleGroup, askMarketGroup] as any, groupsLoadState: 'loaded' },
      global: { stubs: { BaseDialog: BaseDialogStub } }
    })
    await w.get('[data-testid="platform-antigravity"]').trigger('click')
    await flushPromises()
    expect(w.find('[data-testid="antigravity-oauth-only-notice"]').exists()).toBe(true)
    const gs = w.findComponent({ name: 'GroupSelector' })
    expect((gs.props('groups') as Array<{ id: number }>).map(g => g.id)).toEqual([101, 102, 103])
    w.unmount()
  })

  it('OAuthAuthorizationFlow disables Regenerate while loading, clears callback on next generate/session, and shows inline parse error', async () => {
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

    // New authorization session clears stale callback input.
    await w.setProps({ sessionId: 's2', loading: false })
    await flushPromises()
    expect((textarea.element as HTMLTextAreaElement).value).toBe('')
    w.unmount()
  })

  it('ReAuthAccountModal delegates Antigravity reconciliation via reauthorized-reload and shows warning', async () => {
    mocks.generateAuthUrl.mockResolvedValue({
      auth_url: 'https://g/auth?state=sess-state-reauth',
      session_id: 's-reauth'
    })
    mocks.reauthAccount.mockResolvedValueOnce({ account: { id: 77 }, warnings: ['userinfo_unavailable'] })

    const w = mount(ReAuthAccountModal, {
      props: { show: true, account: agAccount() as any },
      global: { stubs: { BaseDialog: BaseDialogStub, Icon: true } }
    })
    await flushPromises()
    const vm = w.vm as unknown as {
      handleGenerateUrl: () => Promise<void>
      handleExchangeCode: () => Promise<void>
      canExchangeCode: boolean
    }
    await vm.handleGenerateUrl()
    await w.get('textarea').setValue('https://antigravity.google/oauth-callback?code=c1&state=st1')
    await flushPromises()
    expect(vm.canExchangeCode).toBe(true)
    await vm.handleExchangeCode()
    await flushPromises()
    expect(mocks.reauthAccount).toHaveBeenLastCalledWith(
      77,
      expect.objectContaining({ session_id: 's-reauth', code: 'c1', state: 'st1' })
    )
    expect(mocks.showWarning).toHaveBeenCalledTimes(1)
    expect(mocks.getById).not.toHaveBeenCalled()
    expect(w.emitted('reauthorized-reload')).toEqual([[77]])
    w.unmount()

    // Ambiguous 500 error also triggers reauthorized-reload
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

  it('CreateAccountModal and ReAuthAccountModal accept raw 4/0A... code with session state and preserve callback URL state', async () => {
    const rawCode = '4/0A_SYNTHETIC_TEST_CODE_DO_NOT_USE'

    // CreateAccountModal with raw code
    mocks.generateAuthUrl.mockResolvedValue({
      auth_url: 'https://accounts.google.com/o/oauth2/auth?state=session-create-state',
      session_id: 's-create-raw'
    })
    mocks.createFromOAuth.mockResolvedValueOnce({ account: { id: 91 } })
    const wCreate = mount(CreateAccountModal, {
      props: { show: true, proxies: [], groups: [selfUseGroup] as any, groupsLoadState: 'loaded' },
      global: { stubs: { BaseDialog: BaseDialogStub, Icon: true, GroupSelector: true } }
    })
    await wCreate.get('[data-testid="platform-antigravity"]').trigger('click')
    await wCreate.get('#create-account-form').trigger('submit.prevent')
    await flushPromises()
    const vmCreate = wCreate.vm as unknown as {
      handleGenerateUrl: () => Promise<void>
      handleExchangeCode: () => Promise<void>
      canExchangeCode: boolean
    }
    await vmCreate.handleGenerateUrl()
    await wCreate.get('textarea').setValue(`  ${rawCode}\n`)
    await flushPromises()
    expect(vmCreate.canExchangeCode).toBe(true)
    await vmCreate.handleExchangeCode()
    await flushPromises()
    expect(mocks.createFromOAuth).toHaveBeenCalledWith(
      expect.objectContaining({
        session_id: 's-create-raw',
        code: rawCode,
        state: 'session-create-state'
      })
    )
    wCreate.unmount()

    // CreateAccountModal with full callback URL prefers URL state over session state
    mocks.createFromOAuth.mockResolvedValueOnce({ account: { id: 92 } })
    const wCreateUrl = mount(CreateAccountModal, {
      props: { show: true, proxies: [], groups: [selfUseGroup] as any, groupsLoadState: 'loaded' },
      global: { stubs: { BaseDialog: BaseDialogStub, Icon: true, GroupSelector: true } }
    })
    await wCreateUrl.get('[data-testid="platform-antigravity"]').trigger('click')
    await wCreateUrl.get('#create-account-form').trigger('submit.prevent')
    await flushPromises()
    const vmCreateUrl = wCreateUrl.vm as unknown as {
      handleGenerateUrl: () => Promise<void>
      handleExchangeCode: () => Promise<void>
      canExchangeCode: boolean
    }
    await vmCreateUrl.handleGenerateUrl()
    await wCreateUrl
      .get('textarea')
      .setValue('https://antigravity.google/oauth-callback?code=url-c&state=other-session-state')
    await flushPromises()
    expect(vmCreateUrl.canExchangeCode).toBe(true)
    await vmCreateUrl.handleExchangeCode()
    await flushPromises()
    expect(mocks.createFromOAuth).toHaveBeenLastCalledWith(
      expect.objectContaining({
        session_id: 's-create-raw',
        code: 'url-c',
        state: 'other-session-state'
      })
    )
    wCreateUrl.unmount()

    // ReAuthAccountModal with raw code
    mocks.generateAuthUrl.mockResolvedValue({
      auth_url: 'https://accounts.google.com/o/oauth2/auth?state=session-reauth-state',
      session_id: 's-reauth-raw'
    })
    mocks.reauthAccount.mockResolvedValueOnce({ account: { id: 77 } })
    const wReauth = mount(ReAuthAccountModal, {
      props: { show: true, account: agAccount() as any },
      global: { stubs: { BaseDialog: BaseDialogStub, Icon: true } }
    })
    await flushPromises()
    const vmReauth = wReauth.vm as unknown as {
      handleGenerateUrl: () => Promise<void>
      handleExchangeCode: () => Promise<void>
      canExchangeCode: boolean
    }
    await vmReauth.handleGenerateUrl()
    await wReauth.get('textarea').setValue(rawCode)
    await flushPromises()
    expect(vmReauth.canExchangeCode).toBe(true)
    await vmReauth.handleExchangeCode()
    await flushPromises()
    expect(mocks.reauthAccount).toHaveBeenLastCalledWith(
      77,
      expect.objectContaining({
        session_id: 's-reauth-raw',
        code: rawCode,
        state: 'session-reauth-state'
      })
    )
    wReauth.unmount()
  })

  it('ReAuthAccountModal never writes account A credentials after modal switches to account B', async () => {
    const adminMod = await import('@/api/admin')
    const exchangeSpy = vi.mocked(adminMod.adminAPI.accounts.exchangeCode)
    let resolveExchange: (v: unknown) => void = () => {}
    exchangeSpy.mockImplementationOnce(() => new Promise((r) => { resolveExchange = r }))

    const accA = { id: 10, name: 'A', platform: 'anthropic', type: 'oauth', status: 'active', proxy_id: null }
    const accB = { id: 20, name: 'B', platform: 'anthropic', type: 'oauth', status: 'active', proxy_id: null }
    const w = mount(ReAuthAccountModal, {
      props: { show: true, account: accA as any },
      global: { stubs: { BaseDialog: BaseDialogStub, Icon: true } }
    })
    const vm = w.vm as unknown as {
      claudeOAuth?: { sessionId: { value: string } }
      handleCookieAuth: (key: string) => Promise<void>
    }
    const p = vm.handleCookieAuth('sk-ant-sid-a')
    await w.setProps({ account: accB as any })
    resolveExchange({ access_token: 'tok-a' })
    await p
    await flushPromises()
    expect(mocks.update).not.toHaveBeenCalled()
    w.unmount()
  })

  it('ReAuthAccountModal ignores stale OpenAI generateAuthUrl completion after switching to account B', async () => {
    let resolveGen: (v: unknown) => void = () => {}
    mocks.generateAuthUrl.mockImplementationOnce(() => new Promise((r) => { resolveGen = r }))

    const accA = { id: 11, name: 'OA-A', platform: 'openai', type: 'oauth', status: 'active', proxy_id: null }
    const accB = { id: 22, name: 'OA-B', platform: 'openai', type: 'oauth', status: 'active', proxy_id: null }
    const w = mount(ReAuthAccountModal, {
      props: { show: true, account: accA as any },
      global: { stubs: { BaseDialog: BaseDialogStub, Icon: true } }
    })
    const vm = w.vm as unknown as {
      handleGenerateUrl: () => Promise<void>
      currentAuthUrl: string
      currentSessionId: string
    }
    const p = vm.handleGenerateUrl()
    await w.setProps({ account: accB as any })
    resolveGen({ auth_url: 'https://auth.openai.com/authorize?state=st-a', session_id: 'sess-a' })
    await p
    await flushPromises()

    expect(vm.currentAuthUrl).toBe('')
    expect(vm.currentSessionId).toBe('')
    w.unmount()
  })

  it('CreateAccountModal disables Back while submitting Antigravity and stale creation after Back does not close newer draft', async () => {
    let resolveCreate: (v: unknown) => void = () => {}
    mocks.generateAuthUrl.mockResolvedValue({
      auth_url: 'https://g/auth?state=sess-ag-state',
      session_id: 's-ag'
    })
    mocks.createFromOAuth.mockImplementationOnce(() => new Promise((r) => { resolveCreate = r }))

    const w = mount(CreateAccountModal, {
      props: { show: true, proxies: [], groups: [selfUseGroup] as any, groupsLoadState: 'loaded' },
      global: { stubs: { BaseDialog: BaseDialogStub, Icon: true, GroupSelector: true } }
    })
    await w.get('[data-testid="platform-antigravity"]').trigger('click')
    await w.get('#create-account-form').trigger('submit.prevent')
    await flushPromises()

    const vm = w.vm as unknown as {
      handleGenerateUrl: () => Promise<void>
      handleExchangeCode: () => Promise<void>
      goBackToBasicInfo: () => void
    }
    await vm.handleGenerateUrl()
    await w.get('textarea').setValue('https://antigravity.google/oauth-callback?code=c1&state=st1')
    const submitPromise = vm.handleExchangeCode()
    await flushPromises()

    const backBtn = w.findAll('button').find(b => b.text().includes('common.back'))!
    expect((backBtn.element as HTMLButtonElement).disabled).toBe(true)

    // Guarded Back is a no-op while loading; closing & reopening bumps modalGen so
    // stale creation resolution MUST NOT emit close against the newer draft.
    vm.goBackToBasicInfo()
    expect((backBtn.element as HTMLButtonElement).disabled).toBe(true)
    await w.setProps({ show: false })
    await w.setProps({ show: true })
    resolveCreate({ account: { id: 88 } })
    await submitPromise
    await flushPromises()
    expect(w.emitted('close')).toBeUndefined()
    w.unmount()
  })

  it('EditAccountModal forces switch off and emits save-failed on PLATFORM_RETIRED', async () => {
    mocks.update.mockRejectedValueOnce({ status: 400, reason: 'PLATFORM_RETIRED', message: 'disabled' })
    const w = shallowMount(EditAccountModal, {
      props: {
        show: true,
        account: agAccount() as any,
        proxies: [],
        groups: [selfUseGroup] as any,
        groupsLoadState: 'loaded'
      },
      global: { stubs: { BaseDialog: BaseDialogStub } }
    })
    await w.get('#edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(antigravityPlatformEnabled.value).toBe(false)
    expect(w.emitted('save-failed')).toEqual([[77]])
    expect(w.emitted('close')).toBeTruthy()
    w.unmount()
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

    // Resolved response with success=0, failed=1 still triggers ambiguous reconciliation.
    mocks.bulkUpdate.mockResolvedValueOnce({ success: 0, failed: 1, results: [] })
    await wOnly.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(wOnly.emitted('ambiguous')).toHaveLength(2)

    // PLATFORM_RETIRED forces switch off and emits ambiguous.
    mocks.bulkUpdate.mockRejectedValueOnce({ status: 400, reason: 'PLATFORM_RETIRED', message: 'off' })
    await wOnly.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(antigravityPlatformEnabled.value).toBe(false)
    expect(wOnly.emitted('ambiguous')).toHaveLength(3)
    wOnly.unmount()
  })

  it('AccountUsageCell localizes real backend degraded quota error kinds and invalidates unmounted in-flight requests on switch-off', async () => {
    // Initial mount loads passive snapshot (empty).
    mocks.getUsage.mockResolvedValueOnce({
      source: 'passive',
      five_hour: null,
      antigravity: null
    })
    const w = mount(AccountUsageCell, {
      props: { account: agAccount() as any, manualRefreshToken: 0 }
    })
    await flushPromises()
    expect(mocks.getUsage).toHaveBeenCalledWith(77, 'passive')

    for (const kind of [
      'account_auth_revoked',
      'client_config',
      'rate_limited',
      'transient',
      'not_configured',
      'unavailable'
    ]) {
      mocks.getUsage.mockResolvedValueOnce({
        source: 'active',
        updated_at: '2026-12-22T00:00:00Z',
        five_hour: null,
        seven_day: null,
        seven_day_sonnet: null,
        error: `antigravity_quota_${kind}`
      })
      await w.get('[data-testid="antigravity-query-quota"]').trigger('click')
      await flushPromises()
      expect(w.get('[data-testid="antigravity-usage-degraded"]').text()).toBe(
        `admin.accounts.antigravity.quota.degradedErrors.antigravity_quota_${kind}`
      )
    }

    // Start an in-flight quota request, unmount cell, toggle platform OFF then ON.
    let resolveQuota: (v: unknown) => void = () => {}
    mocks.getUsage.mockReturnValueOnce(new Promise((r) => { resolveQuota = r }))
    await w.get('[data-testid="antigravity-query-quota"]').trigger('click')
    w.unmount()

    forceAntigravityPlatformDisabled()
    antigravityPlatformEnabled.value = true
    resolveQuota({
      source: 'active',
      updated_at: '2026-12-22T00:00:00Z',
      five_hour: null,
      seven_day: null,
      seven_day_sonnet: null,
      antigravity: { groups: [] }
    })
    await flushPromises()
    expect(getCachedAccountUsage(77, 0, 'antigravity:77:2:1')).toBeNull()
  })

  it('AccountUsageCell auto-loads Antigravity passive snapshot as UsageProgressBar, distinguishes null vs 0, and preserves snapshot on failure', async () => {
    const passiveSnapshot = {
      source: 'passive',
      updated_at: '2026-12-22T00:00:00Z',
      five_hour: null,
      seven_day: null,
      seven_day_sonnet: null,
      antigravity: {
        groups: [
          {
            display_name: 'Gemini Pro',
            buckets: [
              { bucket_id: 'b-zero', display_name: 'Zero', window: '5h', utilization: 0, resets_at: '2099-03-07T12:00:00Z', remaining_seconds: 0 }
            ]
          },
          {
            display_name: 'Claude',
            buckets: [
              { bucket_id: 'b-null', display_name: 'Unknown', window: '7d', utilization: null, resets_at: null, remaining_seconds: null }
            ]
          }
        ]
      }
    }
    mocks.getUsage.mockResolvedValueOnce(passiveSnapshot)
    const barStub = {
      UsageProgressBar: {
        props: ['label', 'utilization', 'resetsAt', 'color', 'tooltip'],
        template: '<div class="usage-bar" :data-color="color" :data-tooltip="tooltip">{{ label }}|{{ utilization }}</div>'
      }
    }
    const w = mount(AccountUsageCell, {
      props: { account: agAccount() as any, manualRefreshToken: 0 },
      global: { stubs: barStub }
    })
    await flushPromises()
    expect(mocks.getUsage).toHaveBeenCalledTimes(1)
    expect(mocks.getUsage).toHaveBeenCalledWith(77, 'passive')
    expect(w.find('[data-testid="antigravity-passive-hint"]').exists()).toBe(true)

    // utilization: 0 renders UsageProgressBar with unified label/color/tooltip.
    const zeroBar = w.get('[data-testid="antigravity-bucket-b-zero"] .usage-bar')
    expect(zeroBar.text()).toBe('G 5h|0')
    expect(zeroBar.attributes('data-color')).toBe('indigo')
    expect(zeroBar.attributes('data-tooltip')).toBe('Gemini Pro · Zero (5h)')

    // utilization: null renders unknown placeholder without UsageProgressBar.
    const nullBucket = w.get('[data-testid="antigravity-bucket-b-null"]')
    expect(nullBucket.find('.usage-bar').exists()).toBe(false)
    expect(nullBucket.find('[data-testid="antigravity-bucket-unknown"]').exists()).toBe(true)
    expect(nullBucket.text()).toContain('C 7d')
    expect(nullBucket.text()).toContain('—')

    // Page refresh stays on passive (never hits active Google endpoint).
    mocks.getUsage.mockResolvedValueOnce(passiveSnapshot)
    await w.setProps({ manualRefreshToken: 1 })
    await flushPromises()
    expect(mocks.getUsage).toHaveBeenCalledTimes(2)
    expect(mocks.getUsage).toHaveBeenLastCalledWith(77, 'passive')

    // Degraded active response preserves existing bars and shows warning above them.
    mocks.getUsage.mockResolvedValueOnce({
      source: 'active',
      updated_at: '2026-12-22T00:05:00Z',
      five_hour: null,
      error: 'antigravity_quota_transient'
    })
    await w.get('[data-testid="antigravity-query-quota"]').trigger('click')
    await flushPromises()
    expect(mocks.getUsage).toHaveBeenLastCalledWith(77, 'active')
    expect(w.get('[data-testid="antigravity-usage-degraded"]').text()).toBe(
      'admin.accounts.antigravity.quota.degradedErrors.antigravity_quota_transient'
    )
    expect(w.get('[data-testid="antigravity-bucket-b-zero"] .usage-bar').text()).toBe('G 5h|0')

    // Network/500 failure invalidates shared cache AND preserves existing bars on screen with error above.
    mocks.getUsage.mockRejectedValueOnce({ status: 500, message: 'boom' })
    await w.get('[data-testid="antigravity-query-quota"]').trigger('click')
    await flushPromises()
    expect(getCachedAccountUsage(77, 1, 'antigravity:77:2:1')).toBeNull()
    expect(w.find('[data-testid="antigravity-usage-error"]').exists()).toBe(true)
    expect(w.get('[data-testid="antigravity-bucket-b-zero"] .usage-bar').text()).toBe('G 5h|0')

    // Empty groups: [] returned during active refresh MUST preserve existing non-empty bars.
    mocks.getUsage.mockResolvedValueOnce({
      source: 'active',
      updated_at: '2026-12-22T00:10:00Z',
      five_hour: null,
      antigravity: { groups: [] }
    })
    await w.get('[data-testid="antigravity-query-quota"]').trigger('click')
    await flushPromises()
    expect(w.get('[data-testid="antigravity-bucket-b-zero"] .usage-bar').text()).toBe('G 5h|0')
    expect(w.find('[data-testid="antigravity-usage-empty"]').exists()).toBe(false)
    w.unmount()

    // When there was NO prior snapshot, empty groups: [] still renders antigravity-usage-empty.
    clearAccountUsageCache()
    mocks.getUsage.mockResolvedValueOnce({
      source: 'passive',
      updated_at: '2026-12-22T00:12:00Z',
      five_hour: null,
      antigravity: { groups: [] }
    })
    const wEmpty = mount(AccountUsageCell, {
      props: { account: agAccount({ id: 78 }) as any, manualRefreshToken: 0 },
      global: { stubs: barStub }
    })
    await flushPromises()
    expect(wEmpty.find('[data-testid="antigravity-usage-empty"]').exists()).toBe(true)
    wEmpty.unmount()
  })
})
