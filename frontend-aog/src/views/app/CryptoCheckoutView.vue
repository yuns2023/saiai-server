<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import { useI18n } from 'vue-i18n'
import QRCode from 'qrcode'
import CommunityLink from '@/components/CommunityLink.vue'
import CopyButton from '@/components/CopyButton.vue'
import Icon from '@/components/Icon.vue'
import SealStamp from '@/components/SealStamp.vue'
import {
  cryptoPayApi,
  explorerUrl,
  type CryptoDepositStatus,
  type CryptoOrder,
  type CryptoPayConfig
} from '@/api'
import { intlLocale } from '@/i18n'
import { compareDecimal, fromUnits, isPositive, toUnits, usd } from '@/lib/decimal'
import { dateOnly, dateTime } from '@/lib/format'
import { useAuthStore } from '@/stores/auth'

/** Polling cadence: live orders every 5 s; after expiry late transfers are rarer, so 30 s. */
const LIVE_POLL_MS = 5000
const EXPIRED_POLL_MS = 30000
/** Retry delays after consecutive refresh failures (capped at the last). */
const BACKOFF_MS = [5000, 10000, 20000, 60000]

const { t } = useI18n()
const route = useRoute()
const auth = useAuthStore()

const orderId = computed(() => String(route.params.id ?? ''))
const order = ref<CryptoOrder | null>(null)
const config = ref<CryptoPayConfig | null>(null)
const loading = ref(true)
const loadError = ref<'' | 'failed' | 'notFound'>('')
const qr = ref('')
const now = ref(Date.now())
/** Consecutive refresh failures since the last success. */
const failures = ref(0)
const lastUpdated = ref<number | null>(null)
/** Data on screen is from an earlier successful load; the latest refresh failed. */
const stale = computed(() => !!order.value && failures.value > 0)
const lastUpdatedText = computed(() =>
  lastUpdated.value === null
    ? '—'
    : new Intl.DateTimeFormat(intlLocale(), { hour: '2-digit', minute: '2-digit', second: '2-digit', hour12: false }).format(new Date(lastUpdated.value))
)
/** Never show a pay-to block without a real address. */
const addressOk = computed(() => !!order.value && typeof order.value.address === 'string' && order.value.address.trim() !== '')

const net = computed(() => config.value?.networks.find((n) => n.network === order.value?.network) ?? null)
const networkLabel = computed(() => net.value?.label || order.value?.network || '')
const expiresAt = computed(() => (order.value ? new Date(order.value.expires_at).getTime() : 0))
const isExpired = computed(() => !!order.value && (order.value.status === 'expired' || (order.value.status === 'pending' && now.value >= expiresAt.value)))
/** Past the deadline whatever the status (a paid order keeps polling, but slower once expired). */
const pastDeadline = computed(() => !!order.value && now.value >= expiresAt.value)
/** The server decides "paid" (finalized received_amount ≥ amount). */
const paidFull = computed(() => order.value?.status === 'paid')
const displayStatus = computed(() => (order.value?.status === 'pending' && isExpired.value ? 'expired' : order.value?.status ?? 'pending'))
const countdown = computed(() => {
  const left = Math.max(0, Math.floor((expiresAt.value - now.value) / 1000))
  const h = Math.floor(left / 3600)
  const m = Math.floor((left % 3600) / 60)
  const s = left % 60
  const pad = (n: number) => String(n).padStart(2, '0')
  return h > 0 ? `${h}:${pad(m)}:${pad(s)}` : `${pad(m)}:${pad(s)}`
})
const remaining = computed(() => {
  const o = order.value
  // Stale figures must not tell the user how much more to send (they might pay twice).
  if (!o || o.status === 'paid' || stale.value || !addressOk.value) return null
  const due = toUnits(o.amount)
  const got = toUnits(o.received_amount)
  if (due === null || got === null || got >= due) return null
  return fromUnits(due - got)
})
const creditedFull = computed(() => !!order.value && isPositive(order.value.amount) && compareDecimal(order.value.credited_amount, order.value.amount) >= 0)
const lastCreditedAt = computed(() => order.value?.deposits.find((d) => d.credited_at)?.credited_at ?? null)
const hasHeld = computed(() => !!order.value?.deposits.some((d) => d.status === 'held'))
const hasOrphaned = computed(() => !!order.value?.deposits.some((d) => d.status === 'orphaned'))
/** Assets currently offered on this chain (the fixed address accepts them all). */
const offeredAssets = computed(() => net.value?.assets.map((a) => a.symbol).filter(Boolean) ?? [])
const acceptedAssets = computed(() => {
  const list = offeredAssets.value
  return (list.length ? list : [order.value?.asset ?? '']).join(t('crypto.assetsOr'))
})
/** What to send: the order's asset, unless it is no longer offered (old USDC orders). */
const sendAsset = computed(() => {
  const asset = order.value?.asset ?? ''
  const list = offeredAssets.value
  return !list.length || list.includes(asset) ? asset : list.join(t('crypto.assetsOr'))
})
/**
 * "Pay with <asset>" only while the order waits for payment and the page asks for the order's own asset; a paid or
 * expired order, an old order whose asset is no longer offered, or one still loading gets the neutral title.
 */
