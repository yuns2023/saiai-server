<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import PrefsMenu from '@/components/PrefsMenu.vue'
import InviteHint from '@/components/InviteHint.vue'
import { useAppStore } from '@/stores/app'
import { useAuthStore } from '@/stores/auth'

const AITP_URL = 'https://github.com/2742zdz/AITP'
/** Product name kept on one line wherever it appears in the headline. */
const KEEP_TOGETHER = 'Claude Code'

const { t } = useI18n()
const app = useAppStore()
const auth = useAuthStore()
const canRegister = computed(() => app.settings?.registration_enabled !== false)
const inviteOnly = computed(() => canRegister.value && app.settings?.invitation_code_enabled === true)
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

/**
 * Headline from the translations, never from site_subtitle: the site serves
 * visitors in both languages and the subtitle setting holds one language only.
 * Split so "Claude Code" never breaks across lines.
 */
const headline = computed(() =>
  t('landing.headline')
    .split(KEEP_TOGETHER)
    .flatMap((part, i) => (i === 0 ? [{ text: part, keep: false }] : [{ text: KEEP_TOGETHER, keep: true }, { text: part, keep: false }]))
)

/** Signed-out visitors go to sign-up (or sign-in while registration is closed), then on to the page they picked. */
const entry = (target: string) => ({ path: canRegister.value ? '/register' : '/login', query: { redirect: target } })

/** The two kinds of visitor, one card each: what they get, and where to start. */
const roles = computed(() => [
  {
    id: 'use',
    title: 'landing.useTitle',
    points: ['landing.use1', 'landing.use2', 'landing.use3'],
    cta: auth.isAuthenticated ? 'landing.useCtaSignedIn' : 'landing.useCta',
    to: auth.isAuthenticated ? '/keys' : entry('/keys'),
    primary: true
  },
  {
    id: 'share',
    title: 'landing.shareTitle',
    points: ['landing.share1', 'landing.share2', 'landing.share3'],
    cta: auth.isAuthenticated ? 'landing.shareCtaSignedIn' : 'landing.shareCta',
    to: auth.isAuthenticated ? '/hosted' : entry('/hosted'),
    primary: false
  }
])
</script>

<template>
  <div class="flex min-h-dvh flex-col bg-paper">
    <header class="flex h-14 items-center justify-between px-5 sm:px-10">
      <span class="flex items-center gap-2">
        <img v-if="app.siteLogo" :src="app.siteLogo" alt="" class="h-6 w-6 rounded-sm object-contain" />
        <span class="text-md font-semibold tracking-tight">{{ app.siteName }}</span>
      </span>
      <div class="flex items-center gap-1">
        <PrefsMenu compact />
        <RouterLink v-if="auth.isAuthenticated" to="/dashboard" class="btn btn-line btn-sm ml-1 no-underline">{{ t('landing.enter') }}</RouterLink>
        <RouterLink v-else to="/login" class="btn btn-line btn-sm ml-1 no-underline">{{ t('auth.signIn') }}</RouterLink>
      </div>
    </header>

    <main class="mx-auto flex w-full max-w-5xl flex-1 flex-col justify-center px-5 pb-16 pt-10 sm:px-10 sm:pt-16">
      <h1 class="headline max-w-[40rem] text-[clamp(2.125rem,4.4vw,3.25rem)] font-semibold leading-[1.15] tracking-[-0.02em]">
        <template v-for="(seg, i) in headline" :key="i">
          <span v-if="seg.keep" class="whitespace-nowrap">{{ seg.text }}</span>
          <template v-else>{{ seg.text }}</template>
        </template>
      </h1>
      <p class="mt-5 max-w-[38rem] text-md leading-relaxed text-ink-2">{{ t('landing.sub') }}</p>

      <div v-if="inviteOnly && !auth.isAuthenticated" class="mt-4 max-w-[38rem] text-sm text-ink-3">
        <p>{{ t('landing.inviteOnly') }}</p>
        <InviteHint />
      </div>

      <section :aria-label="t('landing.rolesLabel')" class="mt-10 grid gap-5 md:grid-cols-2">
        <article v-for="role in roles" :key="role.id" :data-testid="`landing-${role.id}`" class="flex flex-col border border-rule bg-paper px-6 pb-6 pt-5 shadow-[0_18px_40px_-30px_rgb(20_32_58/0.3)] dark:shadow-[0_18px_40px_-24px_rgb(11_18_32/0.9)]">
          <h2 class="rule-double pb-2.5 text-lg font-semibold">{{ t(role.title) }}</h2>
          <ul class="mb-6 mt-1 flex-1">
            <li v-for="p in role.points" :key="p" class="border-b border-rule-soft py-3 text-sm leading-relaxed text-ink-2">{{ t(p) }}</li>
          </ul>
          <RouterLink :to="role.to" class="btn h-11 self-start px-6 text-base no-underline" :class="role.primary ? 'btn-primary' : 'btn-line'">{{ t(role.cta) }}</RouterLink>
        </article>
      </section>

    </main>

    <footer class="border-t border-rule-soft">
      <div class="mx-auto flex w-full max-w-5xl flex-col gap-3 px-5 py-6 text-xs text-ink-3 sm:flex-row sm:items-center sm:justify-between sm:px-10">
        <nav class="flex flex-wrap gap-x-6 gap-y-2" :aria-label="t('landing.footerNav')">
          <RouterLink to="/key-usage">{{ t('landing.lookup') }}</RouterLink>
          <a :href="AITP_URL" target="_blank" rel="noopener noreferrer">{{ t('landing.aitpGithub') }}</a>
          <a v-if="docUrl" :href="docUrl" target="_blank" rel="noopener noreferrer">{{ t('landing.docs') }}</a>
          <span v-if="contact" class="min-w-0 [overflow-wrap:anywhere]">{{ t('landing.contact') }} {{ contact }}</span>
        </nav>
        <p class="num">© {{ year }} {{ app.siteName }}</p>
      </div>
    </footer>
  </div>
</template>

<style scoped>
/* CJK breaks only at spaces, so the headline never splits mid-phrase. */
.headline {
  word-break: keep-all;
  overflow-wrap: anywhere;
}
p,
li {
  text-wrap: pretty;
}
</style>
