<script setup lang="ts">
/**
 * 按天收益: my sales per local calendar day (my browser's time zone) and per
 * account, reversals included, split into still frozen and past the freeze.
 * Conversions belong to no account and are not here (the summary above has
 * them). "Past the freeze" is not "can be moved": the summary's Available
 * decides that. An account no longer in my list is named 托管号 #id.
 *
 * A server without this table (404) says so through `unavailable`: the page
 * then shows the per-entry ledger instead. Read once per mount (the earnings
 * tab mounts it only while shown).
 */
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import type { ApiError } from '@/api/client'
import { marketApi, type OwnerEarningDay } from '@/api/market'
import { intlLocale } from '@/i18n'
import { count, moneyExact, moneySmart, sumDecimals, timezone } from '@/lib/format'
import { accountLabelById } from '@/lib/hosted'
import { useHostedStore } from '@/stores/hosted'

/** Calendar days asked for (the server allows 1..31). */
const DAYS = 30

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

const rows = computed(() =>
  [...items.value].sort((a, b) => (a.date === b.date ? a.account_id - b.account_id : a.date < b.date ? 1 : -1))
)

/** Exact sum of one column (any number of decimals); null when a value cannot be read — never counted as 0. */
function sum(pick: (d: OwnerEarningDay) => string): string | null {
  return sumDecimals(items.value.map(pick))
}

const totals = computed(() => ({
  // An unknown count anywhere makes the total unknown, never a smaller number.
  sales: items.value.some((d) => d.sales === null) ? null : items.value.reduce((n, d) => n + (d.sales ?? 0), 0),
  standard: sum((d) => d.standard_cost),
  amount: sum((d) => d.amount),
  frozen: sum((d) => d.frozen_amount),
  available: sum((d) => d.available_amount)
}))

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
  <section class="mt-8" aria-labelledby="earnings-daily-title" data-testid="earnings-daily">
    <h3 id="earnings-daily-title" class="text-sm font-semibold">{{ t('earnings.dailyTitle') }}</h3>
    <p class="mt-1 max-w-[70ch] text-xs text-ink-3">{{ t('earnings.dailyLead', { days: DAYS }) }}</p>

    <p v-if="failed" class="py-6 text-sm text-seal" role="alert" data-testid="earnings-daily-error">
      {{ t('earnings.dailyFailed') }} <button type="button" class="btn btn-quiet btn-sm" @click="load">{{ t('common.retry') }}</button>
    </p>
    <p v-else-if="!loading && !rows.length" class="mt-3 border-y border-rule-soft py-6 text-center text-sm text-ink-2" data-testid="earnings-daily-empty">
      {{ t('earnings.dailyEmpty', { days: DAYS }) }}
    </p>
    <div v-else class="relative mt-3 overflow-x-auto">
      <table class="ledger" data-testid="earnings-daily-table">
        <thead>
          <tr>
            <th>{{ t('earnings.date') }}</th>
            <th>{{ t('earnings.account') }}</th>
            <th class="amount">{{ t('earnings.sales') }}</th>
            <th class="amount hidden sm:table-cell">{{ t('earnings.standardValue') }}</th>
            <th class="amount">{{ t('earnings.earning') }}</th>
            <th class="amount hidden sm:table-cell">{{ t('earnings.frozenPart') }}</th>
            <th class="amount hidden sm:table-cell">{{ t('earnings.availablePart') }}</th>
          </tr>
        </thead>
        <tbody v-if="loading">
          <tr v-for="i in 3" :key="i">
            <td colspan="7"><div class="skeleton h-4 w-full" /></td>
          </tr>
        </tbody>
        <template v-else>
          <tbody>
            <tr v-for="d in rows" :key="`${d.date}-${d.account_id}`" data-testid="earnings-daily-row">
              <td class="num whitespace-nowrap text-ink-2" :title="d.date">{{ dayText(d.date) }}</td>
              <td class="max-w-[6.5rem] truncate sm:max-w-[16rem]" :title="accountName(d.account_id)" data-testid="earnings-daily-account">{{ accountName(d.account_id) }}</td>
              <td class="amount num text-ink-2">
                {{ sales(d.sales) }}
                <!-- Phones: the standard value under the count (its column is hidden). -->
                <span class="block text-xs text-ink-3 sm:hidden" data-testid="earnings-daily-standard-m">{{ money(d.standard_cost) }}</span>
              </td>
              <td class="amount num hidden text-ink-2 sm:table-cell" :title="exactTitle(d.standard_cost)">{{ money(d.standard_cost) }}</td>
              <td class="amount num font-medium" :title="exactTitle(d.amount)" data-testid="earnings-daily-amount">
                {{ money(d.amount) }}
                <!-- Phones: the frozen / unfrozen split under the amount (its columns are hidden). -->
                <span class="block text-xs font-normal text-ink-3 sm:hidden" data-testid="earnings-daily-split">
                  <span class="block">{{ t('earnings.frozenPart') }} {{ money(d.frozen_amount) }}</span>
                  <span class="block">{{ t('earnings.availablePart') }} {{ money(d.available_amount) }}</span>
                </span>
              </td>
              <td class="amount num hidden text-ink-2 sm:table-cell" :title="exactTitle(d.frozen_amount)" data-testid="earnings-daily-frozen">{{ money(d.frozen_amount) }}</td>
              <td class="amount num hidden text-ink-2 sm:table-cell" :title="exactTitle(d.available_amount)" data-testid="earnings-daily-available">{{ money(d.available_amount) }}</td>
            </tr>
          </tbody>
          <tfoot>
            <tr class="border-t border-rule-strong font-medium" data-testid="earnings-daily-total">
              <td colspan="2">{{ t('earnings.total') }}</td>
              <td class="amount num">
                {{ sales(totals.sales) }}
                <span class="block text-xs font-normal text-ink-3 sm:hidden">{{ money(totals.standard) }}</span>
              </td>
              <td class="amount num hidden sm:table-cell" :title="exactTitle(totals.standard)">{{ money(totals.standard) }}</td>
              <td class="amount num" :title="exactTitle(totals.amount)" data-testid="earnings-daily-total-amount">
                {{ money(totals.amount) }}
                <span class="block text-xs font-normal text-ink-3 sm:hidden">
                  <span class="block">{{ t('earnings.frozenPart') }} {{ money(totals.frozen) }}</span>
                  <span class="block">{{ t('earnings.availablePart') }} {{ money(totals.available) }}</span>
                </span>
              </td>
              <td class="amount num hidden sm:table-cell" :title="exactTitle(totals.frozen)">{{ money(totals.frozen) }}</td>
              <td class="amount num hidden sm:table-cell" :title="exactTitle(totals.available)">{{ money(totals.available) }}</td>
            </tr>
          </tfoot>
        </template>
      </table>
    </div>
  </section>
</template>
