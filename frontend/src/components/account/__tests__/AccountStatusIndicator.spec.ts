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
})
