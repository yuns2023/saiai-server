import { afterEach, describe, expect, it } from 'vitest'
import { enableAutoUnmount, mount, RouterLinkStub } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { i18n } from '@/i18n'
import { useAppStore } from '@/stores/app'
import NotFoundView from '../NotFoundView.vue'

enableAutoUnmount(afterEach)

describe('NotFoundView', () => {
  it('keeps the home link accessible even when public settings failed to load', () => {
    const pinia = createPinia()
    setActivePinia(pinia)
    useAppStore().settingsFailed = true
    i18n.global.locale.value = 'zh'
    const w = mount(NotFoundView, { global: { plugins: [pinia, i18n], stubs: { RouterLink: RouterLinkStub } } })
    expect(w.text()).toContain('页面不存在')
    expect(w.text()).not.toContain('站点配置加载失败')
    expect(w.findAllComponents(RouterLinkStub).map((l) => l.props('to'))).toContain('/')
  })
})
