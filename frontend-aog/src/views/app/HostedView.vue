<script setup lang="ts">
/**
 * 我的托管号: upstream accounts that belong to the signed-in user, in tabs:
 * - 我的号: one card per account (current, then past ones): status, the
 *   自用 | 共享 choice with the price, limit windows, my own use, buyers' use
 *   and what those sales earned me, and a 更多 menu (查看调用记录, pause /
 *   resume, 申请停止托管 = take it off the platform). With 3 or more accounts
 *   each one is a statement line that unfolds (keyed by account id, so the
 *   choice survives re-reads and reorders). On top: how many accounts need
 *   attention (a button to the first one), the rules in one line (cooldown from
 *   the real setting) with a link to the owner terms, and the earnings summary
 *   (available / on hold) when the 收益 tab exists.
 * - 收益: summary with 转入余额 and a 提现 anchor, 提现到钱包 (withdrawals to my
 *   own wallet), the table by day, and the per-entry ledger behind 逐条明细.
 * - 调用记录: the calls on one account (picked in a list). Other users' calls
 *   carry usage only — never their key name or what they were charged.
 * - 添加新号: while self-onboarding is open, the form; my applications below it.
 *
 * `?tab=` and `?account=` (the account whose calls to show) open a tab
 * directly and win over the default; `?focus=` (with 我的号) unfolds that account and moves to it: 我的号 when I have any account, else
 * 收益 when there is earnings history (or a transfer to settle), else 添加新号.
 * Only the tab on screen is mounted, so hidden tabs read and poll nothing.
 *
 * The earnings summary is read here (it decides whether 收益 shows) and read
 * again after every settled transfer, wherever it was settled.
 */
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { hostedApi, type HostedApplication, type OwnedAccount } from '@/api'
import type { ApiError } from '@/api/client'
import { marketApi, type OwnerEarnings, type OwnerMarketView } from '@/api/market'
import ConfirmDialog from '@/components/ConfirmDialog.vue'
import HostedAccountCard from '@/components/HostedAccountCard.vue'
import HostedApplications from '@/components/HostedApplications.vue'
import HostedEarnings from '@/components/HostedEarnings.vue'
import HostedExactToggle from '@/components/HostedExactToggle.vue'
import HostedOnboard from '@/components/HostedOnboard.vue'
import HostedPayouts from '@/components/HostedPayouts.vue'
import HostedUsagePanel from '@/components/HostedUsagePanel.vue'
import { moneyCents, moneyExact } from '@/lib/format'
import { accountTitle, attentionState } from '@/lib/hosted'
import { hasEarnings, isAskTier, pickableTiers, shareState, sharesOrCanShare } from '@/lib/market'
import { onboardErrorKey } from '@/lib/selfOnboard'
import { useAppStore } from '@/stores/app'
import { useAuthStore } from '@/stores/auth'
import { useHostedStore } from '@/stores/hosted'

type Tab = 'accounts' | 'earnings' | 'usage' | 'add'
const TABS: readonly Tab[] = ['accounts', 'earnings', 'usage', 'add']

const { t, locale } = useI18n()
const route = useRoute()
const router = useRouter()
const hosted = useHostedStore()
const app = useAppStore()
const auth = useAuthStore()
// An unsettled earnings conversion survives reloads: resume it for this user.
hosted.loadPendingConvert(auth.user?.id)
// Likewise an unconfirmed payout request: until it is settled the available figure is not trusted.
hosted.loadPendingPayout(auth.user?.id)

/* ---------- Accounts ---------- */
const loading = ref(true)
const listFailed = ref(false)

const sections = computed(() =>
  [
    { id: 'current', title: t('hosted.current'), items: hosted.accounts.filter((a) => a.current) },
    { id: 'history', title: t('hosted.history'), items: hosted.accounts.filter((a) => !a.current) }
  ].filter((s) => s.items.length)
)

/* ---------- Folded statement lines (3 or more accounts) ---------- */
/** From this many accounts on, each one is a statement line that unfolds; fewer stay open. */
const COLLAPSE_AT = 3
const collapsible = computed(() => hosted.accounts.length >= COLLAPSE_AT)
/** The accounts unfolded by the owner, by id: kept across re-reads and reorders; an account that is gone drops out. */
const expanded = ref<Record<number, true>>({})
watch(
  () => hosted.accounts.map((a) => a.account_id),
  (ids) => {
    const keep = Object.keys(expanded.value).map(Number).filter((id) => ids.includes(id))
    if (keep.length !== Object.keys(expanded.value).length) expanded.value = Object.fromEntries(keep.map((id) => [id, true as const]))
  }
)
function toggleAccount(id: number): void {
  if (expanded.value[id]) {
    const { [id]: _gone, ...rest } = expanded.value
    expanded.value = rest
  } else expanded.value = { ...expanded.value, [id]: true }
}

/**
 * How many current accounts need attention: unknown after a failed list read (said with a re-read, never dropped as
 * if none did), none, or the count with the first one (where the line leads).
 */
const attention = computed(() => attentionState(hosted.accounts, hosted.failed || listFailed.value))
/** The account a link or the attention line moved to: kept unfolded, and focused again if the list starts folding. */
const focusTarget = ref<number | null>(null)
/** The element that move put the focus on (only while focus is still there is it moved again). */
let focusedEl: HTMLElement | null = null
/**
 * Unfolds an account and moves to it (keyboard focus on its line, or on the card when nothing folds); false: not on
 * screen. The unfold is recorded even while nothing folds, so a list that grows past the threshold keeps it open.
 */
