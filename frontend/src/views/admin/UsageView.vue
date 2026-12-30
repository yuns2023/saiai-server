<template>
  <AppLayout>
    <div class="space-y-6">
      <UsageStatsCards :stats="usageStats" />
      <!-- Charts Section -->
      <div class="space-y-4">
        <div class="card p-4">
          <div class="flex flex-wrap items-center gap-4">
            <div class="flex flex-wrap items-center gap-2">
              <span class="text-sm font-medium text-gray-700 dark:text-gray-300">{{ t('admin.dashboard.timeRange') }}:</span>
              <DateTimeRangePicker
                :start-time="rollingStartTime"
                :end-time="rollingEndTime"
                :preset="activeRangePreset"
                @change="onDateRangeChange"
              />
              <span v-if="selectedRangeDetail" class="text-xs text-gray-500 dark:text-gray-400">
                {{ selectedRangeDetail }}
              </span>
            </div>
            <div class="ml-auto flex items-center gap-2">
              <span class="text-sm font-medium text-gray-700 dark:text-gray-300">{{ t('admin.dashboard.granularity') }}:</span>
              <div class="w-28">
                <Select v-model="granularity" :options="granularityOptions" @change="loadChartData" />
              </div>
            </div>
          </div>
        </div>
        <div v-if="!filters.moderation_flagged && !filters.entrypoint_flagged && !filters.stop_reason" class="grid grid-cols-1 gap-6 lg:grid-cols-2" data-testid="usage-charts-distribution">
          <ModelDistributionChart
            v-model:source="modelDistributionSource"
            v-model:metric="modelDistributionMetric"
            :model-stats="requestedModelStats"
            :upstream-model-stats="upstreamModelStats"
            :mapping-model-stats="mappingModelStats"
            :loading="modelStatsLoading"
            :show-source-toggle="true"
            :show-metric-toggle="true"
            :start-date="startDate"
            :end-date="endDate"
            :start-time="filters.start_time"
            :end-time="filters.end_time"
            :breakdown-filters="breakdownFilters"
          />
          <GroupDistributionChart
            v-model:metric="groupDistributionMetric"
            :group-stats="groupStats"
            :loading="chartsLoading"
            :show-metric-toggle="true"
            :start-date="startDate"
            :end-date="endDate"
            :start-time="filters.start_time"
            :end-time="filters.end_time"
            :breakdown-filters="breakdownFilters"
          />
        </div>
        <div v-if="!filters.moderation_flagged && !filters.entrypoint_flagged && !filters.stop_reason" class="grid grid-cols-1 gap-6 lg:grid-cols-2" data-testid="usage-charts-trends">
          <EndpointDistributionChart
            v-model:source="endpointDistributionSource"
            v-model:metric="endpointDistributionMetric"
            :endpoint-stats="inboundEndpointStats"
            :upstream-endpoint-stats="upstreamEndpointStats"
            :endpoint-path-stats="endpointPathStats"
            :loading="endpointStatsLoading"
            :show-source-toggle="true"
            :show-metric-toggle="true"
            :title="t('usage.endpointDistribution')"
            :start-date="startDate"
            :end-date="endDate"
            :start-time="filters.start_time"
            :end-time="filters.end_time"
            :breakdown-filters="breakdownFilters"
          />
          <TokenUsageTrend :trend-data="trendData" :loading="chartsLoading" />
          <CacheUsageTrend class="lg:col-span-2" :trend-data="trendData" :loading="chartsLoading" />
        </div>
      </div>
      <UsageFilters v-model="filters" :start-date="startDate" :end-date="endDate" :start-time="filters.start_time" :end-time="filters.end_time" :exporting="exporting" @change="applyFilters" @refresh="refreshData" @reset="resetFilters" @cleanup="openCleanupDialog" @export="exportToCsv">
        <template #after-reset>
          <div class="relative" ref="columnDropdownRef">
            <button
              @click="showColumnDropdown = !showColumnDropdown"
              class="btn btn-secondary px-2 md:px-3"
              :title="t('admin.users.columnSettings')"
            >
              <svg class="h-4 w-4 md:mr-1.5" fill="none" stroke="currentColor" viewBox="0 0 24 24" stroke-width="1.5">
                <path stroke-linecap="round" stroke-linejoin="round" d="M9 4.5v15m6-15v15m-10.875 0h15.75c.621 0 1.125-.504 1.125-1.125V5.625c0-.621-.504-1.125-1.125-1.125H4.125C3.504 4.5 3 5.004 3 5.625v12.75c0 .621.504 1.125 1.125 1.125z" />
              </svg>
              <span class="hidden md:inline">{{ t('admin.users.columnSettings') }}</span>
            </button>
            <div
              v-if="showColumnDropdown"
              class="absolute right-0 top-full z-50 mt-1 max-h-80 w-48 overflow-y-auto rounded-lg border border-gray-200 bg-white py-1 shadow-lg dark:border-dark-600 dark:bg-dark-800"
            >
              <button
                v-for="col in toggleableColumns"
                :key="col.key"
                @click="toggleColumn(col.key)"
                class="flex w-full items-center justify-between px-4 py-2 text-left text-sm text-gray-700 hover:bg-gray-100 dark:text-gray-300 dark:hover:bg-dark-700"
              >
                <span>{{ col.label }}</span>
                <Icon
                  v-if="isColumnVisible(col.key)"
                  name="check"
                  size="sm"
                  class="text-primary-500"
                  :stroke-width="2"
                />
              </button>
            </div>
          </div>
        </template>
      </UsageFilters>
      <InputRiskAlerts v-if="filters.moderation_flagged" :user-id="filters.user_id"
        :start-time="filters.start_time || new Date(startDate + 'T00:00:00').toISOString()"
        :end-time="filters.end_time || new Date(new Date(endDate + 'T00:00:00').getTime() + 86400000).toISOString()"
        :refresh-key="riskRefreshKey" />
      <UsageTable :data="usageLogs" :loading="loading" :columns="visibleColumns" @userClick="handleUserClick" @sessionClick="handleSessionClick" @viewRefusalAudit="handleViewRefusalAudit" />
      <Pagination v-if="pagination.total > 0" :page="pagination.page" :total="pagination.total" :page-size="pagination.page_size" @update:page="handlePageChange" @update:pageSize="handlePageSizeChange" />
    </div>
  </AppLayout>
  <UsageExportProgress :show="exportProgress.show" :progress="exportProgress.progress" :current="exportProgress.current" :total="exportProgress.total" :estimated-time="exportProgress.estimatedTime" @cancel="cancelExport" />
  <UsageCleanupDialog
    :show="cleanupDialogVisible"
    :filters="filters"
    :start-date="startDate"
    :end-date="endDate"
    @close="cleanupDialogVisible = false"
  />
  <!-- Balance history modal triggered from usage table user click -->
  <UserBalanceHistoryModal
    :show="showBalanceHistoryModal"
    :user="balanceHistoryUser"
    :hide-actions="true"
    @close="showBalanceHistoryModal = false; balanceHistoryUser = null"
  />
  <RefusalAuditModal
    :show="showRefusalAuditModal"
    :usage-log-id="refusalAuditUsageLogId"
    @close="showRefusalAuditModal = false; refusalAuditUsageLogId = null"
  />
