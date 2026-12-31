<template>
  <div v-if="showUsageWindows">
    <!-- Disabled / error accounts with no retained snapshot yet: offer a manual query -->
    <div v-if="usageDeferred" class="flex items-center gap-1.5 text-xs text-gray-400 dark:text-dark-500" data-testid="usage-deferred">
      <span>-</span>
      <button
        type="button"
        class="rounded-sm px-1.5 py-0.5 text-[9px] font-medium text-blue-600 hover:bg-blue-50 dark:text-blue-400 dark:hover:bg-blue-900/30"
        :title="t('admin.accounts.usageWindow.deferredHint')"
        :disabled="activeQueryLoading"
        @click="queryDeferredUsage"
      >
        {{ t('admin.accounts.usageWindow.activeQuery') }}
      </button>
    </div>

    <!-- Anthropic OAuth and Setup Token accounts: passive snapshot on mount, active on click -->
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

      <!-- Error state (only when no snapshot to retain) -->
      <div v-else-if="error && !hasAnthropicUsageWindows" class="text-xs text-red-500">
        {{ error }}
      </div>

      <!-- Usage data -->
      <div v-else-if="usageInfo" class="space-y-1">
        <!-- Manual active query error (preserves previous snapshot) -->
        <div
          v-if="activeError"
          class="max-w-[200px] truncate text-xs text-red-500"
          data-testid="usage-active-error"
          :title="activeError"
        >
          {{ activeError }}
        </div>
        <!-- API error (degraded response) -->
        <div
          v-if="usageInfo.error"
          class="max-w-[200px] truncate text-xs text-amber-600 dark:text-amber-400"
          :title="usageInfo.error"
        >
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
        <div class="mt-0.5 flex items-center gap-1.5">
          <span
            v-if="usageInfo.source === 'passive'"
            class="text-[9px] italic text-gray-400 dark:text-gray-500"
          >
            {{ t('admin.accounts.usageWindow.passiveSampled') }}
          </span>
          <button
            type="button"
            class="inline-flex items-center gap-0.5 rounded-sm px-1.5 py-0.5 text-[9px] font-medium text-blue-600 transition-colors hover:bg-blue-50 dark:text-blue-400 dark:hover:bg-blue-900/30"
            :disabled="activeQueryLoading"
            data-testid="usage-active-query"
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

    <!-- OpenAI OAuth accounts: active loads /usage; error/inactive loads passive snapshot only -->
    <template v-else-if="account.platform === 'openai' && account.type === 'oauth'">
      <div v-if="hasOpenAIUsageFallback" class="space-y-1">
        <div
          v-if="activeError"
          class="max-w-[200px] truncate text-xs text-red-500"
          data-testid="usage-active-error"
          :title="activeError"
        >
          {{ activeError }}
        </div>
        <div
          v-if="usageInfo?.error"
          class="max-w-[200px] truncate text-xs text-amber-600 dark:text-amber-400"
          :title="usageInfo.error"
        >
          {{ usageInfo.error }}
        </div>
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
        <!-- For error/inactive or passive OpenAI snapshots, show passive hint + manual active query -->
        <div v-if="!autoLoadAllowed || usageInfo?.source === 'passive'" class="mt-0.5 flex items-center gap-1.5">
          <span
            v-if="usageInfo?.source === 'passive'"
            class="text-[9px] italic text-gray-400 dark:text-gray-500"
          >
            {{ t('admin.accounts.usageWindow.passiveSampled') }}
          </span>
          <button
            type="button"
            class="inline-flex items-center gap-0.5 rounded-sm px-1.5 py-0.5 text-[9px] font-medium text-blue-600 transition-colors hover:bg-blue-50 dark:text-blue-400 dark:hover:bg-blue-900/30"
            :disabled="activeQueryLoading"
            data-testid="usage-active-query"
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
      <div v-else-if="error" class="text-xs text-red-500">{{ error }}</div>
      <div v-else class="text-xs text-gray-400">-</div>
    </template>

    <!-- Antigravity OAuth accounts: passive snapshot from DB on mount; active Google query on click ONLY -->
    <template v-else-if="isAntigravityOAuth">
      <div v-if="!isManageableAntigravity" class="text-xs text-gray-400" data-testid="antigravity-usage-readonly">-</div>
      <div v-else class="space-y-1" data-testid="antigravity-usage-cell">
        <!-- Loading skeleton only on initial load without existing snapshot -->
        <div
          v-if="agLoading && !hasAntigravityGroups"
          class="flex items-center gap-1"
          role="status"
        >
          <div class="h-3 w-[32px] animate-pulse rounded-sm bg-gray-200 dark:bg-gray-700"></div>
          <div class="h-1.5 w-8 animate-pulse rounded-full bg-gray-200 dark:bg-gray-700"></div>
          <div class="h-3 w-[32px] animate-pulse rounded-sm bg-gray-200 dark:bg-gray-700"></div>
        </div>

        <template v-else>
          <!-- Error from manual active query (preserves previous snapshot below) -->
          <div
            v-if="agError"
            class="max-w-[220px] truncate text-xs text-red-500"
            data-testid="antigravity-usage-error"
            :title="agError"
          >
            {{ agError }}
          </div>
          <!-- Degraded error code returned by backend -->
          <div
            v-if="agUsageInfo?.error"
            class="max-w-[220px] truncate text-xs text-amber-600 dark:text-amber-400"
            data-testid="antigravity-usage-degraded"
            :title="localizeAntigravityQuotaError(agUsageInfo.error)"
          >
            {{ localizeAntigravityQuotaError(agUsageInfo.error) }}
          </div>

          <!-- Unified compact UsageProgressBar rows when snapshot has groups -->
          <div v-if="hasAntigravityGroups" class="space-y-1" data-testid="antigravity-usage-data">
            <template
              v-for="(group, gIdx) in agUsageInfo?.antigravity?.groups ?? []"
              :key="`${group.display_name}-${gIdx}`"
            >
              <div
                v-for="bucket in group.buckets"
                :key="bucket.bucket_id"
                :data-testid="`antigravity-bucket-${bucket.bucket_id}`"
              >
                <UsageProgressBar
                  v-if="isFiniteNumber(bucket.utilization)"
                  :label="formatAntigravityBucketLabel(group, bucket)"
                  :utilization="clampPercent(bucket.utilization)"
                  :resets-at="bucket.resets_at"
                  :color="getAntigravityBucketColor(bucket.window)"
                  :tooltip="formatAntigravityBucketTooltip(group, bucket)"
                />
                <div
                  v-else
                  class="flex items-center gap-1"
                  :title="formatAntigravityBucketTooltip(group, bucket)"
                  data-testid="antigravity-bucket-unknown"
                >
                  <span
                    :class="[
                      'min-w-[32px] shrink-0 whitespace-nowrap rounded-sm px-1 text-center text-[10px] font-medium',
                      antigravityLabelClass(getAntigravityBucketColor(bucket.window))
                    ]"
                  >
                    {{ formatAntigravityBucketLabel(group, bucket) }}
                  </span>
                  <span class="text-[10px] text-gray-400 dark:text-gray-500">—</span>
                </div>
              </div>
            </template>
          </div>

          <!-- Compact footer when snapshot exists: passive hint + refresh button -->
          <div v-if="hasAntigravityGroups" class="mt-0.5 flex items-center gap-1.5">
            <span
              v-if="agUsageInfo?.source === 'passive'"
              class="text-[9px] italic text-gray-400 dark:text-gray-500"
              data-testid="antigravity-passive-hint"
            >
              {{ t('admin.accounts.usageWindow.passiveSampled') }}
            </span>
            <button
              type="button"
              class="inline-flex items-center gap-0.5 rounded-sm px-1.5 py-0.5 text-[9px] font-medium text-blue-600 transition-colors hover:bg-blue-50 disabled:cursor-not-allowed disabled:opacity-50 dark:text-blue-400 dark:hover:bg-blue-900/30"
              data-testid="antigravity-query-quota"
              :disabled="agLoading"
              @click="queryAntigravityQuota"
            >
              <svg
                class="h-2.5 w-2.5"
                :class="{ 'animate-spin': agLoading }"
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
              {{ t('admin.accounts.antigravity.quota.refresh') }}
            </button>
          </div>

          <!-- Empty groups returned when there was no prior snapshot -->
          <div
            v-else-if="agUsageInfo?.antigravity && agUsageInfo.antigravity.groups.length === 0"
            class="flex items-center gap-1.5 text-xs text-gray-500 dark:text-gray-400"
            data-testid="antigravity-usage-empty"
          >
            <span>{{ t('admin.accounts.antigravity.quota.empty') }}</span>
            <button
              type="button"
              class="inline-flex items-center gap-0.5 rounded-sm px-1.5 py-0.5 text-[9px] font-medium text-blue-600 transition-colors hover:bg-blue-50 disabled:cursor-not-allowed disabled:opacity-50 dark:text-blue-400 dark:hover:bg-blue-900/30"
              data-testid="antigravity-query-quota"
              :disabled="agLoading"
              @click="queryAntigravityQuota"
            >
              <svg
                class="h-2.5 w-2.5"
                :class="{ 'animate-spin': agLoading }"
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
              {{ t('admin.accounts.antigravity.quota.refresh') }}
            </button>
          </div>

          <!-- No snapshot yet: compact "-" + Query button -->
          <div v-else class="flex items-center gap-1.5 text-xs text-gray-400 dark:text-dark-500" data-testid="antigravity-usage-missing">
            <span>-</span>
            <button
              type="button"
              class="inline-flex items-center gap-0.5 rounded-sm px-1.5 py-0.5 text-[9px] font-medium text-blue-600 transition-colors hover:bg-blue-50 disabled:cursor-not-allowed disabled:opacity-50 dark:text-blue-400 dark:hover:bg-blue-900/30"
              data-testid="antigravity-query-quota"
              :disabled="agLoading"
              @click="queryAntigravityQuota"
            >
              <svg
                class="h-2.5 w-2.5"
                :class="{ 'animate-spin': agLoading }"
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
        </template>
      </div>
    </template>

    <!-- Grok OAuth accounts: passive snapshot auto-loads from DB; active query hits xAI on click only -->
    <template v-else-if="isGrokOAuth">
      <div v-if="!isManageableGrok" class="text-xs text-gray-400" data-testid="grok-usage-readonly">-</div>
      <div v-else class="space-y-1" data-testid="grok-usage-cell">
        <div
          v-if="grokLoading && !hasGrokQuota"
          class="flex items-center gap-1"
          role="status"
        >
          <div class="h-3 w-[32px] animate-pulse rounded-sm bg-gray-200 dark:bg-gray-700"></div>
          <div class="h-1.5 w-8 animate-pulse rounded-full bg-gray-200 dark:bg-gray-700"></div>
          <div class="h-3 w-[32px] animate-pulse rounded-sm bg-gray-200 dark:bg-gray-700"></div>
        </div>

        <template v-else>
          <div
            v-if="grokError"
            class="max-w-[220px] truncate text-xs text-red-500"
            data-testid="grok-usage-error"
            :title="grokError"
          >
            {{ grokError }}
          </div>
          <div
            v-if="grokUsageInfo?.error"
            class="max-w-[220px] truncate text-xs text-amber-600 dark:text-amber-400"
            data-testid="grok-usage-degraded"
            :title="localizeGrokQuotaError(grokUsageInfo.error)"
          >
            {{ localizeGrokQuotaError(grokUsageInfo.error) }}
          </div>

          <div v-if="hasGrokQuota && grokUsageInfo?.grok" class="space-y-1" data-testid="grok-usage-data">
            <UsageProgressBar
              :label="formatGrokPeriodLabel(grokUsageInfo.grok)"
              :utilization="clampPercent(grokUsageInfo.grok.utilization)"
              :resets-at="grokUsageInfo.grok.resets_at"
              :window-stats="grokUsageInfo.grok.window_stats"
              :color="getGrokPeriodColor(grokUsageInfo.grok.period_type)"
              :tooltip="formatGrokQuotaTooltip(grokUsageInfo.grok)"
            />
          </div>

          <div v-if="hasGrokQuota" class="mt-0.5 flex items-center gap-1.5">
            <span
              v-if="grokUsageInfo?.source === 'passive'"
              class="text-[9px] italic text-gray-400 dark:text-gray-500"
              data-testid="grok-passive-hint"
            >
              {{ t('admin.accounts.usageWindow.passiveSampled') }}
            </span>
            <button
              type="button"
              class="inline-flex items-center gap-0.5 rounded-sm px-1.5 py-0.5 text-[9px] font-medium text-blue-600 transition-colors hover:bg-blue-50 disabled:cursor-not-allowed disabled:opacity-50 dark:text-blue-400 dark:hover:bg-blue-900/30"
              data-testid="grok-query-quota"
              :disabled="grokLoading"
              @click="queryGrokQuota"
            >
              <svg
                class="h-2.5 w-2.5"
                :class="{ 'animate-spin': grokLoading }"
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
              {{ t('admin.accounts.grok.quota.refresh') }}
            </button>
          </div>

          <div v-else class="flex items-center gap-1.5 text-xs text-gray-400 dark:text-dark-500" data-testid="grok-usage-missing">
            <span>-</span>
            <button
              type="button"
              class="inline-flex items-center gap-0.5 rounded-sm px-1.5 py-0.5 text-[9px] font-medium text-blue-600 transition-colors hover:bg-blue-50 disabled:cursor-not-allowed disabled:opacity-50 dark:text-blue-400 dark:hover:bg-blue-900/30"
              data-testid="grok-query-quota"
              :disabled="grokLoading"
              @click="queryGrokQuota"
            >
              <svg
                class="h-2.5 w-2.5"
                :class="{ 'animate-spin': grokLoading }"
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
        </template>
      </div>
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
import { extractErrorReason, localizeAntigravityError } from '@/api/admin/antigravity'
import { forceAntigravityPlatformDisabled } from '@/composables/useAntigravitySwitch'
import { forceGrokPlatformDisabled } from '@/composables/useGrokSwitch'
import type {
  Account,
  AccountUsageInfo,
  AntigravityQuotaBucket,
  AntigravityQuotaGroup,
  GrokQuotaInfo,
  WindowStats
} from '@/types'
import { buildOpenAIUsageRefreshKey } from '@/utils/accountUsageRefresh'
import {
  type AccountUsageCacheSource,
  accountUsageEpoch,
  antigravityCacheGenRef,
  fetchAccountUsageShared,
  getAccountUsageEpochReactive,
  getCachedAccountUsage,
  grokCacheGenRef,
  invalidateAccountUsage,
  markAccountUsageQueried,
  wasAccountUsageQueried
} from '@/utils/accountUsageCache'
import { isAntigravityAccountManageable, isGrokAccountManageable } from '@/utils/platforms'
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
const activeError = ref<string | null>(null)
const usageInfo = ref<AccountUsageInfo | null>(null)

