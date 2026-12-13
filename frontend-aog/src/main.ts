import { createApp } from 'vue'
import { createPinia } from 'pinia'
import App from './App.vue'
import { refreshTitle, router } from './router'
import { i18n, prepareInitialLocale } from './i18n'
import { applyTheme, useAppStore } from './stores/app'
import { useAuthStore } from './stores/auth'
import { captureOAuthFragmentAtStartup, hasPendingOAuthFragment } from './lib/oauth'
import { showBootFailure } from './lib/bootFailure'
import { initAnalytics } from './lib/analytics'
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
// The first paint is in the visitor's language: wait for that one language chunk (sets <html lang> too). A
// pending OAuth handoff lives only in this document, so missing language files never reload the page then.
const localeReady = prepareInitialLocale({ allowReload: !hasPendingOAuthFragment() })
app.use(router)
// Visitor analytics (off unless the admin set it): starts once the settings are known, never blocks the app.
settingsReady
  .then(() => initAnalytics(router, useAppStore().settings))
  .catch(() => undefined)

function mount(): void {
  // A navigation may have finished before the messages were in: write the tab title again.
  refreshTitle()
  app.mount('#app')
}

Promise.allSettled([settingsReady, localeReady]).then(([, locale]) => {
  const outcome = locale.status === 'fulfilled' ? locale.value : 'failed'
  if (outcome === 'ready') return mount()
  if (outcome === 'reloading') return
  // No language loaded: a built-in bilingual line with a retry, never the app full of raw message keys.
  showBootFailure(document.getElementById('app')!, async () => {
    if ((await prepareInitialLocale({ allowReload: false })) !== 'ready') return false
    mount()
    return true
  })
})
