<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import CommunityLink from '@/components/CommunityLink.vue'
import ConfirmDialog from '@/components/ConfirmDialog.vue'
import ConnectPanel from '@/components/ConnectPanel.vue'
import Icon from '@/components/Icon.vue'
import KeyForm, { type KeyFormError, type KeyFormValue } from '@/components/KeyForm.vue'
import KeyMoreMenu from '@/components/KeyMoreMenu.vue'
import Pager from '@/components/Pager.vue'
import { groupsApi, keysApi } from '@/api'
import { errorMessage, errorReason, isRejected, serverNow, writeErrorMessage, type ApiError } from '@/api/client'
import { intlLocale } from '@/i18n'
import { dateOnly, maskKey, money, moneySmart, shortTime } from '@/lib/format'
import { allCurrentShared, groupLabel, groupRateText, isHostedGroup } from '@/lib/hosted'
import { askPercent, capBelowMin, groupAskRange, isAskGroup, keyMarketErrorText } from '@/lib/market'
import { allowedGroups, isAllowedPlatform, isSupportedPlatform, PLATFORM_META, PLATFORM_ORDER, type SupportedPlatform } from '@/lib/platforms'
import { modelRateShort } from '@/lib/modelRates'
import { isResaleKey, RESALE_RATE_MAX, RESALE_RATE_MIN, resaleRateText } from '@/lib/resale'
import { KEY_NAME_MAX } from '@/lib/textLength'
import { keySpendsWallet } from '@/lib/wallet'
import { useAppStore } from '@/stores/app'
import { useAuthStore } from '@/stores/auth'
import { useHostedStore } from '@/stores/hosted'
import type { ApiKey, CreateApiKeyRequest, Group, UpdateApiKeyRequest } from '@/types'

const { t } = useI18n()
const app = useAppStore()
const auth = useAuthStore()
const hosted = useHostedStore()
const route = useRoute()
const router = useRouter()

const keys = ref<ApiKey[]>([])
const page = ref(1)
const pages = ref(1)
const total = ref(0)
const PAGE_SIZE = 20
const rawGroups = ref<Group[]>([])
const groups = computed(() => allowedGroups(rawGroups.value, app.platformVisibility))
const rates = ref<Record<number, number>>({})
const loading = ref(true)
const failed = ref(false)
const creating = ref(route.query.new === '1')
const editing = ref<number | null>(null)
/** Snapshot of the row currently being edited so clearing a cross-page filter never unmounts unsaved edits. */
const editingKey = ref<ApiKey | null>(null)
/**
 * Bumped on every open / close of an edit form (sync): a save answer only closes or annotates the form it came
 * from. Save A, then open B (or close and reopen A): A's late answer leaves the newer form alone.
 */
let editSession = 0
watch(
  editing,
  (id) => {
    editSession++
    if (id === null) editingKey.value = null
  },
  { flush: 'sync' }
)
const connecting = ref<number | null>(null)
const revealed = ref<Set<number>>(new Set())
const busy = ref(false)
const toDelete = ref<ApiKey | null>(null)
const justCreated = ref<number | null>(null)

/** Loaded, readable and no key at all (page 1 empty, total 0): the empty state with its one 新建 Key button. */
const listEmpty = computed(() => !loading.value && !failed.value && !keys.value.length && !creating.value)

const groupById = computed(() => new Map(groups.value.map((g) => [g.id, g])))
/**
 * The user's access level carries a pay-as-you-go discount: the key form's model-multiplier example then says it
 * leaves the discount out. (A per-user override is not visible to the user; the example only ever overstates.)
 */
const userDiscount = computed(() => {
  const d = auth.user?.effective_level?.payg_discount_multiplier
  return typeof d === 'number' && Number.isFinite(d) && d >= 0 && d < 1
})
/**
 * Fail closed: a key is supported for setup only when its bound group resolves
 * to a currently allowed platform. Unbound keys, keys whose group cannot be
 * resolved, and keys on disabled/retired platforms never fall back to Claude.
 */
function keySupported(k: ApiKey): boolean {
  return isAllowedPlatform(keyGroup(k)?.platform, app.platformVisibility)
}

function keyPlatform(k: ApiKey): SupportedPlatform | null {
  const platform = keyGroup(k)?.platform
  return isAllowedPlatform(platform, app.platformVisibility) ? platform : null
}

function keyPlatformBadge(k: ApiKey): string {
  const p = keyPlatform(k)
  return p ? PLATFORM_META[p].badge : ''
}

const distinctKeyPlatforms = computed<SupportedPlatform[]>(() =>
  PLATFORM_ORDER.filter((p) => keys.value.some((k) => keyPlatform(k) === p))
)
const availablePlatformCount = computed(
  () => new Set(groups.value.map((g) => g.platform).filter(isSupportedPlatform)).size
)
/** Show the plain-text platform prefix when multiple platforms exist or the key is on a non-default platform. */
function showPlatformPrefix(k: ApiKey): boolean {
  const p = keyPlatform(k)
  if (!p) return false
  return distinctKeyPlatforms.value.length >= 2 || availablePlatformCount.value >= 2 || p !== 'anthropic'
}

const FILTER_FETCH_PAGE_SIZE = 100
const platformFilter = ref<'all' | SupportedPlatform>('all')
const searchQuery = ref('')
const hideInactive = ref(false)
const filterPage = ref(1)
const allKeysForFilter = ref<ApiKey[] | null>(null)
const filterLoading = ref(false)
const filterFailed = ref(false)
let filterFetchSeq = 0

function invalidateFilterCache(): void {
  filterFetchSeq++
  allKeysForFilter.value = null
  filterLoading.value = false
  filterFailed.value = false
}

const hasActiveFilters = computed(() => platformFilter.value !== 'all' || searchQuery.value.length > 0 || hideInactive.value)

/**
 * Platform options for the filter bar: when full-list cache is loaded, derive from all keys; when multiple
 * pages exist and the cache is not loaded yet, union current-page platforms with offered group platforms so
 * keys on later pages remain reachable.
 */
const filterPlatformOptions = computed<SupportedPlatform[]>(() => {
  if (allKeysForFilter.value !== null) {
    return PLATFORM_ORDER.filter((p) => allKeysForFilter.value!.some((k) => keyPlatform(k) === p))
  }
  if (pages.value > 1) {
    return PLATFORM_ORDER.filter(
      (p) => keys.value.some((k) => keyPlatform(k) === p) || groups.value.some((g) => g.platform === p)
    )
  }
  return distinctKeyPlatforms.value
})

