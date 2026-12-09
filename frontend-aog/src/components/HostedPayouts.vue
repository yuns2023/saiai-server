<script setup lang="ts">
/**
 * 提现到钱包: send available earnings to a receiving address of my own
 * (networks and coins only from config.networks / config.assets — Solana
 * USDT only since 2026-12-06). Three parts:
 * - receiving addresses: one per network × coin, set or removed with the
 *   account password (and the two-factor code when it is on). A new or
 *   changed address can be used only after its cooling period (usable_at
 *   from the server, shown in local time). The platform creates nothing on
 *   chain: a Solana address must already hold a token account for the coin.
 * - the request form: one open request per owner (the server refuses a
 *   second one), amount with at most 2 decimals (never rounded) and at least
 *   the minimum (the only limit shown; there is no maximum), 提取全部 =
 *   available floored to cents. While the server has not opened payout
 *   requests, a notice takes the form's place.
 * - the history, newest first, with the explorer link once paid.
 * The root is `#payouts` (the earnings summary's 提现 button moves here); `present` says whether the section
 * is shown (false on a server without withdrawals). The two-step code field in the address dialog is left out
 * only when the account status says two-step verification is off (unknown: it stays).
 *
 * Every write (address set / removed, request, cancel) ends — success, error
 * or unknown — with hosted.notePayoutWritten(): this section re-reads config,
 * addresses and requests, the page re-reads the earnings summary and the
 * ledger. A read started before that bump is dropped, so it can neither show
 * older state nor clear an "unknown" marker. A request whose answer was lost
 * is kept (hosted.pendingPayout) and retried with the same request id and
 * payload; a double click cannot send two (hosted.payoutBusy).
 * An address set or removal whose answer was lost (5xx, network) is not
 * idempotent and is never sent again: the section says 「结果未知，正在核对…」,
 * reads the list, and then says what the list shows (saved / removed, or not
 * there yet with a refresh: the request may still be running).
 */
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import type { ApiError } from '@/api/client'
import { PAYOUT_NETWORKS, payoutsApi, type PayoutConfig, type PayoutDestination, type PayoutRequest } from '@/api/payouts'
import CommunityLink from '@/components/CommunityLink.vue'
import ConfirmDialog from '@/components/ConfirmDialog.vue'
import CopyButton from '@/components/CopyButton.vue'
import { intlLocale } from '@/i18n'
import { totpApi } from '@/api'
import { dateTime, shortTime, whenWithRelative } from '@/lib/format'
import { useAdminContact } from '@/lib/contact'
import { floorToCents, newRequestId, units, usdExact } from '@/lib/market'
import {
  belowPayoutMin,
  canCancel,
  checkPayoutAmount,
  definiteAddressError,
  definiteCreateError,
  explorerTxUrl,
  fillAllAllowed,
  fillAllAmount,
  isFinal,
  isSolana,
  networkLabel,
  openRequest,
  payoutErrorCode,
  payoutErrorKey,
  shortAddress,
  statusGroup
} from '@/lib/payouts'
import { useAppStore } from '@/stores/app'
import { useAuthStore } from '@/stores/auth'
import { useHostedStore, type PendingPayout } from '@/stores/hosted'

const PAGE_SIZE = 20

/** available: the earnings summary's available figure, null while it is being re-read or unknown. */
const props = defineProps<{ available: string | null }>()
const emit = defineEmits<{ present: [shown: boolean] }>()
const { t, te } = useI18n()
const needsAdmin = useAdminContact()
const app = useAppStore()
const hosted = useHostedStore()
const auth = useAuthStore()
// A payout sent without a definite answer survives reloads: resume it for this user.
hosted.loadPendingPayout(auth.user?.id)

/* ---------- Reads ---------- */
const config = ref<PayoutConfig | null>(null)
const configFailed = ref(false)
/** The payout write count when the config on screen was read (-1: never): a config read before the last write is not current. */
const configReadAt = ref(-1)
/** The server has no payout endpoints (404): the section is not shown. */
const notOnServer = ref(false)
watch(notOnServer, (gone) => emit('present', !gone), { immediate: true })

/** Two-step verification is known to be off for this account (status read): the code field is left out. */
const totpOff = ref(false)
/** The server asked for a two-step code anyway: the field shows from then on. */
const totpForced = ref(false)
let totpSeq = 0
async function loadTotp(): Promise<void> {
  const mine = ++totpSeq
  // Unknown until this read answers (two-step verification may have been turned on elsewhere): the field shows.
  totpOff.value = false
  try {
    const s = await totpApi.status()
    if (mine === totpSeq) totpOff.value = s?.enabled === false
  } catch {
    // Unknown: the field stays.
    if (mine === totpSeq) totpOff.value = false
  }
}
const showTotp = computed(() => !totpOff.value || totpForced.value)
// A code typed before the field went away is never sent: clear it when the field hides.
watch(showTotp, (shown) => {
  if (!shown) addr.totp = ''
})

/** null: not read yet. */
const destinations = ref<PayoutDestination[] | null>(null)
const destinationsFailed = ref(false)
/** An address change whose result is unknown: until a later read answers, the list may be out of date. */
const destinationsUnsure = ref(false)
/**
 * An address change answered with an unknown outcome, checked against the first list read sent after it (`write`:
 * the payout write count that read must carry). What was asked (mode, network, coin, address, the version removed)
 * and the version current before it; state: checking, then saved / removed, absent / present (not done as far as
 * the list shows, the request may still be running) or failed (the list read failed).
 */
const addrCheck = ref<{
  mode: 'set' | 'revoke'
  network: string
  asset: string
  address: string
  destId: number
  prevId: number | null
  write: number
  state: 'checking' | 'saved' | 'removed' | 'replaced' | 'absent' | 'unchanged' | 'present' | 'failed'
  usableAt: string | null
  /** The address now current for that network and coin when the removed version was replaced (from another tab). */
  current: string | null
} | null>(null)
function resolveAddrCheck(list: PayoutDestination[], write: number): void {
  const c = addrCheck.value
  // A save shown as done stays done; a removal is read again on every list (another tab may set a new address).
  if (!c || write < c.write || c.state === 'saved') return
  if (c.mode === 'set') {
    const d = list.find((x) => x.network === c.network && x.asset === c.asset && x.address === c.address)
    if (d && d.id !== c.prevId) {
      c.state = 'saved'
      c.usableAt = d.usable_at ?? null
    } else c.state = d ? 'unchanged' : 'absent'
  } else if (list.some((x) => x.id === c.destId)) c.state = 'present'
  else {
    const now = list.find((x) => x.network === c.network && x.asset === c.asset)
    c.state = now ? 'replaced' : 'removed'
    c.current = now ? now.address : null
  }
}
const addrCheckText = computed(() => {
  const c = addrCheck.value
  if (!c) return ''
  switch (c.state) {
    case 'checking':
      return t('common.outcomeChecking')
    case 'saved':
      return c.usableAt ? t('payouts.saved', { time: whenWithRelative(c.usableAt, intlLocale(), t) }) : t('payouts.savedNoTime')
    case 'removed':
      return t('payouts.removed')
    case 'replaced':
      return t('payouts.revokeCheckReplaced', { address: shortAddress(c.current ?? '') })
    case 'absent':
      return t('payouts.addressCheckAbsent')
    case 'unchanged':
      return t('payouts.addressCheckUnchanged')
    case 'present':
      return t('payouts.revokeCheckPresent')
    default:
      return t('payouts.addressCheckFailed')
  }
})
/** The payout write count when the list on screen was read (-1: never). */
const destinationsReadAt = ref(-1)
/**
 * Bumped whenever the recorded unconfirmed payout appears, changes or ends (this tab, another tab, a reload): reads
 * sent before are dropped, and the address list and the first page of requests must be read again before a retry.
 */
const localGen = ref(0)
const destinationsGen = ref(-1)
const requestsGen = ref(-1)

