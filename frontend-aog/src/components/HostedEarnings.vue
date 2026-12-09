<script setup lang="ts">
/**
 * 共享收益: what my shared accounts earned — one summary (available now, on
 * hold, total earned with what was moved to balance) with 转入余额 and a 提现
 * anchor, then the default slot (the page puts 提现到钱包 there: the actions
 * come before the history), the table by day, and (behind 逐条明细) the
 * per-entry ledger. The ledger
 * names only my own account, model and (free-price tiers) the sell price of
 * the sale — never a buyer. The summary is in cents, ledger amounts in smart
 * precision (2 decimals, 4 significant digits below a cent); the exact value
 * is in the title and, for phones, behind 显示完整金额. The ledger is read
 * only while it is open.
 *
 * Conversion is idempotent on the server by (me, request_id). A conversion
 * (request id + amount) is recorded before it is sent — in the hosted store
 * and in localStorage per user — and replayed unchanged by every retry: a
 * timeout, 429/401/403/5xx, reopening the dialog, leaving the page, reloading
 * it. It ends only with a definite answer: success (also a replay) or a
 * business error that decides this very request (see DEFINITE_ERRORS); only
 * then can a new one start. The request in flight is tracked in the store, so
 * a second mount cannot send another.
 *
 * An answer that may hide a committed transfer (5xx, network, timeout) says 「结果未知，正在核对…」, has the page
 * read the summary again, and replays the same request once (same id and amount: the server answers "already
 * done" or does it now, never twice); the dialog then says what happened. Only if that replay is unknown too does
 * it fall back to "not confirmed, retry the same one".
 */
