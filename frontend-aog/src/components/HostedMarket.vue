<script setup lang="ts">
/**
 * 共享出售 for one owned account: 自用 (not on the market) or 共享中, its
 * tier (when the 套餐 has several), when the next switch is allowed and the switch itself
 * (confirmed first), shown as one 自用 | 共享 choice: the pressed side is the
 * current state, the other side is the switch. An account without a 套餐 says
 * 未开通 (已停止共享 when an administrator revoked it); a closed market says so on its own line. The page states
 * the rules once at its top (one line + the owner terms); this block keeps only what is
 * particular to this account. The upstream 5h / 7d usage is on the account card already.
 * A card whose account cannot take requests (needs attention, paused, stopping: `blocked`, said by the card
 * itself) shows no price form and no 共享 switch in self-use; a shared one can still go back to 自用.
 * Sharing opens one dialog that holds the whole decision: the tier (when the 套餐 has several), the sell price of
 * an ask tier (a multiplier, with its live 「= 官方价的 N%」, what it pays me per $1, the range and step, my current
 * share and the model multipliers of the tier). The dialog may open whenever the server allows sharing (can_list);
 * its confirm is on only with a chosen tier and a valid price, and what it sends is the tier and price frozen at
 * that click. While listed at my own price the card shows the price and its rank and offers 改价 (not a 共享 / 自用
 * switch, but limited by its own minimum interval; the dialog reads the listing first so its rank is current, and
 * shows the same price lines plus the rank with its caveat).
 * The parent owns the view; this component sends the switch and hands the
 * server's answer back (`updated`), or asks for a fresh read (`reload`).
 * After an accepted change the hosted-account list is read again, so pages
 * that judge from it (API keys, overview) agree with this card.
 */
