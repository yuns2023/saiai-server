import { describe, expect, it } from 'vitest'
import { nextTick } from 'vue'
import { createPinia, setActivePinia } from 'pinia'
import { i18n } from '@/i18n'
import zh from '@/i18n/locales/zh'
import en from '@/i18n/locales/en'
import { refreshTitle, router } from '../index'

/** The message at a dotted path ("crypto.checkoutTitleGeneric"), or undefined. */
function at(tree: object, path: string): unknown {
  return path.split('.').reduce<unknown>((o, k) => (o && typeof o === 'object' ? (o as Record<string, unknown>)[k] : undefined), tree)
}

describe('route titles', () => {
  // The tab title is translated without values (router.afterEach): a title message with a {placeholder}
  // would show an empty gap there.
  it('every route title is a message in both languages with no {placeholder}', () => {
    const titles = router.getRoutes().map((r) => r.meta.title).filter((t): t is string => !!t)
    expect(titles).toContain('crypto.checkoutTitleGeneric')
    for (const key of titles) {
      for (const [name, tree] of [['zh', zh], ['en', en]] as const) {
        const msg = at(tree, key)
        expect(msg, `${name} ${key}`).toBeTypeOf('string')
        expect(msg as string, `${name} ${key}`).not.toMatch(/\{[^}]*\}/)
      }
    }
  })
})

describe('tab title and language', () => {
  it('follows a language switch and is rewritten on demand (first language chunk in after the first navigation)', async () => {
    setActivePinia(createPinia())
    i18n.global.locale.value = 'zh'
    await router.push('/faq')
    expect(document.title).toBe(`${zh.faq.title} · CCYou.dev`)
    i18n.global.locale.value = 'en'
    await nextTick()
    expect(document.title).toBe(`${en.faq.title} · CCYou.dev`)
    document.title = 'faq.title · CCYou.dev'
    refreshTitle()
    expect(document.title).toBe(`${en.faq.title} · CCYou.dev`)
    i18n.global.locale.value = 'zh'
  })
})
