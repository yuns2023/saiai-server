<script setup lang="ts">
/**
 * 按天收益: my sales per local calendar day (my browser's time zone), reversals included. One statement line per
 * day (the sum over my accounts) that unfolds into its accounts. The last 7 days by default, 30 behind
 * 「显示近 30 天」 (one read of 30 days; the switch only changes what is shown). Hold state is not here: the
 * summary above says what is on hold and what is available, the ledger says it per entry. Conversions belong to
 * no account and are not here either. An account no longer in my list is named 托管号 #id.
 *
 * A server without this table (404) says so through `unavailable`: the page then shows the per-entry ledger
 * instead. Read once per mount (the earnings tab mounts it only while shown).
 */
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import type { ApiError } from '@/api/client'
import { marketApi, type OwnerEarningDay } from '@/api/market'
import Icon from '@/components/Icon.vue'
import { intlLocale } from '@/i18n'
import { count, moneyExact, moneySmart, sumDecimals, timezone } from '@/lib/format'
import { accountLabelById } from '@/lib/hosted'
import { useHostedStore } from '@/stores/hosted'

/** Calendar days read (the server allows 1..31). */
const DAYS = 30
/** Calendar days shown until the owner asks for all of them. */
const SHORT_DAYS = 7

const emit = defineEmits<{ unavailable: [] }>()
const { t } = useI18n()
const hosted = useHostedStore()

const items = ref<OwnerEarningDay[]>([])
const loading = ref(true)
const failed = ref(false)
let seq = 0

async function load(): Promise<void> {
  const mine = ++seq
  loading.value = true
  failed.value = false
  try {
    const res = await marketApi.daily(DAYS, timezone())
    if (mine !== seq) return
    items.value = res.items
  } catch (e) {
    if (mine !== seq) return
    if ((e as Partial<ApiError> | undefined)?.status === 404) emit('unavailable')
    else failed.value = true
  } finally {
    if (mine === seq) loading.value = false
  }
}

/** Show all 30 days (else the last 7). */
const showAll = ref(false)
const shownDays = computed(() => (showAll.value ? DAYS : SHORT_DAYS))

