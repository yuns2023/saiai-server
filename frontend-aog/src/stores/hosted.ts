import { defineStore } from 'pinia'
import { computed, ref } from 'vue'
import { groupsApi, hostedApi, type HostedApplication, type OwnedAccount, type OwnerState, type SelfOnboardConfig } from '@/api'

export interface PendingConvert {
  requestId: string
  amount: string
}

/** One payout submission: its idempotency key, the exact payload sent and the address version it was confirmed for. */
export interface PendingPayout {
  requestId: string
  network: string
  asset: string
  amount: string
  /** The receiving address version shown when the owner confirmed (0 = unknown). */
  destinationId: number
  address: string
}

export function pendingPayoutKey(userId: number): string {
  return `ccyou.payouts.pending.${userId}`
}

/** The stored unconfirmed payout of this user; null when none or unusable (a record without a valid id cannot be replayed). */
export function readPendingPayout(userId: number): PendingPayout | null {
  try {
    const raw = localStorage.getItem(pendingPayoutKey(userId))
    if (raw === null) return null
    const v = JSON.parse(raw) as Partial<PendingPayout> | null
    if (
      v &&
      typeof v.requestId === 'string' &&
      UUID_RE.test(v.requestId) &&
      typeof v.network === 'string' &&
      typeof v.asset === 'string' &&
      typeof v.amount === 'string' &&
      /^\d+(\.\d{1,2})?$/.test(v.amount)
    ) {
      return {
        requestId: v.requestId,
        network: v.network,
        asset: v.asset,
        amount: v.amount,
        destinationId: typeof v.destinationId === 'number' ? v.destinationId : 0,
        address: typeof v.address === 'string' ? v.address : ''
      }
    }
  } catch {
    // Unreadable: treated as none (the server allows one open request; the history shows what exists).
  }
  return null
}

export function pendingConvertKey(userId: number): string {
  return `ccyou.market.pendingConvert.${userId}`
}

const UUID_RE = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i

/**
 * absent: no record (a new conversion may start); valid: retry only that one;
 * unreadable: storage threw, or a record is there but is not valid — neither
 * start a new conversion nor overwrite it (the user clears it explicitly).
 */
export type StoredConvert = { state: 'absent' } | { state: 'valid'; value: PendingConvert } | { state: 'unreadable' }

const NIL_UUID = '00000000-0000-0000-0000-000000000000'

/** What the server accepts: a non-nil UUID and a positive amount with at most 2 decimals. */
function validRecord(requestId: unknown, amount: unknown): requestId is string {
  return (
    typeof requestId === 'string' &&
    UUID_RE.test(requestId) &&
    requestId !== NIL_UUID &&
    typeof amount === 'string' &&
    /^\d+(\.\d{1,2})?$/.test(amount) &&
    /[1-9]/.test(amount)
  )
}

export function readPendingConvert(userId: number): StoredConvert {
  let raw: string | null
  try {
    raw = localStorage.getItem(pendingConvertKey(userId))
  } catch {
    return { state: 'unreadable' }
  }
  if (raw === null) return { state: 'absent' }
  try {
    const v = JSON.parse(raw) as Partial<PendingConvert> | null
    if (v && validRecord(v.requestId, v.amount)) return { state: 'valid', value: { requestId: v.requestId, amount: v.amount as string } }
  } catch {
    // Not JSON: unreadable below.
  }
  return { state: 'unreadable' }
}

/** Writes the record and reads it back; false when storage refused it (then nothing may be sent). */
function storePendingConvert(userId: number, v: PendingConvert): boolean {
  try {
    localStorage.setItem(pendingConvertKey(userId), JSON.stringify(v))
  } catch {
    return false
  }
  const back = readPendingConvert(userId)
  return back.state === 'valid' && back.value.requestId === v.requestId && back.value.amount === v.amount
}

/**
 * Runs the local read/check/write steps under a per-user Web Lock so two tabs
 * cannot interleave them. Never held across the HTTP call. Without
 * navigator.locks (old browsers) the steps run unlocked: two tabs racing
 * within the same moment could both start — an accepted limitation.
 */
async function withConvertLock<T>(userId: number, fn: () => T): Promise<T> {
  return withUserLock(`ccyou-market-convert-${userId}`, fn)
}

