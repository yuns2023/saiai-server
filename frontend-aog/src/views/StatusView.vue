<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import PublicLayout from '@/components/PublicLayout.vue'
import { fetchStatus, type StatusSnapshot, type TierState } from '@/api/status'
import { intlLocale } from '@/i18n'

const REFRESH_MS = 60_000

const { t } = useI18n()

/** loading: first read pending; ok: `data` holds a verified snapshot; disabled: 404; error: first read failed. */
const phase = ref<'loading' | 'ok' | 'disabled' | 'error'>('loading')
const data = ref<StatusSnapshot | null>(null)
/** The last refresh failed; `data` is the previous snapshot, shown with its own (old) time. */
const stale = ref(false)
const busy = ref(false)
const now = ref(Date.now())

let seq = 0
let lastAttempt = 0
let timer: number | undefined
let alive = true

/** One read; an older read that answers after a newer one was issued is dropped. */
async function load(): Promise<void> {
  const mine = ++seq
  lastAttempt = Date.now()
  schedule()
  busy.value = true
  const res = await fetchStatus()
  if (mine !== seq) return
  busy.value = false
  now.value = Date.now()
  if (res.kind === 'ok') {
    data.value = res.data
    stale.value = false
    phase.value = 'ok'
  } else if (res.kind === 'disabled') {
    data.value = null
    stale.value = false
    phase.value = 'disabled'
  } else if (data.value) {
    // Keep the last verified snapshot and its time; never re-stamp it.
    stale.value = true
  } else {
    phase.value = 'error'
  }
}

function visible(): boolean {
  return typeof document === 'undefined' || document.visibilityState !== 'hidden'
}

/** Next read 60 s after the latest one started (Retry and tab return included). Keeps
 *  probing after a 404 too, so a page switched back on recovers without a reload. */
function schedule(): void {
  window.clearTimeout(timer)
  if (!alive) return
  timer = window.setTimeout(() => {
    // Hidden tab: wait; the visibility handler reads as soon as it is shown again.
    if (visible()) void load()
  }, REFRESH_MS)
}

function onVisibility(): void {
  if (visible() && Date.now() - lastAttempt >= REFRESH_MS) void load()
}

onMounted(() => {
  void load()
  document.addEventListener('visibilitychange', onVisibility)
})

onBeforeUnmount(() => {
  alive = false
  seq++
  window.clearTimeout(timer)
  document.removeEventListener('visibilitychange', onVisibility)
})

const STATE_CLASS: Record<TierState, string> = {
  available: 'tag-ok',
  busy: 'tag-warn',
  closed: 'tag-off',
  unknown: 'tag-unknown'
}

function localTime(iso: string): string {
  return new Intl.DateTimeFormat(intlLocale(), {
    year: 'numeric', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', hour12: false
  }).format(new Date(iso))
}

/** ISO-style UTC, unambiguous in every locale: "2026-12-05 07:00". */
function utcTime(iso: string): string {
  return new Date(iso).toISOString().slice(0, 16).replace('T', ' ')
}

/** "12/05/2026, 15:00 (2026-12-05 07:00 UTC)" */
function bothTimes(iso: string): string {
  return t('status.localAndUtc', { local: localTime(iso), utc: utcTime(iso) })
}

function ago(iso: string): string {
  const s = Math.max(0, Math.round((now.value - Date.parse(iso)) / 1000))
  if (s < 60) return t('status.justNow')
  const m = Math.round(s / 60)
  if (m < 60) return t('status.minutesAgo', { n: m })
  const h = Math.round(m / 60)
  if (h < 48) return t('status.hoursAgo', { n: h })
  return t('status.daysAgo', { n: Math.round(h / 24) })
}

const checked = computed(() => {
  if (!data.value) return ''
  const at = data.value.generated_at
  return t('time.withRelative', { time: localTime(at), rel: ago(at) })
})

const noticeWindow = computed(() => {
  const n = data.value?.notice
  if (!n) return ''
  if (n.starts_at && n.ends_at) return t('status.noticeFromTo', { from: bothTimes(n.starts_at), to: bothTimes(n.ends_at) })
  if (n.starts_at) return t('status.noticeFrom', { from: bothTimes(n.starts_at) })
  if (n.ends_at) return t('status.noticeUntil', { to: bothTimes(n.ends_at) })
  return ''
})
</script>