// Antigravity state: passive snapshot auto-loads from DB; active query hits Google on click only.
const agLoading = ref(false)
const agUsageInfo = ref<AccountUsageInfo | null>(null)
const agError = ref<string | null>(null)
let agRequestSeq = 0
let agSelfInvalidatingEpoch: string | null = null

const isAntigravityOAuth = computed(
  () => props.account.platform === 'antigravity' && props.account.type === 'oauth'
)
const isManageableAntigravity = computed(() => isAntigravityAccountManageable(props.account))
const antigravityVersionKey = computed(() => {
  const tokenVersion = (props.account.credentials as Record<string, unknown> | undefined)?._token_version
  return `antigravity:${props.account.id}:${String(tokenVersion ?? '')}:${isManageableAntigravity.value ? 1 : 0}`
})

const hasAntigravityGroups = computed(
  () => Boolean(agUsageInfo.value?.antigravity && agUsageInfo.value.antigravity.groups.length > 0)
)

// Grok OAuth state: passive snapshot auto-loads from DB; active query hits xAI on click only.
const grokLoading = ref(false)
const grokUsageInfo = ref<AccountUsageInfo | null>(null)
const grokError = ref<string | null>(null)
let grokRequestSeq = 0
let grokSelfInvalidatingEpoch: string | null = null

