<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import PublicLayout from '@/components/PublicLayout.vue'
import StatusAvailability from '@/components/StatusAvailability.vue'
import { fetchStatus, type StatusSnapshot, type StatusTier, type StepState, type TierState } from '@/api/status'
import { intlLocale } from '@/i18n'
import { listPercent } from '@/lib/market'
import { NO_DATA, stepStateKey } from '@/lib/statusLadder'
import { PLATFORM_META, PLATFORM_ORDER, visiblePlatforms, type SupportedPlatform } from '@/lib/platforms'
import { FABLE_RATE_MULTIPLIER } from '@/lib/siteFacts'
import { useAppStore } from '@/stores/app'

const REFRESH_MS = 60_000
/** A sample older than this is never shown as current, even when it came back in a 200. */
const STALE_AFTER_MS = 5 * 60_000
/** How often the relative time and the freshness check re-evaluate while the tab is visible. */
const CLOCK_MS = 30_000

const { t } = useI18n()
const app = useAppStore()
const tools = computed(() =>
  visiblePlatforms(app.platformVisibility)
    .map((p) => PLATFORM_META[p].displayName)
    .join(' · ')
)

const tierGroups = computed(() => {
  const tiers = data.value?.tiers ?? []
  const byPlatform = new Map<SupportedPlatform, StatusTier[]>()
  for (const tier of tiers) {
    const list = byPlatform.get(tier.platform) ?? []
    list.push(tier)
    byPlatform.set(tier.platform, list)
  }
  return PLATFORM_ORDER.filter((p) => byPlatform.has(p)).map((p) => ({
    platform: p,
    label: PLATFORM_META[p].displayName,
    tiers: byPlatform.get(p)!
  }))
})
const showPlatformHeaders = computed(() => tierGroups.value.length > 1)

/** loading: first read pending; ok: `data` holds a verified snapshot; disabled: 404; error: first read failed. */
const phase = ref<'loading' | 'ok' | 'disabled' | 'error'>('loading')
const data = ref<StatusSnapshot | null>(null)
/** The last refresh failed; `data` is the previous snapshot, shown with its own (old) time. */
const failed = ref(false)
const busy = ref(false)
const now = ref(Date.now())
/** The sample itself is too old (client clock; skew only makes this more conservative). */
const outdated = computed(() => !!data.value && now.value - Date.parse(data.value.generated_at) > STALE_AFTER_MS)
/** Either way, nothing on screen may look current: chips greyed, banner dated. */
const stale = computed(() => failed.value || outdated.value)

let seq = 0
let lastAttempt = 0
let timer: number | undefined
let clock: number | undefined
let expiry: number | undefined

/** Re-evaluate freshness exactly when the shown sample turns 5 minutes old (not on the next 30 s clock tick). */
function scheduleExpiry(): void {
  window.clearTimeout(expiry)
  if (!data.value) return
  const left = Date.parse(data.value.generated_at) + STALE_AFTER_MS - Date.now()
  if (left >= 0) expiry = window.setTimeout(() => (now.value = Date.now()), left + 1)
}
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
    failed.value = false
    phase.value = 'ok'
  } else if (res.kind === 'disabled') {
    data.value = null
    failed.value = false
    phase.value = 'disabled'
  } else if (data.value) {
    // Keep the last verified snapshot and its time; never re-stamp it.
    failed.value = true
  } else {
    phase.value = 'error'
  }
  scheduleExpiry()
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
  if (!visible()) return
  // Re-check freshness first, so greens from hours ago grey out while the new read is in flight.
  now.value = Date.now()
  if (lastAttempt === 0 || Date.now() - lastAttempt >= REFRESH_MS) void load()
}

onMounted(() => {
  // A tab opened in the background reads once it is first shown.
  if (visible()) void load()
  clock = window.setInterval(() => {
    if (visible()) now.value = Date.now()
  }, CLOCK_MS)
  document.addEventListener('visibilitychange', onVisibility)
})

onBeforeUnmount(() => {
  alive = false
  seq++
  window.clearTimeout(timer)
  window.clearTimeout(expiry)
  window.clearInterval(clock)
  document.removeEventListener('visibilitychange', onVisibility)
})

const STATE_CLASS: Record<TierState, string> = {
  available: 'tag-ok',
  busy: 'tag-warn',
  closed: 'tag-off',
  unknown: 'tag-unknown'
}

/** Price-ladder steps: text colour only (each row is one line of the receipt, not a chip). */
const STEP_CLASS: Record<StepState, string> = {
  ample: 'text-ok',
  tight: 'text-warn',
  none: 'text-seal',
  unknown: 'text-ink-3'
}

function stepLabel(state: StepState): string {
  const key = stepStateKey(state)
  return key ? t(key) : NO_DATA
}

/** Some plan carries a ladder: the page says once what the steps estimate. */
const hasLadder = computed(() => !!data.value?.tiers.some((t) => t.price_steps?.length))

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

/** The notice, unless its window has already ended (client clock) — a stale snapshot can carry an old one. */
const notice = computed(() => {
  const n = data.value?.notice
  if (!n || !n.text.trim()) return null
  if (n.ends_at && Date.parse(n.ends_at) <= now.value) return null
  return n
})