watch(filterPlatformOptions, (list) => {
  if (!filterLoading.value && platformFilter.value !== 'all' && !list.includes(platformFilter.value)) {
    platformFilter.value = 'all'
  }
})

const showFilters = computed(
  () =>
    !loading.value &&
    !failed.value &&
    !listEmpty.value &&
    (hasActiveFilters.value || filterPlatformOptions.value.length >= 2 || keys.value.length > 5 || total.value > 5)
)

const filterSourceKeys = computed(() => (hasActiveFilters.value && allKeysForFilter.value !== null ? allKeysForFilter.value : keys.value))

const filteredKeys = computed(() => {
  const source = filterSourceKeys.value
  if (!hasActiveFilters.value) return source
  const q = searchQuery.value.toLowerCase()
  return source.filter((k) => {
    // Keep the row currently being edited mounted so filter changes or expiry ticks never discard unsaved edits.
    if (editing.value === k.id) return true
    if (platformFilter.value !== 'all' && keyPlatform(k) !== platformFilter.value) return false
    if (hideInactive.value && (k.status === 'inactive' || keyExpired(k))) return false
    if (q && !(k.name ?? '').toLowerCase().includes(q)) return false
    return true
  })
})

const usingClientFilterPaging = computed(() => hasActiveFilters.value && (pages.value <= 1 || allKeysForFilter.value !== null))
const displayTotal = computed(() => (usingClientFilterPaging.value ? filteredKeys.value.length : total.value))
const displayPages = computed(() => (usingClientFilterPaging.value ? Math.max(1, Math.ceil(filteredKeys.value.length / PAGE_SIZE)) : pages.value))
const displayPage = computed(() => (usingClientFilterPaging.value ? Math.min(filterPage.value, displayPages.value) : page.value))
const displayKeys = computed(() => {
  const base = usingClientFilterPaging.value
    ? filteredKeys.value.slice((displayPage.value - 1) * PAGE_SIZE, displayPage.value * PAGE_SIZE)
    : filteredKeys.value
  if (editing.value != null && !base.some((k) => k.id === editing.value)) {
    const edited = filteredKeys.value.find((k) => k.id === editing.value) ?? editingKey.value
    if (edited) return [edited, ...base]
  }
  return base
})

watch([platformFilter, searchQuery, hideInactive], () => {
  filterPage.value = 1
})

async function loadAllKeysForFilter(): Promise<void> {
  const seq = ++filterFetchSeq
  filterLoading.value = true
  filterFailed.value = false
  try {
    const collected: ApiKey[] = []
    const seen = new Set<number>()
    let p = 1
    let totalPages = 1
    do {
      const res = await keysApi.list(p, FILTER_FETCH_PAGE_SIZE)
      if (seq !== filterFetchSeq || disposed) return
      nowMs.value = serverNow()
      for (const item of res.items) {
        if (seen.has(item.id)) continue
        seen.add(item.id)
        const w = localWrites.get(item.id)
        if (w && w.seq >= listSeq) {
          if (w.key) collected.push(w.key)
        } else {
          collected.push(item)
        }
      }
      totalPages = res.pages || 1
      if (!res.items.length) break
      p++
    } while (p <= totalPages)
    if (seq !== filterFetchSeq || disposed) return
    allKeysForFilter.value = collected
    for (const k of collected) maxSeenId = Math.max(maxSeenId, k.id)
    scheduleExpiryCheck()
  } catch {
    if (seq !== filterFetchSeq || disposed) return
    filterFailed.value = true
  } finally {
    if (seq === filterFetchSeq) filterLoading.value = false
  }
}

watch(
  [hasActiveFilters, pages],
  ([active, pageCount]) => {
    if (!active) {
      if (filterLoading.value) filterFetchSeq++
      filterLoading.value = false
      filterFailed.value = false
      return
    }
    if (pageCount > 1 && allKeysForFilter.value === null && !filterLoading.value && !filterFailed.value) {
      void loadAllKeysForFilter()
    }
  }
)

function resetFilters(): void {
  platformFilter.value = 'all'
  searchQuery.value = ''
  hideInactive.value = false
  filterPage.value = 1
}

/** Group rate, or the hosting fee for hosted groups (the key's group may omit the flag; the group list has it). */
function keyRateText(g: Group): string {
  const hosted = g.hosted_usage_enabled ?? groupById.value.get(g.id)?.hosted_usage_enabled
  return groupRateText({ ...g, hosted_usage_enabled: hosted }, rates.value, t)
}

/**
 * The group a key is bound to (k.group_id), the one source for its whole row: the embedded group when it is that
 * group, else the plan list's entry; no binding, no group. An embedded group without model_rate_multipliers (an
 * older answer) takes the list's value for that field; an explicit {} is kept as "none".
 */
function keyGroup(k: ApiKey): Group | undefined {
  if (k.group_id == null) return undefined
  const listed = groupById.value.get(k.group_id)
  const own = k.group && k.group.id === k.group_id ? k.group : undefined
  if (!own) return listed
  if (own.model_rate_multipliers === undefined && listed?.model_rate_multipliers !== undefined) {
    return { ...own, model_rate_multipliers: listed.model_rate_multipliers }
  }
  return own
}

/** The group shown for a key: an owner's hosting group reads 我的托管号 (the key's group may omit the flag; the group list has it). */
function keyGroupName(k: ApiKey): string {
  const g = keyGroup(k)
  if (!g) return '—'
  const hosted = g.hosted_usage_enabled ?? groupById.value.get(g.id)?.hosted_usage_enabled
  return groupLabel({ ...g, hosted_usage_enabled: hosted }, t) || '—'
}

/**
 * 「你名下的 N 个托管号都在共享中」 on keys of my hosting group: a fact from the account list (kept fresh by
 * the app shell), never a claim that the key cannot work. null when it does not hold or is unknown — also
 * while the last list read failed or a listing changed since it was read.
 */
const allShared = computed(() => (hosted.failed || hosted.listingUnsure ? null : allCurrentShared(hosted.accounts)))

function keyOnHosted(k: ApiKey): boolean {
  const g = keyGroup(k)
  return !!g && isHostedGroup({ hosted_usage_enabled: g.hosted_usage_enabled ?? groupById.value.get(g.id)?.hosted_usage_enabled })
}

/**
 * Requests on this key are known to be paid from the wallet (the connect panel then says when the balance is
 * <= 0). The key's group may omit a flag the plan list has; anything still unknown means "not known to".
 */
