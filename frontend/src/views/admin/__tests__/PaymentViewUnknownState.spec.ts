import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'

const paymentApi = vi.hoisted(() => ({
  getConfig: vi.fn(),
  updateConfig: vi.fn(),
  listProviders: vi.fn(),
  listProviderDefinitions: vi.fn(),
  createProvider: vi.fn(),
  updateProvider: vi.fn(),
  deleteProvider: vi.fn(),
  listPlans: vi.fn(),
  createPlan: vi.fn(),
  updatePlan: vi.fn(),
  deletePlan: vi.fn(),
  listOrders: vi.fn(),
  retryFulfillment: vi.fn(),
  requestRefund: vi.fn(),
  resolveRefund: vi.fn()
}))
const groupsApi = vi.hoisted(() => ({ getAll: vi.fn() }))
const app = vi.hoisted(() => ({ showError: vi.fn(), showSuccess: vi.fn(), showWarning: vi.fn(), showInfo: vi.fn() }))

vi.mock('@/api/admin/payment', () => ({ default: paymentApi }))
vi.mock('@/api/admin/groups', () => ({ default: groupsApi }))
vi.mock('@/stores', () => ({ useAppStore: () => app }))

import PaymentView from '../PaymentView.vue'
import { configChanges, isCompletePaymentConfig } from '../paymentViewState'

const stubs = { AppLayout: { template: '<div><slot /></div>' }, UserIdentityTooltip: { template: '<span><slot /></span>' } }

const storedConfig = { enabled: true, min_amount: 5, max_amount: 500, order_timeout_minutes: 15, max_pending_orders: 2, recharge_fee_rate: 1.5 }
const definition = { key: 'easypay', name: 'EasyPay', config_fields: [], payment_types: ['alipay'], supports_refund: false }
const provider = { id: 7, provider_key: 'easypay', name: 'Main', config: {}, configured_secrets: [], supported_types: ['alipay'], balance_credit_rate: 0.14, enabled: true }

function httpError(status: number | undefined, message = 'boom') { return Object.assign(new Error(message), status === undefined ? {} : { status }) }
function deferred<T>() {
  let resolve!: (value: T) => void
  const promise = new Promise<T>(r => { resolve = r })
  return { promise, resolve }
}

async function mountView() {
  const wrapper = mount(PaymentView, { global: { stubs } })
  await flushPromises()
  return wrapper
}

beforeEach(() => {
  vi.clearAllMocks()
  paymentApi.getConfig.mockResolvedValue({ ...storedConfig })
  paymentApi.listProviders.mockResolvedValue([provider])
  paymentApi.listProviderDefinitions.mockResolvedValue([definition])
  paymentApi.listPlans.mockResolvedValue([])
  paymentApi.listOrders.mockResolvedValue({ items: [] })
  groupsApi.getAll.mockResolvedValue([])
  vi.spyOn(window, 'confirm').mockReturnValue(true)
})

describe('payment config', () => {
  it('locks the config form when the read fails instead of showing defaults', async () => {
    paymentApi.getConfig.mockRejectedValue(httpError(500))
    const wrapper = await mountView()
    expect(wrapper.find('[data-test="config-error"]').exists()).toBe(true)
    expect(wrapper.find('[data-test="config-form"]').exists()).toBe(false)
    expect(paymentApi.updateConfig).not.toHaveBeenCalled()
    // Other sections still load on their own.
    expect(wrapper.text()).toContain('Main')
  })

  it('treats an answer with a missing key as unknown', async () => {
    const { recharge_fee_rate: _omit, ...partial } = storedConfig
    paymentApi.getConfig.mockResolvedValue(partial)
    const wrapper = await mountView()
    expect(wrapper.find('[data-test="config-error"]').exists()).toBe(true)
    expect(wrapper.find('[data-test="config-form"]').exists()).toBe(false)
  })

  it('shows the form after a successful retry', async () => {
    paymentApi.getConfig.mockRejectedValueOnce(httpError(undefined))
    const wrapper = await mountView()
    await wrapper.find('[data-test="config-retry"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-test="config-form"]').exists()).toBe(true)
    expect((wrapper.find('input[type="number"]').element as HTMLInputElement).value).toBe('5')
  })

  it('sends only the fields the admin changed', async () => {
    paymentApi.updateConfig.mockResolvedValue({ ...storedConfig, min_amount: 8 })
    const wrapper = await mountView()
    await wrapper.find('input[type="number"]').setValue('8')
    await wrapper.find('[data-test="config-form"]').trigger('submit')
    await flushPromises()
    expect(paymentApi.updateConfig).toHaveBeenCalledWith({ min_amount: 8 })
    expect(app.showSuccess).toHaveBeenCalled()
  })

  it('does not write when nothing changed', async () => {
    const wrapper = await mountView()
    await wrapper.find('[data-test="config-form"]').trigger('submit')
    await flushPromises()
    expect(paymentApi.updateConfig).not.toHaveBeenCalled()
  })

  it('re-reads the config when the save outcome is unknown', async () => {
    paymentApi.updateConfig.mockRejectedValue(httpError(502))
    const wrapper = await mountView()
    await wrapper.find('input[type="number"]').setValue('8')
    await wrapper.find('[data-test="config-form"]').trigger('submit')
    await flushPromises()
    expect(paymentApi.getConfig).toHaveBeenCalledTimes(2)
    expect((wrapper.find('input[type="number"]').element as HTMLInputElement).value).toBe('5')
  })

  it('keeps the edits when the server definitely refused the save', async () => {
    paymentApi.updateConfig.mockRejectedValue(httpError(400, 'invalid payment configuration'))
    const wrapper = await mountView()
    await wrapper.find('input[type="number"]').setValue('8')
    await wrapper.find('[data-test="config-form"]').trigger('submit')
    await flushPromises()
    expect(paymentApi.getConfig).toHaveBeenCalledTimes(1)
    expect((wrapper.find('input[type="number"]').element as HTMLInputElement).value).toBe('8')
    expect(app.showError).toHaveBeenCalledWith('invalid payment configuration')
  })
})