</template>

<script setup lang="ts">
import { usageBillingLabel } from '@/utils/usageBilling'
import { askRateCsv, usagePricingCsv } from '@/utils/market'
import { ref, reactive, computed, onMounted, onUnmounted, watch } from 'vue'
import InputRiskAlerts from '@/components/admin/usage/InputRiskAlerts.vue'
const riskRefreshKey = ref(0)
import { useI18n } from 'vue-i18n'
import { saveAs } from 'file-saver'
import { useRoute, useRouter } from 'vue-router'
import { useAppStore } from '@/stores/app'; import { adminAPI } from '@/api/admin'; import { adminUsageAPI } from '@/api/admin/usage'
import { getPersistedPageSize } from '@/composables/usePersistedPageSize'
import { formatReasoningEffort, getEffectiveReasoningEffort } from '@/utils/format'
import { escapeCsvCell } from '@/utils/csv'
import { requestBodyBytesCsvValue } from '@/utils/requestBodyBytes'
import { resolveUsageRequestType, requestTypeToLegacyStream } from '@/utils/usageRequestType'
import AppLayout from '@/components/layout/AppLayout.vue'; import Pagination from '@/components/common/Pagination.vue'; import Select from '@/components/common/Select.vue'; import DateTimeRangePicker from '@/components/common/DateTimeRangePicker.vue'
import { localDateTime, presetTimeRange, type DateTimeRange } from '@/utils/dateTimeRange'
import UsageStatsCards from '@/components/admin/usage/UsageStatsCards.vue'; import UsageFilters from '@/components/admin/usage/UsageFilters.vue'
import UsageTable from '@/components/admin/usage/UsageTable.vue'; import UsageExportProgress from '@/components/admin/usage/UsageExportProgress.vue'
import UsageCleanupDialog from '@/components/admin/usage/UsageCleanupDialog.vue'
import UserBalanceHistoryModal from '@/components/admin/user/UserBalanceHistoryModal.vue'
import RefusalAuditModal from '@/components/admin/usage/RefusalAuditModal.vue'
import CacheUsageTrend from '@/components/charts/CacheUsageTrend.vue'
import ModelDistributionChart from '@/components/charts/ModelDistributionChart.vue'; import GroupDistributionChart from '@/components/charts/GroupDistributionChart.vue'; import TokenUsageTrend from '@/components/charts/TokenUsageTrend.vue'
import EndpointDistributionChart from '@/components/charts/EndpointDistributionChart.vue'
import type { UserBreakdownParams } from '@/api/admin/dashboard'
import Icon from '@/components/icons/Icon.vue'
import type { PlatformValue, AdminUsageLog, TrendDataPoint, ModelStat, GroupStat, EndpointStat, AdminUser } from '@/types'; import type { AdminUsageStatsResponse, AdminUsageQueryParams } from '@/api/admin/usage'

