import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import HostedOwnerAssignDialog from '../HostedOwnerAssignDialog.vue'
import type { HostedOwnerAssignRequest } from '@/utils/hostedOwnerPrompt'

const api = vi.hoisted(() => ({ setAccountOwner: vi.fn(), getById: vi.fn(), create: vi.fn(), update: vi.fn() }))
vi.mock('@/api/admin/accounts', () => ({
  accountsAPI: api,
  ACCOUNT_OWNER_TRANSFER_FORBIDDEN: 'ACCOUNT_OWNER_TRANSFER_FORBIDDEN',
  HOSTED_GROUP_OWNER_MISMATCH: 'HOSTED_GROUP_OWNER_MISMATCH'
}))
vi.mock('vue-i18n', () => ({
  useI18n: () => ({ t: (key: string, params?: Record<string, unknown>) => (params ? `${key}:${JSON.stringify(params)}` : key) })
}))

const request = (ids: number[]): HostedOwnerAssignRequest => ({
  groupId: 2, groupName: 'amanda 的托管组', ownerUserId: 7, ownerEmail: 'amanda@example.com',
  accounts: ids.map((id) => ({ id, name: `acc ${id}` }))
})

const mountDialog = (requests: HostedOwnerAssignRequest[]) => mount(HostedOwnerAssignDialog, {
  props: { requests },
  global: { stubs: { BaseDialog: { props: ['show'], template: '<div v-if="show"><slot /><slot name="footer" /></div>' } } }
})
const row = (wrapper: ReturnType<typeof mountDialog>, id: number) => wrapper.get(`[data-testid="hosted-owner-row-${id}"]`)
const ok = (id: number) => ({ account_id: id, owner_user_id: 7, owner_email: 'amanda@example.com' })

beforeEach(() => {
  vi.clearAllMocks()
})

describe('HostedOwnerAssignDialog', () => {
  it('sets the owner of every saved account with the guarded write, one at a time', async () => {
    let inFlight = 0
    let maxInFlight = 0
    api.setAccountOwner.mockImplementation(async (id: number) => {
      inFlight += 1
      maxInFlight = Math.max(maxInFlight, inFlight)
      await Promise.resolve()
      inFlight -= 1
      return ok(id)
    })
    const wrapper = mountDialog([request([41, 42, 43])])
    await flushPromises()
    expect(api.setAccountOwner.mock.calls).toEqual([
      [41, 7, { expectHostedGroupId: 2 }],
      [42, 7, { expectHostedGroupId: 2 }],
      [43, 7, { expectHostedGroupId: 2 }]
    ])
    expect(maxInFlight).toBe(1)
    for (const id of [41, 42, 43]) expect(row(wrapper, id).attributes('data-status')).toBe('success')
    expect(wrapper.emitted('updated')?.map((e) => e[0])).toEqual([ok(41), ok(42), ok(43)])
    // Only the owner step: nothing is created or updated again.
    expect(api.create).not.toHaveBeenCalled()
    expect(api.update).not.toHaveBeenCalled()
  })

  it('lists success, conflict and unknown per account and retries only the owner step', async () => {
    api.setAccountOwner
      .mockResolvedValueOnce(ok(51))
      .mockRejectedValueOnce({ status: 409, reason: 'HOSTED_GROUP_OWNER_MISMATCH', message: 'mismatch' })
      .mockRejectedValueOnce({ status: 0, message: 'Network error' })
    api.getById.mockResolvedValueOnce({ id: 53, owner_user_id: null, owner_email: null })
    const wrapper = mountDialog([request([51, 52, 53])])
    await flushPromises()

    expect(row(wrapper, 51).attributes('data-status')).toBe('success')
    expect(row(wrapper, 52).attributes('data-status')).toBe('conflict')
    expect(row(wrapper, 52).text()).toContain('"id":52')
    expect(row(wrapper, 52).get('[data-testid="hosted-owner-reason"]').text()).toContain('admin.accounts.hostedOwner.mismatch')
    expect(row(wrapper, 53).attributes('data-status')).toBe('unknown')
    expect(row(wrapper, 53).get('[data-testid="hosted-owner-reason"]').text()).toContain('admin.accounts.hostedOwner.notOwnerAfterReread')
    expect(row(wrapper, 51).find('[data-testid="hosted-owner-retry"]').exists()).toBe(false)

    api.setAccountOwner.mockResolvedValueOnce(ok(52))
    await row(wrapper, 52).get('[data-testid="hosted-owner-retry"]').trigger('click')
    await flushPromises()
    expect(row(wrapper, 52).attributes('data-status')).toBe('success')
    expect(api.setAccountOwner).toHaveBeenLastCalledWith(52, 7, { expectHostedGroupId: 2 })
    expect(api.setAccountOwner).toHaveBeenCalledTimes(4)
    expect(api.create).not.toHaveBeenCalled()
  })

  it('treats no answer as success when the re-read already shows the owner', async () => {
    api.setAccountOwner.mockRejectedValueOnce({ status: 0, message: 'timeout' }).mockRejectedValueOnce({ status: 502, message: 'bad gateway' })
    api.getById
      .mockResolvedValueOnce({ id: 61, owner_user_id: 7, owner_email: 'amanda@example.com' })
      .mockRejectedValueOnce({ status: 0 })
    const wrapper = mountDialog([request([61, 62])])
    await flushPromises()
    expect(api.getById.mock.calls).toEqual([[61], [62]])
    expect(row(wrapper, 61).attributes('data-status')).toBe('success')
    expect(wrapper.emitted('updated')?.[0]?.[0]).toEqual(ok(61))
    expect(row(wrapper, 62).attributes('data-status')).toBe('unknown')
    expect(row(wrapper, 62).text()).toContain('admin.accounts.hostedOwner.rereadFailed')
  })

  it('re-reads after an HTTP 408 timeout like after no answer', async () => {
    api.setAccountOwner.mockRejectedValueOnce({ status: 408, message: 'timeout' })
    api.getById.mockResolvedValueOnce({ id: 65, owner_user_id: 7, owner_email: 'amanda@example.com' })
    const wrapper = mountDialog([request([65])])
    await flushPromises()
    expect(api.getById).toHaveBeenCalledWith(65)
    expect(row(wrapper, 65).attributes('data-status')).toBe('success')
  })

  it('explains a transfer refusal and never re-reads a definite refusal', async () => {
    api.setAccountOwner.mockRejectedValueOnce({ status: 409, reason: 'ACCOUNT_OWNER_TRANSFER_FORBIDDEN', message: 'x' })
    const wrapper = mountDialog([request([71])])
    await flushPromises()
    expect(row(wrapper, 71).attributes('data-status')).toBe('conflict')
    expect(row(wrapper, 71).text()).toContain('admin.accounts.owner.transferForbidden')
    expect(api.getById).not.toHaveBeenCalled()
  })

  it('adds later requests (a batch retried after a partial failure) without redoing earlier ones', async () => {
    api.setAccountOwner.mockImplementation(async (id: number) => ok(id))
    const first = request([81])
    const wrapper = mountDialog([first])
    await flushPromises()
    await wrapper.setProps({ requests: [first, request([82])] })
    await flushPromises()
    expect(api.setAccountOwner.mock.calls.map((c) => c[0])).toEqual([81, 82])
    await wrapper.get('[data-testid="hosted-owner-results-close"]').trigger('click')
    expect(wrapper.emitted('close')).toHaveLength(1)
    expect(wrapper.find('[data-testid="hosted-owner-results"]').exists()).toBe(false)
  })
})