const isGrokOAuth = computed(
  () => props.account.platform === 'grok' && props.account.type === 'oauth'
)
const isManageableGrok = computed(() => isGrokAccountManageable(props.account))
const grokVersionKey = computed(() => {
  const tokenVersion = (props.account.credentials as Record<string, unknown> | undefined)?._token_version
  return `grok:${props.account.id}:${String(tokenVersion ?? '')}:${isManageableGrok.value ? 1 : 0}`
})
const hasGrokQuota = computed(() => Boolean(grokUsageInfo.value?.grok))

const formatGrokPeriodLabel = (quota: GrokQuotaInfo): string => {
  const p = (quota.period_type || '').trim().toLowerCase()
  if (p === 'weekly') return '7d'
  if (p === 'monthly') return '30d'
  if (p === 'daily') return '1d'
  return 'Grok'
}

const getGrokPeriodColor = (periodType: string | undefined): 'indigo' | 'emerald' | 'purple' | 'amber' => {
  const p = (periodType || '').trim().toLowerCase()
  if (p === 'weekly') return 'emerald'
  if (p === 'monthly') return 'purple'
  if (p === 'daily') return 'indigo'
  return 'emerald'
}

const formatGrokQuotaTooltip = (quota: GrokQuotaInfo): string => {
  const parts: string[] = []
  if (quota.product_usage && quota.product_usage.length > 0) {
    for (const item of quota.product_usage) {
      if (item.product) {
        parts.push(`${item.product} ${Math.round(clampPercent(item.usage_percent))}%`)
      }
    }
  }
  if (quota.period_type) {
    parts.push(`(${quota.period_type})`)
  }
  return parts.join(' · ')
}