const requests = ref<PayoutRequest[]>([])
const requestsLoaded = ref(false)
const requestsFailed = ref(false)
/** The first page failed (whether there is an open request is then unknown); a failed "load more" does not count. */
const firstPageFailed = ref(false)
const requestsFailedMore = ref(false)
const requestsLoading = ref(false)
const nextCursor = ref<number | null>(null)
/** A request or cancel whose result is unknown: until a later read answers, the open request is unknown. */
const requestsUnsure = ref(false)

let configSeq = 0
let destinationsSeq = 0
let requestsSeq = 0

/** A read is current only while no payout write finished and the signed-in user did not change since it started. */
function readTag(): { write: number; session: number; gen: number } {
  return { write: hosted.payoutSeq, session: hosted.session(), gen: localGen.value }
}
function outdated(tag: { write: number; session: number; gen: number }): boolean {
  return tag.write !== hosted.payoutSeq || tag.session !== hosted.session() || tag.gen !== localGen.value
}

function isNotFound(e: unknown): boolean {
  return (e as Partial<ApiError> | undefined)?.status === 404
}

async function loadConfig(): Promise<void> {
  const mine = ++configSeq
  const tag = readTag()
  try {
    const c = await payoutsApi.config()
    if (mine !== configSeq || outdated(tag)) return
    config.value = c
    configReadAt.value = tag.write
    configFailed.value = false
    notOnServer.value = false
  } catch (e) {
    if (mine !== configSeq || outdated(tag)) return
    notOnServer.value = isNotFound(e)
    configFailed.value = !isNotFound(e)
  }
}

async function loadDestinations(): Promise<void> {
  const mine = ++destinationsSeq
  const tag = readTag()
  try {
    const d = await payoutsApi.destinations()
    if (mine !== destinationsSeq || outdated(tag)) return
    destinations.value = d.items
    destinationsReadAt.value = tag.write
    destinationsGen.value = tag.gen
    destinationsFailed.value = false
    destinationsUnsure.value = false
    resolveAddrCheck(d.items, tag.write)
  } catch {
    if (mine !== destinationsSeq || outdated(tag)) return
    destinationsFailed.value = true
    if (addrCheck.value?.state === 'checking' && tag.write >= addrCheck.value.write) addrCheck.value.state = 'failed'
  }
}

async function loadRequests(more = false): Promise<void> {
  const mine = ++requestsSeq
  const tag = readTag()
  requestsLoading.value = true
  requestsFailedMore.value = more
  try {
    const page = await payoutsApi.list(more ? nextCursor.value : null, PAGE_SIZE)
    if (mine !== requestsSeq || outdated(tag)) return
    requests.value = more ? [...requests.value, ...page.items] : page.items
    nextCursor.value = page.next_cursor
    requestsFailed.value = false
    if (!more) {
      requestsLoaded.value = true
      requestsGen.value = tag.gen
      requestsUnsure.value = false
      firstPageFailed.value = false
    }
    // The request whose answer was lost is on the server (any page): it was created, nothing to retry. Its absence
    // proves nothing (paging, or a request still in flight in another tab), so nothing is ever cleared for that.
    const p = hosted.pendingPayout
    if (p && page.items.some((r) => r.request_id === p.requestId)) void hosted.settlePendingPayout(p.requestId)
  } catch {
    if (mine !== requestsSeq || outdated(tag)) return
    requestsFailed.value = true
    if (!more) firstPageFailed.value = true
  } finally {
    if (mine === requestsSeq) requestsLoading.value = false
  }
}

function refreshAll(): void {
  void loadConfig()
  void loadDestinations()
  void loadRequests(false)
}

// Any payout write finished (here, or on an earlier visit of this page): read everything again.
watch(() => hosted.payoutSeq, refreshAll)
// The recorded payout appeared, changed or ended (here, another tab via the storage event, or a sync): what was
// read before no longer counts; read addresses and requests again before anything can be retried.
watch(
  () => hosted.pendingPayout?.requestId ?? null,
  (now, prev) => {
    if (now === prev) return
    localGen.value++
    refreshAll()
  }
)

onMounted(refreshAll)

/**
 * A cooling address becomes usable at usable_at: read the list again then (the server decides), so the form does
 * not keep saying "cooling" for the rest of the visit. One timer for the earliest deadline, capped at 24 h.
 */
let coolingTimer: number | undefined
watch(
  () => destinations.value,
  (list) => {
    window.clearTimeout(coolingTimer)
    const next = (list ?? [])
      .filter((d) => d.usable === false && d.usable_at)
      .map((d) => Date.parse(d.usable_at as string))
      .filter((at) => !Number.isNaN(at))
      .sort((a, b) => a - b)[0]
    if (next === undefined) return
    coolingTimer = window.setTimeout(() => void loadDestinations(), Math.min(Math.max(next - Date.now(), 0) + 2000, 24 * 3600_000))
  }
)
onBeforeUnmount(() => window.clearTimeout(coolingTimer))

/* ---------- Derived ---------- */
const requestsOpen = computed(() => config.value?.requests_open === true)
/** The server did not say whether requests are open (or the config could not be read): unknown, not "soon". */
const openUnknown = computed(() => config.value === null || config.value.requests_open === null)
/** Only the networks and coins the server listed (and this page knows); unknown lists offer nothing. */
const networks = computed(() => (config.value?.networks ?? []).filter((n) => (PAYOUT_NETWORKS as readonly string[]).includes(n)))
/** Coins: exactly the server's list (no page-side whitelist: the server decides what is offered, USDT only now). */
const assets = computed(() => (config.value?.assets ?? []).filter((a) => a !== ''))
const optionsKnown = computed(() => networks.value.length > 0 && assets.value.length > 0)
watch([networks, assets], ([n, a]) => {
  if (n.length && !n.includes(form.network)) form.network = n[0]
  if (a.length && !a.includes(form.asset)) form.asset = a[0]
  // An open "set address" dialog whose network or coin is no longer listed: closed and cleared (the address typed
  // may be for another chain), never re-pointed. A remove dialog keeps its target.
  if (addr.open && addr.mode === 'set' && !addrBusy.value && !listed(addr.network, addr.asset)) {
    addrGen++
    addr.open = false
    addr.address = ''
    addr.password = ''
    addr.totp = ''
    app.notify('error', t('payouts.optionsChanged'))
  }
})
const minUsd = computed(() => config.value?.min_usd ?? null)

/**
 * The address list on screen was read after the last payout write (and that read worked). Every action that
 * depends on it — change, remove, save again, request, retry — waits for this: the server acts on the CURRENT
 * version of a network and coin, which may no longer be the one shown.
 */
const destinationsFresh = computed(
  () =>
    destinations.value !== null &&
    destinationsReadAt.value === hosted.payoutSeq &&
    destinationsGen.value === localGen.value &&
    !destinationsFailed.value &&
    !destinationsUnsure.value
)

function destinationFor(network: string, asset: string): PayoutDestination | null {
  return destinations.value?.find((d) => d.network === network && d.asset === asset) ?? null
}

/** usable from the server; unknown (absent) is neither usable nor cooling. */
function destState(d: PayoutDestination): 'usable' | 'cooling' | 'unknown' {
  if (d.usable === true) return 'usable'
  if (d.usable === false) return 'cooling'
  return 'unknown'
}

function usableFrom(d: PayoutDestination): string {
  return whenWithRelative(d.usable_at, intlLocale(), t)
}

/** The request still in progress; null also while unknown (see requestsKnown). */
const current = computed(() => openRequest(requests.value))
/** Whether there is an open request is known: the first page was read, and no write since left it unknown. */
const requestsKnown = computed(() => requestsLoaded.value && requestsGen.value === localGen.value && !firstPageFailed.value && !requestsUnsure.value)

function moneyText(v: string | null | undefined): string {
  return usdExact(v)
}

