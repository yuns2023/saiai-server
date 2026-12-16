import { beforeEach, describe, expect, it, vi } from 'vitest'
import { defineComponent } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'

const api = vi.hoisted(() => ({ getTempUnschedulableStatus: vi.fn(), recoverState: vi.fn() }))
vi.mock('@/api/admin', () => ({ adminAPI: { accounts: api } }))
vi.mock('@/stores/app', () => ({ useAppStore: () => ({ showError: vi.fn(), showSuccess: vi.fn() }) }))
vi.mock('vue-i18n', async () => ({
  ...(await vi.importActual<typeof import('vue-i18n')>('vue-i18n')),
  useI18n: () => ({ t: (key: string) => key })
}))

import TempUnschedStatusModal from '../TempUnschedStatusModal.vue'

const BaseDialogStub = defineComponent({ props: ['show'], template: '<div v-if="show"><slot /><slot name="footer" /></div>' })

const account = (platform: string) => ({ id: 9, name: 'acc', platform, type: 'oauth', status: 'active' })

async function open(platform: string) {
  const w = mount(TempUnschedStatusModal, {
    props: { show: false, account: account(platform) as any },
    global: { stubs: { BaseDialog: BaseDialogStub } }
  })
  await w.setProps({ show: true })
  await flushPromises()
  return w
}

describe('TempUnschedStatusModal', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    const nowSec = Math.floor(Date.now() / 1000)
    api.getTempUnschedulableStatus.mockResolvedValue({
      active: true,
      state: { until_unix: nowSec + 600, triggered_at_unix: nowSec - 60, status_code: 429, matched_keyword: 'limit', rule_index: 0, error_message: 'quota' }
    })
    api.recoverState.mockResolvedValue(account('anthropic'))
  })

  it('a retired-platform account still shows the details but cannot be recovered', async () => {
    const w = await open('gemini')
    expect(api.getTempUnschedulableStatus).toHaveBeenCalledWith(9)
    expect(w.text()).toContain('quota')
    const reset = w.get('[data-testid="temp-unsched-reset"]')
    expect((reset.element as HTMLButtonElement).disabled).toBe(true)
    const vm = w.vm as unknown as { handleReset: () => Promise<void> }
    await vm.handleReset()
    expect(api.recoverState).not.toHaveBeenCalled()
  })

  it('a supported account can be recovered', async () => {
    const w = await open('anthropic')
    const reset = w.get('[data-testid="temp-unsched-reset"]')
    expect((reset.element as HTMLButtonElement).disabled).toBe(false)
    await reset.trigger('click')
    await flushPromises()
    expect(api.recoverState).toHaveBeenCalledWith(9)
  })
})
