<script setup lang="ts">
/**
 * 显示完整金额和时间: one switch for the hosted pages (kept in the hosted store), shown on each tab, so
 * phones — without hover — can see what the titles hold: exact amounts, full dates and times.
 */
import { useI18n } from 'vue-i18n'
import { useHostedStore } from '@/stores/hosted'

defineProps<{ testid?: string }>()
const { t } = useI18n()
const hosted = useHostedStore()
</script>

<template>
  <label class="inline-flex cursor-pointer items-center gap-2 text-xs text-ink-2">
    <input v-model="hosted.showExact" type="checkbox" class="accent-[var(--blue)]" :data-testid="testid ?? 'hosted-exact'" />
    {{ t('hosted.exactToggle') }}
  </label>
</template>