const localizeGrokQuotaError = (code: string): string => {
  const known = new Set([
    'grok_quota_account_auth_revoked',
    'grok_quota_rate_limited',
    'grok_quota_transient',
    'grok_quota_unavailable'
  ])
  if (known.has(code)) {
    return t(`admin.accounts.grok.quota.degradedErrors.${code}`)
  }
  return t('admin.accounts.grok.quota.degradedErrors.default')
}

const loadGrokPassiveUsage = async (options: { force?: boolean } = {}) => {
  if (!isManageableGrok.value) {
    grokUsageInfo.value = null
    grokError.value = null
    return
  }
  const accountId = props.account.id
  const versionKey = grokVersionKey.value
  const refreshToken = props.manualRefreshToken

  if (!options.force) {
    const cached = getCachedAccountUsage(accountId, refreshToken, versionKey, 'passive')
    if (cached) {
      grokUsageInfo.value = cached
      grokError.value = null
      return
    }
  }

  const seq = ++grokRequestSeq
  const epoch = accountUsageEpoch(accountId)
  const gkCacheGen = grokCacheGenRef.value
  const hadData = Boolean(grokUsageInfo.value?.grok)
  if (!hadData) {
    grokLoading.value = true
  }

  const isStale = () =>
    seq !== grokRequestSeq ||
    props.account.id !== accountId ||
    grokVersionKey.value !== versionKey ||
    accountUsageEpoch(accountId) !== epoch ||
    grokCacheGenRef.value !== gkCacheGen ||
    !isManageableGrok.value

  try {
    const data = await fetchAccountUsageShared(accountId, 'passive', refreshToken, versionKey, () =>
      adminAPI.accounts.getUsage(accountId, 'passive')
    )
    if (isStale()) return
    const prevHas = Boolean(grokUsageInfo.value?.grok)
    const nextHas = Boolean(data.grok)
    if (prevHas && !nextHas) {
      return
    }
    grokUsageInfo.value = data
    grokError.value = null
  } catch (err) {
    if (isStale()) return
    if (extractErrorReason(err) === 'PLATFORM_RETIRED') {
      invalidateAccountUsage(accountId)
      grokSelfInvalidatingEpoch = accountUsageEpoch(accountId)
      forceGrokPlatformDisabled()
    }
    if (!grokUsageInfo.value) {
      grokUsageInfo.value = {
        source: 'passive',
        updated_at: null,
        five_hour: null,
        seven_day: null,
        seven_day_sonnet: null
      }
    }
  } finally {
    if (
      seq === grokRequestSeq &&
      props.account.id === accountId &&
      grokVersionKey.value === versionKey
    ) {
      grokLoading.value = false
    }
  }
}

