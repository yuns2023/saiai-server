import { beforeEach, describe, expect, it } from 'vitest'
import { mount, RouterLinkStub } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { i18n } from '@/i18n'
import { useAppStore } from '@/stores/app'
import type { PublicSettings } from '@/types'
import { EARNING_FREEZE_DAYS, OWNER_SHARE_PERCENT, PAYOUT_MIN_USD } from '@/lib/siteFacts'
import FaqView from '../FaqView.vue'

function mountFaq(extra: Partial<PublicSettings> = {}) {
  const pinia = createPinia()
  setActivePinia(pinia)
  useAppStore().settings = { site_name: 'CCYou.dev', ...extra } as PublicSettings
  return mount(FaqView, { global: { plugins: [pinia, i18n], stubs: { RouterLink: RouterLinkStub } } })
}

// Withdrawal is allowed since owner payouts went live (USDT on Solana, 2026-12-06).
const FORBIDDEN = /cash.?out|refund|status page|Alipay|WeChat|\bSLA\b|loyalty|unchanged|退款|状态页|支付宝/i

describe('FaqView', () => {
  beforeEach(() => {
    i18n.global.locale.value = 'en'
  })

  it('renders without a signed-in user and shows seven questions (four for users, three for owners)', () => {
    const w = mountFaq()
    expect(w.findAll('dt')).toHaveLength(7)
    expect(w.find('main').text()).toContain('For users')
    expect(w.find('main').text()).toContain('For account owners')
    expect(w.find('main').text()).toContain('Claude Code, Codex')
    expect(w.find('main').text()).toContain('aitp ui')
    expect(w.find('main').text()).not.toContain('Antigravity')
    expect(w.find('main').text()).not.toContain('Grok')

    const allTools = mountFaq({ antigravity_user_visible_enabled: true, grok_user_visible_enabled: true })
    expect(allTools.find('main').text()).toContain('Claude Code, Codex, Antigravity, Grok')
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

  it('states the earnings figures and supported hosting platforms dynamically from the single source', () => {
    const text = mountFaq().find('main').text()
    expect(text).toContain('You can host and share Claude Code, Codex subscriptions.')
    expect(text).toContain(`${OWNER_SHARE_PERCENT}%`)
    expect(text).toContain(`${EARNING_FREEZE_DAYS} days`)
    const allTools = mountFaq({ antigravity_user_visible_enabled: true, grok_user_visible_enabled: true }).find('main').text()
    expect(allTools).toContain('You can host and share Claude Code, Codex, Antigravity, Grok subscriptions.')
    i18n.global.locale.value = 'zh'
    expect(mountFaq().find('main').text()).toContain('当前支持托管与共享 Claude Code、Codex 订阅号。')
  })

  it('states that earnings can be withdrawn as USDT on Solana, with the minimum from the single source', () => {
    const en = mountFaq().find('main').text()
    expect(en).toContain(`withdraw them to your own wallet`)
    expect(en).toContain(`USDT on Solana only, at least $${PAYOUT_MIN_USD} per withdrawal`)
    i18n.global.locale.value = 'zh'
    const zh = mountFaq().find('main').text()
    expect(zh).toContain(`提现到你自己的钱包`)
    expect(zh).toContain(`Solana 上的 USDT`)
    expect(zh).toContain(`每笔最低 $${PAYOUT_MIN_USD}`)
    expect(PAYOUT_MIN_USD).toBe(10)
  })

  it('makes no forbidden claim', () => {
    for (const locale of ['en', 'zh'] as const) {
      i18n.global.locale.value = locale
      expect(mountFaq().text()).not.toMatch(FORBIDDEN)
    }
  })

  it('without a community link: no help question and no group line under the error answer', () => {
    for (const extra of [{}, { community_url: '' }, { community_url: 'http://t.me/x' }]) {
      const w = mountFaq(extra)
      expect(w.find('[data-testid=faq-help]').exists()).toBe(false)
      expect(w.find('main').findAll('a')).toHaveLength(0)
      expect(w.find('main').text()).not.toMatch(/Telegram/)
    }
  })

  it('with a community link: a "Where can I get help?" answer and a line under the error-message answer', () => {
    const url = 'https://t.me/ccyou'
    const w = mountFaq({ community_url: url })
    expect(w.findAll('dt')).toHaveLength(8)
    const help = w.get('[data-testid=faq-help]')
    expect(help.get('dt').text()).toBe('Where can I get help?')
    expect(help.get('dd').text()).toBe('Ask in our Telegram group.')
    const errors = w.findAll('dl div').find((d) => /No available accounts/.test(d.find('dt').text()))!
    expect(errors.get('dd').text()).toMatch(/retry in a few minutes\. Still stuck\? Ask in our Telegram group\.$/)
    for (const a of w.find('main').findAll('a')) {
      expect(a.attributes('href')).toBe(url)
      expect(a.attributes('target')).toBe('_blank')
      expect(a.attributes('rel')).toBe('noopener noreferrer')
    }
    expect(w.find('main').findAll('a')).toHaveLength(2)
    i18n.global.locale.value = 'zh'
    expect(mountFaq({ community_url: url }).get('[data-testid=faq-help] dt').text()).toBe('在哪里可以得到帮助？')
    const zhErrors = mountFaq({ community_url: url }).findAll('dl div')[0].get('dd').text()
    expect(zhErrors).toMatch(/再重试。还是不行？到 Telegram 群里问问。$/)
  })

  it('has no CJK in the English page body', () => {
    expect(mountFaq().find('main').text()).not.toMatch(/[一-鿿]/)
  })
})