function statusLabel(status: string): string {
  return t(`payouts.status_${statusGroup(status)}`)
}
function statusTag(status: string): string {
  const g = statusGroup(status)
  if (g === 'paid') return 'tag-ok'
  if (g === 'queued' || g === 'processing') return 'tag-warn'
  if (g === 'review' || g === 'unknown') return 'tag-bad'
  return 'tag-off'
}
/** When a final request became final, per its status (null = the server did not say: shown "—"). */
function finalAt(r: PayoutRequest): string | null {
  const g = statusGroup(r.status)
  return g === 'paid' ? r.paid_at : g === 'refunded' ? r.refunded_at : g === 'cancelled' ? r.cancelled_at : null
}
function txUrl(r: PayoutRequest): string | null {
  return explorerTxUrl(r.network, r.final_tx_id)
}
function when(iso: string | null): string {
  return shortTime(iso, intlLocale())
}
/**
 * The hint under the open request. "Processing" says whether it can still be cancelled (the server decides; a
 * request can be processing and still cancellable). Nothing names a limit or a reason.
 */
function openHint(r: PayoutRequest): string {
  const g = statusGroup(r.status)
  if (g === 'processing' && canCancel(r)) return t('payouts.hint_processingCancellable')
  return t(`payouts.hint_${g}`)
}

function errorText(e: unknown, values: Record<string, unknown> = {}): string {
  let key = payoutErrorKey(e)
  // "Set one with Forgot password" only where the sign-in page offers it; else an administrator has to help.
  if (key === 'payouts.errors.OWNER_PAYOUT_PASSWORD_NOT_SET' && !app.settings?.password_reset_enabled) key = 'payouts.errors.OWNER_PAYOUT_PASSWORD_NOT_SET_NO_RESET'
  const params = { min: usdExact(minUsd.value), ...values }
  return te(key) ? t(key, params) : t('payouts.errors.generic')
}

/* ---------- Guide ---------- */
const guideOpen = ref(true)
// Open while there is no address yet; once one is set it folds away (the owner can open it again).
watch(
  () => destinations.value?.length ?? null,
  (n) => {
    if (n !== null) guideOpen.value = n === 0
  }
)

/* ---------- Address dialog (set / remove) ---------- */
type AddressMode = 'set' | 'revoke'
/** destId (remove): the address version shown in the dialog; nothing is removed if the current one differs. */
const addr = reactive({ open: false, mode: 'set' as AddressMode, network: '', asset: '', address: '', destId: 0, password: '', totp: '', error: '' })
/** Bumped each time the dialog opens: an answer for an earlier opening never writes into this one. */
let addrGen = 0
const addrBusy = computed(() => hosted.payoutBusy === 'address' || hosted.payoutBusy === 'revoke')
const addrTarget = computed(() => destinationFor(addr.network, addr.asset))

/** The latest config that was read lists this network and coin. */
function listed(network: string, asset: string): boolean {
  return networks.value.includes(network) && assets.value.includes(asset)
}
/**
 * Retired: a current, readable config no longer lists it. While the config is unknown or its refresh failed nothing is
 * called retired.
 */
function retired(network: string, asset: string): boolean {
  return optionsKnown.value && !configFailed.value && !listed(network, asset)
}
/**
 * A new address only for a network and coin the latest config offers, and only while that config is current (a
 * failed refresh leaves an older list); an existing one of another network or coin can only be removed.
 */
function offered(network: string, asset: string): boolean {
  return !configFailed.value && listed(network, asset)
}

function openSetAddress(network?: string, asset?: string): void {
  if (hosted.payoutBusy || !destinationsFresh.value || !optionsKnown.value || configFailed.value) return
  if (network !== undefined && asset !== undefined && !offered(network, asset)) return
  addrGen++
  addr.mode = 'set'
  addr.network = network ?? (networks.value.includes(form.network) ? form.network : networks.value[0])
  addr.asset = asset ?? (assets.value.includes(form.asset) ? form.asset : assets.value[0])
  addr.address = ''
  addr.password = ''
  addr.totp = ''
  addr.error = ''
  addr.open = true
  // Asked again for this opening: an earlier "the server wants a code" does not carry over.
  totpForced.value = false
  void loadTotp()
}

function openRevoke(d: PayoutDestination): void {
  if (hosted.payoutBusy || !destinationsFresh.value) return
  addrGen++
  addr.mode = 'revoke'
  addr.network = d.network
  addr.asset = d.asset
  addr.address = d.address
  addr.destId = d.id
  addr.password = ''
  addr.totp = ''
  addr.error = ''
  addr.open = true
  // Asked again for this opening: an earlier "the server wants a code" does not carry over.
  totpForced.value = false
  void loadTotp()
}

function closeAddress(): void {
  if (addrBusy.value) return
  addr.open = false
  addr.password = ''
  addr.totp = ''
}

async function submitAddress(): Promise<void> {
  if (!addr.open || hosted.payoutBusy) return
  // One snapshot of what is sent; the answer is checked against it, never against the live form.
  const snap = { mode: addr.mode, network: addr.network, asset: addr.asset, address: addr.address.trim(), destId: addr.destId, password: addr.password, totp: showTotp.value ? addr.totp.trim() : '' }
  if (snap.mode === 'set' && !snap.address) {
    addr.error = t('payouts.addressRequired')
    return
  }
  // Never send a network or coin the latest config does not offer.
  if (snap.mode === 'set' && !offered(snap.network, snap.asset)) {
    addr.error = t('payouts.optionsUnknown')
    return
  }
  if (!snap.password) {
    addr.error = t('payouts.passwordRequired')
    return
  }
  // Only on a list read after the last write: the server acts on the current version of this network and coin.
  if (!destinationsFresh.value) {
    addr.error = t('payouts.addressesStale')
    return
  }
  // Remove: the version shown must still be the current one.
  if (snap.mode === 'revoke' && destinationFor(snap.network, snap.asset)?.id !== snap.destId) {
    addr.error = t('payouts.addressChangedReopen')
    return
  }
  const gen = addrGen
  const session = hosted.session()
  addr.error = ''
  addrCheck.value = null
  const prevId = destinationFor(snap.network, snap.asset)?.id ?? null
  hosted.payoutBusy = snap.mode === 'set' ? 'address' : 'revoke'
  try {
    if (snap.mode === 'set') {
      const saved = await payoutsApi.setDestination({ network: snap.network, asset: snap.asset, address: snap.address, password: snap.password, totp_code: snap.totp })
      if (session !== hosted.session()) return
      // Stored (2xx): the new version replaces the old one on screen at once (no action can reach the old one);
      // actions stay off until the list read below answers. Without a readable answer the list is unknown.
      if (saved && saved.network === snap.network && saved.asset === snap.asset && destinations.value) {
        destinations.value = [saved, ...destinations.value.filter((d) => !(d.network === snap.network && d.asset === snap.asset))]
      }
      if (!saved?.usable_at) destinationsUnsure.value = true
      app.notify('ok', saved?.usable_at ? t('payouts.saved', { time: whenWithRelative(saved.usable_at, intlLocale(), t) }) : t('payouts.savedNoTime'))
    } else {
      // The version shown: the server removes nothing if another one is current by now (DESTINATION_CHANGED).
      await payoutsApi.revokeDestination({ network: snap.network, asset: snap.asset, destination_id: snap.destId, password: snap.password, totp_code: snap.totp })
      if (session !== hosted.session()) return
      if (destinations.value) destinations.value = destinations.value.filter((d) => d.id !== snap.destId)
      app.notify('ok', t('payouts.removed'))
    }
    if (gen === addrGen) {
      addr.open = false
      addr.password = ''
      addr.totp = ''
    }
  } catch (e) {
    if (session !== hosted.session()) return
    if (definiteAddressError(e)) {
      if (payoutErrorCode(e) === 'OWNER_PAYOUT_TOTP_REQUIRED') totpForced.value = true
      const text = errorText(e, { asset: snap.asset, network: networkLabel(snap.network) })
      if (gen === addrGen && addr.open) addr.error = text
      else app.notify('error', text)
    } else {
      // Maybe stored: never sent again (a second version would restart the cooling period). The list read after
      // this write (finally below) decides what the section says.
      destinationsUnsure.value = true
      addrCheck.value = { mode: snap.mode, network: snap.network, asset: snap.asset, address: snap.address, destId: snap.destId, prevId, write: hosted.payoutSeq + 1, state: 'checking', usableAt: null, current: null }
      if (gen === addrGen) {
        addr.open = false
        addr.password = ''
        addr.totp = ''
      }
      app.notify('info', t('common.outcomeChecking'))
    }
  } finally {
    if (session === hosted.session()) {
      hosted.payoutBusy = null
      hosted.notePayoutWritten()
    }
  }
}