const queryGrokQuota = async () => {
  if (!isManageableGrok.value || grokLoading.value) return
  const seq = ++grokRequestSeq
  const accountId = props.account.id
  const versionKey = grokVersionKey.value
  const refreshToken = props.manualRefreshToken
  const epoch = accountUsageEpoch(accountId)
  const gkCacheGen = grokCacheGenRef.value

  grokLoading.value = true
  grokError.value = null

  const isStale = () =>
    seq !== grokRequestSeq ||
    props.account.id !== accountId ||
    grokVersionKey.value !== versionKey ||
    accountUsageEpoch(accountId) !== epoch ||
    grokCacheGenRef.value !== gkCacheGen ||
    !isManageableGrok.value

  try {
    const data = await fetchAccountUsageShared(accountId, 'active', refreshToken, versionKey, () =>
      adminAPI.accounts.getUsage(accountId, 'active')
    )
    if (isStale()) return
    const prevHas = Boolean(grokUsageInfo.value?.grok)
    const nextHas = Boolean(data.grok)
    if (prevHas && !nextHas && grokUsageInfo.value) {
      grokUsageInfo.value = {
        ...grokUsageInfo.value,
        error: data.error,
        updated_at: data.updated_at ?? grokUsageInfo.value.updated_at
      }
    } else {
      grokUsageInfo.value = data
    }
  } catch (err) {
    if (isStale()) return
    invalidateAccountUsage(accountId)
    grokSelfInvalidatingEpoch = accountUsageEpoch(accountId)
    if (extractErrorReason(err) === 'PLATFORM_RETIRED') {
      forceGrokPlatformDisabled()
    }
    grokError.value = t('admin.accounts.grok.quota.failed')
  } finally {
    if (
      seq === grokRequestSeq &&
      props.account.id === accountId &&
      grokVersionKey.value === versionKey
    ) {
      grokLoading.value = false
    }
  }
}

const isFiniteNumber = (value: unknown): value is number =>
  typeof value === 'number' && Number.isFinite(value)

const clampPercent = (value: number): number => Math.min(100, Math.max(0, value))

const formatAntigravityBucketLabel = (
  group: AntigravityQuotaGroup,
  bucket: AntigravityQuotaBucket
): string => {
  const groupLower = (group.display_name || '').toLowerCase()
  let prefix = ''
  if (groupLower.includes('gemini')) {
    prefix = 'G'
  } else if (groupLower.includes('claude')) {
    prefix = 'C'
  } else {
    const firstWord = (group.display_name || '').trim().split(/\s+/)[0] || ''
    prefix = firstWord ? firstWord.slice(0, 1).toUpperCase() : ''
  }

  const rawWin = (bucket.window || '').trim().toLowerCase()
  let win = ''
  if (rawWin === 'weekly' || rawWin === '7d') {
    win = '7d'
  } else if (rawWin === 'daily' || rawWin === '1d') {
    win = '1d'
  } else if (rawWin === '5h') {
    win = '5h'
  } else if (rawWin) {
    win = rawWin.slice(0, 3)
  }

  if (prefix && win) return `${prefix} ${win}`
  return win || prefix || '—'
}

const getAntigravityBucketColor = (
  windowStr: string | undefined
): 'indigo' | 'emerald' | 'purple' | 'amber' => {
  const raw = (windowStr || '').trim().toLowerCase()
  if (raw === '5h') return 'indigo'
  if (raw === '7d' || raw === 'weekly') return 'emerald'
  if (raw === '1d' || raw === 'daily') return 'purple'
  return 'amber'
}

const antigravityLabelClass = (color: 'indigo' | 'emerald' | 'purple' | 'amber'): string => {
  const colors = {
    indigo: 'bg-indigo-100 text-indigo-700 dark:bg-indigo-900/40 dark:text-indigo-300',
    emerald: 'bg-emerald-100 text-emerald-700 dark:bg-emerald-900/40 dark:text-emerald-300',
    purple: 'bg-purple-100 text-purple-700 dark:bg-purple-900/40 dark:text-purple-300',
    amber: 'bg-amber-100 text-amber-700 dark:bg-amber-900/40 dark:text-amber-300'
  }
  return colors[color]
}

const formatAntigravityBucketTooltip = (
  group: AntigravityQuotaGroup,
  bucket: AntigravityQuotaBucket
): string => {
  const parts = [group.display_name, bucket.display_name].filter(Boolean)
  const base = parts.join(' · ')
  return bucket.window ? `${base} (${bucket.window})` : base
}

const localizeAntigravityQuotaError = (code: string): string => {
  const known = new Set([
    'antigravity_quota_account_auth_revoked',
    'antigravity_quota_client_config',
    'antigravity_quota_rate_limited',
    'antigravity_quota_transient',
    'antigravity_quota_not_configured',
    'antigravity_quota_unavailable'
  ])
  if (known.has(code)) {
    return t(`admin.accounts.antigravity.quota.degradedErrors.${code}`)
  }
  return t('admin.accounts.antigravity.quota.degradedErrors.default')
}