import { computed, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { marketApi, type OwnerEarningEntry, type OwnerEarnings } from '@/api/market'
import { isOutcomeUnknown } from '@/api/client'
import { readUser } from '@/api/session'
import ConfirmDialog from '@/components/ConfirmDialog.vue'
import { intlLocale } from '@/i18n'
import HostedEarningsDaily from '@/components/HostedEarningsDaily.vue'
import HostedExactToggle from '@/components/HostedExactToggle.vue'
import { dateTime, moneyCents, moneyExact, moneySmart, shortTime, sumDecimals } from '@/lib/format'
import { accountLabelById } from '@/lib/hosted'
import { askPercent, canConvert, checkConvertAmount, floorToCents, marketErrorKey, newRequestId, usdExact } from '@/lib/market'
import { useAppStore } from '@/stores/app'
import { useAuthStore } from '@/stores/auth'
import { useHostedStore } from '@/stores/hosted'

const PAGE_SIZE = 20

/** unsure: a payout changed (or may have changed) available and the summary was not read since: shown "—", no new transfer. */
/** withdrawAnchor: the 提现到钱包 section (id "payouts") is on the page: the summary offers a button to it. */
const props = defineProps<{ earnings: OwnerEarnings; unsure?: boolean; withdrawAnchor?: boolean }>()
const { t, te } = useI18n()
const app = useAppStore()
const auth = useAuthStore()
const hosted = useHostedStore()

/** Every amount and time in full: the page's switch (phones have no hover for the title). */
const exact = computed(() => hosted.showExact)
/** A ledger moment: short, or in full with the switch. */
function when(iso: string | null): string {
  return exact.value ? dateTime(iso, intlLocale()) : shortTime(iso, intlLocale())
}
/** Summary figures: cents. */
function cents(v: string | null | undefined): string {
  return exact.value ? moneyExact(v) : moneyCents(v)
}
/** Ledger amounts: smart precision (sub-cent sales stay readable). */
function money(v: string | null | undefined): string {
  return exact.value ? moneyExact(v) : moneySmart(v)
}
function exactTitle(v: string | null | undefined): string {
  return t('earnings.exactTitle', { amount: moneyExact(v) })
}

/* ---------- Conversion ---------- */
const open = ref(false)
const amount = ref('')
const error = ref('')
/** One conversion at a time across page visits (the request outlives this component). */
const busy = computed(() => hosted.convertBusy)
/** A conversion whose outcome is unknown: the next attempt replays it with the same id and amount. */
const pending = computed(() => hosted.pendingConvert)

/**
 * Everything earned so far (on hold + available + moved to balance + sent to my wallet), exact; null (shown "—")
 * when a figure is unreadable or absent (a payout total the server did not send is unknown, never 0).
 */
const total = computed(() =>
  sumDecimals([props.earnings.frozen, props.earnings.available, props.earnings.converted_total, props.earnings.payout_total])
)

// A recorded transfer can always be retried (same id); a new one needs a trusted available figure.
const convertible = computed(() => (canConvert(props.earnings) && !props.unsure) || pending.value !== null || hosted.pendingUnreadable)
const maxAmount = computed(() => floorToCents(props.earnings.available))

/**
 * The recorded conversion this dialog was opened to retry (null: opened for a
 * new one). If that conversion is settled meanwhile (another page visit got
 * the answer), confirming must not turn into a new conversion.
 */
const dialogTxn = ref<string | null>(null)

function openDialog(): void {
  hosted.syncPendingConvert()
  dialogTxn.value = pending.value?.requestId ?? null
  amount.value = pending.value?.amount ?? ''
  error.value = hosted.pendingUnreadable ? t('earnings.unreadable') : ''
  open.value = true
}

function fillAll(): void {
  if (props.unsure) return
  amount.value = maxAmount.value
  error.value = ''
}

/**
 * Answers that decide this request for good: nothing was converted under this
 * id (amount / id rejected, not enough available) or the id was already used
 * for another amount. Everything else — 429, 401/403, 5xx, BALANCE_OUT_OF_RANGE
 * (not proven terminal), network, timeout — leaves the outcome open: keep the
 * id and amount.
 */
const DEFINITE_ERRORS: ReadonlySet<string> = new Set([
  'MARKET_EARNING_CONVERT_CONFLICT',
  'MARKET_EARNING_INSUFFICIENT',
  'MARKET_EARNING_INVALID_AMOUNT',
  'MARKET_EARNING_BELOW_MINIMUM',
  'MARKET_EARNING_INVALID_REQUEST_ID'
])

/** No answer, or a server error: the transfer may have been made (a 4xx refusal or 429 is not that). */
function maybeCommitted(e: unknown): boolean {
  const status = (e as { status?: unknown } | null)?.status
  return isOutcomeUnknown(e) && (status === 0 || status === undefined || status === 408 || (typeof status === 'number' && status >= 500))
}

/** A 5xx is never a decision, whatever reason it carries: only a 4xx with one of these reasons is. */
function definite(e: unknown): boolean {
  const x = (e ?? {}) as { reason?: unknown; code?: unknown; status?: unknown }
  if (typeof x.status !== 'number' || x.status < 400 || x.status >= 500) return false
  return [x.reason, x.code].some((v) => typeof v === 'string' && DEFINITE_ERRORS.has(v))
}

/** Shows the unsettled conversion (this or another tab's) instead of starting a new one. */
function showPending(): void {
  const p = hosted.pendingConvert
  if (!p) return
  dialogTxn.value = p.requestId
  amount.value = p.amount
  error.value = t('earnings.unconfirmed')
}

async function submit(): Promise<void> {
  if (!open.value || hosted.convertBusy) return
  // The account whose record is sent (or written, for a new transfer): every POST goes out only as that account.
  // Not the signed-in user of this tab, which a refresh may have moved to another account signed in elsewhere.
  const owner = hosted.pendingOwnerId()
  // Storage is the source of truth: another tab may have started or settled a conversion.
  hosted.syncPendingConvert()
  if (hosted.pendingUnreadable) {
    error.value = t('earnings.unreadable')
    return
  }
  if (!stillOwner(owner)) {
    error.value = t('earnings.ownerChanged')
    return
  }
  if (dialogTxn.value !== null && hosted.pendingConvert?.requestId !== dialogTxn.value) {
    // The conversion this dialog retries was settled elsewhere: nothing to send.
    open.value = false
    return
  }
  let txn = hosted.pendingConvert
  if (txn && dialogTxn.value === null) {
    // Another visit or tab recorded a conversion after this dialog opened: show it instead of sending a different one.
    showPending()
    return
  }
  let checkedAmount = ''
  // A new transfer needs a trusted available figure (a payout may have changed it): checked again on submit.
  if (!txn && props.unsure) {
    error.value = t('earnings.availableUnsure')
    return
  }
  if (!txn) {
    const checked = checkConvertAmount(amount.value, props.earnings.min_convert, props.earnings.available)
    if ('problem' in checked) {
      error.value = t(`earnings.amount_${checked.problem}`, { min: usdExact(props.earnings.min_convert), max: usdExact(maxAmount.value) })
      return
    }
    checkedAmount = checked.amount
  }
  error.value = ''
  hosted.convertBusy = true
  const session = hosted.session()
  try {
    if (!txn) {
      const fresh = { requestId: newRequestId(), amount: checkedAmount }
      let started: Awaited<ReturnType<typeof hosted.beginConvert>>
      // Checked again under the lock, on the latest state (a payout may have made available unknown meanwhile).
      let invalidReason = ''
      const stillValid = (): boolean => {
        if (props.unsure) invalidReason = t('earnings.availableUnsure')
        else {
          const again = checkConvertAmount(checkedAmount, props.earnings.min_convert, props.earnings.available)
          invalidReason = 'problem' in again ? t(`earnings.amount_${again.problem}`, { min: usdExact(props.earnings.min_convert), max: usdExact(maxAmount.value) }) : ''
        }
        return invalidReason === ''
      }
      try {
        started = await hosted.beginConvert(fresh, stillValid)
      } catch {
        // The lock (or storage) failed before anything was sent.
        if (hosted.session() === session) error.value = t('earnings.notSent')
        return
      }
      if (hosted.session() !== session) return
      if (started === 'aborted') {
        error.value = t('earnings.notSent')
        return
      }
      if (started === 'invalid') {
        error.value = invalidReason
        return
      }
      if (started === 'pending') {
        showPending()
        return
      }
      if (started === 'unreadable') {
        error.value = t('earnings.unreadable')
        return
      }
      if (started === 'storage') {
        // Not recorded = could not be retried safely: never send it.
        error.value = t('earnings.storageFailed')
        return
      }
      txn = fresh
    }
    await send(txn, session, owner)
  } finally {
    if (hosted.session() === session) hosted.convertBusy = false
  }
}

/** Sends a recorded conversion; settles it only on a definite answer. */
/**
 * The account signed in now, in this tab and in shared storage (another tab may have signed in as someone else: the
 * next request would carry that account's token), is still `owner`.
 */
function stillOwner(owner: number | null): boolean {
  return owner !== null && auth.user?.id === owner && readUser<{ id?: unknown }>()?.id === owner
}

async function send(current: { requestId: string; amount: string }, session: number, owner: number | null): Promise<void> {
  dialogTxn.value = current.requestId
  // Only the callback of the conversion still recorded may settle it (the watches then refresh every mounted page).
  // false: the local record could not be removed — kept, a retry replays the same id (safe).
  const settle = async (): Promise<boolean> => {
    if (dialogTxn.value === current.requestId) dialogTxn.value = null
    return hosted.settleConvert(current.requestId)
  }
  let res
  // One automatic replay of the same request when the first answer may hide a committed transfer.
  let replays = 1
  for (;;) {
    // Every POST (the first, the automatic replay, a manual retry) goes out only as the account that confirmed it:
    // another tab signed in as someone else would send it with that account's token. Nothing is sent or cleared.
    if (!stillOwner(owner)) {
      error.value = t('earnings.ownerChanged')
      return
    }
    try {
      res = await marketApi.convert(current.amount, current.requestId)
      break
    } catch (e) {
      if (hosted.session() !== session) return
      const key = marketErrorKey(e)
      if (definite(e)) {
        // Decided: nothing was converted under this id, or (conflict) it was already used — never reuse it.
        await settle()
        amount.value = ''
        error.value = te(key) ? t(key) : t('market.errors.generic')
        return
      }
      if (!maybeCommitted(e)) {
        error.value = t('earnings.unconfirmed')
        return
      }
      // It may have gone through. A replay goes out only as the account that confirmed it (the server keys the
      // request id per account): signed in as someone else meanwhile, nothing is sent, nothing is cleared.
      if (!stillOwner(owner)) {
        error.value = t('earnings.ownerChanged')
        return
      }
      // Every figure is read again (the summary here, the balance everywhere).
      hosted.noteConvertUnknown()
      auth.refreshUser().catch(() => undefined)
      if (replays <= 0) {
        error.value = t('earnings.unconfirmed')
        return
      }
      // Say so, then ask the server with the same id.
      replays--
      error.value = t('common.outcomeChecking')
      // Another tab or visit may have settled (or replaced) this record meanwhile: then nothing is sent again.
      hosted.syncPendingConvert()
      const now = hosted.pendingConvert
      if (hosted.session() !== session || !now || now.requestId !== current.requestId || now.amount !== current.amount) return
      continue
    }
  }
  if (hosted.session() !== session) return
  const cleaned = await settle()
  // Signed out or switched user while waiting for the lock: nothing for the old user.
  if (hosted.session() !== session) return
  open.value = false
  error.value = ''
  app.notify('ok', t('earnings.converted', { amount: usdExact(res.amount) }) + (cleaned ? '' : t('earnings.notCleaned')))
  // The balance shown everywhere (also when this page was left meanwhile).
  auth.refreshUser().catch(() => undefined)
}

/** The user checked the ledger and clears an unreadable record to start again. */
async function clearUnreadable(): Promise<void> {
  try {
    await hosted.clearUnreadableConvert()
    error.value = hosted.pendingUnreadable ? t('earnings.unreadable') : ''
  } catch {
    error.value = t('earnings.clearFailed')
  }
}

// A definite outcome (here, even when the local record could not be removed, or from another visit / tab): reload
// the ledger if it is open (a closed one is read when it opens).
watch(
  () => hosted.settledSeq,
  () => {
    if (detailsOpen.value) void reloadEntries()
  }
)

// A transfer answered with an unknown outcome: the ledger may already hold it.
watch(
  () => hosted.convertCheckSeq,
  () => {
    if (detailsOpen.value) void reloadEntries()
  }
)

// A payout write finished (address, request or cancel; any outcome): its ledger rows may have changed.
watch(
  () => hosted.payoutSeq,
  () => {
    if (detailsOpen.value) void reloadEntries()
  }
)

// Whichever page visit got the answer, the card on screen shows the result: a settled
// conversion closes a dialog that was retrying it and reloads the ledger (the page reloads the summary).
watch(
  () => hosted.pendingConvert?.requestId ?? null,
  (now, prev) => {
    if (!prev || now === prev) return
    // dialogTxn stays: a late confirm still sees that its conversion is settled.
    if (open.value && dialogTxn.value === prev) open.value = false
  }
)

/* ---------- Ledger (逐条明细) ---------- */
/**
 * Open: the per-entry ledger is shown and read. Closed by default under the table by day; open from the start
 * when that table is not available (older servers) or an unreadable transfer record asks the owner to check it.
 */
const detailsOpen = ref(hosted.pendingUnreadable)
/** The table by day is not on this server: the ledger is the only detail. */
const dailyUnavailable = ref(false)
function onDailyUnavailable(): void {
  dailyUnavailable.value = true
  openDetails()
}
function openDetails(): void {
  if (detailsOpen.value) return
  detailsOpen.value = true
  void reloadEntries()
}
function toggleDetails(): void {
  if (detailsOpen.value) detailsOpen.value = false
  else openDetails()
}
watch(
  () => hosted.pendingUnreadable,
  (v) => {
    if (v) openDetails()
  }
)

const rows = ref<OwnerEarningEntry[]>([])
const nextCursor = ref<number | null>(null)
const loading = ref(false)
const failed = ref(false)
const failedText = ref('')
/** What failed last: the first page (replace) or the next one (append); a retry repeats exactly that. */
const failedMore = ref(false)
let seq = 0

async function loadEntries(more = false): Promise<void> {
  const mine = ++seq
  loading.value = true
  failed.value = false
  failedMore.value = more
  try {
    const page = await marketApi.entries(more ? nextCursor.value : null, PAGE_SIZE)
    if (mine !== seq) return
    rows.value = more ? [...rows.value, ...page.items] : page.items
    nextCursor.value = page.next_cursor
  } catch (e) {
    if (mine !== seq) return
    failed.value = true
    const key = marketErrorKey(e)
    failedText.value = key !== 'market.errors.generic' && te(key) ? t(key) : t('common.loadFailed')
  } finally {
    if (mine === seq) loading.value = false
  }
}

function reloadEntries(): Promise<void> {
  return loadEntries(false)
}

/** A kind or status this page has no label for (a newer server) gets a neutral one, never the raw code. */
function kindLabel(k: string): string {
  return /^[a-z0-9_]{1,64}$/.test(k) && te(`earnings.kind_${k}`) ? t(`earnings.kind_${k}`) : t('earnings.kindOther')
}
function statusLabel(s: string): string {
  return /^[a-z0-9_]{1,64}$/.test(s) && te(`earnings.status_${s}`) ? t(`earnings.status_${s}`) : t('earnings.statusOther')
}

/** 提现 next to 转入余额: moves to the withdrawal section (keyboard focus on its heading). */
function goWithdraw(): void {
  const heading = document.getElementById('payouts-title')
  document.getElementById('payouts')?.scrollIntoView?.({ block: 'start' })
  heading?.focus?.()
}
function statusTag(s: string): string {
  if (s === 'available' || s === 'paid') return 'tag-ok'
  if (s === 'frozen' || s === 'payout_pending') return 'tag-warn'
  return 'tag-off'
}

function accountName(id: number): string {
  return accountLabelById(hosted.accounts, id, t)
}

onMounted(() => {
  hosted.loadPendingConvert(auth.user?.id)
  if (detailsOpen.value) void reloadEntries()
})
</script>

<template>
  <section class="mt-12" aria-labelledby="earnings-title" data-testid="earnings">
    <h2 id="earnings-title" class="text-md font-semibold">{{ t('earnings.title') }}</h2>
    <p class="mt-1 max-w-[70ch] text-xs text-ink-3">{{ t('earnings.lead') }}</p>

    <div class="rule-double mt-4 flex flex-wrap items-end justify-between gap-x-10 gap-y-4 pb-5">
      <dl class="grid grid-cols-2 gap-x-8 gap-y-3 sm:grid-cols-3" data-testid="earnings-summary">
        <div class="col-span-2 sm:col-span-1">
          <dt class="label">{{ t('earnings.available') }}</dt>
          <dd class="num mt-1 text-2xl font-semibold" :title="exactTitle(earnings.available)" data-testid="earnings-available">{{ unsure ? '—' : cents(earnings.available) }}</dd>
        </div>
        <div>
          <dt class="label">{{ t('earnings.frozen') }}</dt>
          <dd class="num mt-1 text-md" :title="exactTitle(earnings.frozen)" data-testid="earnings-frozen">{{ cents(earnings.frozen) }}</dd>
        </div>
        <div>
          <dt class="label">{{ t('earnings.totalEarned') }}</dt>
          <dd class="num mt-1 text-md" :title="total === null ? undefined : exactTitle(total)" data-testid="earnings-total">{{ unsure ? '—' : cents(total) }}</dd>
          <dd class="mt-0.5 text-xs text-ink-3">
            {{ t('earnings.convertedTotal') }} <span class="num" :title="exactTitle(earnings.converted_total)" data-testid="earnings-converted">{{ cents(earnings.converted_total) }}</span>
          </dd>
          <dd class="mt-0.5 text-xs text-ink-3">
            {{ t('earnings.payoutTotal') }} <span class="num" :title="exactTitle(earnings.payout_total)" data-testid="earnings-payout-total">{{ cents(earnings.payout_total) }}</span>
          </dd>
        </div>
      </dl>
      <div class="flex flex-col items-start gap-1 sm:items-end">
        <div class="flex flex-wrap gap-2">
          <button type="button" class="btn btn-primary btn-sm max-sm:min-h-11" :disabled="!convertible || busy" data-testid="earnings-convert" @click="openDialog">
            {{ t('earnings.convert') }}
          </button>
          <button v-if="withdrawAnchor" type="button" class="btn btn-line btn-sm max-sm:min-h-11" data-testid="earnings-withdraw" @click="goWithdraw">
            {{ t('earnings.withdraw') }}
          </button>
        </div>
        <span class="text-xs text-ink-3">{{ t('earnings.minHint', { min: usdExact(earnings.min_convert) }) }}</span>
      </div>
    </div>

    <slot />

    <div class="mt-10"><HostedExactToggle testid="earnings-exact" /></div>

    <HostedEarningsDaily v-if="!dailyUnavailable" @unavailable="onDailyUnavailable" />

    <!-- Ledger (逐条明细) -->
    <div class="mt-8 flex flex-wrap items-baseline justify-between gap-3">
      <h3 class="text-sm font-semibold">{{ t('earnings.detailsTitle') }}</h3>
      <button
        v-if="!dailyUnavailable"
        type="button"
        class="btn btn-line btn-sm"
        :aria-expanded="detailsOpen"
        :aria-controls="detailsOpen ? 'earnings-ledger' : undefined"
        data-testid="earnings-details-toggle"
        @click="toggleDetails"
      >
        {{ detailsOpen ? t('earnings.hideDetails') : t('earnings.showDetails') }}
      </button>
    </div>
    <div v-if="detailsOpen" id="earnings-ledger" class="mt-3">
      <p v-if="failed && !rows.length" class="py-6 text-sm text-seal" role="alert" data-testid="earnings-entries-error">
        {{ failedText }} <button type="button" class="btn btn-quiet btn-sm" @click="reloadEntries">{{ t('common.retry') }}</button>
      </p>
      <p v-else-if="!loading && !rows.length" class="border-b border-rule-soft py-8 text-center text-sm text-ink-2" data-testid="earnings-empty">
        {{ t('earnings.empty') }}
      </p>
      <template v-else>
        <div class="relative overflow-x-auto">
          <table class="ledger sm:min-w-[44rem]" data-testid="earnings-table">
            <thead>
              <tr>
                <th class="w-[7.5rem]">{{ t('earnings.time') }}</th>
                <th>{{ t('earnings.kind') }}</th>
                <th class="hidden sm:table-cell">{{ t('earnings.account') }}</th>
                <th class="hidden sm:table-cell">{{ t('earnings.model') }}</th>
                <th class="amount">{{ t('earnings.amount') }}</th>
                <th>{{ t('earnings.status') }}</th>
                <th class="hidden md:table-cell">{{ t('earnings.availableAt') }}</th>
              </tr>
            </thead>
            <tbody v-if="loading && !rows.length">
              <tr v-for="i in 3" :key="i">
                <td colspan="7"><div class="skeleton h-4 w-full" /></td>
              </tr>
            </tbody>
            <tbody v-else>
              <tr v-for="r in rows" :key="r.id" data-testid="earnings-row">
                <td class="num whitespace-nowrap text-ink-2" :title="dateTime(r.created_at, intlLocale())">{{ when(r.created_at) }}</td>
                <td class="whitespace-nowrap">
                  {{ kindLabel(r.kind) }}
                  <span v-if="r.ask_rate" class="num block text-xs text-ink-3" data-testid="earnings-ask-rate">{{ t('earnings.askRate', { ask: t('market.askTimes', { pct: askPercent(r.ask_rate) }) }) }}</span>
                </td>
                <td class="hidden max-w-[14rem] truncate whitespace-nowrap text-ink-2 sm:table-cell" data-testid="earnings-row-account">{{ r.account_id != null ? accountName(r.account_id) : '—' }}</td>
                <td class="hidden max-w-[12rem] truncate font-mono text-xs leading-5 sm:table-cell" :title="r.model ?? ''">{{ r.model || '—' }}</td>
                <td class="amount num font-medium" :title="exactTitle(r.amount)" data-testid="earnings-row-amount">{{ money(r.amount) }}</td>
                <td>
                  <span class="tag" :class="statusTag(r.status)">{{ statusLabel(r.status) }}</span>
                  <!-- Phones: when it becomes available (its column is hidden). -->
                  <span v-if="r.available_at" class="num mt-0.5 block whitespace-nowrap text-xs text-ink-3 md:hidden">{{ when(r.available_at) }}</span>
                </td>
                <td class="hidden num whitespace-nowrap text-ink-2 md:table-cell" :title="dateTime(r.available_at, intlLocale())">{{ r.available_at ? when(r.available_at) : '—' }}</td>
              </tr>
            </tbody>
          </table>
        </div>
        <div v-if="nextCursor != null || (failed && rows.length)" class="flex items-center justify-center gap-3 pt-4">
          <p v-if="failed" class="text-sm text-seal" role="alert">{{ failedText }}</p>
          <button type="button" class="btn btn-line btn-sm" :disabled="loading" data-testid="earnings-more" @click="loadEntries(failed ? failedMore : true)">
            {{ loading ? t('hosted.loadingMore') : failed ? t('common.retry') : t('hosted.loadMore') }}
          </button>
        </div>
      </template>
    </div>

    <ConfirmDialog
      :open="open"
      :title="t('earnings.convertTitle')"
      :body="t('earnings.convertBody')"
      :confirm-label="busy ? t('earnings.converting') : t('earnings.convertConfirm')"
      :busy="busy"
      :confirm-disabled="!!unsure && !pending && !hosted.pendingUnreadable"
      @confirm="submit"
      @cancel="open = false"
    >
      <form class="mt-4" novalidate @submit.prevent="submit">
        <label class="block">
          <span class="label">{{ t('earnings.amountLabel') }}</span>
          <span class="mt-1 flex items-center gap-2">
            <input
              v-model="amount"
              type="text"
              inputmode="decimal"
              autocomplete="off"
              class="field num h-9 flex-1"
              :placeholder="unsure ? '' : usdExact(maxAmount)"
              :aria-invalid="error ? 'true' : undefined"
              :disabled="busy || !!pending"
              data-testid="earnings-amount"
            />
            <button type="button" class="btn btn-line btn-sm" :disabled="busy || !!pending || unsure" data-testid="earnings-all" @click="fillAll">{{ t('earnings.all') }}</button>
          </span>
        </label>
        <p class="mt-2 text-xs text-ink-3">
          {{ t('earnings.dialogHint', { max: unsure ? '—' : usdExact(maxAmount), min: usdExact(earnings.min_convert) }) }}
        </p>
        <p v-if="unsure && !pending" class="mt-2 text-xs text-warn" data-testid="earnings-available-unsure">{{ t('earnings.availableUnsure') }}</p>
        <div v-if="hosted.pendingUnreadable" class="mt-2 text-xs text-warn" data-testid="earnings-unreadable">
          <p>{{ t('earnings.unreadableHint') }}</p>
          <button type="button" class="btn btn-line btn-sm mt-2" :disabled="busy" data-testid="earnings-clear-unreadable" @click="clearUnreadable">{{ t('earnings.clearUnreadable') }}</button>
        </div>
        <p v-if="pending" class="mt-2 text-xs text-warn" data-testid="earnings-pending">{{ t('earnings.pendingHint', { amount: usdExact(pending.amount) }) }}</p>
        <p v-if="error" class="mt-2 text-sm text-seal" role="alert" data-testid="earnings-convert-error">{{ error }}</p>
      </form>
    </ConfirmDialog>
  </section>
</template>
