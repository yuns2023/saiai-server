import { createI18n } from 'vue-i18n'
import { isChunkLoadError, reloadForNewBuild } from '@/lib/chunkReload'

export type LocaleCode = 'zh' | 'en'

/** Same key as the classic console so the language choice carries over. */
const LOCALE_KEY = 'sub2api_locale'

function initialLocale(): LocaleCode {
  const saved = localStorage.getItem(LOCALE_KEY)
  if (saved === 'zh' || saved === 'en') return saved
  return navigator.language.toLowerCase().startsWith('zh') ? 'zh' : 'en'
}

type Messages = Record<string, unknown>

/**
 * Each language is its own chunk, so a visitor downloads only the one on screen. main.ts waits for the active
 * one before mounting (no flash of raw keys); the other is fetched when the visitor switches.
 */
const loaders: Record<LocaleCode, () => Promise<{ default: Messages }>> = {
  zh: () => import('./locales/zh'),
  en: () => import('./locales/en')
}

export const i18n = createI18n({
  legacy: false,
  // English is the primary copy; a missing key must never fall back to Chinese
  // for a foreign visitor. (Both files carry every key: parity.spec.ts.)
  fallbackLocale: 'en',
  locale: initialLocale(),
  messages: {}
})

const loaded = new Set<LocaleCode>()
const inflight = new Map<LocaleCode, Promise<void>>()

/** Fetches one language's messages (once; concurrent callers share the request, a failed one is retried next time). */
export function loadLocale(code: LocaleCode): Promise<void> {
  if (loaded.has(code)) return Promise.resolve()
  let pending = inflight.get(code)
  if (!pending) {
    pending = loaders[code]()
      .then((mod) => {
        i18n.global.setLocaleMessage(code, mod.default as never)
        loaded.add(code)
      })
      .finally(() => inflight.delete(code))
    inflight.set(code, pending)
  }
  return pending
}

export function isLocaleLoaded(code: LocaleCode): boolean {
  return loaded.has(code)
}

export function getLocale(): LocaleCode {
  return i18n.global.locale.value as LocaleCode
}

/** BCP 47 tag for Intl formatting. */
export function intlLocale(): string {
  return getLocale() === 'zh' ? 'zh-CN' : 'en-US'
}

function htmlLang(code: LocaleCode): string {
  return code === 'zh' ? 'zh-CN' : 'en'
}

/**
 * Before the first mount: load the language to show. If its chunk fails, show the other language rather than raw
 * keys (the visitor's choice is kept in storage, so the next switch or visit tries it again).
 */
export async function prepareInitialLocale(): Promise<void> {
  const wanted = getLocale()
  try {
    await loadLocale(wanted)
  } catch {
    const other: LocaleCode = wanted === 'zh' ? 'en' : 'zh'
    try {
      await loadLocale(other)
      i18n.global.locale.value = other
    } catch (e) {
      // Neither chunk answered. A build replaced under this page (404 for both): load the page once more, as the
      // router does for a missing page chunk (never twice in a row). Otherwise (offline) mount anyway.
      if (isChunkLoadError(e)) reloadForNewBuild(window.location.pathname + window.location.search + window.location.hash)
    }
  }
  document.documentElement.lang = htmlLang(getLocale())
}

/** Only the latest switch may apply: switching back while the other language is still loading must win. */
let switchSeq = 0

/**
 * Switches the language once its messages are loaded. 'failed': the chunk did not load and the current language
 * stays on screen (the caller tells the visitor; the next switch tries again). 'superseded': a later switch won.
 */
export async function setLocale(code: LocaleCode): Promise<'done' | 'failed' | 'superseded'> {
  const seq = ++switchSeq
  try {
    await loadLocale(code)
  } catch {
    return seq === switchSeq ? 'failed' : 'superseded'
  }
  if (seq !== switchSeq) return 'superseded'
  i18n.global.locale.value = code
  localStorage.setItem(LOCALE_KEY, code)
  document.documentElement.lang = htmlLang(code)
  return 'done'
}
