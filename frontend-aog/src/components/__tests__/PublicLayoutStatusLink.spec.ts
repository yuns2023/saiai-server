import { beforeEach, describe, expect, it } from 'vitest'
import { mount, RouterLinkStub } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { i18n } from '@/i18n'
import { useAppStore } from '@/stores/app'
import type { PublicSettings } from '@/types'
import PublicLayout from '../PublicLayout.vue'

function footerTargets(settings: Partial<PublicSettings> | null) {
  const pinia = createPinia()
  setActivePinia(pinia)
  useAppStore().settings = settings as PublicSettings | null
  const w = mount(PublicLayout, { global: { plugins: [pinia, i18n], stubs: { RouterLink: RouterLinkStub } } })
  return w.find('footer').findAllComponents(RouterLinkStub).map((l) => [l.props('to'), l.text()])
}

describe('PublicLayout status link', () => {
  beforeEach(() => {
    i18n.global.locale.value = 'en'
  })

  it('is hidden when the setting is absent, false or not literally true', () => {
    for (const s of [null, { site_name: 'x' }, { status_page_enabled: false }, { status_page_enabled: 'true' as unknown as boolean }]) {
      expect(footerTargets(s).map((x) => x[0])).not.toContain('/status')
    }
  })

  it('is shown when status_page_enabled is true', () => {
    expect(footerTargets({ status_page_enabled: true })).toContainEqual(['/status', 'Status'])
    i18n.global.locale.value = 'zh'
    expect(footerTargets({ status_page_enabled: true })).toContainEqual(['/status', '状态'])
  })

  it('renders contact info without an extra space after the full-width Chinese colon', () => {
    const pinia = createPinia()
    setActivePinia(pinia)
    useAppStore().settings = { contact_info: 'help@ccyou.dev' } as PublicSettings
    i18n.global.locale.value = 'zh'
    const zh = mount(PublicLayout, { global: { plugins: [pinia, i18n], stubs: { RouterLink: RouterLinkStub } } })
    expect(zh.find('footer').text()).toContain('联系方式：help@ccyou.dev')
    expect(zh.find('footer').text()).not.toContain('联系方式： help@ccyou.dev')

    i18n.global.locale.value = 'en'
    const en = mount(PublicLayout, { global: { plugins: [pinia, i18n], stubs: { RouterLink: RouterLinkStub } } })
    expect(en.find('footer').text()).toContain('Contact: help@ccyou.dev')
  })
})
