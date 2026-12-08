import { createRouter, createWebHistory, type RouteRecordRaw } from 'vue-router'
import { useAuthStore } from '@/stores/auth'
import { useAppStore } from '@/stores/app'
import { i18n } from '@/i18n'
import { postLoginTarget } from '@/lib/redirect'
import { isChunkLoadError, reloadForNewBuild } from '@/lib/chunkReload'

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
    meta: { title: 'crypto.checkoutTitle', auth: true }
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

// An open tab from the previous build may ask for a chunk the new build removed: load the new build once.
router.onError((err, to) => {
  if (isChunkLoadError(err)) reloadForNewBuild(to.fullPath)
})
if (typeof window !== 'undefined') {
  window.addEventListener('vite:preloadError', (event) => {
    if (reloadForNewBuild()) event.preventDefault()
  })
}

router.afterEach((to) => {
  const app = useAppStore()
  const key = to.meta.title
  const label = key ? i18n.global.t(key) : ''
  document.title = label && to.name !== 'landing' ? `${label} · ${app.siteName}` : app.siteName
})
