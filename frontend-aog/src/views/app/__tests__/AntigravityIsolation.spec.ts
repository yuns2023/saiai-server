import { afterEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { i18n } from '@/i18n'
import type { Group, PublicSettings } from '@/types'
import { allowedGroups, isAllowedPlatform } from '@/lib/platforms'

const api = vi.hoisted(() => ({ list: vi.fn(), available: vi.fn(), rates: vi.fn() }))
vi.mock('@/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api')>()
  return {
    ...actual,
    keysApi: { list: api.list, create: vi.fn(), update: vi.fn(), remove: vi.fn() },
    groupsApi: { available: api.available, rates: api.rates }
  }
})
vi.mock('vue-router', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-router')>()
  return { ...actual, useRoute: () => ({ query: {} }), useRouter: () => ({ replace: vi.fn(), push: vi.fn() }) }
})

import KeysView from '../KeysView.vue'
import { useAppStore } from '@/stores/app'

enableAutoUnmount(afterEach)

describe('AOG Antigravity isolation regression', () => {
  it('exposes zero Antigravity picker options or setup commands when antigravity_user_visible_enabled is true', async () => {
    const agyGroup = {
      id: 99, name: 'AGY Self Use', platform: 'antigravity', status: 'active',
      rate_multiplier: 1, market_tier: false, hosted_usage_enabled: false
    } as Group
    const claudeGroup = {
      id: 1, name: 'Claude', platform: 'anthropic', status: 'active',
      rate_multiplier: 1, hosted_usage_enabled: false
    } as Group

    expect(isAllowedPlatform('antigravity')).toBe(false)
    expect(allowedGroups([agyGroup, claudeGroup]).map((g) => g.id)).toEqual([1])

    api.list.mockResolvedValue({ items: [], page: 1, pages: 1, total: 0 })
    api.available.mockResolvedValue([agyGroup, claudeGroup])
    api.rates.mockResolvedValue({})

    const pinia = createPinia()
    setActivePinia(pinia)
    const appStore = useAppStore()
    appStore.settings = {
      site_name: 'AOG',
      antigravity_user_visible_enabled: true
    } as PublicSettings
    i18n.global.locale.value = 'zh'

    const w = mount(KeysView, {
      global: { plugins: [pinia, i18n], stubs: { RouterLink: true, Pager: true, ConnectPanel: true } }
    })
    await flushPromises()

    expect(w.text()).not.toContain('init-antigravity')
    expect(w.text()).not.toContain('AGY Self Use')
  })
})
