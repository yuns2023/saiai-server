<script setup lang="ts">
/**
 * 调用记录: the calls on one of my accounts (picked in a list of all of them,
 * current first, then past ones) for a local date range of at most 31 days.
 * Other users' calls carry usage only — never their key name or what they
 * were charged. Mounted only while its tab is shown: it reads when shown and
 * whenever the account or range changes, nothing in the background.
 */
import { computed, onUnmounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { hostedApi, type OwnedAccount, type OwnedUsageItem } from '@/api'
import type { ApiError } from '@/api/client'
import HostedExactToggle from '@/components/HostedExactToggle.vue'
import { intlLocale } from '@/i18n'
import { cost, count, dateTime, daysAgo, moneyExact, shortTime, ymd } from '@/lib/format'
import { accountTitle, localMidnight, MAX_SPAN_DAYS, rangeProblem, utcWindow } from '@/lib/hosted'
import { useHostedStore } from '@/stores/hosted'

type Range = 'today' | '7d' | '30d' | 'custom'
type UsageError = 'notFound' | 'badRequest' | 'failed'

const PAGE_SIZE = 50

const props = defineProps<{ accounts: OwnedAccount[]; selectedId: number | null }>()
const emit = defineEmits<{ select: [id: number] }>()
const { t } = useI18n()
const hosted = useHostedStore()

/** A call's time: short, or in full with the page's switch (phones have no hover for the title). */
function when(iso: string): string {
  return hosted.showExact ? dateTime(iso, intlLocale()) : shortTime(iso, intlLocale())
}

/** A call's amount: rounded for reading, or the exact decimal with the page's switch. */
function amount(v: number | null | undefined): string {
  if (v == null) return '—'
  return hosted.showExact ? moneyExact(v) : cost(v)
}

const selected = computed(() => props.accounts.find((a) => a.account_id === props.selectedId) ?? null)
/** Current accounts first, then past ones (marked). */
const options = computed(() => [...props.accounts.filter((a) => a.current), ...props.accounts.filter((a) => !a.current)])

function optionLabel(a: OwnedAccount): string {
  const name = accountTitle(a, t)
  const id = t('hosted.idRef', { id: a.account_id })
  const label = name.endsWith(id) ? name : `${name} · ${id}`
  return a.current ? label : `${label}${t('hosted.historyTag')}`
}

function onPick(e: Event): void {
  const id = Number((e.target as HTMLSelectElement).value)
  if (Number.isInteger(id) && id > 0) emit('select', id)
}

const range = ref<Range>('7d')
const from = ref(ymd(daysAgo(6)))
const to = ref(ymd(new Date()))
const rows = ref<OwnedUsageItem[]>([])
const nextCursor = ref<string | null>(null)
const usageLoading = ref(false)
const usageError = ref<UsageError | null>(null)
/** A failed "load more": the rows already shown stay. */
const moreError = ref<UsageError | null>(null)
let controller: AbortController | null = null
/** Bumped whenever the account or range changes; older answers are dropped. */
let usageGen = 0

const ranges = computed(() => [
  { id: 'today' as const, label: t('usage.today') },
  { id: '7d' as const, label: t('usage.last7') },
  { id: '30d' as const, label: t('usage.last30') },
  { id: 'custom' as const, label: t('usage.custom') }
])

const problem = computed(() => rangeProblem(from.value, to.value))
const problemText = computed(() => {
  if (problem.value === 'invalid') return t('hosted.rangeInvalid')
  if (problem.value === 'inverted') return t('hosted.rangeInverted')
  if (problem.value === 'tooLong') return t('hosted.rangeTooLong', { n: MAX_SPAN_DAYS })
  return ''
})
/** Native picker bounds that keep the span within MAX_SPAN_DAYS. */
const fromMin = computed(() => {
  const last = localMidnight(to.value)
  return last ? ymd(daysAgo(MAX_SPAN_DAYS - 1, last)) : undefined
})
const toMax = computed(() => {
  const first = localMidnight(from.value)
  return first ? ymd(daysAgo(-(MAX_SPAN_DAYS - 1), first)) : undefined
})

function errorText(kind: UsageError | null): string {
  if (kind === 'notFound') return t('hosted.notFound')
  if (kind === 'badRequest') return t('hosted.badRequest')
  return t('common.loadFailed')
}

function applyRange(r: Range): void {
  range.value = r
  const today = new Date()
  if (r === 'today') from.value = ymd(today)
  if (r === '7d') from.value = ymd(daysAgo(6))
  if (r === '30d') from.value = ymd(daysAgo(29))
  if (r !== 'custom') to.value = ymd(today)
}

function classify(e: unknown): UsageError {
  const status = (e as Partial<ApiError> | undefined)?.status
  if (status === 404) return 'notFound'
  if (status === 400) return 'badRequest'
  return 'failed'
}

/** First page for the current account + range, or the next page when `more`. */
async function loadUsage(more = false): Promise<void> {
  if (!more) {
    usageGen++
    controller?.abort()
    rows.value = []
    nextCursor.value = null
    usageError.value = null
  }
  moreError.value = null
  const id = props.selectedId
  const win = utcWindow(from.value, to.value)
  const cursor = more ? nextCursor.value : null
  if (id == null || !win || (more && !cursor)) {
    usageLoading.value = false
    return
  }
  const gen = usageGen
  controller = new AbortController()
  usageLoading.value = true
  try {
    const page = await hostedApi.listOwnedAccountUsage(id, { start: win.start, end: win.end, limit: PAGE_SIZE, cursor }, controller.signal)
    if (gen !== usageGen) return
    rows.value = more ? [...rows.value, ...page.items] : page.items
    nextCursor.value = page.next_cursor
  } catch (e) {
    if (gen !== usageGen || (e as { code?: string })?.code === 'ERR_CANCELED') return
    const kind = classify(e)
    if (!more) usageError.value = kind
    else {
      moreError.value = kind
      // No access any more: stop paging. A rejected cursor is retried from page one, other failures with the same cursor.
      if (kind === 'notFound') nextCursor.value = null
    }
  } finally {
    if (gen === usageGen) usageLoading.value = false
  }
}

watch([() => props.selectedId, from, to], () => loadUsage(), { immediate: true })

onUnmounted(() => {
  usageGen++
  controller?.abort()
})
</script>

<template>
  <section aria-labelledby="hosted-usage-title" data-testid="hosted-usage">
    <h2 id="hosted-usage-title" class="sr-only">{{ t('hosted.usageTitle', { name: selected ? accountTitle(selected, t) : '' }) }}</h2>
    <div class="flex flex-wrap items-end gap-x-6 gap-y-3">
      <label class="block min-w-0 max-w-full">
        <span class="label">{{ t('hosted.usageAccount') }}</span>
        <select
          class="field mt-1 h-9 w-[22rem] max-w-full"
          :value="selectedId ?? ''"
          data-testid="hosted-usage-account"
          @change="onPick"
        >
          <option v-for="a in options" :key="a.account_id" :value="a.account_id">{{ optionLabel(a) }}</option>
        </select>
      </label>
      <div role="group" :aria-label="t('usage.range')" class="flex rounded border border-rule p-0.5">
        <button
          v-for="r in ranges"
          :key="r.id"
          type="button"
          class="h-8 rounded-[3px] px-3 text-sm transition-colors duration-150"
          :class="range === r.id ? 'bg-blue text-on-blue' : 'text-ink-2 hover:text-ink'"
          :aria-pressed="range === r.id"
          :data-testid="`hosted-range-${r.id}`"
          @click="applyRange(r.id)"
        >
          {{ r.label }}
        </button>
      </div>
      <div v-if="range === 'custom'" class="flex items-end gap-2">
        <label class="block">
          <span class="label">{{ t('usage.from') }}</span>
          <input v-model="from" type="date" class="field num mt-1 h-9 w-[10.5rem]" :min="fromMin" :max="to" :aria-invalid="problem ? 'true' : undefined" data-testid="hosted-from" />
        </label>
        <label class="block">
          <span class="label">{{ t('usage.to') }}</span>
          <input v-model="to" type="date" class="field num mt-1 h-9 w-[10.5rem]" :min="from" :max="toMax" :aria-invalid="problem ? 'true' : undefined" data-testid="hosted-to" />
        </label>
      </div>
    </div>
    <div class="mt-2 flex flex-wrap items-center justify-between gap-x-4 gap-y-1">
      <p class="text-xs text-ink-3">{{ t('hosted.usageLead') }}</p>
      <HostedExactToggle testid="usage-exact" />
    </div>
    <p v-if="problemText" class="mt-2 text-sm text-seal" role="alert" data-testid="hosted-range-problem">{{ problemText }}</p>

    <div v-if="!problem" class="mt-4">
      <p v-if="usageError" class="py-6 text-sm text-seal" role="alert" data-testid="hosted-usage-error">
        {{ errorText(usageError) }}
        <button v-if="usageError === 'failed'" type="button" class="btn btn-quiet btn-sm" @click="loadUsage()">{{ t('common.retry') }}</button>
      </p>
      <p v-else-if="!usageLoading && !rows.length" class="border-b border-rule-soft py-10 text-center text-sm text-ink-2" data-testid="hosted-usage-empty">
        {{ t('hosted.noUsage') }}
      </p>
      <template v-else>
        <div class="relative overflow-x-auto">
          <table class="ledger min-w-[52rem]" data-testid="hosted-usage-table">
            <thead>
              <tr>
                <th class="w-[7.5rem]">{{ t('hosted.time') }}</th>
                <th>{{ t('hosted.model') }}</th>
                <th class="amount">{{ t('hosted.input') }}</th>
                <th class="amount">{{ t('hosted.output') }}</th>
                <th class="amount">{{ t('hosted.cacheRead') }}</th>
                <th class="amount">{{ t('hosted.cacheWrite') }}</th>
                <th class="amount">{{ t('hosted.standard') }}</th>
                <th>{{ t('hosted.caller') }}</th>
                <th class="amount">{{ t('hosted.charged') }}</th>
              </tr>
            </thead>
            <tbody v-if="usageLoading && !rows.length">
              <tr v-for="i in 5" :key="i">
                <td colspan="9"><div class="skeleton h-4 w-full" /></td>
              </tr>
            </tbody>
            <tbody v-else>
              <tr v-for="(r, i) in rows" :key="`${i}-${r.created_at}`" data-testid="hosted-usage-row">
                <td class="num whitespace-nowrap text-ink-2" :title="dateTime(r.created_at, intlLocale())">{{ when(r.created_at) }}</td>
                <td class="max-w-[9rem] truncate font-mono text-xs leading-5 sm:max-w-[14rem]" :title="r.model">{{ r.model }}</td>
                <td class="amount num text-ink-2">{{ count(r.input_tokens, intlLocale()) }}</td>
                <td class="amount num text-ink-2">{{ count(r.output_tokens, intlLocale()) }}</td>
                <td class="amount num text-ink-2">{{ count(r.cache_read_tokens, intlLocale()) }}</td>
                <td class="amount num text-ink-2">{{ count(r.cache_creation_tokens, intlLocale()) }}</td>
                <td class="amount num" data-testid="hosted-standard">{{ amount(r.standard_cost) }}</td>
                <td class="max-w-[12rem] truncate" data-testid="hosted-caller">
                  <template v-if="r.is_self">
                    {{ t('hosted.callerSelf') }}<span v-if="r.api_key_name" class="text-ink-3"> · {{ r.api_key_name }}</span>
                  </template>
                  <span v-else class="text-ink-2">{{ t('hosted.callerOthers') }}</span>
                </td>
                <td class="amount num font-medium" data-testid="hosted-charged">{{ r.is_self ? amount(r.charged) : '—' }}</td>
              </tr>
            </tbody>
          </table>
        </div>
        <div v-if="nextCursor || moreError" class="flex items-center justify-center gap-3 pt-4">
          <p v-if="moreError" class="text-sm text-seal" role="alert" data-testid="hosted-more-error">{{ errorText(moreError) }}</p>
          <button v-if="moreError === 'badRequest'" type="button" class="btn btn-line btn-sm" data-testid="hosted-reload" @click="loadUsage()">
            {{ t('hosted.reload') }}
          </button>
          <button v-else-if="nextCursor" type="button" class="btn btn-line btn-sm" :disabled="usageLoading" data-testid="hosted-load-more" @click="loadUsage(true)">
            {{ usageLoading ? t('hosted.loadingMore') : moreError ? t('common.retry') : t('hosted.loadMore') }}
          </button>
        </div>
      </template>
    </div>
  </section>
</template>