/* ---------- Request form ---------- */
/**
 * network / asset: '' until the config lists them (the watch above picks the first offered one); never a built-in
 * network or coin.
 */
const form = reactive({ network: '', asset: '', amount: '' })
const formError = ref('')
const formDest = computed(() => destinationFor(form.network, form.asset))
const pending = computed(() => hosted.pendingPayout)
const createBusy = computed(() => hosted.payoutBusy === 'create')

const allAmount = computed(() => fillAllAmount(props.available))
const allAllowed = computed(() => fillAllAllowed(allAmount.value, minUsd.value))
/** Available is known and under the minimum: one sentence instead of a form that cannot be sent. */
const belowMin = computed(
  () => !configFailed.value && !openUnknown.value && configReadAt.value === hosted.payoutSeq && belowPayoutMin(props.available, minUsd.value)
)
/** Available in cents for the form hint; "—" when unknown or unreadable (never "$0.00" for an unknown). */
const availableCents = computed(() => (units(props.available) === null ? '—' : usdExact(floorToCents(props.available))))
/** The only network × coin on offer already has an address: its row has 更换, the section needs no 设置 button. */
const addAddressShown = computed(
  () => !(networks.value.length === 1 && assets.value.length === 1 && destinationFor(networks.value[0], assets.value[0]) !== null)
)

/** Why the form cannot be sent right now ('' = it can). */
const blocked = computed<string>(() => {
  // Only values from the latest successful reads may authorise a request (a failed refresh leaves them stale).
  if (configFailed.value || openUnknown.value) return t('payouts.limitsUnknown')
  if (!optionsKnown.value) return t('payouts.optionsUnknown')
  if (!requestsOpen.value) return t('payouts.errors.OWNER_PAYOUT_NOT_AVAILABLE')
  if (!requestsKnown.value) return t('payouts.requestsUnsure')
  if (current.value) return t('payouts.errors.OWNER_PAYOUT_OPEN_REQUEST')
  if (destinationsFailed.value) return t('payouts.addressesUnknown')
  if (!destinationsFresh.value) return t('payouts.checking')
  const d = formDest.value
  if (!d) return t('payouts.needAddress', { network: networkLabel(form.network), asset: form.asset })
  const s = destState(d)
  if (s === 'cooling') return t('payouts.needCooling', { time: usableFrom(d) })
  if (s === 'unknown') return t('payouts.addressStateUnknown')
  if (props.available === null) return t('payouts.availableUnknown')
  if (minUsd.value === null) return t('payouts.limitsUnknown')
  return ''
})

function fillAll(): void {
  if (!allAllowed.value || allAmount.value === null) return
  form.amount = allAmount.value
  formError.value = ''
}

/** The submission waiting for confirmation (fixed when 申请提现 is clicked, or the recorded one for a retry). */
const confirmSnap = ref<PendingPayout | null>(null)
/** The confirmation is for a retry of a recorded submission (same id and payload). */
const confirmRetry = ref(false)

/** The amount problem of `amount` against the latest minimum and available figure ('' = fine). */
function amountProblem(amount: string): string {
  const checked = checkPayoutAmount(amount, { min: minUsd.value, available: props.available })
  if (!('problem' in checked)) return ''
  return t(`payouts.amount_${checked.problem}`, { min: usdExact(minUsd.value), available: availableCents.value })
}

function askSubmit(): void {
  if (hosted.payoutBusy) return
  // Another tab may have recorded a payout: show that one instead of starting a second.
  hosted.syncPendingPayout()
  if (pending.value || blocked.value) return
  const problem = amountProblem(form.amount)
  if (problem) {
    formError.value = problem
    return
  }
  const checked = checkPayoutAmount(form.amount, { min: minUsd.value, available: props.available }) as { amount: string }
  const d = formDest.value as PayoutDestination
  formError.value = ''
  confirmRetry.value = false
  // The request id is generated only when it is sent, under the per-user lock (see send).
  confirmSnap.value = { requestId: '', network: form.network, asset: form.asset, amount: checked.amount, destinationId: d.id, address: d.address }
}

function confirmBody(snap: PendingPayout): string {
  const values = { amount: usdExact(snap.amount), asset: snap.asset, network: networkLabel(snap.network), address: snap.address || '—' }
  if (!confirmRetry.value) return t('payouts.confirmBody', values)
  // A retry names the current usable address (only offered while it is the one recorded).
  return t('payouts.retryBody', { ...values, address: destinationFor(snap.network, snap.asset)?.address ?? '—' })
}

/**
 * Sends one submission. A new one gets its request id under the per-user lock, only when no other submission is
 * recorded (another tab may have started one), and is recorded (localStorage) before it is sent, so whatever happens
 * to this page the next attempt replays exactly this. It ends only with a definite answer or when it shows up in the
 * payout list (or when the owner explicitly drops it, see discardPending).
 */
async function send(base: PendingPayout, retry: boolean): Promise<void> {
  if (hosted.payoutBusy) return
  hosted.payoutBusy = 'create'
  const session = hosted.session()
  formError.value = ''
  let snap: PendingPayout
  if (retry) {
    hosted.syncPendingPayout()
    if (hosted.pendingPayout?.requestId !== base.requestId) {
      hosted.payoutBusy = null
      confirmSnap.value = null
      return
    }
    snap = base
  } else {
    let started: Awaited<ReturnType<typeof hosted.beginPayout>>
    try {
      // Re-checked under the lock on the latest state (address, offered options, open state, balance, limits).
      started = await hosted.beginPayout(() => ({ ...base, requestId: newRequestId() }), () => newSubmissionProblem(base))
    } catch {
      started = { result: 'storage', record: null }
    }
    if (session !== hosted.session()) return
    if (started.result !== 'started' || !started.record) {
      hosted.payoutBusy = null
      confirmSnap.value = null
      // pending: another tab recorded one — it is shown (and checked) instead; nothing new is sent.
      if (started.result === 'storage') formError.value = t('payouts.storageFailed')
      if (started.result === 'invalid') formError.value = started.reason ?? ''
      return
    }
    snap = started.record
  }
  try {
    // destination_id: the address version confirmed with this submission (recorded with it, so a retry repeats it).
    const res = await payoutsApi.create({ request_id: snap.requestId, network: snap.network, asset: snap.asset, amount: snap.amount, destination_id: snap.destinationId })
    if (session !== hosted.session()) return
    if (res && res.request_id === snap.requestId) {
      void hosted.settlePendingPayout(snap.requestId)
      form.amount = ''
      app.notify('ok', t(res.replayed ? 'payouts.replayed' : 'payouts.requested', { amount: usdExact(res.amount) }))
    } else {
      // A 2xx we cannot read: kept (a retry replays the same id); the list read below settles it.
      formError.value = t('payouts.unconfirmed')
    }
  } catch (e) {
    if (session !== hosted.session()) return
    if (retry && payoutErrorCode(e) === 'OWNER_PAYOUT_NOT_AVAILABLE') {
      // Payouts were closed after the first attempt: the gate answers before the body, so this says nothing about
      // whether that attempt was stored. The record is kept (the list settles it, or a retry once open again).
      formError.value = errorText(e, { asset: snap.asset, network: networkLabel(snap.network) })
    } else if (definiteCreateError(e)) {
      // Decided: nothing was created under this id (or it was used for something else) — never reuse it.
      void hosted.settlePendingPayout(snap.requestId)
      formError.value = errorText(e, { asset: snap.asset, network: networkLabel(snap.network) })
    } else {
      formError.value = t('payouts.unconfirmed')
    }
  } finally {
    if (session === hosted.session()) {
      // Whatever the answer, whether a request is open is known only from a list read sent after it.
      requestsUnsure.value = true
      confirmSnap.value = null
      confirmRetry.value = false
      hosted.payoutBusy = null
      hosted.notePayoutWritten()
    }
  }
}