/** YYYY-MM-DD of the local calendar day `back` days before today (the server's dates are local dates too). */
function localDay(back: number): string {
  const d = new Date()
  d.setDate(d.getDate() - back)
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`
}

interface DayRow {
  date: string
  accounts: OwnerEarningDay[]
  sales: number | null
  standard: string | null
  amount: string | null
}

/** An unknown count anywhere makes the sum unknown, never a smaller number. */
function sumSales(list: OwnerEarningDay[]): number | null {
  return list.some((d) => d.sales === null) ? null : list.reduce((n, d) => n + (d.sales ?? 0), 0)
}

/** Every day with entries, newest first, each with its accounts (by account id). */
const days = computed<DayRow[]>(() => {
  const byDate = new Map<string, OwnerEarningDay[]>()
  for (const d of items.value) byDate.set(d.date, [...(byDate.get(d.date) ?? []), d])
  return [...byDate.entries()]
    .sort(([a], [b]) => (a < b ? 1 : a > b ? -1 : 0))
    .map(([date, list]) => {
      const accounts = [...list].sort((x, y) => x.account_id - y.account_id)
      return {
        date,
        accounts,
        sales: sumSales(accounts),
        standard: sumDecimals(accounts.map((d) => d.standard_cost)),
        amount: sumDecimals(accounts.map((d) => d.amount))
      }
    })
})
const shown = computed(() => {
  const from = localDay(shownDays.value - 1)
  return days.value.filter((d) => d.date >= from)
})
/** Days older than the short view exist: offer the switch (also to go back once it is on). */
const hasOlder = computed(() => showAll.value || days.value.some((d) => d.date < localDay(SHORT_DAYS - 1)))

/** Totals over the days shown; null (shown "—") when a value cannot be read, never counted as 0. */
const totals = computed(() => {
  const list = shown.value.flatMap((d) => d.accounts)
  return { sales: sumSales(list), standard: sumDecimals(list.map((d) => d.standard_cost)), amount: sumDecimals(list.map((d) => d.amount)) }
})

/** Unfolded days, by date (kept when the 7 / 30 switch changes). */
const open = ref<Record<string, true>>({})
function toggleDay(date: string): void {
  if (open.value[date]) {
    const { [date]: _gone, ...rest } = open.value
    open.value = rest
  } else open.value = { ...open.value, [date]: true }
}
function rowId(date: string, accountId: number): string {
  return `earnings-day-${date}-${accountId}`
}

/** The page's switch: every amount and date in full. */
const exact = computed(() => hosted.showExact)

function money(v: string | null): string {
  return exact.value ? moneyExact(v) : moneySmart(v)
}

function sales(n: number | null): string {
  return n === null ? '—' : count(n, intlLocale())
}

function exactTitle(v: string | null): string | undefined {
  return v === null ? undefined : t('earnings.exactTitle', { amount: moneyExact(v) })
}

/** "11/30" for a YYYY-MM-DD calendar date (no time zone conversion: it already is a local date); in full with the switch. */
function dayText(date: string): string {
  if (exact.value) return date
  const [y, m, d] = date.split('-').map(Number)
  return new Intl.DateTimeFormat(intlLocale(), { month: '2-digit', day: '2-digit', timeZone: 'UTC' }).format(new Date(Date.UTC(y, m - 1, d)))
}

function accountName(id: number): string {
  return accountLabelById(hosted.accounts, id, t)
}

onMounted(load)
</script>

<template>
  <section class="mt-6" aria-labelledby="earnings-daily-title" data-testid="earnings-daily">
    <h3 id="earnings-daily-title" class="text-sm font-semibold">{{ t('earnings.dailyTitle') }}</h3>
    <p class="mt-1 max-w-[70ch] text-xs text-ink-3" data-testid="earnings-daily-lead">{{ t('earnings.dailyLead', { days: shownDays }) }}</p>

    <p v-if="failed" class="py-6 text-sm text-seal" role="alert" data-testid="earnings-daily-error">
      {{ t('earnings.dailyFailed') }} <button type="button" class="btn btn-quiet btn-sm" @click="load">{{ t('common.retry') }}</button>
    </p>
    <p v-else-if="!loading && !shown.length" class="mt-3 border-y border-rule-soft py-6 text-center text-sm text-ink-2" data-testid="earnings-daily-empty">
      {{ t('earnings.dailyEmpty', { days: shownDays }) }}
    </p>
    <div v-else class="mt-3">
      <!-- Fixed layout: the money column never clips on a phone; the day / account column takes the rest and truncates -->
      <table class="ledger table-fixed" data-testid="earnings-daily-table">
        <thead>
          <tr>
            <th>{{ t('earnings.date') }}</th>
            <th class="amount w-[4.5rem]">{{ t('earnings.sales') }}</th>
            <th class="amount hidden w-[7rem] sm:table-cell">{{ t('earnings.standardValue') }}</th>
            <th class="amount w-[6.5rem] sm:w-[8rem]">{{ t('earnings.earning') }}</th>
          </tr>
        </thead>
        <tbody v-if="loading">
          <tr v-for="i in 3" :key="i">
            <td colspan="4"><div class="skeleton h-4 w-full" /></td>
          </tr>
        </tbody>
        <template v-else>
          <tbody v-for="d in shown" :key="d.date" data-testid="earnings-daily-day">
            <tr data-testid="earnings-daily-row">
              <td class="py-0">
                <button
                  type="button"
                  class="flex min-h-11 w-full items-center gap-1.5 text-left text-ink-2 hover:text-blue"
                  :aria-expanded="open[d.date] === true"
                  :aria-controls="d.accounts.map((x) => rowId(d.date, x.account_id)).join(' ')"
                  :aria-label="t('earnings.dayAccounts', { date: d.date })"
                  :title="d.date"
                  :data-testid="`earnings-daily-toggle-${d.date}`"
                  @click="toggleDay(d.date)"
                >
                  <Icon :name="open[d.date] ? 'chevronDown' : 'chevronRight'" :size="14" class="shrink-0 text-ink-3" />
                  <span class="num whitespace-nowrap">{{ dayText(d.date) }}</span>
                </button>
              </td>
              <td class="amount num align-middle text-ink-2">{{ sales(d.sales) }}</td>
              <td class="amount num hidden align-middle text-ink-2 sm:table-cell" :title="exactTitle(d.standard)">{{ money(d.standard) }}</td>
              <td class="amount num align-middle font-medium" :class="exact ? 'break-all whitespace-normal' : ''" :title="exactTitle(d.amount)" data-testid="earnings-daily-amount">{{ money(d.amount) }}</td>
            </tr>
            <tr
              v-for="x in d.accounts"
              v-show="open[d.date]"
              :id="rowId(d.date, x.account_id)"
              :key="x.account_id"
              class="text-xs"
              data-testid="earnings-daily-account-row"
            >
              <td class="truncate pl-6 text-ink-2" :title="accountName(x.account_id)" data-testid="earnings-daily-account">{{ accountName(x.account_id) }}</td>
              <td class="amount num text-ink-3">{{ sales(x.sales) }}</td>
              <td class="amount num hidden text-ink-3 sm:table-cell" :title="exactTitle(x.standard_cost)">{{ money(x.standard_cost) }}</td>
              <td class="amount num text-ink-2" :class="exact ? 'break-all whitespace-normal' : ''" :title="exactTitle(x.amount)">
                <span data-testid="earnings-daily-account-amount">{{ money(x.amount) }}</span>
                <!-- Phones: the standard price under the amount (its column is hidden). -->
                <span class="block text-ink-3 sm:hidden" data-testid="earnings-daily-account-standard-m">{{ t('hosted.othersValue', { amount: money(x.standard_cost) }) }}</span>
              </td>
            </tr>
          </tbody>
          <tfoot>
            <tr class="border-t border-rule-strong font-medium" data-testid="earnings-daily-total">
              <td>{{ t('earnings.total') }}</td>
              <td class="amount num">{{ sales(totals.sales) }}</td>
              <td class="amount num hidden sm:table-cell" :title="exactTitle(totals.standard)">{{ money(totals.standard) }}</td>
              <td class="amount num" :class="exact ? 'break-all whitespace-normal' : ''" :title="exactTitle(totals.amount)" data-testid="earnings-daily-total-amount">{{ money(totals.amount) }}</td>
            </tr>
          </tfoot>
        </template>
      </table>
    </div>
    <button v-if="!loading && !failed && hasOlder" type="button" class="btn btn-quiet btn-sm mt-2 max-sm:min-h-11" :aria-pressed="showAll" data-testid="earnings-daily-more" @click="showAll = !showAll">
      {{ showAll ? t('earnings.showFewerDays', { days: SHORT_DAYS }) : t('earnings.showMoreDays', { days: DAYS }) }}
    </button>
  </section>
</template>
