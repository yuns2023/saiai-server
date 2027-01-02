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

const claudeGroup = {
  id: 1, name: 'Claude Std', platform: 'anthropic', status: 'active',
  rate_multiplier: 1, hosted_usage_enabled: false
} as Group
const codexGroup = {
  id: 2, name: 'Codex Std', platform: 'openai', status: 'active',
  rate_multiplier: 1, hosted_usage_enabled: false
} as Group
const agyGroup = {
  id: 99, name: 'AGY Self Use', platform: 'antigravity', status: 'active',
  rate_multiplier: 1, market_tier: false, hosted_usage_enabled: false
} as Group
const grokGroup = {
  id: 100, name: 'Grok Std', platform: 'grok', status: 'active',
  rate_multiplier: 1, hosted_usage_enabled: false
} as Group
const geminiGroup = {
  id: 101, name: 'Retired Gemini', platform: 'gemini', status: 'active',
  rate_multiplier: 1, hosted_usage_enabled: false
} as Group

const codexKey = {
  id: 100, name: 'My Codex Key', key: 'TEST_ONLY_CODEX_KEY_VALUE', group_id: 2, group: codexGroup,
  status: 'active', quota: 0, quota_used: 0
} as unknown as ApiKey
const agyKey = {
  id: 101, name: 'My AGY Key', key: 'TEST_ONLY_AGY_KEY_VALUE', group_id: 99, group: agyGroup,
  status: 'active', quota: 0, quota_used: 0
} as unknown as ApiKey
const grokKey = {
  id: 102, name: 'My Grok Key', key: 'TEST_ONLY_GROK_KEY_VALUE', group_id: 100, group: grokGroup,
  status: 'active', quota: 0, quota_used: 0
} as unknown as ApiKey

function mockBackend(items: ApiKey[]) {
  http.get.mockReset().mockImplementation(async (url: string) => {
    if (url === '/keys') {
      return { data: { items, page: 1, pages: 1, total: items.length } }
    }
    if (url === '/groups/available') {
      return { data: [claudeGroup, codexGroup, agyGroup, grokGroup, geminiGroup] }
    }
    if (url === '/groups/rates') {
      return { data: {} }
    }
    return { data: null }
  })
}

