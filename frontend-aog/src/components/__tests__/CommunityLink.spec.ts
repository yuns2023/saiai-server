import { beforeEach, describe, expect, it } from 'vitest'
import { mount, RouterLinkStub } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { i18n } from '@/i18n'
import { safeCommunityUrl, useAppStore } from '@/stores/app'
import type { PublicSettings } from '@/types'
import { defineComponent, h } from 'vue'
import { useAdminContact } from '@/lib/contact'
import CommunityLink from '../CommunityLink.vue'
import PublicLayout from '../PublicLayout.vue'
// Shared with the backend test of service.NormalizeCommunityURL: both sides give the same answers.
import shared from '@/lib/__tests__/communityUrlCases.json'

const URL_OK = 'https://t.me/+AbC-dEf_123'

/** Values that must never become a link (absent, empty, other schemes, credentials, spaces, ...). */
const UNSAFE: unknown[] = [
  undefined,
  null,
  '',
  '   ',
  42,
  'https://' + 'a'.repeat(510),
  'https://t.me/' + 'é'.repeat(250), // 263 characters, 513 UTF-8 bytes
  ...shared.reject
]
function withSettings(s: Partial<PublicSettings> | null) {
  const pinia = createPinia()
  setActivePinia(pinia)
  useAppStore().settings = s as PublicSettings | null
  return pinia
}

