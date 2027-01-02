<script setup lang="ts">
/**
 * Check a key's balance and usage without signing in (GET /v1/usage with the key).
 * A key created for resale answers with usage_view "resale": only the holder's amounts, limits and usage are
 * read from it (never balance, billing or plan fields, even if some were present), in a view of its own.
 */
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import PublicLayout from '@/components/PublicLayout.vue'
import Icon from '@/components/Icon.vue'
import { intlLocale } from '@/i18n'
import { compact, cost, count, dateOnly, daysAgo, money, shortTime, ymd } from '@/lib/format'
import { feeRate } from '@/lib/hosted'
import { keyLookupErrorText } from '@/lib/keyLookupError'
import type { ResaleUsageResponse, ResaleWindowLimit } from '@/types'

interface Totals {
  requests?: number
  total_tokens?: number
  actual_cost?: number
  cost?: number
  /** Hosted keys: usage at the standard price (what key caps and limits count). */
  usage_cost?: number
}
interface LookupResult {
  billing_mode?: 'subscription' | 'balance'
  billing?: {
    type: 'wallet' | 'subscription'
    balance?: number
    balance_visible?: boolean
    available?: boolean
    plan_name?: string
    /** Free own-account hosting: never charged. */
    charge_exempt?: boolean
  }
  /** "standard_reference" for hosted keys. */
  usage_basis?: string
  /** Charged own-account hosting: wallet pays standard price × this rate. */
  hosted_fee_rate?: number
  isValid: boolean
  status: string
  mode: 'quota_limited' | 'unrestricted'
  balance?: number
  remaining?: number
  planName?: string
  quota?: { limit: number; used: number; remaining: number }
  expires_at?: string | null
  usage?: { today?: Totals; total?: Totals; range?: Totals }
  recent_usage?: {
    records: Array<{ created_at: string; model: string; total_tokens: number; actual_cost: number }>
    pagination: { total: number; page: number; page_size: number; pages: number }
  }
}

const { t } = useI18n()
const key = ref('')
const show = ref(false)
const range = ref<'today' | '7d' | '30d'>('7d')
const busy = ref(false)
const error = ref('')
const result = ref<LookupResult | null>(null)
/** The answer for a resale key (usage_view "resale"); never mixed with `result`. */
const resale = ref<ResaleUsageResponse | null>(null)

/** Only the requested period; never substitute another period's numbers. */
/** The range the shown result was fetched for (not the current selector). */
const resultRange = ref<'today' | '7d' | '30d'>('7d')
let lookupSeq = 0
// Editing the key invalidates what is on screen.
watch(key, () => {
  lookupSeq++
  result.value = null
  resale.value = null
  error.value = ''
  busy.value = false
})
// Changing the range re-queries automatically when a result is already shown (or a query is in flight).
watch(range, () => {
  if ((result.value || resale.value || busy.value) && key.value.trim()) {
    void lookup(true)
    return
  }
  lookupSeq++
  result.value = null
  resale.value = null
  error.value = ''
  busy.value = false
})

/** Only the requested period; never substitute another period's numbers. */
const rangeTotals = computed(() => (resultRange.value === 'today' ? result.value?.usage?.range ?? result.value?.usage?.today : result.value?.usage?.range) ?? null)

/** Status comes from the machine status, not isValid (which is "queryable"). */
const statusView = computed(() => {
  const s = result.value?.status ?? resale.value?.status ?? ''
  if (s === 'active') return { cls: 'tag-ok', text: t('keys.status_active') }
  if (s === 'quota_exhausted') return { cls: 'tag-warn', text: t('keys.status_quota_exhausted') }
  if (s === 'expired') return { cls: 'tag-bad', text: t('keys.status_expired') }
  if (s === 'inactive' || s === 'disabled') return { cls: 'tag-off', text: t('keys.status_inactive') }
  return { cls: 'tag-off', text: s || '—' }
})