const loadAntigravityPassiveUsage = async (options: { force?: boolean } = {}) => {
  if (!isManageableAntigravity.value) {
    agUsageInfo.value = null
    agError.value = null
    return
  }
  const accountId = props.account.id
  const versionKey = antigravityVersionKey.value
  const refreshToken = props.manualRefreshToken

  if (!options.force) {
    const cached = getCachedAccountUsage(accountId, refreshToken, versionKey, 'passive')
    if (cached) {
      agUsageInfo.value = cached
      agError.value = null
      return
    }
  }

  const seq = ++agRequestSeq
  const epoch = accountUsageEpoch(accountId)
  const agCacheGen = antigravityCacheGenRef.value
  const hadData = Boolean(agUsageInfo.value?.antigravity)
  if (!hadData) {
    agLoading.value = true
  }

  const isStale = () =>
    seq !== agRequestSeq ||
    props.account.id !== accountId ||
    antigravityVersionKey.value !== versionKey ||
    accountUsageEpoch(accountId) !== epoch ||
    antigravityCacheGenRef.value !== agCacheGen ||
    !isManageableAntigravity.value

  try {
    const data = await fetchAccountUsageShared(accountId, 'passive', refreshToken, versionKey, () =>
      adminAPI.accounts.getUsage(accountId, 'passive')
    )
    if (isStale()) return
    // Keep any already-rendered non-empty snapshot if passive returned missing/empty groups.
    const prevHasGroups = Boolean(agUsageInfo.value?.antigravity?.groups?.length)
    const nextHasGroups = Boolean(data.antigravity?.groups?.length)
    if (prevHasGroups && !nextHasGroups) {
      return
    }
    agUsageInfo.value = data
    agError.value = null
  } catch (err) {
    if (isStale()) return
    if (extractErrorReason(err) === 'PLATFORM_RETIRED') {
      invalidateAccountUsage(accountId)
      agSelfInvalidatingEpoch = accountUsageEpoch(accountId)
      forceAntigravityPlatformDisabled()
    }
    // Keep existing snapshot on passive load failure; otherwise silently fall back to "-" + Query button.
    if (!agUsageInfo.value) {
      agUsageInfo.value = {
        source: 'passive',
        updated_at: null,
        five_hour: null,
        seven_day: null,
        seven_day_sonnet: null
      }
    }
  } finally {
    if (
      seq === agRequestSeq &&
      props.account.id === accountId &&
      antigravityVersionKey.value === versionKey
    ) {
      agLoading.value = false
    }
  }
}

const queryAntigravityQuota = async () => {
  if (!isManageableAntigravity.value || agLoading.value) return
  const seq = ++agRequestSeq
  const accountId = props.account.id
  const versionKey = antigravityVersionKey.value
  const refreshToken = props.manualRefreshToken
  const epoch = accountUsageEpoch(accountId)
  const agCacheGen = antigravityCacheGenRef.value

  agLoading.value = true
  agError.value = null

  const isStale = () =>
    seq !== agRequestSeq ||
    props.account.id !== accountId ||
    antigravityVersionKey.value !== versionKey ||
    accountUsageEpoch(accountId) !== epoch ||
    antigravityCacheGenRef.value !== agCacheGen ||
    !isManageableAntigravity.value

  try {
    const data = await fetchAccountUsageShared(accountId, 'active', refreshToken, versionKey, () =>
      adminAPI.accounts.getUsage(accountId, 'active')
    )
    if (isStale()) return
    // Preserve any existing non-empty snapshot when active refresh returns degraded error,
    // missing antigravity payload, or empty groups.
    const prevHasGroups = Boolean(agUsageInfo.value?.antigravity?.groups?.length)
    const nextHasGroups = Boolean(data.antigravity?.groups?.length)
    if (prevHasGroups && !nextHasGroups && agUsageInfo.value) {
      agUsageInfo.value = {
        ...agUsageInfo.value,
        error: data.error,
        updated_at: data.updated_at ?? agUsageInfo.value.updated_at
      }
    } else {
      agUsageInfo.value = data
    }
  } catch (err) {
    if (isStale()) return
    invalidateAccountUsage(accountId)
    agSelfInvalidatingEpoch = accountUsageEpoch(accountId)
    if (extractErrorReason(err) === 'PLATFORM_RETIRED') {
      forceAntigravityPlatformDisabled()
    }
    // Keep existing snapshot on screen while displaying the error above it.
    agError.value = localizeAntigravityError(err, 'admin.accounts.antigravity.quota.failed')
  } finally {
    if (
      seq === agRequestSeq &&
      props.account.id === accountId &&
      antigravityVersionKey.value === versionKey
    ) {
      agLoading.value = false
    }
  }
}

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

const hasAnthropicUsageWindows = computed(() => {
  if (props.account.platform !== 'anthropic') return false
  const info = usageInfo.value
  return Boolean(
    info && (info.five_hour || info.seven_day || info.seven_day_sonnet || info.seven_day_fable)
  )
})

const hasOpenAIUsageFallback = computed(() => {
  if (props.account.platform !== 'openai' || props.account.type !== 'oauth') return false
  return Boolean(usageInfo.value?.five_hour || usageInfo.value?.seven_day)
})

const hasDisplayableUsageWindows = computed(() => {
  if (props.account.platform === 'anthropic') return hasAnthropicUsageWindows.value
  if (props.account.platform === 'openai') return hasOpenAIUsageFallback.value
  return false
})

const openAIUsageRefreshKey = computed(() => buildOpenAIUsageRefreshKey(props.account))

// Cached results are only reused for the same account shape.
const usageVersionKey = computed(
  () => `${props.account.platform}:${props.account.type}:${openAIUsageRefreshKey.value}`
)

// The user explicitly queried this cell (deferred 查询 or the active query button).
const manuallyQueried = ref(false)

// Bumped whenever the cell's account shape changes; a response to an older
// request is dropped instead of overwriting the current state.
let requestSeq = 0

// Active accounts use their normal auto source (passive for Anthropic, default for OpenAI);
// disabled/error accounts only ever auto-load passive DB snapshots (0 upstream requests).
const autoLoadAllowed = computed(() => {
  return props.account.status !== 'inactive' && props.account.status !== 'error'
})

const isAnthropicOAuthOrSetupToken = computed(() => {
  return (
    props.account.platform === 'anthropic' &&
    (props.account.type === 'oauth' || props.account.type === 'setup-token')
  )
})

const autoSource = computed<'passive' | undefined>(() => {
  if (isAnthropicOAuthOrSetupToken.value) return 'passive'
  return autoLoadAllowed.value ? undefined : 'passive'
})

