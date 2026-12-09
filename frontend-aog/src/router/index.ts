import { watch } from 'vue'
import { createRouter, createWebHistory, type RouteLocationNormalized, type RouteRecordRaw } from 'vue-router'
import { useAuthStore } from '@/stores/auth'
import { useAppStore } from '@/stores/app'
import { getLocale, i18n, isLocaleLoaded } from '@/i18n'
import { postLoginTarget } from '@/lib/redirect'
import { clearChunkReloadMark, isChunkLoadError, reloadForNewBuild } from '@/lib/chunkReload'

declare module 'vue-router' {
  interface RouteMeta {
    title?: string
    /** Signed-in pages render inside the app shell. */
    auth?: boolean
    /** Login/register: signed-in visitors are sent onward. */
    guestOnly?: boolean
  }
}

const routes: RouteRecordRaw[] = [
  { path: '/', name: 'landing', component: () => import('@/views/LandingView.vue'), meta: { title: 'nav.home' } },
  { path: '/login', name: 'login', component: () => import('@/views/auth/LoginView.vue'), meta: { title: 'auth.signIn', guestOnly: true } },
  { path: '/register', name: 'register', component: () => import('@/views/auth/RegisterView.vue'), meta: { title: 'auth.register', guestOnly: true } },
  { path: '/forgot-password', name: 'forgot', component: () => import('@/views/auth/ForgotPasswordView.vue'), meta: { title: 'auth.forgotTitle' } },
  { path: '/reset-password', name: 'reset', component: () => import('@/views/auth/ResetPasswordView.vue'), meta: { title: 'auth.resetTitle' } },
  {
    path: '/auth/oauth/:provider(google|github)/callback',
    name: 'oauth-callback',
    component: () => import('@/views/auth/OAuthCallbackView.vue'),
    meta: { title: 'auth.signIn' }
  },
  { path: '/key-usage', name: 'key-usage', component: () => import('@/views/KeyLookupView.vue'), meta: { title: 'lookup.title' } },
  { path: '/terms', name: 'terms', component: () => import('@/views/TermsView.vue'), meta: { title: 'terms.title' } },
  { path: '/faq', name: 'faq', component: () => import('@/views/FaqView.vue'), meta: { title: 'faq.title' } },
  { path: '/status', name: 'status', component: () => import('@/views/StatusView.vue'), meta: { title: 'status.title' } },

  { path: '/dashboard', name: 'overview', component: () => import('@/views/app/OverviewView.vue'), meta: { title: 'nav.overview', auth: true } },
  { path: '/keys', name: 'keys', component: () => import('@/views/app/KeysView.vue'), meta: { title: 'nav.keys', auth: true } },
  { path: '/usage', name: 'usage', component: () => import('@/views/app/UsageView.vue'), meta: { title: 'nav.usage', auth: true } },
  { path: '/hosted', name: 'hosted', component: () => import('@/views/app/HostedView.vue'), meta: { title: 'nav.hosted', auth: true } },
  { path: '/billing', name: 'billing', component: () => import('@/views/app/BillingView.vue'), meta: { title: 'nav.billing', auth: true } },
  {
    path: '/billing/crypto/:id(\\d+)',
    name: 'crypto-checkout',
    component: () => import('@/views/app/CryptoCheckoutView.vue'),
    meta: { title: 'crypto.checkoutTitleGeneric', auth: true }
  },
  { path: '/invites', name: 'invites', component: () => import('@/views/app/InvitesView.vue'), meta: { title: 'nav.invites', auth: true } },
  { path: '/account', name: 'account', component: () => import('@/views/app/AccountView.vue'), meta: { title: 'nav.account', auth: true } },
  { path: '/notices', name: 'notices', component: () => import('@/views/app/NoticesView.vue'), meta: { title: 'nav.notices', auth: true } },

  // Paths used by the classic UI, emails and the payment provider's return URL.
  { path: '/purchase', redirect: (to) => ({ path: '/billing', query: to.query, hash: to.hash }) },
  { path: '/redeem', redirect: '/billing' },
  { path: '/subscriptions', redirect: '/billing' },
  { path: '/profile', redirect: '/account' },
  { path: '/home', redirect: '/' },
  { path: '/email-verify', redirect: (to) => ({ path: '/register', query: to.query }) },

  { path: '/:pathMatch(.*)*', name: 'not-found', component: () => import('@/views/NotFoundView.vue'), meta: { title: 'notFound.title' } }
]

export const router = createRouter({
  history: createWebHistory(),
  routes,
  scrollBehavior(_to, _from, saved) {
    return saved ?? { top: 0 }
  }
})

router.beforeEach((to) => {
  const auth = useAuthStore()
  if (to.meta.auth && !auth.isAuthenticated) {
    return { path: '/login', query: { redirect: to.fullPath } }
  }
  if (to.meta.guestOnly && auth.isAuthenticated) {
    const target = postLoginTarget(to.query.redirect, auth.isAdmin)
    if (target.fullPage) {
      window.location.assign(target.path)
      return false
    }
    return target.path
  }
  return true
})

// An open tab from the previous build may ask for a page chunk the new build removed: open the target page as
// a full page once. Only route navigations load chunks lazily, so this is the single place that recovers.
router.onError((err, to) => {
  if (isChunkLoadError(err)) reloadForNewBuild(to.fullPath)
})

/** Also called once the first language chunk is in (main.ts): a navigation that finished before it had no messages. */
export function refreshTitle(): void {
  setTitle(router.currentRoute.value)
}

function setTitle(to: RouteLocationNormalized): void {
  const app = useAppStore()
  const key = to.meta.title
  // Until the language file is in, the site name alone (never "nav.billing · …").
  const label = key && isLocaleLoaded(getLocale()) ? i18n.global.t(key) : ''
  document.title = label && to.name !== 'landing' ? `${label} · ${app.siteName}` : app.siteName
}

router.afterEach((to, _from, failure) => {
  if (!failure) clearChunkReloadMark()
  setTitle(to)
})

// The tab title follows a language switch too, not only the next navigation.
watch(i18n.global.locale, () => setTitle(router.currentRoute.value))
