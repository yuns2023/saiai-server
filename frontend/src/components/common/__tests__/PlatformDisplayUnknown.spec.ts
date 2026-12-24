import { afterEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'

vi.mock('vue-i18n', async () => ({
  ...(await vi.importActual<typeof import('vue-i18n')>('vue-i18n')),
  useI18n: () => ({ t: (key: string) => key })
}))

import PlatformTypeBadge from '../PlatformTypeBadge.vue'
import GroupBadge from '../GroupBadge.vue'
import GroupOptionItem from '../GroupOptionItem.vue'
import PlatformIcon from '../PlatformIcon.vue'
import { antigravityPlatformEnabled, antigravityUserVisibleEnabled } from '@/utils/platforms'

// Historic rows may still carry a retired platform (gemini / antigravity / sora) or one
// this UI has never heard of. Display components must render them, never crash or hide.
const UNKNOWN = ['gemini', 'antigravity', 'sora', 'some-future-platform']

describe('platform display with retired / unknown platforms', () => {
  it.each(UNKNOWN)('PlatformTypeBadge shows %s as raw text with neutral colors', (platform) => {
    const w = mount(PlatformTypeBadge, { props: { platform, type: 'oauth' }, global: { stubs: { Icon: true } } })
    expect(w.text()).toContain(platform)
    expect(w.text()).toContain('OAuth')
    expect(w.html()).toContain('bg-gray-100')
    // The generic icon is used (no retired-brand artwork).
    expect(w.findComponent(PlatformIcon).exists()).toBe(true)
  })

  it('PlatformTypeBadge keeps the known labels', () => {
    expect(mount(PlatformTypeBadge, { props: { platform: 'anthropic', type: 'apikey' }, global: { stubs: { Icon: true } } }).text()).toContain('Anthropic')
    expect(mount(PlatformTypeBadge, { props: { platform: 'openai', type: 'oauth' }, global: { stubs: { Icon: true } } }).text()).toContain('OpenAI')
  })

  it('PlatformTypeBadge renders an empty platform without crashing', () => {
    const w = mount(PlatformTypeBadge, { props: { platform: '', type: 'apikey' }, global: { stubs: { Icon: true } } })
    expect(w.text()).toContain('—')
  })

  it.each(UNKNOWN)('GroupBadge renders a %s group with its name, the raw platform as title and neutral colors', (platform) => {
    const w = mount(GroupBadge, { props: { name: 'legacy group', platform, rateMultiplier: 1 } })
    expect(w.text()).toContain('legacy group')
    expect(w.text()).toContain('1x')
    expect(w.attributes('title')).toBe(platform)
    expect(w.attributes('data-platform')).toBe(platform)
    expect(w.classes()).toContain('bg-gray-100')
  })

  it('GroupBadge keeps the platform colors for supported platforms and no title', () => {
    const w = mount(GroupBadge, { props: { name: 'claude', platform: 'anthropic' } })
    expect(w.classes()).toContain('bg-amber-50')
    expect(w.attributes('title')).toBeUndefined()
  })

  it.each(UNKNOWN)('GroupOptionItem renders a %s group', (platform) => {
    const w = mount(GroupOptionItem, { props: { name: 'legacy group', platform, rateMultiplier: 2 } })
    expect(w.text()).toContain('legacy group')
    expect(w.text()).toContain('2x')
  })

  it.each(UNKNOWN)('PlatformIcon falls back to the generic icon for %s', (platform) => {
    const generic = mount(PlatformIcon, { props: { platform: 'definitely-unknown' } }).html()
    expect(mount(PlatformIcon, { props: { platform } }).html()).toBe(generic)
  })
})

describe('Antigravity display visibility scope isolation', () => {
  afterEach(() => {
    antigravityPlatformEnabled.value = false
    antigravityUserVisibleEnabled.value = false
  })

  it('keeps user scope hidden when only admin switch is enabled', () => {
    antigravityPlatformEnabled.value = true
    antigravityUserVisibleEnabled.value = false

    expect(mount(PlatformIcon, { props: { platform: 'antigravity', scope: 'admin' } }).find('[data-platform-icon="antigravity"]').exists()).toBe(true)
    expect(mount(PlatformIcon, { props: { platform: 'antigravity', scope: 'user' } }).find('[data-platform-icon="antigravity"]').exists()).toBe(false)

    expect(mount(GroupBadge, { props: { name: 'AGY', platform: 'antigravity', scope: 'admin' } }).classes()).toContain('bg-sky-50')
    expect(mount(GroupBadge, { props: { name: 'AGY', platform: 'antigravity', scope: 'user' } }).classes()).toContain('bg-gray-100')

    expect(mount(PlatformTypeBadge, { props: { platform: 'antigravity', type: 'oauth', scope: 'admin' }, global: { stubs: { Icon: true } } }).text()).toContain('Antigravity')
    expect(mount(PlatformTypeBadge, { props: { platform: 'antigravity', type: 'oauth', scope: 'user' }, global: { stubs: { Icon: true } } }).text()).toContain('antigravity')

    expect(mount(GroupOptionItem, { props: { name: 'AGY', platform: 'antigravity', rateMultiplier: 1, scope: 'admin' } }).html()).toContain('bg-sky-50')
    expect(mount(GroupOptionItem, { props: { name: 'AGY', platform: 'antigravity', rateMultiplier: 1, scope: 'user' } }).html()).toContain('bg-gray-100')
  })

  it('keeps admin scope hidden when only user public visibility is enabled', () => {
    antigravityPlatformEnabled.value = false
    antigravityUserVisibleEnabled.value = true

    expect(mount(PlatformIcon, { props: { platform: 'antigravity', scope: 'user' } }).find('[data-platform-icon="antigravity"]').exists()).toBe(true)
    expect(mount(PlatformIcon, { props: { platform: 'antigravity', scope: 'admin' } }).find('[data-platform-icon="antigravity"]').exists()).toBe(false)

    expect(mount(GroupBadge, { props: { name: 'AGY', platform: 'antigravity', scope: 'user' } }).classes()).toContain('bg-sky-50')
    expect(mount(GroupBadge, { props: { name: 'AGY', platform: 'antigravity', scope: 'admin' } }).classes()).toContain('bg-gray-100')
  })
})