const noticeWindow = computed(() => {
  const n = notice.value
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
        <p class="mt-2 text-sm text-ink-2" data-test="scope-note">{{ t('status.scopeNote', { tools }) }}</p>
        <div
          v-if="data.maintenance.active"
          class="mt-8 rounded-sm border border-warn/40 bg-warn-wash px-4 py-3 text-sm text-ink"
          role="status"
          data-test="maintenance"
        >
          <p class="font-medium text-warn">{{ t('status.maintenanceTitle') }}</p>
          <p v-if="data.maintenance.message.trim()" class="msg mt-1 text-ink-2">{{ data.maintenance.message }}</p>
          <p v-if="stale" class="num mt-1 text-xs text-ink-3" data-test="maintenance-asof">{{ t('status.asOf', { time: checked }) }}</p>
        </div>

        <div v-if="notice" class="mt-6 rounded-sm border border-rule bg-shell px-4 py-3 text-sm" data-test="notice">
          <p class="font-medium text-ink">{{ t('status.noticeTitle') }}</p>
          <p class="msg mt-1 text-ink-2" data-test="notice-text">{{ notice.text }}</p>
          <p v-if="noticeWindow" class="num mt-2 text-xs text-ink-3" data-test="notice-window">{{ noticeWindow }}</p>
        </div>

        <section class="mt-10">
          <h2 class="rule-double pb-2.5 text-lg font-semibold">{{ t('status.section') }}</h2>
          <p v-if="!data.tiers.length" class="py-4 text-sm text-ink-2" data-test="empty">{{ t('status.empty') }}</p>
          <div v-else class="mt-1">
            <div v-for="group in tierGroups" :key="group.platform" :class="showPlatformHeaders ? 'mt-6 first:mt-3' : ''">
              <h3 v-if="showPlatformHeaders" class="pb-1 text-xs font-semibold uppercase tracking-wider text-ink-3" data-test="platform-heading">{{ group.label }}</h3>
              <ul>
                <li v-for="tier in group.tiers" :key="tier.id" class="border-b border-rule-soft py-3.5" data-test="tier">
                  <div class="flex items-center justify-between gap-4">
                    <span class="min-w-0 text-sm font-medium text-ink [overflow-wrap:anywhere]">{{ tier.name }}</span>
                    <!-- A failed refresh or an old sample never looks current (green): the old value is greyed and labelled as the last check. -->
                    <span class="tag shrink-0" :class="stale ? 'tag-unknown' : STATE_CLASS[tier.state]" :data-state="tier.state" :data-stale="stale || undefined" data-test="chip">
                      <span class="dot" aria-hidden="true" />{{ stale ? t('status.lastState', { state: t(`status.state.${tier.state}`) }) : t(`status.state.${tier.state}`) }}
                    </span>
                  </div>
                  <!-- Price ladder: each 最高价 step and what it finds now (from the same check as the chip). No ladder sent = nothing drawn.
                       A failed refresh or an old sample shows every step as "—": an old 没有空号 / 充足 is never read as current. -->
                  <ul v-if="tier.price_steps?.length" class="mt-2 space-y-1 text-xs" :aria-label="t('status.ladder.label', { name: tier.name })" data-test="ladder">
                    <li
                      v-for="step in tier.price_steps"
                      :key="step.max_rate"
                      class="flex items-baseline gap-2"
                      :data-state="step.state"
                      :data-stale="stale || undefined"
                      data-test="step"
                    >
                      <span class="num min-w-0 text-ink-2 [overflow-wrap:anywhere]" data-test="step-cap">{{ t('status.ladder.step', { pct: listPercent(step.max_rate) ?? NO_DATA }) }}</span>
                      <span class="leader min-w-3 flex-1" aria-hidden="true" />
                      <span class="shrink-0 font-medium" :class="stale ? 'text-ink-3' : STEP_CLASS[step.state]" data-test="step-state">{{ stale ? NO_DATA : stepLabel(step.state) }}</span>
                    </li>
                  </ul>
                </li>
              </ul>
            </div>
          </div>
        </section>

        <div class="mt-5 space-y-2 text-xs leading-relaxed text-ink-3">
          <p class="flex flex-wrap items-center gap-x-3 gap-y-1">
            <span v-if="failed" class="num text-warn" role="status" data-test="stale">{{ t('status.stale', { time: checked }) }}</span>
            <span v-else-if="outdated" class="num text-warn" role="status" data-test="stale">{{ t('status.outdated', { time: checked }) }}</span>
            <span v-else class="num" data-test="checked">{{ t('status.checkedAt', { time: checked }) }}</span>
            <button v-if="stale" type="button" class="underline underline-offset-2 hover:text-ink" :disabled="busy" data-test="retry" @click="load">
              {{ t('status.retry') }}
            </button>
          </p>
          <p data-test="footnote">{{ t('status.footnote') }}</p>
          <p v-if="hasLadder" data-test="ladder-note">{{ t('status.ladder.note') }} {{ t('status.ladder.priceNote', { fable: FABLE_RATE_MULTIPLIER }) }}</p>
        </div>

        <!-- Availability history: probed whenever /status itself answered (this block only renders with its data);
             its own switch is checked by the server: a 404 keeps it hidden, and it appears once switched on without a
             reload, even when the status page itself was switched on after this page was opened. -->
        <StatusAvailability :expected="app.statusAvailabilityEnabled" />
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
/* The dotted leader of a receipt line, between the cap and its state. */
.leader {
  align-self: center;
  border-bottom: 1px dotted var(--rule);
}
.tag-unknown .dot {
  background: transparent;
  box-shadow: inset 0 0 0 1px currentColor;
}
</style>
