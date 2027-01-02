<script setup lang="ts">
import { computed, nextTick, onMounted, onUnmounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { useAppStore } from '@/stores/app'
import { useAuthStore } from '@/stores/auth'
import { useHostedStore } from '@/stores/hosted'
import { useNoticesStore } from '@/stores/notices'
import { getToken } from '@/api/session'
import { readStored, writeStored } from '@/lib/storage'
import CommunityLink from './CommunityLink.vue'
import Icon from './Icon.vue'
import PrefsMenu from './PrefsMenu.vue'

const { t } = useI18n()
const app = useAppStore()
const auth = useAuthStore()
const notices = useNoticesStore()
const hosted = useHostedStore()
const route = useRoute()
const router = useRouter()
const drawerOpen = ref(false)
const menuButton = ref<HTMLButtonElement | null>(null)
const rail = ref<HTMLElement | null>(null)

/** At lg (64rem, 1024 px by default) and up the rail is always on screen; below it is a drawer. */
// Same condition as Tailwind's lg (64rem), so the two never disagree under a larger default font size.
const wideQuery = typeof window.matchMedia === 'function' ? window.matchMedia('(min-width: 64rem)') : null
const wide = ref(wideQuery?.matches ?? false)
function onWideChange(e: MediaQueryListEvent): void {
  wide.value = e.matches
  if (e.matches) drawerOpen.value = false
}
/** A closed drawer is off-screen: out of the tab order and the accessibility tree. */
const railInert = computed(() => !wide.value && !drawerOpen.value)
/** An open drawer is modal: the page behind it cannot be reached until it closes. */
const pageInert = computed(() => !wide.value && drawerOpen.value)

function openDrawer(): void {
  drawerOpen.value = true
  // Once the rail is no longer inert, focus its first link.
  nextTick(() => rail.value?.querySelector<HTMLElement>('a[href], button:not([disabled])')?.focus())
}

/** Closes the drawer; `refocus` returns focus to the menu button (Esc, scrim), not on navigation. */
function closeDrawer(refocus = true): void {
  if (!drawerOpen.value) return
  drawerOpen.value = false
  if (refocus) nextTick(() => menuButton.value?.focus())
}

function toggleDrawer(): void {
  if (drawerOpen.value) closeDrawer()
  else openDrawer()
}

function onKeydown(e: KeyboardEvent): void {
  if (e.key === 'Escape' && drawerOpen.value && !wide.value) {
    e.preventDefault()
    closeDrawer()
  }
}

/*
 * Shell parts that arrive with a late answer (the notice banner, the hosted-accounts entry) would push the page
 * down once they appear. The last known answer for the signed-in user (this browser) reserves their space while
 * the fresh read is in flight; a definite failure or a confirmed absence releases it. A different answer then
 * still moves the page once, as before.
 */
type ShellMemory = { banner: boolean; hosted: boolean }
const memoryKey = computed(() => `aog:shell:${auth.user?.id ?? 0}`)
function readMemory(key: string): ShellMemory {
  try {
    const v = JSON.parse(readStored(key) || '{}') as { banner?: unknown; hosted?: unknown }
    return { banner: v.banner === true, hosted: v.hosted === true }
  } catch {
    return { banner: false, hosted: false }
  }
}
/** What the last visit of this user said; follows the user if the account changes under a mounted shell. */
const expected = ref<ShellMemory>(readMemory(memoryKey.value))
watch(memoryKey, (key) => (expected.value = readMemory(key)))
function remember(part: keyof ShellMemory, on: boolean): void {
  // An answer read with another session (the account was switched in another tab, which changes the stored token)
  // may describe someone else: it is not written into this user's memory.
  if (!auth.token || getToken() !== auth.token) return
  const key = memoryKey.value
  const current = readMemory(key)
  if (current[part] === on) return
  writeStored(key, JSON.stringify({ ...current, [part]: on }))
}
/**
 * The entry is known to be absent: the owned-accounts list answered with none, the self-onboarding config
 * answered "off" and the applications list answered with none. Anything else (pending, failed) is unknown.
 */
const hostedKnownAbsent = computed(
  () => hosted.loaded && !hosted.failed && !hosted.hasAny && hosted.onboard !== null && hosted.onboard.enabled !== true && hosted.hasApplications === false
)
/** A source of the hosted entry failed: nothing more is coming, so the reserved row goes. */
const hostedReadFailed = computed(() => hosted.failed || hosted.configFailed || hosted.appsFailed)
// `notices.loaded` turns true on an answer and on a failure alike: the reserve lasts exactly as long as the read.
const reserveBanner = computed(() => expected.value.banner && !notices.loaded)
const reserveHosted = computed(() => expected.value.hosted && !hosted.showEntry && !hostedKnownAbsent.value && !hostedReadFailed.value)
// Only answers are remembered: a failed read keeps the last known state.
watch(
  () => [notices.loaded && !notices.failed, !!notices.banner] as const,
  ([answered, has]) => {
    if (answered) remember('banner', has)
  }
)
watch(
  () => [hosted.showEntry, hostedKnownAbsent.value] as const,
  ([show, absent]) => {
    if (show) remember('hosted', true)
    else if (absent) remember('hosted', false)
  }
)

const nav = computed(() => [
  { to: '/dashboard', icon: 'overview' as const, label: t('nav.overview') },
  { to: '/keys', icon: 'key' as const, label: t('nav.keys') },
  { to: '/usage', icon: 'usage' as const, label: t('nav.usage') },
  // Owners of hosted accounts, or everyone while self-onboarding is open; unknown (loading or failed) stays hidden.
  ...(hosted.showEntry ? [{ to: '/hosted', icon: 'hosted' as const, label: t('nav.hosted') }] : []),
  { to: '/billing', icon: 'billing' as const, label: t('nav.billing') },
  ...(app.settings?.user_invite_enabled ? [{ to: '/invites', icon: 'invite' as const, label: t('nav.invites') }] : []),
  { to: '/account', icon: 'account' as const, label: t('nav.account') },
  { to: '/notices', icon: 'bell' as const, label: t('nav.notices'), count: notices.unread.length }
])

/** Re-checks hosted-account ownership and the self-onboarding switch when due (TTL / failure backoff in the store); never blocks. */
function checkHosted(): void {
  if (!auth.isAuthenticated) return
  hosted.ensureLoaded()
  hosted.ensureConfig()
}

function onVisibility(): void {
  if (document.visibilityState === 'visible') checkHosted()
}

watch(
  () => route.fullPath,
  () => {
    closeDrawer(false)
    checkHosted()
  }
)

onMounted(() => {
  if (!notices.loaded) notices.load().catch(() => undefined)
  checkHosted()
  window.addEventListener('focus', checkHosted)
  document.addEventListener('visibilitychange', onVisibility)
  document.addEventListener('keydown', onKeydown)
  wideQuery?.addEventListener('change', onWideChange)
})

onUnmounted(() => {
  window.removeEventListener('focus', checkHosted)
  document.removeEventListener('visibilitychange', onVisibility)
  document.removeEventListener('keydown', onKeydown)
  wideQuery?.removeEventListener('change', onWideChange)
})

async function signOut(): Promise<void> {
  await auth.logout()
  router.replace('/login')
}
</script>

<template>
  <div class="min-h-dvh bg-paper lg:grid lg:grid-cols-[13rem_1fr]">
    <!-- Mobile bar -->
    <!-- Inert under the open drawer too: Shift+Tab from the drawer must not reach the covered page header. -->
    <header :inert="pageInert || undefined" data-testid="app-header" class="sticky top-0 z-30 flex h-12 items-center justify-between border-b border-rule bg-shell px-4 lg:hidden">
      <RouterLink to="/dashboard" class="flex min-w-0 items-center gap-2 font-semibold text-ink no-underline">
        <img v-if="app.siteLogo" :src="app.siteLogo" alt="" class="h-6 w-6 rounded-sm object-contain" />
        <span class="truncate">{{ app.siteName }}</span>
      </RouterLink>
      <button
        ref="menuButton"
        type="button"
        class="btn btn-quiet btn-sm text-ink"
        :aria-expanded="drawerOpen"
        aria-controls="app-rail"
        :aria-label="t('nav.menu')"
        @click="toggleDrawer"
      >
        <Icon :name="drawerOpen ? 'close' : 'menu'" />
      </button>
    </header>

    <div v-if="drawerOpen" class="fixed inset-0 z-30 bg-[rgb(11_18_32/0.45)] lg:hidden" @click="closeDrawer()" />

    <!-- Rail -->
    <!-- Below lg the open drawer is modal (the page is inert): it is a named dialog then. -->
    <aside
      id="app-rail"
      ref="rail"
      :role="pageInert ? 'dialog' : undefined"
      :aria-modal="pageInert ? 'true' : undefined"
      :aria-label="pageInert ? t('nav.menu') : undefined"
      :inert="railInert || undefined"
      data-testid="app-rail"
      class="fixed inset-y-0 left-0 z-40 flex w-52 flex-col border-r border-rule bg-shell transition-transform duration-200 ease-out lg:sticky lg:top-0 lg:h-dvh lg:translate-x-0"
      :class="drawerOpen ? 'translate-x-0' : '-translate-x-full'"
    >
      <div class="flex items-center justify-between gap-2 pb-4 pl-5 pr-3 pt-5">
        <RouterLink to="/dashboard" class="flex min-w-0 items-center gap-2 text-ink no-underline">
          <img v-if="app.siteLogo" :src="app.siteLogo" alt="" class="h-6 w-6 rounded-sm object-contain" />
          <span class="truncate text-md font-semibold tracking-tight">{{ app.siteName }}</span>
        </RouterLink>
        <!-- The header (and its menu button) is inert while the drawer is open: closing happens here, Esc or the scrim. -->
        <button
          v-if="drawerOpen && !wide"
          type="button"
          class="btn btn-quiet btn-sm shrink-0 text-ink"
          :aria-label="t('common.close')"
          data-testid="drawer-close"
          @click="closeDrawer()"
        >
          <Icon name="close" />
        </button>
      </div>

      <nav class="flex-1 overflow-y-auto px-3" :aria-label="t('nav.main')">
        <ul class="space-y-0.5">
          <li v-for="item in nav" :key="item.to">
            <!-- The hosted entry's place, kept while its answer is pending (it was shown last time in this tab). -->
            <div v-if="item.to === '/billing' && reserveHosted" class="touch-target mb-0.5 flex h-9 items-center px-2.5" aria-hidden="true" data-testid="nav-hosted-reserve">
              <div class="skeleton h-3 w-24" />
            </div>
            <RouterLink
              :to="item.to"
              class="touch-target flex h-9 items-center gap-2.5 rounded px-2.5 text-sm text-ink-2 no-underline transition-colors duration-150 hover:bg-rule-soft hover:text-ink"
              active-class="!bg-blue-wash !text-blue font-medium"
              :class="route.path.startsWith(`${item.to}/`) && '!bg-blue-wash !text-blue font-medium'"
            >
              <Icon :name="item.icon" :size="17" />
              <span class="flex-1">{{ item.label }}</span>
              <span v-if="item.count" class="num rounded-sm bg-seal px-1.5 text-2xs leading-4 text-paper" :aria-label="t('notices.unreadCount', { n: item.count })">{{ item.count }}</span>
            </RouterLink>
          </li>
        </ul>
        <a
          v-if="auth.isAdmin"
          href="/admin/dashboard"
          class="touch-target mt-4 flex h-9 items-center gap-2.5 rounded border border-dashed border-rule px-2.5 text-sm text-ink-2 no-underline hover:border-ink-3 hover:text-ink"
        >
          <Icon name="console" :size="17" />
          <span>{{ t('nav.admin') }}</span>
        </a>
      </nav>

      <div class="border-t border-rule px-3 py-3">
        <!-- Where to look when something fails: one quiet line; each item only when it exists on this site. -->
        <nav :aria-label="t('nav.help')" class="mb-2 px-2 text-xs text-ink-3" data-testid="nav-help">
          <template v-if="app.statusPageEnabled"><RouterLink to="/status" class="text-ink-2 hover:text-ink">{{ t('status.footerLink') }}</RouterLink> · </template>
          <RouterLink to="/faq" class="text-ink-2 hover:text-ink">{{ t('faq.footerLink') }}</RouterLink>
          <template v-if="app.communityUrl"> · <CommunityLink kind="link" class="text-ink-2 hover:text-ink" /></template>
        </nav>
        <PrefsMenu compact />
        <div class="mt-2 flex items-center justify-between gap-2 px-2">
          <span class="min-w-0 truncate text-xs text-ink-3" :title="auth.user?.email">{{ auth.user?.email }}</span>
          <button type="button" class="btn btn-quiet btn-sm text-ink-2" :title="t('nav.signOut')" :aria-label="t('nav.signOut')" @click="signOut">
            <Icon name="logout" :size="15" />
          </button>
        </div>
      </div>
    </aside>

    <!-- Content -->
    <main class="min-w-0" :inert="pageInert || undefined" data-testid="app-main">
      <!-- The banner's height (py-2 + one 13 px line + rule), while the notices are still loading. -->
      <div v-if="reserveBanner" class="flex h-[2.375rem] items-center border-b border-rule bg-blue-wash px-5 lg:px-10" aria-hidden="true" data-testid="banner-reserve">
        <div class="skeleton h-3 w-48" />
      </div>
      <div
        v-else-if="notices.banner"
        class="flex items-center gap-3 border-b border-rule bg-blue-wash px-5 py-2 text-sm text-ink lg:px-10"
        role="note"
      >
        <Icon name="bell" :size="15" class="text-blue" />
        <span class="min-w-0 flex-1 truncate">{{ notices.banner.title }}</span>
        <RouterLink :to="{ path: '/notices', hash: `#n${notices.banner.id}` }" class="shrink-0">{{ t('notices.read') }}</RouterLink>
        <!-- A 44 px high hit area around the 14 px icon (pseudo-element), without making the banner taller or reaching the link. -->
        <button
          type="button"
          class="relative shrink-0 text-ink-3 before:absolute before:-inset-x-1.5 before:-inset-y-[15px] before:content-[''] hover:text-ink"
          :aria-label="t('common.dismiss')"
          @click="notices.markRead(notices.banner!.id)"
        >
          <Icon name="close" :size="14" />
        </button>
      </div>
      <div class="mx-auto w-full max-w-[72rem] px-5 pb-16 pt-6 lg:px-10 lg:pt-9">
        <slot />
      </div>
    </main>
  </div>
</template>
