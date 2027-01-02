<script setup lang="ts">
import { useAppStore } from '@/stores/app'
import { useAdminContact } from '@/lib/contact'
import CommunityLink from './CommunityLink.vue'
import Icon from './Icon.vue'

const app = useAppStore()
/** An error only an administrator can resolve keeps its contact line in the toast too (the block that showed it may be gone). */
const needsAdmin = useAdminContact()
</script>

<template>
  <div class="pointer-events-none fixed inset-x-0 top-3 z-50 flex flex-col items-center gap-2 px-3" aria-live="polite">
    <TransitionGroup name="toast">
      <div
        v-for="t in app.toasts"
        :key="t.id"
        :role="t.kind === 'error' ? 'alert' : 'status'"
        class="pointer-events-auto flex max-w-md items-start gap-2 rounded border bg-paper px-3 py-2 text-sm shadow-[0_6px_20px_-8px_rgb(20_32_58/0.35)] dark:shadow-[0_8px_24px_-6px_rgb(0_0_0/0.65)]"
        :class="t.kind === 'error' ? 'border-seal text-seal' : t.kind === 'ok' ? 'border-ok text-ink' : 'border-rule text-ink'"
      >
        <Icon v-if="t.kind === 'ok'" name="check" class="mt-0.5 text-ok" />
        <span class="min-w-0 break-words" data-testid="toast-text">{{ t.text }}<CommunityLink v-if="t.kind === 'error' && needsAdmin(t.text)" kind="admin" /></span>
        <button
          type="button"
          class="relative ml-1 mt-0.5 shrink-0 text-ink-3 before:absolute before:-inset-[15px] before:content-[''] hover:text-ink"
          :aria-label="$t('common.close')"
          @click="app.dismiss(t.id)"
        >
          <Icon name="close" :size="14" />
        </button>
      </div>
    </TransitionGroup>
  </div>
</template>

<style scoped>
.toast-enter-active,
.toast-leave-active {
  transition:
    opacity 180ms ease-out,
    transform 180ms cubic-bezier(0.16, 1, 0.3, 1);
}
.toast-enter-from,
.toast-leave-to {
  opacity: 0;
  transform: translateY(-6px);
}
</style>