async function withUserLock<T>(name: string, fn: () => T): Promise<T> {
  const locks = typeof navigator !== 'undefined' ? navigator.locks : undefined
  if (!locks || typeof locks.request !== 'function') return fn()
  return (await locks.request(name, () => fn())) as T
}

/** started: recorded (send it); pending: another record exists (shown instead); storage: not recorded; aborted: user changed. */
export type BeginPayoutResult = 'started' | 'pending' | 'storage' | 'aborted' | 'invalid'

/** 'aborted': the user or session changed while waiting for the lock — nothing written. */
export type BeginConvertResult = 'started' | 'pending' | 'unreadable' | 'storage' | 'aborted' | 'invalid'

/** A successful list is trusted this long before a navigation or focus checks again. */
export const HOSTED_TTL_MS = 5 * 60_000
/** After a failed attempt, wait at least this long before trying again. */
export const HOSTED_RETRY_MS = 30_000

/**
 * Hosted accounts the signed-in user owns (now or in the past). The app shell
 * asks for it on mount, on navigation and when the window regains focus;
 * ensureLoaded() only fetches when the list is older than HOSTED_TTL_MS or
 * the last attempt failed (no sooner than HOSTED_RETRY_MS after it), so an
 * account assigned after sign-in shows up without a reload. The navigation
 * entry shows only when there is at least one account; a failed first load
 * leaves the list empty, which hides the entry.
 *
 * The self-onboarding switch is checked the same way (own timestamps): when it
 * is on, the entry shows for everyone so a user can submit a first account.
 * A server without self-onboarding (or a failed check) counts as off.
 */
