import { afterEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { i18n } from '@/i18n'
import type { ApiKey, Group, PublicSettings } from '@/types'
import { isAllowedPlatform } from '@/lib/platforms'

const http = vi.hoisted(() => ({ get: vi.fn() }))
vi.mock('@/api/client', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api/client')>()
  return { ...actual, api: { ...actual.api, get: http.get } }
})
vi.mock('vue-router', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-router')>()
  return { ...actual, useRoute: () => ({ query: {} }), useRouter: () => ({ replace: vi.fn(), push: vi.fn() }) }
})

import KeysView from '../KeysView.vue'
import { useAppStore } from '@/stores/app'

enableAutoUnmount(afterEach)

describe('AOG Antigravity isolation regression', () => {
  it('exposes zero Antigravity picker options or setup commands with real groupsApi.available() and ConnectPanel when antigravity_user_visible_enabled is true', async () => {
    const agyGroup = {
      id: 99, name: 'AGY Self Use', platform: 'antigravity', status: 'active',
      rate_multiplier: 1, market_tier: false, hosted_usage_enabled: false
    } as Group
    const claudeGroup = {
      id: 1, name: 'Claude', platform: 'anthropic', status: 'active',
      rate_multiplier: 1, hosted_usage_enabled: false
    } as Group
    const agyKey = {
      id: 101, name: 'My AGY Key', key: 'TEST_ONLY_AGY_KEY_VALUE', group_id: 99, group: agyGroup,
      status: 'active', quota: 0, quota_used: 0
    } as unknown as ApiKey

    expect(isAllowedPlatform('antigravity')).toBe(false)

    http.get.mockImplementation(async (url: string) => {
      if (url === '/keys') {
        return { data: { items: [agyKey], page: 1, pages: 1, total: 1 } }
      }
      if (url === '/groups/available') {
        return { data: [agyGroup, claudeGroup] }
      }
      if (url === '/groups/rates') {
        return { data: {} }
      }
      return { data: null }
    })

    const pinia = createPinia()
    setActivePinia(pinia)
    const appStore = useAppStore()
    appStore.settings = {
      site_name: 'AOG',
      api_base_url: 'https://gw.example.com',
      antigravity_user_visible_enabled: true
    } as PublicSettings
    i18n.global.locale.value = 'zh'

    const w = mount(KeysView, {
      global: { plugins: [pinia, i18n], stubs: { RouterLink: true, Pager: true } }
    })
    await flushPromises()

    // Click Connect on the Antigravity key to mount the real ConnectPanel:
    // it must show connect-unsupported with zero setup commands.
    await w.get('[data-testid="key-connect-101"]').trigger('click')
    await flushPromises()
    expect(w.find('[data-testid="connect-unsupported"]').exists()).toBe(true)
    expect(w.find('pre').exists()).toBe(false)
    expect(w.text()).not.toContain('init-antigravity')
    expect(w.text()).not.toContain('setup.sh')
    expect(w.text()).not.toContain('setup.ps1')

    // Open create-key form and verify the real groupsApi.available() filtered picker
    // offers ONLY Claude and excludes the Antigravity group.
    const newBtn = w.findAll('button').find((b) => b.text().includes(i18n.global.t('keys.new')))
    expect(newBtn).toBeDefined()
    await newBtn!.trigger('click')
    await flushPromises()
    const planOptions = w.findAll('[data-testid="key-plan-option"]').map((o) => o.text())
    expect(planOptions.some((label) => label.includes('Claude'))).toBe(true)
    expect(planOptions.some((label) => label.includes('AGY Self Use'))).toBe(false)
  })
})