/** Own-account hosting: free, or charged a service fee on the standard price. */
const hostedView = computed(() => {
  const r = result.value
  if (!r) return null
  if (r.billing?.charge_exempt) return { free: true, text: t('keys.hostedFree') }
  const fee = r.hosted_fee_rate
  if (typeof fee !== 'number' || !Number.isFinite(fee)) return null
  return fee > 0 ? { free: false, text: t('lookup.hostedFee', { rate: feeRate(fee) }) } : { free: true, text: t('keys.hostedFree') }
})

/** The two fixed Chinese planName labels the server sends (gateway_handler attachUsageBillingDetails). */
const SERVER_PLAN_WALLET = '钱包余额'
const SERVER_PLAN_HOSTED = '自有账号托管'

/** A trimmed string, '' for anything else (absent, number, object). */
function text(v: unknown): string {
  return typeof v === 'string' ? v.trim() : ''
}

/**
 * The plan in the page's language. A hosted key (usage_basis standard_reference, or the server's fixed hosted
 * label) and a wallet key (the server's fixed wallet label, or no name at all on a wallet key) are named in the
 * page's language. "wallet" alone says only how the key pays (a hosting fee is paid from the wallet too), so any
 * other server name is kept, as is a subscription plan's own name (the name the keys page shows).
 */
function planLabel(r: LookupResult): string {
  const name = text(r.planName)
  if (r.billing_mode === 'subscription' || r.billing?.type === 'subscription') return name || text(r.billing?.plan_name)
  if (r.usage_basis === 'standard_reference' || name === SERVER_PLAN_HOSTED) return t('lookup.planHosted')
  if (name === SERVER_PLAN_WALLET) return t('lookup.planWallet')
  if (!name && (r.billing_mode === 'balance' || r.billing?.type === 'wallet')) return t('lookup.planWallet')
  return name
}

/** Plan line under the totals; skipped when the billing cell already says "not charged". */
const planText = computed(() => {
  const r = result.value
  if (!r) return ''
  if (r.billing?.charge_exempt && !r.quota) return ''
  return hostedView.value?.text ?? planLabel(r)
})

/** Which pot the remaining number belongs to. */
const remainingView = computed<{ label: string; value: number | null; text?: string } | null>(() => {
  const r = result.value
  if (!r) return null
  if (r.quota) return { label: t('lookup.quotaLeft'), value: r.quota.remaining }
  // A free hosted key never draws on a wallet, so there is no balance to show.
  if (r.billing?.charge_exempt) return { label: t('lookup.billing'), value: null, text: t('keys.hostedFree') }
  const subscription = r.billing_mode === 'subscription' || r.billing?.type === 'subscription'
  if (subscription) return { label: t('lookup.subscriptionLeft'), value: r.remaining ?? null }
  const wallet = r.billing?.balance_visible === false ? null : r.billing?.balance ?? r.balance ?? r.remaining
  return { label: t('lookup.balance'), value: wallet ?? null }
})

/* ---------- Resale keys ---------- */

/** A finite number, else null (absent or malformed amounts are unknown, never 0). */
function num(v: unknown): number | null {
  return typeof v === 'number' && Number.isFinite(v) ? v : null
}

const resaleRange = computed(() => {
  const u = resale.value?.usage
  return (resultRange.value === 'today' ? u?.range ?? u?.today : u?.range) ?? null
})

/**
 * The key's total limit in the holder's amounts. 'none' only when the answer says so explicitly: configured
 * false (no limits at all), or configured true with window limits but no total. Anything else without a total
 * (no key_limits, {}, configured missing) is 'unknown'. Never derived from the top-level remaining.
 */