export const useHostedStore = defineStore('hosted', () => {
  const accounts = ref<OwnedAccount[]>([])
  const loaded = ref(false)
  const failed = ref(false)
  const hasAny = computed(() => accounts.value.length > 0)
  const onboard = ref<SelfOnboardConfig | null>(null)
  /** The latest self-onboarding config read failed (404 on a server without it included); `onboard` keeps what it had. */
  const configFailed = ref(false)
  /** An owner action (pause / resume / withdraw) in flight, kept across page remounts so two never overlap. */
  const ownerBusy = ref<number | null>(null)
  /** I have at least one self-onboarding application (any status); null = unknown. */
  const hasApplications = ref<boolean | null>(null)
  /**
   * An earnings conversion sent but not definitely answered yet (in flight,
   * timeout, network, 429/401/403/5xx). The next attempt replays it with the
   * same request id and amount — after leaving the page, after a reload and
   * from another tab: localStorage (one key per user) is the source of truth,
   * this ref mirrors it. Change it only through beginConvert / settleConvert.
   */
  const pendingConvert = ref<PendingConvert | null>(null)
  /** The user whose stored conversion pendingConvert mirrors (null: not loaded). */
  let pendingOwner: number | null = null
  /** A record is stored but cannot be read: no new conversion until the user clears it. */
  const pendingUnreadable = ref(false)
  /**
   * Bumped on every definite outcome — here (even if the local record could
   * not be removed) or seen from another visit / tab: pages refresh summary
   * and ledger once per outcome.
   */
  const settledSeq = ref(0)
  let settlingHere = false
  /** A conversion request is in flight (kept across page remounts). */
  const convertBusy = ref(false)
  /**
   * The /hosted entry: owners, anyone while self-onboarding is open, and anyone
   * with an application (switch off: they can still see and cancel it).
   */
  const showEntry = computed(() => hasAny.value || onboard.value?.enabled === true || hasApplications.value === true)

  /**
   * A sharing listing is being changed, or was changed after the list on hand was read: its
   * market_status may be stale. Pages that judge from it (API keys, overview) claim nothing until a
   * list read that STARTED after every listing write finished (either way) has answered. Set by
   * beginListingWrite(), cleared only by such a read.
   */
  const listingUnsure = ref(false)
  /** Listing writes sent and not answered yet. */
  let writesInFlight = 0
  /** Bumped when a listing write finishes (either way). */
  let writesDone = 0

  /**
   * Show every amount and time in full on the hosted pages (phones have no hover for the title):
   * one switch for the page, shown on each tab.
   */
  const showExact = ref(false)

  /** A listing of one account changed (an accepted write, or pause / resume / stop): the others' tier ranks may have moved. */
  const marketWritten = ref<{ accountId: number; seq: number } | null>(null)
  function notifyMarketWritten(accountId: number): void {
    marketWritten.value = { accountId, seq: (marketWritten.value?.seq ?? 0) + 1 }
  }

  /* ---------- Owner payouts (提现到钱包) ---------- */
  /**
   * Bumped whenever a payout write (address set / removed, payout requested / cancelled) finishes,
   * with any outcome: success, error or unknown. Pages re-read the payout views, the earnings
   * summary and the ledger once per bump, and drop any read that started before it.
   */
  const payoutSeq = ref(0)
  function notePayoutWritten(): void {
    payoutSeq.value++
  }
  /** A payout write in flight (kept across page remounts so two never overlap). */
  const payoutBusy = ref<'address' | 'revoke' | 'create' | 'cancel' | null>(null)
  /**
   * A payout request sent without a definite answer (network, timeout, 5xx): the next attempt
   * replays it with the same request id, network, asset and amount. Recorded in localStorage per
   * user before it is sent, so it survives remounts and reloads; it ends only with a definite
   * answer or when the request shows up in the owner's payout list.
   */
  const pendingPayout = ref<PendingPayout | null>(null)
  let payoutOwner: number | null = null
  function loadPendingPayout(userId: number | null | undefined): void {
    payoutOwner = typeof userId === 'number' ? userId : null
    pendingPayout.value = payoutOwner === null ? null : readPendingPayout(payoutOwner)
  }
  /** Storage is the source of truth: another tab may have recorded or settled a payout meanwhile. */
  function syncPendingPayout(): void {
    if (payoutOwner === null) return
    pendingPayout.value = readPendingPayout(payoutOwner)
  }
  /**
   * Starts a new submission: under the per-user lock (shared by tabs), reads the stored record, and only when there is
   * none generates the request id (make()) and records it. Two tabs can therefore never both start one.
   */
  async function beginPayout(
    make: () => PendingPayout,
    check: () => string = () => ''
  ): Promise<{ result: BeginPayoutResult; record: PendingPayout | null; reason?: string }> {
    const owner = payoutOwner
    if (owner === null) return { result: 'storage', record: null }
    return withUserLock(`ccyou-payout-${owner}`, () => {
      if (payoutOwner !== owner) return { result: 'aborted' as const, record: null }
      const existing = readPendingPayout(owner)
      if (existing) {
        pendingPayout.value = existing
        return { result: 'pending' as const, record: existing }
      }
      // The submission is checked once more on the latest state, now that the lock is held (nothing written yet).
      const reason = check()
      if (reason) return { result: 'invalid' as const, record: null, reason }
      const v = make()
      return recordPendingPayout(v) ? { result: 'started' as const, record: v } : { result: 'storage' as const, record: null }
    })
  }
  /** Records a submission before it is sent; false when it could not be stored (then nothing may be sent). */
  function recordPendingPayout(v: PendingPayout): boolean {
    if (payoutOwner === null) return false
    try {
      localStorage.setItem(pendingPayoutKey(payoutOwner), JSON.stringify(v))
    } catch {
      return false
    }
    const back = readPendingPayout(payoutOwner)
    if (!back || back.requestId !== v.requestId) return false
    pendingPayout.value = back
    return true
  }
  /** Ends the recorded submission (only the one with this id). */
  /**
   * Compare-and-delete under the per-user lock (like settleConvert): the stored record is removed only when it is
   * still this request id — another tab's newer record is never touched. Memory then follows storage.
   */
  async function settlePendingPayout(requestId: string): Promise<void> {
    const owner = payoutOwner
    if (pendingPayout.value?.requestId === requestId) pendingPayout.value = null
    if (owner === null) return
    try {
      await withUserLock(`ccyou-payout-${owner}`, () => {
        if (payoutOwner !== owner) return
        const stored = readPendingPayout(owner)
        if (!stored || stored.requestId !== requestId) return
        localStorage.removeItem(pendingPayoutKey(owner))
      })
    } catch {
      // Kept: the next attempt replays the same id (safe).
    }
    if (payoutOwner === owner) syncPendingPayout()
  }

  /** Bumped by reset(); a list fetched for a previous account is discarded. */
  let generation = 0
  /** Owner actions applied so far (ordering against list reads). */
  let ownerSeq = 0
  const ownerOverrides = new Map<number, { seq: number; state: OwnerState }>()
  let inflight: Promise<OwnedAccount[]> | null = null
  let lastSuccessAt: number | null = null
  let lastFailureAt: number | null = null

  /** Fetches the list (sharing a request already in flight). Rejects on failure; the list keeps its last value. */
  function load(): Promise<OwnedAccount[]> {
    if (inflight) return inflight
    const issuedIn = generation
    const issuedAfter = ownerSeq
    // Only a read that starts with no listing write open can vouch for the listing state.
    const issuedClean = writesInFlight === 0
    const issuedDone = writesDone
    const request = hostedApi
      .listOwnedAccounts()
      .then((raw) => {
        // A pause / resume / withdraw that finished after this list was asked for wins over it.
        const list = raw.map((a) => {
          const o = ownerOverrides.get(a.account_id)
          return o && o.seq > issuedAfter ? { ...a, owner_paused: o.state.owner_paused, withdraw_requested: o.state.withdraw_requested } : a
        })
        if (issuedIn === generation) {
          accounts.value = list
          failed.value = false
          lastSuccessAt = Date.now()
          // Started after every listing write finished, and none started or finished since: current again.
          if (issuedClean && issuedDone === writesDone && writesInFlight === 0) listingUnsure.value = false
        }
        return list
      })
      .catch((e: unknown) => {
        if (issuedIn === generation) {
          failed.value = true
          lastFailureAt = Date.now()
        }
        throw e
      })
      .finally(() => {
        if (issuedIn === generation) {
          loaded.value = true
          inflight = null
        }
      })
    inflight = request
    return request
  }

  /**
   * A list read that starts after now: a request already in flight (possibly
   * sent before a write the caller just made) is awaited, then a new one goes out.
   */
  async function reload(): Promise<OwnedAccount[]> {
    const issuedIn = generation
    if (inflight) await inflight.catch(() => undefined)
    if (issuedIn !== generation) return accounts.value
    // Another fresh caller may have started one meanwhile; it also began after our write.
    return load()
  }

  /** Whether a background check is due now. */
  function due(now: number): boolean {
    if (inflight) return false
    if (failed.value) return lastFailureAt === null || now - lastFailureAt >= HOSTED_RETRY_MS
    return lastSuccessAt === null || now - lastSuccessAt >= HOSTED_TTL_MS
  }

  /** A listing write is about to be sent: the list on hand may be stale from now on. Pair with endListingWrite(). */
  function beginListingWrite(): void {
    writesInFlight++
    listingUnsure.value = true
  }

  /** That write was answered (either way, or it is abandoned): read the list again, after the write. */
  function endListingWrite(): void {
    writesInFlight = Math.max(0, writesInFlight - 1)
    writesDone++
    reload().catch(() => undefined)
  }

  /* ---------- My applications (one source: the latest answer drives the flag and the page) ---------- */
  let appsInflight: Promise<HostedApplication[]> | null = null
  /** The list as last read (or changed locally); [] until read. */
  const applications = ref<HostedApplication[]>([])
  /** The last read worked (a server without self-onboarding, 404, counts as an empty list). */
  const appsLoaded = ref(false)
  /** The last read failed (and nothing newer answered). */
  const appsFailed = ref(false)
  /** Some read answered, either way. */
  const appsAnswered = ref(false)
  /** Bumped by a local change: a read issued before it cannot undo it. */
  let appsSeq = 0
  /** The appsSeq value the shown list was read at (a read only lands while appsSeq is still the one it started at). */
  const appsReadSeq = ref(0)
  /** Bumped whenever an applications read answers (either way). */
  let appsAnswers = 0
  /** The appsSeq value of the last read that failed (a read that failed after a change of mine has a value ≥ that change). */
  const appsFailedSeq = ref(-1)

  /**
   * Reads my self-onboarding applications into the store (list, loaded / failed, hasApplications). A call
   * while one is in flight shares it, unless `fresh` (after a change of mine), which waits for it and reads
   * again. Rejects like the read; the store state is set either way.
   */
  async function fetchApplications(fresh = false): Promise<HostedApplication[]> {
    if (appsInflight && !fresh) return appsInflight
    // Fresh: wait for any read in flight (it may have started before my change), then read again.
    while (appsInflight) await appsInflight.catch(() => undefined)
    const issuedIn = generation
    const issuedSeq = appsSeq
    const current = () => issuedIn === generation && issuedSeq === appsSeq
    const request = Promise.resolve()
      .then(() => hostedApi.listApplications())
      .then(
        (list) => {
          if (current()) {
            applications.value = list
            appsReadSeq.value = issuedSeq
            appsLoaded.value = true
            appsFailed.value = false
            hasApplications.value = list.length > 0
          }
          return list
        },
        (e: unknown) => {
          if (current()) {
            if ((e as { status?: unknown } | null)?.status === 404) {
              // No self-onboarding on this server: no applications.
              applications.value = []
              appsReadSeq.value = issuedSeq
              appsLoaded.value = true
              appsFailed.value = false
              hasApplications.value = false
            } else {
              appsFailed.value = true
              appsFailedSeq.value = issuedSeq
            }
          }
          throw e
        }
      )
      .finally(() => {
        if (issuedIn === generation) {
          appsAnswered.value = true
          appsAnswers++
        }
        if (appsInflight === request) appsInflight = null
      })
    appsInflight = request
    return request
  }

  /** My own change (submitted / cancelled), shown at once; reads issued before it are not taken. */
  function noteApplication(a: HostedApplication): void {
    appsSeq++
    applications.value = [a, ...applications.value.filter((x) => x.id !== a.id)]
    hasApplications.value = true
  }

  /** A change of mine whose result is not known yet: reads issued before it are not taken (the list stays as it is). */
  function noteApplicationsChanged(): void {
    appsSeq++
  }

  /** The current read generation: a list read that lands with appsReadSeq ≥ this value started after now. */
  function applicationsSeq(): number {
    return appsSeq
  }

  /** Background check: fetches only when due; never rejects. */
  function ensureLoaded(): void {
    if (due(Date.now())) load().catch(() => undefined)
  }

  /* ---------- Self-onboarding switch ---------- */
  let configInflight: Promise<SelfOnboardConfig> | null = null
  let configSuccessAt: number | null = null
  let configFailureAt: number | null = null

  /** Fetches the self-onboarding config (sharing a request in flight). Rejects on failure; the last value stays. */
  function loadConfig(): Promise<SelfOnboardConfig> {
    if (configInflight) return configInflight
    const issuedIn = generation
    /** Applications answers so far: one arriving while this read is out (the page's own, either way) is not repeated. */
    const answersAtStart = appsAnswers
    // Wrapped so a missing endpoint or a throwing stub also lands in catch.
    const request = Promise.resolve()
      .then(() => hostedApi.selfOnboardConfig())
      .then((cfg) => {
        if (issuedIn === generation) {
          onboard.value = cfg
          configFailed.value = false
          configSuccessAt = Date.now()
          configFailureAt = null
          // Best effort: whether there is anything to show on /hosted besides the form. A read in flight (the page's
          // own) is shared. One that answered while this config read was out — success or failure — is not
          // repeated: the next read is an explicit retry or a later refresh. Skipped once a read worked.
          if (appsInflight || (appsAnswers === answersAtStart && !appsLoaded.value)) fetchApplications().catch(() => undefined)
        }
        return cfg
      })
      .catch((e: unknown) => {
        if (issuedIn === generation) {
          configFailureAt = Date.now()
          configFailed.value = true
          // The switch keeps its last value, but a price is not shown from a stale read (the fee may have changed).
          if (onboard.value && (onboard.value.fee_rate !== null || onboard.value.fee_rates_by_platform !== undefined)) {
            onboard.value = { ...onboard.value, fee_rate: null, fee_rates_by_platform: undefined }
          }
        }
        throw e
      })
      .finally(() => {
        if (issuedIn === generation) configInflight = null
      })
    configInflight = request
    return request
  }

  function configDue(now: number): boolean {
    if (configInflight) return false
    if (configFailureAt !== null) return now - configFailureAt >= HOSTED_RETRY_MS
    return configSuccessAt === null || now - configSuccessAt >= HOSTED_TTL_MS
  }

  /** Background check of the switch; never rejects. */
  function ensureConfig(): void {
    if (configDue(Date.now())) loadConfig().catch(() => undefined)
  }

  /** Current session tag; pass it back to applyOwnerState so a late answer after sign-out is dropped. */
  function session(): number {
    return generation
  }

  /** Applies an owner pause / resume / withdraw answer to the listed account; false when the session changed meanwhile. */
  function applyOwnerState(state: OwnerState, issuedIn: number = generation): boolean {
    if (issuedIn !== generation) return false
    ownerOverrides.set(state.id, { seq: ++ownerSeq, state })
    accounts.value = accounts.value.map((a) =>
      a.account_id === state.id ? { ...a, owner_paused: state.owner_paused, withdraw_requested: state.withdraw_requested } : a
    )
    return true
  }

  /** Starts mirroring the stored unsettled conversion of this user (and follows other tabs). */
  function loadPendingConvert(userId: number | null | undefined): void {
    if (!userId) {
      pendingOwner = null
      pendingConvert.value = null
      pendingUnreadable.value = false
      return
    }
    pendingOwner = userId
    syncPendingConvert()
  }

  /** The account whose transfer record this store mirrors (and under which a new one is written); null: none. */
  function pendingOwnerId(): number | null {
    return pendingOwner
  }

  /** Reads the stored record again (another tab may have started or settled one). */
  function syncPendingConvert(): void {
    const stored: StoredConvert = pendingOwner !== null ? readPendingConvert(pendingOwner) : { state: 'absent' }
    const value = stored.state === 'valid' ? stored.value : null
    const before = pendingConvert.value
    if (value?.requestId !== before?.requestId || value?.amount !== before?.amount) {
      pendingConvert.value = value
      // Settled by another visit or tab: pages refresh as for a local outcome.
      if (before && value?.requestId !== before.requestId && !settlingHere) settledSeq.value++
    }
    pendingUnreadable.value = stored.state === 'unreadable'
  }

  /**
   * Records a NEW conversion before it is sent (read → empty? → write → read
   * back, under the per-user lock). 'pending': a conversion of this user is
   * still unsettled (any tab), the mirror shows it; 'unreadable': the record
   * cannot be read — nothing is written; 'storage': no signed-in user or the
   * record did not stick. Only 'started' may be sent.
   */
  /** check: run under the lock right before recording (false = 'invalid', nothing written). */
  async function beginConvert(v: PendingConvert, check: () => boolean = () => true): Promise<BeginConvertResult> {
    const userId = pendingOwner
    if (userId === null) return 'storage'
    const gen = generation
    // A lock failure rejects: the caller reports "not sent" (nothing was written or sent).
    const result = await withConvertLock(userId, (): BeginConvertResult => {
      if (pendingOwner !== userId || generation !== gen) return 'aborted'
      const stored = readPendingConvert(userId)
      if (stored.state === 'valid') return 'pending'
      if (stored.state === 'unreadable') return 'unreadable'
      if (!check()) return 'invalid'
      return storePendingConvert(userId, v) ? 'started' : 'storage'
    })
    if (pendingOwner === userId) syncPendingConvert()
    return result
  }


  /**
   * A definite outcome for this conversion: compare-and-delete under the lock
   * (another tab's record is never removed). false when the lock or the delete
   * failed: the record stays and a retry replays it with the same id (safe).
   */
  async function settleConvert(requestId: string): Promise<boolean> {
    settledSeq.value++
    const userId = pendingOwner
    if (userId === null) return false
    const gen = generation
    let ok = false
    try {
      ok = await withConvertLock(userId, () => {
        if (pendingOwner !== userId || generation !== gen) return false
        const stored = readPendingConvert(userId)
        // Unreadable (before or after the delete) = clean-up not confirmed.
        if (stored.state === 'unreadable') return false
        if (stored.state !== 'valid' || stored.value.requestId !== requestId) return true
        try {
          localStorage.removeItem(pendingConvertKey(userId))
        } catch {
          return false
        }
        const after = readPendingConvert(userId)
        return after.state === 'absent' || (after.state === 'valid' && after.value.requestId !== requestId)
      })
    } catch {
      ok = false
    }
    if (pendingOwner === userId) {
      settlingHere = true
      syncPendingConvert()
      settlingHere = false
    }
    return ok
  }

  /** The user's explicit step after checking the ledger: drop an unreadable record (only if it is still unreadable). */
  /** Rejects when the lock or the delete fails (the caller shows an error). */
  async function clearUnreadableConvert(): Promise<void> {
    const userId = pendingOwner
    if (userId === null) return
    const gen = generation
    try {
      await withConvertLock(userId, () => {
        if (pendingOwner !== userId || generation !== gen) return
        if (readPendingConvert(userId).state !== 'unreadable') return
        localStorage.removeItem(pendingConvertKey(userId))
      })
    } finally {
      if (pendingOwner === userId) syncPendingConvert()
    }
  }

  /** A listing action answered after its page was left: the page on screen re-reads that account. */
  const listingChanged = ref<{ accountId: number; seq: number } | null>(null)
  function notifyListingChanged(accountId: number): void {
    listingChanged.value = { accountId, seq: (listingChanged.value?.seq ?? 0) + 1 }
  }

  if (typeof window !== 'undefined') {
    window.addEventListener('storage', (e) => {
      if (pendingOwner !== null && (e.key === null || e.key === pendingConvertKey(pendingOwner))) syncPendingConvert()
      if (payoutOwner !== null && (e.key === null || e.key === pendingPayoutKey(payoutOwner))) syncPendingPayout()
    })
  }

  /**
   * Per-model multipliers (model_rate_multipliers) of the groups I can bind, by group id: the price dialogs name a
   * tier's multipliers (the Fable note) from its group. null: not read yet or the last read failed (the dialogs then
   * say so in general words, never "1×"); a group missing from the answer, or a value that is not a plain object, is
   * unknown too. Read again every time a price dialog opens (an administrator may change them at any time); a read
   * already in flight is shared.
   */
  const groupModelRates = ref<Record<number, Record<string, number> | undefined> | null>(null)
  let groupRatesInflight: Promise<void> | null = null
  function loadGroupModelRates(): void {
    if (groupRatesInflight) return
    const issuedIn = generation
    groupRatesInflight = groupsApi
      .available()
      .then((list) => {
        if (issuedIn !== generation) return
        // Anything but a plain object (absent, null) is unknown, never "no multipliers".
        const readable = (m: unknown) => (m && typeof m === 'object' && !Array.isArray(m) ? (m as Record<string, number>) : undefined)
        groupModelRates.value = Object.fromEntries(list.map((g) => [g.id, readable(g.model_rate_multipliers)]))
      })
      .catch(() => {
        // A failed re-read does not keep an older answer as if it were current.
        if (issuedIn === generation) groupModelRates.value = null
      })
      .finally(() => {
        if (issuedIn === generation) groupRatesInflight = null
      })
  }

  /**
   * Bumped when a transfer to balance answered with an unknown outcome (5xx, network): the page reads the earnings
   * summary again so every figure reflects what the server did, whatever it was.
   */
  const convertCheckSeq = ref(0)
  function noteConvertUnknown(): void {
    convertCheckSeq.value++
  }

  function reset(): void {
    generation++
    inflight = null
    lastSuccessAt = null
    lastFailureAt = null
    accounts.value = []
    loaded.value = false
    failed.value = false
    listingUnsure.value = false
    writesInFlight = 0
    writesDone++
    showExact.value = false
    marketWritten.value = null
    appsInflight = null
    applications.value = []
    appsLoaded.value = false
    appsFailed.value = false
    appsAnswered.value = false
    appsSeq++
    configInflight = null
    configSuccessAt = null
    configFailureAt = null
    configFailed.value = false
    onboard.value = null
    hasApplications.value = null
    ownerOverrides.clear()
    ownerBusy.value = null
    // Memory only: the stored conversion stays for when this user signs in again.
    pendingConvert.value = null
    pendingUnreadable.value = false
    pendingOwner = null
    convertBusy.value = false
    payoutBusy.value = null
    // Memory only: the stored submission stays for when this user signs in again.
    pendingPayout.value = null
    payoutOwner = null
    groupModelRates.value = null
    groupRatesInflight = null
  }

  return { accounts, loaded, failed, listingUnsure, beginListingWrite, endListingWrite, showExact, marketWritten, notifyMarketWritten, fetchApplications, noteApplication, noteApplicationsChanged, applicationsSeq, appsReadSeq, appsFailedSeq, applications, appsLoaded, appsFailed, appsAnswered, hasAny, onboard, configFailed, hasApplications, showEntry, ownerBusy, pendingConvert, convertBusy, pendingUnreadable, loadPendingConvert, pendingOwnerId, syncPendingConvert, beginConvert, settleConvert, clearUnreadableConvert, settledSeq, payoutSeq, notePayoutWritten, payoutBusy, pendingPayout, loadPendingPayout, syncPendingPayout, beginPayout, recordPendingPayout, settlePendingPayout, listingChanged, notifyListingChanged, groupModelRates, loadGroupModelRates, convertCheckSeq, noteConvertUnknown, load, reload, ensureLoaded, loadConfig, ensureConfig, session, applyOwnerState, reset }
})
