/**
 * Locales load lazily in the app (src/i18n/index.ts). Component tests switch `i18n.global.locale` directly, so
 * both languages are loaded before each test file. Tests of the lazy loading itself reset the module registry.
 */
import { loadLocale } from '@/i18n'

await Promise.all([loadLocale('zh'), loadLocale('en')])
