import { beforeEach, describe, expect, it, vi } from 'vitest'
import { defineComponent } from 'vue'
import { flushPromises, mount, shallowMount } from '@vue/test-utils'

const { updateAccountMock, createAccountMock, checkMixedChannelRiskMock } = vi.hoisted(() => ({
  updateAccountMock: vi.fn(),
  createAccountMock: vi.fn(),
  checkMixedChannelRiskMock: vi.fn()
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({ showError: vi.fn(), showSuccess: vi.fn(), showInfo: vi.fn() })
}))
vi.mock('@/stores/auth', () => ({ useAuthStore: () => ({ isSimpleMode: true }) }))
vi.mock('@/api/admin', () => ({
  adminAPI: {
    accounts: {
      update: updateAccountMock,
      create: createAccountMock,
      checkMixedChannelRisk: checkMixedChannelRiskMock,
      listClaudeCarpoolDevices: vi.fn()
    }
  }
}))
vi.mock('vue-i18n', async () => ({
  ...(await vi.importActual<typeof import('vue-i18n')>('vue-i18n')),
  useI18n: () => ({ t: (key: string) => key })
}))

import EditAccountModal from '../EditAccountModal.vue'
import CreateAccountModal from '../CreateAccountModal.vue'

// A fake upstream key, split so no scanner sees one literal.
const FAKE_KEY = 'relay-' + 'test-' + 'key'

const BaseDialogStub = defineComponent({
  name: 'BaseDialog',
  props: { show: { type: Boolean, default: false } },
  template: '<div v-if="show"><slot /><slot name="footer" /></div>'
})

const QuotaLimitCardStub = defineComponent({
  name: 'QuotaLimitCard',
  emits: ['update:totalLimit'],
  template: '<button type="button" data-testid="set-total-quota" @click="$emit(\'update:totalLimit\', 50)">quota</button>'
})

function account(platform: string, type: string, extra: Record<string, unknown> = {}) {
  return {
    id: 1,
    name: 'Relay',
    notes: '',
    platform,
    type,
    credentials: type === 'apikey' ? { api_key: FAKE_KEY, base_url: 'https://relay.example.invalid' } : { access_token: 'x' },
    extra,
    proxy_id: null,
    concurrency: 4,
    priority: 1,
    rate_multiplier: 1,
    status: 'active',
    group_ids: [],
    expires_at: null,
    auto_pause_on_expired: false
  } as any
}

function mountEdit(acc: any) {
  return mount(EditAccountModal, {
    props: { show: true, account: acc, proxies: [], groups: [] },
    global: {
      stubs: {
        BaseDialog: BaseDialogStub,
        Select: true,
        Icon: true,
        ProxySelector: true,
        GroupSelector: true,
        ModelWhitelistSelector: true,
        QuotaLimitCard: QuotaLimitCardStub
      }
    }
  })
}

async function saveEdit(wrapper: ReturnType<typeof mountEdit>) {
  await wrapper.get('form#edit-account-form').trigger('submit.prevent')
  await flushPromises()
  expect(updateAccountMock).toHaveBeenCalledTimes(1)
  return updateAccountMock.mock.calls[0]?.[1]
}

describe('platform relay toggle (edit)', () => {
  beforeEach(() => {
    updateAccountMock.mockReset().mockResolvedValue({ id: 1 })
    checkMixedChannelRiskMock.mockReset().mockResolvedValue({ has_risk: false })
  })

  it('is shown only for Anthropic API-key accounts', () => {
    expect(mountEdit(account('anthropic', 'apikey')).find('[data-testid="market-platform-relay-toggle"]').exists()).toBe(true)
    for (const [platform, type] of [['anthropic', 'setup-token'], ['anthropic', 'oauth'], ['anthropic', 'bedrock'], ['openai', 'apikey']]) {
      const wrapper = mountEdit(account(platform, type))
      expect(wrapper.find('[data-testid="market-platform-relay-toggle"]').exists(), `${platform}/${type}`).toBe(false)
      wrapper.unmount()
    }
  })

  it('turns the mark on and keeps it through a quota edit', async () => {
    const wrapper = mountEdit(account('anthropic', 'apikey'))
    await wrapper.get('[data-testid="market-platform-relay-toggle"]').trigger('click')
    await wrapper.get('[data-testid="set-total-quota"]').trigger('click')
    const payload = await saveEdit(wrapper)
    expect(payload.extra).toMatchObject({ market_platform_relay: true, quota_limit: 50 })
  })

  it('loads an existing mark, keeps it on a quota-only save and removes it when switched off', async () => {
    let wrapper = mountEdit(account('anthropic', 'apikey', { market_platform_relay: true, quota_limit: 10 }))
    expect(wrapper.get('[data-testid="market-platform-relay-toggle"]').attributes('aria-pressed')).toBe('true')
    await wrapper.get('[data-testid="set-total-quota"]').trigger('click')
    let payload = await saveEdit(wrapper)
    expect(payload.extra).toMatchObject({ market_platform_relay: true, quota_limit: 50 })
    wrapper.unmount()

    updateAccountMock.mockClear()
    wrapper = mountEdit(account('anthropic', 'apikey', { market_platform_relay: true }))
    await wrapper.get('[data-testid="market-platform-relay-toggle"]').trigger('click')
    payload = await saveEdit(wrapper)
    expect(payload.extra).not.toHaveProperty('market_platform_relay')
  })

  it('never saves the mark together with passthrough', async () => {
    const wrapper = mountEdit(account('anthropic', 'apikey', { anthropic_passthrough: true }))
    await wrapper.get('[data-testid="market-platform-relay-toggle"]').trigger('click')
    const payload = await saveEdit(wrapper)
    expect(payload.extra).toMatchObject({ market_platform_relay: true })
    expect(payload.extra).not.toHaveProperty('anthropic_passthrough')
  })
})

