<script setup lang="ts">
/**
 * The community link (admin setting community_url, a Telegram group) where a buyer gets stuck. Renders
 * nothing at all while the setting is empty or not a plain https URL (app.communityUrl).
 *
 * kind: which sentence — the link sits on the words "Telegram group" inside it; 'link' is the bare link
 * (footer). The root element is a <span>; callers give it its block / spacing classes. Inside a sentence the
 * link carries a send icon, an underline and medium weight so it stands out from the text around it (the
 * site's plain links are blue only, too close to the body ink); the footer link stays like its neighbours.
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
      <a :href="app.communityUrl" target="_blank" rel="noopener noreferrer" class="community-link"
        ><svg class="mr-1 inline-block h-[1em] w-[1em] align-[-0.15em]" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M22 2 11 13" /><path d="M22 2 15 22l-4-9-9-4 20-7z" /></svg>{{ t('community.group') }}</a
      >
    </template>
  </i18n-t>
</template>

<style scoped>
.community-link {
  font-weight: 500;
  text-decoration-line: underline;
  white-space: nowrap;
}
</style>