// Show "- 查询" only for error/inactive accounts when there is NO retained window data (and no error).
const usageDeferred = computed(() => {
  if (!shouldFetchUsage.value || autoLoadAllowed.value || loading.value) return false
  if (hasDisplayableUsageWindows.value) return false
  if (activeError.value || usageInfo.value?.error || error.value) return false
  return true
})

const requestUsage = (
  source?: 'passive' | 'active',
  accountId = props.account.id,
  refreshToken = props.manualRefreshToken,
  versionKey = usageVersionKey.value
) => {
  return fetchAccountUsageShared(accountId, source, refreshToken, versionKey, () =>
    source ? adminAPI.accounts.getUsage(accountId, source) : adminAPI.accounts.getUsage(accountId)
  )
}

const mergeUsageResponse = (next: AccountUsageInfo): AccountUsageInfo => {
  const prev = usageInfo.value
  const nextHasWindows = Boolean(
    next.five_hour || next.seven_day || next.seven_day_sonnet || next.seven_day_fable
  )
  const prevHasWindows = Boolean(
    prev && (prev.five_hour || prev.seven_day || prev.seven_day_sonnet || prev.seven_day_fable)
  )
  if (next.error && !nextHasWindows && prev && prevHasWindows) {
    return {
      ...prev,
      error: next.error
    }
  }
  return next
}

const loadUsage = async (source?: 'passive' | 'active', options: { force?: boolean } = {}) => {
  if (!shouldFetchUsage.value) return

  const accountId = props.account.id
  const platform = props.account.platform
  const type = props.account.type
  const refreshToken = props.manualRefreshToken
  const versionKey = usageVersionKey.value
  const cacheSource: AccountUsageCacheSource = source ?? 'default'

  if (!options.force) {
    const cached = getCachedAccountUsage(accountId, refreshToken, versionKey, cacheSource)
    if (cached) {
      usageInfo.value = cached
      error.value = null
      return
    }
  }

  // Keep showing the previous result while refreshing; only the first load shows the skeleton.
  const seq = ++requestSeq
  const epoch = accountUsageEpoch(accountId)
  const startedForAutoLoad = autoLoadAllowed.value
  loading.value = !usageInfo.value
  error.value = null

  const sameTarget = () =>
    seq === requestSeq &&
    props.account.id === accountId &&
    props.account.platform === platform &&
    props.account.type === type

  const isStale = () => !sameTarget() || accountUsageEpoch(accountId) !== epoch

  try {
    const data = await requestUsage(source, accountId, refreshToken, versionKey)
    if (isStale()) return
    // Do not overwrite an already-populated screen when a passive load returns empty.
    const dataHasWindows = Boolean(
      data.five_hour || data.seven_day || data.seven_day_sonnet || data.seven_day_fable
    )
    if (!dataHasWindows && source === 'passive' && hasDisplayableUsageWindows.value) {
      return
    }
    // If status became error/inactive while an automatic non-passive request was in flight,
    // ignore it when it would replace existing retained data or unexpectedly populate.
    if (source !== 'passive' && startedForAutoLoad && !autoLoadAllowed.value && !manuallyQueried.value) {
      return
    }
    usageInfo.value = mergeUsageResponse(data)
    if (manuallyQueried.value) markAccountUsageQueried(accountId, epoch)
  } catch (e: any) {
    if (isStale()) return
    // A failed refresh keeps the previous result on screen.
    if (!usageInfo.value && autoLoadAllowed.value) {
      error.value = t('common.error')
    }
    console.error('Failed to load usage:', e)
  } finally {
    if (sameTarget()) loading.value = false
  }
}

const queryDeferredUsage = () => {
  return loadActiveUsage()
}

