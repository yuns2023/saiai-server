<script setup lang="ts">
import { computed, nextTick, onMounted, onUnmounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import QRCode from 'qrcode'
import CommunityLink from '@/components/CommunityLink.vue'
import ConfirmDialog from '@/components/ConfirmDialog.vue'
import CopyButton from '@/components/CopyButton.vue'
import Icon from '@/components/Icon.vue'
import Pager from '@/components/Pager.vue'
import SealStamp from '@/components/SealStamp.vue'
import {
  cryptoOrderError,
  cryptoPayApi,
  explorerUrl,
  newRequestId,
  pageCount,
  paymentAPI,
  redeemApi,
  redeemPurchaseApi,
  subscriptionsApi,
  type CryptoDeposit,
  type CryptoDepositStatus,
  type CryptoPayConfig,
  type PaymentConfig,
  type PaymentMethod,
  type PaymentOrder,
  type PaymentOrderStatus,
  type RedeemHistoryItem,
  type RedeemPurchase,
  type RedeemPurchaseConfig,
  type SubscriptionPlan,
  type SubscriptionSummary
} from '@/api'
import { errorMessage, errorReason, isOutcomeUnknown, isRejected, rateLimitText, serverNow, writeErrorMessage, type ApiError } from '@/api/client'
import { intlLocale } from '@/i18n'
import { currency, dateOnly, dateTime, money } from '@/lib/format'
import { compareDecimal, normaliseAmount, usd } from '@/lib/decimal'
import { useAppStore } from '@/stores/app'
import { useAuthStore } from '@/stores/auth'
import { useAdminContact } from '@/lib/contact'

const { t } = useI18n()
const needsAdmin = useAdminContact()
const app = useAppStore()
const auth = useAuthStore()
const route = useRoute()
const router = useRouter()

/* ---------- Redeem ---------- */
const code = ref('')
const redeeming = ref(false)
const redeemError = ref('')
const credited = ref<{ text: string; at: string } | null>(null)
const history = ref<RedeemHistoryItem[]>([])
const historyExpanded = ref(false)
const visibleHistory = computed(() => (historyExpanded.value ? history.value : history.value.slice(0, 8)))

async function redeem(): Promise<void> {
  const value = code.value.trim()
  if (!value || redeeming.value) return
  redeeming.value = true
  redeemError.value = ''
  credited.value = null
  let res
  try {
    res = await redeemApi.redeem(value)
  } catch (e) {
    redeemError.value = writeErrorMessage(e, { rejected: t('billing.redeemFailed'), unknown: t('billing.redeemUnknown') })
    redeeming.value = false
    // An unanswered redeem may have been credited (and REDEEM_CODE_LOCKED is one in progress): read balance and
    // history again; when the history cannot be read either, say so instead of leaving a list to "check".
    if (!isRejected(e) || errorReason(e) === 'REDEEM_CODE_LOCKED') {
      // No definite answer for the code just bought here: stop offering it until a read after this says.
      if (bought.value?.code === value) pauseBought(bought.value.id)
      const shown = redeemError.value
      // The code may be one bought here: its row (and the "just bought" block) is read again too.
      const [, hist] = await Promise.allSettled([auth.refreshUser(), loadHistory(), loadSubs(), loadPurchases()])
      if (hist.status === 'fulfilled' && !hist.value && redeemError.value === shown) redeemError.value = `${shown}${t('billing.recheckFailed')}`
    } else {
      // A refusal writes nothing, but it can say a code bought here is already used elsewhere: read that list again.
      await loadPurchases()
    }
    return
  }
  // Only clear the field if it still holds the code just redeemed (it may have been edited while waiting).
  if (code.value.trim() === value) code.value = ''
  credited.value = { text: redeemSummary(res.type, res.value), at: new Date().toISOString() }
  redeeming.value = false
  // The code just bought here is now used, whatever page the purchase list shows.
  if (bought.value && bought.value.code === value && bought.value.status === 'unused') {
    bought.value = { ...bought.value, status: 'used', used_at: new Date().toISOString() }
  }
  // The code is already credited; a failed refresh only means stale numbers.
  await Promise.allSettled([auth.refreshUser(), loadHistory(), loadSubs(), loadPurchases()])
}

function redeemSummary(type: string, value: number): string {
  if (type === 'balance') return t('billing.creditedBalance', { amount: money(value) })
  if (type === 'concurrency') return t('billing.creditedConcurrency', { n: value })
  if (type === 'subscription') return t('billing.creditedSubscription')
  return t('billing.creditedGeneric')
}

/**
 * History lines that are not redeemable codes say what they are instead of showing a code: purchase
 * debit / refund, an invitation code used to register, earnings moved into the balance, invite rewards, and records of
 * administrator adjustments. Other types keep the code.
 */
const RECORD_LABELS: Record<string, string> = {
  purchase_debit: 'purchase.recordDebit',
  purchase_refund: 'purchase.recordRefund',
  invitation: 'billing.recordInvitation',
  market_earning: 'billing.recordMarketEarning',
  invite_reward: 'billing.recordInviteReward',
  admin_balance: 'billing.recordAdminBalance',
  admin_concurrency: 'billing.recordAdminConcurrency',
  admin_sub_adjust: 'billing.recordAdminSubAdjust',
  admin_sub_revoke: 'billing.recordAdminSubRevoke',
  admin_sub_reset: 'billing.recordAdminSubReset'
}

function historyRecordLabel(h: RedeemHistoryItem): string {
  const key = RECORD_LABELS[h.type]
  return key ? t(key) : ''
}

/** "+$1.00" / "−$1.00" (a true minus sign, like the purchase lines); "—" when the value is missing. */
function signedMoney(v: number | null | undefined): string {
  if (typeof v !== 'number' || !Number.isFinite(v)) return '—'
  return `${v < 0 ? '−' : '+'}${money(Math.abs(v))}`
}

/** "+2" / "−1" / "+0.5": the sign from the value itself, at most 2 decimals. */
function signedCount(v: number): string {
  return `${v < 0 ? '−' : '+'}${Number(Math.abs(v).toFixed(2))}`
}

/** Days without a sign, at most 2 decimals (a revoke records minus the days that were left). */
function dayCount(v: number): number {
  return Number(Math.abs(v).toFixed(2))
}

/** Bits of an admin_sub_reset value (backend SubscriptionReset*). */
const RESET_WINDOWS: Array<[number, string]> = [
  [1, 'billing.resetFiveHour'],
  [2, 'billing.resetDaily'],
  [4, 'billing.resetWeekly'],
  [8, 'billing.resetMonthly']
]

function resetText(mask: number): string {
  const names = RESET_WINDOWS.filter(([bit]) => (Math.round(mask) & bit) !== 0).map(([, key]) => t(key))
  return names.length ? t('billing.resetWindows', { windows: names.join(t('billing.resetWindowSep')) }) : '—'
}

function historyValue(h: RedeemHistoryItem): string {
  // An invitation carries no value; a subscription line reads its days.
  if (h.type === 'invitation') return '—'
  if (h.type === 'subscription') return `${h.group?.name ?? ''} · ${t('billing.days', { n: h.validity_days ?? '—' })}`
  // Every other line needs a real number: a missing one is "—", never "±$0.00" (a real 0 still shows).
  if (typeof h.value !== 'number' || !Number.isFinite(h.value)) return '—'
  if (h.type === 'purchase_debit') return `−${money(Math.abs(h.value))}`
  if (h.type === 'purchase_refund' || h.type === 'market_earning' || h.type === 'invite_reward') return `+${money(Math.abs(h.value))}`
  if (h.type === 'admin_balance') return signedMoney(h.value)
  if (h.type === 'admin_concurrency') return t('billing.concurrencyDelta', { n: signedCount(h.value) })
  if (h.type === 'admin_sub_adjust') return t('billing.days', { n: signedCount(h.value) })
  if (h.type === 'admin_sub_revoke') return t('billing.revokedRemaining', { n: dayCount(h.value) })
  if (h.type === 'admin_sub_reset') return resetText(h.value)
  // Every money line carries its sign, like the purchase and refund lines.
  if (h.type === 'balance') return signedMoney(h.value)
  if (h.type === 'concurrency') return `+${h.value}`
  return String(h.value)
}

/** Not read yet (skeleton), read, or the last read failed (failed line with retry, never "no records"). */
const historyState = ref<'loading' | 'ok' | 'failed'>('loading')
/** Only the latest history read may write (a read issued before a redeem must not land after the refresh). */
let historySeq = 0

/**
 * Reads the redeem history. False only when this, the latest read, failed; a read overtaken by a newer one
 * leaves the verdict to that one.
 */
async function loadHistory(): Promise<boolean> {
  const seq = ++historySeq
  // A retry after a failure shows the skeleton; a refresh of a list on screen keeps it until the answer.
  if (historyState.value === 'failed') historyState.value = 'loading'
  try {
    const list = await redeemApi.history()
    if (seq !== historySeq) return true
    history.value = list ?? []
    historyState.value = 'ok'
    return true
  } catch {
    if (seq !== historySeq) return true
    historyState.value = 'failed'
    return false
  }
}

/* ---------- Payment ---------- */
const config = ref<PaymentConfig | null>(null)
const methods = ref<PaymentMethod[]>([])
const plans = ref<SubscriptionPlan[]>([])
const mode = ref<'balance' | 'subscription'>('balance')
const amount = ref(50)
const planId = ref<number | null>(null)
const methodId = ref('')
const paying = ref(false)
const order = ref<PaymentOrder | null>(null)
const qr = ref('')
const orders = ref<PaymentOrder[]>([])
const ordersPage = ref(1)
const ordersPages = ref(1)
const ordersTotal = ref(0)
/** The latest order-list read failed: the section says so with 重试 (never "no orders"). */
const ordersFailed = ref(false)
const loadingPay = ref(true)
/** The payment config answered (or failed) at least once: a retry then shows its skeleton in place. */
const payAnswered = ref(false)
const payLoadFailed = ref(false)
let poll: number | undefined

const externalUrl = computed(() => {
  const s = app.settings
  return s?.purchase_subscription_enabled && s.purchase_subscription_url ? s.purchase_subscription_url : ''
})
const plan = computed(() => plans.value.find((p) => p.id === planId.value) ?? null)
const usableMethods = computed(() => methods.value.filter((m) => mode.value === 'balance' || m.currency === plan.value?.currency))
const method = computed(() => usableMethods.value.find((m) => m.id === methodId.value) ?? null)
const quick = computed(() => [10, 50, 100, 200].filter((v) => config.value && v >= config.value.min_amount && v <= config.value.max_amount))
const amountOk = computed(() => {
  const c = config.value
  const v = amount.value as unknown
  if (!c || typeof v !== 'number' || !Number.isFinite(v)) return false
  // At most two decimals, tolerant of binary float error (19.99 * 100 = 1998.9999…).
  if (Math.abs(v * 100 - Math.round(v * 100)) > 1e-6) return false
  return v >= c.min_amount && v <= c.max_amount
})
const payTotal = computed(() => {
  const m = method.value
  if (!m) return '—'
  if (mode.value === 'subscription') return plan.value ? currency(plan.value.price, m.currency, intlLocale()) : '—'
  const settle = (Number(amount.value) || 0) / m.balance_credit_rate
  return currency(settle * (1 + (config.value?.recharge_fee_rate || 0) / 100), m.currency, intlLocale())
})
const safePayUrl = computed(() => {
  const raw = order.value?.pay_url?.trim()
  if (!raw) return ''
  try {
    const u = new URL(raw)
    return u.protocol === 'https:' || u.protocol === 'http:' ? u.toString() : ''
  } catch {
    return ''
  }
})
const orderLive = computed(() => !!order.value && ['PENDING', 'PAID', 'RECHARGING'].includes(order.value.status))

watch(usableMethods, (list) => {
  if (!list.some((m) => m.id === methodId.value)) methodId.value = list[0]?.id ?? ''
})

function methodLabel(type: string): string {
  if (type === 'alipay') return t('billing.alipay')
  if (type === 'wxpay') return t('billing.wechat')
  if (type === 'stripe') return 'Stripe'
  return type
}

function statusTag(s: PaymentOrderStatus): string {
  if (s === 'COMPLETED') return 'tag-ok'
  if (s === 'PENDING' || s === 'PAID' || s === 'RECHARGING' || s.startsWith('REFUND')) return 'tag-warn'
  if (s === 'FAILED') return 'tag-bad'
  return 'tag-off'
}

function validity(p: SubscriptionPlan): string {
  return t(`billing.validity_${p.validity_unit}`, { n: p.validity_days })
}

/** Pager / 重试: a failure is shown in the orders section, never thrown at the click handler. */
function goOrders(p?: number): void {
  void loadOrders(p ?? ordersWanted).catch(() => undefined)
}

/** Only the latest order-list read may write (a check after an unanswered order must not lose to an older read). */
let ordersSeq = 0
/** The page last asked for: 重试 after a failed page change retries that page, not the last one shown. */
let ordersWanted = 1
async function loadOrders(p = ordersPage.value): Promise<void> {
  const seq = ++ordersSeq
  ordersWanted = p
  let res
  try {
    res = await paymentAPI.listMyOrders(p, 10)
  } catch (e) {
    // An overtaken read's failure is not news: the newer read decides (and reports its own failure).
    if (seq !== ordersSeq) return
    ordersFailed.value = true
    throw e
  }
  if (seq !== ordersSeq) return
  ordersFailed.value = false
  orders.value = res.items ?? []
  ordersPage.value = res.page || p
  ordersPages.value = res.pages || 1
  ordersTotal.value = res.total || 0
  // A return notice that a later read can answer: the order is listed now.
  const pendingNo = returnFailed.value || returnMissing.value
  if (pendingNo && orders.value.some((o) => o.out_trade_no === pendingNo)) {
    returnFailed.value = ''
    returnMissing.value = ''
  }
}

let pollInFlight = false
let shownSeq = 0
let unmounted = false

async function showOrder(o: PaymentOrder): Promise<void> {
  stopPoll()
  const seq = ++shownSeq
  order.value = o
  qr.value = ''
  const value = o.qr_code || safePayUrl.value
  const image = value ? await QRCode.toDataURL(value, { width: 280, margin: 1, color: { dark: '#14203a', light: '#ffffff' } }).catch(() => '') : ''
  // Another order was opened (or the page left) while the code was drawn.
  if (seq !== shownSeq || unmounted) return
  qr.value = image
  if (orderLive.value) startPoll()
}

async function pay(): Promise<void> {
  if (!config.value || !method.value || paying.value) return
  if (mode.value === 'balance' ? !amountOk.value : !plan.value) return
  paying.value = true
  let o: PaymentOrder
  try {
    o = await paymentAPI.createOrder({
      amount: mode.value === 'balance' ? Number(amount.value) : undefined,
      order_type: mode.value,
      plan_id: mode.value === 'subscription' ? planId.value ?? undefined : undefined,
      payment_type: method.value.type,
      provider_instance_id: method.value.provider_instance_id,
      is_mobile: /mobile/i.test(navigator.userAgent)
    })
  } catch (e) {
    app.notify('error', writeErrorMessage(e, { rejected: t('billing.orderFailed'), unknown: t('billing.orderUnknown') }))
    paying.value = false
    // An unanswered order may exist: the order list is read again so it can be checked before paying twice.
    if (!isRejected(e)) await loadOrders(1).catch(() => app.notify('error', t('billing.ordersRecheckFailed')))
    return
  }
  // The order exists from here on; later failures must not read as "order failed".
  paying.value = false
  credited.value = null
  await showOrder(o)
  await loadOrders(1).catch(() => undefined)
}

async function check(): Promise<void> {
  const current = order.value
  if (!current || pollInFlight) return
  pollInFlight = true
  try {
    const latest = await paymentAPI.getOrder(current.id)
    // The user may have opened another order while this request was in flight.
    if (order.value?.id !== current.id) return
    const wasDone = order.value.status === 'COMPLETED'
    order.value = latest
    if (latest.status === 'COMPLETED' && !wasDone) {
      stopPoll()
      credited.value = {
        text: latest.order_type === 'subscription' ? t('billing.creditedSubscription') : t('billing.creditedBalance', { amount: money(latest.amount) }),
        at: latest.completed_at ?? new Date().toISOString()
      }
      // Every view of this money: balance, orders, subscriptions and the balance history (seq-guarded read).
      await Promise.all([loadOrders(1), auth.refreshUser(), loadSubs(), loadHistory()])
    } else if (!orderLive.value) {
      stopPoll()
      await loadOrders()
    }
  } catch {
    // next tick retries
  } finally {
    pollInFlight = false
  }
}

function startPoll(): void {
  stopPoll()
  poll = window.setInterval(check, 3000)
}
function stopPoll(): void {
  window.clearInterval(poll)
  poll = undefined
}

async function cancelOrder(): Promise<void> {
  if (!order.value) return
  try {
    await paymentAPI.cancelOrder(order.value.id)
    await check()
  } catch (e) {
    app.notify('error', writeErrorMessage(e, { rejected: t('billing.cancelFailed'), unknown: t('billing.cancelUnknown') }))
    // Refused or unanswered, the order's real state is read again.
    await check()
  }
}

/** Back from the payment provider: the order was looked for and is not there. */
const returnMissing = ref('')
/** Back from the payment provider, but the order records could not be read: not known, never "not found". */
const returnFailed = ref('')

/** Look for a returning order beyond the first page of history (bounded); `failed` when a read did not answer. */
async function findOrder(tradeNo: string): Promise<{ order: PaymentOrder | null; failed: boolean }> {
  const hit = orders.value.find((o) => o.out_trade_no === tradeNo)
  if (hit) return { order: hit, failed: false }
  for (let p = 1; p <= 5; p++) {
    try {
      const res = await paymentAPI.listMyOrders(p, 50)
      const found = (res.items ?? []).find((o) => o.out_trade_no === tradeNo)
      if (found) return { order: found, failed: false }
      if (p >= (res.pages || 1)) break
    } catch {
      return { order: null, failed: true }
    }
  }
  return { order: null, failed: false }
}

/** Shows the returning order, or says it is missing / could not be read (重试 runs this again). */
async function lookUpReturn(tradeNo: string): Promise<void> {
  const { order: back, failed } = await findOrder(tradeNo)
  returnFailed.value = failed ? tradeNo : ''
  returnMissing.value = !back && !failed ? tradeNo : ''
  if (!back) return
  await showOrder(back)
  if (!orderLive.value) await check()
  const { out_trade_no: _consumed, trade_no: _t, trade_status: _s, sign: _sig, sign_type: _st, ...rest } = route.query
  router.replace({ query: rest })
}

/* ---------- Subscriptions ---------- */
const subs = ref<SubscriptionSummary | null>(null)
const subsFailed = ref(false)
/**
 * "$used / $limit"; no limit configured → just the amount used. An absent used amount is $0.00 on purpose: the
 * server tags every *_used_usd `omitempty` (backend/internal/handler/subscription_handler.go), so it leaves out
 * exactly the zeros and an absent value cannot mean "unknown" there.
 */
function usedOf(used: number | undefined, limit: number | undefined): string {
  const u = money(used ?? 0)
  return limit ? `${u} / ${money(limit)}` : u
}

function daysLeft(iso: string | undefined): number | null {
  if (!iso) return null
  return Math.max(0, Math.ceil((new Date(iso).getTime() - Date.now()) / 86_400_000))
}

/** Only the latest summary read may write (a read issued before a redeem / payment must not land last). */
let subsSeq = 0
async function loadSubs(): Promise<void> {
  const seq = ++subsSeq
  try {
    const res = await subscriptionsApi.summary()
    if (seq !== subsSeq) return
    subs.value = res
    subsFailed.value = false
  } catch {
    if (seq !== subsSeq) return
    // Unknown is not "no subscription": the section says the read failed instead of disappearing.
    subsFailed.value = true
  }
}

async function loadPayment(): Promise<void> {
  loadingPay.value = true
  payLoadFailed.value = false
  try {
    const res = await paymentAPI.getConfig()
    config.value = res.config
    methods.value = res.payment_methods ?? []
    methodId.value = usableMethods.value[0]?.id ?? ''
    amount.value = Math.min(Math.max(50, res.config.min_amount), res.config.max_amount)
    if (res.config.enabled) {
      // A failed order list shows in its own section (failed + 重试); it does not fail the payment form.
      const [ps] = await Promise.all([paymentAPI.listPlans(), loadOrders(1).catch(() => undefined)])
      plans.value = (ps ?? []).filter((p) => p.for_sale)
      planId.value = plans.value[0]?.id ?? null
      // Returning from the payment provider (/purchase?out_trade_no=…).
      const tradeNo = typeof route.query.out_trade_no === 'string' ? route.query.out_trade_no.trim() : ''
      if (tradeNo) await lookUpReturn(tradeNo)
    }
  } catch {
    config.value = null
    payLoadFailed.value = true
  } finally {
    loadingPay.value = false
    payAnswered.value = true
  }
}

/* ---------- Stablecoin (independent of the native payment switch) ---------- */
const cryptoConfig = ref<CryptoPayConfig | null>(null)
/** The config read: pending, answered (on or off), or failed. Only an answer may say stablecoins are not offered. */
const cryptoState = ref<'loading' | 'ok' | 'failed'>('loading')
const cryptoNetwork = ref('')
const cryptoAsset = ref('')
/** Kept as a string: amounts never go through Number. */
const cryptoAmount = ref('50')
const cryptoAmountTouched = ref(false)
const cryptoCreating = ref(false)
const cryptoError = ref('')
const deposits = ref<CryptoDeposit[]>([])
const depositsPage = ref(1)
const depositsPages = ref(1)
const depositsTotal = ref(0)
const depositsFailed = ref(false)
/** At least one deposits read answered: before that the list is not known (skeleton, never "no deposits"). */
const depositsRead = ref(false)

const cryptoEnabled = computed(() => !!cryptoConfig.value?.enabled && cryptoConfig.value.networks.length > 0)
const cryptoNet = computed(() => cryptoConfig.value?.networks.find((n) => n.network === cryptoNetwork.value) ?? null)
/** The network offers exactly one coin and it is USDT: the coin row would only repeat the title. */
const onlyUsdt = computed(() => cryptoNet.value?.assets.length === 1 && cryptoNet.value.assets[0].symbol === 'USDT')
const cryptoAmountValue = computed(() => {
  const c = cryptoConfig.value
  return c ? normaliseAmount(cryptoAmount.value, c.min_amount, c.max_amount) : null
})
const cryptoQuick = computed(() => {
  const c = cryptoConfig.value
  return c ? ['10', '50', '100', '200'].filter((v) => normaliseAmount(v, c.min_amount, c.max_amount) !== null) : []
})
/**
 * Native payment block: shown once its config answered with something to offer (or failed). No placeholder while
 * it loads: on a site without it (ccyou.dev) a skeleton that then vanishes moved the USDT form. With nothing to offer it
 * says "no online payment" only once the stablecoin config answered "off"; while that is pending or failed the
 * stablecoin section speaks instead.
 */
const showNativePay = computed(
  () =>
    loadingPay.value
      ? payAnswered.value
      : payLoadFailed.value || !!config.value?.enabled || !!externalUrl.value || (cryptoState.value === 'ok' && !cryptoEnabled.value)
)
/** The stablecoin section: the form when offered, else a skeleton / failed line while that is not known. */
const showCrypto = computed(() => cryptoState.value !== 'ok' || cryptoEnabled.value)

watch(cryptoNet, (n) => {
  if (!n?.assets.some((a) => a.symbol === cryptoAsset.value)) cryptoAsset.value = n?.assets[0]?.symbol ?? ''
})

function depositTag(s: CryptoDepositStatus): string {
  if (s === 'credited') return 'tag-ok'
  if (s === 'confirming' || s === 'held') return 'tag-warn'
  return 'tag-off'
}

function networkLabel(network: string): string {
  return cryptoConfig.value?.networks.find((n) => n.network === network)?.label || network
}

function depositTxUrl(d: CryptoDeposit): string {
  const n = cryptoConfig.value?.networks.find((x) => x.network === d.network)
  return explorerUrl(n?.explorer_tx_url, 'tx', d.tx_hash)
}

function shortHash(hash: string): string {
  return hash.length > 16 ? `${hash.slice(0, 8)}…${hash.slice(-6)}` : hash
}

let cryptoSeq = 0
async function loadCrypto(): Promise<void> {
  const seq = ++cryptoSeq
  cryptoState.value = 'loading'
  try {
    const c = await cryptoPayApi.config()
    if (seq !== cryptoSeq) return
    cryptoConfig.value = c
    cryptoNetwork.value = c.networks?.[0]?.network ?? ''
    if (normaliseAmount(cryptoAmount.value, c.min_amount, c.max_amount) === null) cryptoAmount.value = c.min_amount
    cryptoState.value = 'ok'
  } catch {
    if (seq !== cryptoSeq) return
    // Unknown is not "not offered": the section stays, with the failure and a retry.
    cryptoConfig.value = null
    cryptoState.value = 'failed'
  }
}

/** Only the latest deposits request may write the list (pagination clicks can overlap). */
let depositsSeq = 0

async function loadDeposits(p = depositsPage.value): Promise<void> {
  const seq = ++depositsSeq
  try {
    const res = await cryptoPayApi.deposits(p, 10)
    if (seq !== depositsSeq) return
    deposits.value = res.items
    depositsPage.value = res.page || p
    depositsPages.value = pageCount(res)
    depositsTotal.value = res.total || 0
    depositsFailed.value = false
    depositsRead.value = true
  } catch {
    if (seq !== depositsSeq) return
    // Unknown is not "none": show the failure with a retry instead of an empty list.
    depositsFailed.value = true
  }
}

async function createCryptoOrder(): Promise<void> {
  cryptoAmountTouched.value = true
  const amountValue = cryptoAmountValue.value
  if (!cryptoEnabled.value || !cryptoNet.value || !cryptoAsset.value || !amountValue || cryptoCreating.value) return
  cryptoCreating.value = true
  cryptoError.value = ''
  cryptoUnknown.value = null
  const network = cryptoNet.value.network
  const asset = cryptoAsset.value
  const startedAt = serverNow()
  let o
  try {
    o = await cryptoPayApi.createOrder({ network, asset, amount: amountValue })
  } catch (e) {
    if (isOutcomeUnknown(e)) {
      // No definite answer (a reason on a 5xx included): the order may exist. Look for it before saying anything.
      cryptoUnknown.value = { network, asset, amount: amountValue, startedAt, state: 'checking', candidates: [] }
      await recheckCryptoOrder()
    } else {
      const reason = cryptoOrderError(e)
      cryptoError.value = reason ? t(`crypto.${reason}`) : errorMessage(e, t('crypto.orderFailed'))
    }
    cryptoCreating.value = false
    return
  }
  // The order exists from here on; a failed navigation is not a failed order.
  try {
    await router.push({ name: 'crypto-checkout', params: { id: String(o.id) } })
  } finally {
    cryptoCreating.value = false
  }
}

/**
 * An order creation that got no definite answer. The pending orders for that network / asset created around the
 * attempt (server clock, 2 min slack) are listed with amount and time, so the user can tell whether one is this
 * order; one with another amount is marked "may not be this one". 重新核对 reads the orders again (the order may
 * commit after the first read). Only the latest check may write.
 */
interface CryptoUnknown {
  network: string
  asset: string
  amount: string
  startedAt: number
  state: 'checking' | 'none' | 'found' | 'unread'
  candidates: Array<{ id: number; amount: string; created_at: string; sameAmount: boolean }>
}
const cryptoUnknown = ref<CryptoUnknown | null>(null)
let cryptoCheckSeq = 0
async function recheckCryptoOrder(): Promise<void> {
  const u = cryptoUnknown.value
  if (!u) return
  const seq = ++cryptoCheckSeq
  cryptoUnknown.value = { ...u, state: 'checking' }
  try {
    const res = await cryptoPayApi.myOrders(1, 10)
    if (seq !== cryptoCheckSeq || !cryptoUnknown.value) return
    const candidates = (res.items ?? [])
      .filter((x) => x.status === 'pending' && x.network === u.network && x.asset === u.asset && Date.parse(x.created_at) >= u.startedAt - 120_000)
      .map((x) => ({ id: x.id, amount: x.amount, created_at: x.created_at, sameAmount: compareDecimal(x.amount, u.amount) === 0 }))
      .sort((a, b) => Number(b.sameAmount) - Number(a.sameAmount))
    cryptoUnknown.value = { ...u, state: candidates.length ? 'found' : 'none', candidates }
  } catch {
    if (seq === cryptoCheckSeq && cryptoUnknown.value) cryptoUnknown.value = { ...u, state: 'unread', candidates: [] }
  }
}

/* ---------- Buy a redeem code (independent of the payment switches) ---------- */
const PURCHASE_PAGE_SIZE = 10
const purchaseConfig = ref<RedeemPurchaseConfig | null>(null)
const purchases = ref<RedeemPurchase[]>([])
const purchasesPage = ref(1)
const purchasesPages = ref(1)
const purchasesTotal = ref(0)
const purchasesFailed = ref(false)
const purchaseAmount = ref('10')
const purchasing = ref(false)
const purchaseError = ref('')
/** The code just bought; shown once in full with a copy button. */
const bought = ref<RedeemPurchase | null>(null)
const toRevoke = ref<RedeemPurchase | null>(null)
const revoking = ref(false)
/**
 * One request id per purchase intent (amount). A retry, a double click or a
 * lost response reuses it, so the server charges at most once; it is
 * replaced only after a success or when the amount changes.
 */
const intent = ref<{ id: string; amount: string } | null>(null)
const confirmOpen = ref(false)
/**
 * The last attempt got no answer (network / timeout / 5xx): it may have been
 * charged. Retrying sends the same request id, so it is answered with the
 * original purchase instead of a second charge; it skips the client-side
 * blockers, which a charged attempt itself may have tripped (balance, caps).
 */
const outcomeUnknown = ref(false)

/** Shown when buying is on, or there is history (or we could not tell). */
const showPurchase = computed(
  () => purchasesFailed.value || !!purchaseConfig.value?.enabled || purchasesTotal.value > 0 || (outcomeUnknown.value && !!intent.value)
)
/** As typed: at most two decimals ("10.500" is refused, like the server does). */
const PURCHASE_AMOUNT_RE = /^\d+(\.\d{1,2})?$/
const purchaseAmountValue = computed(() => {
  const c = purchaseConfig.value
  const raw = purchaseAmount.value.trim()
  if (!c || !PURCHASE_AMOUNT_RE.test(raw)) return null
  return normaliseAmount(raw, String(c.min_amount), String(c.max_amount))
})
const purchaseQuick = computed(() => {
  const c = purchaseConfig.value
  return c ? ['10', '50', '100'].filter((v) => normaliseAmount(v, String(c.min_amount), String(c.max_amount)) !== null) : []
})
/** The purchase form is folded until opened; it opens by itself when a result or an unknown outcome needs it. */
const purchaseOpen = ref(false)
const purchaseErrorEl = ref<HTMLElement | null>(null)
/**
 * The visitor chose an amount (typed, picked or tried to buy). Before that the prefilled amount is not their
 * choice, so "余额不足" is not shown for it (it would greet every new user with an empty balance).
 */
const purchaseTouched = ref(false)
const purchaseAmountBlurred = ref(false)
function pickPurchaseAmount(q: string): void {
  purchaseAmount.value = q
  purchaseTouched.value = true
  purchaseAmountBlurred.value = true
}
/** Why the button is off; the server re-checks everything under the account lock. */
const purchaseBlocker = computed(() => {
  // The last purchase got no answer: settle it (same request id) before a new one replaces that id.
  if (outcomeUnknown.value && intent.value) return t('purchase.pendingUnknown')
  const c = purchaseConfig.value
  const v = purchaseAmountValue.value
  if (!c || !v) return ''
  if (c.remaining_count_24h <= 0) return t('purchase.noCount')
  if (compareDecimal(v, c.remaining_amount_24h.toFixed(2)) > 0) return t('purchase.overRemaining')
  const balance = auth.user?.balance
  if (purchaseTouched.value && balance != null && Number(v) - balance > 1e-9) return t('purchase.err_balance')
  return ''
})
const balanceAfter = computed(() => {
  const balance = auth.user?.balance
  return balance == null || !intent.value ? null : balance - Number(intent.value.amount)
})

/** A replayed purchase may already be revoked or redeemed: say so instead of handing out the code. */
function boughtStateText(p: RedeemPurchase): string {
  if (p.status === 'revoked') return t('purchase.doneRevoked')
  if (p.status === 'used') return t('purchase.doneUsed')
  return t('purchase.unknownHint')
}

function purchaseTag(p: RedeemPurchase): string {
  if (p.status === 'unused') return 'tag-ok'
  if (p.status === 'unknown') return 'tag-warn'
  return 'tag-off'
}

/**
 * Refusals the server returns only after looking up the request_id and finding no purchase for it
 * (RedeemPurchaseService.purchaseOnce: replay → switch → range → 24 h window → balance), so nothing was
 * written for this request.
 */
const PURCHASE_NOTHING_WRITTEN = [
  'REDEEM_PURCHASE_DISABLED',
  'REDEEM_PURCHASE_AMOUNT_BELOW_MIN',
  'REDEEM_PURCHASE_AMOUNT_ABOVE_MAX',
  'REDEEM_PURCHASE_WINDOW_COUNT_LIMIT',
  'REDEEM_PURCHASE_WINDOW_AMOUNT_LIMIT',
  'INSUFFICIENT_BALANCE'
]

function purchaseErrorText(e: unknown, fallback: string): string {
  const c = purchaseConfig.value
  switch ((e as Partial<ApiError>)?.reason) {
    case 'REDEEM_PURCHASE_DISABLED':
      return t('purchase.err_disabled')
    case 'REDEEM_PURCHASE_INVALID_AMOUNT':
      return t('purchase.err_amount')
    case 'REDEEM_PURCHASE_AMOUNT_BELOW_MIN':
    case 'REDEEM_PURCHASE_AMOUNT_ABOVE_MAX':
      return t('purchase.err_range', { min: money(c?.min_amount), max: money(c?.max_amount) })
    case 'REDEEM_PURCHASE_WINDOW_AMOUNT_LIMIT':
      return rateLimitText(e, t('purchase.err_windowAmountCause'), t('purchase.err_windowAmount'))
    case 'REDEEM_PURCHASE_WINDOW_COUNT_LIMIT':
      return rateLimitText(e, t('purchase.err_windowCountCause'), t('purchase.err_windowCount'))
    case 'INSUFFICIENT_BALANCE':
      return t('purchase.err_balance')
    case 'REDEEM_PURCHASE_REQUEST_CONFLICT':
      return t('purchase.err_conflict')
    case 'REDEEM_PURCHASE_CODE_USED':
      return t('purchase.err_used')
    case 'REDEEM_PURCHASE_NOT_FOUND':
      return t('purchase.err_notFound')
    case 'USER_NOT_ACTIVE':
      return t('purchase.err_inactive')
    default:
      return errorMessage(e, fallback)
  }
}

/**
 * The "just bought" block takes the listed state of its purchase. Used and revoked are final: a list that still
 * says unused (read before the change) never turns them back into a code to copy.
 */
function reconcileBought(items: RedeemPurchase[]): boolean {
  const b = bought.value
  if (!b) return false
  const listed = items.find((x) => x.id === b.id)
  if (!listed) return false
  // Any listed state (unknown included) replaces a non-final one; only a read issued after the last write gets
  // here (purchasesSeq), so it is never older than what the block shows.
  if (b.status !== 'used' && b.status !== 'revoked' && listed.status !== b.status) bought.value = listed
  return true
}

/**
 * A redeem or revoke of the just-bought code ended without a definite answer: the block offers no code, copy or
 * revoke ("结果未确认") until a purchase-list read issued after that write finds the purchase; if that read
 * fails (or does not find it) the block stays paused with 重试.
 */
const pause = ref<{ id: number; state: 'checking' | 'failed' } | null>(null)
/** The pause is keyed by purchase id, not by the block: hiding the block (or showing it again) does not lift it. */
const boughtPause = computed(() => (pause.value && bought.value?.id === pause.value.id ? pause.value.state : null))
function isPaused(id: number | undefined): boolean {
  return !!pause.value && pause.value.id === id
}
function pauseBought(id: number): void {
  pause.value = { id, state: 'checking' }
  // Reads already in flight were issued before the write: none of them may settle the pause.
  purchasesSeq++
}
function settleBoughtPause(found: boolean): void {
  if (pause.value) pause.value = found ? null : { ...pause.value, state: 'failed' }
}
function hideBought(): void {
  bought.value = null
}
function retryBoughtCheck(): void {
  if (pause.value) pause.value = { ...pause.value, state: 'checking' }
  void loadPurchases()
}

/** Only the latest list request may write (pagination clicks can overlap). */
let purchasesSeq = 0
let purchaseAmountPicked = false

async function loadPurchases(p = purchasesPage.value): Promise<void> {
  const seq = ++purchasesSeq
  try {
    const res = await redeemPurchaseApi.overview(p, PURCHASE_PAGE_SIZE)
    if (seq !== purchasesSeq) return
    purchaseConfig.value = res.config
    purchases.value = res.items ?? []
    purchasesPage.value = res.pagination?.page || p
    purchasesPages.value = res.pagination?.pages || 1
    purchasesTotal.value = res.pagination?.total || 0
    purchasesFailed.value = false
    // The "just bought" block follows the list: once its code shows revoked / used there (or a lost answer turned
    // out unused), it says so instead of offering the code as fresh.
    reconcileBought(purchases.value)
    // The purchase to follow: the paused one (even with the block hidden), else a non-final block.
    const b = bought.value
    const id = pause.value?.id ?? (b && b.status !== 'used' && b.status !== 'revoked' ? b.id : null)
    const found = id !== null && purchases.value.some((x) => x.id === id)
    // Not on this page (the list was paged on): look it up on page 1, where the newest purchase is listed. That
    // read counts only while it is still the latest list read and the same purchase is still followed.
    if (id !== null && !found && (res.pagination?.page || p) !== 1) {
      const current = () => seq === purchasesSeq && (pause.value?.id ?? bought.value?.id) === id
      redeemPurchaseApi
        .overview(1, PURCHASE_PAGE_SIZE)
        .then((first) => {
          if (!current()) return
          reconcileBought(first.items ?? [])
          settleBoughtPause((first.items ?? []).some((x) => x.id === id))
        })
        .catch(() => {
          if (current()) settleBoughtPause(false)
        })
    } else {
      settleBoughtPause(found)
    }
    if (!purchaseAmountPicked && res.config.enabled) {
      purchaseAmountPicked = true
      if (!purchaseAmountValue.value) purchaseAmount.value = String(res.config.min_amount)
    }
  } catch {
    if (seq !== purchasesSeq) return
    // Unknown is not "none": show the failure with a retry instead of hiding the section.
    purchasesFailed.value = true
    settleBoughtPause(false)
  }
}

function openPurchaseConfirm(): void {
  purchaseTouched.value = true
  purchaseAmountBlurred.value = true
  const v = purchaseAmountValue.value
  if (!v || purchasing.value || purchaseBlocker.value) return
  // Never replace the request id of a purchase whose outcome is unknown (purchaseBlocker says so too).
  if (outcomeUnknown.value && intent.value) return
  if (!intent.value || intent.value.amount !== v) {
    intent.value = { id: newRequestId(), amount: v }
    outcomeUnknown.value = false
  }
  purchaseError.value = ''
  confirmOpen.value = true
}

async function confirmPurchase(): Promise<void> {
  const current = intent.value
  if (!current || purchasing.value) return
  const wasUnknown = outcomeUnknown.value
  purchasing.value = true
  try {
    const res = await redeemPurchaseApi.purchase(current.amount, current.id)
    // Charged (or the original purchase came back): the next purchase is a new intent.
    intent.value = null
    outcomeUnknown.value = false
    bought.value = res
  } catch (e) {
    if (isOutcomeUnknown(e)) {
      outcomeUnknown.value = true
      purchaseError.value = ''
    } else {
      // A refusal of a retry clears the earlier unknown only when the server checked this request_id first and
      // found nothing (the refusals after its replay step); a 429, an untagged 409, a malformed request do not.
      const status = (e as Partial<ApiError> | undefined)?.status
      // Any 429 only says this attempt was limited (even with a window reason): the original stays unknown.
      if (outcomeUnknown.value && (status === 429 || !PURCHASE_NOTHING_WRITTEN.includes(errorReason(e)))) outcomeUnknown.value = true
      else outcomeUnknown.value = false
      purchaseError.value = purchaseErrorText(e, t('purchase.failed'))
    }
    // Only a definite conflict on a first attempt drops the request id; an unanswered attempt keeps it for the
    // same-id retry, and a conflict on that retry keeps it too (the original is still unknown: no new id).
    if (isRejected(e) && (e as Partial<ApiError>)?.reason === 'REDEEM_PURCHASE_REQUEST_CONFLICT' && !wasUnknown) intent.value = null
  } finally {
    confirmOpen.value = false
    purchasing.value = false
  }
  // A definite answer to a retry sent from outside the folded form (重试确认) lands in the form: unfold it and move
  // focus to the message, so it is not said into a hidden area.
  if (purchaseError.value) {
    purchaseOpen.value = true
    nextTick(() => purchaseErrorEl.value?.focus())
  }
  // Refresh balance, remaining limits, the list and the debit line (also after a failure:
  // a lost response may still have been charged, and the list shows it).
  await Promise.allSettled([auth.refreshUser(), loadPurchases(1), loadHistory()])
}

async function confirmRevoke(): Promise<void> {
  const p = toRevoke.value
  if (!p || revoking.value) return
  // The dialog may have been opened before a redeem / revoke of this code became unconfirmed: refuse at submit.
  if (isPaused(p.id)) {
    app.notify('info', t('purchase.boughtUnsure'))
    toRevoke.value = null
    return
  }
  revoking.value = true
  try {
    await redeemPurchaseApi.revoke(p.id)
    app.notify('ok', t('purchase.revoked', { amount: money(p.amount) }))
    if (bought.value?.id === p.id) bought.value = null
    if (isPaused(p.id)) pause.value = null
  } catch (e) {
    app.notify('error', isRejected(e) ? purchaseErrorText(e, t('purchase.revokeFailed')) : t('purchase.revokeUnknown'))
    if (!isRejected(e) && bought.value?.id === p.id) pauseBought(p.id)
  } finally {
    toRevoke.value = null
    revoking.value = false
  }
  await Promise.allSettled([auth.refreshUser(), loadPurchases(), loadHistory()])
}

onMounted(() => {
  loadHistory()
  loadSubs()
  loadPayment()
  loadCrypto()
  loadDeposits(1)
  loadPurchases(1)
})
onUnmounted(() => {
  unmounted = true
  stopPoll()
})
</script>

<template>
  <section aria-labelledby="billing-title">
    <h1 id="billing-title" class="text-lg font-semibold tracking-tight">{{ t('billing.title') }}</h1>

    <div class="rule-double mt-5 flex flex-wrap items-end justify-between gap-6 pb-5">
      <!-- A very large balance wraps at 320 px instead of widening the page (never truncated: it is money). -->
      <div class="min-w-0 max-w-full">
        <div class="label">{{ t('overview.balance') }}</div>
        <div class="num mt-1 text-figure font-semibold leading-none tracking-tight wrap-anywhere" data-testid="billing-balance">{{ money(auth.user?.balance) }}</div>
      </div>
      <Transition name="fade">
        <div v-if="credited" class="flex items-center gap-4" role="status">
          <SealStamp :text="t('billing.seal')" :sub="dateOnly(credited.at, intlLocale())" />
          <p class="max-w-[16rem] text-sm">{{ credited.text }}</p>
        </div>
      </Transition>
    </div>

    <div class="mt-8 grid gap-12 lg:grid-cols-[minmax(0,1fr)_minmax(0,1fr)]">
      <!-- Top-up first, USDT before any other method: most visitors open this page to add balance.
           (min-w-0: a grid item never grows past its column) -->
      <div class="min-w-0" data-testid="billing-topup">
        <!-- Stablecoin -->
        <section v-if="showCrypto" class="mt-12 first:mt-0" aria-labelledby="crypto-title" data-testid="crypto-topup" :data-state="cryptoState">
          <h2 id="crypto-title" class="text-md font-semibold">{{ t('crypto.title') }}</h2>
          <!-- About the form's height (lead, networks, amount, quick amounts, button), so nothing below jumps when it arrives. -->
          <div v-if="cryptoState === 'loading'" class="mt-4 h-[18.3rem] space-y-3" data-testid="crypto-loading">
            <div class="skeleton h-4 w-2/3" /><div class="skeleton h-11" /><div class="skeleton h-10" /><div class="skeleton h-8 w-1/2" /><div class="skeleton h-10" />
          </div>
          <p v-else-if="cryptoState === 'failed' || !cryptoConfig" class="mt-3 text-sm text-seal" role="alert" data-testid="crypto-config-error">
            {{ t('crypto.configFailed') }} <button type="button" class="btn btn-quiet btn-sm" @click="loadCrypto">{{ t('common.retry') }}</button>
          </p>
          <template v-else>
            <p class="mt-1 text-sm text-ink-2">{{ t('crypto.lead') }}</p>
            <form class="mt-4" novalidate @submit.prevent="createCryptoOrder">
              <span class="label">{{ t('crypto.network') }}</span>
              <div role="group" class="mt-1 flex flex-wrap gap-0.5 rounded border border-field-line p-0.5" :aria-label="t('crypto.network')">
                <button
                  v-for="n in cryptoConfig.networks"
                  :key="n.network"
                  type="button"
                  class="touch-target flex min-h-8 min-w-[6.5rem] flex-1 flex-col items-center justify-center rounded-[3px] px-2 py-1 text-sm leading-tight transition-colors duration-150"
                  :class="cryptoNetwork === n.network ? 'bg-blue text-on-blue' : 'text-ink-2 hover:text-ink'"
                  :aria-pressed="cryptoNetwork === n.network"
                  :data-testid="`crypto-network-${n.network}`"
                  @click="cryptoNetwork = n.network"
                >
                  <span>{{ n.label || n.network }}</span>
                  <!-- How long until it is credited, from the same figure as the order page's note. -->
                  <span v-if="n.finality_hint_minutes > 0" class="text-2xs opacity-80" data-testid="crypto-network-eta">{{ t('crypto.eta', { n: n.finality_hint_minutes }) }}</span>
                </button>
              </div>

              <!-- Skipped only when the one coin is USDT (the title already says so); any other single coin is named. -->
              <template v-if="!onlyUsdt">
                <span class="label mt-4 block">{{ t('crypto.asset') }}</span>
                <div role="group" class="mt-1 flex rounded border border-field-line p-0.5" :aria-label="t('crypto.asset')" data-testid="crypto-assets">
                  <button
                    v-for="a in cryptoNet?.assets ?? []"
                    :key="a.symbol"
                    type="button"
                    class="touch-target h-8 flex-1 rounded-[3px] text-sm transition-colors duration-150"
                    :class="cryptoAsset === a.symbol ? 'bg-blue text-on-blue' : 'text-ink-2 hover:text-ink'"
                    :aria-pressed="cryptoAsset === a.symbol"
                    @click="cryptoAsset = a.symbol"
                  >
                    {{ a.symbol }}
                  </button>
                </div>
              </template>

              <label class="mt-4 block">
                <span class="label">{{ t('crypto.amount') }}</span>
                <input
                  v-model.trim="cryptoAmount"
                  class="field num mt-1"
                  type="text"
                  inputmode="decimal"
                  autocomplete="off"
                  :aria-invalid="cryptoAmountTouched && !cryptoAmountValue ? 'true' : undefined"
                  :aria-describedby="cryptoAmountTouched && !cryptoAmountValue ? 'crypto-amount-hint' : undefined"
                  data-testid="crypto-amount-input"
                  @blur="cryptoAmountTouched = true"
                />
              </label>
              <span
                id="crypto-amount-hint"
                class="mt-1 block text-xs"
                :class="cryptoAmountTouched && !cryptoAmountValue ? 'text-seal' : 'text-ink-3'"
                data-testid="crypto-amount-hint"
              >{{ t('crypto.amountRange', { min: `$${cryptoConfig.min_amount}`, max: `$${cryptoConfig.max_amount}` }) }}</span>
              <div v-if="cryptoQuick.length" class="mt-2 flex flex-wrap gap-2">
                <button
                  v-for="q in cryptoQuick"
                  :key="q"
                  type="button"
                  class="btn btn-sm num"
                  :class="cryptoAmountValue === q ? 'btn-primary' : 'btn-line'"
                  @click="cryptoAmount = q; cryptoAmountTouched = true"
                >
                  ${{ q }}
                </button>
              </div>

              <button
                type="submit"
                class="btn btn-primary mt-5 h-10 w-full"
                :disabled="cryptoCreating || !cryptoAmountValue || !cryptoAsset"
                data-testid="crypto-submit"
              >
                {{ cryptoCreating ? t('crypto.creating') : t('crypto.submit') }}
              </button>
              <p v-if="cryptoError" class="mt-2 text-sm text-seal" role="alert">{{ cryptoError }}<CommunityLink v-if="needsAdmin(cryptoError)" kind="admin" /></p>
              <div v-if="cryptoUnknown" class="mt-2 text-sm text-warn" role="status" data-testid="crypto-unknown">
                <p data-testid="crypto-unknown-text">
                  {{
                    cryptoUnknown.state === 'found'
                      ? t('crypto.orderFoundIntro')
                      : cryptoUnknown.state === 'unread'
                        ? t('crypto.orderUnknownUnread')
                        : cryptoUnknown.state === 'none'
                          ? t('crypto.orderUnknown')
                          : t('crypto.orderChecking')
                  }}
                </p>
                <ul v-if="cryptoUnknown.candidates.length" class="mt-1 space-y-1">
                  <li v-for="c in cryptoUnknown.candidates" :key="c.id" :data-testid="`crypto-candidate-${c.id}`">
                    <span class="num">{{ t('crypto.orderLine', { id: c.id, amount: c.amount, asset: cryptoUnknown.asset, time: dateTime(c.created_at, intlLocale()) }) }}</span>
                    <span v-if="!c.sameAmount" class="text-ink-2" data-testid="crypto-candidate-other"> · {{ t('crypto.maybeNotThis') }}</span>
                    · <RouterLink :to="{ name: 'crypto-checkout', params: { id: String(c.id) } }">{{ t('crypto.openOrder') }}</RouterLink>
                  </li>
                </ul>
                <button type="button" class="btn btn-line btn-sm mt-2" :disabled="cryptoUnknown.state === 'checking'" data-testid="crypto-recheck" @click="recheckCryptoOrder">
                  {{ t('crypto.recheck') }}
                </button>
              </div>
            </form>
          </template>
        </section>

        <!-- Pay -->
        <section v-if="showNativePay" class="mt-12 first:mt-0" aria-labelledby="pay-title">
          <h2 id="pay-title" class="text-md font-semibold">{{ t('billing.payTitle') }}</h2>
          <p v-if="returnMissing" class="mt-3 rounded border border-warn/40 bg-warn-wash px-3 py-2 text-sm text-warn wrap-anywhere" role="status">
            {{ t('billing.returnMissing', { no: returnMissing }) }}
          </p>
          <p v-if="returnFailed" class="mt-3 text-sm text-seal wrap-anywhere" role="alert" data-testid="return-failed">
            {{ t('billing.returnFailed', { no: returnFailed }) }}
            <button type="button" class="btn btn-quiet btn-sm" @click="lookUpReturn(returnFailed)">{{ t('common.retry') }}</button>
          </p>

          <div v-if="loadingPay" class="mt-4 space-y-3"><div class="skeleton h-10" /><div class="skeleton h-10" /></div>

          <p v-else-if="payLoadFailed" class="mt-3 text-sm text-seal" role="alert">
            {{ t('common.loadFailed') }} <button type="button" class="btn btn-quiet btn-sm" @click="loadPayment">{{ t('common.retry') }}</button>
          </p>

          <template v-else-if="config?.enabled">
            <div role="group" class="mt-4 flex rounded border border-field-line p-0.5" :aria-label="t('billing.payTitle')">
              <button
                type="button"
                class="touch-target h-8 flex-1 rounded-[3px] text-sm transition-colors duration-150"
                :class="mode === 'balance' ? 'bg-blue text-on-blue' : 'text-ink-2 hover:text-ink'"
                :aria-pressed="mode === 'balance'"
                @click="mode = 'balance'"
              >
                {{ t('billing.modeBalance') }}
              </button>
              <button
                type="button"
                class="touch-target h-8 flex-1 rounded-[3px] text-sm transition-colors duration-150 disabled:opacity-40"
                :class="mode === 'subscription' ? 'bg-blue text-on-blue' : 'text-ink-2 hover:text-ink'"
                :aria-pressed="mode === 'subscription'"
                :disabled="!plans.length"
                @click="mode = 'subscription'"
              >
                {{ t('billing.modePlan') }}
              </button>
            </div>

            <div v-if="mode === 'balance'" class="mt-4">
              <label class="block">
                <span class="label">{{ t('billing.amount') }}</span>
                <input
                  v-model.number="amount"
                  class="field num mt-1"
                  type="number"
                  inputmode="decimal"
                  :min="config.min_amount"
                  :max="config.max_amount"
                  step="0.01"
                  :aria-invalid="!amountOk ? 'true' : undefined"
                />
              </label>
              <span class="mt-1 block text-xs text-ink-3">{{ t('billing.amountRange', { min: money(config.min_amount, 0), max: money(config.max_amount, 0) }) }}</span>
              <div v-if="quick.length" class="mt-2 flex flex-wrap gap-2">
                <button
                  v-for="q in quick"
                  :key="q"
                  type="button"
                  class="btn btn-sm num"
                  :class="amount === q ? 'btn-primary' : 'btn-line'"
                  @click="amount = q"
                >
                  {{ money(q, 0) }}
                </button>
              </div>
            </div>

            <ul v-else class="mt-4 border-t border-rule-strong" role="radiogroup" :aria-label="t('billing.modePlan')">
              <li v-for="p in plans" :key="p.id" class="border-b border-rule-soft">
                <label class="flex cursor-pointer items-start gap-3 py-3">
                  <input v-model="planId" type="radio" name="plan" :value="p.id" class="mt-1 accent-[var(--blue)]" />
                  <span class="min-w-0 flex-1">
                    <span class="flex flex-wrap items-baseline justify-between gap-x-3">
                      <span class="min-w-0 font-medium wrap-anywhere">{{ p.name }}</span>
                      <span class="num min-w-0 wrap-anywhere">
                        <s v-if="p.original_price && p.original_price > p.price" class="mr-1.5 text-xs text-ink-3">{{ currency(p.original_price, p.currency, intlLocale()) }}</s>
                        {{ currency(p.price, p.currency, intlLocale()) }}
                      </span>
                    </span>
                    <span class="mt-0.5 block text-xs text-ink-3 wrap-anywhere">{{ validity(p) }}<template v-if="p.description"> · {{ p.description }}</template></span>
                  </span>
                </label>
              </li>
            </ul>

            <label class="mt-4 block">
              <span class="label">{{ t('billing.method') }}</span>
              <select v-model="methodId" class="field mt-1" :disabled="!usableMethods.length">
                <option v-for="m in usableMethods" :key="m.id" :value="m.id">{{ methodLabel(m.type) }} · {{ m.currency }}</option>
              </select>
            </label>
            <p v-if="!usableMethods.length" class="mt-1 text-xs text-seal">{{ t('billing.noMethod') }}</p>

            <div class="mt-5 flex items-baseline justify-between border-t border-rule-strong pt-3">
              <span class="text-sm text-ink-2">
                {{ t('billing.payable') }}
                <span v-if="mode === 'balance' && config.recharge_fee_rate" class="text-xs text-ink-3">· {{ t('billing.fee', { rate: config.recharge_fee_rate }) }}</span>
              </span>
              <span class="num text-lg font-semibold">{{ payTotal }}</span>
            </div>
            <button
              type="button"
              class="btn btn-primary mt-4 h-10 w-full"
              :disabled="paying || !method || (mode === 'balance' ? !amountOk : !plan)"
              @click="pay"
            >
              {{ paying ? t('billing.creatingOrder') : t('billing.pay') }}
            </button>

            <!-- Active order -->
            <div v-if="order" class="mt-6 border border-rule p-4">
              <div class="flex items-baseline justify-between gap-3 text-sm">
                <span class="min-w-0 text-ink-2 wrap-anywhere">{{ t('billing.order') }} <span class="num font-mono text-xs">{{ order.out_trade_no || `#${order.id}` }}</span></span>
                <span class="tag" :class="statusTag(order.status)">{{ t(`billing.status_${order.status}`) }}</span>
              </div>
              <div v-if="orderLive" class="mt-4 flex flex-col items-center gap-3 text-center">
                <img v-if="qr" :src="qr" alt="" width="200" height="200" class="rounded border border-rule bg-white p-2" />
                <p class="text-sm text-ink-2">{{ t('billing.scan') }}</p>
                <div class="flex gap-2">
                  <a v-if="safePayUrl" :href="safePayUrl" target="_blank" rel="noopener noreferrer" class="btn btn-line no-underline">{{ t('billing.openPay') }}</a>
                  <button v-if="order.status === 'PENDING'" type="button" class="btn btn-quiet" @click="cancelOrder">{{ t('billing.cancelOrder') }}</button>
                </div>
              </div>
              <p v-else-if="order.status === 'FAILED'" class="mt-3 text-sm text-seal">{{ t('billing.fulfilFailed') }}<CommunityLink kind="admin" /></p>
            </div>
          </template>

          <div v-else-if="externalUrl" class="mt-4">
            <p class="text-sm text-ink-2">{{ t('billing.external') }}</p>
            <a :href="externalUrl" target="_blank" rel="noopener noreferrer" class="btn btn-primary mt-3 no-underline">{{ t('billing.openExternal') }}</a>
          </div>
          <p v-else class="mt-3 text-sm text-ink-2">{{ t('billing.payOff') }}</p>
        </section>
        <p v-if="app.communityUrl" class="mt-5 text-xs text-ink-3"><CommunityLink kind="topup" /></p>
      </div>

      <div class="min-w-0">
        <!-- Redeem -->
        <section aria-labelledby="redeem-title" data-testid="billing-redeem">
        <h2 id="redeem-title" class="text-md font-semibold">{{ t('billing.redeemTitle') }}</h2>
        <form class="mt-4 flex min-w-0 gap-2" novalidate @submit.prevent="redeem">
          <label class="sr-only" for="redeem-code">{{ t('billing.redeemCode') }}</label>
          <input
            id="redeem-code"
            v-model="code"
            class="field font-mono"
            autocomplete="off"
            spellcheck="false"
            :placeholder="t('billing.redeemPlaceholder')"
            :aria-invalid="redeemError ? 'true' : undefined"
          />
          <button type="submit" class="btn btn-primary h-10 shrink-0" :disabled="redeeming || !code.trim()">{{ t('billing.redeem') }}</button>
        </form>
        <p v-if="redeemError" class="mt-2 text-sm text-seal" role="alert">{{ redeemError }}</p>
        </section>

        <!-- Buy a redeem code -->
        <section v-if="showPurchase" class="mt-12" aria-labelledby="purchase-title" data-testid="redeem-purchase">
          <!-- A side task: folded behind its heading until asked for (results and unknown outcomes stay outside). -->
          <h2 id="purchase-title" class="text-md font-semibold">
            <button
              v-if="purchaseConfig?.enabled"
              type="button"
              class="touch-target -ml-1 inline-flex items-center gap-1.5 rounded px-1 text-left hover:text-blue"
              :aria-expanded="purchaseOpen"
              aria-controls="purchase-body"
              data-testid="purchase-toggle"
              @click="purchaseOpen = !purchaseOpen"
            >
              {{ t('purchase.title') }}
              <Icon name="chevronDown" :size="16" class="text-ink-3 transition-transform duration-150" :class="purchaseOpen && 'rotate-180'" />
            </button>
            <template v-else>{{ t('purchase.title') }}</template>
          </h2>

          <p v-if="!purchaseConfig" class="mt-3 text-sm text-seal" role="alert">
            {{ t('common.loadFailed') }} <button type="button" class="btn btn-quiet btn-sm" @click="loadPurchases()">{{ t('common.retry') }}</button>
          </p>
          <div v-else-if="purchaseConfig.enabled" v-show="purchaseOpen" id="purchase-body" data-testid="purchase-body">
            <p class="mt-1 text-sm text-ink-2">{{ t('purchase.lead') }}</p>
            <form class="mt-4" novalidate data-testid="purchase-form" @submit.prevent="openPurchaseConfirm">
              <label class="block">
                <span class="label">{{ t('purchase.amount') }}</span>
                <input
                  v-model.trim="purchaseAmount"
                  class="field num mt-1"
                  type="text"
                  inputmode="decimal"
                  autocomplete="off"
                  :aria-invalid="purchaseAmountBlurred && !purchaseAmountValue ? 'true' : undefined"
                  :aria-describedby="purchaseAmountBlurred && !purchaseAmountValue ? 'purchase-amount-error' : undefined"
                  data-testid="purchase-amount"
                  @input="purchaseTouched = true"
                  @blur="purchaseAmountBlurred = true"
                />
              </label>
              <p v-if="purchaseAmountBlurred && !purchaseAmountValue" id="purchase-amount-error" class="mt-1 text-xs text-seal" data-testid="purchase-amount-error">
                {{ PURCHASE_AMOUNT_RE.test(purchaseAmount.trim()) ? t('purchase.err_range', { min: money(purchaseConfig.min_amount), max: money(purchaseConfig.max_amount) }) : t('purchase.err_amount') }}
              </p>
              <span class="mt-1 block text-xs text-ink-3">
                {{ t('purchase.range', { min: money(purchaseConfig.min_amount), max: money(purchaseConfig.max_amount) }) }} ·
                <span data-testid="purchase-remaining">{{ t('purchase.remaining', { amount: money(purchaseConfig.remaining_amount_24h), count: purchaseConfig.remaining_count_24h }) }}</span>
              </span>
              <div v-if="purchaseQuick.length" class="mt-2 flex flex-wrap gap-2">
                <button
                  v-for="q in purchaseQuick"
                  :key="q"
                  type="button"
                  class="btn btn-sm num"
                  :class="purchaseAmountValue === q ? 'btn-primary' : 'btn-line'"
                  @click="pickPurchaseAmount(q)"
                >
                  ${{ q }}
                </button>
              </div>
              <p v-if="purchaseBlocker" class="mt-3 text-sm text-ink-2" role="status" data-testid="purchase-blocker">{{ purchaseBlocker }}</p>
              <button
                type="submit"
                class="btn btn-primary mt-5 h-10 w-full"
                :disabled="purchasing || !purchaseAmountValue || !!purchaseBlocker"
                data-testid="purchase-submit"
              >
                {{ purchasing ? t('purchase.buying') : t('purchase.buy') }}
              </button>
              <p v-if="purchaseError" ref="purchaseErrorEl" tabindex="-1" class="mt-2 text-sm text-seal focus:outline-none" role="alert" data-testid="purchase-error">{{ purchaseError }}<CommunityLink v-if="needsAdmin(purchaseError)" kind="admin" /></p>
            </form>
          </div>
          <p v-else class="mt-3 text-sm text-ink-2">{{ t('purchase.off') }}</p>

          <!-- Outside the form on purpose: still offered if buying was switched off meanwhile. -->
          <div v-if="outcomeUnknown && intent" class="mt-3" data-testid="purchase-unknown">
            <p class="text-sm text-seal" role="alert">{{ t('purchase.unknownOutcome') }}</p>
            <button type="button" class="btn btn-line btn-sm mt-2" :disabled="purchasing" data-testid="purchase-retry" @click="confirmPurchase">
              {{ t('purchase.retrySame', { amount: money(Number(intent.amount)) }) }}
            </button>
          </div>

          <!-- The purchase just made (or replayed): the code itself only while it is still unused -->
          <div v-if="bought" class="mt-6 border-t border-rule-strong pt-4" role="status" data-testid="purchase-done" :data-status="bought.status">
            <div class="flex items-baseline justify-between gap-3">
              <span class="flex items-center gap-2 text-sm font-medium">
                {{ bought.status === 'unused' && !boughtPause ? t('purchase.doneTitle') : t('purchase.doneOtherTitle') }}
                <span v-if="bought.status !== 'unused' && !boughtPause" class="tag" :class="purchaseTag(bought)">{{ t(`purchase.status_${bought.status}`) }}</span>
              </span>
              <span class="num text-lg font-semibold">{{ money(bought.amount) }}</span>
            </div>
            <p v-if="boughtPause" class="mt-2 text-sm text-warn" data-testid="purchase-done-paused">
              {{ t('purchase.boughtUnsure') }}
              <button v-if="boughtPause === 'failed'" type="button" class="btn btn-quiet btn-sm" @click="retryBoughtCheck">{{ t('common.retry') }}</button>
            </p>
            <template v-else-if="bought.status === 'unused'">
              <div class="mt-3 flex items-center gap-2 rounded bg-shell px-3 py-2">
                <code class="min-w-0 flex-1 break-all font-mono text-sm" data-testid="purchase-done-code">{{ bought.code }}</code>
                <CopyButton :value="bought.code" small />
              </div>
              <p class="mt-2 text-xs text-ink-3">{{ t('purchase.doneNote') }}</p>
            </template>
            <p v-else class="mt-2 text-sm" :class="bought.status === 'unknown' ? 'text-warn' : 'text-ink-2'" data-testid="purchase-done-state">
              {{ boughtStateText(bought) }}<CommunityLink v-if="needsAdmin(boughtStateText(bought))" kind="admin" />
            </p>
            <button type="button" class="btn btn-quiet btn-sm mt-1 -ml-2" @click="hideBought">{{ t('purchase.doneHide') }}</button>
          </div>
        </section>
      </div>
    </div>

    <!-- Balance history: redeemed codes, purchases and refunds, earnings and administrator changes -->
    <section class="mt-12" aria-labelledby="history-title" data-testid="history-section">
      <h2 id="history-title" class="text-md font-semibold">{{ t('billing.redeemHistory') }}</h2>
      <div v-if="historyState === 'loading'" class="mt-2 space-y-2" data-testid="redeem-history-loading"><div class="skeleton h-8" /><div class="skeleton h-8" /></div>
      <p v-else-if="historyState === 'failed'" class="mt-2 border-t border-rule-strong py-4 text-sm text-seal" role="alert" data-testid="redeem-history-error">
        {{ t('common.loadFailed') }} <button type="button" class="btn btn-quiet btn-sm" @click="loadHistory">{{ t('common.retry') }}</button>
      </p>
      <p v-else-if="!history.length" class="mt-2 border-t border-rule-strong py-4 text-sm text-ink-3" data-testid="redeem-history-empty">{{ t('billing.noRedeem') }}</p>
      <!-- The scroll container never widens the page (the form above stays in view at 320 px). `relative` makes it
           the containing block of absolutely positioned children (the sr-only header text), so they are clipped
           with the table instead of sticking out past the page edge. Below sm the time moves under the
           code, so the amount stays in view on a phone. -->
      <div v-else class="relative overflow-x-auto">
        <table class="ledger mt-2" data-testid="redeem-history">
          <thead>
            <tr>
              <th class="hidden sm:table-cell">{{ t('billing.when') }}</th>
              <!-- The hidden time column stays :first-child below sm, so drop the indent here. -->
              <th class="max-sm:!pl-0">{{ t('billing.code') }}</th>
              <th class="amount">{{ t('billing.value') }}</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="h in visibleHistory" :key="h.id">
              <td class="num hidden whitespace-nowrap text-ink-2 sm:table-cell">{{ dateTime(h.used_at || h.created_at, intlLocale()) }}</td>
              <td class="min-w-0 max-sm:!pl-0">
                <span v-if="historyRecordLabel(h)" class="text-sm" data-testid="history-record">{{ historyRecordLabel(h) }}</span>
                <span v-else class="block max-w-[9rem] truncate font-mono text-xs leading-5">{{ h.code }}</span>
                <span class="num mt-0.5 block whitespace-nowrap text-xs text-ink-3 sm:hidden">{{ dateTime(h.used_at || h.created_at, intlLocale()) }}</span>
              </td>
              <td class="amount num">{{ historyValue(h) }}</td>
            </tr>
          </tbody>
        </table>
      </div>
      <p v-if="historyState === 'ok' && history.length > 8" class="mt-3">
        <button type="button" class="btn btn-quiet btn-sm -ml-2" data-testid="history-toggle" @click="historyExpanded = !historyExpanded">
          {{ historyExpanded ? t('billing.historyCollapse') : t('billing.historyShowAll', { n: history.length }) }}
        </button>
      </p>
    </section>

    <!-- Subscriptions -->
    <section v-if="subsFailed || subs?.subscriptions?.length" class="mt-12" aria-labelledby="subs-title" data-testid="subs-section">
      <h2 id="subs-title" class="text-md font-semibold">{{ t('billing.subsTitle') }}</h2>
      <p v-if="subsFailed" class="mt-3 border-t border-rule-strong py-4 text-sm text-seal" role="alert" data-testid="subs-error">
        {{ t('common.loadFailed') }} <button type="button" class="btn btn-quiet btn-sm" @click="loadSubs">{{ t('common.retry') }}</button>
      </p>
      <div v-else-if="subs" class="relative overflow-x-auto">
        <table class="ledger mt-3">
          <thead>
            <tr>
              <th>{{ t('billing.subGroup') }}</th>
              <th class="amount">{{ t('billing.sub5h') }}</th>
              <th class="amount">{{ t('billing.subDaily') }}</th>
              <th class="amount">{{ t('billing.subWeekly') }}</th>
              <th class="amount">{{ t('billing.subMonthly') }}</th>
              <th class="amount">{{ t('billing.subExpires') }}</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="s in subs.subscriptions" :key="s.id">
              <td>{{ s.group_name }}</td>
              <td class="amount num">{{ usedOf(s.five_hour_used_usd, s.five_hour_limit_usd) }}</td>
              <td class="amount num">{{ usedOf(s.daily_used_usd, s.daily_limit_usd) }}</td>
              <td class="amount num">{{ usedOf(s.weekly_used_usd, s.weekly_limit_usd) }}</td>
              <td class="amount num">{{ usedOf(s.monthly_used_usd, s.monthly_limit_usd) }}</td>
              <td class="amount num text-ink-2">
                {{ s.expires_at ? dateOnly(s.expires_at, intlLocale()) : '—' }}
                <span v-if="daysLeft(s.expires_at) != null" class="text-xs text-ink-3">· {{ t('billing.daysLeft', { n: daysLeft(s.expires_at) }) }}</span>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </section>

    <!-- Stablecoin deposits: shown whenever the feature is on or there is history -->
    <section v-if="cryptoEnabled || depositsTotal > 0 || depositsFailed" class="mt-12" aria-labelledby="deposits-title" data-testid="crypto-deposits-section">
      <h2 id="deposits-title" class="text-md font-semibold">{{ t('crypto.deposits') }}</h2>
      <p v-if="depositsFailed" class="mt-3 border-t border-rule-strong py-4 text-sm text-seal" role="alert" data-testid="crypto-deposits-error">
        {{ t('common.loadFailed') }} <button type="button" class="btn btn-quiet btn-sm" @click="loadDeposits()">{{ t('common.retry') }}</button>
      </p>
      <div v-else-if="!depositsRead" class="mt-3 space-y-2" data-testid="crypto-deposits-loading"><div class="skeleton h-8" /><div class="skeleton h-8" /></div>
      <p v-else-if="!deposits.length" class="mt-3 border-t border-rule-strong py-4 text-sm text-ink-3">{{ t('crypto.noDeposits') }}</p>
      <template v-else>
        <div class="relative overflow-x-auto">
          <table class="ledger mt-3">
            <thead>
              <tr>
                <th>{{ t('crypto.when') }}</th>
                <th class="hidden sm:table-cell">{{ t('crypto.network') }}</th>
                <th class="hidden sm:table-cell">{{ t('crypto.tx') }}</th>
                <th>{{ t('billing.status') }}</th>
                <th class="amount">{{ t('crypto.depositAmount') }}</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="d in deposits" :key="d.id">
                <td class="num text-ink-2">
                  <span class="whitespace-nowrap">{{ dateTime(d.block_time, intlLocale()) }}</span>
                  <span class="mt-0.5 block whitespace-nowrap text-xs sm:hidden">
                    {{ networkLabel(d.network) }} ·
                    <a v-if="depositTxUrl(d)" :href="depositTxUrl(d)" target="_blank" rel="noopener noreferrer" class="font-mono" :title="d.tx_hash">{{ shortHash(d.tx_hash) }}</a>
                    <span v-else class="font-mono" :title="d.tx_hash">{{ shortHash(d.tx_hash) }}</span>
                  </span>
                </td>
                <td class="hidden sm:table-cell">{{ networkLabel(d.network) }}</td>
                <td class="hidden font-mono text-xs leading-5 sm:table-cell">
                  <a v-if="depositTxUrl(d)" :href="depositTxUrl(d)" target="_blank" rel="noopener noreferrer" :title="d.tx_hash">{{ shortHash(d.tx_hash) }}</a>
                  <span v-else :title="d.tx_hash">{{ shortHash(d.tx_hash) }}</span>
                </td>
                <td><span class="tag" :class="depositTag(d.status)">{{ t(`crypto.status_${d.status}`) }}</span></td>
                <td class="amount num"><span class="whitespace-nowrap">{{ usd(d.amount) }}</span> <span class="block text-xs text-ink-3 sm:inline">{{ d.asset }}</span></td>
              </tr>
            </tbody>
          </table>
        </div>
        <Pager :page="depositsPage" :pages="depositsPages" :total="depositsTotal" @go="loadDeposits" />
      </template>
    </section>

    <!-- Codes bought with balance: hidden while empty and the purchase form is folded -->
    <section v-if="showPurchase && purchaseConfig && (purchasesFailed || purchases.length > 0 || purchasesTotal > 0 || purchaseOpen)" class="mt-12" aria-labelledby="purchases-title" data-testid="purchases-section">
      <h2 id="purchases-title" class="text-md font-semibold">{{ t('purchase.mine') }}</h2>
      <p v-if="purchasesFailed" class="mt-3 border-t border-rule-strong py-4 text-sm text-seal" role="alert">
        {{ t('common.loadFailed') }} <button type="button" class="btn btn-quiet btn-sm" @click="loadPurchases()">{{ t('common.retry') }}</button>
      </p>
      <p v-else-if="!purchases.length" class="mt-3 border-t border-rule-strong py-4 text-sm text-ink-3">{{ t('purchase.none') }}</p>
      <template v-else>
        <div class="relative overflow-x-auto">
          <table class="ledger mt-3">
            <thead>
              <tr>
                <th class="hidden md:table-cell">{{ t('purchase.when') }}</th>
                <!-- The hidden time column stays :first-child below md, so drop the indent here. -->
                <th class="max-md:!pl-0">{{ t('purchase.code') }}</th>
                <th class="hidden sm:table-cell">{{ t('purchase.status') }}</th>
                <th class="amount">{{ t('purchase.face') }}</th>
                <th class="amount"><span class="sr-only">{{ t('purchase.actions') }}</span></th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="p in purchases" :key="p.id" :data-testid="`purchase-row-${p.id}`">
                <td class="num hidden whitespace-nowrap text-ink-2 md:table-cell">{{ dateTime(p.created_at, intlLocale()) }}</td>
                <td class="min-w-0 max-md:!pl-0">
                  <code
                    class="block max-w-[11rem] truncate font-mono text-xs leading-5 sm:max-w-[16rem] lg:max-w-none"
                    :class="p.status === 'unused' ? 'text-ink' : 'text-ink-3 line-through decoration-ink-3/40'"
                    :title="p.code"
                  >{{ p.code }}</code>
                  <span class="mt-1 flex flex-wrap items-center gap-x-2 gap-y-1 text-xs text-ink-3 sm:hidden">
                    <span class="tag" :class="purchaseTag(p)">{{ t(`purchase.status_${p.status}`) }}</span>
                    <span class="num whitespace-nowrap">{{ dateTime(p.created_at, intlLocale()) }}</span>
                  </span>
                  <span class="mt-0.5 hidden text-xs text-ink-3 sm:block md:hidden num">{{ dateTime(p.created_at, intlLocale()) }}</span>
                </td>
                <td class="hidden sm:table-cell">
                  <span class="tag" :class="purchaseTag(p)">{{ t(`purchase.status_${p.status}`) }}</span>
                  <span v-if="p.status === 'used' && p.used_at" class="num mt-1 block whitespace-nowrap text-xs text-ink-3">{{ t('purchase.usedAt', { time: dateTime(p.used_at, intlLocale()) }) }}</span>
                  <span v-else-if="p.status === 'revoked' && p.revoked_at" class="num mt-1 block whitespace-nowrap text-xs text-ink-3">{{ t('purchase.revokedAt', { time: dateTime(p.revoked_at, intlLocale()) }) }}</span>
                  <span v-else-if="p.status === 'unknown'" class="mt-1 block text-xs text-warn">{{ t('purchase.unknownHint') }}<CommunityLink kind="admin" /></span>
                </td>
                <td class="amount num">{{ money(p.amount) }}</td>
                <td class="amount">
                  <!-- No copy / revoke for the just-bought code while its last redeem / revoke is unconfirmed. -->
                <div v-if="p.status === 'unused' && !isPaused(p.id)" class="flex flex-col items-end gap-1 sm:flex-row sm:justify-end">
                    <CopyButton :value="p.code" small />
                    <button type="button" class="btn btn-quiet btn-sm !text-seal hover:!bg-seal-wash" :data-testid="`purchase-revoke-${p.id}`" @click="toRevoke = p">
                      {{ t('purchase.revoke') }}
                    </button>
                  </div>
                </td>
              </tr>
            </tbody>
          </table>
        </div>
        <Pager :page="purchasesPage" :pages="purchasesPages" :total="purchasesTotal" :busy="revoking" @go="loadPurchases" />
      </template>
    </section>

    <ConfirmDialog
      :open="confirmOpen"
      :title="t('purchase.confirmTitle')"
      :body="intent ? t('purchase.confirmBody', { amount: money(Number(intent.amount)) }) : ''"
      :confirm-label="t('purchase.confirm')"
      :busy="purchasing"
      @confirm="confirmPurchase"
      @cancel="confirmOpen = false"
    >
      <dl v-if="intent" class="mt-4 border-t border-rule-strong text-sm" data-testid="purchase-confirm">
        <div class="flex justify-between border-b border-rule-soft py-2">
          <dt class="text-ink-2">{{ t('purchase.confirmFace') }}</dt>
          <dd class="num font-medium">{{ money(Number(intent.amount)) }}</dd>
        </div>
        <div v-if="balanceAfter !== null" class="flex justify-between py-2">
          <dt class="text-ink-2">{{ t('purchase.confirmBalance') }}</dt>
          <dd class="num">{{ money(balanceAfter) }}</dd>
        </div>
      </dl>
    </ConfirmDialog>

    <ConfirmDialog
      :open="!!toRevoke"
      :title="t('purchase.revokeTitle')"
      :body="toRevoke ? t('purchase.revokeBody', { amount: money(toRevoke.amount) }) : ''"
      :confirm-label="t('purchase.revoke')"
      danger
      :busy="revoking"
      :confirm-disabled="!!toRevoke && isPaused(toRevoke.id)"
      @confirm="confirmRevoke"
      @cancel="toRevoke = null"
    >
      <code v-if="toRevoke" class="mt-3 block break-all rounded bg-shell px-3 py-2 font-mono text-xs">{{ toRevoke.code }}</code>
      <p v-if="toRevoke && isPaused(toRevoke.id)" class="mt-2 text-sm text-warn" data-testid="revoke-paused">{{ t('purchase.boughtUnsure') }}</p>
    </ConfirmDialog>

    <!-- Orders -->
    <!-- After the payment block finished loading: before that the order list is not read yet (not "no orders"). -->
    <section v-if="config?.enabled && !loadingPay && !payLoadFailed" class="mt-12" aria-labelledby="orders-title" data-testid="orders-section">
      <h2 id="orders-title" class="text-md font-semibold">{{ t('billing.orders') }}</h2>
      <p v-if="ordersFailed" class="mt-3 border-t border-rule-strong py-4 text-sm text-seal" role="alert" data-testid="orders-error">
        {{ t('common.loadFailed') }} <button type="button" class="btn btn-quiet btn-sm" @click="goOrders()">{{ t('common.retry') }}</button>
      </p>
      <p v-else-if="!orders.length" class="mt-3 border-t border-rule-strong py-4 text-sm text-ink-3">{{ t('billing.noOrders') }}</p>
      <template v-else>
        <div class="relative overflow-x-auto">
          <table class="ledger mt-3 min-w-[36rem]">
            <thead>
              <tr>
                <th>{{ t('billing.when') }}</th>
                <th>{{ t('billing.order') }}</th>
                <th>{{ t('billing.kind') }}</th>
                <th>{{ t('billing.status') }}</th>
                <th class="amount">{{ t('billing.credit') }}</th>
                <th class="amount">{{ t('billing.paid') }}</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="o in orders" :key="o.id" class="cursor-pointer hover:bg-rule-soft/60" @click="showOrder(o)">
                <td class="num whitespace-nowrap text-ink-2">{{ o.created_at ? dateTime(o.created_at, intlLocale()) : '—' }}</td>
                <td class="max-w-[10rem] truncate font-mono text-xs leading-5">{{ o.out_trade_no || `#${o.id}` }}</td>
                <td>{{ o.order_type === 'subscription' ? t('billing.modePlan') : t('billing.modeBalance') }}</td>
                <td><span class="tag" :class="statusTag(o.status)">{{ t(`billing.status_${o.status}`) }}</span></td>
                <td class="amount num">{{ o.order_type === 'balance' ? money(o.amount) : '—' }}</td>
                <td class="amount num">{{ currency(o.pay_amount, o.currency, intlLocale()) }}</td>
              </tr>
            </tbody>
          </table>
        </div>
        <Pager :page="ordersPage" :pages="ordersPages" :total="ordersTotal" @go="goOrders" />
      </template>
    </section>
  </section>
</template>

<style scoped>
.fade-enter-active {
  transition: opacity 200ms ease-out;
}
.fade-enter-from {
  opacity: 0;
}
</style>
