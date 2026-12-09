/**
 * Each language is its own chunk (audit P2-12): the first paint waits for the active one only, a switch loads the
 * other on demand, the latest switch wins, and a failed chunk keeps the current language and is retried.
 * Every test starts from a fresh module registry (the shared setup file has loaded both languages there).
 */
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

type I18nModule = typeof import('@/i18n')

/** Per-language control: 'ok' loads the real file, 'fail' rejects like a missing chunk, 'hold' waits for release(). */
const control = vi.hoisted(() => ({
  zh: 'ok' as 'ok' | 'fail' | 'hold',
  en: 'ok' as 'ok' | 'fail' | 'hold',
  release: {} as Record<string, () => void>,
  calls: { zh: 0, en: 0 }
}))

function gate(code: 'zh' | 'en'): Promise<void> {
  control.calls[code]++
  if (control[code] === 'fail') return Promise.reject(new TypeError('Failed to fetch dynamically imported module'))
  if (control[code] === 'hold') return new Promise<void>((resolve) => (control.release[code] = resolve))
  return Promise.resolve()
}

async function fresh(saved: 'zh' | 'en' | null): Promise<I18nModule> {
  vi.resetModules()
  localStorage.clear()
  if (saved) localStorage.setItem('sub2api_locale', saved)
  vi.doMock('@/i18n/locales/zh', async (importOriginal) => {
    await gate('zh')
    return importOriginal()
  })
  vi.doMock('@/i18n/locales/en', async (importOriginal) => {
    await gate('en')
    return importOriginal()
  })
  return import('@/i18n')
}

beforeEach(() => {
  control.zh = 'ok'
  control.en = 'ok'
  control.release = {}
  control.calls = { zh: 0, en: 0 }
  document.documentElement.lang = ''
})

afterEach(() => {
  vi.doUnmock('@/i18n/locales/zh')
  vi.doUnmock('@/i18n/locales/en')
  vi.resetModules()
  localStorage.clear()
})