describe('payment lists', () => {
  it('shows an unknown state, not "no channels", when the provider list fails', async () => {
    paymentApi.listProviders.mockRejectedValue(httpError(500))
    const wrapper = await mountView()
    expect(wrapper.find('[data-test="providers-error"]').exists()).toBe(true)
    expect(wrapper.text()).not.toContain('尚未配置支付渠道')
    expect(wrapper.find('[data-test="provider-create"]').attributes('disabled')).toBeDefined()
  })

  it('disables channel editing when adapter definitions fail', async () => {
    paymentApi.listProviderDefinitions.mockRejectedValue(httpError(500))
    const wrapper = await mountView()
    expect(wrapper.find('[data-test="provider-create"]').attributes('disabled')).toBeDefined()
  })

  it('reports success when the channel was saved but the list refresh failed', async () => {
    paymentApi.createProvider.mockResolvedValue({ id: 8 })
    const wrapper = await mountView()
    await wrapper.find('[data-test="provider-create"]').trigger('click')
    paymentApi.listProviders.mockRejectedValue(httpError(500))
    await wrapper.find('form.card.space-y-4').trigger('submit')
    await flushPromises()
    expect(paymentApi.createProvider).toHaveBeenCalledTimes(1)
    expect(app.showSuccess).toHaveBeenCalledWith('支付渠道已保存')
    expect(app.showError).not.toHaveBeenCalled()
    expect(app.showWarning).toHaveBeenCalled()
    expect(wrapper.find('[data-test="providers-error"]').exists()).toBe(true)
    expect(wrapper.text()).not.toContain('新增支付渠道')
  })

  it('closes the channel form and re-reads the list when the create outcome is unknown', async () => {
    paymentApi.createProvider.mockRejectedValue(httpError(undefined, 'Network Error'))
    const wrapper = await mountView()
    await wrapper.find('[data-test="provider-create"]').trigger('click')
    await wrapper.find('form.card.space-y-4').trigger('submit')
    await flushPromises()
    expect(wrapper.text()).not.toContain('新增支付渠道')
    expect(paymentApi.listProviders).toHaveBeenCalledTimes(2)
  })

  it('keeps the channel form open when the create was refused', async () => {
    paymentApi.createProvider.mockRejectedValue(httpError(400, 'invalid payment provider name'))
    const wrapper = await mountView()
    await wrapper.find('[data-test="provider-create"]').trigger('click')
    await wrapper.find('form.card.space-y-4').trigger('submit')
    await flushPromises()
    expect(wrapper.text()).toContain('新增支付渠道')
    expect(paymentApi.listProviders).toHaveBeenCalledTimes(1)
  })

  it('shows unknown plan and order lists instead of empty ones', async () => {
    paymentApi.listPlans.mockRejectedValue(httpError(500))
    paymentApi.listOrders.mockRejectedValue(httpError(500))
    const wrapper = await mountView()
    expect(wrapper.find('[data-test="plans-error"]').exists()).toBe(true)
    expect(wrapper.find('[data-test="orders-error"]').exists()).toBe(true)
    expect(wrapper.text()).not.toContain('尚未配置订阅套餐')
    expect(wrapper.text()).not.toContain('暂无支付订单')
    expect(wrapper.find('[data-test="plan-create"]').attributes('disabled')).toBeDefined()
  })

  it('ignores an order read that finishes after a newer one', async () => {
    const late = deferred<{ items: unknown[] }>()
    const wrapper = await mountView()
    paymentApi.listOrders.mockReturnValueOnce(late.promise).mockResolvedValueOnce({ items: [] })
    const select = wrapper.find('select.input.w-36')
    await select.setValue('PENDING')
    await select.setValue('COMPLETED')
    await flushPromises()
    late.resolve({ items: [{ id: 99, user_id: 1, order_type: 'balance', amount: 1, pay_amount: 7, currency: 'CNY', payment_type: 'alipay', status: 'PENDING', created_at: '2026-12-16T00:00:00Z' }] })
    await flushPromises()
    expect(wrapper.text()).not.toContain('#99')
    expect(wrapper.text()).toContain('暂无支付订单')
  })

  it('disables plan editing when groups fail', async () => {
    groupsApi.getAll.mockRejectedValue(httpError(500))
    const wrapper = await mountView()
    expect(wrapper.find('[data-test="plan-create"]').attributes('disabled')).toBeDefined()
  })
})

describe('paymentViewState', () => {
  it('requires every key with the right type', () => {
    expect(isCompletePaymentConfig(storedConfig)).toBe(true)
    expect(isCompletePaymentConfig({ ...storedConfig, enabled: 'true' })).toBe(false)
    expect(isCompletePaymentConfig({ ...storedConfig, max_amount: null })).toBe(false)
    expect(isCompletePaymentConfig(null)).toBe(false)
  })

  it('diffs only changed fields', () => {
    expect(configChanges(storedConfig, { ...storedConfig })).toEqual({})
    expect(configChanges(storedConfig, { ...storedConfig, enabled: false, recharge_fee_rate: 2 })).toEqual({ enabled: false, recharge_fee_rate: 2 })
  })
})
