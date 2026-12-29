import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import RefusalAuditModal from '../RefusalAuditModal.vue'

const getRefusalAudit = vi.fn()

vi.mock('@/api/admin/usage', () => ({
  adminUsageAPI: {
    getRefusalAudit: (...args: unknown[]) => getRefusalAudit(...args),
  },
}))

vi.mock('vue-i18n', () => ({
  useI18n: () => ({ t: (key: string, params?: Record<string, unknown>) => (params ? `${key}:${JSON.stringify(params)}` : key) }),
}))

vi.mock('@/utils/format', () => ({
  formatDateTime: (v: string) => `fmt(${v})`,
}))

describe('RefusalAuditModal', () => {
  beforeEach(() => {
    getRefusalAudit.mockReset()
  })

  it('loads and displays refusal audit details including category, stop_details, and truncation hints', async () => {
    getRefusalAudit.mockResolvedValue({
      usage_log_id: 88,
      user_id: 2,
      api_key_id: 3,
      account_id: 4,
      request_id: 'req_88',
      session_id: 'sess_88',
      model: 'claude-sonnet-4-6',
      stop_reason: 'refusal',
      refusal_category: 'cyber',
      request_excerpt: 'prompt excerpt',
      request_input_bytes: 20000,
      request_truncated: true,
      response_text: 'cannot comply',
      response_bytes: 9000,
      response_truncated: true,
      stop_details: { type: 'refusal', category: 'cyber', explanation: 'policy block' },
      created_at: '2026-12-29T05:00:00Z',
      expires_at: '2027-01-12T05:00:00Z',
    })

    const wrapper = mount(RefusalAuditModal, {
      props: { show: true, usageLogId: 88 },
      global: { stubs: { Teleport: true } },
    })
    await flushPromises()

    expect(getRefusalAudit).toHaveBeenCalledWith(88)
    expect(wrapper.get('[data-testid="refusal-audit-category"]').text()).toBe('cyber')
    expect(wrapper.get('[data-testid="refusal-audit-response-text"]').text()).toBe('cannot comply')
    expect(wrapper.get('[data-testid="refusal-audit-request-excerpt"]').text()).toBe('prompt excerpt')
    expect(wrapper.get('[data-testid="refusal-audit-stop-details"]').text()).toContain('policy block')
    expect(wrapper.find('[data-testid="refusal-audit-request-truncated"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="refusal-audit-response-truncated"]').exists()).toBe(true)
    wrapper.unmount()
  })

  it('shows friendly error messages for 404 expired and 403 forbidden', async () => {
    getRefusalAudit.mockRejectedValueOnce({ response: { status: 404 } })
    const wrapper = mount(RefusalAuditModal, {
      props: { show: true, usageLogId: 77 },
      global: { stubs: { Teleport: true } },
    })
    await flushPromises()
    expect(wrapper.get('[data-testid="refusal-audit-error"]').text()).toBe('admin.usage.refusalAudit.notFound')

    getRefusalAudit.mockRejectedValueOnce({ response: { status: 403 } })
    await wrapper.setProps({ usageLogId: 78 })
    await flushPromises()
    expect(wrapper.get('[data-testid="refusal-audit-error"]').text()).toBe('admin.usage.refusalAudit.forbidden')
    wrapper.unmount()
  })
})
