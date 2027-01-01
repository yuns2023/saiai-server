import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import AccountPlanKindModal from '../AccountPlanKindModal.vue'
import type { Account } from '@/types'

const api = vi.hoisted(() => ({
  market: { getListing: vi.fn(), putListing: vi.fn(), revokeListing: vi.fn() },
  accounts: { getById: vi.fn() },
  hostedApplications: { setAccountPlanKind: vi.fn() }
}))
const store = vi.hoisted(() => ({ showSuccess: vi.fn() }))
vi.mock('@/api/admin', () => ({ adminAPI: api }))
vi.mock('@/stores/app', () => ({ useAppStore: () => store }))
vi.mock('@/api/client', () => ({ apiClient: {} }))
vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string, p?: Record<string, unknown>) => (p ? `${key}:${JSON.stringify(p)}` : key), te: () => true }) }))

const mountModal = async (account: Partial<Account> = {}) => {
  const w = mount(AccountPlanKindModal, {
    props: { show: true, account: { id: 11, name: 'acct', platform: 'anthropic', owner_user_id: 7, claude_plan_kind: null, ...account } as Account },
    global: { stubs: { BaseDialog: { template: '<div><slot /><slot name="footer" /></div>' } } }
  })
  await flushPromises()
  return w
}

beforeEach(() => {
  vi.clearAllMocks()
  api.accounts.getById.mockResolvedValue({ id: 11, claude_plan_kind: 'pro' })
  api.market.getListing.mockResolvedValue({ account_id: 11, owner_user_id: 7, listing: { plan: 'pro' } })
})

