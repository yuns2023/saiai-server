import { beforeEach, describe, expect, it, vi } from 'vitest'
import { defineComponent } from 'vue'
import { flushPromises, mount, shallowMount } from '@vue/test-utils'

const api = vi.hoisted(() => ({
  create: vi.fn(),
  update: vi.fn(),
  exchangeCode: vi.fn(),
  checkMixedChannelRisk: vi.fn(),
  listClaudeCarpoolDevices: vi.fn()
}))
const store = vi.hoisted(() => ({ showError: vi.fn(), showSuccess: vi.fn(), showInfo: vi.fn(), showWarning: vi.fn() }))
vi.mock('@/stores/app', () => ({ useAppStore: () => store }))
vi.mock('@/stores/auth', () => ({ useAuthStore: () => ({ isSimpleMode: false }) }))
vi.mock('@/api/admin', () => ({ adminAPI: { accounts: api } }))
vi.mock('vue-i18n', async () => ({
  ...await vi.importActual<typeof import('vue-i18n')>('vue-i18n'),
  useI18n: () => ({ t: (key: string, params?: Record<string, unknown>) => (params ? `${key}:${JSON.stringify(params)}` : key) })
}))

import CreateAccountModal from '../CreateAccountModal.vue'
import EditAccountModal from '../EditAccountModal.vue'
import OAuthAuthorizationFlow from '../OAuthAuthorizationFlow.vue'
import GroupSelector from '@/components/common/GroupSelector.vue'
import HostedOwnerPromptDialog from '@/components/admin/account/HostedOwnerPromptDialog.vue'
import ConfirmDialog from '@/components/common/ConfirmDialog.vue'

const groups = [
  { id: 2, name: 'amanda 的托管组', platform: 'anthropic', hosted_owner_user_id: 7, hosted_owner_email: 'amanda@example.com', hosted_owner_loaded: true },
  { id: 3, name: 'Claude 默认', platform: 'anthropic', hosted_owner_user_id: null, hosted_owner_email: null, hosted_owner_loaded: true },
  { id: 4, name: 'bob 的托管组', platform: 'anthropic', hosted_owner_user_id: 9, hosted_owner_email: 'bob@example.com', hosted_owner_loaded: true }
] as any[]

const deferred = <T>() => {
  let resolve!: (value: T) => void
  const promise = new Promise<T>((r) => { resolve = r })
  return { promise, resolve }
}
const offer = { groupId: 2, groupName: 'amanda 的托管组', ownerUserId: 7, ownerEmail: 'amanda@example.com' }

const BaseDialogStub = defineComponent({ props: ['show'], template: '<div v-if="show"><slot /><slot name="footer" /></div>' })
const FlowStub = defineComponent({ name: 'OAuthAuthorizationFlow', methods: { reset() {} }, template: '<div />' })

function mountCreate(groupList: any[] = groups, groupsLoaded = true) {
  return shallowMount(CreateAccountModal, {
    props: { show: true, proxies: [], groups: groupList, groupsLoaded },
    global: { stubs: { OAuthAuthorizationFlow: FlowStub, BaseDialog: BaseDialogStub } }
  })
}
type Wrapper = ReturnType<typeof mountCreate>
const prompt = (w: Wrapper) => w.getComponent(HostedOwnerPromptDialog)

// Step 1 with the given groups; resolves once the pre-save question is up (or not needed).
async function submitStep1(w: Wrapper, groupIds: number[]) {
  w.getComponent(GroupSelector).vm.$emit('update:modelValue', groupIds)
  await w.get('[data-tour="account-form-name"]').setValue('Hosted account')
  await w.get('#create-account-form').trigger('submit.prevent')
  await flushPromises()
}
async function answer(w: Wrapper, choice: 'assign' | 'bind_only' | 'cancel') {
  prompt(w).vm.$emit('choose', choice)
  await flushPromises()
}
async function importSetupToken(w: Wrapper) {
  w.getComponent(OAuthAuthorizationFlow).vm.$emit('import-claude-setup-token', 'sk-ant-test-placeholder')
  await flushPromises()
}

beforeEach(() => {
  vi.clearAllMocks()
  api.checkMixedChannelRisk.mockResolvedValue({ has_risk: false })
  api.create.mockImplementation(async (payload: { name: string }) => ({ id: 41, name: payload.name }))
})

