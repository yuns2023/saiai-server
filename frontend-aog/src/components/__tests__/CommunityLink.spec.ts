import { beforeEach, describe, expect, it } from 'vitest'
import { mount, RouterLinkStub } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { i18n } from '@/i18n'
import { safeCommunityUrl, useAppStore } from '@/stores/app'
import type { PublicSettings } from '@/types'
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