const title = computed(() => {
  const asset = order.value?.asset ?? ''
  return asset && displayStatus.value === 'pending' && sendAsset.value === asset ? t('crypto.checkoutTitle', { asset }) : t('crypto.checkoutTitleGeneric')
})
/** "30.00 USDT", not "$30.00 USDT": one unit in the pay-to line. */
const sendAmount = computed(() => usd(order.value?.amount).replace(/^\$/, ''))
const remainingAmount = computed(() => (remaining.value ? usd(remaining.value).replace(/^\$/, '') : ''))
/** True when any transfer is already received, confirming, credited, or unknown (fail closed on missing received_amount). */
const hasAnyPayment = computed(() => {
  const o = order.value
  if (!o) return false
  const got = toUnits(o.received_amount)
  const conf = toUnits(o.confirming_amount)
  const cred = toUnits(o.credited_amount)
  return got === null || got > 0n || (conf !== null && conf > 0n) || (cred !== null && cred > 0n)
})
const canCopyFullAmount = computed(() => addressOk.value && !settled.value && !stale.value && !hasAnyPayment.value)
const canCopyRemaining = computed(
  () => !!remainingAmount.value && !settled.value && hasAnyPayment.value && !isPositive(order.value?.confirming_amount)
)
/**
 * Paid or expired: nothing more is asked of the visitor, so the address, QR code and notes fold away behind one
 * line (late transfers are still credited, so the address stays one click away).
 */
const settled = computed(() => displayStatus.value !== 'pending')
const addressOpen = ref(false)
/** "Received on chain" is its own line only when it differs from what is credited (held for review, or not yet booked). */
const receivedDiffers = computed(() => {
  if (!order.value) return false
  // A missing figure is not "equal": the line stays and shows "—".
  const got = toUnits(order.value.received_amount)
  const credited = toUnits(order.value.credited_amount)
  return got === null || credited === null || got !== credited
})
const addressUrl = computed(() => (order.value ? explorerUrl(net.value?.explorer_address_url, 'addr', order.value.address) : ''))

function txUrl(hash: string): string {
  return explorerUrl(net.value?.explorer_tx_url, 'tx', hash)
}

function shortHash(hash: string): string {
  return hash.length > 16 ? `${hash.slice(0, 8)}…${hash.slice(-6)}` : hash
}

function depositTag(s: CryptoDepositStatus): string {
  if (s === 'credited') return 'tag-ok'
  if (s === 'confirming' || s === 'held') return 'tag-warn'
  return 'tag-off'
}

function orderTag(s: string): string {
  if (s === 'paid') return 'tag-ok'
  if (s === 'pending') return 'tag-warn'
  return 'tag-off'
}

