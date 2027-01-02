<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  fetchAvailability,
  type AvailabilityBucket,
  type AvailabilitySnapshot,
  type AvailabilityState,
  type AvailabilityTier
} from '@/api/status'
import { intlLocale } from '@/i18n'
import { PLATFORM_META, PLATFORM_ORDER, type SupportedPlatform } from '@/lib/platforms'

/** The server recomputes every 5 minutes; reading more often shows nothing new. */
const REFRESH_MS = 5 * 60_000
/** Older data is labelled out of date (one server cache period plus a minute). */
const STALE_AFTER_MS = 6 * 60_000
/** The server's catalog trust window: older data (tier names included) is never shown, whatever the reason. */
const CLEAR_AFTER_MS = 10 * 60_000
const CLOCK_MS = 30_000

const props = defineProps<{
  /** The public settings say the section is on: show the skeleton / errors before the first answer. When false,
   *  nothing is drawn until a real answer arrives (a 404 then keeps it hidden, so no empty section flashes). */
  expected: boolean
}>()

const { t, tm, rt } = useI18n()

/** loading: first read pending; ok: `data` is shown; disabled: 404 (nothing rendered); error: nothing to show. */
const phase = ref<'loading' | 'ok' | 'disabled' | 'error'>('loading')
const data = ref<AvailabilitySnapshot | null>(null)
/** The last refresh failed; `data` is the previous answer with its own (old) time. */
const failed = ref(false)
const busy = ref(false)
const now = ref(Date.now())

const age = computed(() => (data.value ? now.value - Date.parse(data.value.generated_at) : 0))
const outdated = computed(() => !!data.value && age.value > STALE_AFTER_MS)

let seq = 0
let lastAttempt = 0
let timer: number | undefined
let clock: number | undefined
let expiry: number | undefined
let alive = true

/** Data past the trust window is dropped (names, bars, details): an old chart never stays on screen. */
function expire(): void {
  window.clearTimeout(expiry)
  if (!data.value) return
  const left = Date.parse(data.value.generated_at) + CLEAR_AFTER_MS - Date.now()
  if (left > 0) {
    // Exactly at the deadline, not on the next clock tick.
    expiry = window.setTimeout(expire, left + 1)
    return
  }
  data.value = null
  failed.value = false
  clearSelection()
  phase.value = 'error'
}

/** One read; an older read that answers after a newer one was issued is dropped. */
async function load(): Promise<void> {
  const mine = ++seq
  lastAttempt = Date.now()
  schedule()
  busy.value = true
  const res = await fetchAvailability()
  if (mine !== seq) return
  busy.value = false
  now.value = Date.now()
  if (res.kind === 'ok') {
    // Never replace newer data with an older answer (another replica, a
    // cache): keep the fresher one.
    if (!data.value || Date.parse(res.data.generated_at) >= Date.parse(data.value.generated_at)) data.value = res.data
    failed.value = false
    phase.value = 'ok'
    // A tier or period that is gone cannot stay selected.
    if (selected.value && !findBucket(selected.value)) clearSelection()
  } else if (res.kind === 'disabled') {
    data.value = null
    failed.value = false
    clearSelection()
    phase.value = 'disabled'
  } else if (data.value) {
    failed.value = true
  } else {
    phase.value = 'error'
  }
  expire()
}

function visible(): boolean {
  return typeof document === 'undefined' || document.visibilityState !== 'hidden'
}

function schedule(): void {
  window.clearTimeout(timer)
  if (!alive) return
  timer = window.setTimeout(() => {
    if (visible()) void load()
  }, REFRESH_MS)
}

function onVisibility(): void {
  if (!visible()) return
  now.value = Date.now()
  expire()
  if (lastAttempt === 0 || Date.now() - lastAttempt >= REFRESH_MS) void load()
}