describe('community link', () => {
  beforeEach(() => {
    i18n.global.locale.value = 'en'
  })

  it('safeCommunityUrl gives the same answers as the server (shared case list)', () => {
    expect(shared.accept.length).toBeGreaterThan(5)
    expect(shared.reject.length).toBeGreaterThan(20)
    for (const c of shared.accept) expect(safeCommunityUrl(c.in), c.in).toBe(c.want)
    const exactly512 = 'https://t.me/' + 'a'.repeat(512 - 'https://t.me/'.length)
    expect(safeCommunityUrl(exactly512)).toBe(exactly512)
    for (const v of UNSAFE) expect(safeCommunityUrl(v), JSON.stringify(v)).toBeNull()
  })

  it('renders nothing (no empty anchor) for every sentence when the setting is absent, empty or unsafe', () => {
    for (const v of UNSAFE) {
      const pinia = withSettings(v === undefined ? {} : { community_url: v as string })
      for (const kind of ['register', 'topup', 'faqA', 'faqErrors', 'link'] as const) {
        const w = mount(CommunityLink, { props: { kind }, global: { plugins: [pinia, i18n] } })
        expect(w.find('a').exists(), `${kind} ${String(v)}`).toBe(false)
        expect(w.text()).toBe('')
      }
    }
    const pinia = withSettings(null)
    expect(mount(CommunityLink, { props: { kind: 'register' }, global: { plugins: [pinia, i18n] } }).html()).not.toContain('<a')
  })

  it('each sentence links "Telegram group" in a new tab without opener or referrer', () => {
    const want: Record<string, [string, string]> = {
      register: ['No invitation code? Ask in our Telegram group.', '没有邀请码？到 Telegram 群里问问。'],
      topup: ["Can't top up yourself? Members in our Telegram group can top up for you.", '不方便充值？Telegram 群里有人可以代充。'],
      faqA: ['Ask in our Telegram group.', '到 Telegram 群里问问。'],
      faqErrors: ['Still stuck? Ask in our Telegram group.', '还是不行？到 Telegram 群里问问。'],
      link: ['Telegram group', 'Telegram 群']
    }
    for (const [kind, [en, zh]] of Object.entries(want)) {
      for (const [locale, text] of [['en', en], ['zh', zh]] as const) {
        i18n.global.locale.value = locale
        const pinia = withSettings({ community_url: URL_OK })
        const w = mount(CommunityLink, { props: { kind: kind as 'register' }, global: { plugins: [pinia, i18n] } })
        expect(w.text(), `${kind} ${locale}`).toBe(text)
        const a = w.get('a')
        expect(a.attributes('href')).toBe(URL_OK)
        expect(a.attributes('target')).toBe('_blank')
        expect(a.attributes('rel')).toBe('noopener noreferrer')
        expect(a.text()).toBe(locale === 'en' ? 'Telegram group' : 'Telegram 群')
        // Inside a sentence the link stands out (icon + underline + weight); the footer link matches its neighbours.
        expect(a.classes('community-link'), `${kind} styled`).toBe(kind !== 'link')
        expect(a.find('svg[aria-hidden="true"]').exists(), `${kind} icon`).toBe(kind !== 'link')
      }
    }
  })

  it('admin and correlation never render empty: the group link when set, else the site contact, else a plain line', () => {
    const want = {
      admin: {
        link: ['Ask an administrator in our Telegram group.', '到 Telegram 群找管理员。'],
        contact: ['Contact the site administrator (help@example.com).', '请联系站点管理员（help@example.com）。'],
        none: ['Contact the site administrator.', '请联系站点管理员。']
      },
      correlation: {
        link: ['When you ask an administrator in our Telegram group, quote this reference:', '到 Telegram 群找管理员时，报这个编号：'],
        contact: ['When you contact the site administrator (help@example.com), quote this reference:', '联系站点管理员（help@example.com）时，报这个编号：'],
        none: ['When you contact the site administrator, quote this reference:', '联系站点管理员时，报这个编号：']
      }
    } as const
    for (const [kind, cases] of Object.entries(want) as ['admin' | 'correlation', (typeof want)['admin']][]) {
      for (const [i, locale] of (['en', 'zh'] as const).entries()) {
        i18n.global.locale.value = locale
        const on = mount(CommunityLink, { props: { kind }, global: { plugins: [withSettings({ community_url: URL_OK, contact_info: 'help@example.com' }), i18n] } })
        expect(on.text(), `${kind} ${locale} link`).toBe(cases.link[i])
        expect(on.get('a').attributes('href')).toBe(URL_OK)
        expect(on.get('a').attributes('rel')).toBe('noopener noreferrer')
        // Without a usable group link: the public contact when there is one, never an anchor.
        for (const bad of UNSAFE.slice(0, 6)) {
          const off = mount(CommunityLink, { props: { kind }, global: { plugins: [withSettings({ community_url: bad as string, contact_info: ' help@example.com ' }), i18n] } })
          expect(off.find('a').exists(), `${kind} ${locale} ${String(bad)}`).toBe(false)
          expect(off.text(), `${kind} ${locale} contact`).toBe(cases.contact[i])
        }
        for (const settings of [{}, { contact_info: '   ' }, null]) {
          const bare = mount(CommunityLink, { props: { kind }, global: { plugins: [withSettings(settings as Partial<PublicSettings> | null), i18n] } })
          expect(bare.find('a').exists()).toBe(false)
          expect(bare.text(), `${kind} ${locale} none`).toBe(cases.none[i])
        }
      }
    }
  })

  it('admin follows the sentence it ends without a gap in Chinese and with one space in English', () => {
    for (const [locale, text] of [['zh', '本站暂未开放注册。到 Telegram 群找管理员。'], ['en', 'Sign-up is closed on this site. Ask an administrator in our Telegram group.']] as const) {
      i18n.global.locale.value = locale
      const Host = defineComponent({ setup: () => () => h('p', [i18n.global.t('auth.registerClosed'), h(CommunityLink, { kind: 'admin' })]) })
      const w = mount(Host, { global: { plugins: [withSettings({ community_url: URL_OK }), i18n] } })
      expect(w.element.textContent, locale).toBe(text)
    }
  })

  it('useAdminContact: true for the admin-only messages (also after a prefix), false for others and empty', () => {
    for (const locale of ['zh', 'en'] as const) {
      i18n.global.locale.value = locale
      let needs: ReturnType<typeof useAdminContact> = () => false
      mount(defineComponent({ setup: () => { needs = useAdminContact(); return () => h('i') } }), { global: { plugins: [i18n] } })
      const t = i18n.global.t
      expect(needs(t('keys.noGroups')), locale).toBe(true)
      expect(needs(t('market.errors.MARKET_INVALID_PARAMS'))).toBe(true)
      expect(needs(t('market.errors.MARKET_ACCOUNT_NOT_ELIGIBLE') + t('market.reasonSep') + t('market.reason_settings'))).toBe(true)
      expect(needs(t('purchase.unknownHint'))).toBe(true)
      expect(needs(t('market.errors.generic'))).toBe(false)
      expect(needs(t('market.errors.MARKET_ACCOUNT_NOT_ELIGIBLE') + t('market.reasonSep') + t('market.reason_proxy_unavailable'))).toBe(false)
      expect(needs('')).toBe(false)
      expect(needs(null)).toBe(false)
      // An error shown before a language switch keeps its language; it still gets the link.
      const other = locale === 'zh' ? 'en' : 'zh'
      expect(needs(t('keys.noGroups', {}, { locale: other })), `${other} text in ${locale}`).toBe(true)
    }
  })

  it('follows the settings when they are read again (set, then cleared)', async () => {
    const pinia = withSettings({ community_url: '' })
    const w = mount(CommunityLink, { props: { kind: 'link' }, global: { plugins: [pinia, i18n] } })
    expect(w.find('a').exists()).toBe(false)
    useAppStore().settings = { community_url: URL_OK } as PublicSettings
    await w.vm.$nextTick()
    expect(w.get('a').attributes('href')).toBe(URL_OK)
    useAppStore().settings = { community_url: '' } as PublicSettings
    await w.vm.$nextTick()
    expect(w.find('a').exists()).toBe(false)
  })

  it('footer: a "Telegram group" link only when set; the other footer links are unchanged', () => {
    const footer = (s: Partial<PublicSettings>) => {
      const pinia = withSettings(s)
      return mount(PublicLayout, { global: { plugins: [pinia, i18n], stubs: { RouterLink: RouterLinkStub } } }).get('footer')
    }
    const off = footer({ community_url: '' })
    expect(off.find('[data-testid=community-link]').exists()).toBe(false)
    expect(off.findAll('a[href^="https://t.me"]')).toHaveLength(0)
    const on = footer({ community_url: URL_OK })
    const a = on.get('[data-testid=community-link]')
    expect(a.text()).toBe('Telegram group')
    expect(a.attributes('href')).toBe(URL_OK)
    expect(a.attributes('target')).toBe('_blank')
    expect(a.attributes('rel')).toBe('noopener noreferrer')
    expect(on.findAllComponents(RouterLinkStub).map((l) => l.props('to'))).toEqual(off.findAllComponents(RouterLinkStub).map((l) => l.props('to')))
  })
})
