import { describe, expect, it, vi } from 'vitest'
import { defineComponent } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'

const { updateAccountMock, getByIdMock, checkMixedChannelRiskMock, showWarningMock, showErrorMock } = vi.hoisted(() => ({
  updateAccountMock: vi.fn(),
  getByIdMock: vi.fn(),
  checkMixedChannelRiskMock: vi.fn(),
  showWarningMock: vi.fn(),
  showErrorMock: vi.fn()
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({ showError: showErrorMock, showSuccess: vi.fn(), showInfo: vi.fn(), showWarning: showWarningMock })
}))
vi.mock('@/stores/auth', () => ({ useAuthStore: () => ({ isSimpleMode: true }) }))
vi.mock('@/api/admin', () => ({
  adminAPI: {
    accounts: {
      update: updateAccountMock,
      getById: getByIdMock,
      checkMixedChannelRisk: checkMixedChannelRiskMock,
      listClaudeCarpoolDevices: vi.fn().mockResolvedValue({ recorded_items: [], overflow_items: [] })
    },
    users: { list: vi.fn().mockResolvedValue({ items: [] }), getById: vi.fn().mockResolvedValue(null) },
    usage: { searchApiKeys: vi.fn().mockResolvedValue([]) }
  }
}))
vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return { ...actual, useI18n: () => ({ t: (key: string) => key }) }
})

import EditAccountModal from '../EditAccountModal.vue'

const BaseDialogStub = defineComponent({
  name: 'BaseDialog',
  props: { show: { type: Boolean, default: false } },
  template: '<div v-if="show"><slot /><slot name="footer" /></div>'
})

function account(overrides: Record<string, unknown> = {}) {
  return {
    id: 16, name: 'relay', notes: '', platform: 'anthropic', type: 'apikey',
    credentials: { api_key: 'sk-ant-test', base_url: 'https://direct.saiai.top' }, extra: {},
    proxy_id: null, concurrency: 1, priority: 1, rate_multiplier: 1, status: 'active', group_ids: [],
    expires_at: null, auto_pause_on_expired: false, ...overrides
  } as any
}

function mountModal(acc = account()) {
  return mount(EditAccountModal, {
    props: { show: true, account: acc, proxies: [], groups: [] },
    global: { stubs: { BaseDialog: BaseDialogStub, Select: true, Icon: true, ProxySelector: true, GroupSelector: true, ModelWhitelistSelector: true, CarpoolUserLabel: true } }
  })
}

async function submit(wrapper: ReturnType<typeof mountModal>) {
  await wrapper.get('form#edit-account-form').trigger('submit.prevent')
  await flushPromises()
}

describe('EditAccountModal deny lists', () => {
  it.each([
    ['anthropic apikey', account()],
    ['openai oauth', account({ id: 17, platform: 'openai', type: 'oauth', credentials: { access_token: 't' } })]
  ])('loads and round-trips the lists for %s', async (_name, acc) => {
    updateAccountMock.mockReset().mockResolvedValue({ ...acc, denied_user_ids: [], denied_api_keys: [] })
    checkMixedChannelRiskMock.mockReset().mockResolvedValue({ has_risk: false })
    getByIdMock.mockReset().mockResolvedValue({ ...acc, denied_user_ids: [4], denied_api_keys: [{ id: 2, user_id: 1, name: 'relay' }] })
    const wrapper = mountModal(acc)
    await flushPromises()
    expect(getByIdMock).toHaveBeenCalledWith(acc.id)
    expect(wrapper.find('[data-testid="account-deny-lists"]').exists()).toBe(true)
    const chips = wrapper.findAll('[data-testid="carpool-key-chip"]')
    expect(chips).toHaveLength(1)
    await chips[0].get('button').trigger('click')
    await submit(wrapper)
    const payload = updateAccountMock.mock.lastCall?.[1]
    expect(payload.denied_user_ids).toEqual([4])
    expect(payload.denied_api_key_ids).toEqual([])
    wrapper.unmount()
  })

  it('never submits the lists when they could not be loaded', async () => {
    updateAccountMock.mockReset().mockResolvedValue(account())
    checkMixedChannelRiskMock.mockReset().mockResolvedValue({ has_risk: false })
    getByIdMock.mockReset().mockResolvedValue(account()) // fields absent = unknown
    const wrapper = mountModal()
    await flushPromises()
    expect(wrapper.find('[data-testid="account-deny-lists-unknown"]').exists()).toBe(true)
    await submit(wrapper)
    const payload = updateAccountMock.mock.lastCall?.[1]
    expect(payload).not.toHaveProperty('denied_user_ids')
    expect(payload).not.toHaveProperty('denied_api_key_ids')
    wrapper.unmount()
  })

  it('does not submit while the lists are still loading', async () => {
    updateAccountMock.mockReset().mockResolvedValue(account())
    checkMixedChannelRiskMock.mockReset().mockResolvedValue({ has_risk: false })
    getByIdMock.mockReset().mockReturnValue(new Promise(() => {}))
    const wrapper = mountModal()
    await flushPromises()
    expect(wrapper.find('[data-testid="account-deny-lists-loading"]').exists()).toBe(true)
    await submit(wrapper)
    expect(updateAccountMock.mock.lastCall?.[1]).not.toHaveProperty('denied_user_ids')
    wrapper.unmount()
  })

  it('warns when the auth cache invalidation was incomplete and reports a failed save', async () => {
    checkMixedChannelRiskMock.mockReset().mockResolvedValue({ has_risk: false })
    getByIdMock.mockReset().mockResolvedValue({ ...account(), denied_user_ids: [], denied_api_keys: [] })
    updateAccountMock.mockReset().mockResolvedValue({ ...account(), denied_user_ids: [], denied_api_keys: [], cache_invalidation_incomplete: true })
    showWarningMock.mockReset()
    const wrapper = mountModal()
    await flushPromises()
    await submit(wrapper)
    expect(showWarningMock).toHaveBeenCalledWith('admin.accounts.denyLists.cacheInvalidationIncomplete', 10000)
    expect(wrapper.emitted('updated')?.[0]?.[0]).toMatchObject({ cache_invalidation_incomplete: true })

    updateAccountMock.mockReset().mockRejectedValue(new Error('boom'))
    await submit(wrapper)
    expect(wrapper.emitted('save-failed')?.[0]).toEqual([16])
    wrapper.unmount()
  })
})
