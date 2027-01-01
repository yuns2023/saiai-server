import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import AccountStatusIndicator from '../AccountStatusIndicator.vue'
import type { Account } from '@/types'

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string, params?: Record<string, unknown>) =>
        params ? `${key} ${JSON.stringify(params)}` : key
    })
  }
})

function makeAccount(overrides: Partial<Account>): Account {
  return {
    id: 1,
    name: 'account',
    platform: 'anthropic',
    type: 'oauth',
    proxy_id: null,
    concurrency: 1,
    priority: 1,
    status: 'active',
    error_message: null,
    last_used_at: null,
    expires_at: null,
    auto_pause_on_expired: true,
    created_at: '2026-03-15T00:00:00Z',
    updated_at: '2026-03-15T00:00:00Z',
    schedulable: true,
    rate_limited_at: null,
    rate_limit_reset_at: null,
    overload_until: null,
    temp_unschedulable_until: null,
    temp_unschedulable_reason: null,
    session_window_start: null,
    session_window_end: null,
    session_window_status: null,
    ...overrides,
  }
}

describe('AccountStatusIndicator', () => {
  it('模型限流 → 显示模型简称与剩余时间', () => {
    const wrapper = mount(AccountStatusIndicator, {
      props: {
        account: makeAccount({
          id: 2,
          name: 'acct-2',
          extra: {
            model_rate_limits: {
              'claude-sonnet-4-5': {
                rate_limited_at: '2026-03-15T00:00:00Z',
                rate_limit_reset_at: '2099-03-15T00:00:00Z'
              },
              'some-unknown-model': {
                rate_limited_at: '2026-03-15T00:00:00Z',
                rate_limit_reset_at: '2099-03-15T00:00:00Z'
              }
            }
          }
        })
      },
      global: {
        stubs: {
          Icon: true
        }
      }
    })

    expect(wrapper.text()).toContain('CSon45')
    // Unknown scopes are shown as-is.
    expect(wrapper.text()).toContain('some-unknown-model')
  })

  it('已过期的模型限流不显示', () => {
    const wrapper = mount(AccountStatusIndicator, {
      props: {
        account: makeAccount({
          extra: {
            model_rate_limits: {
              'claude-sonnet-4-5': {
                rate_limited_at: '2026-03-15T00:00:00Z',
                rate_limit_reset_at: '2000-03-15T00:00:00Z'
              }
            }
          }
        })
      },
      global: { stubs: { Icon: true } }
    })

    expect(wrapper.text()).not.toContain('CSon45')
  })

  it('错误账号的提示里显示出错时间', () => {
    const wrapper = mount(AccountStatusIndicator, {
      props: {
        account: makeAccount({
          status: 'error',
          error_message: 'Authentication failed (401): OAuth access token has been revoked.',
          error_at: '2026-11-03T06:21:00Z'
        })
      },
      global: { stubs: { Icon: true } }
    })

    expect(wrapper.text()).toContain('admin.accounts.status.errorSince')
    expect(wrapper.text()).not.toContain('admin.accounts.status.errorSinceUnknown')
    expect(wrapper.text()).toMatch(/"time":"[^"]*2026[^"]*"/)
    expect(wrapper.text()).toContain('OAuth access token has been revoked.')
  })

  it('升级前已出错（无 error_at）的账号提示出错时间未知', () => {
    const wrapper = mount(AccountStatusIndicator, {
      props: {
        account: makeAccount({
          status: 'error',
          error_message: 'Authentication failed (401)',
          error_at: null
        })
      },
      global: { stubs: { Icon: true } }
    })

    expect(wrapper.text()).toContain('admin.accounts.status.errorSinceUnknown')
  })

  it('没有错误信息的错误账号仍显示出错时间', () => {
    const wrapper = mount(AccountStatusIndicator, {
      props: {
        account: makeAccount({ status: 'error', error_message: '', error_at: '2026-11-03T06:21:00Z' })
      },
      global: { stubs: { Icon: true } }
    })

    expect(wrapper.text()).not.toContain('admin.accounts.status.errorSinceUnknown')
    expect(wrapper.text()).toMatch(/admin\.accounts\.status\.errorSince \{"time":"[^"]*2026[^"]*"\}/)
  })

  it('停用账号（inactive）即使关闭调度也优先显示停用而非暂停', () => {
    const wrapper = mount(AccountStatusIndicator, {
      props: {
        account: makeAccount({
          status: 'inactive',
          schedulable: false
        })
      },
      global: { stubs: { Icon: true } }
    })

    expect(wrapper.text()).toContain('admin.accounts.status.inactive')
    expect(wrapper.text()).not.toContain('admin.accounts.status.paused')
    expect(wrapper.find('button').exists()).toBe(false)
  })

  it('停用账号（inactive）即使残留临时不可调度/限流/过载时间也优先显示停用', () => {
    const wrapper = mount(AccountStatusIndicator, {
      props: {
        account: makeAccount({
          status: 'inactive',
          schedulable: false,
          temp_unschedulable_until: '2099-03-15T00:00:00Z',
          rate_limit_reset_at: '2099-03-15T00:00:00Z',
          overload_until: '2099-03-15T00:00:00Z'
        })
      },
      global: { stubs: { Icon: true } }
    })

    expect(wrapper.text()).toContain('admin.accounts.status.inactive')
    expect(wrapper.text()).not.toContain('admin.accounts.status.tempUnschedulable')
    expect(wrapper.text()).not.toContain('admin.accounts.status.rateLimited')
    expect(wrapper.text()).not.toContain('admin.accounts.status.overloaded')
    expect(wrapper.text()).not.toContain('429')
    expect(wrapper.text()).not.toContain('529')
    expect(wrapper.find('button').exists()).toBe(false)
  })

  it('正常账号（active）关闭调度时仍显示暂停，区分于停用', () => {
    const wrapper = mount(AccountStatusIndicator, {
      props: {
        account: makeAccount({
          status: 'active',
          schedulable: false
        })
      },
      global: { stubs: { Icon: true } }
    })

    expect(wrapper.text()).toContain('admin.accounts.status.paused')
    expect(wrapper.text()).not.toContain('admin.accounts.status.inactive')
  })

  it('正常账号（active）处于临时不可调度时仍渲染可点击按钮并触发详情事件', async () => {
    const account = makeAccount({
      status: 'active',
      schedulable: true,
      temp_unschedulable_until: '2099-03-15T00:00:00Z'
    })
    const wrapper = mount(AccountStatusIndicator, {
      props: { account },
      global: { stubs: { Icon: true } }
    })

    const btn = wrapper.find('button')
    expect(btn.exists()).toBe(true)
    expect(btn.text()).toContain('admin.accounts.status.tempUnschedulable')
    await btn.trigger('click')
    expect(wrapper.emitted('show-temp-unsched')).toEqual([[account]])
  })

  it('错误账号（error）即使残留临时不可调度也不渲染临时不可调度按钮', () => {
    const wrapper = mount(AccountStatusIndicator, {
      props: {
        account: makeAccount({
          status: 'error',
          error_message: 'revoked',
          error_at: '2026-11-03T06:21:00Z',
          temp_unschedulable_until: '2099-03-15T00:00:00Z'
        })
      },
      global: { stubs: { Icon: true } }
    })

    expect(wrapper.text()).toContain('admin.accounts.status.error')
    expect(wrapper.find('button').exists()).toBe(false)
  })
})