import { computed, nextTick, onUnmounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { marketApi, type MarketTierOption, type OwnerMarketUpdate, type OwnerMarketView, type OwnerPlanKindOption } from '@/api/market'
import CommunityLink from '@/components/CommunityLink.vue'
import ConfirmDialog from '@/components/ConfirmDialog.vue'
import { intlLocale } from '@/i18n'
import { whenWithRelative } from '@/lib/format'
import { ownerPerDollar, planKindName, sellPlanName, sharePercent } from '@/lib/hosted'
import { modelRateItems } from '@/lib/modelRates'
import { useAdminContact } from '@/lib/contact'
import {
  askPercent,
  checkAsk,
  errorAskRange,
  errorNextAskChangeAt,
  errorNextPlanChangeAt,
  errorNextSwitchAt,
  errorReason,
  isAskChangeTooSoonError,
  isAskInvalidError,
  isAskTier,
  isCooldownError,
  isPlanChangeCooldownError,
  isTierRequiredError,
  listPercent,
  listPercentTimes,
  marketClosed,
  marketErrorKey,
  pickableTiers,
  priceText,
  ratePercent,
  sharedPricePercent,
  reasonKey,
  samePrice,
  shareState,
  tierAskRange,
  visibleReasons,
  type AskProblem,
  type AskRange
} from '@/lib/market'
import { useAppStore } from '@/stores/app'
import { useHostedStore } from '@/stores/hosted'

type Direction = 'share' | 'self'
/** What a PUT does: start sharing, go back to 自用, or change the sell price while listed. */
type Action = Direction | 'ask'

/**
 * `apply` hands a PUT answer to the parent and says whether it was adopted (an answer older than
 * the view on screen is not: the parent reads again instead, and no success is announced).
 */
const props = defineProps<{
  view: OwnerMarketView
  apply: (view: OwnerMarketView) => boolean
  /** Another account's listing changed and this view has not been read since: its tier rank may be stale (hidden). */
  rankStale?: boolean
  /** The card says why the account takes no requests (needs attention, paused, stopping): no way to start sharing here. */
  blocked?: boolean
  /** The card's type line already names the 套餐 the listing sells under. */
  planShown?: boolean
  /** The account's current declared plan_kind (e.g. "agy_pro", "team_standard"); null = unlabelled. */
  currentKind?: string | null
  /** The account's name as the card titles it; the confirmations name it. */
  name?: string
}>()
const emit = defineEmits<{ reload: [] }>()
const hosted = useHostedStore()
/**
 * One listing action at a time on the page, shared with pause / resume /
 * take-down: hosted.ownerBusy, taken and released right here (the release
 * must not depend on this component still being mounted when the answer comes).
 */
const busy = computed(() => hosted.ownerBusy !== null)
let mounted = true
/** Re-read when the cooldown ends, so the switch unlocks without a page reload. */
let cooldownTimer: ReturnType<typeof setTimeout> | null = null
/** Re-reads after the cooldown time passed but the switch is still closed: per next_switch_at, at most 3. */
const COOLDOWN_RETRY_MS = [5_000, 15_000, 60_000]
/** The next_switch_at the pending timer is for. */
let timerFor: string | null = null
let retryFor: string | null = null
/** Retries that actually fired for retryFor. */
let retries = 0
onUnmounted(() => {
  mounted = false
  clearCooldownTimer()
  clearAskTimer()
  clearPlanCooldownTimer()
})

function clearCooldownTimer(): void {
  if (cooldownTimer) clearTimeout(cooldownTimer)
  cooldownTimer = null
  timerFor = null
}
const { t } = useI18n()
const app = useAppStore()
const needsAdmin = useAdminContact()

const state = computed(() => shareState(props.view))
/** Not granted because an administrator revoked the listing (said as such, not as "not enabled yet"). */
const revoked = computed(() => state.value === 'notGranted' && props.view.status === 'revoked')
/** Sharing market is not open or not supported for this account's platform yet. */
const platformUnavailable = computed(() => state.value === 'notGranted' && !revoked.value && props.view.unavailable_reasons.includes('platform_not_available'))
const platformUnsupported = computed(
  () => state.value === 'notGranted' && !revoked.value && (props.view.unavailable_reasons.includes('platform_not_anthropic') || platformUnavailable.value)
)
const closed = computed(() => marketClosed(props.view))
/** The owner paused the account: a shared one takes no orders now (said in the mode line). */
const paused = computed(() => props.view.unavailable_reasons.includes('owner_paused'))
/** Reasons the card says itself (with its tag and one sentence) when it is blocked. */
const CARD_REASONS: readonly string[] = ['owner_paused', 'withdraw_requested', 'account_inactive']
/** Self-use on an account that takes no requests: no price form, no 共享 switch (the card says why). */
const blockedSelf = computed(
  () => state.value === 'selfUse' && (props.blocked === true || props.view.unavailable_reasons.some((r) => CARD_REASONS.includes(r)))
)
/** Reason texts, each once (several configuration reasons share one neutral text); a shared card says "paused" itself. */
const reasons = computed(() => [
  ...new Set(
    visibleReasons(props.view)
      .filter((r) => !(state.value === 'shared' && r === 'owner_paused'))
      .filter((r) => !(props.blocked && CARD_REASONS.includes(r)))
      .map((r) => t(reasonKey(r)))
  )
])
/** Shared while the market is closed and switching back is open now (no cooldown applies). */
const closedCanLeave = computed(() => state.value === 'shared' && closed.value && props.view.can_unlist)
/**
 * What the mode line says: only a shared account that takes no requests now (paused, market closed) says so.
 * What sharing means (buyers use it, my own keys cannot) is said once at the top of the page.
 */
const modeHintKey = computed(() => {
  if (state.value !== 'shared') return ''
  if (paused.value) return 'market.sharedPausedHint'
  // A free-price listing takes no requests while free pricing is closed.
  if (closed.value || (listedAsk.value && !freeOpen.value)) return 'market.sharedIdleHint'
  return ''
})
const tiers = computed(() => props.view.allowed_tiers)
const pickable = computed(() => pickableTiers(props.view))
/** Owners may list in ask tiers and change their price (older servers: no free pricing). */
const freeOpen = computed(() => props.view.free_pricing_enabled === true)
const cooldown = computed(() => props.view.cooldown_hours)
/** "80%" of what buyers pay at the current cut; '' when the server does not say (older servers). */
const sharePct = computed(() => sharePercent(props.view.owner_share_rate))
/** "$0.032" per $1 of official-price usage at this sell price and the current cut; "—" when either is unknown or the price is invalid. */
function perDollar(ask: string | null | undefined): string {
  const v = ownerPerDollar(ask, props.view.owner_share_rate)
  return v ? `$${v}` : '—'
}
/** The name in the confirmation titles: the card's title, else 托管号 #id. */
const accountName = computed(() => props.name || t('hosted.accountRef', { id: props.view.account_id }))

/**
 * The server asked for an explicit tier (MARKET_TIER_REQUIRED): the picker shows even if one tier is
 * known here, until the listing changes (a new version decides again from its own tier list).
 */
const tierRequired = ref(false)
/** Several tiers in the 套餐: the owner picks one and the switch names it; with one, the server uses it. */
const needsPick = computed(() => state.value === 'selfUse' && (tiers.value.length > 1 || tierRequired.value))
const choice = ref<number | null>(null)
const confirming = ref<Direction | null>(null)
/**
 * The open confirmation: the listing version it opened on, the tiers as they were then (id, pricing, range, rate)
 * and, for 切回自用, the body. If the view changes meanwhile (new version, a tier swapped or repriced, permission
 * lost), nothing is sent.
 */
let asked: { version: number; tiers: string; body: OwnerMarketUpdate | null } | null = null
/** The tiers of the view, as one comparable text. */
function tiersKey(): string {
  return tiers.value.map((x) => `${tierKey(x)}:${x.rate_multiplier}:${x.available}:${x.admin_member}`).join('|')
}
/** This card's own switch is in flight (the dialog then stays open; Esc does not hide it). */
const sending = ref(false)
const error = ref('')
/** A cooldown refusal: its time comes from the error, else from the view read again right after. */
const cooldownHit = ref(false)
const cooldownAt = ref<string | null>(null)

/** The current tier when it can be picked, else the only pickable one, else none. */
function preselect(): void {
  const sel = props.view.selected_group_id
  if (sel != null && pickable.value.some((x) => x.group_id === sel)) choice.value = sel
  else if (choice.value == null || !pickable.value.some((x) => x.group_id === choice.value)) choice.value = pickable.value.length === 1 ? pickable.value[0].group_id : null
}
// Preselect on every new view, except while the share dialog is open: a tier the owner picked there stays picked
// across re-reads as long as it can still be picked (the dialog preselects once, when it opens).
watch(
  () => [props.view.selected_group_id, props.view.version, props.view.allowed_tiers] as const,
  () => {
    if (confirming.value === 'share' && choice.value != null && pickable.value.some((x) => x.group_id === choice.value)) return
    preselect()
  },
  { immediate: true }
)

watch(
  () => props.view.version,
  () => {
    tierRequired.value = false
  }
)

/* ---------- Sell price (ask tiers) ---------- */

/** The sell price typed for sharing into an ask tier (kept across tier picks; checked against the picked range). */
const askInput = ref('')
/** Show the problem of the typed price (after typing, or a share attempt). */
const askTouched = ref(false)

/** The range under a price input: multiples and the step, as the owner types them. */
function rangeText(r: AskRange | null): string {
  return r ? t('market.askRange', { min: priceText(r.min), max: priceText(r.max), step: priceText(r.step) }) : t('market.askRangeUnknown')
}

/** Too many decimals is off the grid too (the step is at most 4 places): one text says how to fix both. */
function askProblemText(problem: AskProblem, r: AskRange | null): string {
  if (problem === 'range' || problem === 'grid' || problem === 'decimals') return t(`market.ask_${problem === 'decimals' ? 'grid' : problem}`, { range: rangeText(r) })
  return t(`market.ask_${problem}`)
}

/**
 * The share dialog may open: the account is in self-use, the server allows sharing now and some tier can take the
 * listing (the dialog then asks for the tier and the price; with no tier left there is nothing it could send).
 */
const canShare = computed(() => state.value === 'selfUse' && props.view.can_list && !blockedSelf.value && pickable.value.length > 0)
/** The share dialog may be confirmed: a tier that can be picked and, for an ask tier, a valid price while free pricing is open. */
const canSubmitShare = computed(
  () =>
    canShare.value &&
    !!sellTier.value &&
    pickable.value.some((x) => x.group_id === sellTier.value?.group_id) &&
    (!sellIsAsk.value || (freeOpen.value && sellAskCheck.value !== null && 'ask' in sellAskCheck.value))
)
/** 切回自用 depends on can_unlist alone (never on next_switch_at or the reasons). */
const canSelfUse = computed(() => props.view.can_unlist)
/**
 * An ask listing while free pricing is closed can go back to 自用 at any time: the card says that the
 * cooldown still limits sharing again afterwards (the general cooldown rule is on top of the page).
 */
const reshareRuleShown = computed(() => cooldown.value > 0 && state.value === 'shared' && props.view.can_unlist && listedAsk.value && !freeOpen.value)
/** The next-switch time explains a wait; while shared with 切回自用 open there is none to explain. */
const nextSwitchShown = computed(() => !!props.view.next_switch_at && !(state.value === 'shared' && props.view.can_unlist) && !blockedSelf.value)
/** The switch this card offers is open now. */
const switchOpen = computed(() => (state.value === 'shared' ? props.view.can_unlist : state.value === 'selfUse' && props.view.can_list))

/**
 * The tier a share would sell in, as shown to the owner: the picked one with several, the only one
 * otherwise (shown read-only, the PUT then names none). null when there is none to show.
 */
const sellTier = computed<MarketTierOption | null>(() => {
  if (needsPick.value) return tiers.value.find((x) => x.group_id === choice.value) ?? null
  return tiers.value.length === 1 ? tiers.value[0] : null
})
/** Sharing would go into an ask tier: it needs a sell price. */
const sellIsAsk = computed(() => state.value === 'selfUse' && isAskTier(sellTier.value))
const sellRange = computed(() => (sellIsAsk.value ? tierAskRange(sellTier.value) : null))
const sellAskCheck = computed(() => (sellIsAsk.value ? checkAsk(askInput.value, sellRange.value) : null))
const sellAskError = computed(() => {
  const c = sellAskCheck.value
  if (!c || !('problem' in c) || !askTouched.value) return ''
  return askProblemText(c.problem, sellRange.value)
})
/** The typed sell price, normalised, when it is valid for the picked tier; null otherwise. */
const sellAsk = computed(() => {
  const c = sellAskCheck.value
  return c && 'ask' in c ? c.ask : null
})
/** 「= 官方价的 14%」 next to the field: the typed number read as a percent, "—" until it reads as a price. */
function typedPercent(input: string): string {
  const c = checkAsk(input, null)
  return 'ask' in c ? (listPercent(c.ask) ?? '—') : '—'
}

/* ---------- Model multipliers of a tier (the Fable note) ---------- */

/**
 * The tier's per-model multipliers as lines ("Fable 按 2.5 倍计（例：14% → 35%）", the example from `price` when it is
 * valid): [] when the tier's group has none; null when they are unknown (not read, the read failed, the group is not
 * among mine, an older server): the dialog then says in general words that some models count more.
 */
function modelLines(groupId: number | null | undefined, price: string | null): string[] | null {
  const all = hosted.groupModelRates
  if (groupId == null || all === null) return null
  const map = all[groupId]
  if (map === undefined) return null
  const from = price ? listPercent(price) : null
  return modelRateItems(map).map((i) => {
    const to = from && i.rate > 0 ? listPercentTimes(price, i.num) : null
    return t('keys.modelRate', { name: i.label, rate: i.num }) + (from && to ? t('keys.modelRateExample', { from, to }) : '')
  })
}
/** The price a fixed tier sells at (its rate as a decimal string), for the multiplier example. */
function fixedPrice(tier: MarketTierOption | null): string | null {
  return tier && !isAskTier(tier) && Number.isFinite(tier.rate_multiplier) && tier.rate_multiplier > 0 ? tier.rate_multiplier.toFixed(4) : null
}
const shareModelLines = computed(() => modelLines(sellTier.value?.group_id, sellIsAsk.value ? sellAsk.value : fixedPrice(sellTier.value)))

/* ---------- While listed in an ask tier: current price and 改价 ---------- */

/** The tier the account is listed in, as offered by its 套餐 (null: not in the list any more). */
const currentTier = computed(() => (state.value === 'shared' ? tiers.value.find((x) => x.group_id === props.view.selected_group_id) ?? null : null))
const listedAsk = computed(() => state.value === 'shared' && (isAskTier(currentTier.value) || !!props.view.ask_rate))
const currentRange = computed(() => (isAskTier(currentTier.value) ? tierAskRange(currentTier.value) : null))
/** Local clock, moved forward when next_ask_change_at passes (the server still decides). */
const nowMs = ref(Date.now())
let askTimer: ReturnType<typeof setTimeout> | null = null
function clearAskTimer(): void {
  if (askTimer) clearTimeout(askTimer)
  askTimer = null
}
const nextAskAt = computed(() => {
  const at = props.view.next_ask_change_at
  return typeof at === 'string' && at && !Number.isNaN(Date.parse(at)) ? at : null
})
const askLocked = computed(() => !!nextAskAt.value && Date.parse(nextAskAt.value) > nowMs.value)
watch(
  nextAskAt,
  (at) => {
    clearAskTimer()
    nowMs.value = Date.now()
    if (!at) return
    const ms = Date.parse(at) - Date.now()
    // At most a day (1440 minutes); a second late for clock skew.
    if (ms > 0 && ms <= 25 * 3600_000) {
      askTimer = setTimeout(() => {
        askTimer = null
        nowMs.value = Date.now()
      }, ms + 1000)
    }
  },
  { immediate: true }
)
/** 改价 can be offered: listed in a known ask tier, free pricing open, not too soon. */
const canReprice = computed(
  () => !props.blocked && listedAsk.value && isAskTier(currentTier.value) && freeOpen.value && !closed.value && !askLocked.value && props.view.selected_group_id != null
)

const repricing = ref(false)
/** 改价 was clicked and the listing is being read before the dialog opens. */
const repriceOpening = ref(false)
const newAsk = ref('')
const repriceError = ref('')
/** The price change being confirmed: the listing version, tier and range it was opened for. */
let repriceAsked: { version: number; tier: string } | null = null
/** The typed new price, normalised, when the confirm would accept it; null otherwise. */
const newAskValid = computed(() => {
  const c = checkAsk(newAsk.value, currentRange.value)
  return 'ask' in c ? c.ask : null
})
/** What the typed new price would pay me per $1 of official-price usage ("—" until it is valid). */
const newPerDollar = computed(() => perDollar(newAskValid.value))
const repriceModelLines = computed(() => modelLines(props.view.selected_group_id, newAskValid.value))

function tierKey(tier: MarketTierOption | null): string {
  return JSON.stringify(tier ? { id: tier.group_id, pricing: tier.pricing ?? 'fixed', min: tier.ask_min ?? null, max: tier.ask_max ?? null, step: tier.ask_step ?? null } : null)
}

/**
 * Reads the listing first, so the dialog shows the current rank and is confirmed against the current
 * version. The read holds the page's action lock (no other confirmation can open meanwhile). The dialog
 * opens only when that read was taken: a failed read says so, an older one is replaced by the page's
 * own re-read (the owner then opens it again).
 */
async function openReprice(): Promise<void> {
  if (busy.value || !canReprice.value || repriceOpening.value) return
  repriceOpening.value = true
  hosted.ownerBusy = props.view.account_id
  const session = hosted.session()
  let adopted = false
  error.value = ''
  try {
    const fresh = await marketApi.getListing(props.view.account_id)
    if (hosted.session() !== session || !mounted) return
    adopted = props.apply(fresh)
    await nextTick()
  } catch (e) {
    if (hosted.session() === session && mounted) error.value = t(marketErrorKey(e))
  } finally {
    repriceOpening.value = false
    if (hosted.session() === session) hosted.ownerBusy = null
  }
  if (!adopted || hosted.session() !== session || !mounted || busy.value || !canReprice.value) return
  repriceAsked = { version: props.view.version, tier: tierKey(currentTier.value) }
  hosted.loadGroupModelRates()
  const current = checkAsk(props.view.ask_rate ?? '', null)
  newAsk.value = 'ask' in current ? current.ask : ''
  repriceError.value = ''
  repricing.value = true
}

function cancelReprice(): void {
  if (sending.value) return
  repricing.value = false
  repriceAsked = null
}

async function confirmReprice(): Promise<void> {
  const pending = repriceAsked
  if (!repricing.value || !pending || sending.value) return
  if (props.view.version !== pending.version || tierKey(currentTier.value) !== pending.tier || !canReprice.value) {
    repricing.value = false
    repriceAsked = null
    error.value = t('market.changedReconfirm')
    return
  }
  const checked = checkAsk(newAsk.value, currentRange.value)
  if ('problem' in checked) {
    repriceError.value = askProblemText(checked.problem, currentRange.value)
    return
  }
  if (samePrice(checked.ask, props.view.ask_rate)) {
    repriceError.value = t('market.askSame')
    return
  }
  repriceError.value = ''
  sending.value = true
  const groupId = props.view.selected_group_id as number
  const session = hosted.session()
  try {
    // A price change is the same PUT as listing: read the listing first, so a dialog left open while
    // the account went back to 自用 elsewhere (another tab) cannot list it again.
    let fresh: OwnerMarketView
    try {
      fresh = await marketApi.getListing(props.view.account_id)
    } catch (e) {
      if (hosted.session() !== session || !mounted) return
      error.value = t(marketErrorKey(e))
      app.notify('error', error.value)
      emit('reload')
      return
    }
    if (hosted.session() !== session || !mounted) return
    const freshTier = fresh.allowed_tiers.find((x) => x.group_id === fresh.selected_group_id) ?? null
    if (shareState(fresh) !== 'shared' || fresh.selected_group_id !== groupId || fresh.version !== pending.version || tierKey(freshTier) !== pending.tier) {
      props.apply(fresh)
      error.value = t('market.changedReconfirm')
      return
    }
    // The fresh view decides whether a price change may go now (the 共享/自用 cooldown never blocks it).
    const freshNextAsk = fresh.next_ask_change_at && Date.parse(fresh.next_ask_change_at) > Date.now() ? fresh.next_ask_change_at : null
    const freshBlock = marketClosed(fresh) ? 'market.repriceMarketClosed' : fresh.free_pricing_enabled !== true ? 'market.errors.MARKET_FREE_PRICING_DISABLED' : ''
    if (freshBlock || freshNextAsk) {
      props.apply(fresh)
      error.value = freshBlock ? t(freshBlock) : ''
      if (!freshBlock) {
        askTooSoon.value = true
        askTooSoonAt.value = freshNextAsk
      }
      return
    }
    await send('ask', { listed: true, group_id: groupId, ask_rate: checked.ask })
  } finally {
    sending.value = false
    repricing.value = false
    repriceAsked = null
  }
}

/** Read the view again after `ms`, for next_switch_at `at`; `retry`: counts as one of the 3 retries when it fires. */
function reloadLater(at: string, ms: number, retry: boolean): void {
  clearCooldownTimer()
  timerFor = at
  cooldownTimer = setTimeout(() => {
    cooldownTimer = null
    timerFor = null
    if (retry && retryFor === at) retries++
    if (mounted) emit('reload')
  }, ms)
}

/**
 * Every new view: when the cooldown ends, read it again (the server decides whether the switch is
 * open). If the time already passed and the switch is still closed (clock skew, a late write), read
 * again after 5 s, 15 s, 60 s (counted when they fire), then stop until the time changes. A timer
 * already pending for the same time is kept. A view that opens the switch also clears a cooldown
 * refusal shown earlier.
 */
watch(
  () => props.view,
  (v) => {
    if (cooldownHit.value && (!v.next_switch_at || switchOpen.value)) {
      cooldownHit.value = false
      cooldownAt.value = null
    }
    const at = v.next_switch_at
    const ms = at ? Date.parse(at) - Date.now() : NaN
    if (!at || !Number.isFinite(ms)) {
      clearCooldownTimer()
      retryFor = null
      return
    }
    if (retryFor !== at) {
      retryFor = at
      retries = 0
    }
    if (ms <= 0 && (switchOpen.value || state.value === 'notGranted')) {
      clearCooldownTimer()
      return
    }
    // Same time, timer already waiting: keep it (do not restart or re-count it).
    if (cooldownTimer && timerFor === at) return
    clearCooldownTimer()
    // A second late (clock skew); beyond the longest cooldown (168 h) a reload of the page will do.
    if (ms > 0) {
      if (ms <= 169 * 3600_000) reloadLater(at, ms + 1000, false)
      return
    }
    if (retries < COOLDOWN_RETRY_MS.length) reloadLater(at, COOLDOWN_RETRY_MS[retries], true)
  },
  { immediate: true }
)

/** "12/02 09:16（约 23 小时后）"; with the page's 显示完整金额和时间 switch, the full moment with seconds. */
function when(iso: string): string {
  return whenWithRelative(iso, intlLocale(), t, Date.now(), hosted.showExact)
}

/** A price change refused as too soon: its time comes from the error, else from the view read again. */
const askTooSoon = ref(false)
const askTooSoonAt = ref<string | null>(null)
const planCooldownHit = ref(false)
const planCooldownAt = ref<string | null>(null)

/* ---------- Owner self-service plan change (self-use only, 24h cooldown, admin lockable) ---------- */

const planOptions = computed<OwnerPlanKindOption[]>(() => props.view.available_plan_kinds ?? [])
const planLocked = computed(() => props.view.plan_locked === true)
const planCooldownHours = computed(() => props.view.plan_change_cooldown_hours ?? 0)
const nextPlanChangeAt = computed(() => {
  const at = props.view.next_plan_change_at
  return typeof at === 'string' && at && !Number.isNaN(Date.parse(at)) ? at : null
})
const planCooldownActive = computed(() => !!nextPlanChangeAt.value && Date.parse(nextPlanChangeAt.value) > nowMs.value)
let planCooldownTimer: ReturnType<typeof setTimeout> | null = null
let planTimerFor: string | null = null
function clearPlanCooldownTimer(): void {
  if (planCooldownTimer) clearTimeout(planCooldownTimer)
  planCooldownTimer = null
  planTimerFor = null
}
watch(
  nextPlanChangeAt,
  (at) => {
    if (!at) {
      clearPlanCooldownTimer()
      return
    }
    if (planCooldownTimer && planTimerFor === at) return
    clearPlanCooldownTimer()
    const ms = Date.parse(at) - Date.now()
    if (ms > 0 && ms <= 25 * 3600_000) {
      planTimerFor = at
      planCooldownTimer = setTimeout(() => {
        planCooldownTimer = null
        planTimerFor = null
        nowMs.value = Date.now()
        if (mounted) emit('reload')
      }, ms + 1000)
    }
  },
  { immediate: true }
)
watch(
  () => [props.view.can_change_plan, nextPlanChangeAt.value, nowMs.value] as const,
  ([canChange, nextAt, now]) => {
    if (!planCooldownHit.value) return
    const at = planCooldownAt.value ?? nextAt
    if (canChange === true || !at || Date.parse(at) <= now) {
      planCooldownHit.value = false
      planCooldownAt.value = null
    }
  }
)
function isSamePlanOption(opt: OwnerPlanKindOption): boolean {
  return props.currentKind === opt.kind && props.view.plan === opt.market_plan
}
const hasAlternativePlan = computed(() => planOptions.value.some((o) => !isSamePlanOption(o)))
const canChangePlan = computed(
  () => state.value === 'selfUse' && !props.blocked && props.view.can_change_plan === true && hasAlternativePlan.value && !planLocked.value && !planCooldownActive.value
)

const changingPlan = ref(false)
const pickedPlanKind = ref('')
const planChangeError = ref('')
let planChangeVersion: number | null = null

const pickedPlanOption = computed(() => planOptions.value.find((o) => o.kind === pickedPlanKind.value) ?? null)
const pickedPlanUnchanged = computed(() => {
  const opt = pickedPlanOption.value
  if (!opt) return true
  return isSamePlanOption(opt)
})

function planOptionLabel(opt: OwnerPlanKindOption): string {
  const kindLabel = planKindName(opt.kind) || opt.kind
  if (opt.market_plan === opt.kind) return kindLabel
  return t('market.changePlanOptionWithTier', { kind: kindLabel, plan: sellPlanName(opt.market_plan) || opt.market_plan })
}

function openChangePlan(): void {
  if (busy.value || !canChangePlan.value) return
  planChangeVersion = props.view.version
  const cur = props.currentKind
  if (cur && planOptions.value.some((o) => o.kind === cur)) {
    pickedPlanKind.value = cur
  } else {
    const byMarket = planOptions.value.find((o) => o.market_plan === props.view.plan)
    pickedPlanKind.value = byMarket?.kind ?? planOptions.value[0]?.kind ?? ''
  }
  planChangeError.value = ''
  error.value = ''
  planCooldownHit.value = false
  planCooldownAt.value = null
  changingPlan.value = true
}

function cancelChangePlan(): void {
  if (sending.value) return
  changingPlan.value = false
  planChangeVersion = null
}

async function confirmChangePlan(): Promise<void> {
  if (!changingPlan.value || sending.value || hosted.ownerBusy !== null) return
  const opt = pickedPlanOption.value
  if (!opt) return
  if (pickedPlanUnchanged.value) {
    planChangeError.value = t('market.changePlanSame')
    return
  }
  if (planChangeVersion !== props.view.version || !canChangePlan.value) {
    changingPlan.value = false
    planChangeVersion = null
    error.value = t('market.changedReconfirm')
    return
  }
  sending.value = true
  planChangeError.value = ''
  error.value = ''
  planCooldownHit.value = false
  planCooldownAt.value = null
  hosted.ownerBusy = props.view.account_id
  const session = hosted.session()
  hosted.beginListingWrite()
  const accountId = props.view.account_id
  const chosenKind = opt.kind
  try {
    const nextView = await marketApi.changePlan(accountId, chosenKind)
    if (hosted.session() !== session || !mounted) return
    if (props.apply(nextView)) {
      app.notify('ok', t('market.changePlanDone', { kind: planKindName(chosenKind) || chosenKind }))
    }
  } catch (e) {
    if (hosted.session() !== session || !mounted) return
    if (isPlanChangeCooldownError(e)) {
      planCooldownHit.value = true
      planCooldownAt.value = errorNextPlanChangeAt(e)
    } else {
      error.value = t(marketErrorKey(e))
    }
    app.notify('error', errorText.value)
    emit('reload')
  } finally {
    sending.value = false
    changingPlan.value = false
    planChangeVersion = null
    if (hosted.session() === session) {
      hosted.ownerBusy = null
      if (!mounted) hosted.notifyListingChanged(accountId)
      hosted.endListingWrite()
      hosted.notifyMarketWritten(accountId)
    }
  }
}

const errorText = computed(() => {
  if (askTooSoon.value) {
    const at = askTooSoonAt.value ?? nextAskAt.value
    return at ? t('market.askTooSoon', { time: when(at) }) : t('market.askTooSoonNoTime')
  }
  if (planCooldownHit.value) {
    const at = planCooldownAt.value ?? nextPlanChangeAt.value
    return at ? t('market.planChangeCooldownHit', { time: when(at) }) : t('market.planChangeCooldownHitNoTime')
  }
  if (!cooldownHit.value) return error.value
  const at = cooldownAt.value ?? props.view.next_switch_at
  return at ? t('market.cooldownHit', { time: when(at) }) : t('market.cooldownHitNoTime')
})

// A view (or the clock) that lets the price change again also clears an earlier "too soon".
watch(
  () => [props.view, askLocked.value, nowMs.value] as const,
  () => {
    if (!askTooSoon.value || askLocked.value) return
    const at = askTooSoonAt.value
    if (!at || Date.parse(at) <= nowMs.value) {
      askTooSoon.value = false
      askTooSoonAt.value = null
    }
  }
)

/** Why a tier cannot take a listing now ('' when it can): gone, an admin binding, or own price while free pricing is closed. */
function tierProblem(tier: MarketTierOption): string {
  if (!tier.available) return t('market.tierGone')
  if (tier.admin_member) return t('market.tierAdminMember')
  if (isAskTier(tier) && !freeOpen.value) return t('market.freePricingClosed')
  return ''
}

/** The model-multiplier note of a price dialog: the tier's lines, nothing when it has none, general words when unknown. */
function modelNote(lines: string[] | null): string {
  if (lines === null) return t('market.modelRateUnknown')
  return lines.length ? t('market.modelRates', { list: lines.join(' · ') }) : ''
}

/** A tier the owner cannot pick: gone, an admin binding, or an ask tier while free pricing is closed. */
function unpickable(tier: MarketTierOption): boolean {
  return !pickable.value.some((x) => x.group_id === tier.group_id)
}

/** A tier's price: 「固定价：官方价的 160%」, or for an ask tier the range the owner fills in (「可填 0.20–0.60，每档 0.05」). */
function pricingText(tier: MarketTierOption): string {
  if (!isAskTier(tier)) return t('market.fixedPrice', { pct: ratePercent(tier.rate_multiplier) ?? '—' })
  return rangeText(tierAskRange(tier))
}

/** 「T2-Max · 官方价的 160%」 for a fixed tier (its rate is the price, said like every other price on the page); an ask tier by its name. */
function tierName(id: number | null): string {
  const tier = tiers.value.find((x) => x.group_id === id)
  // Gone from the plan: its price is unknown here (or my own, when the server still sends it), never left unsaid.
  if (!tier) return id != null ? `#${id} · ${t('market.askTimes', { pct: sharedPricePercent(props.view) })}` : '—'
  // An own-price tier: its name only (my price is on the line below).
  return isAskTier(tier) ? tier.name : `${tier.name} · ${t('market.askTimes', { pct: ratePercent(tier.rate_multiplier) ?? '—' })}`
}

const confirmBody = computed(() => {
  const hours = cooldown.value
  if (confirming.value === 'self') return hours > 0 ? t('market.confirmSelfBody', { hours }) : t('market.confirmSelfBodyNoCooldown')
  return hours > 0 ? t('market.confirmShareBody', { hours }) : t('market.confirmShareBodyNoCooldown')
})

const changePlanBody = computed(() =>
  planCooldownHours.value > 0 ? t('market.changePlanBody', { hours: planCooldownHours.value }) : t('market.changePlanBodyNoCooldown')
)

const repriceBody = computed(() => (cooldown.value > 0 ? t('market.repriceBody', { hours: cooldown.value }) : t('market.repriceBodyNoCooldown')))
/** 同档报价排名 of the current price, when the server reports one (listed at a free price) and it is not stale. */
const rankShown = computed(() => listedAsk.value && !props.rankStale && props.view.ask_rank != null && props.view.ask_rank_total != null)

/** What a switch sends, from the dialog as it is now (share: the picked tier and the typed price). */
function buildBody(direction: Direction): OwnerMarketUpdate {
  if (direction === 'self') return { listed: false }
  // An ask tier always names its group and carries the sell price.
  if (sellIsAsk.value && sellTier.value) return sellAsk.value ? { listed: true, group_id: sellTier.value.group_id, ask_rate: sellAsk.value } : { listed: true, group_id: sellTier.value.group_id }
  return needsPick.value && choice.value != null ? { listed: true, group_id: choice.value } : { listed: true }
}

/** The switch is still allowed by the view on screen (the dialog may have stayed open across a re-read). */
function stillAllowed(direction: Direction): boolean {
  return direction === 'self' ? state.value === 'shared' && canSelfUse.value : canShare.value
}

/**
 * Opens a confirmation. 切回自用: what it sends is fixed now. 共享: the dialog holds the tier and the price; it
 * remembers only the listing version it opened on (a write elsewhere meanwhile closes it at confirm).
 */
function ask(direction: Direction): void {
  if (busy.value || !stillAllowed(direction)) return
  asked = { version: props.view.version, tiers: tiersKey(), body: direction === 'self' ? buildBody('self') : null }
  if (direction === 'share') {
    preselect()
    askInput.value = ''
    askTouched.value = false
    hosted.loadGroupModelRates()
  }
  error.value = ''
  confirming.value = direction
}

/**
 * The tiers change while the share dialog is open (a re-read): what the owner was choosing from is gone, so the
 * dialog closes at once and says so (nothing is sent; the owner opens it again on the new tiers).
 */
watch(tiers, () => {
  if (confirming.value !== 'share' || !asked || sending.value || tiersKey() === asked.tiers) return
  confirming.value = null
  asked = null
  error.value = t('market.tierChangedReconfirm')
})

function cancelConfirm(): void {
  if (sending.value) return
  confirming.value = null
  asked = null
}

/**
 * Confirms the open switch. Sharing freezes the tier and price on screen at this click (the snapshot) and sends
 * exactly that; the fields are off while it is out. Nothing is sent when the listing changed since the dialog
 * opened, or (sharing) when the dialog does not hold a valid choice.
 */
async function confirmSwitch(): Promise<void> {
  const direction = confirming.value
  const pending = asked
  if (!direction || !pending || sending.value) return
  if (direction === 'share' && !canSubmitShare.value) {
    askTouched.value = true
    return
  }
  const snapshot = direction === 'share' ? buildBody('share') : pending.body
  const tierChanged = direction === 'share' && tiersKey() !== pending.tiers
  if (!snapshot || tierChanged || props.view.version !== pending.version || !stillAllowed(direction)) {
    confirming.value = null
    asked = null
    error.value = t(tierChanged ? 'market.tierChangedReconfirm' : 'market.changedReconfirm')
    cooldownHit.value = false
    return
  }
  sending.value = true
  try {
    await send(direction, snapshot)
  } finally {
    sending.value = false
    confirming.value = null
    asked = null
  }
}

function doneText(action: Action, body: OwnerMarketUpdate): string {
  if (action === 'ask') return t('market.askChanged', { pct: body.listed && body.ask_rate ? askPercent(body.ask_rate) : '—' })
  return t(action === 'share' ? 'market.sharedDone' : 'market.selfUseDone')
}

/** A refused sell price: the valid range from the refusal (else the tier's own), so the owner can fix it. */
function askInvalidText(e: unknown): string {
  const r = errorAskRange(e) ?? (sellIsAsk.value ? sellRange.value : currentRange.value)
  return r ? t('market.errors.MARKET_ASK_INVALID_RANGE', { range: rangeText(r) }) : t('market.errors.MARKET_ASK_INVALID')
}

async function send(action: Action, body: OwnerMarketUpdate): Promise<void> {
  if (hosted.ownerBusy !== null) return
  error.value = ''
  cooldownHit.value = false
  cooldownAt.value = null
  askTooSoon.value = false
  askTooSoonAt.value = null
  planCooldownHit.value = false
  planCooldownAt.value = null
  hosted.ownerBusy = props.view.account_id
  const session = hosted.session()
  // Until the account list is read again after this write, pages that judge from it claim nothing about sharing.
  hosted.beginListingWrite()
  const accountId = props.view.account_id
  try {
    const view = await marketApi.setListing(accountId, body)
    // Signed out / another user meanwhile: this answer is not theirs to see. Page left: the page on
    // screen re-reads the account instead (finally below); this card neither applies nor announces it.
    if (hosted.session() !== session || !mounted) return
    tierRequired.value = false
    if (action === 'share') {
      askInput.value = ''
      askTouched.value = false
    }
    // Announced only when the page took this answer (an older one is replaced by a fresh read).
    if (props.apply(view)) app.notify('ok', doneText(action, body))
  } catch (e) {
    if (hosted.session() !== session || !mounted) return
    if (isCooldownError(e)) {
      cooldownHit.value = true
      cooldownAt.value = errorNextSwitchAt(e)
    } else if (isAskChangeTooSoonError(e)) {
      askTooSoon.value = true
      askTooSoonAt.value = errorNextAskChangeAt(e)
    } else if (isAskInvalidError(e)) {
      error.value = askInvalidText(e)
    } else {
      // Several tiers after all: show the picker (the re-read below brings the list).
      if (isTierRequiredError(e)) tierRequired.value = true
      const key = marketErrorKey(e)
      const r = errorReason(e)
      error.value = key === 'market.errors.MARKET_ACCOUNT_NOT_ELIGIBLE' && r ? t(key) + t('market.reasonSep') + t(reasonKey(r)) : t(key)
    }
    // Also page-level: the re-read below may change this block (e.g. revoked), the message must stay visible.
    app.notify('error', errorText.value)
    // The server state may differ from what is shown (cooldown, revoked, tier gone…): read it again.
    emit('reload')
  } finally {
    if (hosted.session() === session) {
      hosted.ownerBusy = null
      // Answered after this page was left: the page on screen now re-reads this account.
      if (!mounted) hosted.notifyListingChanged(props.view.account_id)
    }
    // Whatever the answer (also after this page was left; a failed or lost reply may follow a committed write):
    // the write is over, the account list (API keys, overview) is read again and the other accounts' tier
    // ranks are hidden and read again. Nothing is re-sent. A new session's store was reset already.
    if (hosted.session() === session) {
      hosted.endListingWrite()
      hosted.notifyMarketWritten(accountId)
    }
  }
}
</script>

<template>
  <div class="mt-3 border-y border-rule-soft py-3" :data-testid="`market-${view.account_id}`">
    <!-- 自用 | 共享: the pressed side is the current state; the other side opens its confirmation -->
    <div class="flex flex-wrap items-center gap-x-3 gap-y-2">
      <h4 :id="`market-title-${view.account_id}`" class="text-sm font-semibold">{{ t('market.sectionTitle') }}</h4>
      <span v-if="state === 'notGranted'" class="tag tag-off" data-testid="market-state">{{ t(revoked ? 'market.state_revoked' : 'market.state_notGranted') }}</span>
      <span v-else-if="blockedSelf" class="tag tag-off" data-testid="market-state">{{ t('market.state_selfUse') }}</span>
      <div v-else role="group" :aria-labelledby="`market-title-${view.account_id}`" class="flex rounded border border-rule p-0.5" data-testid="market-mode">
        <button
          v-if="state === 'shared'"
          type="button"
          class="h-8 rounded-[3px] px-3 text-sm text-ink-2 transition-colors duration-150 hover:text-ink disabled:cursor-not-allowed disabled:opacity-50 disabled:hover:text-ink-2 max-sm:h-11 max-sm:px-4"
          :aria-pressed="false"
          :disabled="busy || !canSelfUse"
          data-testid="market-self-use"
          @click="ask('self')"
        >
          {{ t('market.segSelf') }}
        </button>
        <span v-else class="inline-flex h-8 items-center rounded-[3px] bg-blue px-3 text-sm text-on-blue max-sm:h-11 max-sm:px-4" aria-current="true" data-testid="market-state">{{ t('market.state_selfUse') }}</span>
        <span v-if="state === 'shared'" class="inline-flex h-8 items-center rounded-[3px] bg-blue px-3 text-sm text-on-blue max-sm:h-11 max-sm:px-4" aria-current="true" data-testid="market-state">{{ t('market.state_shared') }}</span>
        <button
          v-else
          type="button"
          class="h-8 rounded-[3px] px-3 text-sm text-ink-2 transition-colors duration-150 hover:text-ink disabled:cursor-not-allowed disabled:opacity-50 disabled:hover:text-ink-2 max-sm:h-11 max-sm:px-4"
          :aria-pressed="false"
          :disabled="busy || !canShare"
          data-testid="market-share"
          @click="ask('share')"
        >
          {{ t('market.segShare') }}
        </button>
      </div>
      <!--
        The tier: when the 套餐 has several, when it is gone from it, or when it is a fixed price (its rate is the price).
        One own-price tier is the 套餐 itself (on the card's type line) and its price is on the line below.
      -->
      <span v-if="state === 'shared' && view.selected_group_id != null && (tiers.length > 1 || !currentTier || !isAskTier(currentTier))" class="text-xs text-ink-2" data-testid="market-current-tier">
        {{ t('market.currentTier', { tier: tierName(view.selected_group_id) }) }}
      </span>
      <span v-if="state !== 'notGranted' && view.plan && !planShown" class="text-xs text-ink-3" data-testid="market-plan">
        {{ t('market.plan', { plan: sellPlanName(view.plan) }) }}
      </span>
      <button
        v-if="canChangePlan"
        type="button"
        class="btn btn-quiet btn-sm max-sm:min-h-11"
        :disabled="busy"
        data-testid="market-change-plan"
        @click="openChangePlan"
      >
        {{ t('market.changePlan') }}
      </button>
    </div>

    <template v-if="state === 'notGranted'">
      <p v-if="platformUnsupported" class="mt-1 text-xs text-ink-2" data-testid="market-not-granted">
        {{ t(platformUnavailable ? 'market.reason_platform_not_available' : 'market.reason_platform_not_anthropic') }}
      </p>
      <p v-else class="mt-1 text-xs text-ink-2" data-testid="market-not-granted">{{ t(revoked ? 'market.revoked' : 'market.notGranted') }}<CommunityLink kind="admin" /></p>
      <p v-if="closed" class="mt-1 text-xs text-ink-3" data-testid="market-closed">{{ t('market.marketClosed') }}</p>
    </template>

    <template v-else>
      <p v-if="modeHintKey" class="mt-2 text-xs text-ink-2" data-testid="market-mode-hint">{{ t(modeHintKey) }}</p>
      <!-- Listed at my own price: the price, 改价 and its rank -->
      <div v-if="listedAsk" class="mt-2 flex flex-wrap items-center gap-x-3 gap-y-1 text-sm" data-testid="market-ask-current">
        <span class="text-ink-2">
          {{ t('market.currentAsk') }}
          <span class="num font-medium text-ink" data-testid="market-ask-rate">{{ t('market.askTimes', { pct: askPercent(view.ask_rate) }) }}</span>
        </span>
        <button v-if="!blocked" type="button" class="btn btn-line btn-sm max-sm:min-h-11" :disabled="busy || !canReprice || repriceOpening" data-testid="market-ask-change" @click="openReprice">{{ t('market.reprice') }}</button>
        <span v-if="nextAskAt && askLocked" class="text-xs text-ink-3" data-testid="market-next-ask">{{ t('market.nextAskChange', { time: when(nextAskAt) }) }}</span>
        <span v-if="!freeOpen" class="text-xs text-ink-3" data-testid="market-ask-closed">{{ t('market.freePricingClosedListed') }}</span>
      </div>
      <p v-if="rankShown" class="mt-1 text-xs text-ink-2" :title="t('market.rankHint')" data-testid="market-rank">
        {{ t('market.rank', { rank: view.ask_rank, total: view.ask_rank_total }) }}
      </p>
      <!-- Self-use whose only tier cannot take a listing now: said here, so a disabled confirm is not the first news -->
      <p v-if="state === 'selfUse' && !blockedSelf && !needsPick && sellTier && tierProblem(sellTier)" class="mt-1 text-xs text-ink-2" data-testid="market-sell-tier">
        {{ t('market.sellTier', { tier: sellTier.name }) }} <span class="text-ink-3">· {{ tierProblem(sellTier) }}</span>
      </p>
      <p v-if="closed" class="mt-1 text-xs text-warn" data-testid="market-closed">{{ closedCanLeave ? t('market.marketClosedShared') : t('market.marketClosed') }}</p>
      <ul v-if="reasons.length" class="mt-2 space-y-0.5 text-xs text-warn" data-testid="market-reasons">
        <li v-for="r in reasons" :key="r">· {{ r }}<CommunityLink v-if="needsAdmin(r)" kind="admin" /></li>
      </ul>
    </template>

    <!--
      Shared on a closed market with switching back open: no cooldown applies, so no time.
      Shared with 切回自用 open (can_unlist alone decides; e.g. an ask listing while free pricing is closed):
      no "next switch" time either, it would read as a wait for the open button.
    -->
    <p v-if="state !== 'notGranted' && planLocked" class="mt-2 text-xs text-ink-3" data-testid="market-plan-locked">
      {{ t('market.planLockedHint') }}<CommunityLink kind="admin" />
    </p>
    <p v-else-if="state !== 'notGranted' && planCooldownActive && nextPlanChangeAt" class="mt-2 text-xs text-ink-3" data-testid="market-next-plan-change">
      {{ t('market.nextPlanChange', { time: when(nextPlanChangeAt) }) }}
    </p>
    <p v-if="!closedCanLeave && (nextSwitchShown || reshareRuleShown)" class="mt-2 flex flex-wrap gap-x-3 gap-y-0.5 text-xs text-ink-3">
      <span v-if="nextSwitchShown && view.next_switch_at" data-testid="market-next-switch">{{ t('market.nextSwitch', { time: when(view.next_switch_at) }) }}</span>
      <span v-if="reshareRuleShown" data-testid="market-cooldown-rule">{{ t('market.cooldownRuleReshare', { hours: cooldown }) }}</span>
    </p>
    <p v-if="errorText" class="mt-2 text-sm text-seal" role="alert" data-testid="market-error">{{ errorText }}<CommunityLink v-if="needsAdmin(errorText)" kind="admin" /></p>

    <ConfirmDialog
      :open="confirming !== null"
      :title="confirming === 'self' ? t('market.confirmSelfTitle', { name: accountName }) : t('market.confirmShareTitle', { name: accountName })"
      :body="confirmBody"
      :confirm-label="confirming === 'self' ? t('market.backToSelf') : t('market.startShare')"
      :busy="busy"
      :confirm-disabled="confirming === 'share' && !canSubmitShare"
      @confirm="confirmSwitch"
      @cancel="cancelConfirm"
    >
      <!-- Sharing: the whole decision in one place (tier, price and what it means), confirmed as shown -->
      <div v-if="confirming === 'share'" class="mt-4 space-y-2 text-sm" data-testid="market-share-form">
        <fieldset v-if="needsPick && tiers.length" :disabled="busy">
          <legend class="label">{{ t('market.pickTier') }}</legend>
          <div class="mt-1 flex flex-col gap-2" role="radiogroup" :aria-label="t('market.pickTier')">
            <label
              v-for="tier in tiers"
              :key="tier.group_id"
              class="flex cursor-pointer flex-wrap items-center gap-x-2 gap-y-0.5 rounded border px-3 py-1.5 text-sm max-sm:min-h-11"
              :class="[choice === tier.group_id ? 'border-blue bg-blue-wash' : 'border-rule', unpickable(tier) ? 'cursor-not-allowed opacity-60' : '']"
              :data-testid="`market-tier-${tier.group_id}`"
            >
              <input v-model="choice" type="radio" :name="`market-tier-${view.account_id}`" :value="tier.group_id" :disabled="unpickable(tier)" class="accent-[var(--blue)]" />
              <span>{{ tier.name }}</span>
              <span class="num text-ink-2" :data-testid="`market-tier-price-${tier.group_id}`">{{ pricingText(tier) }}</span>
              <span v-if="tierProblem(tier)" class="text-xs text-ink-3">{{ tierProblem(tier) }}</span>
            </label>
          </div>
        </fieldset>
        <p v-else-if="sellTier && !isAskTier(sellTier)" class="text-ink" data-testid="market-share-fixed">{{ t('market.fixedPrice', { pct: ratePercent(sellTier.rate_multiplier) ?? '—' }) }}</p>
        <p v-if="!needsPick && sellTier && tierProblem(sellTier)" class="text-xs text-warn" data-testid="market-share-tier-problem">{{ tierProblem(sellTier) }}</p>
        <p v-if="needsPick && choice == null" class="text-xs text-ink-3" data-testid="market-pick-first">{{ t('market.pickFirst') }}</p>

        <form v-if="sellIsAsk && freeOpen" novalidate data-testid="market-ask-form" @submit.prevent="confirmSwitch">
          <label class="block">
            <span class="label">{{ t('market.askLabel') }}</span>
            <span class="mt-1 flex flex-wrap items-center gap-x-2 gap-y-1">
              <input
                v-model="askInput"
                type="text"
                inputmode="decimal"
                autocomplete="off"
                class="field num h-9 w-28 max-sm:h-11"
                :aria-invalid="sellAskError ? 'true' : undefined"
                :aria-describedby="`market-ask-range-${view.account_id}${sellAskError ? ` market-ask-error-${view.account_id}` : ''}`"
                :disabled="busy"
                data-testid="market-ask-input"
                @input="askTouched = true"
              />
              <span class="text-xs text-ink-3" data-testid="market-ask-unit">{{ t('market.askUnit') }}</span>
              <span class="num font-medium text-ink" aria-live="polite" data-testid="market-ask-percent">{{ t('market.askEquals', { pct: typedPercent(askInput) }) }}</span>
            </span>
          </label>
          <p :id="`market-ask-range-${view.account_id}`" class="mt-1 text-xs text-ink-3" data-testid="market-ask-range">{{ rangeText(sellRange) }}</p>
          <p v-if="sellAskError" :id="`market-ask-error-${view.account_id}`" class="mt-1 text-xs text-seal" role="alert" data-testid="market-ask-error">{{ sellAskError }}</p>
        </form>
        <!-- Always said: "—" until a tier (and, for an own price, a valid price) is chosen -->
        <p class="text-ink" data-testid="market-ask-per-dollar">{{ t('market.perDollar', { amount: perDollar(!sellTier ? null : sellIsAsk ? (freeOpen ? sellAsk : null) : fixedPrice(sellTier)) }) }}</p>
        <p class="text-xs text-ink-2" data-testid="market-share-owner-share">{{ t('market.ownerShare', { pct: sharePct || '—' }) }}</p>
        <p v-if="modelNote(shareModelLines)" class="text-xs text-ink-2" data-testid="market-share-model-rates">{{ modelNote(shareModelLines) }}</p>
        <p v-if="sellIsAsk && freeOpen" class="text-xs text-ink-3" data-testid="market-confirm-ask-note">{{ t('market.confirmAskNote') }}</p>
      </div>
    </ConfirmDialog>

    <ConfirmDialog
      :open="repricing"
      :title="t('market.repriceTitle', { name: accountName })"
      :body="repriceBody"
      :confirm-label="t('market.repriceConfirm')"
      :busy="busy || sending"
      @confirm="confirmReprice"
      @cancel="cancelReprice"
    >
      <div class="mt-4 space-y-2 text-sm">
        <form novalidate data-testid="market-reprice-form" @submit.prevent="confirmReprice">
          <label class="block">
            <span class="label">{{ t('market.askNewLabel') }}</span>
            <span class="mt-1 flex flex-wrap items-center gap-x-2 gap-y-1">
              <input
                v-model="newAsk"
                type="text"
                inputmode="decimal"
                autocomplete="off"
                class="field num h-9 w-28 max-sm:h-11"
                :aria-invalid="repriceError ? 'true' : undefined"
                :aria-describedby="`market-reprice-range-${view.account_id}${repriceError ? ` market-reprice-error-${view.account_id}` : ''}`"
                :disabled="busy || sending"
                data-testid="market-reprice-input"
                @input="repriceError = ''"
              />
              <span class="text-xs text-ink-3" data-testid="market-reprice-unit">{{ t('market.askUnit') }}</span>
              <span class="num font-medium text-ink" aria-live="polite" data-testid="market-reprice-percent">{{ t('market.askEquals', { pct: typedPercent(newAsk) }) }}</span>
            </span>
          </label>
          <p :id="`market-reprice-range-${view.account_id}`" class="mt-1 text-xs text-ink-3" data-testid="market-reprice-range">{{ rangeText(currentRange) }}</p>
          <p v-if="repriceError" :id="`market-reprice-error-${view.account_id}`" class="mt-1 text-sm text-seal" role="alert" data-testid="market-reprice-error">{{ repriceError }}</p>
        </form>
        <p class="text-ink" data-testid="market-reprice-per-dollar">{{ t('market.perDollar', { amount: newPerDollar }) }}</p>
        <p class="text-xs text-ink-2" data-testid="market-reprice-share">{{ t('market.ownerShare', { pct: sharePct || '—' }) }}</p>
        <div class="text-xs" data-testid="market-reprice-rank">
          <p class="text-ink-2">{{ rankShown ? t('market.rank', { rank: view.ask_rank, total: view.ask_rank_total }) : t('market.rankUnknown', { rank: '—' }) }}</p>
          <p class="text-ink-3" data-testid="market-reprice-rank-hint">{{ t('market.rankHint') }}</p>
        </div>
        <p v-if="modelNote(repriceModelLines)" class="text-xs text-ink-2" data-testid="market-reprice-model-rates">{{ modelNote(repriceModelLines) }}</p>
      </div>
    </ConfirmDialog>

    <ConfirmDialog
      :open="changingPlan"
      :title="t('market.changePlanTitle', { name: accountName })"
      :body="changePlanBody"
      :confirm-label="t('market.changePlanSave')"
      :busy="busy || sending"
      :confirm-disabled="!pickedPlanOption || pickedPlanUnchanged"
      @confirm="confirmChangePlan"
      @cancel="cancelChangePlan"
    >
      <div class="mt-4 space-y-2 text-sm" data-testid="market-plan-form">
        <fieldset :disabled="busy || sending">
          <legend class="label">{{ t('market.changePlanPickLabel') }}</legend>
          <div class="mt-1 flex flex-col gap-2" role="radiogroup" :aria-label="t('market.changePlanPickLabel')">
            <label
              v-for="opt in planOptions"
              :key="opt.kind"
              class="flex cursor-pointer items-center gap-2 rounded border px-3 py-1.5 text-sm max-sm:min-h-11"
              :class="pickedPlanKind === opt.kind ? 'border-blue bg-blue-wash' : 'border-rule'"
              :data-testid="`market-plan-opt-${opt.kind}`"
            >
              <input
                v-model="pickedPlanKind"
                type="radio"
                :name="`market-plan-${view.account_id}`"
                :value="opt.kind"
                class="accent-[var(--blue)]"
                @change="planChangeError = ''"
              />
              <span>{{ planOptionLabel(opt) }}</span>
            </label>
          </div>
        </fieldset>
        <p v-if="planChangeError" class="text-xs text-seal" role="alert" data-testid="market-plan-error">{{ planChangeError }}</p>
      </div>
    </ConfirmDialog>
  </div>
</template>