const resaleTotal = computed<'unknown' | 'none' | { limit: number | null; used: number | null; remaining: number | null }>(() => {
  const kl = resale.value?.key_limits
  if (!kl || typeof kl !== 'object') return 'unknown'
  const tot = kl.total
  if (tot && typeof tot === 'object') return { limit: num(tot.limit), used: num(tot.used), remaining: num(tot.remaining) }
  if (kl.configured === false) return 'none'
  if (kl.configured === true && Array.isArray(kl.windows) && kl.windows.length > 0) return 'none'
  return 'unknown'
})

/**
 * A holder's amount: "—" when unknown, "$0.00" for a true zero, else every significant digit up to 8 decimals
 * (at least cents), so a small non-zero amount never reads as $0.00.
 */
function buyerMoney(v: unknown): string {
  const n = num(v)
  if (n === null) return '—'
  if (n === 0) return '$0.00'
  const [int, frac = ''] = Math.abs(n).toFixed(8).split('.')
  const trimmed = frac.replace(/0+$/, '').padEnd(2, '0')
  return `${n < 0 ? '-' : ''}$${int}.${trimmed}`
}

/** One window limit as a line; unknown amounts read "—". */
function windowName(w: ResaleWindowLimit): string {
  return ['5h', '1d', '7d'].includes(w.window) ? t(`lookup.resale.window_${w.window}`) : w.window
}
function windowLine(w: ResaleWindowLimit): string {
  return t('lookup.resale.windowLine', { used: buyerMoney(w.used), limit: buyerMoney(w.limit), left: buyerMoney(w.remaining) })
}
const resaleWindows = computed(() => (Array.isArray(resale.value?.key_limits?.windows) ? resale.value!.key_limits!.windows! : []))

/** The period shown has rows whose amount could not be calculated (only that summary counts, not today / all time). */
const resalePartial = computed(() => resaleRange.value?.partial === true)

/** null = the answer has no such list (unknown, shown as "—"); [] = none in this period. */
const resaleModels = computed(() => (Array.isArray(resale.value?.model_stats) ? resale.value!.model_stats! : null))
/** Normal key: null = the answer has no record list (unknown, "—"); [] = none in this period. */
const normalRecords = computed(() => (Array.isArray(result.value?.recent_usage?.records) ? result.value!.recent_usage!.records : null))
const resaleRecords = computed(() => (Array.isArray(resale.value?.recent_usage?.records) ? resale.value!.recent_usage!.records : null))

/** A failed lookup, already said in the user's language. */
class LookupFailed extends Error {
  constructor(readonly text: string) {
    super(text)
  }
}

async function lookup(force = false): Promise<void> {
  const k = key.value.trim()
  if (!k || (busy.value && !force)) return
  busy.value = true
  error.value = ''
  const seq = ++lookupSeq
  const asked = range.value
  const end = new Date()
  const start = asked === 'today' ? end : daysAgo(asked === '7d' ? 6 : 29)
  const params = new URLSearchParams({ start_date: ymd(start), end_date: ymd(end), records_page: '1', records_page_size: '10' })
  let res: Response
  try {
    res = await fetch(`/v1/usage?${params}`, {
      headers: { Authorization: `Bearer ${k}` },
      cache: 'no-store',
      referrerPolicy: 'no-referrer'
    })
  } catch {
    // No answer (offline, blocked): never the browser's exception text.
    if (seq === lookupSeq) {
      result.value = null
      resale.value = null
      error.value = keyLookupErrorText(t, 0, null)
      busy.value = false
    }
    return
  }
  try {
    const body = await res.json().catch(() => null)
    if (!res.ok) throw new LookupFailed(keyLookupErrorText(t, res.status, body, res.headers?.get?.('Retry-After')))
    if (seq !== lookupSeq) return
    resultRange.value = asked
    if (body && typeof body === 'object' && (body as { usage_view?: unknown }).usage_view === 'resale') {
      result.value = null
      resale.value = body as ResaleUsageResponse
    } else {
      resale.value = null
      result.value = body as LookupResult
    }
  } catch (e) {
    if (seq !== lookupSeq) return
    result.value = null
    resale.value = null
    // Only our own translated text; any other exception (an unexpected body) gets the generic line.
    error.value = e instanceof LookupFailed ? e.text : t('lookup.failedGeneric')
  } finally {
    if (seq === lookupSeq) busy.value = false
  }
}
</script>