/* ---------- Loading & polling ---------- */
let pollTimer: number | undefined
let clock: number | undefined
let inFlight = false
let stopped = false
/** Bumped on route change so a late answer for the previous order is ignored entirely. */
let generation = 0

async function refresh(): Promise<void> {
  if (inFlight || stopped) return
  inFlight = true
  const gen = generation
  const id = orderId.value
  const current = () => !stopped && gen === generation
  try {
    const latest = await cryptoPayApi.getOrder(id)
    if (current()) {
      const before = order.value?.id === latest.id ? order.value.credited_amount : null
      order.value = latest
      loadError.value = ''
      failures.value = 0
      lastUpdated.value = Date.now()
      // Balance moved: refresh the header figure (best effort).
      if (before !== null && compareDecimal(latest.credited_amount, before) > 0) auth.refreshUser().catch(() => undefined)
    }
  } catch (e) {
    if (current()) {
      const status = (e as { status?: number } | undefined)?.status
      if (status === 404 || status === 403) {
        // Gone or not ours (even after a successful load): drop the address and QR.
        order.value = null
        loadError.value = 'notFound'
      } else {
        // 429 / 503 / network / 5xx: keep what we have, mark it stale, back off.
        failures.value++
        if (!order.value) loadError.value = 'failed'
      }
    }
  } finally {
    inFlight = false
    if (current()) loading.value = false
  }
  // The route moved on while this request was out: load the new order now.
  if (!stopped && gen !== generation) await refresh()
}

function schedule(): void {
  window.clearTimeout(pollTimer)
  pollTimer = undefined
  if (stopped || document.hidden || loadError.value === 'notFound') return
  const base = pastDeadline.value || order.value?.status === 'expired' ? EXPIRED_POLL_MS : LIVE_POLL_MS
  const backoff = failures.value > 0 ? BACKOFF_MS[Math.min(failures.value, BACKOFF_MS.length) - 1] : 0
  pollTimer = window.setTimeout(tick, Math.max(base, backoff))
}

/** "Retry now": skip the backoff wait. */
function retryNow(): void {
  tick()
}

async function tick(): Promise<void> {
  // A background tab makes no requests, except the first load so the page is not blank.
  if (!document.hidden || !order.value) await refresh()
  schedule()
}

function onVisibility(): void {
  if (document.hidden) {
    window.clearTimeout(pollTimer)
    pollTimer = undefined
  } else if (loadError.value !== 'notFound') {
    now.value = Date.now()
    tick()
  }
}

let qrSeq = 0
watch(
  () => (addressOk.value ? order.value!.address : ''),
  async (address) => {
    const seq = ++qrSeq
    qr.value = ''
    if (!address) return
    // QR content is exactly the deposit address.
    const image = await QRCode.toDataURL(address, { width: 280, margin: 1, color: { dark: '#14203a', light: '#ffffff' } }).catch(() => '')
    if (!stopped && seq === qrSeq && order.value?.address === address) qr.value = image
  }
)

watch(orderId, () => {
  generation++
  addressOpen.value = false
  order.value = null
  loading.value = true
  loadError.value = ''
  failures.value = 0
  lastUpdated.value = null
  tick()
})

onMounted(() => {
  clock = window.setInterval(() => (now.value = Date.now()), 1000)
  document.addEventListener('visibilitychange', onVisibility)
  cryptoPayApi
    .config()
    .then((c) => {
      if (!stopped) config.value = c
    })
    .catch(() => undefined)
  tick()
})

onUnmounted(() => {
  stopped = true
  window.clearTimeout(pollTimer)
  window.clearInterval(clock)
  document.removeEventListener('visibilitychange', onVisibility)
})
</script>