async function focusAccount(id: number): Promise<boolean> {
  if (!hosted.accounts.some((a) => a.account_id === id)) return false
  if (!expanded.value[id]) expanded.value = { ...expanded.value, [id]: true }
  focusTarget.value = id
  await nextTick()
  const target = document.getElementById(`hosted-row-toggle-${id}`) ?? document.getElementById(`hosted-account-${id}`)
  if (!target) return false
  target.scrollIntoView?.({ block: 'start' })
  target.focus?.()
  focusedEl = target
  return true
}

// The list started folding (2 → 3 accounts) while the focus was still where a link or the attention line put it (or
// nowhere): its card became a line, so the focus moves to that line's toggle. Focus the owner moved on (a field in
// the same card included) is never taken away.
watch(collapsible, async (now) => {
  const id = focusTarget.value
  if (!now || id === null) return
  const active = document.activeElement
  if (active && active !== document.body && active !== focusedEl) return
  await nextTick()
  const toggle = document.getElementById(`hosted-row-toggle-${id}`)
  toggle?.focus?.()
  focusedEl = toggle
})

/** fresh: the list must be read after this call (e.g. right after an owner action), never reuse one in flight. */
async function loadAccounts(fresh = false): Promise<void> {
  loading.value = true
  listFailed.value = false
  try {
    await (fresh ? hosted.reload() : hosted.load())
  } catch {
    listFailed.value = true
  } finally {
    loading.value = false
  }
}

/* ---------- Owner controls: pause / resume / stop hosting ---------- */
type OwnerAction = 'pause' | 'resume' | 'withdraw'
const withdrawTarget = ref<OwnedAccount | null>(null)

async function ownerAction(a: OwnedAccount, action: OwnerAction): Promise<void> {
  if (hosted.ownerBusy !== null) return
  hosted.ownerBusy = a.account_id
  const session = hosted.session()
  try {
    const state = await hostedApi.setOwnerState(a.account_id, action)
    if (hosted.applyOwnerState(state, session)) {
      app.notify('ok', t(`hosted.owner_${action}_done`))
      // Status and badges then come from the server, read after this write.
      void loadAccounts(true)
      // The sharing block shows these states too (paused, stopping requested). Through the store, so a
      // page re-entered before this answer (not this one) re-reads the account too.
      hosted.notifyListingChanged(a.account_id)
    }
  } catch (e) {
    if (hosted.session() !== session) return
    const key = onboardErrorKey(e)
    app.notify('error', key === 'generic' ? t('hosted.ownerActionFailed') : t(`onboard.errors.${key}`))
    void loadAccounts(true)
    // Failed or unknown (it may have been applied): this card's sharing block is read again too, through the
    // store so a page re-entered meanwhile does it (the finally below re-reads only the other accounts).
    hosted.notifyListingChanged(a.account_id)
  } finally {
    if (hosted.session() === session) {
      hosted.ownerBusy = null
      // Whatever the answer (it may have been applied even when the reply failed): a paused account is no rank
      // candidate, so the other accounts' tier ranks are hidden and read again (the action is never re-sent).
      hosted.notifyMarketWritten(a.account_id)
    }
  }
}

async function confirmWithdraw(): Promise<void> {
  const a = withdrawTarget.value
  if (a) await ownerAction(a, 'withdraw')
  withdrawTarget.value = null
}

/* ---------- Sharing market ---------- */
const marketViews = ref<Record<number, OwnerMarketView>>({})
/** Accounts whose market read failed (not a 404: that means "no market here"). */
const marketFailed = ref<Record<number, boolean>>({})
const earnings = ref<OwnerEarnings | null>(null)
const earningsFailed = ref(false)
/** The first earnings read finished (either way): until then a requested 收益 tab is kept. */
const earningsSettled = ref(false)
/** All balances are zero but the ledger has entries (e.g. everything was reversed): still show the tab. */
const hasLedger = ref(false)
/** Accounts whose sharing view has answered at least once (either way): until then the 收益 tab may still appear. */
const marketAnswered = ref<Record<number, true>>({})
/** Accounts whose tier rank may be stale: another account's listing changed and theirs was not read since (rank hidden). */
const rankStale = ref<Record<number, true>>({})
function clearRankStale(id: number): void {
  if (!rankStale.value[id]) return
  const { [id]: _done, ...rest } = rankStale.value
  rankStale.value = rest
}
/** Latest read per account; older answers are dropped. */
const marketSeq = new Map<number, number>()
let earningsSeq = 0
/**
 * Bumped on every change of the transfer record (it appears, changes, becomes unreadable, is cleared or settled):
 * each change starts a read, and only a read started at the current value can show figures again.
 */
const changeSeq = ref(0)
/** The changeSeq at which the last successful summary read was sent; -1: none yet. */
const okAtChange = ref(-1)

/**
 * 共享收益: its own condition, apart from the per-account blocks — earnings or ledger
 * history, or one of my current accounts is shared or may be shared right now.
 */