const { t } = useI18n()
const appStore = useAppStore()
type DistributionMetric = 'tokens' | 'actual_cost'
type EndpointSource = 'inbound' | 'upstream' | 'path'
type ModelDistributionSource = 'requested' | 'upstream' | 'mapping'
const route = useRoute()
const router = useRouter()
const usageStats = ref<AdminUsageStatsResponse | null>(null); const usageLogs = ref<AdminUsageLog[]>([]); const loading = ref(false); const exporting = ref(false)
const trendData = ref<TrendDataPoint[]>([]); const requestedModelStats = ref<ModelStat[]>([]); const upstreamModelStats = ref<ModelStat[]>([]); const mappingModelStats = ref<ModelStat[]>([]); const groupStats = ref<GroupStat[]>([]); const chartsLoading = ref(false); const modelStatsLoading = ref(false); const granularity = ref<'day' | 'hour' | '15m'>('hour')
const modelDistributionMetric = ref<DistributionMetric>('tokens')
const modelDistributionSource = ref<ModelDistributionSource>('requested')
const loadedModelSources = reactive<Record<ModelDistributionSource, boolean>>({
  requested: false,
  upstream: false,
  mapping: false,
})
const groupDistributionMetric = ref<DistributionMetric>('tokens')
const endpointDistributionMetric = ref<DistributionMetric>('tokens')
const endpointDistributionSource = ref<EndpointSource>('inbound')
const inboundEndpointStats = ref<EndpointStat[]>([])
const upstreamEndpointStats = ref<EndpointStat[]>([])
const endpointPathStats = ref<EndpointStat[]>([])
const endpointStatsLoading = ref(false)
let abortController: AbortController | null = null; let exportAbortController: AbortController | null = null
let chartReqSeq = 0
let statsReqSeq = 0
let modelStatsReqSeq = 0
const exportProgress = reactive({ show: false, progress: 0, current: 0, total: 0, estimatedTime: '' })
const cleanupDialogVisible = ref(false)
// Balance history modal state
const showBalanceHistoryModal = ref(false)
const balanceHistoryUser = ref<AdminUser | null>(null)
const showRefusalAuditModal = ref(false)
const refusalAuditUsageLogId = ref<number | null>(null)

const handleViewRefusalAudit = (row: AdminUsageLog) => {
  refusalAuditUsageLogId.value = row.id
  showRefusalAuditModal.value = true
}

const handleUserClick = async (userId: number) => {
  try {
    const user = await adminAPI.users.getById(userId)
    balanceHistoryUser.value = user
    showBalanceHistoryModal.value = true
  } catch {
    appStore.showError(t('admin.usage.failedToLoadUser'))
  }
}

const handleSessionClick = (sessionId: string) => {
  filters.value = {
    ...filters.value,
    session_id: sessionId,
    account_switch: undefined
  }
  applyFilters()
}