describe('lazy locales', () => {
  it('first paint: only the visitor language is loaded, translated, with <html lang>', async () => {
    const m = await fresh('en')
    // Nothing is loaded before the app asks: a mount now would show raw keys, so main.ts waits.
    expect(m.isLocaleLoaded('en')).toBe(false)
    await m.prepareInitialLocale()
    expect(m.isLocaleLoaded('en')).toBe(true)
    expect(m.isLocaleLoaded('zh')).toBe(false)
    expect(control.calls).toEqual({ zh: 0, en: 1 })
    expect(m.i18n.global.t('nav.keys')).toBe('API keys')
    expect(document.documentElement.lang).toBe('en')
  })

  it('tab title: the site name alone until the language file is in, then the page title', async () => {
    const m = await fresh('zh')
    const { createPinia, setActivePinia } = await import('pinia')
    setActivePinia(createPinia())
    const { router, refreshTitle } = await import('@/router')
    await router.push('/faq')
    expect(document.title).toBe('CCYou.dev')
    expect(await m.prepareInitialLocale()).toBe('ready')
    refreshTitle()
    expect(document.title).toBe('常见问题 · CCYou.dev')
  })

  it('first paint in Chinese', async () => {
    const m = await fresh('zh')
    await m.prepareInitialLocale()
    expect(m.getLocale()).toBe('zh')
    expect(m.i18n.global.t('nav.billing')).toBe('充值')
    expect(document.documentElement.lang).toBe('zh-CN')
    expect(m.isLocaleLoaded('en')).toBe(false)
  })

  it('first paint: a failed chunk shows the other language instead of raw keys (no page reload)', async () => {
    control.zh = 'fail'
    const m = await fresh('zh')
    await m.prepareInitialLocale()
    expect(m.getLocale()).toBe('en')
    expect(m.i18n.global.t('nav.billing')).toBe('Top up')
    expect(document.documentElement.lang).toBe('en')
    // The visitor's choice is kept: the next visit or switch tries Chinese again.
    expect(localStorage.getItem('sub2api_locale')).toBe('zh')
  })

  it('first paint: both chunks missing reloads at most once across boots, even when the route clears its own mark', async () => {
    control.zh = 'fail'
    control.en = 'fail'
    sessionStorage.clear()
    const reload = vi.fn()
    const boot = async () => {
      const m = await fresh('zh')
      // The page chunk loaded first: the router clears its chunk-reload mark on every successful navigation.
      ;(await import('@/lib/chunkReload')).clearChunkReloadMark()
      return m.prepareInitialLocale({ reload })
    }
    expect(await boot()).toBe('reloading')
    expect(await boot()).toBe('failed')
    expect(await boot()).toBe('failed')
    expect(reload).toHaveBeenCalledTimes(1)
    // Once a language loads, the next build replacement may reload once again.
    control.zh = 'ok'
    expect(await boot()).toBe('ready')
    control.zh = 'fail'
    expect(await boot()).toBe('reloading')
    expect(reload).toHaveBeenCalledTimes(2)
    sessionStorage.clear()
  })

  it('first paint: never reloads while state lives only in this document (OAuth handoff)', async () => {
    control.zh = 'fail'
    control.en = 'fail'
    sessionStorage.clear()
    const reload = vi.fn()
    const m = await fresh('zh')
    expect(await m.prepareInitialLocale({ allowReload: false, reload })).toBe('failed')
    expect(reload).not.toHaveBeenCalled()
    // The built-in retry then works in the same document.
    control.en = 'ok'
    expect(await m.prepareInitialLocale({ allowReload: false, reload })).toBe('ready')
    expect(m.getLocale()).toBe('en')
  })

  it('storage switched off: the language still switches and <html lang> follows; reads fall back to the browser language', async () => {
    const m = await fresh('zh')
    await m.prepareInitialLocale()
    const set = vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => {
      throw new DOMException('denied', 'SecurityError')
    })
    expect(await m.setLocale('en')).toBe('done')
    expect(m.getLocale()).toBe('en')
    expect(document.documentElement.lang).toBe('en')
    set.mockRestore()
    const get = vi.spyOn(Storage.prototype, 'getItem').mockImplementation(() => {
      throw new DOMException('denied', 'SecurityError')
    })
    vi.resetModules()
    const again = await import('@/i18n')
    expect(['zh', 'en']).toContain(again.getLocale())
    get.mockRestore()
  })

  it('switch loads the other language on demand, then stores it and sets <html lang>', async () => {
    const m = await fresh('en')
    await m.prepareInitialLocale()
    expect(await m.setLocale('zh')).toBe('done')
    expect(m.getLocale()).toBe('zh')
    expect(m.i18n.global.t('nav.billing')).toBe('充值')
    expect(document.documentElement.lang).toBe('zh-CN')
    expect(localStorage.getItem('sub2api_locale')).toBe('zh')
    // Switching back uses the loaded messages: no second request.
    expect(await m.setLocale('en')).toBe('done')
    expect(control.calls).toEqual({ zh: 1, en: 1 })
  })

  it('switching back while the other language is still loading: the latest switch wins', async () => {
    const m = await fresh('en')
    await m.prepareInitialLocale()
    control.zh = 'hold'
    const toZh = m.setLocale('zh')
    await vi.waitFor(() => expect(control.release.zh).toBeTypeOf('function'))
    // Still English while Chinese loads.
    expect(m.getLocale()).toBe('en')
    expect(await m.setLocale('en')).toBe('done')
    control.release.zh()
    expect(await toZh).toBe('superseded')
    expect(m.getLocale()).toBe('en')
    expect(document.documentElement.lang).toBe('en')
    expect(localStorage.getItem('sub2api_locale')).toBe('en')
    // The late chunk was still kept: the next switch is immediate.
    expect(m.isLocaleLoaded('zh')).toBe(true)
  })

  it('two switches to the same language share one request', async () => {
    const m = await fresh('en')
    await m.prepareInitialLocale()
    control.zh = 'hold'
    const a = m.setLocale('zh')
    const b = m.setLocale('zh')
    await vi.waitFor(() => expect(control.release.zh).toBeTypeOf('function'))
    control.release.zh()
    expect(await a).toBe('superseded')
    expect(await b).toBe('done')
    expect(control.calls.zh).toBe(1)
  })

  it('a failed chunk keeps the current language and storage; the next switch retries', async () => {
    const m = await fresh('zh')
    await m.prepareInitialLocale()
    control.en = 'fail'
    expect(await m.setLocale('en')).toBe('failed')
    expect(m.getLocale()).toBe('zh')
    expect(m.i18n.global.t('nav.billing')).toBe('充值')
    expect(document.documentElement.lang).toBe('zh-CN')
    expect(localStorage.getItem('sub2api_locale')).toBe('zh')
    control.en = 'ok'
    expect(await m.setLocale('en')).toBe('done')
    expect(m.getLocale()).toBe('en')
    expect(control.calls.en).toBe(2)
  })
})

describe('language switch button', () => {
  it('tells the visitor when the other language could not be loaded, and stays usable', async () => {
    const m = await fresh('zh')
    await m.prepareInitialLocale()
    control.en = 'fail'
    const { mount, flushPromises } = await import('@vue/test-utils')
    const { createPinia, setActivePinia } = await import('pinia')
    const pinia = createPinia()
    setActivePinia(pinia)
    const { useAppStore } = await import('@/stores/app')
    const notify = vi.spyOn(useAppStore(), 'notify').mockImplementation(() => undefined)
    const PrefsMenu = (await import('@/components/PrefsMenu.vue')).default
    const w = mount(PrefsMenu, { global: { plugins: [pinia, m.i18n] } })
    const button = w.get('[data-testid=prefs-language]')
    expect(button.text()).toContain('English')
    await button.trigger('click')
    await vi.waitFor(() => expect(notify).toHaveBeenCalledWith('error', '语言没能切换。请刷新页面后再试。'))
    await flushPromises()
    expect(button.text()).toContain('English')
    expect(button.attributes('aria-busy')).toBeUndefined()
    control.en = 'ok'
    await button.trigger('click')
    await vi.waitFor(() => expect(m.getLocale()).toBe('en'))
    await flushPromises()
    expect(button.text()).toContain('中文')
    expect(notify).toHaveBeenCalledTimes(1)
    w.unmount()
  })
})