/**
 * Why a new submission no longer holds on the latest reads ('' = it does): open, no open request, offered network
 * and coin, same usable address version, amount at least the minimum and within the available figure.
 */
function newSubmissionProblem(snap: PendingPayout): string {
  const d = destinationFor(snap.network, snap.asset)
  // Checked under the lock before the record is published: a network or coin the latest config does not offer is
  // refused here (a published record is never dropped for this reason; another tab may be reconciling it).
  return (
    blocked.value ||
    (offered(snap.network, snap.asset) ? '' : t('payouts.optionsUnknown')) ||
    (!d || d.id !== snap.destinationId || destState(d) !== 'usable' ? t('payouts.addressChangedConfirm') : '') ||
    amountProblem(snap.amount)
  )
}

function confirmSubmit(): void {
  const snap = confirmSnap.value
  if (!snap) return
  if (confirmRetry.value) {
    // The record is kept in every case below: only the retry is not sent.
    if (!networks.value.includes(snap.network) || !assets.value.includes(snap.asset)) {
      confirmSnap.value = null
      formError.value = t('payouts.optionsUnknown')
      return
    }
    if (!retryReady.value) {
      confirmSnap.value = null
      return
    }
    void send(snap, true)
    return
  }
  const reason = newSubmissionProblem(snap)
  if (reason) {
    confirmSnap.value = null
    formError.value = reason
    return
  }
  void send(snap, false)
}

/**
 * The recorded submission went to an address that is no longer the current one for its network and coin
 * (on a list read after the last write). Retrying would send it to the new address if the first attempt was
 * never stored: no retry then — the payout list decides whether it was stored. A record without its address
 * version (destinationId 0, unreadable) cannot be retried either: the server needs the version it was confirmed for.
 */
const pendingAddressChanged = computed(() => {
  const p = pending.value
  if (!p || !destinationsFresh.value) return false
  const d = destinationFor(p.network, p.asset)
  return !d || d.address !== p.address || p.destinationId <= 0 || d.id !== p.destinationId || destState(d) !== 'usable'
})
/**
 * A retry is offered only after the address list and the first page of requests were read since the record last
 * changed (and since the last payout write), and while the current usable address is the recorded one.
 */
const retryReady = computed(
  () => !!pending.value && destinationsFresh.value && requestsKnown.value && !pendingAddressChanged.value && hosted.payoutBusy === null
)

/** Retry of the recorded submission: same id and payload, after a confirmation that names where it will go. */
function retryPending(): void {
  const p = hosted.pendingPayout
  if (!p || !retryReady.value) return
  confirmRetry.value = true
  confirmSnap.value = p
}

/**
 * 待核对: the address changed, so the recorded submission cannot be retried. Its absence from a list proves nothing
 * (paging, or a request still in flight elsewhere), so only the owner ends it — explicitly, after a confirmation.
 */
/** The request id the drop dialog was opened for (null = closed); a different record closes it. */
const discardId = ref<string | null>(null)
const discardOpen = computed(() => discardId.value !== null)
function openDiscard(): void {
  discardId.value = hosted.pendingPayout?.requestId ?? null
}
watch(
  () => hosted.pendingPayout?.requestId ?? null,
  (now) => {
    if (discardId.value !== null && now !== discardId.value) discardId.value = null
  }
)
function discardPending(): void {
  const id = discardId.value
  discardId.value = null
  // Only the record the owner confirmed: if it changed meanwhile, nothing is dropped.
  if (!id || hosted.pendingPayout?.requestId !== id || hosted.payoutBusy) return
  void hosted.settlePendingPayout(id)
  formError.value = ''
}

function refreshRequests(): void {
  void loadDestinations()
  void loadRequests(false)
}

/* ---------- Cancel ---------- */
const cancelTarget = ref<PayoutRequest | null>(null)
const cancelBusy = computed(() => hosted.payoutBusy === 'cancel')

async function confirmCancel(): Promise<void> {
  const target = cancelTarget.value
  if (!target || hosted.payoutBusy) return
  const session = hosted.session()
  hosted.payoutBusy = 'cancel'
  try {
    const res = await payoutsApi.cancel(target.id)
    if (session !== hosted.session()) return
    // Only a readable "cancelled" (or, if it was not sent meanwhile, "refunded") answer for this request says the
    // money went back.
    if (res?.id === target.id && res.status === 'cancelled') app.notify('ok', t('payouts.cancelled', { amount: usdExact(res.amount) }))
    else if (res?.id === target.id && statusGroup(res.status) === 'refunded') app.notify('ok', t('payouts.returned', { amount: usdExact(res.amount) }))
    else app.notify('error', t('payouts.cancelUnconfirmed'))
  } catch (e) {
    if (session !== hosted.session()) return
    const status = (e as Partial<ApiError> | undefined)?.status
    const definite = !!payoutErrorCode(e) && typeof status === 'number' && status >= 400 && status < 500
    app.notify('error', definite ? errorText(e, { network: networkLabel(target.network) }) : t('payouts.cancelUnconfirmed'))
  } finally {
    if (session === hosted.session()) {
      requestsUnsure.value = true
      cancelTarget.value = null
      hosted.payoutBusy = null
      hosted.notePayoutWritten()
    }
  }
}

function cancelBody(r: PayoutRequest): string {
  return t('payouts.cancelBody', { amount: usdExact(r.amount) })
}

function addressPlaceholder(network: string): string {
  return isSolana(network) ? t('payouts.addressPlaceholderSolana') : t('payouts.addressPlaceholderEvm')
}
</script>