const showEarnings = computed(
  () =>
    hosted.accounts.some((a) => a.current && sharesOrCanShare(marketViews.value[a.account_id])) ||
    hasEarnings(earnings.value) ||
    (earnings.value !== null && hasLedger.value)
)
/** A transfer to settle (or an unreadable record of one) on this device: 收益 stays reachable to finish it. */
const hasPending = computed(() => hosted.pendingConvert !== null || hosted.pendingUnreadable)
/**
 * A failed earnings read (summary or ledger probe) is said with a retry: whether there is history is then
 * unknown, which is not "none" (the 收益 tab stays, and the page does not fall back to 添加新号).
 */
const showEarningsError = computed(() => earningsFailed.value)

function isNotFound(e: unknown): boolean {
  return (e as Partial<ApiError> | undefined)?.status === 404
}

/** A switch answer: adopted (true) unless older than the view on screen, which is then read again. */
function setMarketView(v: OwnerMarketView): boolean {
  const shown = marketViews.value[v.account_id]
  if (shown && v.version < shown.version) {
    // An answer older than what is on screen: read the current state instead.
    void loadMarketView(v.account_id)
    return false
  }
  marketSeq.set(v.account_id, (marketSeq.get(v.account_id) ?? 0) + 1)
  marketViews.value = { ...marketViews.value, [v.account_id]: v }
  marketFailed.value = { ...marketFailed.value, [v.account_id]: false }
  clearRankStale(v.account_id)
  return true
}

/**
 * Reads one account's view. A read older than the view on screen (lower listing version) never
 * replaces it: it is read once more, and if that is still older the screen keeps its view.
 */
async function loadMarketView(id: number, retried = false): Promise<void> {
  const mine = (marketSeq.get(id) ?? 0) + 1
  marketSeq.set(id, mine)
  try {
    const v = await marketApi.getListing(id)
    if (marketSeq.get(id) !== mine) return
    const shown = marketViews.value[id]
    if (shown && v.version < shown.version) {
      // Not taken: a rank hidden as stale stays hidden (a newer own version does not prove the tier rank still holds).
      if (!retried) void loadMarketView(id, true)
      return
    }
    marketViews.value = { ...marketViews.value, [id]: v }
    marketFailed.value = { ...marketFailed.value, [id]: false }
    clearRankStale(id)
  } catch (e) {
    if (marketSeq.get(id) !== mine) return
    const { [id]: _gone, ...rest } = marketViews.value
    marketViews.value = rest
    // Not mine any more, or a server without the market: nothing to show.
    marketFailed.value = { ...marketFailed.value, [id]: !isNotFound(e) }
    clearRankStale(id)
  } finally {
    if (!marketAnswered.value[id]) marketAnswered.value = { ...marketAnswered.value, [id]: true }
  }
}

async function loadEarnings(): Promise<void> {
  const mine = ++earningsSeq
  const startedAt = changeSeq.value
  try {
    const e = await marketApi.earnings()
    if (mine !== earningsSeq) return
    let probeFailed = false
    if (!hasEarnings(e)) {
      // All zero: one ledger line is enough to know there is history (e.g. reversals) to show.
      try {
        const page = await marketApi.entries(null, 1)
        if (mine !== earningsSeq) return
        hasLedger.value = page.items.length > 0
      } catch (err) {
        if (mine !== earningsSeq) return
        // Unknown is not "no history": keep the section (and a retry) rather than hiding it.
        hasLedger.value = !isNotFound(err)
        probeFailed = !isNotFound(err)
      }
    }
    earnings.value = e
    earningsFailed.value = probeFailed
    okAtChange.value = startedAt
  } catch (e) {
    if (mine !== earningsSeq) return
    // A server without earnings (404) has nothing to show, not even the last answer.
    if (isNotFound(e)) earnings.value = null
    earningsFailed.value = !isNotFound(e)
  } finally {
    if (mine === earningsSeq) earningsSettled.value = true
  }
}

// A listing action of an earlier visit of this page answered late: show its result.
watch(
  () => hosted.listingChanged,
  (c) => {
    if (c) void loadMarketView(c.accountId)
  }
)

// One account's listing changed (a write of this page or of an earlier visit, or pause / resume / stop): the
// other current accounts' tier ranks and totals may have moved. Hide them until each is read again.
watch(
  () => hosted.marketWritten,
  (w) => {
    if (!w) return
    const others = hosted.accounts.filter((a) => a.current && a.account_id !== w.accountId).map((a) => a.account_id)
    if (!others.length) return
    rankStale.value = { ...rankStale.value, ...Object.fromEntries(others.map((id) => [id, true as const])) }
    for (const id of others) void loadMarketView(id)
  }
)

// A definite conversion outcome (here, from an earlier visit, or another tab; also when the local record
// could not be removed): read the summary again. Watched here, not in the tab, so it covers a tab not shown.
function transferChanged(): void {
  changeSeq.value++
  void loadEarnings()
}
watch(() => hosted.settledSeq, transferChanged)
// A transfer answered with an unknown outcome (it is being checked or replayed): the summary is read again too.
watch(() => hosted.convertCheckSeq, transferChanged)
// A payout write finished (address, request or cancel; success, error or unknown), or an unconfirmed payout was
// settled: available may have changed.
/** changeSeq at the last payout change (-1: none): until a summary read sent after it answers, available is unknown. */
const payoutChangedAt = ref(-1)
function payoutChanged(): void {
  transferChanged()
  payoutChangedAt.value = changeSeq.value
}
watch(() => hosted.payoutSeq, payoutChanged)
watch(() => hosted.pendingPayout?.requestId ?? null, payoutChanged)
// Any change of the transfer record on this device: it appears, changes, becomes unreadable, is cleared.
watch(
  () => [hosted.pendingConvert?.requestId ?? null, hosted.pendingConvert?.amount ?? null, hosted.pendingUnreadable] as const,
  transferChanged
)

