import { beforeEach, describe, expect, it } from 'vitest'
import { mount, RouterLinkStub } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { i18n } from '@/i18n'
import { useAppStore } from '@/stores/app'
import type { PublicSettings } from '@/types'
import { EARNING_FREEZE_DAYS, OWNER_SHARE_PERCENT } from '@/lib/siteFacts'
import FaqView from '../FaqView.vue'

function mountFaq() {
  const pinia = createPinia()
  setActivePinia(pinia)
  useAppStore().settings = { site_name: 'CCYou.dev' } as PublicSettings
  return mount(FaqView, { global: { plugins: [pinia, i18n], stubs: { RouterLink: RouterLinkStub } } })
}

const FORBIDDEN = /withdraw|cash.?out|refund|status page|Alipay|WeChat|\bSLA\b|loyalty|unchanged|提现|退款|状态页|支付宝/i

describe('FaqView', () => {
  beforeEach(() => {
    i18n.global.locale.value = 'en'
  })

  it('renders without a signed-in user and shows six questions (three per role)', () => {
    const w = mountFaq()
    expect(w.findAll('dt')).toHaveLength(6)
    expect(w.find('main').text()).toContain('For users')
    expect(w.find('main').text()).toContain('For account owners')
  })

  it('answers that failed requests are not billed, on the right question', () => {
    const items = mountFaq().findAll('dl div')
    const billing = items.find((d) => /failed requests/i.test(d.find('dt').text()))
    expect(billing, 'a question about failed requests').toBeTruthy()
    const answer = billing!.find('dd').text()
    expect(answer).toMatch(/^No\b/)
    // The answer must not over-promise: it states the cancel/disconnect caveat.
    expect(answer).toMatch(/cancel or disconnect/i)
    expect(answer).toMatch(/not billed/i)
  })

  it('states the earnings figures from the single source', () => {
    const text = mountFaq().find('main').text()
    expect(text).toContain(`${OWNER_SHARE_PERCENT}%`)
    expect(text).toContain(`${EARNING_FREEZE_DAYS} days`)
  })

  it('makes no forbidden claim', () => {
    for (const locale of ['en', 'zh'] as const) {
      i18n.global.locale.value = locale
      expect(mountFaq().text()).not.toMatch(FORBIDDEN)
    }
  })

  it('has no CJK in the English page body', () => {
    expect(mountFaq().find('main').text()).not.toMatch(/[一-鿿]/)
  })
})
