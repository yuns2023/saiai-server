import { beforeEach, describe, expect, it } from 'vitest'
import { mount, RouterLinkStub } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { i18n } from '@/i18n'
import { useAppStore } from '@/stores/app'
import type { PublicSettings } from '@/types'
import { EARNING_FREEZE_DAYS, OWNER_SHARE_PERCENT, PAYOUT_MIN_USD, PLATFORM_CUT_PERCENT, TERMS_LAST_UPDATED } from '@/lib/siteFacts'
import TermsView from '../TermsView.vue'

function mountTerms() {
  const pinia = createPinia()
  setActivePinia(pinia)
  useAppStore().settings = { site_name: 'CCYou.dev' } as PublicSettings
  return mount(TermsView, { global: { plugins: [pinia, i18n], stubs: { RouterLink: RouterLinkStub } } })
}

// Withdrawal is allowed since owner payouts went live (USDT on Solana, 2026-12-06).
const FORBIDDEN = /cash.?out|refund|status page|Alipay|WeChat|\bSLA\b|loyalty|unchanged|退款|状态页|支付宝/i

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

  it('states that earnings can be withdrawn as USDT on Solana, with the minimum from the single source', () => {
    const en = mountTerms().find('main').text()
    expect(en).toContain(`withdraw them to your own wallet`)
    expect(en).toContain(`USDT on Solana only, at least $${PAYOUT_MIN_USD} per withdrawal`)
    i18n.global.locale.value = 'zh'
    const zh = mountTerms().find('main').text()
    expect(zh).toContain(`提现到你自己的钱包`)
    expect(zh).toContain(`Solana 上的 USDT`)
    expect(zh).toContain(`每笔最低 $${PAYOUT_MIN_USD}`)
    expect(PAYOUT_MIN_USD).toBe(10)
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

  it('covers upstream providers across platforms rather than Anthropic alone in both user and owner terms', () => {
    const en = mountTerms().find('main').text()
    expect(en).toContain('official APIs')
    expect(en).toContain('upstream providers')
    expect(en).toContain('The upstream provider may limit or suspend any shared account')
    expect(en).not.toContain('Anthropic')
    i18n.global.locale.value = 'zh'
    const zh = mountTerms().find('main').text()
    expect(zh).toContain('各家官方接口')
    expect(zh).toContain('上游服务商')
    expect(zh).not.toContain('Anthropic')
    expect(TERMS_LAST_UPDATED).toBe('2027-01-02')
  })
})