<template>
  <PublicLayout>
    <main class="mx-auto w-full max-w-3xl flex-1 px-5 pb-20 pt-10 sm:px-10 sm:pt-16">
      <h1 class="headline text-[clamp(1.875rem,3.4vw,2.5rem)] font-semibold leading-[1.15] tracking-[-0.02em]">{{ t('status.title') }}</h1>

      <div v-if="phase === 'loading'" class="mt-10 space-y-3" data-test="loading" role="status" aria-busy="true">
        <span class="sr-only">{{ t('status.loading') }}</span>
        <div class="skeleton h-5 w-48" />
        <div class="skeleton h-12 w-full" />
        <div class="skeleton h-12 w-full" />
      </div>

      <p v-else-if="phase === 'disabled'" class="mt-10 text-sm text-ink-2" data-test="disabled">{{ t('status.disabled') }}</p>

      <div v-else-if="phase === 'error'" class="mt-10 rounded-sm border border-rule bg-shell px-4 py-4" role="alert" data-test="error">
        <p class="text-sm text-ink">{{ t('status.error') }}</p>
        <button type="button" class="btn btn-line btn-sm mt-3" :disabled="busy" data-test="retry" @click="load">{{ t('status.retry') }}</button>
      </div>

      <template v-else-if="data">
        <div
          v-if="data.maintenance.active"
          class="mt-8 rounded-sm border border-warn/40 bg-warn-wash px-4 py-3 text-sm text-ink"
          role="status"
          data-test="maintenance"
        >
          <p class="font-medium text-warn">{{ t('status.maintenanceTitle') }}</p>
          <p v-if="data.maintenance.message.trim()" class="msg mt-1 text-ink-2">{{ data.maintenance.message }}</p>
        </div>

        <div v-if="data.notice && data.notice.text.trim()" class="mt-6 rounded-sm border border-rule bg-shell px-4 py-3 text-sm" data-test="notice">
          <p class="font-medium text-ink">{{ t('status.noticeTitle') }}</p>
          <p class="msg mt-1 text-ink-2" data-test="notice-text">{{ data.notice.text }}</p>
          <p v-if="noticeWindow" class="num mt-2 text-xs text-ink-3" data-test="notice-window">{{ noticeWindow }}</p>
        </div>

        <section class="mt-10">
          <h2 class="rule-double pb-2.5 text-lg font-semibold">{{ t('status.section') }}</h2>
          <p v-if="!data.tiers.length" class="py-4 text-sm text-ink-2" data-test="empty">{{ t('status.empty') }}</p>
          <ul v-else class="mt-1">
            <li
              v-for="tier in data.tiers"
              :key="tier.id"
              class="flex items-center justify-between gap-4 border-b border-rule-soft py-3.5"
              data-test="tier"
            >
              <span class="min-w-0 text-sm font-medium text-ink [overflow-wrap:anywhere]">{{ tier.name }}</span>
              <!-- A failed refresh never leaves a current-looking (green) state: the old value is greyed and labelled as the last check. -->
              <span class="tag shrink-0" :class="stale ? 'tag-unknown' : STATE_CLASS[tier.state]" :data-state="tier.state" :data-stale="stale || undefined" data-test="chip">
                <span class="dot" aria-hidden="true" />{{ stale ? t('status.lastState', { state: t(`status.state.${tier.state}`) }) : t(`status.state.${tier.state}`) }}
              </span>
            </li>
          </ul>
        </section>

        <div class="mt-5 space-y-2 text-xs leading-relaxed text-ink-3">
          <p class="flex flex-wrap items-center gap-x-3 gap-y-1">
            <span v-if="stale" class="num text-warn" role="status" data-test="stale">{{ t('status.stale', { time: checked }) }}</span>
            <span v-else class="num" data-test="checked">{{ t('status.checkedAt', { time: checked }) }}</span>
            <button v-if="stale" type="button" class="underline underline-offset-2 hover:text-ink" :disabled="busy" data-test="retry" @click="load">
              {{ t('status.retry') }}
            </button>
          </p>
          <p data-test="footnote">{{ t('status.footnote') }}</p>
        </div>
      </template>
    </main>
  </PublicLayout>
</template>

<style scoped>
.headline {
  word-break: keep-all;
  overflow-wrap: anywhere;
}
.msg {
  white-space: pre-line;
  overflow-wrap: anywhere;
}
.dot {
  display: inline-block;
  width: 0.4rem;
  height: 0.4rem;
  margin-right: 0.35rem;
  border-radius: 9999px;
  background: currentColor;
}
.tag-unknown {
  background: transparent;
  color: var(--ink-2);
  box-shadow: inset 0 0 0 1px var(--rule);
}
.tag-unknown .dot {
  background: transparent;
  box-shadow: inset 0 0 0 1px currentColor;
}
</style>