<template>
  <PublicLayout>
    <main class="mx-auto w-full max-w-3xl flex-1 px-5 pb-16 pt-10 sm:px-10">
      <h1 class="rule-double pb-3 text-xl font-semibold tracking-tight">{{ t('lookup.title') }}</h1>
      <p v-if="!resale" class="mt-3 text-sm text-ink-2" data-testid="lookup-lead">{{ t('lookup.lead') }}</p>

      <form class="mt-6 flex flex-wrap items-end gap-3" novalidate @submit.prevent="lookup()">
        <label class="block min-w-[16rem] flex-1">
          <span class="label">API Key</span>
          <span class="relative mt-1 block">
            <input
              v-model="key"
              class="field pr-10 font-mono text-xs"
              :type="show ? 'text' : 'password'"
              autocomplete="off"
              spellcheck="false"
              placeholder="sk-…"
            />
            <button type="button" class="absolute inset-y-0 right-0 px-3 text-ink-3 hover:text-ink" :aria-label="show ? t('keys.hide') : t('keys.show')" @click="show = !show">
              <Icon :name="show ? 'eyeOff' : 'eye'" :size="16" />
            </button>
          </span>
        </label>
        <label class="block">
          <span class="label">{{ t('usage.range') }}</span>
          <select v-model="range" class="field mt-1 w-32">
            <option value="today">{{ t('usage.today') }}</option>
            <option value="7d">{{ t('usage.last7') }}</option>
            <option value="30d">{{ t('usage.last30') }}</option>
          </select>
        </label>
        <button type="submit" class="btn btn-primary h-10" :disabled="busy || !key.trim()">{{ busy ? t('lookup.checking') : t('lookup.check') }}</button>
      </form>
      <p class="mt-2 text-xs text-ink-3">{{ t('lookup.privacy') }}</p>
      <p v-if="error" class="mt-4 text-sm text-seal" role="alert">{{ error }}</p>

      <!-- Phones (320 px): a narrower gap, and a long amount ($14.04359847) wraps inside its cell instead of running past the edge. -->
      <section v-if="result" class="mt-8" aria-live="polite">
        <dl class="rule-double grid grid-cols-2 gap-x-4 gap-y-4 border-t border-rule-strong py-4 wrap-anywhere sm:grid-cols-4 sm:gap-x-8">
          <div>
            <dt class="label">{{ t('lookup.status') }}</dt>
            <dd class="mt-0.5"><span class="tag" :class="statusView.cls">{{ statusView.text }}</span></dd>
          </div>
          <div>
            <dt class="label">{{ remainingView?.label }}</dt>
            <dd v-if="remainingView?.text" class="mt-0.5 text-sm" data-testid="lookup-remaining">{{ remainingView.text }}</dd>
            <dd v-else class="num mt-0.5 text-md font-semibold" data-testid="lookup-remaining">{{ money(remainingView?.value) }}</dd>
          </div>
          <div>
            <dt class="label">{{ t('lookup.rangeSpend') }}</dt>
            <dd class="num mt-0.5 text-md" data-testid="lookup-range-spend">{{ cost(rangeTotals?.actual_cost ?? rangeTotals?.cost) }}</dd>
          </div>
          <div>
            <dt class="label">{{ t('lookup.rangeRequests') }}</dt>
            <dd class="num mt-0.5 text-md">{{ count(rangeTotals?.requests, intlLocale()) }}</dd>
          </div>
        </dl>
        <p v-if="planText || result.expires_at" class="mt-3 text-sm text-ink-2 wrap-anywhere" data-testid="lookup-plan">
          <template v-if="planText">{{ planText }}</template>
          <template v-if="result.expires_at">{{ planText ? ' · ' : '' }}{{ t('keys.expires') }} {{ dateOnly(result.expires_at, intlLocale()) }}</template>
        </p>
        <p v-if="hostedView && rangeTotals?.usage_cost != null" class="mt-1 text-xs text-ink-3" data-testid="lookup-hosted-standard">
          {{ t('lookup.hostedStandard', { amount: money(rangeTotals.usage_cost, 4) }) }}
        </p>

        <h2 class="mt-8 text-md font-semibold">{{ t('overview.recent') }}</h2>
        <!-- Like a resale key: an answer without the list is unknown ("—"), an empty list is "no records". -->
        <p v-if="normalRecords === null" class="mt-2 border-t border-rule-strong py-4 text-sm text-ink-3" data-testid="lookup-records-unknown">—</p>
        <p v-else-if="!normalRecords.length" class="mt-2 border-t border-rule-strong py-4 text-sm text-ink-3" data-testid="lookup-records-empty">{{ t('usage.empty') }}</p>
        <div v-else class="relative mt-2 overflow-x-auto">
          <table class="ledger">
            <thead>
              <tr>
                <th>{{ t('charge.time') }}</th>
                <th>{{ t('charge.model') }}</th>
                <th class="amount">{{ t('charge.tokens') }}</th>
                <th class="amount">{{ t('charge.amount') }}</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="(r, i) in normalRecords" :key="i">
                <td class="num whitespace-nowrap text-ink-2">{{ shortTime(r.created_at, intlLocale()) }}</td>
                <td class="max-w-[14rem] truncate font-mono text-xs leading-5">{{ r.model }}</td>
                <td class="amount num text-ink-2">{{ compact(r.total_tokens, intlLocale()) }}</td>
                <td class="amount num">{{ cost(r.actual_cost) }}</td>
              </tr>
            </tbody>
          </table>
        </div>
      </section>

      <section v-else-if="resale" class="mt-8" aria-live="polite" data-testid="lookup-resale">
        <dl class="rule-double grid grid-cols-2 gap-x-4 gap-y-4 border-t border-rule-strong py-4 wrap-anywhere sm:grid-cols-4 sm:gap-x-8">
          <div>
            <dt class="label">{{ t('lookup.status') }}</dt>
            <dd class="mt-0.5"><span class="tag" :class="statusView.cls">{{ statusView.text }}</span></dd>
          </div>
          <div>
            <dt class="label">{{ t('lookup.resale.totalLeft') }}</dt>
            <dd v-if="resaleTotal === 'none'" class="mt-0.5 text-sm" data-testid="lookup-remaining">{{ t('lookup.resale.noTotal') }}</dd>
            <dd v-else-if="resaleTotal === 'unknown'" class="num mt-0.5 text-md font-semibold" data-testid="lookup-remaining">—</dd>
            <dd v-else class="num mt-0.5 text-md font-semibold" data-testid="lookup-remaining">{{ buyerMoney(resaleTotal.remaining) }}</dd>
          </div>
          <div>
            <dt class="label">{{ t('lookup.resale.rangeAmount') }}</dt>
            <dd class="num mt-0.5 text-md" data-testid="lookup-range-amount">{{ buyerMoney(resaleRange?.actual_cost) }}</dd>
          </div>
          <div>
            <dt class="label">{{ t('lookup.rangeRequests') }}</dt>
            <dd class="num mt-0.5 text-md">{{ count(num(resaleRange?.requests), intlLocale()) }}</dd>
          </div>
        </dl>
        <p v-if="typeof resaleTotal === 'object'" class="mt-3 text-sm text-ink-2" data-testid="lookup-total-line">
          {{ t('lookup.resale.windowLine', { used: buyerMoney(resaleTotal.used), limit: buyerMoney(resaleTotal.limit), left: buyerMoney(resaleTotal.remaining) }) }}
        </p>
        <p v-if="resale.expires_at" class="mt-3 text-sm text-ink-2" data-testid="lookup-expires">{{ t('keys.expires') }} {{ dateOnly(resale.expires_at, intlLocale()) }}</p>
        <p v-if="resalePartial" class="mt-1 text-xs text-ink-3" data-testid="lookup-partial">{{ t('lookup.resale.partial') }}</p>

        <template v-if="resaleWindows.length">
          <h2 class="mt-8 text-md font-semibold">{{ t('lookup.resale.limits') }}</h2>
          <ul class="mt-2 border-t border-rule-strong" data-testid="lookup-windows">
            <li v-for="w in resaleWindows" :key="w.window" class="flex flex-wrap items-baseline gap-x-3 border-b border-rule py-2 text-sm">
              <span class="font-medium">{{ windowName(w) }}</span>
              <span class="num text-ink-2">{{ windowLine(w) }}</span>
              <span v-if="w.reset_at" class="num text-xs text-ink-3">{{ t('lookup.resale.resetsAt', { time: shortTime(w.reset_at, intlLocale()) }) }}</span>
            </li>
          </ul>
        </template>

        <h2 class="mt-8 text-md font-semibold">{{ t('lookup.resale.byModel') }}</h2>
        <p v-if="resaleModels === null" class="mt-2 border-t border-rule-strong py-4 text-sm text-ink-3" data-testid="lookup-models-unknown">—</p>
        <p v-else-if="!resaleModels.length" class="mt-2 border-t border-rule-strong py-4 text-sm text-ink-3" data-testid="lookup-models-empty">{{ t('usage.empty') }}</p>
        <div v-else class="relative mt-2 overflow-x-auto">
          <table class="ledger" data-testid="lookup-models">
            <thead>
              <tr>
                <th>{{ t('charge.model') }}</th>
                <th class="amount">{{ t('usage.requests') }}</th>
                <th class="amount">{{ t('charge.tokens') }}</th>
                <th class="amount">{{ t('charge.amount') }}</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="m in resaleModels" :key="m.model">
                <td class="max-w-[14rem] truncate font-mono text-xs leading-5">{{ m.model }}</td>
                <td class="amount num text-ink-2">{{ count(num(m.requests), intlLocale()) }}</td>
                <td class="amount num text-ink-2">{{ compact(num(m.total_tokens), intlLocale()) }}</td>
                <td class="amount num">{{ buyerMoney(m.actual_cost) }}</td>
              </tr>
            </tbody>
          </table>
        </div>

        <h2 class="mt-8 text-md font-semibold">{{ t('overview.recent') }}</h2>
        <p v-if="resaleRecords === null" class="mt-2 border-t border-rule-strong py-4 text-sm text-ink-3" data-testid="lookup-records-unknown">—</p>
        <p v-else-if="!resaleRecords.length" class="mt-2 border-t border-rule-strong py-4 text-sm text-ink-3" data-testid="lookup-records-empty">{{ t('usage.empty') }}</p>
        <div v-else class="relative mt-2 overflow-x-auto">
          <table class="ledger" data-testid="lookup-records">
            <thead>
              <tr>
                <th>{{ t('charge.time') }}</th>
                <th>{{ t('charge.model') }}</th>
                <th class="amount">{{ t('charge.tokens') }}</th>
                <th class="amount">{{ t('charge.amount') }}</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="(r, i) in resaleRecords" :key="i">
                <td class="num whitespace-nowrap text-ink-2">{{ shortTime(r.created_at, intlLocale()) }}</td>
                <td class="max-w-[14rem] truncate font-mono text-xs leading-5">{{ r.model }}</td>
                <td class="amount num text-ink-2">{{ compact(num(r.total_tokens), intlLocale()) }}</td>
                <td class="amount num">{{ buyerMoney(r.actual_cost) }}</td>
              </tr>
            </tbody>
          </table>
        </div>
      </section>
    </main>
  </PublicLayout>
</template>