onMounted(() => {
  if (visible()) void load()
  clock = window.setInterval(() => {
    if (!visible()) return
    now.value = Date.now()
    expire()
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

// ---- selection (hover / focus / tap) ----

type Kind = 'hours' | 'days'
/** A period is identified by its start, never by its position (the window moves every hour). */
interface Selection {
  tier: number
  kind: Kind
  start: string
}
const selected = ref<Selection | null>(null)
/** A tapped bar stays selected until another bar is chosen or it is tapped again. */
const pin = ref<Selection | null>(null)
const pinned = computed(() => pin.value !== null)
/** A pointer press focuses the bar before its click: that focus is not a keyboard move. */
let pressing = false

function clearSelection(): void {
  selected.value = null
  pin.value = null
}

function same(a: Selection | null, b: Selection): boolean {
  return !!a && a.tier === b.tier && a.kind === b.kind && a.start === b.start
}

function findBucket(s: Selection): AvailabilityBucket | undefined {
  return data.value?.tiers.find((x) => x.id === s.tier)?.[s.kind].find((b) => b.start === s.start)
}

function isSelected(tier: AvailabilityTier, kind: Kind, b: AvailabilityBucket): boolean {
  const s = selected.value
  return !!s && s.tier === tier.id && s.kind === kind && s.start === b.start
}

function hover(tier: AvailabilityTier, kind: Kind, b: AvailabilityBucket): void {
  if (!pinned.value) selected.value = { tier: tier.id, kind, start: b.start }
}

function leave(): void {
  if (!pinned.value) selected.value = null
}

function press(): void {
  pressing = true
}

function release(): void {
  pressing = false
}

function focusBar(tier: AvailabilityTier, kind: Kind, b: AvailabilityBucket): void {
  if (pressing) return
  // Keyboard focus moves the details along; a pin moves with it.
  const sel = { tier: tier.id, kind, start: b.start }
  selected.value = sel
  if (pin.value) pin.value = sel
}

function tap(tier: AvailabilityTier, kind: Kind, b: AvailabilityBucket): void {
  pressing = false
  const sel = { tier: tier.id, kind, start: b.start }
  if (same(pin.value, sel)) {
    clearSelection()
    return
  }
  pin.value = sel
  selected.value = sel
}

/**
 * One tab stop per row of bars (WAI-ARIA roving tabindex): the selected bar when the selection is in this row,
 * else the newest period. Arrows, Home and End move along the row; focusing a bar shows its details.
 */
function isTabStop(tier: AvailabilityTier, kind: Kind, b: AvailabilityBucket): boolean {
  const s = selected.value
  const row = tier[kind]
  if (s && s.tier === tier.id && s.kind === kind && row.some((x) => x.start === s.start)) return s.start === b.start
  return row[row.length - 1]?.start === b.start
}

function barKey(e: KeyboardEvent): void {
  const bar = e.currentTarget as HTMLElement
  const bars = Array.from(bar.parentElement?.querySelectorAll<HTMLElement>('[data-test="bar"]') ?? [])
  const i = bars.indexOf(bar)
  const last = bars.length - 1
  const to =
    e.key === 'ArrowRight' ? Math.min(i + 1, last)
    : e.key === 'ArrowLeft' ? Math.max(i - 1, 0)
    : e.key === 'Home' ? 0
    : e.key === 'End' ? last
    : null
  if (to === null || i < 0) return
  e.preventDefault()
  bars[to]?.focus()
}

function detailFor(tier: AvailabilityTier): { range: string; bucket: AvailabilityBucket } | null {
  const s = selected.value
  if (!s || s.tier !== tier.id) return null
  const bucket = tier[s.kind].find((b) => b.start === s.start)
  if (!bucket) return null
  return { range: rangeLabel(s.kind, bucket), bucket }
}

// ---- labels ----

const STATE_CLASS: Record<AvailabilityState, string> = {
  ok: 'bar-ok',
  degraded: 'bar-degraded',
  major: 'bar-major',
  no_data: 'bar-none'
}

/** "2026-12-07 09:00" in UTC. */
function utcMinute(iso: string): string {
  return new Date(iso).toISOString().slice(0, 16).replace('T', ' ')
}

function utcDate(iso: string): string {
  return new Date(iso).toISOString().slice(0, 10)
}

function rangeLabel(kind: Kind, b: AvailabilityBucket): string {
  if (kind === 'days') return t('status.availability.dayRange', { date: utcDate(b.start) })
  const end = new Date(Date.parse(b.start) + 3_600_000).toISOString().slice(11, 16)
  return t('status.availability.hourRange', { from: utcMinute(b.start), to: end })
}

function stateLabel(b: AvailabilityBucket): string {
  const s = t(`status.availability.state.${b.state}`)
  return b.partial && b.state !== 'no_data' ? `${s} · ${t('status.availability.inProgress')}` : s
}

function barLabel(kind: Kind, b: AvailabilityBucket): string {
  const parts = [t('status.availability.barLabel', { range: rangeLabel(kind, b), state: stateLabel(b) })]
  const n = numbers(b)
  if (n.length) parts.push(...n)
  return parts.join('. ')
}

/** The numbers of a closed, colored bucket; none otherwise (never "null%"). */
function numbers(b: AvailabilityBucket): string[] {
  if (b.partial || b.state === 'no_data' || b.success_pct === null) return []
  const out = [t('status.availability.success', { v: fmtPct(b.success_pct) })]
  if (b.capacity_pct !== null) out.push(t('status.availability.capacity', { v: fmtPct(b.capacity_pct) }))
  if (b.error_pct !== null) out.push(t('status.availability.errors', { v: fmtPct(b.error_pct) }))
  out.push(
    b.latency_p50_ms !== null && b.latency_p95_ms !== null
      ? t('status.availability.latency', { p50: fmtMs(b.latency_p50_ms), p95: fmtMs(b.latency_p95_ms) })
      : t('status.availability.latencyNone')
  )
  return out
}

function fmtPct(v: number): string {
  return new Intl.NumberFormat(intlLocale(), { minimumFractionDigits: 1, maximumFractionDigits: 1 }).format(v)
}

function fmtMs(v: number): string {
  return new Intl.NumberFormat(intlLocale(), { maximumFractionDigits: 0 }).format(v)
}

function localTime(iso: string): string {
  return new Intl.DateTimeFormat(intlLocale(), {
    year: 'numeric', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', hour12: false
  }).format(new Date(iso))
}

function bothTimes(iso: string): string {
  return t('status.localAndUtc', { local: localTime(iso), utc: utcMinute(iso) })
}

/** Counts of the closed hours of the last 24 h (the partial current hour excluded). */
function summary(tier: AvailabilityTier): string {
  const closed = tier.hours.filter((b) => !b.partial)
  const count = (s: AvailabilityState) => closed.filter((b) => b.state === s).length
  const ok = count('ok')
  const degraded = count('degraded')
  const major = count('major')
  const noData = count('no_data')
  if (closed.length > 0 && degraded === 0 && major === 0 && noData === 0) {
    return t('status.availability.summary24hAllOk', { ok, total: closed.length })
  }
  const parts: string[] = []
  if (ok > 0) parts.push(t('status.availability.summaryPart_ok', { n: ok }))
  if (degraded > 0) parts.push(t('status.availability.summaryPart_degraded', { n: degraded }))
  if (major > 0) parts.push(t('status.availability.summaryPart_major', { n: major }))
  if (noData > 0) parts.push(t('status.availability.summaryPart_no_data', { n: noData }))
  return t('status.availability.summary24h', { n: closed.length, parts: parts.join(' · ') })
}

const methodLines = computed(() => {
  const raw = tm('status.availability.method') as unknown
  return Array.isArray(raw) ? raw.map((m) => rt(m)) : []
})

const LEGEND: AvailabilityState[] = ['ok', 'degraded', 'major', 'no_data']

const tierGroups = computed(() => {
  const tiers = data.value?.tiers ?? []
  const byPlatform = new Map<SupportedPlatform, AvailabilityTier[]>()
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
</script>

<template>
  <section v-if="phase === 'ok' || (props.expected && phase !== 'disabled')" class="av-root mt-12" data-test="availability">
    <h2 class="rule-double pb-2.5 text-lg font-semibold">{{ t('status.availability.title') }}</h2>

    <div v-if="phase === 'loading'" class="mt-4 space-y-2" role="status" aria-busy="true" data-test="availability-loading">
      <span class="sr-only">{{ t('status.availability.loading') }}</span>
      <div class="skeleton h-7 w-full" />
      <div class="skeleton h-7 w-full" />
    </div>

    <div v-else-if="phase === 'error' || !data" class="mt-4 rounded-sm border border-rule bg-shell px-4 py-3" role="alert" data-test="availability-error">
      <p class="text-sm text-ink">{{ t('status.availability.error') }}</p>
      <button type="button" class="btn btn-line btn-sm mt-3" :disabled="busy" data-test="availability-retry" @click="load">{{ t('status.retry') }}</button>
    </div>

    <template v-else>
      <p class="mt-3 text-sm text-ink-2">{{ t('status.availability.intro') }}</p>

      <ul class="mt-3 flex flex-wrap gap-x-4 gap-y-1 text-xs text-ink-2" :aria-label="t('status.availability.legend')" data-test="availability-legend">
        <li v-for="s in LEGEND" :key="s" class="inline-flex items-center gap-1.5">
          <span class="swatch" :class="STATE_CLASS[s]" aria-hidden="true" />{{ t(`status.availability.state.${s}`) }}
        </li>
        <li class="inline-flex items-center gap-1.5">
          <span class="swatch bar-ok is-partial" aria-hidden="true" />{{ t('status.availability.legendPartial') }}
        </li>
      </ul>

      <p v-if="!data.tiers.length" class="py-4 text-sm text-ink-2" data-test="availability-empty">{{ t('status.empty') }}</p>
      <p v-else class="mt-2 text-xs text-ink-3" data-test="availability-hint">{{ t('status.availability.hint') }}</p>

      <template v-for="group in tierGroups" :key="group.platform">
        <h3
          v-if="showPlatformHeaders"
          class="mt-6 text-xs font-medium text-ink-2"
          data-test="availability-platform-heading"
        >{{ group.label }}</h3>
        <div
          v-for="tier in group.tiers"
          :key="tier.id"
          class="border-b border-rule-soft py-5"
          :class="{ 'is-stale': failed || outdated }"
          data-test="availability-tier"
          @mouseleave="leave"
        >
        <p class="text-sm font-medium text-ink [overflow-wrap:anywhere]">{{ tier.name }}</p>
        <p class="num mt-1 text-xs text-ink-3" data-test="availability-summary">{{ summary(tier) }}</p>

        <div v-for="kind in (['hours', 'days'] as const)" :key="kind" class="mt-3">
          <p class="text-xs text-ink-2">{{ t(`status.availability.${kind}`) }}</p>
          <div class="bars mt-1.5" role="group" :aria-label="`${tier.name} · ${t(`status.availability.${kind}`)}`" :data-test="`bars-${kind}`">
            <button
              v-for="b in tier[kind]"
              :key="b.start"
              type="button"
              class="bar"
              :class="[STATE_CLASS[b.state], { 'is-partial': b.partial, 'is-selected': isSelected(tier, kind, b) }]"
              :aria-label="barLabel(kind, b)"
              :aria-pressed="pinned && isSelected(tier, kind, b) ? 'true' : 'false'"
              :tabindex="isTabStop(tier, kind, b) ? 0 : -1"
              :data-state="b.state"
              :data-partial="b.partial || undefined"
              data-test="bar"
              @keydown="barKey"
              @mouseenter="hover(tier, kind, b)"
              @pointerdown="press"
              @pointerup="release"
              @pointercancel="release"
              @focus="focusBar(tier, kind, b)"
              @click="tap(tier, kind, b)"
            />
          </div>
          <p class="num mt-1 flex justify-between text-2xs text-ink-3" aria-hidden="true">
            <span>{{ kind === 'hours' ? t('status.availability.hoursFrom') : t('status.availability.daysFrom', { date: utcDate(tier.days[0].start) }) }}</span>
            <span>{{ t('status.availability.toNow') }}</span>
          </p>
        </div>

        <div class="detail mt-2 min-h-[2.75rem] text-xs" aria-live="polite" data-test="availability-detail">
          <template v-if="detailFor(tier)">
            <p class="num font-medium text-ink">
              {{ detailFor(tier)!.range }} ·
              <span :data-state="detailFor(tier)!.bucket.state">{{ stateLabel(detailFor(tier)!.bucket) }}</span>
            </p>
            <p v-if="numbers(detailFor(tier)!.bucket).length" class="num mt-0.5 text-ink-2" data-test="availability-numbers">
              {{ numbers(detailFor(tier)!.bucket).join(' · ') }}
            </p>
            <p v-else-if="detailFor(tier)!.bucket.state === 'no_data'" class="mt-0.5 text-ink-3">{{ t('status.availability.noDataNote') }}</p>
            <p v-else class="mt-0.5 text-ink-3" data-test="availability-partial-note">{{ t('status.availability.partialNote') }}</p>
          </template>
        </div>
        </div>
      </template>

      <div class="mt-5 space-y-2 text-xs leading-relaxed text-ink-3">
        <p class="flex flex-wrap items-center gap-x-3 gap-y-1">
          <span v-if="failed" class="num text-warn" role="status" data-test="availability-stale">{{ t('status.availability.stale', { time: bothTimes(data.generated_at) }) }}</span>
          <span v-else-if="outdated" class="num text-warn" role="status" data-test="availability-stale">{{ t('status.availability.outdated', { time: bothTimes(data.generated_at) }) }}</span>
          <span v-else class="num" data-test="availability-generated">{{ t('status.availability.generated', { time: bothTimes(data.generated_at) }) }}</span>
          <button v-if="failed || outdated" type="button" class="underline underline-offset-2 hover:text-ink" :disabled="busy" data-test="availability-retry" @click="load">
            {{ t('status.retry') }}
          </button>
        </p>
        <p class="num" data-test="availability-coverage">
          {{ data.coverage_start ? t('status.availability.coverage', { time: bothTimes(data.coverage_start) }) : t('status.availability.coverageNone') }}
        </p>
        <details class="group" data-test="availability-method">
          <summary class="cursor-pointer text-ink-2 hover:text-ink">{{ t('status.availability.methodTitle') }}</summary>
          <ul class="mt-2 list-disc space-y-1.5 pl-4">
            <li v-for="(line, i) in methodLines" :key="i">{{ line }}</li>
          </ul>
        </details>
      </div>
    </template>
  </section>
</template>

<style scoped>
/* Status fills (validated with the dataviz palette checks against the paper
 * surface in each mode). Red and green are close for deutan readers, so a
 * major bucket also carries a 45° texture, and every state has a text label
 * (legend, details, aria-label). */
.av-root {
  --av-ok: #1d7347;
  /* 3.29:1 on paper (was #d9a11c, 2.32:1): graphics need 3:1. */
  --av-degraded: #b7850f;
  --av-major: #b8262c;
}
:global(.dark .av-root) {
  --av-ok: #3fa877;
  --av-degraded: #b8892a;
  --av-major: #e0585e;
}
.bars {
  display: flex;
  gap: 2px;
  height: 1.75rem;
  align-items: flex-end;
}
.bar {
  --fill: var(--av-ok);
  flex: 1 1 0;
  min-width: 0;
  height: 100%;
  border: 0;
  padding: 0;
  border-radius: 2px;
  background: var(--fill);
  cursor: pointer;
}
/* Touch screens: taller bars (the width is set by the number of periods). */
@media (pointer: coarse) {
  .bars {
    height: 2.75rem;
  }
}
.bar:focus-visible {
  outline: 2px solid var(--focus);
  outline-offset: 2px;
}
.bar.is-selected {
  box-shadow: 0 0 0 2px var(--paper), 0 0 0 3px var(--ink);
}
.swatch {
  --fill: var(--av-ok);
  display: inline-block;
  width: 0.75rem;
  height: 0.75rem;
  border-radius: 2px;
  background: var(--fill);
}
.bar-ok {
  --fill: var(--av-ok);
}
.bar-degraded {
  --fill: var(--av-degraded);
}
.bar-major {
  --fill: var(--av-major);
  background: repeating-linear-gradient(45deg, var(--fill) 0 3px, rgb(255 255 255 / 0.35) 3px 4.5px), var(--fill);
}
.bar-none {
  --fill: var(--rule);
}
.bar.bar-none {
  /* Shorter as well as grey: "no data" never reads as a state. */
  height: 40%;
}
/* In progress: the color with a hollow center (state only, no numbers). */
.is-partial {
  background: transparent;
  box-shadow: inset 0 0 0 2px var(--fill);
}
.bar.is-partial.is-selected {
  box-shadow: inset 0 0 0 2px var(--fill), 0 0 0 2px var(--paper), 0 0 0 3px var(--ink);
}
.is-stale .bar,
.is-stale .num {
  opacity: 0.55;
}
@media (forced-colors: active) {
  .bar,
  .swatch {
    forced-color-adjust: none;
    border: 1px solid CanvasText;
  }
}
</style>