function keyUsesWallet(k: ApiKey): boolean {
  const g = keyGroup(k)
  if (!g) return false
  const listed = groupById.value.get(g.id)
  const merged = {
    ...g,
    hosted_usage_enabled: g.hosted_usage_enabled ?? listed?.hosted_usage_enabled,
    subscription_type: g.subscription_type ?? listed?.subscription_type
  }
  return keySpendsWallet(k, merged, auth.user)
}

/**
 * 接入 on a row: a disabled or expired key cannot be set up, so the button is off with the reason beside it
 * (not an error after the click). While its panel is open the button stays usable, to close it.
 */
function connectOff(k: ApiKey): string {
  if (keyExpired(k)) return t('keys.connectOffExpired')
  if (k.status === 'inactive') return t('keys.connectOffInactive')
  return ''
}

/**
 * 接入 is the primary button only where setting up is the likely next step: a key never used (last_used_at is
 * also touched by the public usage lookup, so this is emphasis only, never "connected") or just created here.
 */
function connectPrimary(k: ApiKey): boolean {
  return !connectOff(k) && (!k.last_used_at || justCreated.value === k.id)
}

/** The per-model multiples of the key's plan ("Fable 2.5×"); "" when it has none or the server does not say. */
function keyModelRates(k: ApiKey): string {
  return modelRateShort(keyGroup(k)?.model_rate_multipliers)
}

/** A key on a free-price (ask) tier shows its 最高价. */
function keyOnAsk(k: ApiKey): boolean {
  return isAskGroup(keyGroup(k))
}

/** What the key list says about the 最高价: missing and too low (tier minimum raised) are flagged. */
function capText(k: ApiKey): { text: string; bad: boolean } {
  if (!k.market_max_rate) return { text: t('keys.market.capMissing'), bad: true }
  if (capBelowMin(k.market_max_rate, keyGroup(k))) {
    return { text: t('keys.market.capTooLow', { cap: askPercent(k.market_max_rate), min: askPercent(groupAskRange(keyGroup(k))?.min) }), bad: true }
  }
  return { text: t('keys.market.capShown', { cap: askPercent(k.market_max_rate) }), bad: false }
}

/**
 * A failed status change: a refusal says why (a free-pricing code, else the translated reason); no answer or a
 * server failure may still have been applied, so it says to check the list (reloaded by the caller).
 */
function saveError(e: unknown, fallback: string): string {
  if (!isRejected(e)) return t('keys.saveUnknown')
  return keyMarketErrorText(e, t) || errorMessage(e, fallback)
}

/** The refusal of the open form, kept in the form (next to its field when known) as well as in the toast. */
const createError = ref<KeyFormError | null>(null)
const editError = ref<KeyFormError | null>(null)

/** Resale refusals, each said next to the resale field (KeyForm falls back to above the buttons when it is not shown). */
const RESALE_ERROR_CODES = ['KEY_RESALE_RATE_INVALID', 'KEY_RESALE_DISABLED', 'KEY_RESALE_GROUP_UNSUPPORTED', 'KEY_RESALE_MODE_IMMUTABLE'] as const
type ResaleErrorCode = (typeof RESALE_ERROR_CODES)[number]

function resaleErrorCode(e: unknown): ResaleErrorCode | null {
  const err = (e ?? {}) as Partial<ApiError>
  for (const v of [err.reason, err.code]) if (typeof v === 'string' && (RESALE_ERROR_CODES as readonly string[]).includes(v)) return v as ResaleErrorCode
  return null
}

/** metadata[name] when it is a plain positive integer (a trusted server value, never parsed out of a message). */
function metaInt(e: unknown, name: string): string | null {
  const v = (e as Partial<ApiError> | undefined)?.metadata?.[name]
  return typeof v === 'string' && /^[1-9]\d{0,6}$/.test(v) ? v : null
}

/**
 * A failed create or save, said in the form. No answer or a server failure (outcome unknown) gets `unknown`:
 * the write may have gone through, so it never just says "try again".
 */
function formError(e: unknown, fallback: string, unknown: string): KeyFormError {
  if (!isRejected(e)) return { field: null, text: unknown }
  const reason = errorReason(e)
  const resale = resaleErrorCode(e)
  if (resale) return { field: 'resale', code: resale, text: t(`keys.resale.errors.${resale}`, { min: RESALE_RATE_MIN, max: RESALE_RATE_MAX }) }
  if (reason === 'API_KEY_NAME_TOO_LONG') return { field: 'name', text: t('keys.errors.nameTooLong', { max: metaInt(e, 'max') ?? KEY_NAME_MAX }) }
  if (reason === 'API_KEY_MAX_CONCURRENCY_INVALID') {
    const max = metaInt(e, 'max')
    return { field: 'max_concurrency', text: max ? t('keys.errors.concurrencyRange', { max }) : t('keys.errors.concurrency') }
  }
  if (reason === 'INVALID_IP_PATTERN') return { field: 'ip', text: t('keys.errors.ip') }
  const market = keyMarketErrorText(e, t)
  if (market) return { field: reason === 'MARKET_ASK_SMART_SWITCH_FORBIDDEN' ? null : 'cap', text: market }
  return { field: null, text: errorMessage(e, fallback) }
}

/**
 * After a refused or unanswered save: what may have changed is read again, so the page does not keep a stale
 * copy. The resale switch (KEY_RESALE_DISABLED: it went off since the page loaded), the plan list
 * (KEY_RESALE_GROUP_UNSUPPORTED) and the key list (a save that timed out may still have gone through).
 * Failures of these reads are quiet; the refusal itself is already shown.
 */
function refreshAfterFailedWrite(e: unknown): void {
  const code = resaleErrorCode(e)
  if (code === 'KEY_RESALE_DISABLED') void app.recheckResale()
  if (code === 'KEY_RESALE_GROUP_UNSUPPORTED') void loadGroups().catch(() => undefined)
  void loadKeys().catch(() => undefined)
}

/**
 * After KEY_RESALE_DISABLED the store holds resale off until a fresh settings read succeeds (app.resaleHold:
 * 'checking' / 'failed'); the forms say so and offer to check again. The store is the one source, so the hold
 * survives leaving and re-entering this page.
 */
const resaleOn = computed(() => app.keyResaleEnabled)

/**
 * The user's own plan rates (fixed and hosted plans show them). Creating waits for them: a failed read is said
 * with 重试 instead of creating a key while the page shows the plan's default rate.
 */
