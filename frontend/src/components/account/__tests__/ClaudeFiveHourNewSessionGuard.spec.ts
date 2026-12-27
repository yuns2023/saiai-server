import { beforeEach, describe, expect, it, vi } from 'vitest'
import { defineComponent, ref } from 'vue'
import { flushPromises, mount, shallowMount } from '@vue/test-utils'

const { createAccountMock, updateAccountMock, bulkUpdateMock, showErrorMock } = vi.hoisted(() => ({
  createAccountMock: vi.fn(),
  updateAccountMock: vi.fn(),
  bulkUpdateMock: vi.fn(),
  showErrorMock: vi.fn()
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showError: showErrorMock,
    showSuccess: vi.fn(),
    showInfo: vi.fn(),
    showWarning: vi.fn()
  })
}))

vi.mock('@/stores/auth', () => ({
  useAuthStore: () => ({ isSimpleMode: true })
}))

vi.mock('@/api/admin', () => ({
  adminAPI: {
    accounts: {
      create: createAccountMock,
      update: updateAccountMock,
      bulkUpdate: bulkUpdateMock,
      exchangeCode: vi.fn().mockResolvedValue({ access_token: 'oauth-token' }),
      listClaudeCarpoolDevices: vi.fn().mockResolvedValue(null)
    }
  }
}))

vi.mock('@/composables/useAccountOAuth', () => ({
  useAccountOAuth: () => ({
    authUrl: ref(''),
    sessionId: ref('session-1'),
    loading: ref(false),
    error: ref(''),
    resetState: vi.fn(),
    generateAuthUrl: vi.fn(),
    buildExtraInfo: () => ({})
  })
}))

vi.mock('vue-i18n', async () => ({
  ...(await vi.importActual<typeof import('vue-i18n')>('vue-i18n')),
  useI18n: () => ({ t: (key: string) => key })
}))

import CreateAccountModal from '../CreateAccountModal.vue'
import EditAccountModal from '../EditAccountModal.vue'
import BulkEditAccountModal from '../BulkEditAccountModal.vue'

const BaseDialogStub = defineComponent({
  name: 'BaseDialog',
  props: ['show'],
  template: '<div v-if="show"><slot /><slot name="footer" /></div>'
})

const guardToggle = '[data-testid="claude-5h-new-session-guard-toggle"]'
const guardThreshold = '[data-testid="claude-5h-new-session-guard-threshold"]'
const bulkCheckbox = '[data-testid="bulk-edit-5h-new-session-guard-checkbox"]'
const bulkToggle = '[data-testid="bulk-edit-5h-new-session-guard-toggle"]'
const bulkThreshold = '[data-testid="bulk-edit-5h-new-session-guard-threshold"]'

function buildClaudeOAuthAccount(overrides: Record<string, unknown> = {}) {
  return {
    id: 42,
    name: 'Claude OAuth',
    notes: '',
    platform: 'anthropic',
    type: 'oauth',
    credentials: { access_token: 'tok' },
    extra: { claude_oauth_mode: 'carpool' },
    proxy_id: null,
    concurrency: 5,
    priority: 1,
    rate_multiplier: 1,
    status: 'active',
    group_ids: [],
    expires_at: null,
    auto_pause_on_expired: true,
    ...overrides
  } as any
}

function mountCreate() {
  return shallowMount(CreateAccountModal, {
    props: { show: true, proxies: [], groups: [] },
    global: {
      stubs: {
        BaseDialog: BaseDialogStub,
        OAuthAuthorizationFlow: defineComponent({
          name: 'OAuthAuthorizationFlow',
          data: () => ({ authCode: 'code-123', oauthState: 'state-123', inputMethod: 'manual' }),
          methods: { reset() {} },
          template: '<div />'
        })
      }
    }
  })
}

function mountEdit(account = buildClaudeOAuthAccount()) {
  return mount(EditAccountModal, {
    props: { show: true, account, proxies: [], groups: [] },
    global: {
      stubs: {
        BaseDialog: BaseDialogStub,
        ProxySelector: true,
        GroupSelector: true,
        ModelWhitelistSelector: true,
        AccountQuotaControl: true,
        AccountEditDenyLists: true
      }
    }
  })
}

