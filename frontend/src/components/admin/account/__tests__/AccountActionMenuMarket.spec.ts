import { afterEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import AccountActionMenu from '../AccountActionMenu.vue'
import type { Account } from '@/types'
import { antigravityPlatformEnabled, grokPlatformEnabled } from '@/utils/platforms'

vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))

const mountMenu = (account: Partial<Account>) =>
  mount(AccountActionMenu, {
    props: { show: true, position: { top: 0, left: 0 }, account: { id: 1, name: 'a', platform: 'anthropic', type: 'setup-token', status: 'active', ...account } as Account },
    global: { stubs: { Teleport: true, Icon: true } }
  })

afterEach(() => {
  antigravityPlatformEnabled.value = false
  grokPlatformEnabled.value = false
})

describe('AccountActionMenu sharing entry', () => {
  it('shows 共享设置 for owned accounts on enabled market-supported platforms and hides otherwise', async () => {
    expect(mountMenu({ owner_user_id: null }).find('[data-testid=menu-market]').exists()).toBe(false)
    const w = mountMenu({ owner_user_id: 7 })
    await w.get('[data-testid=menu-market]').trigger('click')
    expect(w.emitted('market')?.[0]?.[0]).toMatchObject({ id: 1 })
    expect(w.emitted('close')).toBeTruthy()

    // OpenAI owned account shows 共享设置; unowned does not.
    const oai = mountMenu({ owner_user_id: 7, platform: 'openai', type: 'oauth' })
    expect(oai.find('[data-testid=menu-market]').exists()).toBe(true)
    await oai.get('[data-testid=menu-market]').trigger('click')
    expect(oai.emitted('market')?.[0]?.[0]).toMatchObject({ platform: 'openai' })
    expect(mountMenu({ owner_user_id: null, platform: 'openai', type: 'oauth' }).find('[data-testid=menu-market]').exists()).toBe(false)

    // Antigravity & Grok follow their platform switches; even accounts missing markers can open the modal to view eligibility.
    expect(mountMenu({ owner_user_id: 7, platform: 'antigravity', type: 'oauth' }).find('[data-testid=menu-market]').exists()).toBe(false)
    expect(mountMenu({ owner_user_id: 7, platform: 'grok', type: 'oauth' }).find('[data-testid=menu-market]').exists()).toBe(false)

    antigravityPlatformEnabled.value = true
    grokPlatformEnabled.value = true
    expect(mountMenu({ owner_user_id: 7, platform: 'antigravity', type: 'oauth' }).find('[data-testid=menu-market]').exists()).toBe(true)
    expect(mountMenu({ owner_user_id: 7, platform: 'grok', type: 'oauth' }).find('[data-testid=menu-market]').exists()).toBe(true)
    expect(mountMenu({ owner_user_id: null, platform: 'grok', type: 'oauth' }).find('[data-testid=menu-market]').exists()).toBe(false)

    // Retired platforms never show 共享设置.
    expect(mountMenu({ owner_user_id: 7, platform: 'gemini', type: 'oauth' }).find('[data-testid=menu-market]').exists()).toBe(false)
  })

  it('offers set-owner on manageable Antigravity and Grok accounts when their platform switches are on', () => {
    const agyMarked = { platform: 'antigravity', type: 'oauth', credentials: { agy_v2: true } } as Partial<Account>
    const grokMarked = { platform: 'grok', type: 'oauth', credentials: { grok_v1: true } } as Partial<Account>
    expect(mountMenu(agyMarked).find('[data-testid=menu-set-owner]').exists()).toBe(false)
    expect(mountMenu(grokMarked).find('[data-testid=menu-set-owner]').exists()).toBe(false)

    antigravityPlatformEnabled.value = true
    grokPlatformEnabled.value = true
    expect(mountMenu(agyMarked).find('[data-testid=menu-set-owner]').exists()).toBe(true)
    expect(mountMenu(grokMarked).find('[data-testid=menu-set-owner]').exists()).toBe(true)
    expect(mountMenu({ platform: 'antigravity', type: 'oauth', credentials: {} }).find('[data-testid=menu-set-owner]').exists()).toBe(false)
    expect(mountMenu({ platform: 'grok', type: 'oauth', credentials: {} }).find('[data-testid=menu-set-owner]').exists()).toBe(false)
  })

  it('offers 账号类型 on manageable hosted-platform accounts (with or without owner) and hides on unsupported or read-only rows', async () => {
    const w = mountMenu({ owner_user_id: null })
    await w.get('[data-testid=menu-plan-kind]').trigger('click')
    expect(w.emitted('plan-kind')?.[0]?.[0]).toMatchObject({ id: 1 })
    expect(w.emitted('close')).toBeTruthy()
    expect(mountMenu({ owner_user_id: 7 }).find('[data-testid=menu-plan-kind]').exists()).toBe(true)
    expect(mountMenu({ platform: 'openai', type: 'oauth' }).find('[data-testid=menu-plan-kind]').exists()).toBe(true)

    const agyMarked = { platform: 'antigravity', type: 'oauth', credentials: { agy_v2: true } } as Partial<Account>
    const grokMarked = { platform: 'grok', type: 'oauth', credentials: { grok_v1: true } } as Partial<Account>
    // Switches off: Antigravity and Grok stay read-only.
    expect(mountMenu(agyMarked).find('[data-testid=menu-plan-kind]').exists()).toBe(false)
    expect(mountMenu(grokMarked).find('[data-testid=menu-plan-kind]').exists()).toBe(false)

    antigravityPlatformEnabled.value = true
    grokPlatformEnabled.value = true
    expect(mountMenu(agyMarked).find('[data-testid=menu-plan-kind]').exists()).toBe(true)
    expect(mountMenu(grokMarked).find('[data-testid=menu-plan-kind]').exists()).toBe(true)
    // Unmarked legacy Antigravity/Grok and retired platforms stay hidden.
    expect(mountMenu({ platform: 'antigravity', type: 'oauth', credentials: {} }).find('[data-testid=menu-plan-kind]').exists()).toBe(false)
    expect(mountMenu({ platform: 'grok', type: 'oauth', credentials: {} }).find('[data-testid=menu-plan-kind]').exists()).toBe(false)
    expect(mountMenu({ platform: 'gemini', type: 'oauth' }).find('[data-testid=menu-plan-kind]').exists()).toBe(false)
  })
})