<template>
  <section aria-labelledby="checkout-title">
    <RouterLink to="/billing" class="text-sm no-underline">{{ t('crypto.back') }}</RouterLink>
    <h1 id="checkout-title" class="mt-3 text-lg font-semibold tracking-tight">
      {{ title }}
      <span v-if="order" class="num ml-1 text-sm font-normal text-ink-3">{{ t('crypto.order', { id: order.id }) }}</span>
    </h1>

    <div v-if="loading && !order" class="mt-6 space-y-3"><div class="skeleton h-16" /><div class="skeleton h-10" /><div class="skeleton h-10" /></div>

    <p v-else-if="!order" class="mt-6 text-sm text-seal" role="alert" data-testid="crypto-load-error">
      {{ loadError === 'notFound' ? t('crypto.notFound') : t('crypto.loadFailed') }}
      <button v-if="loadError !== 'notFound'" type="button" class="btn btn-quiet btn-sm" @click="retryNow">{{ t('common.retry') }}</button>
    </p>

    <template v-else>
      <!-- Receipt header -->
      <div class="rule-double mt-5 flex flex-wrap items-end justify-between gap-6 pb-5">
        <div>
          <div class="label">{{ t('crypto.payAmount') }}</div>
          <div class="mt-1 flex flex-wrap items-center gap-2.5">
            <div class="num text-figure font-semibold leading-none tracking-tight" data-testid="crypto-amount">{{ usd(order.amount) }}</div>
            <CopyButton v-if="canCopyFullAmount" :value="sendAmount" small data-testid="crypto-copy-amount" />
          </div>
          <div class="mt-2 text-sm text-ink-2">{{ order.asset }} · {{ networkLabel }}</div>
        </div>
        <div class="flex items-end gap-4 sm:gap-5">
          <SealStamp v-if="creditedFull" class="w-16 shrink-0 sm:w-24 [&_svg]:h-auto [&_svg]:w-full" :text="t('billing.seal')" :sub="dateOnly(lastCreditedAt, intlLocale())" />
          <div class="text-right">
            <span class="tag" :class="orderTag(displayStatus)" data-testid="crypto-status">{{ t(`crypto.orderStatus_${displayStatus}`) }}</span>
            <template v-if="!pastDeadline">
              <div class="label mt-2">{{ t('crypto.timeLeft') }}</div>
              <div class="num mt-0.5 text-lg font-semibold" data-testid="crypto-countdown" aria-live="off">{{ countdown }}</div>
            </template>
          </div>
        </div>
      </div>

      <p v-if="isExpired" class="mt-4 rounded border border-warn/40 bg-warn-wash px-3 py-2 text-sm text-warn" role="status" data-testid="crypto-expired">
        {{ t('crypto.expired') }}
      </p>

      <p v-if="stale" class="mt-4 flex flex-wrap items-center gap-2 rounded border border-seal/40 bg-seal-wash px-3 py-2 text-sm text-seal" role="alert" data-testid="crypto-stale">
        <span>{{ t('crypto.stale', { time: lastUpdatedText }) }}</span>
        <button type="button" class="btn btn-quiet btn-sm" data-testid="crypto-retry" @click="retryNow">{{ t('crypto.retryNow') }}</button>
      </p>

      <p v-if="!addressOk" class="mt-8 rounded border border-seal/40 bg-seal-wash px-3 py-2 text-sm text-seal" role="alert" data-testid="crypto-no-address">
        {{ t('crypto.noAddress') }}<CommunityLink kind="admin" />
      </p>

      <!-- Where to send (folded once the order is paid or expired) -->
      <template v-else>
        <p v-if="settled" class="mt-8">
          <button
            type="button"
            class="touch-target -ml-1 inline-flex items-center gap-1.5 rounded px-1 text-sm text-ink-2 hover:text-ink"
            :aria-expanded="addressOpen"
            aria-controls="crypto-send"
            data-testid="crypto-address-toggle"
            @click="addressOpen = !addressOpen"
          >
            {{ t('crypto.showAddress') }}
            <Icon name="chevronDown" :size="16" class="transition-transform duration-150" :class="addressOpen && 'rotate-180'" />
          </button>
        </p>
        <div v-show="!settled || addressOpen" id="crypto-send" class="grid gap-10 lg:grid-cols-[minmax(0,1fr)_auto]" :class="settled ? 'mt-4' : 'mt-8'" data-testid="crypto-send">
          <section aria-labelledby="send-title" class="min-w-0">
            <h2 id="send-title" class="text-md font-semibold">
              {{ t('crypto.sendTo', { amount: sendAmount, asset: sendAsset, network: networkLabel }) }}
            </h2>
            <div class="label mt-4">{{ t('crypto.address') }}</div>
            <div class="mt-1 flex flex-wrap items-start gap-2 sm:flex-nowrap">
              <code class="min-w-0 flex-1 break-all rounded border border-rule bg-shell px-3 py-2 font-mono text-sm leading-6 text-ink" data-testid="crypto-address">{{ order.address }}</code>
              <CopyButton :value="order.address" class="h-10 shrink-0" data-testid="crypto-copy-address" />
            </div>
            <a v-if="addressUrl" :href="addressUrl" target="_blank" rel="noopener noreferrer" class="mt-2 inline-flex items-center gap-1 text-sm">
              {{ t('crypto.viewAddress') }} <Icon name="external" :size="14" />
            </a>
            <div class="mt-5 flex justify-center lg:hidden">
              <img v-if="qr" :src="qr" :alt="t('crypto.qrAlt')" width="200" height="200" class="rounded border border-rule bg-white p-2" />
              <div v-else class="skeleton h-[200px] w-[200px]" />
            </div>

            <div class="mt-5 rounded border border-warn/40 bg-warn-wash px-3 py-2.5 text-sm" role="note" data-testid="crypto-warning">
              <p class="font-semibold text-warn">{{ t('crypto.warnTitle', { assets: acceptedAssets, network: networkLabel }) }}</p>
              <p class="mt-0.5 text-ink">{{ t('crypto.warnBody') }}</p>
            </div>
          </section>

          <div class="hidden lg:block">
            <img v-if="qr" :src="qr" :alt="t('crypto.qrAlt')" width="200" height="200" class="rounded border border-rule bg-white p-2" data-testid="crypto-qr" />
            <div v-else class="skeleton h-[200px] w-[200px]" />
          </div>
        </div>
      </template>

      <!-- Progress: right below address/QR so live confirmation stays in view -->
      <section class="mt-10" aria-labelledby="progress-title">
        <h2 id="progress-title" class="text-md font-semibold">{{ t('crypto.progress') }}</h2>
        <dl class="mt-3 border-t border-rule-strong text-sm" data-testid="crypto-progress">
          <div class="flex items-baseline justify-between gap-4 border-b border-rule-soft py-2.5">
            <dt class="text-ink-2">{{ t('crypto.confirming') }}</dt>
            <dd class="num" :class="isPositive(order.confirming_amount) ? 'text-warn' : 'text-ink-3'" data-testid="crypto-confirming">{{ usd(order.confirming_amount) }}</dd>
          </div>
          <div v-if="receivedDiffers" class="flex items-baseline justify-between gap-4 border-b border-rule-soft py-2.5">
            <dt class="text-ink-2">{{ t('crypto.received') }}</dt>
            <dd class="num" data-testid="crypto-received">{{ usd(order.received_amount) }}</dd>
          </div>
          <div class="flex items-baseline justify-between gap-4 border-b border-rule-soft py-2.5">
            <dt class="text-ink-2">{{ t('crypto.credited') }}</dt>
            <dd class="num font-semibold" :class="isPositive(order.credited_amount) ? 'text-ok' : 'text-ink-3'" data-testid="crypto-credited">{{ usd(order.credited_amount) }}</dd>
          </div>
        </dl>
        <p v-if="paidFull" class="mt-3 text-sm text-ok" data-testid="crypto-paid-full">{{ t('crypto.paidFull') }}</p>
        <p v-else-if="remaining" class="mt-3 flex flex-wrap items-center gap-2 text-sm text-ink-2" data-testid="crypto-remaining">
          <span>{{ t('crypto.remaining', { amount: usd(remaining) }) }}</span>
          <CopyButton v-if="canCopyRemaining" :value="remainingAmount" small data-testid="crypto-copy-remaining" />
        </p>
        <p v-if="hasHeld" class="mt-2 text-sm text-warn" role="status" data-testid="crypto-held">{{ t('crypto.heldNote') }}</p>
        <p v-if="hasOrphaned" class="mt-2 text-sm text-ink-3">{{ t('crypto.orphanedNote') }}</p>
      </section>

      <!-- Notes (placed below live progress; folded together with address when settled) -->
      <section v-if="addressOk" v-show="!settled || addressOpen" class="mt-10" aria-labelledby="notes-title" data-testid="crypto-notes">
        <h2 id="notes-title" class="text-sm font-medium">{{ t('crypto.noteTitle') }}</h2>
        <ul class="mt-2 list-disc space-y-1 pl-5 text-sm text-ink-2">
          <li>{{ t('crypto.notePartial') }}</li>
          <li>
            {{ net ? t('crypto.noteFinality', { network: networkLabel, n: net.finality_hint_minutes }) : t('crypto.noteFinalityGeneric') }}
          </li>
          <li>{{ t('crypto.noteAddress', { network: networkLabel }) }}</li>
        </ul>
      </section>

      <!-- Inflows -->
      <section class="mt-12" aria-labelledby="inflows-title">
        <h2 id="inflows-title" class="text-md font-semibold">{{ t('crypto.inflows') }}</h2>
        <p v-if="!order.deposits.length" class="mt-3 border-t border-rule-strong py-4 text-sm text-ink-3">{{ t('crypto.noInflows') }}</p>
        <div v-else class="overflow-x-auto">
          <table class="ledger mt-3" data-testid="crypto-deposits">
            <thead>
              <tr>
                <th>{{ t('crypto.when') }}</th>
                <th class="hidden sm:table-cell">{{ t('crypto.tx') }}</th>
                <th>{{ t('billing.status') }}</th>
                <th class="amount">{{ t('crypto.depositAmount') }}</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="d in order.deposits" :key="d.id">
                <td class="num text-ink-2">
                  <span class="whitespace-nowrap">{{ dateTime(d.block_time, intlLocale()) }}</span>
                  <span class="mt-0.5 block whitespace-nowrap font-mono text-xs sm:hidden">
                    <a v-if="txUrl(d.tx_hash)" :href="txUrl(d.tx_hash)" target="_blank" rel="noopener noreferrer" :title="d.tx_hash">{{ shortHash(d.tx_hash) }}</a>
                    <span v-else :title="d.tx_hash">{{ shortHash(d.tx_hash) }}</span>
                  </span>
                </td>
                <td class="hidden font-mono text-xs leading-5 sm:table-cell">
                  <a v-if="txUrl(d.tx_hash)" :href="txUrl(d.tx_hash)" target="_blank" rel="noopener noreferrer" :title="d.tx_hash">{{ shortHash(d.tx_hash) }}</a>
                  <span v-else :title="d.tx_hash">{{ shortHash(d.tx_hash) }}</span>
                </td>
                <td><span class="tag" :class="depositTag(d.status)">{{ t(`crypto.status_${d.status}`) }}</span></td>
                <td class="amount num"><span class="whitespace-nowrap">{{ usd(d.amount) }}</span> <span class="block text-xs text-ink-3 sm:inline">{{ d.asset }}</span></td>
              </tr>
            </tbody>
          </table>
        </div>
        <p v-if="order.deposits_truncated" class="mt-2 text-xs text-ink-3" data-testid="crypto-truncated">{{ t('crypto.truncated') }}</p>
      </section>
    </template>
  </section>
</template>
