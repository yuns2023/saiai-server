<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import PublicLayout from '@/components/PublicLayout.vue'
import { EARNING_FREEZE_DAYS, OWNER_SHARE_PERCENT } from '@/lib/siteFacts'

const { t } = useI18n()

/** Earnings answer reuses the single source for the share and the hold. */
const money = { share: OWNER_SHARE_PERCENT, days: EARNING_FREEZE_DAYS }

const userQa = [
  { q: 'faq.q1', a: 'faq.a1' },
  { q: 'faq.q2', a: 'faq.a2' },
  { q: 'faq.q3', a: 'faq.a3' }
]
const ownerQa = [
  { q: 'faq.q4', a: 'faq.a4' },
  { q: 'faq.q5', a: 'faq.a5' },
  { q: 'faq.q6', a: 'faq.a6' }
]
</script>

<template>
  <PublicLayout>
    <main class="mx-auto w-full max-w-3xl flex-1 px-5 pb-20 pt-10 sm:px-10 sm:pt-16">
      <h1 class="headline text-[clamp(1.875rem,3.4vw,2.5rem)] font-semibold leading-[1.15] tracking-[-0.02em]">{{ t('faq.title') }}</h1>

      <section class="mt-10">
        <h2 class="rule-double pb-2.5 text-lg font-semibold">{{ t('faq.usersTitle') }}</h2>
        <dl class="mt-1">
          <div v-for="item in userQa" :key="item.q" class="border-b border-rule-soft py-4">
            <dt class="text-sm font-medium text-ink">{{ t(item.q) }}</dt>
            <dd class="mt-1.5 text-sm leading-relaxed text-ink-2">{{ t(item.a, money) }}</dd>
          </div>
        </dl>
      </section>

      <section class="mt-10">
        <h2 class="rule-double pb-2.5 text-lg font-semibold">{{ t('faq.ownersTitle') }}</h2>
        <dl class="mt-1">
          <div v-for="item in ownerQa" :key="item.q" class="border-b border-rule-soft py-4">
            <dt class="text-sm font-medium text-ink">{{ t(item.q) }}</dt>
            <dd class="mt-1.5 text-sm leading-relaxed text-ink-2">{{ t(item.a, money) }}</dd>
          </div>
        </dl>
      </section>
    </main>
  </PublicLayout>
</template>

<style scoped>
.headline {
  word-break: keep-all;
  overflow-wrap: anywhere;
}
dd,
dt {
  text-wrap: pretty;
}
</style>
