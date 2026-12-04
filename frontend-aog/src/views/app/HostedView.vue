<script setup lang="ts">
/**
 * 我的托管号: upstream accounts that belong to the signed-in user, in tabs:
 * - 我的号: one card per account (current, then past ones): status, limit
 *   windows, my own use, other users' use and what those sales earned me, the
 *   自用 | 共享 choice with the price, and a 更多 menu (查看调用记录, pause /
 *   resume, 申请停止托管 = take it off the platform). On top: the rules in one
 *   line (cooldown from the real setting) with a link to the owner terms, and
 *   the earnings summary (available / on hold) when the 收益 tab exists.
 * - 收益: summary and transfer to balance, the table by day and account, the
 *   per-entry ledger behind 逐条明细.
 * - 调用记录: the calls on one account (picked in a list). Other users' calls
 *   carry usage only — never their key name or what they were charged.
 * - 添加新号: my applications and, while self-onboarding is open, the form.
 *
 * `?tab=` and `?account=` (the account whose calls to show) open a tab
 * directly and win over the default: 我的号 when I have any account, else
 * 收益 when there is earnings history (or a transfer to settle), else 添加新号.
 * Only the tab on screen is mounted, so hidden tabs read and poll nothing.
 *
 * The earnings summary is read here (it decides whether 收益 shows) and read
 * again after every settled transfer, wherever it was settled.
 */
import { computed, onMounted, ref, watch } from 'vue'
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
import HostedUsagePanel from '@/components/HostedUsagePanel.vue'
import { moneyCents, moneyExact } from '@/lib/format'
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

/* ---------- Accounts ---------- */
const loading = ref(true)
const listFailed = ref(false)

const sections = computed(() =>
  [
    { id: 'current', title: t('hosted.current'), lead: '', items: hosted.accounts.filter((a) => a.current) },
    { id: 'history', title: t('hosted.history'), lead: t('hosted.historyLead'), items: hosted.accounts.filter((a) => !a.current) }
  ].filter((s) => s.items.length)
)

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
/** Bumped when a transfer settles; a read started before the bump cannot clear earningsStale. */
let earningsGen = 0
const earningsStale = ref(false)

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
  const gen = earningsGen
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
    // Only a read started after the last settled transfer clears "being checked".
    if (gen === earningsGen) earningsStale.value = false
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
/** Until a read started from now on answers, the summary on screen is from before the transfer. */
function rereadAfterTransfer(): void {
  earningsGen++
  earningsStale.value = true
  void loadEarnings()
}
/** A settled outcome was seen since the current record appeared: its read is already under way. */
let settledSinceRecord = false
// Defined before the record watcher below, so in one flush it runs first.
watch(
  () => hosted.settledSeq,
  () => {
    settledSinceRecord = true
    rereadAfterTransfer()
  }
)
// A transfer record that goes away without a settled outcome (an unreadable record cleared after checking the
// ledger): the old figures are not trusted either. After a settled one the read is already under way: none more.
watch(
  () => hosted.pendingUnreadable || hosted.pendingConvert !== null,
  (now, before) => {
    if (now && !before) settledSinceRecord = false
    if (before && !now) {
      if (!settledSinceRecord) rereadAfterTransfer()
      settledSinceRecord = false
    }
  }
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
 * The figures cannot be trusted right now: the last read failed, a transfer is in flight or its outcome is
 * unknown (recorded on this device, or unreadable), or one settled and no read started after it has answered.
 * They are then shown as "—", never as the old Available.
 */
const summaryUnsure = computed(
  () => earningsFailed.value || earningsStale.value || hosted.convertBusy || hosted.pendingConvert !== null || hosted.pendingUnreadable
)
/** The page's 显示完整金额和时间 switch shows the summary in full too. */
function summaryMoney(v: string | undefined): string {
  if (summaryUnsure.value || v === undefined) return '—'
  return hosted.showExact ? moneyExact(v) : moneyCents(v)
}
/**
 * How each current account with sharing sells right now: at its own price (listed at a free price while free
 * pricing is open; or, in self use, every tier it can actually pick is a free-price one) or not. The rules
 * line says "your price" only when every such account sells at its own price; fixed or mixed: a neutral line.
 */
function ownPriceNow(v: OwnerMarketView): boolean | null {
  const s = shareState(v)
  if (s === 'notGranted') return null
  if (s === 'shared') {
    const tier = v.allowed_tiers.find((x) => x.group_id === v.selected_group_id) ?? null
    return v.free_pricing_enabled === true && (isAskTier(tier) || !!v.ask_rate)
  }
  const pickable = pickableTiers(v)
  return pickable.length > 0 && pickable.every(isAskTier)
}
const anyAsk = computed(() => {
  const kinds = currentViews.value.map(ownPriceNow).filter((k): k is boolean => k !== null)
  return kinds.length > 0 && kinds.every(Boolean)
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

function onSubmitted(a: HostedApplication): void {
  hosted.noteApplication(a)
  loadApplications(true)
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
    <p v-else-if="!hosted.accounts.length" class="mt-6 border-t border-rule-strong py-10 text-center text-sm text-ink-2" data-testid="hosted-empty">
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
        class="-mb-px shrink-0 border-b-2 px-3 py-2 text-sm transition-colors duration-150"
        :class="activeTab === x ? 'border-blue font-medium text-blue' : 'border-transparent text-ink-2 hover:text-ink'"
        :data-testid="`hosted-tab-${x}`"
        @click="openTab(x)"
      >
        {{ tabLabel(x) }}
      </button>
    </div>

    <!-- 我的号 -->
    <div v-if="activeTab === 'accounts' && hosted.accounts.length" id="hosted-panel-accounts" :role="showTabBar ? 'tabpanel' : undefined" :aria-labelledby="showTabBar ? 'hosted-tab-accounts' : undefined" data-testid="hosted-panel-accounts">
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
        <p v-if="sec.lead" class="mt-1 text-xs text-ink-3">{{ sec.lead }}</p>
        <ul class="mt-3 border-t border-rule-strong">
          <HostedAccountCard
            v-for="a in sec.items"
            :key="a.account_id"
            :account="a"
            :market-view="a.current ? marketViews[a.account_id] ?? null : null"
            :market-failed="a.current && marketFailed[a.account_id] === true"
            :apply-market="setMarketView"
            :rank-stale="rankStale[a.account_id] === true"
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
      <HostedEarnings v-if="earnings" :earnings="earnings" />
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
      <p v-if="appsFailed" class="mt-8 text-sm text-seal" role="alert" data-testid="apps-error">
        {{ t('onboard.apps.loadFailed') }} <button type="button" class="btn btn-quiet btn-sm" @click="loadApplications(true)">{{ t('common.retry') }}</button>
      </p>
      <HostedApplications v-if="applications.length" :items="applications" @changed="onApplicationChanged" />
      <HostedOnboard
        v-if="onboardEnabled && hosted.onboard"
        :config="hosted.onboard"
        :pending-count="pendingCount"
        :pending-loading="!appsLoaded && !appsFailed"
        @submitted="onSubmitted"
        @pending-limit="loadApplications(true)"
      />
    </div>

    <ConfirmDialog
      :open="!!withdrawTarget"
      :title="t('hosted.withdrawTitle')"
      :body="t('hosted.withdrawBody')"
      :confirm-label="t('hosted.withdrawConfirm')"
      danger
      :busy="hosted.ownerBusy !== null"
      @confirm="confirmWithdraw"
      @cancel="withdrawTarget = null"
    />
  </section>
</template>
