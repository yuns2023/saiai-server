<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import PublicLayout from '@/components/PublicLayout.vue'
import InviteHint from '@/components/InviteHint.vue'
import { useAppStore } from '@/stores/app'
import { useAuthStore } from '@/stores/auth'
import { ASK_MAX_PERCENT, ASK_MIN_PERCENT, FABLE_RATE_MULTIPLIER, OWNER_SHARE_PERCENT, PAYOUT_MIN_USD, PRICE_EXAMPLE_LIST_USD } from '@/lib/siteFacts'
import { PLATFORM_META, visiblePlatforms } from '@/lib/platforms'

/** Product name kept on one line wherever it appears in the headline. */
const KEEP_TOGETHER = 'Claude Code'

/** Whole dollars stay whole ("$3"), anything else gets cents. */
const usd = (n: number) => '$' + (Number.isInteger(n) ? String(n) : n.toFixed(2))

/** Price figures for the headline, example and note, all from siteFacts so a figure never drifts. */
const price = {
  min: ASK_MIN_PERCENT,
  max: ASK_MAX_PERCENT,
  list: usd(PRICE_EXAMPLE_LIST_USD),
  /** "$3–$30"; rendered in a nowrap span so the range never splits across lines. */
  example: usd((PRICE_EXAMPLE_LIST_USD * ASK_MIN_PERCENT) / 100) + '–' + usd((PRICE_EXAMPLE_LIST_USD * ASK_MAX_PERCENT) / 100),
  fable: FABLE_RATE_MULTIPLIER
}

const { t } = useI18n()
const app = useAppStore()
const auth = useAuthStore()
const canRegister = computed(() => app.settings?.registration_enabled !== false)
const inviteOnly = computed(() => canRegister.value && app.settings?.invitation_code_enabled === true)
const tools = computed(() =>
  visiblePlatforms(app.platformVisibility)
    .map((p) => PLATFORM_META[p].displayName)
    .join(' · ')
)

/**
 * Headline from the translations, never from site_subtitle: the site serves
 * visitors in both languages and the subtitle setting holds one language only.
 * Split so "Claude Code" and the price range ("3–30%", "3%–30%") never
 * break across lines.
 */
const KEEP_PATTERN = new RegExp(`(${KEEP_TOGETHER}|\\d+%?–\\d+%)`)
const headline = computed(() =>
  t('landing.headline', price)
    .split(KEEP_PATTERN)
    .filter((part) => part !== '')
    .map((part) => ({ text: part, keep: KEEP_PATTERN.test(part) }))
)

/**
 * Signed-out visitors go to sign-up (or sign-in while registration is closed), then on to the page they picked.
 * firstRun: a new account starts on the overview (no redirect), where the first steps are; signing in still
 * goes on to `target`.
 */
const entry = (target: string, firstRun = false) =>
  canRegister.value && firstRun ? { path: '/register' } : { path: canRegister.value ? '/register' : '/login', query: { redirect: target } }

/** The two kinds of visitor, one card each: what they get, and where to start. */
const roles = computed(() => [
  {
    id: 'use',
    title: 'landing.useTitle',
    points: ['landing.use1', 'landing.use2', 'landing.use3'],
    cta: auth.isAuthenticated ? 'landing.useCtaSignedIn' : 'landing.useCta',
    to: auth.isAuthenticated ? '/keys' : entry('/keys', true),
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
  <PublicLayout>
    <main class="mx-auto flex w-full max-w-5xl flex-1 flex-col justify-center px-5 pb-16 pt-10 sm:px-10 sm:pt-16">
      <h1 class="headline max-w-[40rem] text-[clamp(2.125rem,4.4vw,3.25rem)] font-semibold leading-[1.15] tracking-[-0.02em]">
        <template v-for="(seg, i) in headline" :key="i">
          <span v-if="seg.keep" class="whitespace-nowrap">{{ seg.text }}</span>
          <template v-else>{{ seg.text }}</template>
        </template>
      </h1>
      <i18n-t keypath="landing.sub" tag="p" scope="global" class="mt-5 max-w-[38rem] text-md leading-relaxed text-ink-2" data-testid="landing-sub">
        <template #tools><span data-testid="landing-tools">{{ tools }}</span></template>
        <template #min>{{ price.min }}</template>
        <template #max>{{ price.max }}</template>
        <template #list>{{ price.list }}</template>
        <template #example><span class="whitespace-nowrap">{{ price.example }}</span></template>
      </i18n-t>
      <p class="mt-2 max-w-[38rem] text-sm leading-relaxed text-ink-3" data-testid="landing-price-note">{{ t('landing.priceNote', price) }}</p>

      <div v-if="inviteOnly && !auth.isAuthenticated" class="mt-4 max-w-[38rem] text-sm text-ink-3">
        <p>{{ t('landing.inviteOnly') }}</p>
        <InviteHint />
      </div>

      <section :aria-label="t('landing.rolesLabel')" class="mt-10 grid gap-5 md:grid-cols-2">
        <article v-for="role in roles" :key="role.id" :data-testid="`landing-${role.id}`" class="flex flex-col border border-rule bg-paper px-6 pb-6 pt-5 shadow-[0_18px_40px_-30px_rgb(20_32_58/0.3)] dark:shadow-[0_18px_40px_-24px_rgb(11_18_32/0.9)]">
          <h2 class="rule-double pb-2.5 text-lg font-semibold">{{ t(role.title) }}</h2>
          <ul class="mb-6 mt-1 flex-1">
            <li v-for="p in role.points" :key="p" class="border-b border-rule-soft py-3 text-sm leading-relaxed text-ink-2">{{ t(p, { share: OWNER_SHARE_PERCENT, min: PAYOUT_MIN_USD, tools }) }}</li>
          </ul>
          <RouterLink :to="role.to" class="btn h-11 self-start px-6 text-base no-underline" :class="role.primary ? 'btn-primary' : 'btn-line'">{{ t(role.cta) }}</RouterLink>
        </article>
      </section>

    </main>
  </PublicLayout>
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