// One read per current account whenever the set of current accounts changes.
watch(
  () => hosted.accounts.filter((a) => a.current).map((a) => a.account_id).join(','),
  (ids) => {
    for (const id of ids ? ids.split(',').map(Number) : []) void loadMarketView(id)
  },
  { immediate: true }
)

/* ---------- Rules, once per page ---------- */
const currentViews = computed(() =>
  hosted.accounts.filter((a) => a.current).flatMap((a) => (marketViews.value[a.account_id] ? [marketViews.value[a.account_id]] : []))
)
/** Some current account has sharing (a 套餐): the sharing rules apply. */
const marketRules = computed(() => currentViews.value.some((v) => shareState(v) !== 'notGranted'))
/** The site's switch cooldown (one setting for every account; the largest if they ever differ). */
const cooldownHours = computed(() => Math.max(0, ...currentViews.value.map((v) => v.cooldown_hours)))
const ownerRules = computed(() => hosted.accounts.some((a) => a.current && typeof a.owner_paused === 'boolean'))
const showRules = computed(() => marketRules.value || ownerRules.value)
/** Between the sentences of the rules line: a space in English, none after Chinese full stops. */
const sep = computed(() => (locale.value === 'zh' ? '' : ' '))
/** The earnings summary was read and the 收益 tab exists: its two figures on 我的号 too. */
const earningsLine = computed(() => available.value.earnings && (earnings.value !== null || earningsFailed.value))
/**
 * Figures are shown only when no transfer record is pending (or unreadable) and the last successful read was
 * sent after the last change of that record (and the last read did not fail). Otherwise "—", never the old Available.
 */
const summaryUnsure = computed(
  () =>
    hosted.pendingConvert !== null ||
    hosted.pendingUnreadable ||
    hosted.pendingPayout !== null ||
    okAtChange.value !== changeSeq.value ||
    earningsFailed.value
)
/**
 * The one trust state of "available" after payouts: a payout in flight or unconfirmed, or no summary read since the
 * last payout change. The earnings card then shows it as unknown and offers no transfer to balance.
 */
const payoutUnsure = computed(
  () => hosted.pendingPayout !== null || hosted.payoutBusy === 'create' || hosted.payoutBusy === 'cancel' || okAtChange.value < payoutChangedAt.value
)
/** The 提现到钱包 section is on this server (it hides itself on a 404): the summary offers a 提现 anchor to it. */
const payoutsShown = ref(true)
/** Available for a payout: only from a summary read after the last transfer / payout change (else null = unknown). */
const freshAvailable = computed(() => (summaryUnsure.value || !earnings.value ? null : earnings.value.available))
/** The page's 显示完整金额和时间 switch shows the summary in full too. */
function summaryMoney(v: string | undefined): string {
  if (summaryUnsure.value || v === undefined) return '—'
  return hosted.showExact ? moneyExact(v) : moneyCents(v)
}
/**
 * Whether an account sells at its own price right now: listed at a free price while free pricing is open, or in
 * self use with only free-price options it can actually pick. Not granted, fixed or mixed: no.
 */
function ownPriceNow(v: OwnerMarketView): boolean {
  const s = shareState(v)
  if (s === 'notGranted') return false
  if (s === 'shared') {
    const tier = v.allowed_tiers.find((x) => x.group_id === v.selected_group_id) ?? null
    return v.free_pricing_enabled === true && (isAskTier(tier) || !!v.ask_rate)
  }
  const pickable = pickableTiers(v)
  return pickable.length > 0 && pickable.every(isAskTier)
}
/** "your price" only when every current account's sharing view was read and sells at its own price; still loading, failed or fixed / mixed: neutral. */
const anyAsk = computed(() => {
  const current = hosted.accounts.filter((a) => a.current)
  return (
    current.length > 0 &&
    current.every((a) => {
      const v = marketViews.value[a.account_id]
      return !!v && marketFailed.value[a.account_id] !== true && ownPriceNow(v)
    })
  )
})

/* ---------- Self-onboarding ---------- */
const onboardEnabled = computed(() => hosted.onboard?.enabled === true)
/** The switch was checked once (either way): until then a requested 添加新号 tab is kept. */
const configSettled = ref(false)
/**
 * My applications live in the hosted store: one read at a time (shared with the store's own check after the
 * switch is read), and the latest answer — list or error — is what this page shows.
 */
const applications = computed(() => hosted.applications)
const appsFailed = computed(() => hosted.appsFailed)
/** The last read worked; until then the pending count is unknown. */
const appsLoaded = computed(() => hosted.appsLoaded)
const appsSettled = computed(() => hosted.appsAnswered)
/** null = unknown (not loaded yet, or the last read failed): never treated as zero. */
const pendingCount = computed(() =>
  appsLoaded.value && !appsFailed.value ? applications.value.filter((a) => a.status === 'pending').length : null
)