const granularityOptions = computed(() => [{ value: 'day', label: t('admin.dashboard.day') }, { value: 'hour', label: t('admin.dashboard.hour') }, { value: '15m', label: t('tokens.quarterHour') }])
// Use local timezone to avoid UTC timezone issues
const formatLD = (d: Date) => {
  const year = d.getFullYear()
  const month = String(d.getMonth() + 1).padStart(2, '0')
  const day = String(d.getDate()).padStart(2, '0')
  return `${year}-${month}-${day}`
}
const getGranularityForRange = (start: string, end: string): 'day' | 'hour' | '15m' => {
  const startTime = new Date(`${start}T00:00:00`).getTime()
  const endTime = new Date(`${end}T00:00:00`).getTime()
  const daysDiff = Math.ceil((endTime - startTime) / (1000 * 60 * 60 * 24))
  return daysDiff <= 1 ? 'hour' : 'day'
}
// Default (and reset) window: today as a whole calendar day, sent as dates.
const defaultRange = presetTimeRange('today')
const startDate = ref(formatLD(new Date(defaultRange.startTime))); const endDate = ref(startDate.value)
const activeRangePreset = ref<string | null>(defaultRange.preset)
const exactRange = ref(false)
const rollingStartTime = ref(defaultRange.startTime)
const rollingEndTime = ref(defaultRange.endTime)
const filters = ref<AdminUsageQueryParams>({ user_id: undefined, model: undefined, group_id: undefined, session_id: undefined, request_type: undefined, billing_type: null, account_switch: undefined, start_date: startDate.value, end_date: endDate.value })
const breakdownFilters = computed<UserBreakdownParams>(() => {
  const requestType = filters.value.request_type
  const legacyStream = requestType ? requestTypeToLegacyStream(requestType) : filters.value.stream
  return {
    user_id: filters.value.user_id,
    api_key_id: filters.value.api_key_id,
    account_id: filters.value.account_id,
    group_id: filters.value.group_id,
    platform: filters.value.platform,
    model_filter: filters.value.model,
    session_id: filters.value.session_id,
    request_type: requestType,
    stream: legacyStream === null ? undefined : legacyStream,
    billing_type: filters.value.billing_type,
  }
})
const pagination = reactive({ page: 1, page_size: getPersistedPageSize(), total: 0 })

const activeRangeParams = (): Pick<AdminUsageQueryParams, 'start_date' | 'end_date' | 'start_time' | 'end_time'> => {
  if (exactRange.value) {
    return {
      start_date: undefined,
      end_date: undefined,
      start_time: rollingStartTime.value,
      end_time: rollingEndTime.value
    }
  }
  return {
    start_date: startDate.value,
    end_date: endDate.value,
    start_time: undefined,
    end_time: undefined
  }
}

const selectedRangeDetail = computed(() => {
  const timezone = Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC'
  const formatter = new Intl.DateTimeFormat(undefined, {
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
    hour12: false
  })
  return `${formatter.format(new Date(rollingStartTime.value))} – ${formatter.format(new Date(rollingEndTime.value))} · ${timezone}`
})

const getSingleQueryValue = (value: string | null | Array<string | null> | undefined): string | undefined => {
  if (Array.isArray(value)) return value.find((item): item is string => typeof item === 'string' && item.length > 0)
  return typeof value === 'string' && value.length > 0 ? value : undefined
}

// Includes retired platforms so historic usage stays filterable (read-only history).
const USAGE_PLATFORMS: readonly PlatformValue[] = ['anthropic', 'openai', 'gemini', 'antigravity', 'sora', 'grok']
const getPlatformQueryValue = (value: string | null | Array<string | null> | undefined): PlatformValue | undefined => {
  const raw = getSingleQueryValue(value)?.trim().toLowerCase()
  return USAGE_PLATFORMS.find((platform) => platform === raw)
}

const getNumericQueryValue = (value: string | null | Array<string | null> | undefined): number | undefined => {
  const raw = getSingleQueryValue(value)
  if (!raw) return undefined
  const parsed = Number(raw)
  return Number.isFinite(parsed) ? parsed : undefined
}

const applyRouteQueryFilters = () => {
  const queryStartDate = getSingleQueryValue(route.query.start_date)
  const queryEndDate = getSingleQueryValue(route.query.end_date)
  const queryStartTime = getSingleQueryValue(route.query.start_time)
  const queryEndTime = getSingleQueryValue(route.query.end_time)
  const queryUserId = getNumericQueryValue(route.query.user_id)
  const queryAPIKeyId = getNumericQueryValue(route.query.api_key_id)
  const querySessionId = getSingleQueryValue(route.query.session_id)
  const queryPlatform = getPlatformQueryValue(route.query.platform)

  if (queryStartDate) {
    startDate.value = queryStartDate
  }
  if (queryEndDate) {
    endDate.value = queryEndDate
  }

  if (queryStartTime && queryEndTime) {
    rollingStartTime.value = queryStartTime
    rollingEndTime.value = queryEndTime
    activeRangePreset.value = null
    exactRange.value = true
    startDate.value = localDateTime(new Date(queryStartTime)).slice(0, 10)
    endDate.value = localDateTime(new Date(queryEndTime)).slice(0, 10)
  } else if (queryStartDate || queryEndDate) {
    activeRangePreset.value = null
    exactRange.value = false
    rollingStartTime.value = new Date(`${startDate.value}T00:00:00`).toISOString()
    const end = new Date(`${endDate.value}T00:00:00`)
    end.setDate(end.getDate() + 1)
    rollingEndTime.value = end.toISOString()
  }

  filters.value = {
    ...filters.value,
    user_id: queryUserId,
    api_key_id: queryAPIKeyId,
    moderation_flagged: getSingleQueryValue(route.query.moderation_flagged) === 'true' || undefined,
    entrypoint_flagged: getSingleQueryValue(route.query.entrypoint_flagged) === 'true' || undefined,
    stop_reason: getSingleQueryValue(route.query.stop_reason)?.trim().toLowerCase() || undefined,
    session_id: querySessionId,
    platform: queryPlatform,
    ...activeRangeParams()
  }
  granularity.value = getGranularityForRange(startDate.value, endDate.value)
}

