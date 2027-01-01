import { beforeEach, describe, expect, it } from 'vitest'
import { mount, RouterLinkStub } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { i18n } from '@/i18n'
import { useAppStore } from '@/stores/app'
import { useAuthStore } from '@/stores/auth'
import type { PublicSettings, User } from '@/types'
import { FABLE_RATE_MULTIPLIER } from '@/lib/siteFacts'
import LandingView from '../LandingView.vue'

function mountLanding(settings: Partial<PublicSettings>, signedIn = false) {
  const pinia = createPinia()
  setActivePinia(pinia)
  useAppStore().settings = settings as PublicSettings
  if (signedIn) {
    const auth = useAuthStore()
    auth.token = 'token'
    auth.user = { id: 1, email: 'a@b.c' } as User
  }
  return mount(LandingView, { global: { plugins: [pinia, i18n], stubs: { RouterLink: RouterLinkStub } } })
}

describe('LandingView', () => {
  beforeEach(() => {
    i18n.global.locale.value = 'zh'
  })

  it('takes the headline from the visitor language, not from site_subtitle', () => {
    const w = mountLanding({ site_name: 'CCYou.dev', site_subtitle: '你的 Claude Code 专属入口', registration_enabled: true })
    expect(w.find('h1').text()).toBe('用官方客户端，接入 Claude Code 等多款工具')
    expect(w.findAll('h1 span.whitespace-nowrap').map((x) => x.text())).toEqual(['Claude Code'])
    i18n.global.locale.value = 'en'
    const en = mountLanding({ site_subtitle: '你的 Claude Code 专属入口', registration_enabled: true })
    expect(en.find('h1').text()).toBe('Official clients for Claude Code and more, on one balance')
    expect(en.findAll('h1 span.whitespace-nowrap').map((x) => x.text())).toEqual(['Claude Code'])
    expect(en.find('main').text()).not.toMatch(/[\u4e00-\u9fff]/)
  })

  it('states the price range with a worked example and the Fable multiplier', () => {
    const w = mountLanding({ registration_enabled: true })
    expect(w.find('[data-testid=landing-sub]').text()).toBe('当前支持 Claude Code · Codex，共享同一账户余额。Claude 共享市场按官方价 3%–30% 计费，官方价 $100 的用量在这里花 $3–$30。')
    expect(w.find('[data-testid=landing-sub] span.whitespace-nowrap').text()).toBe('$3–$30')
    expect(w.find('[data-testid=landing-price-note]').text()).toContain(`Fable 系列模型按 ${FABLE_RATE_MULTIPLIER} 倍计`)
    i18n.global.locale.value = 'en'
    const en = mountLanding({ registration_enabled: true })
    expect(en.find('[data-testid=landing-sub]').text()).toBe(
      'Supports Claude Code · Codex on one account balance. The Claude sharing market is priced at 3–30% of the official price: usage worth $100 at the official price costs $3–$30 here.'
    )
    expect(en.find('[data-testid=landing-price-note]').text()).toBe(
      "In the Claude sharing market, owners set the price in that range and your key's max price is the highest owner price you accept; Fable models count ×2.5. Other tools bill at their plan rates."
    )
    expect(en.find('[data-testid=landing-use]').text()).toContain('prompts passed through as-is, nothing injected')
    expect(en.find('[data-testid=landing-share]').text()).toContain('withdraw them to your wallet (USDT on Solana, from $10)')
    i18n.global.locale.value = 'zh'
    expect(mountLanding({ registration_enabled: true }).find('[data-testid=landing-share]').text()).toContain('或提现到你的钱包（Solana 上的 USDT，每笔 $10 起）')
  })

  it('dynamically lists Antigravity and Grok only when their visibility switches are enabled', () => {
    const off = mountLanding({ registration_enabled: true })
    expect(off.get('[data-testid=landing-tools]').text()).toBe('Claude Code · Codex')
    expect(off.text()).not.toContain('Antigravity')
    expect(off.text()).not.toContain('Grok')

    const agyOnly = mountLanding({ registration_enabled: true, antigravity_user_visible_enabled: true })
    expect(agyOnly.get('[data-testid=landing-tools]').text()).toBe('Claude Code · Codex · Antigravity')
    expect(agyOnly.text()).not.toContain('Grok')

    const both = mountLanding({ registration_enabled: true, antigravity_user_visible_enabled: true, grok_user_visible_enabled: true })
    expect(both.get('[data-testid=landing-tools]').text()).toBe('Claude Code · Codex · Antigravity · Grok')
  })

  // The Fable multiplier applies on every buyer tier (siteFacts); the signed-out page has no per-plan data, so
  // the note must not name plans: a typed plan list drifts from the groups (it once said "Max and Ultra" only).
  it('states the Fable multiplier from siteFacts without naming any plan', () => {
    for (const locale of ['zh', 'en'] as const) {
      i18n.global.locale.value = locale
      const note = mountLanding({ registration_enabled: true }).get('[data-testid=landing-price-note]').text()
      expect(note, locale).toContain(String(FABLE_RATE_MULTIPLIER))
      expect(note, locale).not.toMatch(/\b(Pro|Standard|Max|Premium|Ultra)\b/)
    }
  })

  it('shows one card for users and one for account owners', () => {
    for (const locale of ['zh', 'en'] as const) {
      i18n.global.locale.value = locale
      const w = mountLanding({ registration_enabled: true })
      expect(w.find('[data-testid=landing-use]').findAll('li')).toHaveLength(3)
      expect(w.find('[data-testid=landing-share]').findAll('li')).toHaveLength(3)
      expect(w.find('[data-testid=landing-share]').text()).toContain('80%')
      expect(w.find('[data-testid=landing-share]').text()).toMatch(/USDT.*Solana|Solana.*USDT/)
      expect(w.find('[data-testid=landing-share]').text()).toContain('$10')
      expect(w.find('[data-testid=landing-share]').text()).toMatch(/目前仅支持 Claude|Claude accounts only/)
      expect(w.text()).not.toMatch(/Gemini/)
    }
  })

  it('sends signed-out visitors to sign-up, then on to the page their card names', () => {
    const to = (sel: string, settings: Partial<PublicSettings>, signedIn = false) =>
      mountLanding(settings, signedIn).find(sel).findComponent(RouterLinkStub).props('to')
    // A new buyer starts on the overview (its first steps), so sign-up carries no redirect; signing in still goes to /keys.
    expect(to('[data-testid=landing-use]', { registration_enabled: true })).toEqual({ path: '/register' })
    expect(to('[data-testid=landing-use]', { registration_enabled: false })).toEqual({ path: '/login', query: { redirect: '/keys' } })
    expect(to('[data-testid=landing-share]', { registration_enabled: true })).toEqual({ path: '/register', query: { redirect: '/hosted' } })
    expect(to('[data-testid=landing-share]', { registration_enabled: false })).toEqual({ path: '/login', query: { redirect: '/hosted' } })
    expect(to('[data-testid=landing-use]', { registration_enabled: true }, true)).toBe('/keys')
    expect(to('[data-testid=landing-share]', { registration_enabled: true }, true)).toBe('/hosted')
  })

  it('puts the invite-only note before the cards', () => {
    const html = mountLanding({ registration_enabled: true, invitation_code_enabled: true }).html()
    expect(html.indexOf('仅限邀请注册')).toBeGreaterThan(-1)
    expect(html.indexOf('仅限邀请注册')).toBeLessThan(html.indexOf('data-testid="landing-use"'))
  })

  it('offers only sign-in when registration is closed', () => {
    const links = mountLanding({ registration_enabled: false, invitation_code_enabled: true })
      .findAllComponents(RouterLinkStub)
      .map((l) => l.props('to'))
      .map((to) => (typeof to === 'string' ? to : to.path))
    expect(links).not.toContain('/register')
    expect(links.filter((p) => p === '/login').length).toBeGreaterThanOrEqual(3)
  })

  it('shows the invite-only note only when invitation codes are required', () => {
    expect(mountLanding({ registration_enabled: true, invitation_code_enabled: true }).text()).toContain('仅限邀请注册')
    expect(mountLanding({ registration_enabled: true, invitation_code_enabled: false }).text()).not.toContain('仅限邀请注册')
  })

  it('renders the docs link only for http(s) or site-relative URLs', () => {
    const docs = (doc_url: string) => mountLanding({ registration_enabled: true, doc_url }).find('footer').findAll('a').filter((a) => a.text() === '使用文档')
    expect(docs('javascript:alert(1)')).toHaveLength(0)
    expect(docs(' JavaScript:alert(1) ')).toHaveLength(0)
    expect(docs('//evil.example/docs')).toHaveLength(0)
    expect(docs('data:text/html,hi')).toHaveLength(0)
    expect(docs('https://docs.example.com/cc')[0].attributes('href')).toBe('https://docs.example.com/cc')
    expect(docs('/docs')[0].attributes('href')).toBe('/docs')
  })

  it('links the key lookup and the AITP repository in the footer', () => {
    const w = mountLanding({ site_name: 'CCYou.dev', registration_enabled: true })
    const footer = w.find('footer')
    expect(footer.findAllComponents(RouterLinkStub).map((l) => l.props('to'))).toContain('/key-usage')
    expect(footer.find('a[href="https://github.com/2742zdz/AITP"]').exists()).toBe(true)
    expect(footer.text()).toMatch(/© \d{4} CCYou\.dev/)
  })

  it('links Terms and FAQ in the footer', () => {
    const footer = mountLanding({ registration_enabled: true }).find('footer')
    const targets = footer.findAllComponents(RouterLinkStub).map((l) => l.props('to'))
    expect(targets).toContain('/terms')
    expect(targets).toContain('/faq')
  })

  it('advertises nothing that is not live yet', () => {
    for (const locale of ['zh', 'en'] as const) {
      i18n.global.locale.value = locale
      // Withdrawal is live (owner payouts, USDT on Solana, 2026-12-06) and is stated on the owner card.
      // The footer "Status" link (shown only when the site turns the page on) is a plain
      // link, not a "status page" / uptime claim.
      for (const status_page_enabled of [false, true]) {
        const text = mountLanding({ registration_enabled: true, invitation_code_enabled: true, status_page_enabled }, true).text()
        expect(text).not.toMatch(/等级|状态页|支付宝|微信支付|保证|承诺/)
        expect(text).not.toMatch(/loyalty|status page|Alipay|WeChat|cash.?out|\bSLA\b|uptime/i)
      }
    }
  })
})