const ratesState = ref<'loading' | 'ok' | 'failed'>('loading')
/** Rates reads in flight: only the latest one may store its values or its state (an older answer is dropped). */
let ratesSeq = 0
async function loadRates(): Promise<void> {
  const seq = ++ratesSeq
  ratesState.value = 'loading'
  try {
    const rs = await groupsApi.rates()
    if (seq !== ratesSeq) return
    rates.value = rs
    ratesState.value = 'ok'
  } catch {
    if (seq === ratesSeq) ratesState.value = 'failed'
  }
}

/**
 * The create form, once shown, stays mounted while the page reads again (重试, a plan list that comes back
 * empty or without the picked plan): its draft (name, max price, resale pick and multiple) is never rebuilt
 * as a fresh "Use it myself" form. The form itself blocks creating while no listed plan is picked.
 */
const createFormShown = ref(false)
watch(
  () => creating.value && groups.value.length > 0,
  (v) => {
    if (v) createFormShown.value = true
  },
  { immediate: true }
)
watch(creating, (v) => {
  if (!v) createFormShown.value = false
})

/** Plan list reads in flight: monotonic high-water mark so an earlier success still populates
 *  if a later visibility refresh fails, while an out-of-order older answer never overwrites a newer one. */
let groupsSeq = 0
let appliedGroupsSeq = 0
async function loadGroups(): Promise<void> {
  const seq = ++groupsSeq
  const gs = await groupsApi.available(app.platformVisibility)
  if (seq > appliedGroupsSeq) {
    appliedGroupsSeq = seq
    rawGroups.value = gs
  }
}

// If public settings arrive after /groups/available and turn a gated platform on, re-read the available groups.
watch(
  () => [app.antigravityVisible, app.grokVisible] as const,
  ([a, g], [pa, pg]) => {
    if ((a && !pa) || (g && !pg)) void loadGroups().catch(() => undefined)
  }
)

let listSeq = 0
/**
 * Keys saved, toggled or deleted on this page, with the list sequence at that moment. A list read issued
 * before the write (seq <= that value) carries the old copy, so the local result wins for that key.
 */
const localWrites = new Map<number, { seq: number; key: ApiKey | null }>()
function noteWrite(id: number, key: ApiKey | null): void {
  localWrites.set(id, { seq: listSeq, key })
}

/** List reads in flight; the background expiry check never supersedes one (it would drop a page change). */
let listReads = 0
async function loadKeys(p = page.value): Promise<void> {
  const seq = ++listSeq
  // Writes noted before this read are already in its answer, and any older read is dropped below.
  localWrites.clear()
  listReads++
  let list
  try {
    list = await keysApi.list(p, PAGE_SIZE)
  } finally {
    listReads--
  }
  if (seq !== listSeq) return // a newer page request superseded this one
  // Deleting an item from another page (or concurrent deletion) can leave a non-first server page empty even
  // while earlier pages still have keys; clamp back to the last valid page instead of showing an empty list.
  if (list.items.length === 0 && (list.total || 0) > 0 && p > 1) {
    const clamped = Math.max(1, Math.min(p - 1, list.pages || 1))
    return loadKeys(clamped)
  }
  nowMs.value = serverNow()
  keys.value = list.items.flatMap((k) => {
    const w = localWrites.get(k.id)
    if (!w || w.seq < seq) return [k]
    return w.key ? [w.key] : []
  })
  page.value = list.page || p
  pages.value = list.pages || 1
  total.value = list.total || 0
  for (const k of keys.value) maxSeenId = Math.max(maxSeenId, k.id)
  invalidateFilterCache()
  if (total.value === 0 && keys.value.length === 0 && hasActiveFilters.value) {
    resetFilters()
  } else if (hasActiveFilters.value && pages.value > 1) {
    void loadAllKeysForFilter()
  }
  settlePendingCreate()
  keepRevealed()
  scheduleExpiryCheck()
}

/** Now by the server's clock (Date header estimate), for expires_at; moved on by the reads and the expiry timer. */
const nowMs = ref(serverNow())

/**
 * Expired: the server says so (`expired`, or the stored status the gateway also refuses), or expires_at has
 * passed by the server's clock as estimated here. The browser clock alone never decides; a server answer of
 * `expired: false` read before the expiry time does not keep a key usable after it.
 */
function keyExpired(k: ApiKey): boolean {
  if (k.status === 'expired' || k.expired === true) return true
  const at = k.expires_at ? Date.parse(k.expires_at) : NaN
  return !Number.isNaN(at) && at <= nowMs.value
}

/**
 * The soonest expires_at on the page (server clock) gets one timer: at that moment the row reads 已过期 and the
 * install command is withdrawn at once; then the list is read again to confirm, backing off 5 s, 30 s, 2 min,
 * 10 min while the server still answers `expired: false` or the read fails (the local "expired" view stays).
 * A read in flight (a page change) is never superseded; nothing runs after the page is left.
 */
const CONFIRM_BACKOFF_MS = [5_000, 30_000, 120_000, 600_000]
let expiryTimer: number | undefined
let confirmTimer: number | undefined
let disposed = false
function scheduleExpiryCheck(): void {
  window.clearTimeout(expiryTimer)
  expiryTimer = undefined
  if (disposed) return
  let soonest = Infinity
  for (const k of allKeysForFilter.value ?? keys.value) {
    const at = k.expires_at ? Date.parse(k.expires_at) : NaN
    if (Number.isNaN(at) || keyExpired(k)) continue
    soonest = Math.min(soonest, at)
  }
  if (soonest === Infinity) return
  const delay = Math.min(Math.max(soonest - serverNow() + 500, 1000), 24 * 3600 * 1000)
  expiryTimer = window.setTimeout(() => {
    expiryTimer = undefined
    if (disposed) return
    nowMs.value = serverNow()
    if (nowMs.value < soonest) return scheduleExpiryCheck() // a capped (day-long) wait, or the estimate moved
    confirmExpiry(0)
    scheduleExpiryCheck()
  }, delay)
}

/** A key past its time here that the last answer still called not expired (the server has not confirmed yet). */
function expiryUnconfirmed(): boolean {
  return keys.value.some((k) => k.expired === false && k.status !== 'expired' && keyExpired(k))
}