const setDateRange = (range: DateTimeRange) => {
  startDate.value = localDateTime(new Date(range.startTime)).slice(0, 10)
  endDate.value = localDateTime(new Date(range.endTime)).slice(0, 10)
  activeRangePreset.value = range.preset
  // Preserve calendar-day cleanup for complete natural-day selections.
  const start = new Date(range.startTime)
  const end = new Date(range.endTime)
  const midnight = (date: Date) => date.getHours() === 0 && date.getMinutes() === 0 && date.getSeconds() === 0
  exactRange.value = range.preset === 'last24Hours' || !midnight(start) || !midnight(end)
  if (!exactRange.value) endDate.value = localDateTime(new Date(end.getTime() - 1)).slice(0, 10)
  rollingStartTime.value = range.startTime
  rollingEndTime.value = range.endTime
  filters.value = { ...filters.value, ...activeRangeParams() }
}
const onDateRangeChange = (range: DateTimeRange) => {
  setDateRange(range)
  granularity.value = new Date(range.endTime).getTime() - new Date(range.startTime).getTime() <= 86400000 ? 'hour' : 'day'
  applyFilters()
}

const loadLogs = async () => {
  abortController?.abort(); const c = new AbortController(); abortController = c; loading.value = true
  try {
    const requestType = filters.value.request_type
    const legacyStream = requestType ? requestTypeToLegacyStream(requestType) : filters.value.stream
    const res = await adminAPI.usage.list({ page: pagination.page, page_size: pagination.page_size, exact_total: false, ...filters.value, stream: legacyStream === null ? undefined : legacyStream }, { signal: c.signal })
    if(!c.signal.aborted) { usageLogs.value = res.items; pagination.total = res.total }
  } catch (error: any) { if(error?.name !== 'AbortError') console.error('Failed to load usage logs:', error) } finally { if(abortController === c) loading.value = false }
}
const loadStats = async () => {
  const seq = ++statsReqSeq
  endpointStatsLoading.value = true
  try {
    const requestType = filters.value.request_type
    const legacyStream = requestType ? requestTypeToLegacyStream(requestType) : filters.value.stream
    const s = await adminAPI.usage.getStats({ ...filters.value, stream: legacyStream === null ? undefined : legacyStream })
    if (seq !== statsReqSeq) return
    usageStats.value = s
    inboundEndpointStats.value = s.endpoints || []
    upstreamEndpointStats.value = s.upstream_endpoints || []
    endpointPathStats.value = s.endpoint_paths || []
  } catch (error) {
    if (seq !== statsReqSeq) return
    console.error('Failed to load usage stats:', error)
    inboundEndpointStats.value = []
    upstreamEndpointStats.value = []
    endpointPathStats.value = []
  } finally {
    if (seq === statsReqSeq) endpointStatsLoading.value = false
  }
}

const resetModelStatsCache = () => {
  requestedModelStats.value = []
  upstreamModelStats.value = []
  mappingModelStats.value = []
  loadedModelSources.requested = false
  loadedModelSources.upstream = false
  loadedModelSources.mapping = false
}

