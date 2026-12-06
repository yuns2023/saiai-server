<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import PublicLayout from '@/components/PublicLayout.vue'
import { EARNING_FREEZE_DAYS, OWNER_SHARE_PERCENT, PAYOUT_MIN_USD, PLATFORM_CUT_PERCENT, TERMS_LAST_UPDATED } from '@/lib/siteFacts'

const { t } = useI18n()

/** Figures come from siteFacts so they are stated once across the site. */
const money = { share: OWNER_SHARE_PERCENT, cut: PLATFORM_CUT_PERCENT, days: EARNING_FREEZE_DAYS, min: PAYOUT_MIN_USD }

const userPoints = ['terms.user1', 'terms.user2', 'terms.user3', 'terms.user4']
const ownerPoints = ['terms.owner1', 'terms.owner2', 'terms.owner3']
</script>

<template>
  <PublicLayout>
    <main class="mx-auto w-full max-w-3xl flex-1 px-5 pb-20 pt-10 sm:px-10 sm:pt-16">
      <h1 class="headline text-[clamp(1.875rem,3.4vw,2.5rem)] font-semibold leading-[1.15] tracking-[-0.02em]">{{ t('terms.title') }}</h1>
      <p class="num mt-3 text-sm text-ink-3">{{ t('terms.lastUpdated', { date: TERMS_LAST_UPDATED }) }}</p>

      <section class="mt-10">
        <h2 class="rule-double pb-2.5 text-lg font-semibold">{{ t('terms.usersTitle') }}</h2>
        <ol class="mt-1">
          <li v-for="p in userPoints" :key="p" class="border-b border-rule-soft py-3 text-sm leading-relaxed text-ink-2">{{ t(p, money) }}</li>
        </ol>
      </section>

      <section class="mt-10">
        <h2 class="rule-double pb-2.5 text-lg font-semibold">{{ t('terms.ownersTitle') }}</h2>
        <ol class="mt-1">
          <li v-for="p in ownerPoints" :key="p" class="border-b border-rule-soft py-3 text-sm leading-relaxed text-ink-2">{{ t(p, money) }}</li>
        </ol>
      </section>

      <p class="mt-8 text-sm leading-relaxed text-ink-3">{{ t('terms.change') }}</p>
    </main>
  </PublicLayout>
</template>

<style scoped>
.headline {
  word-break: keep-all;
  overflow-wrap: anywhere;
}
p,
li {
  text-wrap: pretty;
}
</style>