describe('AOG switch-gated platform visibility regression', () => {
  it('switches off/absent: exposes zero Antigravity/Grok picker options or setup commands, while Codex works with --codex-only / -CodexOnly', async () => {
    expect(isAllowedPlatform('antigravity')).toBe(false)
    expect(isAllowedPlatform('grok')).toBe(false)
    expect(isAllowedPlatform('openai')).toBe(true)

    mockBackend([codexKey, agyKey, grokKey])

    const pinia = createPinia()
    setActivePinia(pinia)
    const appStore = useAppStore()
    appStore.settings = {
      site_name: 'AOG',
      api_base_url: 'https://gw.example.com'
    } as PublicSettings
    i18n.global.locale.value = 'zh'

    const w = mount(KeysView, {
      global: { plugins: [pinia, i18n], stubs: { RouterLink: true, Pager: true } }
    })
    await flushPromises()

    // Antigravity key shows connect-unsupported and zero setup commands.
    await w.get('[data-testid="key-connect-101"]').trigger('click')
    await flushPromises()
    expect(w.find('[data-testid="connect-unsupported"]').exists()).toBe(true)
    expect(w.find('pre').exists()).toBe(false)
    expect(w.text()).not.toContain('setup.sh')
    expect(w.text()).not.toContain('setup.ps1')
    expect(w.text()).not.toContain('--antigravity-only')

    // Grok key also shows connect-unsupported and zero setup commands.
    await w.get('[data-testid="key-connect-102"]').trigger('click')
    await flushPromises()
    expect(w.find('[data-testid="connect-unsupported"]').exists()).toBe(true)
    expect(w.find('pre').exists()).toBe(false)
    expect(w.text()).not.toContain('--grok-only')

    // Codex key generates --codex-only (unix) and -CodexOnly (Windows).
    await w.get('[data-testid="key-connect-100"]').trigger('click')
    await flushPromises()
    expect(w.find('[data-testid="connect-unsupported"]').exists()).toBe(false)
    expect(w.get('[data-testid="connect-install"] pre').text()).toContain("--codex-only --base-url 'https://gw.example.com'")
    const winTab = w.findAll('[role="tab"]').find((t) => t.text() === 'Windows')!
    await winTab.trigger('click')
    expect(w.get('[data-testid="connect-install"] pre').text()).toContain("-CodexOnly -BaseUrl 'https://gw.example.com'")

    // Create-key picker offers Claude and Codex only, excluding Antigravity, Grok and retired Gemini.
    const newBtn = w.findAll('button').find((b) => b.text().includes(i18n.global.t('keys.new')))
    expect(newBtn).toBeDefined()
    await newBtn!.trigger('click')
    await flushPromises()
    expect(w.findAll('[data-testid^=key-plan-platform-]').map((b) => b.text())).toEqual(['Claude Code', 'Codex'])
    expect(w.findAll('[data-testid="key-plan-option"]').some((o) => o.text().includes('Claude Std'))).toBe(true)
    await w.get('[data-testid="key-plan-platform-openai"]').trigger('click')
    const codexOptions = w.findAll('[data-testid="key-plan-option"]').map((o) => o.text())
    expect(codexOptions.some((label) => label.includes('Codex Std'))).toBe(true)
    expect(w.find('[data-testid="key-plan-platform-antigravity"]').exists()).toBe(false)
    expect(w.find('[data-testid="key-plan-platform-grok"]').exists()).toBe(false)
    expect(w.text()).not.toContain('AGY Self Use')
    expect(w.text()).not.toContain('Grok Std')
    expect(w.text()).not.toContain('Retired Gemini')
  })

  it('switches on: exposes Antigravity and Grok groups and generates --antigravity-only / -AntigravityOnly and --grok-only / -GrokOnly commands', async () => {
    mockBackend([agyKey, grokKey])

    const pinia = createPinia()
    setActivePinia(pinia)
    const appStore = useAppStore()
    appStore.settings = {
      site_name: 'AOG',
      api_base_url: 'https://gw.example.com',
      antigravity_user_visible_enabled: true,
      grok_user_visible_enabled: true
    } as PublicSettings
    i18n.global.locale.value = 'zh'

    const w = mount(KeysView, {
      global: { plugins: [pinia, i18n], stubs: { RouterLink: true, Pager: true } }
    })
    await flushPromises()

    // Antigravity ConnectPanel generates --antigravity-only / -AntigravityOnly.
    await w.get('[data-testid="key-connect-101"]').trigger('click')
    await flushPromises()
    expect(w.find('[data-testid="connect-unsupported"]').exists()).toBe(false)
    expect(w.get('[data-testid="connect-install"] pre').text()).toContain("--antigravity-only --base-url 'https://gw.example.com'")
    await w.findAll('[role="tab"]').find((t) => t.text() === 'Windows')!.trigger('click')
    expect(w.get('[data-testid="connect-install"] pre').text()).toContain("-AntigravityOnly -BaseUrl 'https://gw.example.com'")

    // Grok ConnectPanel generates --grok-only / -GrokOnly.
    await w.get('[data-testid="key-connect-102"]').trigger('click')
    await flushPromises()
    expect(w.find('[data-testid="connect-unsupported"]').exists()).toBe(false)
    expect(w.get('[data-testid="connect-install"] pre').text()).toContain("--grok-only --base-url 'https://gw.example.com'")
    await w.findAll('[role="tab"]').find((t) => t.text() === 'Windows')!.trigger('click')
    expect(w.get('[data-testid="connect-install"] pre').text()).toContain("-GrokOnly -BaseUrl 'https://gw.example.com'")

    // Create-key picker includes all four enabled platforms in PLATFORM_ORDER and still excludes retired Gemini.
    const newBtn = w.findAll('button').find((b) => b.text().includes(i18n.global.t('keys.new')))!
    await newBtn.trigger('click')
    await flushPromises()
    expect(w.findAll('[data-testid^=key-plan-platform-]').map((h) => h.text())).toEqual([
      'Claude Code',
      'Codex',
      'Antigravity',
      'Grok'
    ])
    await w.get('[data-testid="key-plan-platform-antigravity"]').trigger('click')
    expect(w.findAll('[data-testid="key-plan-option"]').some((o) => o.text().includes('AGY Self Use'))).toBe(true)
    await w.get('[data-testid="key-plan-platform-grok"]').trigger('click')
    expect(w.findAll('[data-testid="key-plan-option"]').some((o) => o.text().includes('Grok Std'))).toBe(true)
    expect(w.text()).not.toContain('Retired Gemini')
  })

  it('reactively updates available groups when publicSettings arrives after /groups/available', async () => {
    mockBackend([agyKey])

    const pinia = createPinia()
    setActivePinia(pinia)
    const appStore = useAppStore()
    appStore.settings = null
    i18n.global.locale.value = 'zh'

    const w = mount(KeysView, {
      global: { plugins: [pinia, i18n], stubs: { RouterLink: true, Pager: true } }
    })
    await flushPromises()

    // Before settings arrive: fail-closed (no Antigravity).
    const newBtn = w.findAll('button').find((b) => b.text().includes(i18n.global.t('keys.new')))!
    await newBtn.trigger('click')
    await flushPromises()
    expect(w.findAll('[data-testid="key-plan-option"]').some((o) => o.text().includes('AGY Self Use'))).toBe(false)

    // Settings arrive later enabling Antigravity: groups re-read and AGY platform appears.
    appStore.settings = {
      site_name: 'AOG',
      api_base_url: 'https://gw.example.com',
      antigravity_user_visible_enabled: true
    } as PublicSettings
    await flushPromises()
    await w.get('[data-testid="key-plan-platform-antigravity"]').trigger('click')
    expect(w.findAll('[data-testid="key-plan-option"]').some((o) => o.text().includes('AGY Self Use'))).toBe(true)
  })

  it('fails closed (connect-unsupported) when a bound key has an unresolved group or missing platform', async () => {
    const unresolvedBoundKey = {
      id: 103, name: 'Unresolved Key', key: 'TEST_ONLY_UNRESOLVED_KEY', group_id: 777, group: undefined,
      status: 'active', quota: 0, quota_used: 0
    } as unknown as ApiKey
    const missingPlatformKey = {
      id: 104, name: 'No Platform Key', key: 'TEST_ONLY_NOPLAT_KEY', group_id: 778,
      group: { id: 778, name: 'Mystery', status: 'active', rate_multiplier: 1 },
      status: 'active', quota: 0, quota_used: 0
    } as unknown as ApiKey

    mockBackend([unresolvedBoundKey, missingPlatformKey])

    const pinia = createPinia()
    setActivePinia(pinia)
    useAppStore().settings = { site_name: 'AOG', api_base_url: 'https://gw.example.com' } as PublicSettings
    i18n.global.locale.value = 'zh'

    const w = mount(KeysView, {
      global: { plugins: [pinia, i18n], stubs: { RouterLink: true, Pager: true } }
    })
    await flushPromises()

    for (const id of [103, 104]) {
      await w.get(`[data-testid="key-connect-${id}"]`).trigger('click')
      await flushPromises()
      expect(w.find('[data-testid="connect-unsupported"]').exists()).toBe(true)
      expect(w.find('pre').exists()).toBe(false)
      expect(w.text()).not.toContain('setup.sh')
      expect(w.text()).not.toContain('setup.ps1')
    }
    expect(w.findAll('[data-testid="key-platform-badge"]')).toHaveLength(0)
  })

  it('preserves an in-flight initial group list when a visibility-triggered refresh fails', async () => {
    let resolveInitial!: (v: { data: Group[] }) => void
    let rejectRefresh!: (e: unknown) => void
    let groupCall = 0

    http.get.mockReset().mockImplementation((url: string) => {
      if (url === '/keys') {
        return Promise.resolve({ data: { items: [], page: 1, pages: 1, total: 0 } })
      }
      if (url === '/groups/rates') {
        return Promise.resolve({ data: {} })
      }
      if (url === '/groups/available') {
        groupCall++
        if (groupCall === 1) {
          return new Promise((res) => {
            resolveInitial = res
          })
        }
        return new Promise((_res, rej) => {
          rejectRefresh = rej
        })
      }
      return Promise.resolve({ data: null })
    })

    const pinia = createPinia()
    setActivePinia(pinia)
    const appStore = useAppStore()
    appStore.settings = null
    i18n.global.locale.value = 'zh'

    const w = mount(KeysView, {
      global: { plugins: [pinia, i18n], stubs: { RouterLink: true, Pager: true } }
    })
    await flushPromises()
    expect(groupCall).toBe(1)

    // Public settings arrive while initial /groups/available is still in flight, triggering a second read.
    appStore.settings = {
      site_name: 'AOG',
      api_base_url: 'https://gw.example.com',
      antigravity_user_visible_enabled: true
    } as PublicSettings
    await flushPromises()
    expect(groupCall).toBe(2)

    // Second read fails; initial read succeeds and must still populate available plans.
    rejectRefresh({ status: 503, message: 'unavailable' })
    resolveInitial({ data: [claudeGroup, codexGroup] })
    await flushPromises()

    const newBtn = w.findAll('button').find((b) => b.text().includes(i18n.global.t('keys.new')))!
    expect(newBtn.attributes('disabled')).toBeUndefined()
    await newBtn.trigger('click')
    await flushPromises()
    expect(w.findAll('[data-testid^=key-plan-platform-]').map((b) => b.text())).toEqual(['Claude Code', 'Codex'])
    expect(w.findAll('[data-testid="key-plan-option"]').some((o) => o.text().includes('Claude Std'))).toBe(true)
    await w.get('[data-testid="key-plan-platform-openai"]').trigger('click')
    expect(w.findAll('[data-testid="key-plan-option"]').some((o) => o.text().includes('Codex Std'))).toBe(true)
  })
})