const loadModelStats = async (source: ModelDistributionSource, force = false) => {
  if (filters.value.moderation_flagged || filters.value.entrypoint_flagged || filters.value.stop_reason) return
  if (!force && loadedModelSources[source]) {
    return
  }

  const seq = ++modelStatsReqSeq
  modelStatsLoading.value = true
  try {
    const requestType = filters.value.request_type
    const legacyStream = requestType ? requestTypeToLegacyStream(requestType) : filters.value.stream
    const baseParams = {
      start_date: filters.value.start_date,
      end_date: filters.value.end_date,
      start_time: filters.value.start_time,
      end_time: filters.value.end_time,
      user_id: filters.value.user_id,
      model: filters.value.model,
      api_key_id: filters.value.api_key_id,
      account_id: filters.value.account_id,
      group_id: filters.value.group_id,
      platform: filters.value.platform,
      session_id: filters.value.session_id,
      request_type: requestType,
      stream: legacyStream === null ? undefined : legacyStream,
      billing_type: filters.value.billing_type,
    }

    const response = await adminAPI.dashboard.getModelStats({ ...baseParams, model_source: source })

    if (seq !== modelStatsReqSeq) return

    const models = response.models || []
    if (source === 'requested') {
      requestedModelStats.value = models
    } else if (source === 'upstream') {
      upstreamModelStats.value = models
    } else {
      mappingModelStats.value = models
    }
    loadedModelSources[source] = true
  } catch (error) {
    if (seq !== modelStatsReqSeq) return
    console.error('Failed to load model stats:', error)
    if (source === 'requested') {
      requestedModelStats.value = []
    } else if (source === 'upstream') {
      upstreamModelStats.value = []
    } else {
      mappingModelStats.value = []
    }
    loadedModelSources[source] = false
  } finally {
    if (seq === modelStatsReqSeq) modelStatsLoading.value = false
  }
}

const loadChartData = async () => {
  if (filters.value.moderation_flagged || filters.value.entrypoint_flagged || filters.value.stop_reason) return
  const seq = ++chartReqSeq
  chartsLoading.value = true
  try {
    const requestType = filters.value.request_type
    const legacyStream = requestType ? requestTypeToLegacyStream(requestType) : filters.value.stream
    const snapshot = await adminAPI.dashboard.getSnapshotV2({
      start_date: filters.value.start_date,
      end_date: filters.value.end_date,
      start_time: filters.value.start_time,
      end_time: filters.value.end_time,
      granularity: granularity.value,
      user_id: filters.value.user_id,
      model: filters.value.model,
      api_key_id: filters.value.api_key_id,
      account_id: filters.value.account_id,
      group_id: filters.value.group_id,
      platform: filters.value.platform,
      session_id: filters.value.session_id,
      request_type: requestType,
      stream: legacyStream === null ? undefined : legacyStream,
      billing_type: filters.value.billing_type,
      include_stats: false,
      include_trend: true,
      include_model_stats: false,
      include_group_stats: true,
      include_users_trend: false
    })
    if (seq !== chartReqSeq) return
    trendData.value = snapshot.trend || []
    groupStats.value = snapshot.groups || []
  } catch (error) { console.error('Failed to load chart data:', error) } finally { if (seq === chartReqSeq) chartsLoading.value = false }
}
// Presets that include now follow the clock whenever data is reloaded;
// historical and custom windows stay fixed.
const followLiveRange = () => {
  if (activeRangePreset.value && ['today', 'last24Hours', '7days', '14days', '30days', 'thisMonth'].includes(activeRangePreset.value)) {
    setDateRange(presetTimeRange(activeRangePreset.value))
  }
}
const syncStopReasonQuery = () => {
  if (typeof router?.replace !== 'function') return
  const current = getSingleQueryValue(route.query.stop_reason)
  const next = filters.value.stop_reason || undefined
  if (current === next) return
  const query = { ...route.query }
  if (next) {
    query.stop_reason = next
  } else {
    delete query.stop_reason
  }
  void router.replace({ query })
}
const applyFilters = () => {
  followLiveRange()
  syncStopReasonQuery()
  pagination.page = 1
  resetModelStatsCache()
  loadLogs()
  loadStats()
  loadModelStats(modelDistributionSource.value, true)
  loadChartData()
}
const refreshData = () => {
  riskRefreshKey.value++
  followLiveRange()
  resetModelStatsCache()
  loadLogs()
  loadStats()
  loadModelStats(modelDistributionSource.value, true)
  loadChartData()
}
const resetFilters = () => {
  setDateRange(presetTimeRange('today'))
  filters.value = { ...activeRangeParams(), session_id: undefined, request_type: undefined, billing_type: null, account_switch: undefined, total_cost_gt: undefined, stop_reason: undefined }
  granularity.value = getGranularityForRange(startDate.value, endDate.value)
  applyFilters()
}
const handlePageChange = (p: number) => { pagination.page = p; loadLogs() }
const handlePageSizeChange = (s: number) => { pagination.page_size = s; pagination.page = 1; loadLogs() }
const cancelExport = () => exportAbortController?.abort()
const openCleanupDialog = () => {
  if (filters.value.start_time || filters.value.end_time) {
    appStore.showWarning(t('admin.usage.cleanup.calendarRangeRequired'))
    return
  }
  cleanupDialogVisible.value = true
}
const getRequestTypeLabel = (log: AdminUsageLog): string => {
  const requestType = resolveUsageRequestType(log)
  if (requestType === 'ws_v2') return t('usage.ws')
  if (requestType === 'stream') return t('usage.stream')
  if (requestType === 'sync') return t('usage.sync')
  return t('usage.unknown')
}

