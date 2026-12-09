import { createI18n } from 'vue-i18n'
import { readStored, writeStored } from '@/lib/storage'

export type LocaleCode = 'zh' | 'en'

/** Same key as the classic console so the language choice carries over. */
const LOCALE_KEY = 'sub2api_locale'

function initialLocale(): LocaleCode {
  const saved = readStored(LOCALE_KEY)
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
 * One automatic reload for missing language files at first paint (a build replaced under this page). Its own mark,
 * not the router's: a page chunk that loads clears the router's mark on every boot, which would allow a reload loop.
 * Cleared only once a language actually loaded.
 */
const LOCALE_RELOAD_KEY = 'aog:locale-reload'

function readReloadMark(): boolean {
  try {
    return sessionStorage.getItem(LOCALE_RELOAD_KEY) !== null
  } catch {
    // No sessionStorage: without the mark a reload could loop, so count it as used.
    return true
  }
}

function setReloadMark(): boolean {
  try {
    sessionStorage.setItem(LOCALE_RELOAD_KEY, '1')
    return true
  } catch {
    return false
  }
}

function clearReloadMark(): void {
  try {
    sessionStorage.removeItem(LOCALE_RELOAD_KEY)
  } catch {
    // nothing to clear
  }
}

export interface InitialLocaleOptions {
  /** False while state lives only in this document (an OAuth handoff taken off the address bar): never reload. */
  allowReload?: boolean
  /** Injected in tests. */
  reload?: () => void
}

/**
 * Before the first mount: load the language to show. If its chunk fails, show the other language rather than raw
 * keys (the visitor's choice is kept in storage, so the next switch or visit tries it again). Resolves to:
 * 'ready' (messages loaded, mount), 'reloading' (one automatic reload started; do not mount) or 'failed' (no
 * language loaded and no reload: the caller shows its built-in retry, never an app full of raw keys).
 */
export async function prepareInitialLocale(opts: InitialLocaleOptions = {}): Promise<'ready' | 'reloading' | 'failed'> {
  const wanted = getLocale()
  let ok = true
  try {
    await loadLocale(wanted)
  } catch {
    const other: LocaleCode = wanted === 'zh' ? 'en' : 'zh'
    try {
      await loadLocale(other)
      i18n.global.locale.value = other
    } catch {
      ok = false
    }
  }
  if (ok) {
    clearReloadMark()
    document.documentElement.lang = htmlLang(getLocale())
    return 'ready'
  }
  if (opts.allowReload !== false && !readReloadMark() && setReloadMark()) {
    ;(opts.reload ?? (() => window.location.reload()))()
    return 'reloading'
  }
  return 'failed'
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
  // Not remembered when storage is off; the page still switches.
  writeStored(LOCALE_KEY, code)
  document.documentElement.lang = htmlLang(code)
  return 'done'
}
