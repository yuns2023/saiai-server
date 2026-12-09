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
 * Free pricing (自由价): sharing into an ask tier needs my sell price (checked
 * here against the tier's range and grid; the server decides); while listed
 * there the card shows the current price, my share at the current cut ("—"
 * when the server does not say), its allowed range and the 同档报价排名 of
 * that price, and offers 改价 (not a 共享 / 自用 switch, but
 * limited by its own minimum interval; the dialog reads the listing first so
 * its rank is current).
 * The parent owns the view; this component sends the switch and hands the
 * server's answer back (`updated`), or asks for a fresh read (`reload`).
 * After an accepted change the hosted-account list is read again, so pages
 * that judge from it (API keys, overview) agree with this card.
 */
import { computed, nextTick, onUnmounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { marketApi, type MarketTierOption, type OwnerMarketUpdate, type OwnerMarketView } from '@/api/market'
import CommunityLink from '@/components/CommunityLink.vue'
import ConfirmDialog from '@/components/ConfirmDialog.vue'
import { intlLocale } from '@/i18n'
import { rate, whenWithRelative } from '@/lib/format'
import { ownerPerDollar, sellPlanName, sharePercent } from '@/lib/hosted'
import { useAdminContact } from '@/lib/contact'
import {
  askPercent,
  checkAsk,
  errorAskRange,
  errorNextAskChangeAt,
  errorNextSwitchAt,
  errorReason,
  isAskChangeTooSoonError,
  isAskInvalidError,
  isAskTier,
  isCooldownError,
  isTierRequiredError,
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
/** "$0.032" per $1 of standard usage at this sell price and the current cut; '' when either is unknown. */
function perDollar(ask: string | null | undefined): string {
  const v = ownerPerDollar(ask, props.view.owner_share_rate)
  return v ? `$${v}` : ''
}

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
 * What the owner confirms: the body built when the dialog opened, the listing version it was built
 * from and the tier (id + rate) shown. If the view changes meanwhile (new version, tier swapped or
 * repriced, permission lost), nothing is sent.
 */
let asked: { version: number; body: OwnerMarketUpdate; tier: { id: number; rate: number; pricing: string; range: string } | null } | null = null
/** This card's own switch is in flight (the dialog then stays open; Esc does not hide it). */
const sending = ref(false)
const error = ref('')
/** A cooldown refusal: its time comes from the error, else from the view read again right after. */
const cooldownHit = ref(false)
const cooldownAt = ref<string | null>(null)

// Preselect the current tier, else the only pickable one.
watch(
  () => [props.view.selected_group_id, props.view.version, props.view.allowed_tiers] as const,
  () => {
    const sel = props.view.selected_group_id
    if (sel != null && pickable.value.some((x) => x.group_id === sel)) choice.value = sel
    else if (choice.value == null || !pickable.value.some((x) => x.group_id === choice.value)) choice.value = pickable.value.length === 1 ? pickable.value[0].group_id : null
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

/** The range next to a price input: multiples and the step, as the owner types them. */
function rangeText(r: AskRange | null): string {
  return r ? t('market.askRange', { min: priceText(r.min), max: priceText(r.max), step: priceText(r.step) }) : t('market.askRangeUnknown')
}

function askProblemText(problem: AskProblem, r: AskRange | null): string {
  if (problem === 'range' || problem === 'grid') return t(`market.ask_${problem}`, { range: rangeText(r) })
  return t(`market.ask_${problem}`)
}

const canShare = computed(
  () =>
    props.view.can_list &&
    !blockedSelf.value &&
    (!needsPick.value || (choice.value != null && pickable.value.some((x) => x.group_id === choice.value))) &&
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
/** What the typed sell price would pay me per $1 of standard usage (only for a valid price). */
const sellPerDollar = computed(() => {
  const c = sellAskCheck.value
  return c && 'ask' in c ? perDollar(c.ask) : ''
})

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
/** What the typed new price would pay me per $1 of standard usage (only for a price the confirm would accept). */
const newPerDollar = computed(() => {
  const c = checkAsk(newAsk.value, currentRange.value)
  return 'ask' in c ? perDollar(c.ask) : ''
})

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

const errorText = computed(() => {
  if (askTooSoon.value) {
    const at = askTooSoonAt.value ?? nextAskAt.value
    return at ? t('market.askTooSoon', { time: when(at) }) : t('market.askTooSoonNoTime')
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

/** A tier the owner cannot pick: gone, an admin binding, or an ask tier while free pricing is closed. */
function unpickable(tier: MarketTierOption): boolean {
  return !pickable.value.some((x) => x.group_id === tier.group_id)
}

/** A tier's price: 「固定价 ×1.6」 or 「自由价（区间 0.20–0.60，步长 0.05）」. */
function pricingText(tier: MarketTierOption): string {
  if (!isAskTier(tier)) return t('market.fixedPrice', { rate: rate(tier.rate_multiplier) })
  const r = tierAskRange(tier)
  return r ? t('market.askPrice', { range: rangeText(r) }) : t('market.askPriceNoRange')
}

/** 「T2-Max · 官方价的 160%」 for a fixed tier (its rate is the price, said like every other price on the page). */
function tierName(id: number | null): string {
  const tier = tiers.value.find((x) => x.group_id === id)
  // Gone from the plan: its price is unknown here (or my own, when the server still sends it), never left unsaid.
  if (!tier) return id != null ? `#${id} · ${t('market.askTimes', { pct: sharedPricePercent(props.view) })}` : '—'
  return isAskTier(tier) ? `${tier.name} · ${t('market.askShort')}` : `${tier.name} · ${t('market.askTimes', { pct: ratePercent(tier.rate_multiplier) ?? '—' })}`
}

const confirmBody = computed(() => {
  const hours = cooldown.value
  if (confirming.value === 'self') return hours > 0 ? t('market.confirmSelfBody', { hours }) : t('market.confirmSelfBodyNoCooldown')
  return hours > 0 ? t('market.confirmShareBody', { hours }) : t('market.confirmShareBodyNoCooldown')
})

const repriceBody = computed(() => (cooldown.value > 0 ? t('market.repriceBody', { hours: cooldown.value }) : t('market.repriceBodyNoCooldown')))
/** 同档报价排名 of the current price, when the server reports one (listed at a free price) and it is not stale. */
const rankShown = computed(() => listedAsk.value && !props.rankStale && props.view.ask_rank != null && props.view.ask_rank_total != null)

function tierLabel(tier: MarketTierOption): string {
  return `${tier.name} · ${pricingText(tier)}`
}

function buildBody(direction: Direction): OwnerMarketUpdate {
  if (direction === 'self') return { listed: false }
  // An ask tier always names its group and carries the sell price.
  const c = sellAskCheck.value
  if (sellIsAsk.value && sellTier.value) return c && 'ask' in c ? { listed: true, group_id: sellTier.value.group_id, ask_rate: c.ask } : { listed: true, group_id: sellTier.value.group_id }
  return needsPick.value && choice.value != null ? { listed: true, group_id: choice.value } : { listed: true }
}

/** The switch is still allowed by the view on screen (the dialog may have stayed open across a re-read). */
function stillAllowed(direction: Direction): boolean {
  return direction === 'self' ? state.value === 'shared' && canSelfUse.value : state.value === 'selfUse' && canShare.value
}

function shownTier(direction: Direction): { id: number; rate: number; pricing: string; range: string } | null {
  const tier = direction === 'share' ? sellTier.value : null
  return tier ? { id: tier.group_id, rate: tier.rate_multiplier, pricing: tier.pricing ?? 'fixed', range: tierKey(tier) } : null
}

/** The tier and sell price named in the open confirmation (as they were when the dialog opened). */
const confirmTier = ref('')
const confirmAsk = ref('')

function ask(direction: Direction): void {
  if (direction === 'share' && sellIsAsk.value) askTouched.value = true
  if (busy.value || !stillAllowed(direction)) return
  const body = buildBody(direction)
  asked = { version: props.view.version, body, tier: shownTier(direction) }
  confirmTier.value = direction === 'share' && sellTier.value ? tierLabel(sellTier.value) : ''
  confirmAsk.value = body.listed && body.ask_rate ? askPercent(body.ask_rate) : ''
  confirming.value = direction
}

function cancelConfirm(): void {
  if (sending.value) return
  confirming.value = null
  asked = null
}

async function confirmSwitch(): Promise<void> {
  const direction = confirming.value
  const pending = asked
  if (!direction || !pending) return
  // The listing changed while the dialog was open: what was confirmed may no longer be what would be sent.
  const tierNow = shownTier(direction)
  const tierChanged = JSON.stringify(tierNow) !== JSON.stringify(pending.tier)
  const now = buildBody(direction)
  if (tierChanged || props.view.version !== pending.version || !stillAllowed(direction) || JSON.stringify(now) !== JSON.stringify(pending.body)) {
    confirming.value = null
    asked = null
    error.value = t(tierChanged ? 'market.tierChangedReconfirm' : 'market.changedReconfirm')
    cooldownHit.value = false
    return
  }
  sending.value = true
  try {
    await send(direction, pending.body)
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
    <!-- 自用 | 共享: the pressed side is the current state; the other side is the switch (confirmed first) -->
    <div class="flex flex-wrap items-center gap-x-3 gap-y-2">
      <h4 :id="`market-title-${view.account_id}`" class="text-sm font-semibold">{{ t('market.sectionTitle') }}</h4>
      <!-- Sharing at my own price: the price comes first (also in the tab order), then 共享 -->
      <label v-if="state === 'selfUse' && sellIsAsk && freeOpen && !blockedSelf" class="flex items-center gap-2">
        <span class="text-sm text-ink-2">{{ t('market.askLabel') }}</span>
        <input
          v-model="askInput"
          type="text"
          inputmode="decimal"
          autocomplete="off"
          class="field num h-9 w-24"
          :aria-invalid="sellAskError ? 'true' : undefined"
          :aria-describedby="`market-ask-hint-${view.account_id}`"
          :disabled="busy"
          data-testid="market-ask-input"
          @input="askTouched = true"
        />
        <span class="text-xs text-ink-3" data-testid="market-ask-unit">{{ t('market.askUnit') }}</span>
      </label>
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
    </div>

    <template v-if="state === 'notGranted'">
      <p class="mt-1 text-xs text-ink-2" data-testid="market-not-granted">{{ t(revoked ? 'market.revoked' : 'market.notGranted') }}<CommunityLink kind="admin" /></p>
      <p v-if="closed" class="mt-1 text-xs text-ink-3" data-testid="market-closed">{{ t('market.marketClosed') }}</p>
    </template>

    <template v-else>
      <p v-if="modeHintKey" class="mt-2 text-xs text-ink-2" data-testid="market-mode-hint">{{ t(modeHintKey) }}</p>
      <!-- Listed at my own price: the price, its range, 改价 and its rank -->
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
      <p v-if="state === 'selfUse' && !blockedSelf && !needsPick && sellTier && (!(sellIsAsk && freeOpen) || !sellTier.available || sellTier.admin_member)" class="mt-1 text-xs text-ink-2" data-testid="market-sell-tier">
        {{ t('market.sellTier', { tier: tierLabel(sellTier) }) }}
        <span v-if="!sellTier.available" class="text-ink-3">· {{ t('market.tierGone') }}</span>
        <span v-else-if="sellTier.admin_member" class="text-ink-3">· {{ t('market.tierAdminMember') }}</span>
        <span v-else-if="sellIsAsk && !freeOpen" class="text-ink-3">· {{ t('market.freePricingClosed') }}</span>
      </p>
      <p v-if="closed" class="mt-1 text-xs text-warn" data-testid="market-closed">{{ closedCanLeave ? t('market.marketClosedShared') : t('market.marketClosed') }}</p>
      <ul v-if="reasons.length" class="mt-2 space-y-0.5 text-xs text-warn" data-testid="market-reasons">
        <li v-for="r in reasons" :key="r">· {{ r }}<CommunityLink v-if="needsAdmin(r)" kind="admin" /></li>
      </ul>

      <fieldset v-if="needsPick && tiers.length && !blockedSelf" class="mt-3" :disabled="busy">
        <legend class="label">{{ t('market.pickTier') }}</legend>
        <div class="mt-1 flex flex-wrap gap-2" role="radiogroup" :aria-label="t('market.pickTier')">
          <label
            v-for="tier in tiers"
            :key="tier.group_id"
            class="flex cursor-pointer items-center gap-2 rounded border px-3 py-1.5 text-sm"
            :class="[
              choice === tier.group_id ? 'border-blue bg-blue-wash' : 'border-rule',
              unpickable(tier) ? 'cursor-not-allowed opacity-60' : ''
            ]"
            :data-testid="`market-tier-${tier.group_id}`"
          >
            <input
              v-model="choice"
              type="radio"
              :name="`market-tier-${view.account_id}`"
              :value="tier.group_id"
              :disabled="unpickable(tier)"
              class="accent-[var(--blue)]"
            />
            <span>{{ tier.name }}</span>
            <span class="num text-ink-2" :data-testid="`market-tier-price-${tier.group_id}`">{{ pricingText(tier) }}</span>
            <span v-if="!tier.available" class="text-xs text-ink-3">{{ t('market.tierGone') }}</span>
            <span v-else-if="tier.admin_member" class="text-xs text-ink-3">{{ t('market.tierAdminMember') }}</span>
            <span v-else-if="isAskTier(tier) && !freeOpen" class="text-xs text-ink-3">{{ t('market.freePricingClosed') }}</span>
          </label>
        </div>
      </fieldset>

      <!-- Sharing at my own price: its range under the field, what a valid price pays me, and its problem -->
      <div v-if="sellIsAsk && freeOpen && !blockedSelf" class="mt-1 max-w-[34rem]" data-testid="market-ask-form">
        <p :id="`market-ask-hint-${view.account_id}`" class="mt-1 text-xs text-ink-3" data-testid="market-ask-hint">{{ rangeText(sellRange) }}</p>
        <p v-if="sellAskError" class="mt-1 text-xs text-seal" role="alert" data-testid="market-ask-error">{{ sellAskError }}</p>
        <p v-else-if="sellPerDollar && sharePct" class="mt-1 text-xs text-ink-2" data-testid="market-ask-per-dollar">{{ t('market.perDollar', { amount: sellPerDollar }) }}</p>
      </div>
      <p v-if="needsPick && view.can_list && choice == null && pickable.length > 1 && !blockedSelf" class="mt-2 text-xs text-ink-3">{{ t('market.pickFirst') }}</p>
    </template>

    <!--
      Shared on a closed market with switching back open: no cooldown applies, so no time.
      Shared with 切回自用 open (can_unlist alone decides; e.g. an ask listing while free pricing is closed):
      no "next switch" time either, it would read as a wait for the open button.
    -->
    <p v-if="!closedCanLeave && (nextSwitchShown || reshareRuleShown)" class="mt-2 flex flex-wrap gap-x-3 gap-y-0.5 text-xs text-ink-3">
      <span v-if="nextSwitchShown && view.next_switch_at" data-testid="market-next-switch">{{ t('market.nextSwitch', { time: when(view.next_switch_at) }) }}</span>
      <span v-if="reshareRuleShown" data-testid="market-cooldown-rule">{{ t('market.cooldownRuleReshare', { hours: cooldown }) }}</span>
    </p>
    <p v-if="errorText" class="mt-2 text-sm text-seal" role="alert" data-testid="market-error">{{ errorText }}<CommunityLink v-if="needsAdmin(errorText)" kind="admin" /></p>

    <ConfirmDialog
      :open="confirming !== null"
      :title="confirming === 'self' ? t('market.confirmSelfTitle') : t('market.confirmShareTitle')"
      :body="confirmBody"
      :confirm-label="confirming === 'self' ? t('market.backToSelf') : t('market.startShare')"
      :busy="busy"
      @confirm="confirmSwitch"
      @cancel="cancelConfirm"
    >
      <p v-if="confirming === 'share' && confirmTier" class="mt-2 text-sm text-ink" data-testid="market-confirm-tier">{{ t('market.sellTier', { tier: confirmTier }) }}</p>
      <template v-if="confirming === 'share' && confirmAsk">
        <p class="mt-1 text-sm text-ink" data-testid="market-confirm-ask">{{ t('market.confirmAsk', { pct: confirmAsk }) }}</p>
        <p class="mt-1 text-xs text-ink-3" data-testid="market-confirm-ask-note">{{ t('market.confirmAskNote') }}</p>
      </template>
    </ConfirmDialog>

    <ConfirmDialog
      :open="repricing"
      :title="t('market.repriceTitle')"
      :body="repriceBody"
      :confirm-label="t('market.repriceConfirm')"
      :busy="busy || sending"
      @confirm="confirmReprice"
      @cancel="cancelReprice"
    >
      <form class="mt-4" novalidate data-testid="market-reprice-form" @submit.prevent="confirmReprice">
        <label class="block">
          <span class="label">{{ t('market.askNewLabel') }}</span>
          <input
            v-model="newAsk"
            type="text"
            inputmode="decimal"
            autocomplete="off"
            class="field num mt-1 h-9 w-40"
            :aria-invalid="repriceError ? 'true' : undefined"
            :disabled="busy || sending"
            data-testid="market-reprice-input"
            @input="repriceError = ''"
          />
          <span class="ml-2 text-xs text-ink-3" data-testid="market-reprice-unit">{{ t('market.askUnit') }}</span>
          <span class="mt-1 block text-xs text-ink-3" data-testid="market-reprice-range">{{ rangeText(currentRange) }}</span>
        </label>
        <p v-if="newPerDollar && sharePct" class="mt-2 text-sm text-ink" data-testid="market-reprice-per-dollar">
          {{ t('market.perDollar', { amount: newPerDollar }) }}
        </p>
        <p class="mt-2 text-xs text-ink-3" data-testid="market-reprice-current">{{ t('market.currentAsk') }} {{ t('market.askTimes', { pct: askPercent(view.ask_rate) }) }}</p>
        <p class="mt-1 text-xs text-ink-3" data-testid="market-reprice-share">{{ t('market.ownerShare', { pct: sharePct || '—' }) }}</p>
        <p v-if="rankShown" class="mt-1 text-xs text-ink-3" data-testid="market-reprice-rank">
          {{ t('market.rank', { rank: view.ask_rank, total: view.ask_rank_total }) }} · {{ t('market.rankHint') }}
        </p>
        <p v-if="repriceError" class="mt-2 text-sm text-seal" role="alert" data-testid="market-reprice-error">{{ repriceError }}</p>
      </form>
    </ConfirmDialog>
  </div>
</template>
