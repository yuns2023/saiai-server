import { reactive, ref } from 'vue'
import type { AccountUsageInfo } from '@/types'

/**
 * Per-account cache + in-flight dedupe for the accounts page usage cells.
 *
 * The table is virtualized and shows a skeleton while the list reloads, so a
 * cell is unmounted and remounted many times (refresh, scroll, row height
 * measurement). Without a cache every mount re-requested /usage: one page
 * refresh produced 2–5 requests per visible account and tripped the edge
 * per-IP rate limit. A remount now reuses the last result unless the user
 * refreshed since it was fetched.
 */
interface CacheEntry {
  data: AccountUsageInfo
  // manualRefreshToken of the page when this result was requested.
  refreshToken: number
  // Account shape the result belongs to (platform/type/snapshot); a change
  // means the cached result describes a different account state.
  versionKey: string
  fetchedAt: number
}

// A remounted cell (scrolled back into view) refetches after this long.
export const ACCOUNT_USAGE_CACHE_TTL_MS = 60_000

const cache = new Map<number, CacheEntry>()
const inflight = new Map<string, Promise<AccountUsageInfo>>()
// Bumped by clearAccountUsageCache(); requests started before a clear must not
// write into (or delete from) the new generation's maps.
let generation = 0
const generationRef = ref(0)
// Platform-wide generation for Antigravity quota entries, independent of mounted cells.
// Bumped whenever Antigravity platform is disabled so unmounted/in-flight requests
// can never repopulate the shared cache after switch-off -> switch-on.
let antigravityCacheGen = 0
export const antigravityCacheGenRef = ref(0)
const isAntigravityVersionKey = (versionKey: string) => versionKey.startsWith('antigravity:')
// Per-account epoch bumped by invalidateAccountUsage(); requests started in an
// older epoch (before an edit) must not be cached or shared.
const accountEpochs = new Map<number, number>()
const accountEpochsRef = reactive<Record<number, number>>({})
const epochOf = (accountId: number) => accountEpochs.get(accountId) ?? 0
// Disabled/error accounts the user queried on this visit; they follow page
// refreshes even after their cell was unmounted and remounted.
const manuallyQueriedAccounts = new Set<number>()

/**
 * Identifies the page visit (generation) and the account's edit epoch; pass it
 * back to markAccountUsageQueried.
 */
export function accountUsageEpoch(accountId: number): string {
  return `${generation}:${epochOf(accountId)}`
}

/** Reactive counterpart of `accountUsageEpoch` for Vue watchers/computeds. */
export function getAccountUsageEpochReactive(accountId: number): string {
  return `${generationRef.value}:${accountEpochsRef[accountId] ?? 0}`
}

/**
 * Remember a successful manual query. `epoch` is accountUsageEpoch() taken
 * when the request started: a request that outlived an edit or the page visit
 * does not set the mark.
 */
export function markAccountUsageQueried(accountId: number, epoch = accountUsageEpoch(accountId)): void {
  if (epoch !== accountUsageEpoch(accountId)) return
  manuallyQueriedAccounts.add(accountId)
}

export function wasAccountUsageQueried(accountId: number): boolean {
  return manuallyQueriedAccounts.has(accountId)
}

export function getCachedAccountUsage(
  accountId: number,
  refreshToken: number,
  versionKey: string
): AccountUsageInfo | null {
  const entry = cache.get(accountId)
  if (!entry || entry.refreshToken !== refreshToken || entry.versionKey !== versionKey) return null
  if (Date.now() - entry.fetchedAt > ACCOUNT_USAGE_CACHE_TTL_MS) return null
  return entry.data
}

/**
 * Fetches usage once per (account, source) at a time; concurrent callers share
 * the same request. The result becomes the account's cached value.
 */
export function fetchAccountUsageShared(
  accountId: number,
  source: 'passive' | 'active' | undefined,
  refreshToken: number,
  versionKey: string,
  fetcher: () => Promise<AccountUsageInfo>
): Promise<AccountUsageInfo> {
  const isAntigravity = isAntigravityVersionKey(versionKey)
  const epoch = epochOf(accountId)
  const agGen = isAntigravity ? antigravityCacheGen : 0
  const key = `${accountId}:${source ?? 'default'}:${refreshToken}:${versionKey}:${epoch}:${agGen}`
  const pending = inflight.get(key)
  if (pending) return pending

  const startedIn = generation
  const request = fetcher()
    .then((data) => {
      if (
        startedIn === generation &&
        epoch === epochOf(accountId) &&
        (!isAntigravity || agGen === antigravityCacheGen)
      ) {
        cache.set(accountId, { data, refreshToken, versionKey, fetchedAt: Date.now() })
      }
      return data
    })
    .finally(() => {
      if (startedIn === generation && inflight.get(key) === request) inflight.delete(key)
    })
  inflight.set(key, request)
  return request
}

/** Drop all Antigravity cached/in-flight usage results regardless of mounted cells. */
export function invalidateAllAntigravityUsage(): void {
  antigravityCacheGen += 1
  antigravityCacheGenRef.value = antigravityCacheGen
  for (const [accountId, entry] of [...cache.entries()]) {
    if (isAntigravityVersionKey(entry.versionKey)) {
      cache.delete(accountId)
      manuallyQueriedAccounts.delete(accountId)
      const nextEpoch = epochOf(accountId) + 1
      accountEpochs.set(accountId, nextEpoch)
      accountEpochsRef[accountId] = nextEpoch
    }
  }
  for (const key of [...inflight.keys()]) {
    if (key.includes(':antigravity:')) {
      inflight.delete(key)
    }
  }
}

/** Drop one account's cached result (after it was edited or re-authorized). */
export function invalidateAccountUsage(accountId: number): void {
  const nextEpoch = epochOf(accountId) + 1
  accountEpochs.set(accountId, nextEpoch)
  accountEpochsRef[accountId] = nextEpoch
  cache.delete(accountId)
  // The edited account (maybe now disabled/error) needs a new explicit query.
  manuallyQueriedAccounts.delete(accountId)
}

export function clearAccountUsageCache(): void {
  generation += 1
  generationRef.value = generation
  antigravityCacheGen += 1
  antigravityCacheGenRef.value = antigravityCacheGen
  cache.clear()
  inflight.clear()
  // Requests from before the clear are already ignored via generation.
  accountEpochs.clear()
  for (const key of Object.keys(accountEpochsRef)) {
    delete accountEpochsRef[Number(key)]
  }
  manuallyQueriedAccounts.clear()
}