/** `fresh`: after a change of mine (submit, cancel), a read started after it; otherwise shared with one in flight. */
function loadApplications(fresh = false): void {
  hosted.fetchApplications(fresh).catch(() => undefined)
}

/**
 * A submission answered (possibly approved at once, or with an outcome still unknown): the answer is shown at
 * once, then my applications, my accounts and the new account's sharing view are read again — each read starts
 * after the submission, so one sent before it cannot bring back the older state.
 */
function onSubmitted(a: HostedApplication): void {
  // The form (and its receipt) stays on screen while the page reads again, also when 添加新号 was only the default tab.
  wantTab.value = 'add'
  // An answer whose outcome is not confirmed is no list entry: the list read below decides (and the pending count).
  // A read sent before the submission must not show the application as still pending either.
  if (a.result_pending) hosted.noteApplicationsChanged()
  else hosted.noteApplication(a)
  loadApplications(true)
  refreshAfterSubmit(a.account_id)
}

/** Reads the accounts again in the background (no loading state: the page and the form stay as they are). */
function refreshAfterSubmit(accountId: number | null): void {
  hosted
    .reload()
    .then(() => {
      listFailed.value = false
      if (accountId !== null && hosted.accounts.some((x) => x.current && x.account_id === accountId)) hosted.notifyListingChanged(accountId)
    })
    .catch(() => {
      listFailed.value = true
    })
}

/**
 * 去「我的号」 on an activated receipt: the new account may not be in the list yet (still being read, or its read
 * failed). The receipt stays; the page reads the list (when it does not have the account) and switches to 我的号 only
 * once the account is there, moving to it. A failed read is said next to the receipt with a retry.
 */
const goTarget = ref<number | null>(null)
const goState = ref<'idle' | 'loading' | 'failed'>('idle')
/** This page was left: a read it started never moves the page (or a later visit of it) anywhere. */
let disposed = false
onBeforeUnmount(() => {
  disposed = true
  goTarget.value = null
  goState.value = 'idle'
})
function goAccounts(accountId: number | null): void {
  if (accountId === null || hosted.accounts.some((x) => x.current && x.account_id === accountId)) {
    goTarget.value = accountId
    finishGo()
    return
  }
  goTarget.value = accountId
  goState.value = 'loading'
  hosted
    .reload()
    .then(() => {
      if (disposed) return
      listFailed.value = false
      if (goTarget.value !== accountId || activeTab.value !== 'add') return
      if (hosted.accounts.some((x) => x.current && x.account_id === accountId)) finishGo()
      else goState.value = 'failed'
    })
    .catch(() => {
      if (disposed) return
      listFailed.value = true
      if (goTarget.value === accountId) goState.value = 'failed'
    })
}
function finishGo(): void {
  if (disposed) return
  const id = goTarget.value
  goTarget.value = null
  goState.value = 'idle'
  openTab('accounts')
  if (id !== null) void focusAccount(id)
}
/** 刷新状态 on a receipt whose outcome is not confirmed: the list (and the accounts) decide. */
function onRefreshSubmitted(): void {
  // The form (and its check) stays on screen while the page reads again, also when 添加新号 was only the default tab.
  wantTab.value = 'add'
  loadApplications(true)
  refreshAfterSubmit(null)
}

/** `updated` is the server's answer for a cancel; null when it failed (state unknown). */
function onApplicationChanged(updated: HostedApplication | null): void {
  if (updated) hosted.noteApplication(updated)
  loadApplications(true)
}

/* ---------- Tabs ---------- */
function parseTab(v: unknown): Tab | null {
  return typeof v === 'string' && (TABS as readonly string[]).includes(v) ? (v as Tab) : null
}
function parseAccount(v: unknown): number | null {
  const n = typeof v === 'string' && /^\d+$/.test(v) ? Number(v) : NaN
  return Number.isSafeInteger(n) && n > 0 ? n : null
}

/** What the address (or a click here) asks for; followed whenever the query changes. */
const wantTab = ref<Tab | null>(parseTab(route.query.tab))
const wantAccount = ref<number | null>(parseAccount(route.query.account))
watch(
  () => [route.query.tab, route.query.account] as const,
  ([tab, account]) => {
    wantTab.value = parseTab(tab)
    wantAccount.value = parseAccount(account)
  }
)

const available = computed<Record<Tab, boolean>>(() => ({
  accounts: hosted.accounts.length > 0,
  usage: hosted.accounts.length > 0,
  // Something to show: a summary (with history, a shared account, or a transfer to settle), or its read failure.
  earnings: showEarningsError.value || (earnings.value !== null && (showEarnings.value || hasPending.value)),
  add: onboardEnabled.value || applications.value.length > 0 || appsFailed.value
}))
/** The tabs shown: those with something to show, and the one on screen (an explicit 收益 always opens). */
const tabs = computed(() => TABS.filter((x) => available.value[x] || x === activeTab.value))
/** A tab bar when there is somewhere else to go (several tabs, or one that is not on screen, e.g. while the list failed). */
const showTabBar = computed(() => tabs.value.length > 1 || (tabs.value.length === 1 && activeTab.value !== tabs.value[0]))
/** The account list was read (an empty answer is "no accounts"; a failed read is unknown). */
const accountsKnown = computed(() => !loading.value && !listFailed.value)
/**
 * Everything that decides which tabs exist has answered once: the account list, the earnings summary (and
 * its ledger probe), the self-onboarding switch, my applications, and each current account's sharing view
 * (a shared account brings the 收益 tab).
 */
