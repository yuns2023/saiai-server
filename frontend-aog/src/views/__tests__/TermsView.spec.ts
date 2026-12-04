import { beforeEach, describe, expect, it } from 'vitest'
import { mount, RouterLinkStub } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { i18n } from '@/i18n'
import { useAppStore } from '@/stores/app'
import type { PublicSettings } from '@/types'
import { EARNING_FREEZE_DAYS, OWNER_SHARE_PERCENT, PLATFORM_CUT_PERCENT, TERMS_LAST_UPDATED } from '@/lib/siteFacts'
import TermsView from '../TermsView.vue'

function mountTerms() {
  const pinia = createPinia()
  setActivePinia(pinia)
  useAppStore().settings = { site_name: 'CCYou.dev' } as PublicSettings
  return mount(TermsView, { global: { plugins: [pinia, i18n], stubs: { RouterLink: RouterLinkStub } } })
}

const FORBIDDEN = /withdraw|cash.?out|refund|status page|Alipay|WeChat|\bSLA\b|loyalty|unchanged|提现|退款|状态页|支付宝/i

describe('TermsView', () => {
  beforeEach(() => {
    i18n.global.locale.value = 'en'
  })

  it('renders without a signed-in user and shows both sections', () => {
    const w = mountTerms()
    expect(w.find('main').text()).toContain('For users')
    expect(w.find('main').text()).toContain('For account owners')
  })

  it('states the owner share, platform cut and hold once, from the single source', () => {
    const text = mountTerms().find('main').text()
    expect(text).toContain(`${OWNER_SHARE_PERCENT}%`)
    expect(text).toContain(`${PLATFORM_CUT_PERCENT}%`)
    expect(text).toContain(`${EARNING_FREEZE_DAYS} days`)
    expect(OWNER_SHARE_PERCENT).toBe(80)
    expect(EARNING_FREEZE_DAYS).toBe(7)
  })

  it('shows a last-updated date', () => {
    expect(mountTerms().find('main').text()).toContain(TERMS_LAST_UPDATED)
  })

  it('makes no forbidden claim', () => {
    for (const locale of ['en', 'zh'] as const) {
      i18n.global.locale.value = locale
      expect(mountTerms().text()).not.toMatch(FORBIDDEN)
    }
  })

  it('has no CJK in the English page body', () => {
    expect(mountTerms().find('main').text()).not.toMatch(/[一-鿿]/)
  })

  it('does not claim requests are sent unchanged', () => {
    expect(mountTerms().find('main').text()).not.toMatch(/unchanged/i)
  })
})