const exportToCsv = async () => {
  if (exporting.value) return; exporting.value = true; exportProgress.show = true
  const c = new AbortController(); exportAbortController = c
  try {
    let p = 1; let total = pagination.total; let exportedCount = 0
    const headers = [
      t('usage.time'), t('admin.usage.user'), t('usage.apiKeyFilter'),
      t('admin.usage.account'), t('usage.model'), t('usage.upstreamModel'), t('usage.reasoningEffort'), t('admin.usage.group'),
      t('usage.inboundEndpoint'), t('usage.upstreamEndpoint'),
      t('usage.sessionId'),
      t('usage.type'),
      t('admin.usage.inputTokens'), t('admin.usage.outputTokens'),
      t('admin.usage.cacheReadTokens'), t('admin.usage.cacheCreationTokens'), t('admin.usage.stopReason'), t('admin.usage.requestBodyBytesCsv'),
      t('admin.usage.inputCost'), t('admin.usage.outputCost'),
      t('admin.usage.cacheReadCost'), t('admin.usage.cacheCreationCost'),
      t('usage.rate'), t('usage.groupModelMultiplier'), t('usage.paygUserDiscount'), t('usage.legacyPaygAccountDiscount'), t('usage.accountMultiplier'), t('usage.original'), t('usage.billingSource'), t('usage.userBilled'), t('usage.accountBilled'),
      t('usage.firstToken'), t('usage.duration'),
      t('admin.usage.requestId'), t('usage.userAgent'), t('admin.usage.ipAddress'),
      t('usage.pricingMode')
    ]
    const csvParts: string[] = ['\uFEFF', headers.map(escapeCsvCell).join(','), '\r\n']
    while (true) {
      const requestType = filters.value.request_type
      const legacyStream = requestType ? requestTypeToLegacyStream(requestType) : filters.value.stream
      const res = await adminUsageAPI.list({ page: p, page_size: 100, exact_total: true, ...filters.value, stream: legacyStream === null ? undefined : legacyStream }, { signal: c.signal })
      if (c.signal.aborted) break; if (p === 1) { total = res.total; exportProgress.total = total }
      const rows = (res.items || []).map((log: AdminUsageLog) => [
        log.created_at, log.user?.email || '', log.api_key?.name || '', log.account?.name || '', log.model,
        log.upstream_model || '', formatReasoningEffort(getEffectiveReasoningEffort(log)), log.group?.name || '',
        log.inbound_endpoint || '', log.upstream_endpoint || '', log.session_id || '', getRequestTypeLabel(log),
        log.input_tokens, log.output_tokens, log.cache_read_tokens, log.cache_creation_tokens, log.stop_reason || '', requestBodyBytesCsvValue(log.request_body_bytes),
        log.input_cost?.toFixed(6) || '0.000000', log.output_cost?.toFixed(6) || '0.000000',
        log.cache_read_cost?.toFixed(6) || '0.000000', log.cache_creation_cost?.toFixed(6) || '0.000000',
        askRateCsv(log) ?? (log.rate_multiplier?.toFixed(2) || '1.00'), (log.model_rate_multiplier ?? 1).toFixed(4), (log.user_payg_discount_multiplier ?? 1).toFixed(4), (log.account_payg_discount_multiplier ?? 1).toFixed(4), (log.account_rate_multiplier ?? 1).toFixed(2),
        log.total_cost?.toFixed(6) || '0.000000', t(usageBillingLabel(log.billing_type)), log.actual_cost?.toFixed(6) || '0.000000',
        (log.total_cost * (log.account_rate_multiplier ?? 1)).toFixed(6), log.first_token_ms ?? '', log.duration_ms,
        log.request_id || '', log.user_agent || '', log.ip_address || '',
        usagePricingCsv(log, t)
      ])
      if (rows.length) {
        csvParts.push(rows.map((row) => row.map(escapeCsvCell).join(',')).join('\r\n'), '\r\n')
      }
      exportedCount += rows.length
      exportProgress.current = exportedCount
      exportProgress.progress = total > 0 ? Math.min(100, Math.round(exportedCount / total * 100)) : 0
      if (exportedCount >= total || res.items.length < 100) break; p++
    }
    if(!c.signal.aborted) {
      saveAs(
        new Blob(csvParts, { type: 'text/csv;charset=utf-8' }),
        `usage_${filters.value.start_date}_to_${filters.value.end_date}.csv`
      )
      appStore.showSuccess(t('usage.exportSuccess'))
    }
  } catch (error) { console.error('Failed to export:', error); appStore.showError(t('usage.exportFailed')) }
  finally { if(exportAbortController === c) { exportAbortController = null; exporting.value = false; exportProgress.show = false } }
}