<template>
  <section v-if="!notOnServer" id="payouts" class="mt-10 scroll-mt-4" aria-labelledby="payouts-title" data-testid="payouts">
    <h2 id="payouts-title" tabindex="-1" class="text-md font-semibold focus:outline-none">{{ t('payouts.title') }}</h2>
    <p class="mt-1 max-w-[70ch] text-xs text-ink-3" data-testid="payouts-lead">{{ t('payouts.lead', { min: moneyText(minUsd) }) }}</p>
    <p v-if="configFailed" class="mt-2 text-sm text-seal" role="alert" data-testid="payouts-config-error">
      {{ t('payouts.configFailed') }} <button type="button" class="btn btn-quiet btn-sm" @click="loadConfig">{{ t('common.retry') }}</button>
    </p>

    <!-- Request: the open one, the form, or the notice that requests are not open yet -->
    <div class="rule-double mt-4 pb-5">
      <!-- An earlier request whose answer was lost: shown first, whatever else is known; retry exactly that one -->
      <div v-if="pending" class="pt-1 text-sm" data-testid="payouts-pending">
        <p class="text-warn" role="status">
          {{ t('payouts.pendingHint', { amount: usdExact(pending.amount), asset: pending.asset, network: networkLabel(pending.network) }) }}
        </p>
        <div v-if="pendingAddressChanged" class="mt-2" data-testid="payouts-pending-address-changed">
          <p class="text-seal" role="alert"><span class="tag tag-warn mr-1">{{ t('payouts.toCheck') }}</span>{{ t('payouts.pendingAddressChanged') }}</p>
          <div class="mt-2 flex flex-wrap gap-2">
            <button type="button" class="btn btn-line btn-sm" :disabled="requestsLoading" data-testid="payouts-pending-refresh" @click="refreshRequests">{{ t('payouts.refreshRequests') }}</button>
            <button type="button" class="btn btn-quiet btn-sm" :disabled="hosted.payoutBusy !== null" data-testid="payouts-pending-discard" @click="openDiscard">{{ t('payouts.discardPending') }}</button>
          </div>
        </div>
        <p v-else-if="!destinationsFresh || !requestsKnown" class="mt-2 text-ink-3" data-testid="payouts-pending-waiting">
          {{ destinationsFailed ? t('payouts.addressesUnknown') : firstPageFailed ? t('payouts.requestsFailed') : t('payouts.checking') }}
          <button v-if="destinationsFailed || firstPageFailed" type="button" class="btn btn-quiet btn-sm" @click="refreshRequests">{{ t('common.retry') }}</button>
        </p>
        <p v-if="formError" class="mt-2 text-seal" role="alert" data-testid="payouts-form-error">{{ formError }}<CommunityLink v-if="needsAdmin(formError)" kind="admin" /></p>
        <button type="button" class="btn btn-primary btn-sm mt-3" :disabled="!retryReady" data-testid="payouts-retry" @click="retryPending">
          {{ createBusy ? t('payouts.submitting') : t('payouts.retrySame') }}
        </button>
      </div>

      <div v-else-if="!requestsKnown" class="pt-1 text-sm" data-testid="payouts-requests-unknown">
        <p v-if="firstPageFailed && !requestsLoaded" class="text-seal" role="alert">
          {{ t('payouts.requestsFailed') }} <button type="button" class="btn btn-quiet btn-sm" @click="loadRequests(false)">{{ t('common.retry') }}</button>
        </p>
        <p v-else-if="requestsUnsure || firstPageFailed" class="text-warn" role="status">
          {{ t('payouts.requestsUnsure') }} <button type="button" class="btn btn-quiet btn-sm" :disabled="requestsLoading" @click="loadRequests(false)">{{ t('common.retry') }}</button>
        </p>
        <div v-else class="skeleton h-10" aria-hidden="true" />
      </div>

      <!-- One request in progress: shown instead of the form -->
      <div v-else-if="current" class="pt-1" data-testid="payouts-open">
        <div class="flex flex-wrap items-baseline justify-between gap-x-6 gap-y-2">
          <div>
            <p class="label">{{ t('payouts.openTitle') }}</p>
            <p class="num mt-1 text-2xl font-semibold" data-testid="payouts-open-amount">{{ moneyText(current.amount) }}</p>
            <p class="mt-1 text-sm text-ink-2">
              {{ current.asset || '—' }} · {{ networkLabel(current.network) }} ·
              <span class="font-mono text-xs" :title="current.address">{{ shortAddress(current.address) }}</span>
            </p>
          </div>
          <div class="flex flex-col items-start gap-1 sm:items-end">
            <span class="tag" :class="statusTag(current.status)" data-testid="payouts-open-status">{{ statusLabel(current.status) }}</span>
            <span class="num text-xs text-ink-3" :title="dateTime(current.created_at, intlLocale())">{{ t('payouts.requestedAt', { time: when(current.created_at) }) }}</span>
          </div>
        </div>
        <p class="mt-3 max-w-[70ch] text-sm text-ink-2" data-testid="payouts-open-hint">{{ openHint(current) }}</p>
        <p class="mt-1 max-w-[70ch] text-xs text-ink-3">{{ t('payouts.oneAtATime') }}</p>
        <button
          v-if="canCancel(current)"
          type="button"
          class="btn btn-line btn-sm mt-3"
          :disabled="hosted.payoutBusy !== null"
          data-testid="payouts-cancel"
          @click="cancelTarget = current"
        >
          {{ t('payouts.cancel') }}
        </button>
      </div>

      <!-- Not open yet: addresses can still be set below -->
      <p v-else-if="!requestsOpen" class="max-w-[70ch] border-l-2 border-warn bg-warn-wash px-3 py-2 text-sm text-ink" role="status" data-testid="payouts-not-open">
        {{ !openUnknown ? t('payouts.notOpen') : configFailed || config ? t('payouts.openUnknown') : t('payouts.checking') }}
      </p>

      <!-- Not enough to withdraw: one sentence instead of a form that cannot be sent -->
      <p v-else-if="belowMin" class="pt-1 text-sm text-ink-2" role="status" data-testid="payouts-all-below-min">
        {{ t('payouts.allBelowMin', { min: moneyText(minUsd), amount: usdExact(floorToCents(available)) }) }}
      </p>

      <!-- The form -->
      <form v-else class="pt-1" novalidate data-testid="payouts-form" @submit.prevent="askSubmit">
        <div class="flex flex-wrap items-end gap-x-4 gap-y-3">
          <label v-if="networks.length > 1" class="block">
            <span class="label">{{ t('payouts.network') }}</span>
            <select v-model="form.network" class="field mt-1 h-9 w-[11rem]" :disabled="createBusy" data-testid="payouts-network">
              <option v-for="n in networks" :key="n" :value="n">{{ networkLabel(n) }}</option>
            </select>
          </label>
          <div v-else-if="networks.length === 1" class="block">
            <span class="label">{{ t('payouts.network') }}</span>
            <p class="mt-1 flex h-9 items-center text-sm font-medium" data-testid="payouts-network-fixed">{{ networkLabel(form.network) }}</p>
          </div>
          <label v-if="assets.length > 1" class="block">
            <span class="label">{{ t('payouts.asset') }}</span>
            <select v-model="form.asset" class="field mt-1 h-9 w-[7rem]" :disabled="createBusy" data-testid="payouts-asset">
              <option v-for="a in assets" :key="a" :value="a">{{ a }}</option>
            </select>
          </label>
          <div v-else-if="assets.length === 1" class="block">
            <span class="label">{{ t('payouts.asset') }}</span>
            <p class="mt-1 flex h-9 items-center text-sm font-medium" data-testid="payouts-asset-fixed">{{ form.asset }}</p>
          </div>
          <label class="block">
            <span class="label">{{ t('payouts.amountLabel') }}</span>
            <span class="mt-1 flex items-center gap-2">
              <input
                v-model="form.amount"
                type="text"
                inputmode="decimal"
                autocomplete="off"
                class="field num h-9 w-[10rem] min-w-0"
                :placeholder="allAllowed && allAmount ? allAmount : ''"
                :aria-invalid="formError ? 'true' : undefined"
                :disabled="createBusy"
                data-testid="payouts-amount"
              />
              <button type="button" class="btn btn-line btn-sm shrink-0" :disabled="createBusy || !allAllowed" data-testid="payouts-all" @click="fillAll">
                {{ t('payouts.all') }}
              </button>
            </span>
          </label>
        </div>
        <p class="mt-2 text-xs text-ink-3" data-testid="payouts-form-hint">
          {{ t('payouts.formHint', { available: availableCents }) }}
        </p>
        <p v-if="formDest && destState(formDest) === 'usable'" class="mt-1 text-xs text-ink-2" data-testid="payouts-form-dest">
          {{ t('payouts.sendTo') }} <span class="font-mono" :title="formDest.address">{{ shortAddress(formDest.address) }}</span>
        </p>
        <p v-if="blocked" class="mt-2 text-sm text-warn" role="status" data-testid="payouts-blocked">
          {{ blocked }}
          <button v-if="!formDest && destinationsFresh" type="button" class="btn btn-quiet btn-sm" :disabled="hosted.payoutBusy !== null" @click="openSetAddress(form.network, form.asset)">
            {{ t('payouts.addAddress') }}
          </button>
        </p>
        <p v-if="formError" class="mt-2 text-sm text-seal" role="alert" data-testid="payouts-form-error">{{ formError }}<CommunityLink v-if="needsAdmin(formError)" kind="admin" /></p>
        <button type="submit" class="btn btn-primary btn-sm mt-3" :disabled="hosted.payoutBusy !== null || !!blocked" data-testid="payouts-submit">
          {{ createBusy ? t('payouts.submitting') : t('payouts.submit') }}
        </button>
      </form>
    </div>

    <!-- Receiving addresses -->
    <div class="mt-8 flex flex-wrap items-baseline justify-between gap-3">
      <h3 class="text-sm font-semibold">{{ t('payouts.addressesTitle') }}</h3>
      <button v-if="addAddressShown" type="button" class="btn btn-line btn-sm" :disabled="hosted.payoutBusy !== null || !destinationsFresh || !optionsKnown || configFailed" data-testid="payouts-add-address" @click="openSetAddress()">
        {{ t('payouts.addAddress') }}
      </button>
    </div>

    <details class="mt-3 max-w-[70ch] text-sm" :open="guideOpen" data-testid="payouts-guide" @toggle="guideOpen = ($event.target as HTMLDetailsElement).open">
      <summary class="cursor-pointer text-ink-2">{{ t('payouts.guideTitle') }}</summary>
      <ol class="mt-2 list-decimal space-y-1 pl-5 text-ink">
        <li>{{ t('payouts.guide1') }}</li>
        <li>{{ t('payouts.guide2') }}</li>
        <li>{{ t('payouts.guide3') }}</li>
      </ol>
      <p class="mt-2 border-l-2 border-seal bg-seal-wash px-3 py-2 text-ink" data-testid="payouts-guide-warning">{{ t('payouts.guideWarn') }}</p>
    </details>

    <p v-if="destinationsFailed" class="mt-3 text-sm text-seal" role="alert" data-testid="payouts-addresses-error">
      {{ destinations === null ? t('payouts.addressesFailed') : t('payouts.addressesRefreshFailed') }}
      <button type="button" class="btn btn-quiet btn-sm" @click="loadDestinations">{{ t('common.retry') }}</button>
    </p>
    <p
      v-if="addrCheck"
      class="mt-3 text-sm"
      :class="addrCheck.state === 'saved' || addrCheck.state === 'removed' ? 'text-ok' : 'text-warn'"
      role="status"
      data-testid="payouts-address-check"
    >
      {{ addrCheckText }}
      <button v-if="addrCheck.state === 'absent' || addrCheck.state === 'unchanged' || addrCheck.state === 'present' || addrCheck.state === 'failed'" type="button" class="btn btn-quiet btn-sm max-sm:min-h-11" data-testid="payouts-address-check-refresh" @click="loadDestinations">{{ t('payouts.refreshAddresses') }}</button>
    </p>
    <p v-else-if="destinationsUnsure && !destinationsFailed" class="mt-3 text-sm text-warn" role="status" data-testid="payouts-addresses-unsure">{{ t('payouts.addressesUnsure') }}</p>
    <p v-if="destinations !== null && !destinationsFresh" class="mt-1 text-xs text-ink-3" data-testid="payouts-addresses-stale">{{ t('payouts.addressesStale') }}</p>
    <p v-if="config && !optionsKnown" class="mt-1 text-xs text-warn" data-testid="payouts-options-unknown">{{ t('payouts.optionsUnknown') }}</p>
    <div v-if="destinations === null && !destinationsFailed" class="skeleton mt-3 h-10" aria-hidden="true" />
    <p v-else-if="destinations !== null && !destinations.length" class="mt-3 border-y border-rule-soft py-6 text-center text-sm text-ink-2" data-testid="payouts-addresses-empty">
      {{ t('payouts.addressesEmpty') }}
    </p>
    <ul v-else-if="destinations !== null" class="mt-3 border-t border-rule-strong" data-testid="payouts-addresses">
      <li v-for="d in destinations" :key="d.id" class="flex flex-wrap items-center gap-x-4 gap-y-2 border-b border-rule-soft py-3" :data-testid="`payouts-address-${d.network}-${d.asset}`">
        <div class="min-w-[9rem]">
          <p class="text-sm font-medium">{{ d.asset }} · {{ networkLabel(d.network) }}</p>
          <p class="mt-0.5 text-xs">
            <span v-if="destState(d) === 'usable'" class="tag tag-ok">{{ t('payouts.usable') }}</span>
            <template v-else-if="destState(d) === 'cooling'">
              <span class="tag tag-warn">{{ t('payouts.coolingTag') }}</span>
              <span class="num ml-1 text-ink-3" :title="dateTime(d.usable_at, intlLocale())" data-testid="payouts-usable-from">{{ t('payouts.usableFrom', { time: usableFrom(d) }) }}</span>
            </template>
            <span v-else class="text-ink-3">—</span>
          </p>
        </div>
        <div class="w-full sm:w-auto sm:min-w-0 sm:flex-1">
          <p class="font-mono text-xs break-all text-ink-2" :title="d.address">{{ d.address || '—' }}</p>
          <p v-if="isSolana(d.network)" class="mt-0.5 font-mono text-xs text-ink-3" :title="d.token_account ?? ''" data-testid="payouts-token-account">
            {{ t('payouts.tokenAccount', { account: shortAddress(d.token_account) }) }}
          </p>
        </div>
        <div class="flex shrink-0 gap-2">
          <CopyButton v-if="d.address" :value="d.address" small />
          <button type="button" class="btn btn-line btn-sm" :disabled="hosted.payoutBusy !== null || !destinationsFresh || !optionsKnown || !offered(d.network, d.asset)" :data-testid="`payouts-change-${d.network}-${d.asset}`" @click="openSetAddress(d.network, d.asset)">
            {{ t('payouts.change') }}
          </button>
          <button type="button" class="btn btn-quiet btn-sm" :disabled="hosted.payoutBusy !== null || !destinationsFresh" :data-testid="`payouts-remove-${d.network}-${d.asset}`" @click="openRevoke(d)">
            {{ t('payouts.remove') }}
          </button>
        </div>
      </li>
    </ul>

    <!-- History -->
    <h3 class="mt-8 text-sm font-semibold">{{ t('payouts.historyTitle') }}</h3>
    <p v-if="requestsKnown && !requests.length" class="mt-3 border-y border-rule-soft py-6 text-center text-sm text-ink-2" data-testid="payouts-history-empty">
      {{ t('payouts.historyEmpty') }}
    </p>
    <div v-else-if="requests.length" class="relative mt-3 overflow-x-auto">
      <table class="ledger sm:min-w-[40rem]" data-testid="payouts-history">
        <thead>
          <tr>
            <th class="w-[7.5rem]">{{ t('payouts.colTime') }}</th>
            <th class="amount">{{ t('payouts.colAmount') }}</th>
            <th class="hidden sm:table-cell">{{ t('payouts.colTo') }}</th>
            <th>{{ t('payouts.colStatus') }}</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="r in requests" :key="r.id" data-testid="payouts-row">
            <td class="num whitespace-nowrap text-ink-2" :title="dateTime(r.created_at, intlLocale())">{{ when(r.created_at) }}</td>
            <td class="amount num font-medium">{{ moneyText(r.amount) }}</td>
            <td class="hidden sm:table-cell">
              <span class="whitespace-nowrap">{{ r.asset || '—' }} · {{ networkLabel(r.network) }}</span>
              <span class="block font-mono text-xs text-ink-3" :title="r.address">{{ shortAddress(r.address) }}</span>
            </td>
            <td>
              <span class="tag" :class="statusTag(r.status)" data-testid="payouts-row-status">{{ statusLabel(r.status) }}</span>
              <a
                v-if="statusGroup(r.status) === 'paid' && txUrl(r)"
                :href="txUrl(r) ?? undefined"
                target="_blank"
                rel="noopener noreferrer"
                class="ml-2 text-xs text-blue underline-offset-2 hover:underline"
                data-testid="payouts-row-tx"
                >{{ t('payouts.viewTx') }}</a
              >
              <span v-else-if="statusGroup(r.status) === 'paid'" class="ml-2 font-mono text-xs text-ink-3" :title="r.final_tx_id ?? ''">{{ shortAddress(r.final_tx_id) }}</span>
              <span v-if="statusGroup(r.status) === 'refunded' || statusGroup(r.status) === 'cancelled'" class="mt-0.5 block text-xs text-ink-3" data-testid="payouts-row-returned">
                {{ t('payouts.returnedToAvailable') }}
              </span>
              <span v-if="isFinal(r.status)" class="num mt-0.5 block text-xs text-ink-3" :title="dateTime(finalAt(r), intlLocale())" data-testid="payouts-row-final-at">
                {{ finalAt(r) ? when(finalAt(r)) : '—' }}
              </span>
            </td>
          </tr>
        </tbody>
      </table>
    </div>
    <div v-if="nextCursor != null || (requestsFailed && requests.length)" class="flex items-center justify-center gap-3 pt-4">
      <p v-if="requestsFailed && requests.length" class="text-sm text-seal" role="alert">{{ t('payouts.requestsFailed') }}</p>
      <button type="button" class="btn btn-line btn-sm" :disabled="requestsLoading" data-testid="payouts-more" @click="loadRequests(requestsFailed ? requestsFailedMore : true)">
        {{ requestsLoading ? t('hosted.loadingMore') : requestsFailed ? t('common.retry') : t('hosted.loadMore') }}
      </button>
    </div>

    <!-- Confirm a request -->
    <ConfirmDialog
      :open="confirmSnap !== null"
      :title="confirmRetry ? t('payouts.retryTitle') : t('payouts.confirmTitle')"
      :body="confirmSnap ? confirmBody(confirmSnap) : ''"
      :confirm-label="createBusy ? t('payouts.submitting') : t('payouts.confirm')"
      :busy="hosted.payoutBusy !== null"
      @confirm="confirmSubmit"
      @cancel="!createBusy && (confirmSnap = null)"
    />

    <!-- Drop an unconfirmed request that can no longer be retried (address changed) -->
    <ConfirmDialog
      :open="discardOpen"
      :title="t('payouts.discardTitle')"
      :body="pending ? t('payouts.discardBody', { amount: usdExact(pending.amount), asset: pending.asset, network: networkLabel(pending.network) }) : ''"
      :confirm-label="t('payouts.discardConfirm')"
      danger
      :busy="hosted.payoutBusy !== null"
      @confirm="discardPending"
      @cancel="discardId = null"
    />

    <!-- Cancel a queued request -->
    <ConfirmDialog
      :open="cancelTarget !== null"
      :title="t('payouts.cancelTitle')"
      :body="cancelTarget ? cancelBody(cancelTarget) : ''"
      :confirm-label="cancelBusy ? t('payouts.cancelling') : t('payouts.cancelConfirm')"
      :dismiss-label="t('common.keepIt')"
      danger
      :busy="hosted.payoutBusy !== null"
      @confirm="confirmCancel"
      @cancel="!cancelBusy && (cancelTarget = null)"
    />

    <!-- Set / remove a receiving address -->
    <ConfirmDialog
      :open="addr.open"
      :title="addr.mode === 'set' ? (addrTarget ? t('payouts.changeTitle') : t('payouts.addTitle')) : t('payouts.removeTitle')"
      :confirm-label="addrBusy ? t('payouts.saving') : addr.mode === 'set' ? t('payouts.save') : t('payouts.removeConfirm')"
      :danger="addr.mode === 'revoke'"
      :busy="addrBusy"
      @confirm="submitAddress"
      @cancel="closeAddress"
    >
      <form class="mt-3 space-y-3 text-sm" novalidate data-testid="payouts-address-dialog" @submit.prevent="submitAddress">
        <template v-if="addr.mode === 'set'">
          <div class="flex gap-3">
            <label v-if="networks.length > 1" class="block flex-1">
              <span class="label">{{ t('payouts.network') }}</span>
              <select v-model="addr.network" class="field mt-1 h-9 w-full" :disabled="addrBusy" data-testid="payouts-address-network">
                <option v-for="n in networks" :key="n" :value="n">{{ networkLabel(n) }}</option>
              </select>
            </label>
            <div v-else-if="networks.length === 1" class="block flex-1">
              <span class="label">{{ t('payouts.network') }}</span>
              <p class="mt-1 flex h-9 items-center text-sm font-medium" data-testid="payouts-address-network-fixed">{{ networkLabel(addr.network) }}</p>
            </div>
            <label v-if="assets.length > 1" class="block w-[7rem]">
              <span class="label">{{ t('payouts.asset') }}</span>
              <select v-model="addr.asset" class="field mt-1 h-9 w-full" :disabled="addrBusy" data-testid="payouts-address-asset">
                <option v-for="a in assets" :key="a" :value="a">{{ a }}</option>
              </select>
            </label>
            <div v-else-if="assets.length === 1" class="block w-[7rem]">
              <span class="label">{{ t('payouts.asset') }}</span>
              <p class="mt-1 flex h-9 items-center text-sm font-medium" data-testid="payouts-address-asset-fixed">{{ addr.asset }}</p>
            </div>
          </div>
          <label class="block">
            <span class="label">{{ t('payouts.addressLabel', { network: networkLabel(addr.network), asset: addr.asset }) }}</span>
            <input
              v-model="addr.address"
              type="text"
              autocomplete="off"
              spellcheck="false"
              class="field mt-1 font-mono text-xs"
              :placeholder="addressPlaceholder(addr.network)"
              :disabled="addrBusy"
              data-testid="payouts-address-input"
            />
          </label>
          <!-- Under the field: what the address must have, then the standing warning in amber (red means "rejected") -->
          <p v-if="isSolana(addr.network)" class="text-xs text-ink-2" data-testid="payouts-solana-note">{{ t('payouts.solanaNoteShort', { asset: addr.asset }) }}</p>
          <p class="border-l-2 border-warn bg-warn-wash px-3 py-2 text-xs text-ink" data-testid="payouts-wrong-address-warn">{{ t('payouts.wrongAddressWarn') }}</p>
          <!-- Changing: the replace line says the new one cools again; setting: the cooling note -->
          <p v-if="addrTarget" class="text-xs text-ink-3" data-testid="payouts-replaces">{{ t('payouts.replaces', { address: shortAddress(addrTarget.address) }) }}</p>
          <p v-else class="text-xs text-ink-3" data-testid="payouts-cooling-note">{{ t('payouts.coolingNote') }}</p>
        </template>
        <p v-else class="text-ink-2" data-testid="payouts-remove-body">
          {{ t(retired(addr.network, addr.asset) ? 'payouts.removeBodyRetired' : 'payouts.removeBody', { network: networkLabel(addr.network), asset: addr.asset, address: addr.address }) }}
        </p>
        <label class="block">
          <span class="label">{{ t('payouts.password') }}</span>
          <input v-model="addr.password" type="password" autocomplete="current-password" class="field mt-1" :disabled="addrBusy" data-testid="payouts-password" />
        </label>
        <label v-if="showTotp" class="block">
          <span class="label">{{ t('payouts.totp') }} <span class="text-ink-3">{{ t('payouts.totpHint') }}</span></span>
          <input v-model="addr.totp" type="text" inputmode="numeric" autocomplete="one-time-code" maxlength="8" class="field num mt-1 w-[10rem]" :disabled="addrBusy" data-testid="payouts-totp" />
        </label>
        <p v-if="addr.error" class="text-sm text-seal" role="alert" data-testid="payouts-address-error">{{ addr.error }}<CommunityLink v-if="needsAdmin(addr.error)" kind="admin" /></p>
      </form>
    </ConfirmDialog>
  </section>
</template>