function confirmExpiry(step: number): void {
  window.clearTimeout(confirmTimer)
  confirmTimer = undefined
  if (disposed || step >= CONFIRM_BACKOFF_MS.length) return
  confirmTimer = window.setTimeout(async () => {
    confirmTimer = undefined
    if (disposed) return
    if (listReads > 0) return confirmExpiry(step) // never supersede a page change; try again after the same wait
    try {
      await loadKeys()
    } catch {
      // Keep the local "expired" view; try again later.
    }
    if (expiryUnconfirmed()) confirmExpiry(step + 1)
  }, CONFIRM_BACKOFF_MS[step])
}
onBeforeUnmount(() => {
  disposed = true
  window.clearTimeout(expiryTimer)
  window.clearTimeout(confirmTimer)
})

/**
 * A create that got no answer: the key may exist, or may still appear (the POST can commit after a list read
 * was answered). The note stays, with a refresh, until the user dismisses it; meanwhile the form warns that
 * creating again may make a second key. A same-name key newer than every key seen before the attempt is only
 * mentioned as a hint (another tab may have created it). One empty read proves nothing.
 */
const pendingCreate = ref<{ name: string; afterId: number; sameNameSeen: boolean } | null>(null)
let maxSeenId = 0
function settlePendingCreate(): void {
  const p = pendingCreate.value
  if (p && !p.sameNameSeen && keys.value.some((k) => k.name === p.name && k.id > p.afterId)) pendingCreate.value = { ...p, sameNameSeen: true }
}
const pendingRefreshing = ref(false)
async function refreshPending(): Promise<void> {
  pendingRefreshing.value = true
  try {
    await loadKeys(1)
  } catch {
    app.notify('error', t('keys.recheckFailed'))
  } finally {
    pendingRefreshing.value = false
  }
}

/** A shown full key stays shown only while its row is on the visible page (another page or a deleted key forgets it). */
function keepRevealed(): void {
  const listed = new Set(displayKeys.value.map((k) => k.id))
  if ([...revealed.value].some((id) => !listed.has(id))) revealed.value = new Set([...revealed.value].filter((id) => listed.has(id)))
}

/** Whole-page reads (load); one started while another flow reads owns `failed` from then on. */
let loadRound = 0
async function load(): Promise<void> {
  loadRound++
  loading.value = true
  failed.value = false
  try {
    // The rates read is settled on its own (stored even when the list read fails; its failure is said in the form).
    await Promise.all([loadKeys(), loadGroups(), loadRates()])
  } catch {
    failed.value = true
  } finally {
    loading.value = false
  }
}
onMounted(load)

async function goPage(p: number): Promise<void> {
  editing.value = null
  connecting.value = null
  if (usingClientFilterPaging.value) {
    filterPage.value = p
    keepRevealed()
    return
  }
  try {
    await loadKeys(p)
  } catch (e) {
    app.notify('error', errorMessage(e, t('common.loadFailed')))
  }
}

function lines(s: string): string[] {
  return s.split(/[\n,]/).map((x) => x.trim()).filter(Boolean)
}

async function create(v: KeyFormValue): Promise<void> {
  busy.value = true
  createError.value = null
  try {
    const req: CreateApiKeyRequest = { name: v.name, group_id: v.group_id }
    if (v.quota) req.quota = v.quota
    if (v.expires_in_days) req.expires_in_days = v.expires_in_days
    if (v.max_concurrency) req.max_concurrency = v.max_concurrency
    if (v.rate_limit_5h) req.rate_limit_5h = v.rate_limit_5h
    if (v.rate_limit_1d) req.rate_limit_1d = v.rate_limit_1d
    if (v.rate_limit_7d) req.rate_limit_7d = v.rate_limit_7d
    if (lines(v.ip_whitelist).length) req.ip_whitelist = lines(v.ip_whitelist)
    if (lines(v.ip_blacklist).length) req.ip_blacklist = lines(v.ip_blacklist)
    if (v.market_max_rate) req.market_max_rate = v.market_max_rate
    // Only a key created for resale carries a multiple; a normal key sends none.
    if (v.resale_rate) req.resale_rate = v.resale_rate
    const key = await keysApi.create(req)
    // Newest first: show page 1 so the new key is the row we open below.
    // No whole-page read runs now or starts until the end: only then may this flow clear its failure below.
    const round = loading.value ? -1 : loadRound
    const listed = await loadKeys(1).then(
      () => true,
      () => false
    )
    if (!listed) keys.value = [key, ...keys.value]
    // An earlier failed read hides the list and the 接入 panel. It covers the plans too: clear it only when the
    // list reads now and the plans read again as well (a plan read that still fails keeps its 重试).
    if (listed && failed.value && round === loadRound) {
      const plansRead = await loadGroups().then(
        () => true,
        () => false
      )
      if (plansRead && round === loadRound) failed.value = false
    }
    if (!keys.value.some((k) => k.id === key.id)) keys.value = [key, ...keys.value]
    invalidateFilterCache()
    if (hasActiveFilters.value) resetFilters()
    scheduleExpiryCheck()
    creating.value = false
    justCreated.value = key.id
    // 接入 shows what is needed; the full key stays hidden (it is in the 更多 menu).
    connecting.value = key.id
    // Awaited: the route change scrolls to the top, which must not undo the focus below.
    if (route.query.new) await Promise.resolve(router.replace({ query: {} })).catch(() => undefined)
    app.notify('ok', t('keys.created'))
    // The next step is the setup command: move focus (and the view) to it.
    await nextTick()
    document.getElementById(`key-next-${key.id}`)?.focus()
  } catch (e) {
    // No Idempotency-Key is sent: after an unknown outcome the user checks the reloaded list, never blind-retries.
    createError.value = formError(e, t('keys.createFailed'), t('keys.createUnknown'))
    app.notify('error', createError.value.text)
    if (isRejected(e)) refreshAfterFailedWrite(e)
    else {
      // A key created without an answer is listed first: keep a note (see pendingCreate) and read page 1.
      pendingCreate.value = { name: v.name, afterId: maxSeenId, sameNameSeen: false }
      void refreshPending()
    }
  } finally {
    busy.value = false
    app.noteDataChanged('keys')
  }
}

