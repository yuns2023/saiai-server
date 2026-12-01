import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import HostedOwnerPromptDialog from '../HostedOwnerPromptDialog.vue'
import type { HostedOwnerQuestion } from '@/composables/useHostedOwnerPrompt'

vi.mock('vue-i18n', () => ({
  useI18n: () => ({ t: (key: string, params?: Record<string, unknown>) => (params ? `${key}:${JSON.stringify(params)}` : key) })
}))

const mountDialog = (question: HostedOwnerQuestion | null) => mount(HostedOwnerPromptDialog, {
  props: { question },
  global: { stubs: { BaseDialog: { props: ['show'], emits: ['close'], template: '<div v-if="show"><button data-testid="x" @click="$emit(\'close\')" /><slot /><slot name="footer" /></div>' } } }
})
const ref = { groupId: 2, groupName: 'amanda 的托管组', ownerUserId: 7, ownerEmail: 'amanda@example.com' }

describe('HostedOwnerPromptDialog', () => {
  it('offers "set as owner" or "only bind"; closing goes back', async () => {
    const w = mountDialog({ kind: 'offer', ...ref })
    expect(w.get('[data-testid="hosted-owner-offer"]').text()).toBe(
      'admin.accounts.hostedOwner.offer:{"group":"amanda 的托管组","owner":"amanda@example.com"}'
    )
    await w.get('[data-testid="hosted-owner-assign"]').trigger('click')
    await w.get('[data-testid="hosted-owner-bind-only"]').trigger('click')
    await w.get('[data-testid="x"]').trigger('click')
    expect(w.emitted('choose')).toEqual([['assign'], ['bind_only'], ['cancel']])
    expect(w.find('[data-testid="hosted-owner-save-anyway"]').exists()).toBe(false)
  })

  it.each([
    [{ kind: 'warn_multiple', hosted: [ref, { ...ref, groupId: 4, groupName: 'bob', ownerUserId: 9, ownerEmail: 'bob@example.com' }] }, 'warnMultiple'],
    [{ kind: 'warn_other_owner', currentOwnerUserId: 9, currentOwnerEmail: null, ...ref }, 'warnOtherOwner'],
    [{ kind: 'warn_not_loaded', groupIds: [5, 6] }, 'warnNotLoaded']
  ] as Array<[HostedOwnerQuestion, string]>)('only warns (%#)', async (question, key) => {
    const w = mountDialog(question)
    expect(w.get('[data-testid="hosted-owner-warning"]').text()).toContain(`admin.accounts.hostedOwner.${key}`)
    expect(w.find('[data-testid="hosted-owner-assign"]').exists()).toBe(false)
    await w.get('[data-testid="hosted-owner-save-anyway"]').trigger('click')
    await w.get('[data-testid="hosted-owner-back"]').trigger('click')
    expect(w.emitted('choose')).toEqual([['bind_only'], ['cancel']])
  })

  it('explains an unknown default group when no group is named', () => {
    const w = mountDialog({ kind: 'warn_not_loaded', groupIds: [] })
    expect(w.get('[data-testid="hosted-owner-warning"]').text()).toBe('admin.accounts.hostedOwner.warnDefaultNotLoaded')
  })

  it('names the current owner by id when the email is unknown', () => {
    const w = mountDialog({ kind: 'warn_other_owner', currentOwnerUserId: 9, currentOwnerEmail: null, ...ref })
    expect(w.get('[data-testid="hosted-owner-warning"]').text()).toContain('"current":"#9"')
  })

  it('renders nothing without a question', () => {
    expect(mountDialog(null).find('[data-testid="hosted-owner-prompt"]').exists()).toBe(false)
  })
})
