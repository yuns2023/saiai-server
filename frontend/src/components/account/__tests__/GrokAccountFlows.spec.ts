import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { grokPlatformEnabled, isGrokAccountManageable, isManageableAccount, platformLabel } from '@/utils/platforms'
import GrokDeviceCodeFlow from '../GrokDeviceCodeFlow.vue'

vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  return { ...actual, useI18n: () => ({ t: (key: string) => key }) }
})

describe('Grok platform helpers and Device Code Flow UI', () => {
  beforeEach(() => {
    grokPlatformEnabled.value = false
  })

  afterEach(() => {
    grokPlatformEnabled.value = false
  })

  it('enforces grokPlatformEnabled and grok_v1 marker strictly', () => {
    const marked = { platform: 'grok', type: 'oauth', credentials: { grok_v1: true } }
    const unmarked = { platform: 'grok', type: 'oauth', credentials: {} }

    expect(isGrokAccountManageable(marked)).toBe(false)
    expect(isManageableAccount(marked)).toBe(false)
    expect(platformLabel('grok', 'admin')).toBe('grok')

    grokPlatformEnabled.value = true
    expect(isGrokAccountManageable(marked)).toBe(true)
    expect(isManageableAccount(marked)).toBe(true)
    expect(isGrokAccountManageable(unmarked)).toBe(false)
    expect(platformLabel('grok', 'admin')).toBe('Grok')
    expect(platformLabel('grok', 'user')).toBe('grok')
  })

  it('renders user code, verification link, and pending hint without clearing code', async () => {
    const wrapper = mount(GrokDeviceCodeFlow, {
      props: {
        sessionId: 'sess-1',
        userCode: 'GROK-4242',
        verificationUri: 'https://accounts.x.ai/oauth2/device',
        verificationUriComplete: 'https://accounts.x.ai/oauth2/device?user_code=GROK-4242',
        expiresAt: new Date(Date.now() + 600_000).toISOString(),
        loading: false,
        pendingHint: '尚未在浏览器完成确认，请确认后重试',
        error: ''
      }
    })
    await flushPromises()

    expect(wrapper.find('[data-testid="grok-user-code"]').text()).toContain('GROK-4242')
    expect(wrapper.find('[data-testid="grok-verification-link"]').attributes('href')).toBe(
      'https://accounts.x.ai/oauth2/device?user_code=GROK-4242'
    )
    expect(wrapper.find('[data-testid="grok-pending-hint"]').text()).toContain('尚未在浏览器完成确认')

    await wrapper.find('[data-testid="grok-generate-device-code"]').trigger('click')
    expect(wrapper.emitted('generate')).toHaveLength(1)
    wrapper.unmount()
  })
})