describe('CreateAccountModal hosted group owner', () => {
  it('asks before saving and hands the created account to the owner step', async () => {
    const w = mountCreate()
    await submitStep1(w, [3, 2])
    expect(prompt(w).props('question')).toEqual({ kind: 'offer', ...offer })
    expect(api.create).not.toHaveBeenCalled()
    await answer(w, 'assign')
    await importSetupToken(w)
    expect(api.create).toHaveBeenCalledTimes(1)
    expect(api.create.mock.calls[0][0].group_ids).toEqual([3, 2])
    expect(w.emitted('created')).toHaveLength(1)
    expect(w.emitted('owner-assign')).toEqual([[{ ...offer, accounts: [{ id: 41, name: 'Hosted account' }] }]])
  })

  it('"only bind" saves without the owner step; going back saves nothing', async () => {
    const w = mountCreate()
    await submitStep1(w, [2])
    await answer(w, 'bind_only')
    await importSetupToken(w)
    expect(api.create).toHaveBeenCalledTimes(1)
    expect(w.emitted('owner-assign')).toBeUndefined()

    const back = mountCreate()
    await submitStep1(back, [2])
    await answer(back, 'cancel')
    expect(back.findComponent(OAuthAuthorizationFlow).exists()).toBe(false)
    expect(api.create).toHaveBeenCalledTimes(1)
  })

  it('only warns for two owners and never offers the owner step', async () => {
    const w = mountCreate()
    await submitStep1(w, [2, 4])
    expect(prompt(w).props('question')).toMatchObject({ kind: 'warn_multiple' })
    await answer(w, 'bind_only')
    await importSetupToken(w)
    expect(api.create).toHaveBeenCalledTimes(1)
    expect(w.emitted('owner-assign')).toBeUndefined()
  })

  it('does not ask without a hosted group', async () => {
    const w = mountCreate()
    await submitStep1(w, [3])
    expect(prompt(w).props('question')).toBeNull()
    await importSetupToken(w)
    expect(api.create).toHaveBeenCalledTimes(1)
    expect(w.emitted('owner-assign')).toBeUndefined()
  })

  it('judges an empty selection on the default group the server will bind', async () => {
    const withDefault = [...groups, { id: 8, name: 'anthropic-default', platform: 'anthropic', hosted_owner_user_id: 7, hosted_owner_email: 'amanda@example.com', hosted_owner_loaded: true }]
    const w = mountCreate(withDefault)
    await submitStep1(w, [])
    expect(prompt(w).props('question')).toMatchObject({ kind: 'offer', groupId: 8 })
    await answer(w, 'assign')
    await importSetupToken(w)
    expect(api.create.mock.calls[0][0].group_ids).toEqual([])
    expect(w.emitted('owner-assign')?.[0]?.[0]).toMatchObject({ groupId: 8, accounts: [{ id: 41 }] })
  })

  it('an empty selection while the group list is not loaded only warns (default group unknown)', async () => {
    const w = mountCreate([], false)
    await submitStep1(w, [])
    expect(prompt(w).props('question')).toEqual({ kind: 'warn_not_loaded', groupIds: [] })
    await answer(w, 'bind_only')
    await importSetupToken(w)
    expect(api.create).toHaveBeenCalledTimes(1)
    expect(w.emitted('owner-assign')).toBeUndefined()

    // Loaded, and no default group: nothing is bound, nothing to ask.
    const loaded = mountCreate(groups, true)
    await submitStep1(loaded, [])
    expect(prompt(loaded).props('question')).toBeNull()
  })

  it('a save waiting on its channel check keeps "only bind" when a later save chooses "set as owner"', async () => {
    const checkA = deferred<{ has_risk: boolean }>()
    api.checkMixedChannelRisk
      .mockResolvedValueOnce({ has_risk: false }) // A, step 1
      .mockImplementationOnce(() => checkA.promise) // A, before its create: pending
      .mockResolvedValue({ has_risk: false }) // B
    let next = 40
    api.create.mockImplementation(async (payload: { name: string }) => ({ id: ++next, name: payload.name }))
    const w = mountCreate()
    // A: same hosted group, "only bind"; its create waits on the channel check.
    await submitStep1(w, [2])
    await answer(w, 'bind_only')
    await importSetupToken(w)
    expect(api.create).not.toHaveBeenCalled()
    // B: back to step 1, same group, "set as owner"; B is created first.
    ;(w.vm as unknown as { goBackToBasicInfo: () => void }).goBackToBasicInfo()
    await flushPromises()
    await submitStep1(w, [2])
    await answer(w, 'assign')
    await importSetupToken(w)
    expect(api.create).toHaveBeenCalledTimes(1)
    expect(w.emitted('owner-assign')).toEqual([[{ ...offer, accounts: [{ id: 41, name: 'Hosted account' }] }]])
    // A's check resolves: A is created, and never handed to B's owner step.
    checkA.resolve({ has_risk: false })
    await flushPromises()
    expect(api.create).toHaveBeenCalledTimes(2)
    expect(w.emitted('owner-assign')).toHaveLength(1)
  })

  it('groups changed while the step-1 channel check is pending: the old check never advances, the new groups are judged', async () => {
    const check = deferred<{ has_risk: boolean }>()
    api.checkMixedChannelRisk.mockImplementationOnce(() => check.promise)
    const w = mountCreate()
    // Judged on an ordinary group: nothing to ask; the channel check is pending.
    await submitStep1(w, [3])
    expect(prompt(w).props('question')).toBeNull()
    expect(api.checkMixedChannelRisk.mock.calls[0][0].group_ids).toEqual([3])
    // Meanwhile the admin picks amanda's hosted group (the 12-01 case).
    w.getComponent(GroupSelector).vm.$emit('update:modelValue', [2])
    await flushPromises()
    check.resolve({ has_risk: false })
    await flushPromises()
    expect(w.findComponent(OAuthAuthorizationFlow).exists()).toBe(false)
    expect(store.showInfo).toHaveBeenCalledWith('admin.accounts.hostedOwner.groupsChanged')
    expect(api.create).not.toHaveBeenCalled()
    // Submitting again judges the new groups.
    await w.get('#create-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(prompt(w).props('question')).toEqual({ kind: 'offer', ...offer })
  })

  it('a stale channel check with risk is dropped unseen and confirms nothing for the next submit', async () => {
    const check = deferred<{ has_risk: boolean }>()
    api.checkMixedChannelRisk.mockImplementationOnce(() => check.promise)
    const w = mountCreate()
    const riskDialog = () => w.getComponent(ConfirmDialog)
    await submitStep1(w, [3])
    w.getComponent(GroupSelector).vm.$emit('update:modelValue', [2])
    await flushPromises()
    check.resolve({ has_risk: true })
    await flushPromises()
    // The G1 risk is never shown for the G2 form, and nothing advances.
    expect(riskDialog().props('show')).toBe(false)
    expect(w.findComponent(OAuthAuthorizationFlow).exists()).toBe(false)
    // Submitting again: the new groups are judged and checked again (no carried-over confirmation).
    await w.get('#create-account-form').trigger('submit.prevent')
    await flushPromises()
    await answer(w, 'assign')
    expect(api.checkMixedChannelRisk).toHaveBeenCalledTimes(2)
    expect(api.checkMixedChannelRisk.mock.calls[1][0].group_ids).toEqual([2])
    await importSetupToken(w)
    expect(api.create).toHaveBeenCalledTimes(1)
    expect(api.create.mock.calls[0][0].group_ids).toEqual([2])
    expect(api.create.mock.calls[0][0]).not.toHaveProperty('confirm_mixed_channel_risk')
  })

  it('accepting a risk shown for groups that changed since confirms nothing', async () => {
    api.checkMixedChannelRisk.mockResolvedValueOnce({ has_risk: true })
    const w = mountCreate()
    const riskDialog = () => w.getComponent(ConfirmDialog)
    await submitStep1(w, [3])
    expect(riskDialog().props('show')).toBe(true)
    // The admin changes the groups behind the risk dialog, then accepts it.
    w.getComponent(GroupSelector).vm.$emit('update:modelValue', [2])
    await flushPromises()
    riskDialog().vm.$emit('confirm')
    await flushPromises()
    expect(w.findComponent(OAuthAuthorizationFlow).exists()).toBe(false)
    expect(store.showInfo).toHaveBeenCalledWith('admin.accounts.hostedOwner.groupsChanged')
    // The next submit checks again.
    await w.get('#create-account-form').trigger('submit.prevent')
    await flushPromises()
    await answer(w, 'bind_only')
    expect(api.checkMixedChannelRisk).toHaveBeenCalledTimes(2)
  })

  it('a batch keeps the confirmed platform and type when the form switches platform during the exchange', async () => {
    const firstExchange = deferred<Record<string, unknown>>()
    const token = { access_token: 'sk-ant-test-placeholder', refresh_token: 'sk-ant-test-placeholder', expires_at: 2000000000 }
    api.exchangeCode.mockImplementationOnce(() => firstExchange.promise).mockResolvedValue(token)
    let next = 70
    api.create.mockImplementation(async (payload: { name: string }) => ({ id: ++next, name: payload.name }))
    const w = mountCreate()
    await submitStep1(w, [])
    expect(prompt(w).props('question')).toBeNull()
    w.getComponent(OAuthAuthorizationFlow).vm.$emit('cookie-auth', 'k1\nk2')
    await flushPromises()
    // Back to step 1 during the exchange; the platform switches to OpenAI.
    ;(w.vm as unknown as { goBackToBasicInfo: () => void }).goBackToBasicInfo()
    await flushPromises()
    ;(w.vm as unknown as { form: { platform: string } }).form.platform = 'openai'
    await flushPromises()
    firstExchange.resolve(token)
    await flushPromises()
    expect(api.create).toHaveBeenCalledTimes(2)
    for (const call of api.create.mock.calls) {
      expect(call[0]).toMatchObject({ platform: 'anthropic', type: 'oauth', group_ids: [] })
    }
    expect(api.exchangeCode.mock.calls.map((c) => c[0])).toEqual(['/admin/accounts/cookie-auth', '/admin/accounts/cookie-auth'])
  })

  it('a batch keeps its own groups and choice after "返回" changes the form', async () => {
    api.exchangeCode.mockResolvedValue({ access_token: 'sk-ant-test-placeholder', refresh_token: 'sk-ant-test-placeholder', expires_at: 2000000000 })
    const first = deferred<{ id: number; name: string }>()
    api.create
      .mockImplementationOnce(() => first.promise)
      .mockImplementationOnce(async (payload: { name: string }) => ({ id: 62, name: payload.name }))
    const w = mountCreate()
    await submitStep1(w, [2])
    await answer(w, 'assign')
    w.getComponent(OAuthAuthorizationFlow).vm.$emit('cookie-auth', 'k1\nk2')
    await flushPromises()
    // Back to step 1 mid-batch, and the groups change to an ordinary one.
    ;(w.vm as unknown as { goBackToBasicInfo: () => void }).goBackToBasicInfo()
    await flushPromises()
    w.getComponent(GroupSelector).vm.$emit('update:modelValue', [3])
    await flushPromises()
    first.resolve({ id: 61, name: 'Hosted account #1' })
    await flushPromises()
    expect(api.create).toHaveBeenCalledTimes(2)
    expect(api.create.mock.calls.map((c) => c[0].group_ids)).toEqual([[2], [2]])
    expect(w.emitted('owner-assign')).toEqual([[{
      ...offer,
      accounts: [{ id: 61, name: 'Hosted account #1' }, { id: 62, name: 'Hosted account #2' }]
    }]])
  })

  it('a create in flight keeps its own choice when the dialog is closed and reopened', async () => {
    const pending = deferred<{ id: number; name: string }>()
    api.create.mockImplementationOnce(() => pending.promise)
    const w = mountCreate()
    await submitStep1(w, [2])
    await answer(w, 'assign')
    await importSetupToken(w)
    await w.setProps({ show: false })
    await w.setProps({ show: true })
    // The reopened form chooses "only bind" for its own account.
    await submitStep1(w, [2])
    await answer(w, 'bind_only')
    await importSetupToken(w)
    expect(w.emitted('owner-assign')).toBeUndefined()
    pending.resolve({ id: 77, name: 'Hosted account' })
    await flushPromises()
    expect(w.emitted('owner-assign')).toEqual([[{ ...offer, accounts: [{ id: 77, name: 'Hosted account' }] }]])
  })

  it('batch create: hands over only the accounts actually created, once, and never replays creation', async () => {
    api.exchangeCode.mockResolvedValue({ access_token: 'sk-ant-test-placeholder', refresh_token: 'sk-ant-test-placeholder', expires_at: 2000000000 })
    let next = 50
    api.create.mockImplementation(async (payload: { name: string }) => {
      next += 1
      if (next === 52) throw { status: 500, message: 'boom' }
      return { id: next, name: payload.name }
    })
    const w = mountCreate()
    await submitStep1(w, [2])
    await answer(w, 'assign')
    w.getComponent(OAuthAuthorizationFlow).vm.$emit('cookie-auth', 'k1\nk2\nk3')
    await flushPromises()
    expect(api.create).toHaveBeenCalledTimes(3)
    expect(w.emitted('owner-assign')).toEqual([[{
      ...offer,
      accounts: [{ id: 51, name: 'Hosted account #1' }, { id: 53, name: 'Hosted account #3' }]
    }]])

    // The admin retries the failed key: only the new account is handed over.
    w.getComponent(OAuthAuthorizationFlow).vm.$emit('cookie-auth', 'k2')
    await flushPromises()
    expect(api.create).toHaveBeenCalledTimes(4)
    expect(w.emitted('owner-assign')?.[1]).toEqual([{ ...offer, accounts: [{ id: 54, name: 'Hosted account' }] }])
  })
})

const account = (overrides: Record<string, unknown> = {}) => ({
  id: 12, name: 'acc', notes: '', platform: 'anthropic', type: 'apikey',
  credentials: { api_key: 'sk-ant-test', base_url: 'https://api.anthropic.com' }, extra: {},
  proxy_id: null, concurrency: 1, priority: 1, rate_multiplier: 1, status: 'active',
  group_ids: [3], owner_user_id: null, owner_email: null, expires_at: null, auto_pause_on_expired: false,
  ...overrides
}) as any

function mountEdit(acc = account()) {
  return mount(EditAccountModal, {
    props: { show: true, account: acc, proxies: [], groups },
    global: {
      stubs: {
        BaseDialog: BaseDialogStub, Select: true, Icon: true, ProxySelector: true, GroupSelector: true,
        ModelWhitelistSelector: true, HostedOwnerPromptDialog: true
      }
    }
  })
}
type EditWrapper = ReturnType<typeof mountEdit>
async function save(w: EditWrapper, groupIds?: number[]) {
  if (groupIds) w.getComponent(GroupSelector).vm.$emit('update:modelValue', groupIds)
  await w.get('form#edit-account-form').trigger('submit.prevent')
  await flushPromises()
}

describe('EditAccountModal hosted group owner', () => {
  beforeEach(() => {
    api.update.mockImplementation(async (id: number, payload: { name: string }) => ({ ...account(), id, name: payload.name }))
  })

  it('never asks when the bindings are unchanged', async () => {
    const w = mountEdit(account({ group_ids: [3, 2] }))
    await save(w)
    expect(w.getComponent(HostedOwnerPromptDialog).props('question')).toBeNull()
    expect(api.update).toHaveBeenCalledTimes(1)
    expect(w.emitted('owner-assign')).toBeUndefined()
  })

  it('asks when a hosted group is added, and hands the saved account to the owner step', async () => {
    const w = mountEdit()
    await save(w, [3, 2])
    expect(w.getComponent(HostedOwnerPromptDialog).props('question')).toEqual({ kind: 'offer', ...offer })
    expect(api.update).not.toHaveBeenCalled()
    w.getComponent(HostedOwnerPromptDialog).vm.$emit('choose', 'assign')
    await flushPromises()
    expect(api.update).toHaveBeenCalledTimes(1)
    expect(api.update.mock.calls[0][1].group_ids).toEqual([3, 2])
    expect(w.emitted('updated')).toHaveLength(1)
    expect(w.emitted('owner-assign')).toEqual([[{ ...offer, accounts: [{ id: 12, name: 'acc' }] }]])
  })

  it('only warns when another user owns the account, and keeps the owner', async () => {
    const w = mountEdit(account({ owner_user_id: 9, owner_email: 'bob@example.com' }))
    await save(w, [2])
    expect(w.getComponent(HostedOwnerPromptDialog).props('question')).toMatchObject({ kind: 'warn_other_owner', currentOwnerUserId: 9 })
    w.getComponent(HostedOwnerPromptDialog).vm.$emit('choose', 'bind_only')
    await flushPromises()
    expect(api.update).toHaveBeenCalledTimes(1)
    expect(w.emitted('owner-assign')).toBeUndefined()

    const back = mountEdit(account({ owner_user_id: 9, owner_email: 'bob@example.com' }))
    await save(back, [2])
    back.getComponent(HostedOwnerPromptDialog).vm.$emit('choose', 'cancel')
    await flushPromises()
    expect(api.update).toHaveBeenCalledTimes(1)
  })

  it('each save carries its own choice: a slow "only bind" save is never set by a later "set as owner"', async () => {
    const slow = deferred<any>()
    api.update.mockImplementationOnce(() => slow.promise)
    const w = mountEdit(account({ id: 12 }))
    await save(w, [3, 2])
    w.getComponent(HostedOwnerPromptDialog).vm.$emit('choose', 'bind_only')
    await flushPromises()
    await w.setProps({ account: account({ id: 13, name: 'other' }) })
    await save(w, [3, 2])
    w.getComponent(HostedOwnerPromptDialog).vm.$emit('choose', 'assign')
    await flushPromises()
    slow.resolve({ ...account(), id: 12 })
    await flushPromises()
    expect(w.emitted('owner-assign')).toEqual([[{ ...offer, accounts: [{ id: 13, name: 'other' }] }]])
  })

  it('a failed save hands nothing over', async () => {
    api.update.mockRejectedValueOnce({ status: 500, message: 'boom' })
    const w = mountEdit()
    await save(w, [2])
    w.getComponent(HostedOwnerPromptDialog).vm.$emit('choose', 'assign')
    await flushPromises()
    expect(w.emitted('owner-assign')).toBeUndefined()
  })
})