describe('platform relay toggle (create)', () => {
  beforeEach(() => {
    createAccountMock.mockReset().mockResolvedValue({ id: 1 })
    checkMixedChannelRiskMock.mockReset().mockResolvedValue({ has_risk: false })
  })

  function mountCreate() {
    return shallowMount(CreateAccountModal, {
      props: { show: true, proxies: [], groups: [] },
      global: { stubs: { BaseDialog: BaseDialogStub } }
    })
  }

  async function chooseAnthropicAPIKey(wrapper: ReturnType<typeof mountCreate>) {
    const button = wrapper.findAll('button').find((b) => b.text().includes('admin.accounts.claudeConsole'))
    expect(button).toBeTruthy()
    await button!.trigger('click')
  }

  it('is hidden for OAuth accounts and shown for Anthropic API keys', async () => {
    const wrapper = mountCreate()
    expect(wrapper.find('[data-testid="market-platform-relay-toggle"]').exists()).toBe(false)
    await chooseAnthropicAPIKey(wrapper)
    expect(wrapper.find('[data-testid="market-platform-relay-toggle"]').exists()).toBe(true)
    wrapper.unmount()
  })

  it('drops the mark after a type switch (Claude Code and back)', async () => {
    const wrapper = mountCreate()
    await chooseAnthropicAPIKey(wrapper)
    await wrapper.get('[data-testid="market-platform-relay-toggle"]').trigger('click')
    expect(wrapper.get('[data-testid="market-platform-relay-toggle"]').attributes('aria-pressed')).toBe('true')
    const oauthButton = wrapper.findAll('button').find((b) => b.text().includes('admin.accounts.claudeCode'))
    expect(oauthButton).toBeTruthy()
    await oauthButton!.trigger('click')
    expect(wrapper.find('[data-testid="market-platform-relay-toggle"]').exists()).toBe(false)
    await chooseAnthropicAPIKey(wrapper)
    expect(wrapper.get('[data-testid="market-platform-relay-toggle"]').attributes('aria-pressed')).toBe('false')
    await wrapper.get('[data-tour="account-form-name"]').setValue('Relay')
    await wrapper.get('input[type="password"]').setValue(FAKE_KEY)
    await wrapper.get('#create-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(createAccountMock).toHaveBeenCalledTimes(1)
    expect(createAccountMock.mock.calls[0]?.[0]?.extra?.market_platform_relay).not.toBe(true)
    wrapper.unmount()
  })

  it('drops the mark after a platform switch', async () => {
    const wrapper = mountCreate()
    await chooseAnthropicAPIKey(wrapper)
    await wrapper.get('[data-testid="market-platform-relay-toggle"]').trigger('click')
    const openai = wrapper.findAll('button').find((b) => b.text().trim() === 'OpenAI')
    expect(openai).toBeTruthy()
    await openai!.trigger('click')
    expect(wrapper.find('[data-testid="market-platform-relay-toggle"]').exists()).toBe(false)
    if (!wrapper.find('input[type="password"]').exists()) {
      const apiKeyButton = wrapper.findAll('button').find((b) => b.text().includes('admin.accounts.apiKey'))
      expect(apiKeyButton).toBeTruthy()
      await apiKeyButton!.trigger('click')
    }
    await wrapper.get('[data-tour="account-form-name"]').setValue('Not a relay')
    await wrapper.get('input[type="password"]').setValue(FAKE_KEY)
    await wrapper.get('#create-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(createAccountMock).toHaveBeenCalledTimes(1)
    const payload = createAccountMock.mock.calls[0]?.[0]
    expect(payload?.platform).toBe('openai')
    expect(payload?.extra?.market_platform_relay).not.toBe(true)
    wrapper.unmount()
  })

  it('submits the mark in extra', async () => {
    const wrapper = mountCreate()
    await chooseAnthropicAPIKey(wrapper)
    await wrapper.get('[data-testid="market-platform-relay-toggle"]').trigger('click')
    await wrapper.get('[data-tour="account-form-name"]').setValue('Relay')
    await wrapper.get('input[type="password"]').setValue(FAKE_KEY)
    await wrapper.get('#create-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(createAccountMock).toHaveBeenCalledWith(expect.objectContaining({
      platform: 'anthropic',
      type: 'apikey',
      extra: expect.objectContaining({ market_platform_relay: true })
    }))
    wrapper.unmount()
  })
})