describe('AccountPlanKindModal', () => {
  it('starts from the stored value (read fresh, not the row) and saves conditionally on it, never touching the listing', async () => {
    api.hostedApplications.setAccountPlanKind.mockResolvedValue({ account_id: 11, claude_plan_kind: 'team_standard' })
    const w = await mountModal({ claude_plan_kind: null })
    expect((w.get('[data-testid=plan-kind-pro]').element as HTMLInputElement).checked).toBe(true)
    expect(w.get('[data-testid=plan-kind-save]').attributes('disabled')).toBeDefined()
    await w.get('[data-testid=plan-kind-team_standard]').setValue(true)
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(api.hostedApplications.setAccountPlanKind).toHaveBeenCalledWith(11, 'team_standard', 'pro')
    expect(api.market.putListing).not.toHaveBeenCalled()
    expect(api.market.revokeListing).not.toHaveBeenCalled()
    expect(w.emitted('updated')?.[0]).toEqual([11, 'team_standard'])
    expect(w.emitted('close')).toBeTruthy()
  })

  it('can clear the label (未标注 = null)', async () => {
    api.hostedApplications.setAccountPlanKind.mockResolvedValue({ account_id: 11, claude_plan_kind: null })
    const w = await mountModal()
    await w.get('[data-testid=plan-kind-none]').setValue(true)
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(api.hostedApplications.setAccountPlanKind).toHaveBeenCalledWith(11, null, 'pro')
  })

  it('warns when the kind sells as another plan than the listing', async () => {
    const w = await mountModal()
    expect(w.find('[data-testid=plan-kind-mismatch]').exists()).toBe(false)
    await w.get('[data-testid=plan-kind-team_premium]').setValue(true)
    expect(w.get('[data-testid=plan-kind-mismatch]').text()).toContain('"plan":"max","listing":"pro"')
  })

  it('an account without an owner can be labelled; the listing is not read', async () => {
    const w = await mountModal({ owner_user_id: null })
    expect(api.market.getListing).not.toHaveBeenCalled()
    expect(w.find('[data-testid=plan-kind-form]').exists()).toBe(true)
  })

  it('a conflict shows the new stored value and asks to choose again', async () => {
    api.hostedApplications.setAccountPlanKind.mockRejectedValueOnce({ status: 409, reason: 'ACCOUNT_PLAN_KIND_CONFLICT', message: 'x' })
    const w = await mountModal()
    api.accounts.getById.mockResolvedValue({ id: 11, claude_plan_kind: 'ultra' })
    await w.get('[data-testid=plan-kind-max]').setValue(true)
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(w.get('[data-testid=plan-kind-error]').text()).toBe('admin.accounts.planKind.errors.ACCOUNT_PLAN_KIND_CONFLICT')
    expect(w.get('[data-testid=plan-kind-current]').text()).toContain('Ultra')
    expect(w.emitted('updated')?.[0]).toEqual([11, 'ultra'])
    expect(w.emitted('close')).toBeFalsy()
    // The next save is conditional on the new stored value.
    api.hostedApplications.setAccountPlanKind.mockResolvedValue({ account_id: 11, claude_plan_kind: 'max' })
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(api.hostedApplications.setAccountPlanKind).toHaveBeenLastCalledWith(11, 'max', 'ultra')
  })

  it('a conflict whose latest value cannot be read blocks saving until it is reloaded', async () => {
    api.hostedApplications.setAccountPlanKind.mockRejectedValueOnce({ status: 409, reason: 'ACCOUNT_PLAN_KIND_CONFLICT', message: 'x' })
    const w = await mountModal()
    api.accounts.getById.mockRejectedValueOnce({ status: 500, message: 'down' })
    await w.get('[data-testid=plan-kind-max]').setValue(true)
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(w.get('[data-testid=plan-kind-error]').text()).toContain('admin.accounts.planKind.conflictReloadFailed')
    expect(w.get('[data-testid=plan-kind-save]').attributes('disabled')).toBeDefined()
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(api.hostedApplications.setAccountPlanKind).toHaveBeenCalledTimes(1)
    // Reloading reads the latest value, which becomes the next expected one.
    api.accounts.getById.mockResolvedValue({ id: 11, claude_plan_kind: 'ultra' })
    await w.get('[data-testid=plan-kind-reload]').trigger('click')
    await flushPromises()
    expect(w.get('[data-testid=plan-kind-current]').text()).toContain('Ultra')
    await w.get('[data-testid=plan-kind-max]').setValue(true)
    api.hostedApplications.setAccountPlanKind.mockResolvedValue({ account_id: 11, hosted_plan_kind: 'max', claude_plan_kind: 'max' })
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(api.hostedApplications.setAccountPlanKind).toHaveBeenLastCalledWith(11, 'max', 'ultra')
  })

  it('supports Codex, Antigravity, and Grok accounts with platform-scoped options and hosted_plan_kind', async () => {
    api.accounts.getById.mockResolvedValue({ id: 21, platform: 'antigravity', hosted_plan_kind: 'agy_pro', claude_plan_kind: null })
    api.market.getListing.mockResolvedValue({ account_id: 21, owner_user_id: 1, listing: { plan: 'agy_ultra' } })
    api.hostedApplications.setAccountPlanKind.mockResolvedValue({ account_id: 21, hosted_plan_kind: 'agy_ultra', claude_plan_kind: null })

    const w = await mountModal({ id: 21, platform: 'antigravity', owner_user_id: 1, hosted_plan_kind: 'agy_pro', claude_plan_kind: null })
    expect(w.find('[data-testid=plan-kind-pro]').exists()).toBe(false)
    expect(w.find('[data-testid=plan-kind-agy_standard]').exists()).toBe(true)
    expect((w.get('[data-testid=plan-kind-agy_pro]').element as HTMLInputElement).checked).toBe(true)
    // Initially mismatched (agy_pro vs listing agy_ultra); picking agy_ultra resolves it.
    expect(w.get('[data-testid=plan-kind-mismatch]').text()).toContain('"plan":"agy_pro","listing":"agy_ultra"')
    await w.get('[data-testid=plan-kind-agy_ultra]').setValue(true)
    expect(w.find('[data-testid=plan-kind-mismatch]').exists()).toBe(false)
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(api.hostedApplications.setAccountPlanKind).toHaveBeenCalledWith(21, 'agy_ultra', 'agy_pro')
    expect(w.emitted('updated')?.[0]).toEqual([21, 'agy_ultra'])
    expect(w.emitted('close')).toBeTruthy()
  })
})