async function save(k: ApiKey, v: KeyFormValue): Promise<void> {
  const session = editSession
  const sameForm = () => editing.value === k.id && editSession === session
  busy.value = true
  editError.value = null
  try {
    const req: UpdateApiKeyRequest = {
      name: v.name,
      group_id: v.group_id,
      quota: v.quota ?? 0,
      rate_limit_5h: v.rate_limit_5h ?? 0,
      rate_limit_1d: v.rate_limit_1d ?? 0,
      rate_limit_7d: v.rate_limit_7d ?? 0,
      ip_whitelist: lines(v.ip_whitelist),
      ip_blacklist: lines(v.ip_blacklist)
    }
    if (v.max_concurrency) req.max_concurrency = v.max_concurrency
    // 最高价 only when changed in the form (compared with what it opened with): omitted keeps the stored one.
    if (v.market_max_rate !== null) req.market_max_rate = v.market_max_rate
    // A resale key's multiple only when changed in the form; omitted keeps the stored one (never sent as null).
    if (v.resale_rate) req.resale_rate = v.resale_rate
    const updated = await keysApi.update(k.id, req)
    noteWrite(k.id, updated)
    keys.value = keys.value.map((x) => (x.id === k.id ? updated : x))
    invalidateFilterCache()
    if (hasActiveFilters.value && pages.value > 1) void loadAllKeysForFilter()
    if (sameForm()) editing.value = null
    app.notify('ok', t('common.saved'))
  } catch (e) {
    // Only the form this answer belongs to shows it (another row may have been opened meanwhile).
    const err = formError(e, t('common.saveFailed'), t('keys.saveUnknown'))
    if (sameForm()) editError.value = err
    app.notify('error', err.text)
    refreshAfterFailedWrite(e)
  } finally {
    busy.value = false
    app.noteDataChanged('keys')
  }
}

async function toggle(k: ApiKey): Promise<void> {
  const status = k.status === 'active' ? 'inactive' : 'active'
  try {
    // PUT /keys/:id always overwrites both IP lists (a missing field clears
    // them), so a status-only update must resend the current lists.
    const updated = await keysApi.update(k.id, { status, ip_whitelist: k.ip_whitelist ?? [], ip_blacklist: k.ip_blacklist ?? [] })
    noteWrite(k.id, updated)
    keys.value = keys.value.map((x) => (x.id === k.id ? updated : x))
    invalidateFilterCache()
    if (hasActiveFilters.value && pages.value > 1) void loadAllKeysForFilter()
  } catch (e) {
    // A key on an ask tier whose 最高价 is below the tier minimum is refused even for a status change.
    app.notify('error', saveError(e, t('common.saveFailed')))
    // Refused or not, the list is read again: an unanswered change may have been applied.
    void loadKeys().catch(() => undefined)
  } finally {
    app.noteDataChanged('keys')
  }
}

async function confirmDelete(): Promise<void> {
  const k = toDelete.value
  if (!k) return
  busy.value = true
  try {
    await keysApi.remove(k.id)
    noteWrite(k.id, null)
    if (editing.value === k.id) editing.value = null
    keys.value = keys.value.filter((x) => x.id !== k.id)
    // Keep any already-fetched full-list cache minus the deleted key until loadKeys succeeds so a refresh failure
    // does not silently drop cross-page filter results.
    if (allKeysForFilter.value !== null) {
      allKeysForFilter.value = allKeysForFilter.value.filter((x) => x.id !== k.id)
    }
    keepRevealed()
    const targetPage = keys.value.length || page.value === 1 ? page.value : page.value - 1
    const refreshed = await loadKeys(targetPage).then(
      () => true,
      () => false
    )
    if (!refreshed && hasActiveFilters.value && pages.value > 1 && allKeysForFilter.value === null) {
      filterFailed.value = true
    }
    toDelete.value = null
    app.notify('ok', t('keys.deleted', { name: k.name }))
  } catch (e) {
    app.notify('error', writeErrorMessage(e, { rejected: t('keys.deleteFailed'), unknown: t('keys.deleteUnknown') }))
    toDelete.value = null
    // An unanswered delete may have gone through; a refused one (already deleted) also changes the list.
    void loadKeys().catch(() => undefined)
  } finally {
    busy.value = false
    app.noteDataChanged('keys')
  }
}

function reveal(id: number): void {
  const next = new Set(revealed.value)
  if (next.has(id)) next.delete(id)
  else next.add(id)
  revealed.value = next
}

/**
 * The tags of a key row. Expiry comes from the server (`expired`, its own clock); the stored status keeps its
 * meaning and is shown next to it, except 启用, which an expired key is not.
 */
function statusTags(k: ApiKey): Array<{ cls: string; text: string; id: string }> {
  const out: Array<{ cls: string; text: string; id: string }> = []
  const expired = keyExpired(k)
  if (expired) out.push({ cls: 'tag-bad', text: t('keys.status_expired'), id: 'expired' })
  switch (k.status) {
    case 'active':
      if (!expired) out.push({ cls: 'tag-ok', text: t('keys.status_active'), id: 'active' })
      break
    case 'inactive':
      out.push({ cls: 'tag-off', text: t('keys.status_inactive'), id: 'inactive' })
      break
    case 'quota_exhausted':
      out.push({ cls: 'tag-warn', text: t('keys.status_quota_exhausted'), id: 'quota_exhausted' })
      break
    case 'expired':
      if (!expired) out.push({ cls: 'tag-bad', text: t('keys.status_expired'), id: 'expired' })
      break
    default:
      out.push({ cls: 'tag-off', text: t('keys.status_unknown'), id: 'unknown' })
  }
  return out
}

function openRow(kind: 'edit' | 'connect', id: number): void {
  editError.value = null
  if (kind === 'edit') {
    if (editing.value === id) {
      editing.value = null
    } else {
      editingKey.value =
        displayKeys.value.find((k) => k.id === id) ??
        allKeysForFilter.value?.find((k) => k.id === id) ??
        keys.value.find((k) => k.id === id) ??
        null
      editing.value = id
    }
    connecting.value = null
  } else {
    connecting.value = connecting.value === id ? null : id
    editing.value = null
  }
}
</script>