function mountBulk(props: Record<string, unknown> = {}) {
  return mount(BulkEditAccountModal, {
    props: {
      show: true,
      accountIds: [1, 2],
      selectedPlatforms: ['anthropic'],
      selectedTypes: ['oauth', 'setup-token'],
      proxies: [],
      groups: [],
      ...props
    },
    global: {
      stubs: {
        BaseDialog: BaseDialogStub,
        ProxySelector: true,
        GroupSelector: true,
        ModelWhitelistSelector: true
      }
    }
  })
}

describe('Claude 5h new-session admission guard UI', () => {
  beforeEach(() => {
    createAccountMock.mockReset().mockResolvedValue({ id: 1 })
    updateAccountMock.mockReset().mockResolvedValue({ id: 42 })
    bulkUpdateMock.mockReset().mockResolvedValue({ success: 2, failed: 0 })
    showErrorMock.mockReset()
  })

  it('CreateAccountModal defaults ON at 80, remembers threshold when toggled off, and resets on close', async () => {
    const wrapper = mountCreate()
    expect(wrapper.get(guardToggle).attributes('aria-checked')).toBe('true')
    expect((wrapper.get(guardThreshold).element as HTMLInputElement).value).toBe('80')

    await wrapper.get(guardThreshold).setValue('72.5')
    await wrapper.get(guardToggle).trigger('click')
    expect(wrapper.get(guardToggle).attributes('aria-checked')).toBe('false')
    expect((wrapper.get(guardThreshold).element as HTMLInputElement).disabled).toBe(true)
    expect((wrapper.get(guardThreshold).element as HTMLInputElement).value).toBe('72.5')

    await wrapper.get(guardToggle).trigger('click')
    expect(wrapper.get(guardToggle).attributes('aria-checked')).toBe('true')
    expect((wrapper.get(guardThreshold).element as HTMLInputElement).value).toBe('72.5')

    // Invalid threshold blocks step transition when enabled
    await wrapper.get('[data-tour="account-form-name"]').setValue('Test Claude')
    await wrapper.get(guardThreshold).setValue('150')
    await wrapper.get('#create-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(showErrorMock).toHaveBeenCalledWith('admin.accounts.quotaControl.fiveHourNewSessionGuard.invalidThreshold')

    // Reset on close/reopen
    await wrapper.setProps({ show: false })
    await flushPromises()
    await wrapper.setProps({ show: true })
    await flushPromises()
    expect(wrapper.get(guardToggle).attributes('aria-checked')).toBe('true')
    expect((wrapper.get(guardThreshold).element as HTMLInputElement).value).toBe('80')
    wrapper.unmount()
  })

  it('CreateAccountModal submits explicit false and remembered threshold', async () => {
    const wrapper = mountCreate()
    await wrapper.get('[data-tour="account-form-name"]').setValue('Test Claude Off')
    await wrapper.get(guardThreshold).setValue('65')
    await wrapper.get(guardToggle).trigger('click')
    await wrapper.get('#create-account-form').trigger('submit.prevent')
    await flushPromises()

    const exchangeBtn = wrapper.findAll('button').find((b) => b.text().includes('admin.accounts.oauth.completeAuth'))
    expect(exchangeBtn).toBeTruthy()
    await exchangeBtn!.trigger('click')
    await flushPromises()

    expect(createAccountMock).toHaveBeenCalledTimes(1)
    const payload = createAccountMock.mock.calls[0][0]
    expect(payload.extra.claude_oauth_5h_new_session_guard_enabled).toBe(false)
    expect(payload.extra.claude_oauth_5h_new_session_guard_threshold_percent).toBe(65)
    wrapper.unmount()
  })

  it('EditAccountModal loads defaults/overrides and explicitly writes false on save', async () => {
    const wrapper = mountEdit(buildClaudeOAuthAccount({
      claude_oauth_5h_new_session_guard_enabled: true,
      claude_oauth_5h_new_session_guard_threshold_percent: 85,
      extra: { claude_oauth_mode: 'carpool' }
    }))
    await flushPromises()

    expect(wrapper.get(guardToggle).attributes('aria-checked')).toBe('true')
    expect((wrapper.get(guardThreshold).element as HTMLInputElement).value).toBe('85')

    // Invalid threshold blocks save when enabled
    await wrapper.get(guardThreshold).setValue('0')
    await wrapper.get('#edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(updateAccountMock).not.toHaveBeenCalled()
    expect(showErrorMock).toHaveBeenCalledWith('admin.accounts.quotaControl.fiveHourNewSessionGuard.invalidThreshold')

    // Restore valid threshold, turn OFF, save -> must explicitly send false (never delete key)
    await wrapper.get(guardThreshold).setValue('90')
    await wrapper.get(guardToggle).trigger('click')
    await wrapper.get('#edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    const payload = updateAccountMock.mock.calls[0][1]
    expect(payload.extra.claude_oauth_5h_new_session_guard_enabled).toBe(false)
    expect(payload.extra.claude_oauth_5h_new_session_guard_threshold_percent).toBe(90)
    wrapper.unmount()
  })

  it('EditAccountModal falls back to true / 80 when unset and reads account.extra', async () => {
    const wDefault = mountEdit(buildClaudeOAuthAccount({ extra: { claude_oauth_mode: 'carpool' } }))
    await flushPromises()
    expect(wDefault.get(guardToggle).attributes('aria-checked')).toBe('true')
    expect((wDefault.get(guardThreshold).element as HTMLInputElement).value).toBe('80')
    wDefault.unmount()

    const wExtra = mountEdit(buildClaudeOAuthAccount({
      extra: {
        claude_oauth_mode: 'carpool',
        claude_oauth_5h_new_session_guard_enabled: false,
        claude_oauth_5h_new_session_guard_threshold_percent: 62
      }
    }))
    await flushPromises()
    expect(wExtra.get(guardToggle).attributes('aria-checked')).toBe('false')
    expect((wExtra.get(guardThreshold).element as HTMLInputElement).value).toBe('62')
    wExtra.unmount()
  })

  it('BulkEditAccountModal hides guard for non-Claude batches, validates, and sends only when checked', async () => {
    const wOpenAI = mountBulk({ selectedPlatforms: ['openai'], selectedTypes: ['oauth'] })
    expect(wOpenAI.find(bulkCheckbox).exists()).toBe(false)
    wOpenAI.unmount()

    const wrapper = mountBulk()
    expect(wrapper.find(bulkCheckbox).exists()).toBe(true)

    // Unchecked: submitting concurrency must NOT send guard keys
    await wrapper.get('#bulk-edit-concurrency-enabled').setValue(true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(bulkUpdateMock).toHaveBeenCalledTimes(1)
    expect(bulkUpdateMock.mock.calls[0][1].extra).toBeUndefined()

    // Checked with invalid threshold when enabled -> blocked
    bulkUpdateMock.mockClear()
    await wrapper.get(bulkCheckbox).setValue(true)
    await wrapper.get(bulkThreshold).setValue('105')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(bulkUpdateMock).not.toHaveBeenCalled()
    expect(showErrorMock).toHaveBeenCalledWith('admin.accounts.quotaControl.fiveHourNewSessionGuard.invalidThreshold')

    // Valid custom threshold and disabled switch -> sends explicit false + threshold
    await wrapper.get(bulkThreshold).setValue('75')
    await wrapper.get(bulkToggle).trigger('click')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(bulkUpdateMock).toHaveBeenCalledTimes(1)
    expect(bulkUpdateMock.mock.calls[0][1].extra).toMatchObject({
      claude_oauth_5h_new_session_guard_enabled: false,
      claude_oauth_5h_new_session_guard_threshold_percent: 75
    })
    wrapper.unmount()
  })
})
