<template>
  <div v-if="showUsageWindows">
    <!-- Disabled / error accounts: don't query automatically, offer a manual query -->
    <div v-if="usageDeferred" class="flex items-center gap-1.5 text-xs text-gray-400 dark:text-dark-500" data-testid="usage-deferred">
      <span>-</span>
      <button
        type="button"
        class="rounded-sm px-1.5 py-0.5 text-[9px] font-medium text-blue-600 hover:bg-blue-50 dark:text-blue-400 dark:hover:bg-blue-900/30"
        :title="t('admin.accounts.usageWindow.deferredHint')"
        @click="queryDeferredUsage"
      >
        {{ t('admin.accounts.usageWindow.activeQuery') }}
      </button>
    </div>

    <!-- Anthropic OAuth and Setup Token accounts: fetch real usage data -->
    <template
      v-else-if="
        account.platform === 'anthropic' &&
        (account.type === 'oauth' || account.type === 'setup-token')
      "
    >
      <!-- Loading state -->
      <div v-if="loading" class="space-y-1.5">
        <!-- OAuth: 3 rows, Setup Token: 1 row -->
        <div class="flex items-center gap-1">
          <div class="h-3 w-[32px] animate-pulse rounded-sm bg-gray-200 dark:bg-gray-700"></div>
          <div class="h-1.5 w-8 animate-pulse rounded-full bg-gray-200 dark:bg-gray-700"></div>
          <div class="h-3 w-[32px] animate-pulse rounded-sm bg-gray-200 dark:bg-gray-700"></div>
        </div>
        <template v-if="account.type === 'oauth'">
          <div class="flex items-center gap-1">
            <div class="h-3 w-[32px] animate-pulse rounded-sm bg-gray-200 dark:bg-gray-700"></div>
            <div class="h-1.5 w-8 animate-pulse rounded-full bg-gray-200 dark:bg-gray-700"></div>
            <div class="h-3 w-[32px] animate-pulse rounded-sm bg-gray-200 dark:bg-gray-700"></div>
          </div>
          <div class="flex items-center gap-1">
            <div class="h-3 w-[32px] animate-pulse rounded-sm bg-gray-200 dark:bg-gray-700"></div>
            <div class="h-1.5 w-8 animate-pulse rounded-full bg-gray-200 dark:bg-gray-700"></div>
            <div class="h-3 w-[32px] animate-pulse rounded-sm bg-gray-200 dark:bg-gray-700"></div>
          </div>
        </template>
      </div>

      <!-- Error state -->
      <div v-else-if="error" class="text-xs text-red-500">
        {{ error }}
      </div>

      <!-- Usage data -->
      <div v-else-if="usageInfo" class="space-y-1">
        <!-- API error (degraded response) -->
        <div v-if="usageInfo.error" class="text-xs text-amber-600 dark:text-amber-400 truncate max-w-[200px]" :title="usageInfo.error">
          {{ usageInfo.error }}
        </div>
        <!-- 5h Window -->
        <UsageProgressBar
          v-if="usageInfo.five_hour"
          label="5h"
          :utilization="usageInfo.five_hour.utilization"
          :resets-at="usageInfo.five_hour.resets_at"
          :window-stats="usageInfo.five_hour.window_stats"
          :standard-cost="usageInfo.five_hour.standard_cost_usd"
          :estimated-capacity="usageInfo.five_hour.estimated_capacity_usd"
          :estimate-sampled-at="usageInfo.five_hour.estimate_sampled_at"
          color="indigo"
        />

        <!-- 7d Window (OAuth only) -->
        <UsageProgressBar
          v-if="usageInfo.seven_day"
          label="7d"
          :utilization="usageInfo.seven_day.utilization"
          :resets-at="usageInfo.seven_day.resets_at"
          :window-stats="usageInfo.seven_day.window_stats"
          :standard-cost="usageInfo.seven_day.standard_cost_usd"
          :estimated-capacity="usageInfo.seven_day.estimated_capacity_usd"
          :estimate-sampled-at="usageInfo.seven_day.estimate_sampled_at"
          :window-restart="usageInfo.seven_day.window_restart"
          color="emerald"
        />

        <!-- 7d Sonnet Window (OAuth only) -->
        <UsageProgressBar
          v-if="usageInfo.seven_day_sonnet"
          label="7d S"
          :utilization="usageInfo.seven_day_sonnet.utilization"
          :resets-at="usageInfo.seven_day_sonnet.resets_at"
          color="purple"
        />

        <!-- 7d Fable Window -->
        <UsageProgressBar
          v-if="usageInfo.seven_day_fable"
          label="7d F"
          :utilization="usageInfo.seven_day_fable.utilization"
          :resets-at="usageInfo.seven_day_fable.resets_at"
          :tooltip="t('admin.accounts.usageWindow.fableWeekly')"
          color="amber"
        />

        <!-- Passive sampling label + active query button -->
        <div class="flex items-center gap-1.5 mt-0.5">
          <span
            v-if="usageInfo.source === 'passive'"
            class="text-[9px] text-gray-400 dark:text-gray-500 italic"
          >
            {{ t('admin.accounts.usageWindow.passiveSampled') }}
          </span>
          <button
            type="button"
            class="inline-flex items-center gap-0.5 rounded-sm px-1.5 py-0.5 text-[9px] font-medium text-blue-600 hover:bg-blue-50 dark:text-blue-400 dark:hover:bg-blue-900/30 transition-colors"
            :disabled="activeQueryLoading"
            @click="loadActiveUsage"
          >
            <svg
              class="h-2.5 w-2.5"
              :class="{ 'animate-spin': activeQueryLoading }"
              fill="none"
              stroke="currentColor"
              viewBox="0 0 24 24"
            >
              <path
                stroke-linecap="round"
                stroke-linejoin="round"
                stroke-width="2"
                d="M4 4v5h.582m15.356 2A8.001 8.001 0 004.582 9m0 0H9m11 11v-5h-.581m0 0a8.003 8.003 0 01-15.357-2m15.357 2H15"
              />
            </svg>
            {{ t('admin.accounts.usageWindow.activeQuery') }}
          </button>
        </div>
      </div>

      <!-- No data yet -->
      <div v-else class="text-xs text-gray-400">-</div>
    </template>

    <!-- OpenAI OAuth accounts: single source from /usage API -->
    <template v-else-if="account.platform === 'openai' && account.type === 'oauth'">
      <div v-if="hasOpenAIUsageFallback" class="space-y-1">
        <UsageProgressBar
          v-if="usageInfo?.five_hour"
          label="5h"
          :utilization="usageInfo.five_hour.utilization"
          :resets-at="usageInfo.five_hour.resets_at"
          :window-stats="usageInfo.five_hour.window_stats"
          :stats-rolling="usageInfo.five_hour.window_stats_rolling"
          :standard-cost="usageInfo.five_hour.standard_cost_usd"
          :estimated-capacity="usageInfo.five_hour.estimated_capacity_usd"
          :estimate-sampled-at="usageInfo.five_hour.estimate_sampled_at"
          :show-now-when-idle="true"
          color="indigo"
        />
        <UsageProgressBar
          v-if="usageInfo?.seven_day"
          label="7d"
          :utilization="usageInfo.seven_day.utilization"
          :resets-at="usageInfo.seven_day.resets_at"
          :window-stats="usageInfo.seven_day.window_stats"
          :stats-rolling="usageInfo.seven_day.window_stats_rolling"
          :standard-cost="usageInfo.seven_day.standard_cost_usd"
          :estimated-capacity="usageInfo.seven_day.estimated_capacity_usd"
          :estimate-sampled-at="usageInfo.seven_day.estimate_sampled_at"
          :window-restart="usageInfo.seven_day.window_restart"
          :show-now-when-idle="true"
          color="emerald"
        />
      </div>
      <div v-else-if="loading" class="space-y-1.5">
        <div class="flex items-center gap-1">
          <div class="h-3 w-[32px] animate-pulse rounded-sm bg-gray-200 dark:bg-gray-700"></div>
          <div class="h-1.5 w-8 animate-pulse rounded-full bg-gray-200 dark:bg-gray-700"></div>
          <div class="h-3 w-[32px] animate-pulse rounded-sm bg-gray-200 dark:bg-gray-700"></div>
        </div>
        <div class="flex items-center gap-1">
          <div class="h-3 w-[32px] animate-pulse rounded-sm bg-gray-200 dark:bg-gray-700"></div>
          <div class="h-1.5 w-8 animate-pulse rounded-full bg-gray-200 dark:bg-gray-700"></div>
          <div class="h-3 w-[32px] animate-pulse rounded-sm bg-gray-200 dark:bg-gray-700"></div>
        </div>
      </div>
      <div v-else class="text-xs text-gray-400">-</div>
    </template>

    <!-- Other accounts: no usage window -->
    <template v-else>
      <div class="text-xs text-gray-400">-</div>
    </template>
  </div>

  <!-- Non-OAuth/Setup-Token accounts -->
  <div v-else>
    <!-- Key/Bedrock accounts: show today stats + optional quota bars -->
    <div class="space-y-1">
      <!-- Today stats row (requests, tokens, cost, user_cost) -->
      <div
        v-if="todayStats"
        class="mb-0.5 flex items-center"
      >
        <div class="flex items-center gap-1.5 text-[9px] text-gray-500 dark:text-gray-400">
          <span class="rounded-sm bg-gray-100 px-1.5 py-0.5 dark:bg-gray-800">
            {{ formatKeyRequests }} req
          </span>
          <span class="rounded-sm bg-gray-100 px-1.5 py-0.5 dark:bg-gray-800">
            {{ formatKeyTokens }}
          </span>
          <span class="rounded-sm bg-gray-100 px-1.5 py-0.5 dark:bg-gray-800" :title="t('usage.accountBilled')">
            A ${{ formatKeyCost }}
          </span>
          <span
            v-if="todayStats.user_cost != null"
            class="rounded-sm bg-gray-100 px-1.5 py-0.5 dark:bg-gray-800"
            data-testid="today-revenue"
          >
            <RevenueAmount label="U " :parts="todayStats" :billed-cost="todayStats.user_cost" />
          </span>
        </div>
      </div>
      <!-- Loading skeleton for today stats -->
      <div
        v-else-if="todayStatsLoading"
        class="mb-0.5 flex items-center gap-1"
      >
        <div class="h-3 w-10 animate-pulse rounded-sm bg-gray-200 dark:bg-gray-700"></div>
        <div class="h-3 w-8 animate-pulse rounded-sm bg-gray-200 dark:bg-gray-700"></div>
        <div class="h-3 w-12 animate-pulse rounded-sm bg-gray-200 dark:bg-gray-700"></div>
      </div>

      <!-- API Key accounts with quota limits: show progress bars -->
      <UsageProgressBar
        v-if="quotaDailyBar"
        label="1d"
        :utilization="quotaDailyBar.utilization"
        :resets-at="quotaDailyBar.resetsAt"
        color="indigo"
      />
      <UsageProgressBar
        v-if="quotaWeeklyBar"
        label="7d"
        :utilization="quotaWeeklyBar.utilization"
        :resets-at="quotaWeeklyBar.resetsAt"
        color="emerald"
      />
      <UsageProgressBar
        v-if="quotaTotalBar"
        label="total"
        :utilization="quotaTotalBar.utilization"
        color="purple"
      />

      <!-- No data at all -->
      <div v-if="!todayStats && !todayStatsLoading && !hasApiKeyQuota" class="text-xs text-gray-400">-</div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { ref, computed, onMounted, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { adminAPI } from '@/api/admin'
import type { Account, AccountUsageInfo, WindowStats } from '@/types'
import { buildOpenAIUsageRefreshKey } from '@/utils/accountUsageRefresh'
import {
  accountUsageEpoch,
  fetchAccountUsageShared,
  getCachedAccountUsage,
  markAccountUsageQueried,
  wasAccountUsageQueried
} from '@/utils/accountUsageCache'
import { formatCompactNumber } from '@/utils/format'
import UsageProgressBar from './UsageProgressBar.vue'
import RevenueAmount from '@/components/common/RevenueAmount.vue'

const props = withDefaults(
  defineProps<{
    account: Account
    todayStats?: WindowStats | null
    todayStatsLoading?: boolean
    manualRefreshToken?: number
  }>(),
  {
    todayStats: null,
    todayStatsLoading: false,
    manualRefreshToken: 0
  }
)

const { t } = useI18n()

const loading = ref(false)
const activeQueryLoading = ref(false)
const error = ref<string | null>(null)
const usageInfo = ref<AccountUsageInfo | null>(null)

// Show usage windows for OAuth and Setup Token accounts
const showUsageWindows = computed(() => {
  return props.account.type === 'oauth' || props.account.type === 'setup-token'
})

const shouldFetchUsage = computed(() => {
  if (props.account.platform === 'anthropic') {
    return props.account.type === 'oauth' || props.account.type === 'setup-token'
  }
  if (props.account.platform === 'openai') {
    return props.account.type === 'oauth'
  }
  return false
})

const hasOpenAIUsageFallback = computed(() => {
  if (props.account.platform !== 'openai' || props.account.type !== 'oauth') return false
  return !!usageInfo.value?.five_hour || !!usageInfo.value?.seven_day
})

const openAIUsageRefreshKey = computed(() => buildOpenAIUsageRefreshKey(props.account))

// Cached results are only reused for the same account shape.
const usageVersionKey = computed(
  () => `${props.account.platform}:${props.account.type}:${openAIUsageRefreshKey.value}`
)

// The user explicitly queried this cell (deferred 查询 or the active query
// button); a skipped account then follows page refreshes like the others.
const manuallyQueried = ref(false)

// Bumped whenever the cell's account state changes; a response to an older
// request is dropped instead of overwriting the current state.
let requestSeq = 0

// Disabled and error accounts are not queried automatically (their windows are
// not in use and an error account often cannot be queried anyway).
const autoLoadAllowed = computed(() => {
  return props.account.status !== 'inactive' && props.account.status !== 'error'
})

const shouldAutoLoadUsageOnMount = computed(() => {
  return shouldFetchUsage.value && autoLoadAllowed.value
})

// Shown instead of the windows until the user queries a skipped account.
const usageDeferred = computed(() => {
  return shouldFetchUsage.value && !autoLoadAllowed.value && !usageInfo.value && !loading.value && !error.value
})

const isAnthropicOAuthOrSetupToken = computed(() => {
  return props.account.platform === 'anthropic' && (props.account.type === 'oauth' || props.account.type === 'setup-token')
})

const requestUsage = (source?: 'passive' | 'active') => {
  const accountId = props.account.id
  return fetchAccountUsageShared(accountId, source, props.manualRefreshToken, usageVersionKey.value, () =>
    source ? adminAPI.accounts.getUsage(accountId, source) : adminAPI.accounts.getUsage(accountId)
  )
}

const loadUsage = async (source?: 'passive' | 'active', options: { force?: boolean } = {}) => {
  if (!shouldFetchUsage.value) return

  if (!options.force) {
    const cached = getCachedAccountUsage(props.account.id, props.manualRefreshToken, usageVersionKey.value)
    if (cached) {
      usageInfo.value = cached
      error.value = null
      return
    }
  }

  // Keep showing the previous result while refreshing; only the first load
  // shows the skeleton.
  const seq = ++requestSeq
  const epoch = accountUsageEpoch(props.account.id)
  loading.value = !usageInfo.value
  error.value = null

  try {
    const data = await requestUsage(source)
    if (seq === requestSeq) {
      usageInfo.value = data
      // Remembered only after a successful query, so a failing skipped account
      // is not re-requested on every remount.
      if (manuallyQueried.value) markAccountUsageQueried(props.account.id, epoch)
    }
  } catch (e: any) {
    // A failed refresh keeps the previous result on screen.
    if (seq === requestSeq && !usageInfo.value) error.value = t('common.error')
    console.error('Failed to load usage:', e)
  } finally {
    if (seq === requestSeq) loading.value = false
  }
}

const queryDeferredUsage = () => {
  manuallyQueried.value = true
  return loadUsage(autoSource.value, { force: true })
}

const loadActiveUsage = async () => {
  manuallyQueried.value = true
  activeQueryLoading.value = true
  const seq = ++requestSeq
  const epoch = accountUsageEpoch(props.account.id)
  try {
    const data = await requestUsage('active')
    if (seq === requestSeq) {
      usageInfo.value = data
      markAccountUsageQueried(props.account.id, epoch)
    }
  } catch (e: any) {
    console.error('Failed to load active usage:', e)
  } finally {
    activeQueryLoading.value = false
  }
}

// ===== API Key quota progress bars =====

interface QuotaBarInfo {
  utilization: number
  resetsAt: string | null
}

const makeQuotaBar = (
  used: number,
  limit: number,
  startKey?: string
): QuotaBarInfo => {
  const utilization = limit > 0 ? (used / limit) * 100 : 0
  let resetsAt: string | null = null
  if (startKey) {
    const extra = props.account.extra as Record<string, unknown> | undefined
    const isDaily = startKey.includes('daily')
    const mode = isDaily
      ? (extra?.quota_daily_reset_mode as string) || 'rolling'
      : (extra?.quota_weekly_reset_mode as string) || 'rolling'

    if (mode === 'fixed') {
      // Use pre-computed next reset time for fixed mode
      const resetAtKey = isDaily ? 'quota_daily_reset_at' : 'quota_weekly_reset_at'
      resetsAt = (extra?.[resetAtKey] as string) || null
    } else {
      // Rolling mode: compute from start + period
      const startStr = extra?.[startKey] as string | undefined
      if (startStr) {
        const startDate = new Date(startStr)
        const periodMs = isDaily ? 24 * 60 * 60 * 1000 : 7 * 24 * 60 * 60 * 1000
        resetsAt = new Date(startDate.getTime() + periodMs).toISOString()
      }
    }
  }
  return { utilization, resetsAt }
}

const hasApiKeyQuota = computed(() => {
  if (props.account.type !== 'apikey' && props.account.type !== 'bedrock') return false
  return (
    (props.account.quota_daily_limit ?? 0) > 0 ||
    (props.account.quota_weekly_limit ?? 0) > 0 ||
    (props.account.quota_limit ?? 0) > 0
  )
})

const quotaDailyBar = computed((): QuotaBarInfo | null => {
  const limit = props.account.quota_daily_limit ?? 0
  if (limit <= 0) return null
  return makeQuotaBar(props.account.quota_daily_used ?? 0, limit, 'quota_daily_start')
})

const quotaWeeklyBar = computed((): QuotaBarInfo | null => {
  const limit = props.account.quota_weekly_limit ?? 0
  if (limit <= 0) return null
  return makeQuotaBar(props.account.quota_weekly_used ?? 0, limit, 'quota_weekly_start')
})

const quotaTotalBar = computed((): QuotaBarInfo | null => {
  const limit = props.account.quota_limit ?? 0
  if (limit <= 0) return null
  return makeQuotaBar(props.account.quota_used ?? 0, limit)
})

// ===== Key account today stats formatters =====

const formatKeyRequests = computed(() => {
  if (!props.todayStats) return ''
  return formatCompactNumber(props.todayStats.requests, { allowBillions: false })
})

const formatKeyTokens = computed(() => {
  if (!props.todayStats) return ''
  return formatCompactNumber(props.todayStats.tokens)
})

const formatKeyCost = computed(() => {
  if (!props.todayStats) return '0.00'
  return props.todayStats.cost.toFixed(2)
})


const autoSource = computed<'passive' | undefined>(() => {
  return isAnthropicOAuthOrSetupToken.value ? 'passive' : undefined
})

onMounted(() => {
  if (shouldFetchUsage.value && !autoLoadAllowed.value) {
    // A skipped account the user already queried on this visit is loaded like
    // any other when its row is remounted (scroll, list reload, page refresh).
    if (!wasAccountUsageQueried(props.account.id)) return
    manuallyQueried.value = true
    loadUsage(autoSource.value)
    return
  }
  if (!shouldAutoLoadUsageOnMount.value) return
  loadUsage(autoSource.value)
})

watch(openAIUsageRefreshKey, (nextKey, prevKey) => {
  if (!prevKey || nextKey === prevKey) return
  if (props.account.platform !== 'openai' || props.account.type !== 'oauth') return

  if (!autoLoadAllowed.value) return
  loadUsage(undefined, { force: true }).catch((e) => {
    console.error('Failed to refresh OpenAI usage:', e)
  })
})

watch(
  () => props.manualRefreshToken,
  (nextToken, prevToken) => {
    if (nextToken === prevToken) return
    if (!shouldFetchUsage.value) return
    // A skipped account stays skipped on page refresh unless it was queried.
    if (!autoLoadAllowed.value && !manuallyQueried.value) return

    loadUsage(autoSource.value, { force: true }).catch((e) => {
      console.error('Failed to refresh usage after manual refresh:', e)
    })
  }
)

// Status changed by an edit or auto refresh: an account that became active is
// queried; one that became disabled/error goes back to the deferred state.
watch(autoLoadAllowed, (allowed) => {
  if (!shouldFetchUsage.value) return
  if (allowed) {
    loadUsage(autoSource.value).catch((e) => {
      console.error('Failed to load usage after status change:', e)
    })
  } else if (!manuallyQueried.value) {
    requestSeq += 1
    usageInfo.value = null
    error.value = null
    loading.value = false
  }
})

// Platform/type changed: the old result describes another account shape.
watch(
  () => `${props.account.platform}:${props.account.type}`,
  () => {
    requestSeq += 1
    usageInfo.value = null
    error.value = null
    loading.value = false
    manuallyQueried.value = false
    if (!shouldAutoLoadUsageOnMount.value) return
    loadUsage(autoSource.value).catch((e) => {
      console.error('Failed to load usage after account type change:', e)
    })
  }
)
</script>
