<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import CommunityLink from '@/components/CommunityLink.vue'
import PrefsMenu from '@/components/PrefsMenu.vue'
import { useAppStore } from '@/stores/app'
import { useAuthStore } from '@/stores/auth'

/** AITP repository, the one client the site documents. */
const AITP_URL = 'https://github.com/2742zdz/AITP'

const { t } = useI18n()
const app = useAppStore()
const auth = useAuthStore()

/** Admin-set docs link: only http(s) URLs or site-relative paths become a link. */
const docUrl = computed(() => {
  const raw = app.settings?.doc_url?.trim() || ''
  if (/^\/(?![/\\])/.test(raw)) return raw
  try {
    const u = new URL(raw)
    return u.protocol === 'http:' || u.protocol === 'https:' ? u.href : ''
  } catch {
    return ''
  }
})
const contact = computed(() => app.settings?.contact_info?.trim() || '')
const year = new Date().getFullYear()
</script>

<template>
  <div class="flex min-h-dvh flex-col bg-paper">
    <header class="flex h-14 items-center justify-between px-5 sm:px-10">
      <RouterLink to="/" class="flex items-center gap-2 text-ink no-underline">
        <img v-if="app.siteLogo" :src="app.siteLogo" alt="" class="h-6 w-6 rounded-sm object-contain" />
        <span class="text-md font-semibold tracking-tight">{{ app.siteName }}</span>
      </RouterLink>
      <div class="flex items-center gap-1">
        <PrefsMenu compact />
        <RouterLink v-if="auth.isAuthenticated" to="/dashboard" class="btn btn-line btn-sm ml-1 no-underline">{{ t('landing.enter') }}</RouterLink>
        <RouterLink v-else to="/login" class="btn btn-line btn-sm ml-1 no-underline">{{ t('auth.signIn') }}</RouterLink>
      </div>
    </header>

    <slot />

    <footer class="border-t border-rule-soft">
      <div class="mx-auto flex w-full max-w-5xl flex-col gap-3 px-5 py-6 text-xs text-ink-3 sm:flex-row sm:items-center sm:justify-between sm:px-10">
        <nav class="flex flex-wrap gap-x-6 gap-y-2" :aria-label="t('landing.footerNav')">
          <RouterLink to="/key-usage">{{ t('landing.lookup') }}</RouterLink>
          <RouterLink to="/terms">{{ t('terms.footerLink') }}</RouterLink>
          <RouterLink to="/faq">{{ t('faq.footerLink') }}</RouterLink>
          <RouterLink v-if="app.statusPageEnabled" to="/status">{{ t('status.footerLink') }}</RouterLink>
          <CommunityLink kind="link" />
          <a :href="AITP_URL" target="_blank" rel="noopener noreferrer">{{ t('landing.aitpGithub') }}</a>
          <a v-if="docUrl" :href="docUrl" target="_blank" rel="noopener noreferrer">{{ t('landing.docs') }}</a>
          <span v-if="contact" class="min-w-0 [overflow-wrap:anywhere]">{{ t('landing.contact') }} {{ contact }}</span>
        </nav>
        <p class="num">© {{ year }} {{ app.siteName }}</p>
      </div>
    </footer>
  </div>
</template>
