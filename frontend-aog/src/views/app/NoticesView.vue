<script setup lang="ts">
import { nextTick, onMounted, onUnmounted, ref } from 'vue'
import { useRoute } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { intlLocale } from '@/i18n'
import { dateTime } from '@/lib/format'
import { renderMarkdown } from '@/lib/markdown'
import { useNoticesStore } from '@/stores/notices'

const { t } = useI18n()
const route = useRoute()
const notices = useNoticesStore()

const newInSession = ref<Set<number>>(new Set())

let gone = false
onUnmounted(() => {
  gone = true
})

/**
 * What opening the page does; 重试 after a failed read does the same. The store shares one read between the
 * shell and this page, so the list marked read here is the one on screen. Nothing is marked once the page is left.
 */
async function open(): Promise<void> {
  await notices.load().catch(() => undefined)
  await nextTick()
  if (gone) return
  const anchor = /^#n\d+$/.test(route.hash) ? route.hash.slice(1) : ''
  if (anchor) document.getElementById(anchor)?.scrollIntoView({ block: 'start' })
  // Remember which notices arrived unread in this visit before marking them read so the user can spot them.
  const unreadIds = notices.unread.map((n) => n.id)
  if (unreadIds.length) newInSession.value = new Set([...newInSession.value, ...unreadIds])
  // Opening the page counts as reading what is on it.
  for (const n of notices.unread) notices.markRead(n.id)
}

onMounted(open)
</script>

<template>
  <section aria-labelledby="notices-page-title" class="max-w-3xl">
    <h1 id="notices-page-title" class="text-lg font-semibold tracking-tight">{{ t('nav.notices') }}</h1>
    <div v-if="!notices.loaded" class="mt-6 space-y-3"><div v-for="i in 3" :key="i" class="skeleton h-16" /></div>
    <template v-else>
      <!-- A failed read is said as such; notices read earlier (if any) stay listed below it, never "no notices". -->
      <p v-if="notices.failed" class="mt-6 text-sm text-seal" role="alert" data-testid="notices-error">
        {{ t('common.loadFailed') }} <button type="button" class="btn btn-quiet btn-sm" @click="open">{{ t('common.retry') }}</button>
      </p>
      <p v-if="!notices.items.length && !notices.failed" class="mt-6 border-t border-rule-strong py-8 text-sm text-ink-2" data-testid="notices-empty">{{ t('notices.empty') }}</p>
      <ol v-else-if="notices.items.length" class="mt-5 border-t border-rule-strong">
        <li v-for="n in notices.items" :id="`n${n.id}`" :key="n.id" class="scroll-mt-6 border-b border-rule py-5">
          <div class="flex flex-wrap items-baseline justify-between gap-x-4 gap-y-1">
            <div class="flex min-w-0 items-center gap-2">
              <h2 class="text-md font-semibold">{{ n.title }}</h2>
              <span v-if="newInSession.has(n.id)" class="tag shrink-0 bg-blue-wash text-blue" data-testid="notice-new">{{ t('notices.new') }}</span>
            </div>
            <time class="num text-xs text-ink-3" :datetime="n.starts_at || n.created_at">{{ dateTime(n.starts_at || n.created_at, intlLocale()) }}</time>
          </div>
          <!-- eslint-disable-next-line vue/no-v-html -- sanitized with DOMPurify -->
          <div class="prose-notice mt-2 text-sm leading-relaxed text-ink-2" v-html="renderMarkdown(n.content)" />
        </li>
      </ol>
    </template>
  </section>
</template>

<style scoped>
.prose-notice {
  /* A long URL or identifier wraps instead of widening the page at 320 px. */
  overflow-wrap: anywhere;
}
.prose-notice :deep(p) {
  margin: 0.5em 0;
  max-width: 70ch;
}
.prose-notice :deep(pre) {
  max-width: 100%;
  overflow-x: auto;
  overflow-wrap: normal;
}
.prose-notice :deep(a) {
  color: var(--blue);
}
.prose-notice :deep(ul),
.prose-notice :deep(ol) {
  padding-left: 1.25em;
  list-style: revert;
}
.prose-notice :deep(code) {
  font-family: var(--font-mono);
  font-size: 0.92em;
  background: var(--shell);
  padding: 0 0.25em;
  border-radius: 3px;
}
.prose-notice :deep(img) {
  max-width: 100%;
}
</style>
