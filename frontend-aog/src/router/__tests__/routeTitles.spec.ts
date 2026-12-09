import { describe, expect, it } from 'vitest'
import zh from '@/i18n/locales/zh'
import en from '@/i18n/locales/en'
import { router } from '../index'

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