const settled = computed(
  () =>
    !loading.value &&
    earningsSettled.value &&
    configSettled.value &&
    appsSettled.value &&
    hosted.accounts.every((a) => !a.current || marketAnswered.value[a.account_id] === true)
)

/**
 * No explicit tab: 我的号 as soon as I have any account. Otherwise wait until everything answered (an
 * unknown is not "none"): 收益 with earnings history, a transfer to settle or a failed earnings read
 * (shown with its retry); 添加新号 only when it is confirmed there are no accounts (the list was read)
 * and no earnings history (the summary was read).
 */
const defaultTab = computed<Tab | null>(() => {
  if (available.value.accounts) return 'accounts'
  if (!settled.value) return null
  if (available.value.earnings) return 'earnings'
  if (!accountsKnown.value) return null
  if (available.value.add) return 'add'
  return null
})

/**
 * An explicit tab wins: 收益 always opens (its summary, an empty state or a retryable error); another one
 * while the page is still finding out whether it exists. Else the default.
 */
const activeTab = computed<Tab | null>(() => {
  const want = wantTab.value ?? (wantAccount.value !== null ? 'usage' : null)
  if (want === 'earnings') return want
  if (want && (available.value[want] || !settled.value)) return want
  return defaultTab.value
})

/**
 * `?focus=<id>` (the dashboard's attention line): unfold and move to that account once it is on screen — tried at
 * once (the list may be cached) and again whenever the list or the tab changes, until it worked once for that id.
 */
const wantFocus = computed(() => parseAccount(route.query.focus))
let focusedFor: number | null = null
watch(
  () => [wantFocus.value, hosted.accounts.map((a) => a.account_id).join(','), activeTab.value] as const,
  ([id, , tab]) => {
    if (id === null) focusedFor = null
    else if (tab === 'accounts' && id !== focusedFor) {
      void focusAccount(id).then((ok) => {
        if (ok && wantFocus.value === id) focusedFor = id
      })
    }
  },
  { flush: 'post', immediate: true }
)

// The account arrived through another read (the one after the submission): go now — only while the owner is still
// on the receipt (添加新号).
watch(
  () => hosted.accounts.map((a) => a.account_id).join(','),
  () => {
    const id = goTarget.value
    if (id !== null && goState.value !== 'idle' && activeTab.value === 'add' && hosted.accounts.some((x) => x.current && x.account_id === id)) finishGo()
  }
)
// The owner went elsewhere (another tab, another address) while 我的号 was being read: the go-to is dropped, so a late
// answer never pulls them away from what they are doing.
watch(
  () => [activeTab.value, route.fullPath] as const,
  () => {
    if (goTarget.value === null && goState.value === 'idle') return
    goTarget.value = null
    goState.value = 'idle'
  }
)

function tabLabel(x: Tab): string {
  return t(`hosted.tab${x.charAt(0).toUpperCase()}${x.slice(1)}`)
}

function query(tab: Tab, account: number | null): Record<string, string> {
  return account !== null && tab === 'usage' ? { tab, account: String(account) } : { tab }
}

function openTab(x: Tab): void {
  wantTab.value = x
  void router.replace({ query: query(x, x === 'usage' ? selectedId.value : null) }).catch(() => undefined)
}

/* ---------- 调用记录: which account ---------- */
const selectedId = ref<number | null>(null)

// A valid selection: the account asked for, else the one picked before, else the first current, else the first past one.
watch(
  () => [hosted.accounts, wantAccount.value] as const,
  ([list, want]) => {
    if (want !== null && list.some((a) => a.account_id === want)) selectedId.value = want
    else if (!list.some((a) => a.account_id === selectedId.value)) selectedId.value = (list.find((a) => a.current) ?? list[0])?.account_id ?? null
  },
  { immediate: true }
)

function selectAccount(id: number): void {
  selectedId.value = id
  wantAccount.value = id
  void router.replace({ query: query('usage', id) }).catch(() => undefined)
}

/** 查看调用记录 on a card: the calls tab for that account (a new history entry, so Back returns to the cards). */
function viewUsage(a: OwnedAccount): void {
  selectedId.value = a.account_id
  wantTab.value = 'usage'
  wantAccount.value = a.account_id
  void router.push({ query: query('usage', a.account_id) }).catch(() => undefined)
}

onMounted(() => {
  void loadAccounts()
  hosted
    .loadConfig()
    .catch(() => undefined)
    .finally(() => (configSettled.value = true))
  void loadApplications()
  void loadEarnings()
})
</script>

