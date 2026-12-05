<script setup lang="ts">
/**
 * The community link (admin setting community_url, a Telegram group) where a buyer gets stuck. Renders
 * nothing at all while the setting is empty or not a plain https URL (app.communityUrl).
 *
 * kind: which sentence — the link sits on the words "Telegram group" inside it; 'link' is the bare link
 * (footer). The root element is a <span>; callers give it its block / spacing classes.
 */
import { useI18n } from 'vue-i18n'
import { useAppStore } from '@/stores/app'

defineProps<{ kind: 'register' | 'topup' | 'faqA' | 'faqErrors' | 'link' }>()
const { t } = useI18n()
const app = useAppStore()
</script>

<template>
  <a v-if="app.communityUrl && kind === 'link'" :href="app.communityUrl" target="_blank" rel="noopener noreferrer" :data-testid="`community-${kind}`">{{ t('community.group') }}</a>
  <i18n-t v-else-if="app.communityUrl" :keypath="`community.${kind}`" tag="span" scope="global" :data-testid="`community-${kind}`">
    <template #group>
      <a :href="app.communityUrl" target="_blank" rel="noopener noreferrer">{{ t('community.group') }}</a>
    </template>
  </i18n-t>
</template>
