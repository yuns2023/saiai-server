import { createApp } from 'vue'
import { createPinia } from 'pinia'
import App from './App.vue'
import { refreshTitle, router } from './router'
import { i18n, prepareInitialLocale } from './i18n'
import { applyTheme, useAppStore } from './stores/app'
import { useAuthStore } from './stores/auth'
import { captureOAuthFragmentAtStartup } from './lib/oauth'
import './styles/main.css'

// Google / GitHub callback: clear tokens from the address bar before anything else runs.
captureOAuthFragmentAtStartup()

applyTheme()
window.matchMedia('(prefers-color-scheme: dark)').addEventListener('change', () => applyTheme())

const app = createApp(App)
app.use(createPinia())
app.use(i18n)
useAuthStore().restore()
// Injected by the server; when that failed, ask the API before deciding
// which sign-up fields (verification code, invite, Turnstile) to show.
const settingsReady = window.__APP_CONFIG__ ? Promise.resolve() : useAppStore().loadSettings().then(() => undefined)
// The first paint is in the visitor's language: wait for that one language chunk (sets <html lang> too).
const localeReady = prepareInitialLocale().then(refreshTitle)
app.use(router)
Promise.allSettled([settingsReady, localeReady]).finally(() => app.mount('#app'))