<template>
  <section aria-labelledby="hosted-title">
    <h1 id="hosted-title" class="text-lg font-semibold tracking-tight">{{ t('hosted.title') }}</h1>
    <p class="mt-1 max-w-[70ch] text-sm text-ink-2" data-testid="hosted-note">{{ t('hosted.lead') }}</p>

    <div v-if="loading && !hosted.accounts.length" class="mt-6 space-y-3" aria-hidden="true">
      <div class="skeleton h-24" />
      <div class="skeleton h-24" />
    </div>
    <p v-else-if="listFailed && !hosted.accounts.length" class="mt-6 text-sm text-seal" role="alert" data-testid="hosted-list-error">
      {{ t('common.loadFailed') }} <button type="button" class="btn btn-quiet btn-sm" @click="loadAccounts()">{{ t('common.retry') }}</button>
    </p>
    <p v-else-if="!hosted.accounts.length && !(activeTab === 'add' && !showTabBar && onboardEnabled)" class="mt-6 border-t border-rule-strong py-10 text-center text-sm text-ink-2" data-testid="hosted-empty">
      {{ onboardEnabled ? t('hosted.emptyOnboard') : t('hosted.empty') }}
    </p>
    <p v-else-if="listFailed" class="mt-4 text-sm text-seal" role="alert">
      {{ t('common.loadFailed') }} <button type="button" class="btn btn-quiet btn-sm" @click="loadAccounts()">{{ t('common.retry') }}</button>
    </p>

    <!-- Tabs (only when there is more than one place to go) -->
    <div v-if="showTabBar" role="tablist" :aria-label="t('hosted.tabsLabel')" class="mt-6 flex gap-1 overflow-x-auto border-b border-rule" data-testid="hosted-tabs">
      <button
        v-for="x in tabs"
        :id="`hosted-tab-${x}`"
        :key="x"
        type="button"
        role="tab"
        :aria-selected="activeTab === x"
        :aria-controls="activeTab === x ? `hosted-panel-${x}` : undefined"
        class="-mb-px shrink-0 border-b-2 px-3 py-2 text-sm transition-colors duration-150 max-sm:min-h-11"
        :class="activeTab === x ? 'border-blue font-medium text-blue' : 'border-transparent text-ink-2 hover:text-ink'"
        :data-testid="`hosted-tab-${x}`"
        @click="openTab(x)"
      >
        {{ tabLabel(x) }}
      </button>
    </div>

    <!-- 我的号 -->
    <div v-if="activeTab === 'accounts' && hosted.accounts.length" id="hosted-panel-accounts" :role="showTabBar ? 'tabpanel' : undefined" :aria-labelledby="showTabBar ? 'hosted-tab-accounts' : undefined" data-testid="hosted-panel-accounts">
      <!-- What needs doing first: accounts that stopped taking requests, with a way to the first one -->
      <p v-if="attention.kind === 'some'" class="mt-5 max-w-[75ch] border-l-2 border-seal bg-seal-wash px-3 py-2 text-sm text-ink" role="status" data-testid="hosted-attention-line">
        <button type="button" class="font-medium text-seal underline-offset-2 hover:underline max-sm:min-h-11" :data-testid="`hosted-attention-go-${attention.first}`" @click="focusAccount(attention.first)">
          {{ t('hosted.attentionLine', { n: attention.count }, attention.count) }} →
        </button>
      </p>
      <!-- The list could not be read (or a status is missing): unknown, said with a re-read, never as "nothing to do" -->
      <p v-else-if="attention.kind === 'unknown'" class="mt-5 max-w-[75ch] text-sm text-ink-2" role="status" data-testid="hosted-attention-unknown">
        {{ t('hosted.attentionUnknown') }}
        <button type="button" class="btn btn-quiet btn-sm max-sm:min-h-11" :disabled="loading" @click="loadAccounts(true)">{{ t('common.retry') }}</button>
      </p>

      <!-- The rules: one line here, the rest in the owner terms -->
      <p v-if="showRules" class="mt-5 max-w-[75ch] text-sm text-ink-2" data-testid="hosted-rules">
        <template v-if="marketRules">
          <span data-testid="hosted-rule-share">{{ anyAsk ? t('hosted.rulesShare') : t('hosted.rulesShareFixed') }}</span>{{ sep }}<span v-if="cooldownHours > 0" data-testid="hosted-rules-cooldown">{{ t('hosted.rulesCooldown', { hours: cooldownHours }) }}</span><span v-else data-testid="hosted-rule-no-cooldown">{{ t('hosted.rulesNoCooldown') }}</span>
        </template>
        <span v-else data-testid="hosted-rule-owner">{{ t('hosted.rulesOwner') }}</span>{{ sep }}<RouterLink to="/terms" class="whitespace-nowrap text-blue underline-offset-2 hover:underline" data-testid="hosted-terms-link">{{ t('hosted.termsLink') }}</RouterLink>
      </p>

      <!-- Earnings at a glance (the 收益 tab has the details and the transfer) -->
      <p v-if="earningsLine" class="mt-3 flex flex-wrap items-baseline gap-x-3 gap-y-1 text-sm" data-testid="hosted-earnings-line">
        <span class="text-ink-2">{{ t('hosted.earningsLine') }}</span>
        <span><span class="num font-semibold text-ink" data-testid="hosted-earnings-available">{{ summaryMoney(earnings?.available) }}</span> <span class="text-ink-3">{{ t('earnings.available') }}</span></span>
        <span><span class="num text-ink" data-testid="hosted-earnings-frozen">{{ summaryMoney(earnings?.frozen) }}</span> <span class="text-ink-3">{{ t('earnings.frozen') }}</span></span>
        <span v-if="summaryUnsure" class="text-xs text-warn" data-testid="hosted-earnings-unsure">{{ earningsFailed ? t('hosted.earningsUnknown') : t('hosted.earningsChecking') }}</span>
        <button type="button" class="btn btn-quiet btn-sm" data-testid="hosted-earnings-open" @click="openTab('earnings')">{{ t('hosted.earningsOpen') }} →</button>
      </p>

      <section
        v-for="sec in sections"
        :key="sec.id"
        class="mt-8"
        :aria-labelledby="`hosted-${sec.id}-title`"
        :data-testid="`hosted-section-${sec.id}`"
      >
        <div class="flex flex-wrap items-baseline justify-between gap-x-4 gap-y-1">
          <h2 :id="`hosted-${sec.id}-title`" class="text-md font-semibold">{{ sec.title }}</h2>
          <HostedExactToggle v-if="sec.id === sections[0]?.id" testid="accounts-exact" />
        </div>
        <ul class="mt-3 border-t border-rule-strong">
          <HostedAccountCard
            v-for="a in sec.items"
            :key="a.account_id"
            :account="a"
            :market-view="a.current ? marketViews[a.account_id] ?? null : null"
            :market-failed="a.current && marketFailed[a.account_id] === true"
            :apply-market="setMarketView"
            :rank-stale="rankStale[a.account_id] === true"
            :collapsible="collapsible"
            :expanded="expanded[a.account_id] === true"
            @toggle="toggleAccount(a.account_id)"
            @reload-market="loadMarketView(a.account_id)"
            @view-usage="viewUsage(a)"
            @owner="(action) => ownerAction(a, action)"
            @withdraw="withdrawTarget = a"
          />
        </ul>
      </section>
    </div>

    <!-- 收益 -->
    <div v-else-if="activeTab === 'earnings'" id="hosted-panel-earnings" :role="showTabBar ? 'tabpanel' : undefined" :aria-labelledby="showTabBar ? 'hosted-tab-earnings' : undefined" data-testid="hosted-panel-earnings">
      <p v-if="showEarningsError" class="mt-6 text-sm text-seal" role="alert" data-testid="earnings-error">
        {{ earnings ? t('earnings.refreshFailed') : t('earnings.loadFailed') }}
        <button type="button" class="btn btn-quiet btn-sm" @click="loadEarnings">{{ t('common.retry') }}</button>
      </p>
      <!-- Summary, then 提现 (the reason most owners open this tab), then the history -->
      <HostedEarnings v-if="earnings" :earnings="earnings" :unsure="payoutUnsure" :withdraw-anchor="payoutsShown">
        <HostedPayouts :available="freshAvailable" @present="(v) => (payoutsShown = v)" />
      </HostedEarnings>
      <div v-else-if="!earningsSettled" class="mt-6 space-y-3" aria-hidden="true">
        <div class="skeleton h-16" />
      </div>
      <p v-else-if="!earningsFailed" class="mt-6 border-t border-rule-strong py-10 text-center text-sm text-ink-2" data-testid="earnings-none">
        {{ t('earnings.empty') }}
      </p>
    </div>

    <!-- 调用记录 -->
    <div v-else-if="activeTab === 'usage' && hosted.accounts.length" id="hosted-panel-usage" :role="showTabBar ? 'tabpanel' : undefined" :aria-labelledby="showTabBar ? 'hosted-tab-usage' : undefined" class="mt-6" data-testid="hosted-panel-usage">
      <HostedUsagePanel :accounts="hosted.accounts" :selected-id="selectedId" @select="selectAccount" />
    </div>

    <!-- 添加新号 -->
    <div v-else-if="activeTab === 'add'" id="hosted-panel-add" :role="showTabBar ? 'tabpanel' : undefined" :aria-labelledby="showTabBar ? 'hosted-tab-add' : undefined" data-testid="hosted-panel-add">
      <!-- The form first (what the tab is for), my applications below it -->
      <HostedOnboard
        v-if="onboardEnabled && hosted.onboard"
        :config="hosted.onboard"
        :pending-count="pendingCount"
        :pending-loading="!appsLoaded && !appsFailed"
        @submitted="onSubmitted"
        @refresh="onRefreshSubmitted"
        @pending-limit="loadApplications(true)"
        :go-state="goState"
        @go-accounts="goAccounts"
      />
      <p v-if="appsFailed" class="mt-8 text-sm text-seal" role="alert" data-testid="apps-error">
        {{ t('onboard.apps.loadFailed') }} <button type="button" class="btn btn-quiet btn-sm" @click="loadApplications(true)">{{ t('common.retry') }}</button>
      </p>
      <HostedApplications v-if="applications.length" :items="applications" @changed="onApplicationChanged" />
    </div>

    <ConfirmDialog
      :open="!!withdrawTarget"
      :title="withdrawTarget ? t('hosted.withdrawTitle', { name: accountTitle(withdrawTarget, t) }) : ''"
      :body="t('hosted.withdrawBody')"
      :confirm-label="t('hosted.withdrawConfirm')"
      danger
      :busy="hosted.ownerBusy !== null"
      @confirm="confirmWithdraw"
      @cancel="withdrawTarget = null"
    />
  </section>
</template>