<template>
  <section aria-labelledby="keys-title">
    <div class="flex flex-wrap items-start justify-between gap-4">
      <div>
        <h1 id="keys-title" class="text-lg font-semibold tracking-tight">{{ t('keys.title') }}</h1>
        <p v-if="listEmpty" class="mt-1 text-sm text-ink-2">{{ t('keys.lead') }}</p>
      </div>
      <!-- An empty list has its own 新建 Key button below: one is enough. -->
      <button v-if="!creating && !listEmpty" type="button" class="btn btn-primary" :disabled="loading || !groups.length" @click="creating = true">
        <Icon name="plus" :size="16" />{{ t('keys.new') }}
      </button>
    </div>
    <!-- Why 新建 Key is disabled: no plan is offered (a failed read says so on its own line below). -->
    <p v-if="!creating && !loading && !failed && !groups.length" class="mt-2 text-sm text-ink-2" data-testid="keys-no-groups">{{ t('keys.noGroups') }}<CommunityLink kind="admin" /></p>

    <div v-if="creating" class="rule-double mt-6 border-t border-rule-strong pb-6 pt-5">
      <h2 class="mb-4 text-md font-semibold">{{ t('keys.new') }}</h2>
      <p v-if="pendingCreate" class="mb-4 text-sm text-warn" role="status" data-testid="key-create-pending-warn">{{ t('keys.createPendingWarn') }}</p>
      <!-- A failed read is said (with 重试) below; "no plan offered" only after a read that worked. -->
      <p v-if="!loading && !failed && !groups.length && !createFormShown" class="text-sm text-ink-2">{{ t('keys.noGroups') }}<CommunityLink kind="admin" /></p>
      <KeyForm
        v-else-if="createFormShown"
        :groups="groups"
        :rates="rates"
        :rates-state="ratesState"
        :busy="busy"
        :error="createError"
        :resale-enabled="resaleOn"
        :resale-hold="app.resaleHold"
        :user-discount="userDiscount"
        :platform-visibility="app.platformVisibility"
        @retry-rates="loadRates"
        @recheck-resale="app.recheckResale"
        @submit="create" @cancel="creating = false; createError = null; router.replace({ query: {} })" />
    </div>

    <div v-if="pendingCreate" class="mt-4 flex flex-wrap items-center gap-x-3 gap-y-2 border border-warn/40 bg-warn-wash px-3 py-2 text-sm text-warn" role="status" data-testid="key-create-pending">
      <span class="min-w-0 flex-1">
        {{ t('keys.createPending', { name: pendingCreate.name }) }}
        <template v-if="pendingCreate.sameNameSeen"><br /><span data-testid="key-create-pending-hint">{{ t('keys.createPendingHint') }}</span></template>
      </span>
      <button type="button" class="btn btn-line btn-sm" :disabled="pendingRefreshing" data-testid="key-create-pending-refresh" @click="refreshPending">{{ t('keys.refreshList') }}</button>
      <button type="button" class="btn btn-quiet btn-sm" data-testid="key-create-pending-dismiss" @click="pendingCreate = null">{{ t('common.dismiss') }}</button>
    </div>

    <div class="mt-6">
      <p v-if="failed" class="py-6 text-sm text-seal" role="alert">
        {{ t('common.loadFailed') }} <button type="button" class="btn btn-quiet btn-sm" @click="load">{{ t('common.retry') }}</button>
      </p>
      <div v-else-if="loading" class="space-y-3 pt-2">
        <div v-for="i in 3" :key="i" class="skeleton h-10" />
      </div>
      <div v-else-if="listEmpty" class="border-y border-rule py-10 text-center" data-testid="keys-empty">
        <p class="text-sm text-ink-2">{{ t('keys.empty') }}</p>
        <button type="button" class="btn btn-primary mt-4" :disabled="!groups.length" @click="creating = true">
          <Icon name="plus" :size="16" />{{ t('keys.new') }}
        </button>
      </div>

      <template v-else>
        <div v-if="showFilters" class="mb-3 flex flex-wrap items-center gap-x-3 gap-y-2" data-testid="keys-filters">
          <div
            v-if="filterPlatformOptions.length >= 2"
            role="group"
            :aria-label="t('keys.filterPlatform')"
            class="inline-flex flex-wrap rounded border border-field-line p-0.5"
            data-testid="keys-filter-platforms"
          >
            <button
              type="button"
              class="touch-target h-7 rounded-[3px] px-2.5 text-xs transition-colors duration-150"
              :class="platformFilter === 'all' ? 'bg-blue text-on-blue' : 'text-ink-2 hover:text-ink'"
              :aria-pressed="platformFilter === 'all'"
              data-testid="keys-filter-platform-all"
              @click="platformFilter = 'all'"
            >
              {{ t('keys.filterAll') }}
            </button>
            <button
              v-for="p in filterPlatformOptions"
              :key="p"
              type="button"
              class="touch-target h-7 rounded-[3px] px-2.5 text-xs transition-colors duration-150"
              :class="platformFilter === p ? 'bg-blue text-on-blue' : 'text-ink-2 hover:text-ink'"
              :aria-pressed="platformFilter === p"
              :data-testid="`keys-filter-platform-${p}`"
              @click="platformFilter = p"
            >
              {{ PLATFORM_META[p].badge }}
            </button>
          </div>
          <input
            v-model.trim="searchQuery"
            type="search"
            class="field h-8 w-44 text-xs"
            :placeholder="t('keys.filterSearchPlaceholder')"
            :aria-label="t('keys.filterSearchPlaceholder')"
            data-testid="keys-filter-search"
          />
          <label class="inline-flex cursor-pointer items-center gap-1.5 text-xs text-ink-2">
            <input v-model="hideInactive" type="checkbox" data-testid="keys-filter-hide-inactive" />
            <span>{{ t('keys.filterHideInactive') }}</span>
          </label>
          <span v-if="filterLoading" class="text-xs text-ink-3" role="status" data-testid="keys-filter-loading">{{ t('keys.filterLoading') }}</span>
          <span v-else-if="filterFailed" class="text-xs text-seal" role="alert" data-testid="keys-filter-failed">
            {{ t('keys.filterLoadFailed') }}
            <button type="button" class="btn btn-quiet btn-sm" data-testid="keys-filter-retry" @click="loadAllKeysForFilter">{{ t('common.retry') }}</button>
          </span>
        </div>

        <div v-if="hasActiveFilters && !filterLoading && !filteredKeys.length" class="border-y border-rule py-8 text-center text-sm text-ink-2" data-testid="keys-filter-empty">
          <span>{{ t('keys.filterEmpty') }}</span>
          <button type="button" class="btn btn-quiet btn-sm ml-1" data-testid="keys-filter-reset" @click="resetFilters">{{ t('keys.filterReset') }}</button>
        </div>

        <ul v-else-if="displayKeys.length" class="border-t border-rule-strong">
          <li v-for="k in displayKeys" :key="k.id" class="border-b border-rule" :class="justCreated === k.id && 'bg-blue-wash/50'">
            <div class="grid grid-cols-1 gap-x-6 gap-y-2 py-4 md:grid-cols-[minmax(0,1fr)_minmax(11rem,auto)_auto] md:items-center">
              <div class="min-w-0">
                <div class="flex flex-wrap items-center gap-2">
                  <span class="truncate font-medium">{{ k.name }}</span>
                  <span v-for="tag in statusTags(k)" :key="tag.id" class="tag" :class="tag.cls" :data-testid="`key-tag-${tag.id}`">{{ tag.text }}</span>
                </div>
                <div class="mt-0.5 text-xs text-ink-3">
                  <template v-if="showPlatformPrefix(k)">
                    <span class="font-medium text-ink-2" :data-platform="keyPlatform(k)" data-testid="key-platform-badge">{{ keyPlatformBadge(k) }}</span>
                    <template v-if="k.group_id != null"> · </template>
                  </template>
                  <span data-testid="key-group-name">{{ k.group_id == null ? '—' : keySupported(k) ? keyGroupName(k) : t('keys.otherGroup') }}</span>
                  <template v-if="keyGroup(k)"> · <span data-testid="key-group-rate">{{ keyRateText(keyGroup(k)!) }}</span></template>
                  <template v-if="keySupported(k) && keyOnAsk(k)">
                    · <span data-testid="key-cap-shown" :class="capText(k).bad && 'text-seal'">{{ capText(k).text }}</span>
                  </template>
                  <template v-if="keySupported(k) && keyModelRates(k)"> · <span data-testid="key-model-rate">{{ keyModelRates(k) }}</span></template>
                  <template v-if="isResaleKey(k)"> · <span data-testid="key-resale-meta">{{ t('keys.resale.rowMeta', { rate: resaleRateText(k.resale_rate) }) }}</span></template>
                </div>
                <div class="mt-1 min-w-0">
                  <code v-if="!revealed.has(k.id)" class="block min-w-0 truncate font-mono text-xs text-ink-3" data-testid="key-masked">{{ maskKey(k.key) }}</code>
                  <template v-else>
                    <code class="block min-w-0 break-all font-mono text-xs text-ink" data-testid="key-full">{{ k.key }}</code>
                    <i18n-t keypath="keyMenu.fullKeyNote" tag="p" scope="global" class="mt-1 text-xs text-ink-3" data-testid="key-full-note">
                      <template #lookup><RouterLink to="/key-usage">{{ t('keyMenu.lookup') }}</RouterLink></template>
                      <template #connect>{{ t('keys.connect') }}</template>
                    </i18n-t>
                  </template>
                </div>
                <p v-if="allShared !== null && keyOnHosted(k)" class="mt-1 text-xs text-warn" data-testid="key-all-shared">
                  {{ t('keys.allShared', { n: allShared }) }} ·
                  <RouterLink :to="{ path: '/hosted', query: { tab: 'accounts' } }" data-testid="key-all-shared-link">{{ t('keys.viewAccounts') }}</RouterLink>
                </p>
              </div>

              <dl class="grid grid-cols-2 gap-x-4 text-xs md:block md:space-y-0.5">
                <div class="flex gap-1.5">
                  <dt class="shrink-0 text-ink-3">{{ t('keys.used') }}</dt>
                  <dd class="num" data-testid="key-used">{{ moneySmart(k.quota_used) }}<template v-if="k.quota"> / {{ money(k.quota, 2) }}</template><span v-if="isResaleKey(k)" class="text-ink-3" data-testid="key-used-buyer">{{ t('keys.resale.usedBuyer') }}</span></dd>
                </div>
                <div class="flex gap-1.5">
                  <dt class="text-ink-3">{{ t('keys.lastUsed') }}</dt>
                  <dd class="num">{{ k.last_used_at ? shortTime(k.last_used_at, intlLocale()) : t('keys.never') }}</dd>
                </div>
                <div v-if="k.expires_at" class="flex gap-1.5">
                  <dt class="text-ink-3">{{ t('keys.expires') }}</dt>
                  <dd class="num">{{ dateOnly(k.expires_at, intlLocale()) }}</dd>
                </div>
              </dl>

              <div class="flex flex-wrap items-center gap-1 md:justify-end">
                <button
                  type="button"
                  class="btn btn-sm"
                  :class="connectPrimary(k) ? 'btn-primary' : 'btn-line'"
                  :aria-expanded="connecting === k.id"
                  :disabled="!!connectOff(k) && connecting !== k.id"
                  :title="connectOff(k) || undefined"
                  :aria-describedby="connectOff(k) ? `key-connect-off-${k.id}` : undefined"
                  :data-testid="`key-connect-${k.id}`"
                  @click="openRow('connect', k.id)"
                >
                  {{ t('keys.connect') }}
                  <Icon name="chevronDown" :size="14" class="transition-transform" :class="connecting === k.id && 'rotate-180'" />
                </button>
                <button type="button" class="btn btn-quiet btn-sm" :aria-expanded="editing === k.id" @click="openRow('edit', k.id)">{{ t('common.edit') }}</button>
                <KeyMoreMenu :api-key="k" :revealed="revealed.has(k.id)" @reveal="reveal(k.id)" @toggle="toggle(k)" @delete="toDelete = k" />
                <p v-if="connectOff(k)" :id="`key-connect-off-${k.id}`" class="w-0 min-w-full text-xs text-ink-3 md:text-right" :data-testid="`key-connect-off-${k.id}`">{{ connectOff(k) }}</p>
              </div>
            </div>

            <div v-if="connecting === k.id" class="border-t border-rule-soft pb-6 pt-4">
              <ConnectPanel
                :api-key="k.key"
                :api-key-id="k.id"
                :platform="keyPlatform(k)"
                :supported="keySupported(k)"
                :key-expired="keyExpired(k)"
                :key-disabled="k.status === 'inactive'"
                :just-created="justCreated === k.id"
                :spends-wallet="keyUsesWallet(k)"
              />
            </div>
            <div v-if="editing === k.id" class="border-t border-rule-soft pb-6 pt-4">
              <KeyForm :groups="groups" :rates="rates" :initial="k" :busy="busy" :error="editError" :resale-enabled="resaleOn" :resale-hold="app.resaleHold" :user-discount="userDiscount" :platform-visibility="app.platformVisibility" @recheck-resale="app.recheckResale" @submit="save(k, $event)" @cancel="editing = null; editError = null" />
            </div>
          </li>
        </ul>
      </template>
      <Pager v-if="!loading && displayTotal > 0" :page="displayPage" :pages="displayPages" :total="displayTotal" @go="goPage" />
    </div>

    <ConfirmDialog
      :open="!!toDelete"
      :title="t('keys.deleteTitle', { name: toDelete?.name ?? '' })"
      :body="t('keys.deleteBody')"
      :confirm-label="t('common.delete')"
      danger
      :busy="busy"
      @confirm="confirmDelete"
      @cancel="toDelete = null"
    />
  </section>
</template>