const loadActiveUsage = async () => {
  if (!shouldFetchUsage.value || activeQueryLoading.value) return
  manuallyQueried.value = true
  activeQueryLoading.value = true
  activeError.value = null
  const seq = ++requestSeq
  const accountId = props.account.id
  const platform = props.account.platform
  const type = props.account.type
  const refreshToken = props.manualRefreshToken
  const versionKey = usageVersionKey.value
  const epoch = accountUsageEpoch(accountId)

  const sameTarget = () =>
    seq === requestSeq &&
    props.account.id === accountId &&
    props.account.platform === platform &&
    props.account.type === type

  const isStale = () => !sameTarget() || accountUsageEpoch(accountId) !== epoch

  try {
    const data = await requestUsage('active', accountId, refreshToken, versionKey)
    if (isStale()) return
    usageInfo.value = mergeUsageResponse(data)
    error.value = null
    markAccountUsageQueried(accountId, epoch)
  } catch (e: any) {
    if (isStale()) return
    if (hasDisplayableUsageWindows.value) {
      activeError.value = t('common.error')
    } else {
      error.value = t('common.error')
    }
    console.error('Failed to load active usage:', e)
  } finally {
    if (sameTarget()) activeQueryLoading.value = false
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

onMounted(() => {
  if (isAntigravityOAuth.value) {
    loadAntigravityPassiveUsage().catch((e) => {
      console.error('Failed to load Antigravity passive usage:', e)
    })
    return
  }
  if (isGrokOAuth.value) {
    loadGrokPassiveUsage().catch((e) => {
      console.error('Failed to load Grok passive usage:', e)
    })
    return
  }
  if (!shouldFetchUsage.value) return
  if (wasAccountUsageQueried(props.account.id)) {
    manuallyQueried.value = true
  }
  loadUsage(autoSource.value)
})

watch(isManageableGrok, (manageable, wasManageable) => {
  if (wasManageable && !manageable) {
    grokRequestSeq += 1
    invalidateAccountUsage(props.account.id)
    grokUsageInfo.value = null
    grokError.value = null
    grokLoading.value = false
  }
})

watch(
  [
    () => props.account.id,
    grokVersionKey,
    () => getAccountUsageEpochReactive(props.account.id),
    () => grokCacheGenRef.value
  ],
  ([nextId, nextVersion, nextEpoch, nextGkGen], [prevId, prevVersion, , prevGkGen]) => {
    if (
      nextId === prevId &&
      nextVersion === prevVersion &&
      nextGkGen === prevGkGen &&
      grokSelfInvalidatingEpoch !== null &&
      nextEpoch === grokSelfInvalidatingEpoch
    ) {
      grokSelfInvalidatingEpoch = null
      return
    }
    grokSelfInvalidatingEpoch = null
    grokRequestSeq += 1
    grokUsageInfo.value = null
    grokError.value = null
    grokLoading.value = false
    if (isGrokOAuth.value && isManageableGrok.value) {
      loadGrokPassiveUsage().catch((e) => {
        console.error('Failed to reload Grok passive usage:', e)
      })
    }
  }
)

watch(isManageableAntigravity, (manageable, wasManageable) => {
  if (wasManageable && !manageable) {
    agRequestSeq += 1
    invalidateAccountUsage(props.account.id)
    agUsageInfo.value = null
    agError.value = null
    agLoading.value = false
  }
})

watch(
  [
    () => props.account.id,
    antigravityVersionKey,
    () => getAccountUsageEpochReactive(props.account.id),
    () => antigravityCacheGenRef.value
  ],
  ([nextId, nextVersion, nextEpoch, nextAgGen], [prevId, prevVersion, , prevAgGen]) => {
    if (
      nextId === prevId &&
      nextVersion === prevVersion &&
      nextAgGen === prevAgGen &&
      agSelfInvalidatingEpoch !== null &&
      nextEpoch === agSelfInvalidatingEpoch
    ) {
      agSelfInvalidatingEpoch = null
      return
    }
    agSelfInvalidatingEpoch = null
    agRequestSeq += 1
    agUsageInfo.value = null
    agError.value = null
    agLoading.value = false
    if (isAntigravityOAuth.value && isManageableAntigravity.value) {
      loadAntigravityPassiveUsage().catch((e) => {
        console.error('Failed to reload Antigravity passive usage:', e)
      })
    }
  }
)

watch(openAIUsageRefreshKey, (nextKey, prevKey) => {
  if (!prevKey || nextKey === prevKey) return
  if (props.account.platform !== 'openai' || props.account.type !== 'oauth') return

  const refreshSource = autoLoadAllowed.value ? undefined : 'passive'
  loadUsage(refreshSource, { force: true }).catch((e) => {
    console.error('Failed to refresh OpenAI usage:', e)
  })
})

watch(
  () => props.manualRefreshToken,
  (nextToken, prevToken) => {
    if (nextToken === prevToken) return
    if (isAntigravityOAuth.value) {
      if (isManageableAntigravity.value) {
        loadAntigravityPassiveUsage({ force: true }).catch((e) => {
          console.error('Failed to refresh Antigravity passive usage:', e)
        })
      }
      return
    }
    if (isGrokOAuth.value) {
      if (isManageableGrok.value) {
        loadGrokPassiveUsage({ force: true }).catch((e) => {
          console.error('Failed to refresh Grok passive usage:', e)
        })
      }
      return
    }
    if (!shouldFetchUsage.value) return
    // On page refresh, error/inactive accounts only re-read the local passive DB snapshot.
    const refreshSource = autoLoadAllowed.value ? autoSource.value : 'passive'
    loadUsage(refreshSource, { force: true }).catch((e) => {
      console.error('Failed to refresh usage after manual refresh:', e)
    })
  }
)

// Status changed by an edit or auto refresh: an account that became active loads
// its normal source; one that became disabled/error RETAINS existing on-screen usage.
watch(autoLoadAllowed, (allowed) => {
  if (!shouldFetchUsage.value) return
  if (allowed) {
    loadUsage(autoSource.value).catch((e) => {
      console.error('Failed to load usage after status change:', e)
    })
  } else {
    // Keep usageInfo.value intact so users can see the last known usage when an account errors.
    loading.value = false
    if (!hasDisplayableUsageWindows.value) {
      loadUsage('passive').catch((e) => {
        console.error('Failed to load passive usage after status change:', e)
      })
    }
  }
})

// Account ID / platform / type changed (e.g. reused virtual table row):
// reset all state and drop any in-flight response from the previous account.
watch(
  () => `${props.account.id}:${props.account.platform}:${props.account.type}`,
  () => {
    requestSeq += 1
    usageInfo.value = null
    error.value = null
    activeError.value = null
    loading.value = false
    activeQueryLoading.value = false
    manuallyQueried.value = false
    if (!shouldFetchUsage.value) return
    if (wasAccountUsageQueried(props.account.id)) {
      manuallyQueried.value = true
    }
    loadUsage(autoSource.value).catch((e) => {
      console.error('Failed to load usage after account change:', e)
    })
  }
)
</script>