// Column visibility
const ALWAYS_VISIBLE = ['user', 'created_at']
const DEFAULT_HIDDEN_COLUMNS = ['reasoning_effort', 'user_agent']
const HIDDEN_COLUMNS_KEY = 'usage-hidden-columns'

const allColumns = computed(() => [
  { key: 'user', label: t('admin.usage.user'), sortable: false },
  { key: 'api_key', label: t('usage.apiKeyFilter'), sortable: false },
  { key: 'account', label: t('admin.usage.account'), sortable: false },
  { key: 'model', label: t('usage.model'), sortable: true },
 { key: 'moderation', label: t('admin.groups.inputModeration.usageColumn'), sortable: false },
  { key: 'reasoning_effort', label: t('usage.reasoningEffort'), sortable: false },
  { key: 'endpoint', label: t('usage.endpoint'), sortable: false },
  { key: 'session_id', label: t('usage.sessionId'), sortable: false },
  { key: 'group', label: t('admin.usage.group'), sortable: false },
  { key: 'stream', label: t('usage.type'), sortable: false },
  { key: 'tokens', label: t('usage.tokens'), sortable: false },
  { key: 'request_body_bytes', label: t('admin.usage.requestBodyBytes'), sortable: false },
  { key: 'cost', label: t('usage.cost'), sortable: false },
  { key: 'latency', label: t('usage.latency'), sortable: false },
  { key: 'created_at', label: t('usage.time'), sortable: true },
  { key: 'user_agent', label: t('usage.userAgent'), sortable: false },
  { key: 'ip_address', label: t('admin.usage.ipAddress'), sortable: false }
])

const hiddenColumns = reactive<Set<string>>(new Set())

const toggleableColumns = computed(() =>
  allColumns.value.filter(col => !ALWAYS_VISIBLE.includes(col.key))
)

const visibleColumns = computed(() =>
  allColumns.value.filter(col =>
    ALWAYS_VISIBLE.includes(col.key) || !hiddenColumns.has(col.key)
  )
)

const isColumnVisible = (key: string) => !hiddenColumns.has(key)

const toggleColumn = (key: string) => {
  if (hiddenColumns.has(key)) {
    hiddenColumns.delete(key)
  } else {
    hiddenColumns.add(key)
  }
  try {
    localStorage.setItem(HIDDEN_COLUMNS_KEY, JSON.stringify([...hiddenColumns]))
  } catch (e) {
    console.error('Failed to save columns:', e)
  }
}

const loadSavedColumns = () => {
  try {
    const saved = localStorage.getItem(HIDDEN_COLUMNS_KEY)
    if (saved) {
      const savedKeys = JSON.parse(saved) as string[]
      // First token + duration were merged into latency; keep it hidden if both were.
      if (savedKeys.includes('first_token') && savedKeys.includes('duration')) {
        hiddenColumns.add('latency')
      }
      savedKeys.forEach((key) => {
        if (key !== 'first_token' && key !== 'duration') hiddenColumns.add(key)
      })
    } else {
      DEFAULT_HIDDEN_COLUMNS.forEach((key) => {
        hiddenColumns.add(key)
      })
    }
  } catch {
    DEFAULT_HIDDEN_COLUMNS.forEach((key) => {
      hiddenColumns.add(key)
    })
  }
}

const showColumnDropdown = ref(false)
const columnDropdownRef = ref<HTMLElement | null>(null)

const handleColumnClickOutside = (event: MouseEvent) => {
  if (columnDropdownRef.value && !columnDropdownRef.value.contains(event.target as HTMLElement)) {
    showColumnDropdown.value = false
  }
}

onMounted(() => {
  applyRouteQueryFilters()
  loadLogs()
  loadStats()
  loadModelStats(modelDistributionSource.value, true)
  window.setTimeout(() => {
    void loadChartData()
  }, 120)
  loadSavedColumns()
  document.addEventListener('click', handleColumnClickOutside)
})
onUnmounted(() => {
  abortController?.abort()
  exportAbortController?.abort()
  document.removeEventListener('click', handleColumnClickOutside)
})

watch(modelDistributionSource, (source) => {
  void loadModelStats(source)
})
</script>
