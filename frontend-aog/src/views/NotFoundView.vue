<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import PublicLayout from '@/components/PublicLayout.vue'
const { t } = useI18n()
</script>

<template>
  <PublicLayout>
    <main class="mx-auto flex w-full max-w-md flex-1 flex-col justify-start px-5 pb-16 pt-[min(12vh,7rem)]">
      <h1 class="rule-double pb-3 text-xl font-semibold tracking-tight">{{ t('notFound.title') }}</h1>
      <p class="mt-3 text-sm text-ink-2">{{ t('notFound.lead') }}</p>
      <div class="mt-6">
        <RouterLink to="/" class="btn btn-line no-underline">{{ t('notFound.home') }}</RouterLink>
      </div>
    </main>
  </PublicLayout>
</template>
