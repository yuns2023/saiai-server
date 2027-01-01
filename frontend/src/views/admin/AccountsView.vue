<template>
  <AppLayout>
    <TablePageLayout>
      <template #filters>
        <div class="flex flex-wrap-reverse items-start justify-between gap-3">
          <AccountTableFilters
            v-model:searchQuery="params.search"
            :filters="params"
            :groups="groups"
            @update:filters="(newFilters) => Object.assign(params, newFilters)"
            @change="debouncedReload"
            @update:searchQuery="debouncedReload"
          />
          <AccountTableActions
            :loading="loading"
            @refresh="handleManualRefresh"
            @sync="showSync = true"
            @create="showCreate = true"
          >
            <template #after>
              <!-- Auto Refresh Dropdown -->
              <div class="relative" ref="autoRefreshDropdownRef">
                <button
                  @click="
                    showAutoRefreshDropdown = !showAutoRefreshDropdown;
                    showColumnDropdown = false
                  "
                  class="btn btn-secondary px-2 md:px-3"
                  :title="t('admin.accounts.autoRefresh')"
                >
                  <Icon name="refresh" size="sm" :class="[autoRefreshEnabled ? 'animate-spin' : '']" />
                  <span class="hidden md:inline">
                    {{
                      autoRefreshEnabled
                        ? t('admin.accounts.autoRefreshCountdown', { seconds: autoRefreshCountdown })
                        : t('admin.accounts.autoRefresh')
                    }}
                  </span>
                </button>
                <div
                  v-if="showAutoRefreshDropdown"
                  class="absolute right-0 z-50 mt-2 w-56 origin-top-right rounded-lg border border-gray-200 bg-white shadow-lg dark:border-gray-700 dark:bg-gray-800"
                >
                  <div class="p-2">
                    <button
                      @click="setAutoRefreshEnabled(!autoRefreshEnabled)"
                      class="flex w-full items-center justify-between rounded-md px-3 py-2 text-sm text-gray-700 hover:bg-gray-100 dark:text-gray-200 dark:hover:bg-gray-700"
                    >
                      <span>{{ t('admin.accounts.enableAutoRefresh') }}</span>
                      <Icon v-if="autoRefreshEnabled" name="check" size="sm" class="text-primary-500" />
                    </button>
                    <div class="my-1 border-t border-gray-100 dark:border-gray-700"></div>
                    <button
                      v-for="sec in autoRefreshIntervals"
                      :key="sec"
                      @click="setAutoRefreshInterval(sec)"
                      class="flex w-full items-center justify-between rounded-md px-3 py-2 text-sm text-gray-700 hover:bg-gray-100 dark:text-gray-200 dark:hover:bg-gray-700"
                    >
                      <span>{{ autoRefreshIntervalLabel(sec) }}</span>
                      <Icon v-if="autoRefreshIntervalSeconds === sec" name="check" size="sm" class="text-primary-500" />
                    </button>
                  </div>
                </div>
              </div>

              <!-- Error Passthrough Rules -->
              <button
                @click="showErrorPassthrough = true"
                class="btn btn-secondary"
                :title="t('admin.errorPassthrough.title')"
              >
                <Icon name="shield" size="md" class="mr-1.5" />
                <span class="hidden md:inline">{{ t('admin.errorPassthrough.title') }}</span>
              </button>

              <!-- Column Settings Dropdown -->
              <div class="relative" ref="columnDropdownRef">
                <button
                  @click="
                    showColumnDropdown = !showColumnDropdown;
                    showAutoRefreshDropdown = false
                  "
                  class="btn btn-secondary px-2 md:px-3"
                  :title="t('admin.users.columnSettings')"
                >
                  <svg class="h-4 w-4 md:mr-1.5" fill="none" stroke="currentColor" viewBox="0 0 24 24" stroke-width="1.5">
                    <path stroke-linecap="round" stroke-linejoin="round" d="M9 4.5v15m6-15v15m-10.875 0h15.75c.621 0 1.125-.504 1.125-1.125V5.625c0-.621-.504-1.125-1.125-1.125H4.125C3.504 4.5 3 5.004 3 5.625v12.75c0 .621.504 1.125 1.125 1.125z" />
                  </svg>
                  <span class="hidden md:inline">{{ t('admin.users.columnSettings') }}</span>
                </button>
                <!-- Dropdown menu -->
                <div
                  v-if="showColumnDropdown"
                  class="absolute right-0 z-50 mt-2 w-48 origin-top-right rounded-lg border border-gray-200 bg-white shadow-lg dark:border-gray-700 dark:bg-gray-800"
                >
                  <div class="max-h-80 overflow-y-auto p-2">
                    <button
                      v-for="col in toggleableColumns"
                      :key="col.key"
                      @click="toggleColumn(col.key)"
                      class="flex w-full items-center justify-between rounded-md px-3 py-2 text-sm text-gray-700 hover:bg-gray-100 dark:text-gray-200 dark:hover:bg-gray-700"
                    >
                      <span>{{ col.label }}</span>
                      <Icon v-if="isColumnVisible(col.key)" name="check" size="sm" class="text-primary-500" />
                    </button>
                  </div>
                </div>
              </div>
            </template>
            <template #beforeCreate>
              <button @click="showImportData = true" class="btn btn-secondary">
                {{ t('admin.accounts.dataImport') }}
              </button>
              <button @click="openExportDataDialog" class="btn btn-secondary">
                {{ selIds.length ? t('admin.accounts.dataExportSelected') : t('admin.accounts.dataExport') }}
              </button>
            </template>
          </AccountTableActions>
        </div>
        <div
          v-if="hasPendingListSync"
          class="mt-2 flex items-center justify-between rounded-lg border border-amber-200 bg-amber-50 px-3 py-2 text-sm text-amber-800 dark:border-amber-700/40 dark:bg-amber-900/20 dark:text-amber-200"
        >
          <span>{{ t('admin.accounts.listPendingSyncHint') }}</span>
          <button
            class="btn btn-secondary px-2 py-1 text-xs"
            @click="syncPendingListChanges"
          >
            {{ t('admin.accounts.listPendingSyncAction') }}
          </button>
        </div>
      </template>
      <template #table>
        <AccountBulkActionsBar :selected-ids="selIds" @delete="handleBulkDelete" @reset-status="handleBulkResetStatus" @refresh-token="handleBulkRefreshToken" @edit="showBulkEdit = true" @clear="clearSelection" @select-page="selectPage" @toggle-schedulable="handleBulkToggleSchedulable" />
        <div ref="accountTableRef" class="flex min-h-0 flex-1 flex-col overflow-hidden">
        <DataTable
          :columns="cols"
          :data="accounts"
          :loading="loading"
          row-key="id"
          dense
          :estimate-row-height="110"
          default-sort-key="name"
          default-sort-order="asc"
          :sort-storage-key="ACCOUNT_SORT_STORAGE_KEY"
          :server-side-sort="true"
          @sort="handleSort"
        >
          <template #header-select>
            <input
              type="checkbox"
              class="h-4 w-4 cursor-pointer rounded-sm border-gray-300 text-primary-600 focus:ring-primary-500"
              :checked="allVisibleSelected"
              @click.stop
              @change="toggleSelectAllVisible($event)"
            />
          </template>
          <template #cell-select="{ row }">
            <input
              type="checkbox"
              :checked="selIds.includes(row.id)"
              :disabled="isAccountReadOnly(row)"
              @change="toggleSel(row.id)"
              class="rounded-sm border-gray-300 text-primary-600 focus:ring-primary-500 disabled:cursor-not-allowed disabled:opacity-40"
            />
          </template>
          <template #cell-name="{ row, value }">
            <div class="flex w-48 flex-col gap-0.5 whitespace-normal [overflow-wrap:anywhere]">
              <div class="flex items-start gap-1">
                <span class="line-clamp-2 font-medium text-gray-900 dark:text-white" :title="value">{{ value }}</span>
                <button
                  type="button"
                  class="shrink-0 rounded-sm px-1 font-mono text-[11px] leading-5 text-gray-400 hover:bg-gray-100 hover:text-primary-600 dark:text-gray-500 dark:hover:bg-dark-700 dark:hover:text-primary-400"
                  :title="`Copy account ID ${row.id}`"
                  @click="copyAccountId(row.id)"
                >
                  #{{ row.id }}
                </button>
              </div>
              <div class="flex flex-wrap items-center gap-1">
                <PlatformTypeBadge :platform="row.platform" :type="row.type" :plan-type="row.credentials?.plan_type" :privacy-mode="row.extra?.privacy_mode" />
                <span
                  v-if="row.extra?.claude_oauth_carpool_users_only === true"
                  class="inline-block rounded-sm bg-indigo-50 px-1.5 py-0.5 text-[10px] font-medium text-indigo-700 dark:bg-indigo-900/30 dark:text-indigo-300"
                  :title="t('admin.accounts.allowLists.badgeTitle', { users: row.carpool_user_ids?.length ?? 0, keys: row.carpool_api_keys?.length ?? 0 })"
                  data-testid="account-allow-badge"
                >
                  {{ t('admin.accounts.allowLists.badge', { users: row.carpool_user_ids?.length ?? 0, keys: row.carpool_api_keys?.length ?? 0 }) }}
                </span>
                <span
                  v-if="(row.denied_user_count ?? 0) > 0 || (row.denied_api_key_count ?? 0) > 0"
                  class="inline-block rounded-sm bg-red-50 px-1.5 py-0.5 text-[10px] font-medium text-red-700 dark:bg-red-900/30 dark:text-red-300"
                  :title="t('admin.accounts.denyLists.badgeTitle', { users: row.denied_user_count ?? 0, keys: row.denied_api_key_count ?? 0 })"
                  data-testid="account-deny-badge"
                >
                  {{ t('admin.accounts.denyLists.badge', { users: row.denied_user_count ?? 0, keys: row.denied_api_key_count ?? 0 }) }}
                </span>
              </div>
              <span
                v-if="row.extra?.email_address"
                class="text-xs text-gray-500 dark:text-gray-400"
                :title="row.extra.email_address"
              >
                {{ row.extra.email_address }}
              </span>
              <div
                v-if="row.owner_user_id"
                class="text-xs text-gray-500 dark:text-gray-400"
                :title="row.owner_email ? `${t('admin.accounts.columns.owner')}: ${row.owner_email} #${row.owner_user_id}` : undefined"
                data-testid="account-owner"
              >
                {{ t('admin.accounts.columns.owner') }}: {{ row.owner_email || '' }} <span class="text-gray-400 dark:text-dark-500">#{{ row.owner_user_id }}</span>
              </div>
              <AccountHostedBadges :account="row" />
              <AccountClientOSRoutingBadge :account="row" />
            </div>
          </template>
          <template #cell-notes="{ value }">
            <span v-if="value" :title="value" class="block max-w-xs truncate text-sm text-gray-600 dark:text-gray-300">{{ value }}</span>
            <span v-else class="text-sm text-gray-400 dark:text-dark-500">-</span>
          </template>
          <template #cell-capacity="{ row }">
            <AccountCapacityCell :account="row" />
          </template>
          <template #cell-schedulable="{ row }">
            <div class="flex items-center gap-2">
            <button data-testid="schedulable-toggle" @click="handleToggleSchedulable(row)" :disabled="togglingSchedulable === row.id || isAccountReadOnly(row)" class="relative inline-flex h-5 w-9 flex-shrink-0 cursor-pointer rounded-full border-2 border-transparent transition-colors duration-200 ease-in-out focus:outline-hidden focus:ring-2 focus:ring-primary-500 focus:ring-offset-2 disabled:cursor-not-allowed disabled:opacity-50 dark:focus:ring-offset-dark-800" :class="[row.schedulable ? 'bg-primary-500 hover:bg-primary-600' : 'bg-gray-200 hover:bg-gray-300 dark:bg-dark-600 dark:hover:bg-dark-500']" :title="row.schedulable ? t('admin.accounts.schedulableEnabled') : t('admin.accounts.schedulableDisabled')">
              <span class="pointer-events-none inline-block h-4 w-4 transform rounded-full bg-white shadow-sm ring-0 transition duration-200 ease-in-out" :class="[row.schedulable ? 'translate-x-4' : 'translate-x-0']" />
            </button>
            <AccountStatusIndicator :account="row" @show-temp-unsched="handleShowTempUnsched" />
            </div>
          </template>
          <template #cell-today_stats="{ row }">
            <AccountTodayStatsCell
              :stats="todayStatsByAccountId[String(row.id)] ?? null"
              :loading="todayStatsLoading"
              :error="todayStatsError"
            />
          </template>
          <template #cell-groups="{ row }">
            <AccountGroupsCell :groups="row.groups" :market-listing="row.market_listing" :group-catalog="groups" show-all />
          </template>
          <template #cell-usage="{ row }">
            <AccountUsageCell
              :account="row"
              :today-stats="todayStatsByAccountId[String(row.id)] ?? null"
              :today-stats-loading="todayStatsLoading"
              :manual-refresh-token="usageManualRefreshToken"
            />
          </template>
          <template #cell-proxy="{ row }">
            <div v-if="row.proxy" class="min-w-0" :title="proxyAddress(row.proxy)" data-testid="account-proxy-cell">
              <div class="truncate font-mono text-sm text-gray-700 dark:text-gray-300" data-testid="account-proxy-address">{{ proxyAddress(row.proxy) }}</div>
              <div class="truncate text-xs text-gray-500 dark:text-gray-400">
                {{ row.proxy.name }}<template v-if="row.proxy.country_code"> ({{ row.proxy.country_code }})</template>
              </div>
            </div>
            <span v-else class="text-sm text-gray-400 dark:text-dark-500">-</span>
          </template>
          <template #cell-rate_multiplier="{ row }">
            <span class="text-sm font-mono text-gray-700 dark:text-gray-300">
              {{ (row.rate_multiplier ?? 1).toFixed(2) }}x
            </span>
          </template>
          <template #cell-priority="{ value }">
            <span class="text-sm text-gray-700 dark:text-gray-300">{{ value }}</span>
          </template>
          <template #cell-last_used_at="{ row }">
            <div class="flex flex-col items-start gap-0.5 text-xs">
              <span class="text-gray-500 dark:text-dark-400" :title="accountLastUsedTitle(row)">{{ formatAccountLastUsed(row) }}</span>
              <span v-if="row.expires_at" class="text-gray-400 dark:text-dark-500" :title="t('admin.accounts.columns.expiresAt')">
                {{ t('admin.accounts.expiresShort') }} {{ formatExpiresAt(row.expires_at) }}
              </span>
              <div v-if="isExpired(row.expires_at) || (row.auto_pause_on_expired && row.expires_at)" class="flex items-center gap-1">
                <span
                  v-if="isExpired(row.expires_at)"
                  class="inline-flex items-center rounded-md bg-amber-100 px-1.5 py-0.5 text-[10px] font-medium text-amber-700 dark:bg-amber-900/30 dark:text-amber-300"
                >
                  {{ t('admin.accounts.expired') }}
                </span>
                <span
                  v-if="row.auto_pause_on_expired && row.expires_at"
                  class="inline-flex items-center rounded-md bg-emerald-100 px-1.5 py-0.5 text-[10px] font-medium text-emerald-700 dark:bg-emerald-900/30 dark:text-emerald-300"
                >
                  {{ t('admin.accounts.autoPauseOnExpired') }}
                </span>
              </div>
            </div>
          </template>
          <template #cell-actions="{ row }">
            <div class="flex items-center gap-1">
              <button v-if="!isAccountReadOnly(row)" @click="handleEdit(row)" class="flex flex-col items-center gap-0.5 rounded-lg p-1.5 text-gray-500 transition-colors hover:bg-gray-100 hover:text-primary-600 dark:hover:bg-dark-700 dark:hover:text-primary-400">
                <svg class="h-4 w-4" fill="none" stroke="currentColor" viewBox="0 0 24 24" stroke-width="1.5"><path stroke-linecap="round" stroke-linejoin="round" d="M16.862 4.487l1.687-1.688a1.875 1.875 0 112.652 2.652L10.582 16.07a4.5 4.5 0 01-1.897 1.13L6 18l.8-2.685a4.5 4.5 0 011.13-1.897l8.932-8.931zm0 0L19.5 7.125M18 14v4.75A2.25 2.25 0 0115.75 21H5.25A2.25 2.25 0 013 18.75V8.25A2.25 2.25 0 015.25 6H10" /></svg>
                <span class="text-xs">{{ t('common.edit') }}</span>
              </button>
              <button v-if="isAccountDeletable(row)" @click="handleDelete(row)" class="flex flex-col items-center gap-0.5 rounded-lg p-1.5 text-gray-500 transition-colors hover:bg-red-50 hover:text-red-600 dark:hover:bg-red-900/20 dark:hover:text-red-400">
                <svg class="h-4 w-4" fill="none" stroke="currentColor" viewBox="0 0 24 24" stroke-width="1.5"><path stroke-linecap="round" stroke-linejoin="round" d="M14.74 9l-.346 9m-4.788 0L9.26 9m9.968-3.21c.342.052.682.107 1.022.166m-1.022-.165L18.16 19.673a2.25 2.25 0 01-2.244 2.077H8.084a2.25 2.25 0 01-2.244-2.077L4.772 5.79m14.456 0a48.108 48.108 0 00-3.478-.397m-12 .562c.34-.059.68-.114 1.022-.165m0 0a48.11 48.11 0 013.478-.397m7.5 0v-.916c0-1.18-.91-2.164-2.09-2.201a51.964 51.964 0 00-3.32 0c-1.18.037-2.09 1.022-2.09 2.201v.916m7.5 0a48.667 48.667 0 00-7.5 0" /></svg>
                <span class="text-xs">{{ t('common.delete') }}</span>
              </button>
              <button @click="openMenu(row, $event)" class="flex flex-col items-center gap-0.5 rounded-lg p-1.5 text-gray-500 transition-colors hover:bg-gray-100 hover:text-gray-900 dark:hover:bg-dark-700 dark:hover:text-white">
                <svg class="h-4 w-4" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="1.5"><path stroke-linecap="round" stroke-linejoin="round" d="M6.75 12a.75.75 0 11-1.5 0 .75.75 0 011.5 0zM12.75 12a.75.75 0 11-1.5 0 .75.75 0 011.5 0zM18.75 12a.75.75 0 11-1.5 0 .75.75 0 011.5 0z" /></svg>
                <span class="text-xs">{{ t('common.more') }}</span>
              </button>
            </div>
          </template>
        </DataTable>
        </div>
      </template>
      <template #pagination><Pagination v-if="pagination.total > 0" :page="pagination.page" :total="pagination.total" :page-size="pagination.page_size" @update:page="handlePageChange" @update:pageSize="handlePageSizeChange" /></template>
    </TablePageLayout>
    <CreateAccountModal :show="showCreate" :proxies="proxies" :groups="groups" :groups-loaded="groupsLoaded" :groups-load-state="groupsLoadState" @close="showCreate = false" @created="reload" @owner-assign="handleOwnerAssign" />
    <EditAccountModal :show="showEdit" :account="edAcc" :proxies="proxies" :groups="groups" :groups-load-state="groupsLoadState" @close="closeEditModal" @updated="handleAccountUpdated" @save-failed="handleEditSaveFailed" @owner-assign="handleOwnerAssign" />
    <HostedOwnerAssignDialog :requests="ownerAssignRequests" @close="closeOwnerAssign" @updated="handleOwnerUpdated" />
    <ReAuthAccountModal :show="showReAuth" :account="reAuthAcc" @close="closeReAuthModal" @reauthorized="handleAccountUpdated" @reauthorized-reload="handleAccountReloadRequired" />
    <AccountStatsModal :show="showStats" :account="statsAcc" @close="closeStatsModal" />
    <AccountActionMenu :show="menu.show" :account="menu.acc" :position="menu.pos" @close="menu.show = false" @stats="handleViewStats" @reauth="handleReAuth" @refresh-token="handleRefresh" @recover-state="handleRecoverState" @clear-quota-snapshot="handleClearQuotaSnapshot" @quota-window-restart="handleQuotaWindowRestart" @reset-quota="handleResetQuota" @codex-reset="handleCodexReset" @set-owner="handleSetOwner" @market="handleMarket" @plan-kind="handlePlanKind" />
    <AccountOwnerModal :show="showOwner" :account="ownerAcc" @close="closeOwnerModal" @updated="handleOwnerUpdated" />
    <AccountMarketModal :show="showMarket" :account="marketAcc" @close="closeMarketModal" @updated="handleMarketUpdated" />
    <AccountPlanKindModal :show="showPlanKind" :account="planKindAcc" @close="closePlanKindModal" @updated="handlePlanKindUpdated" />
    <CodexResetModal :show="showCodexReset" :account="codexResetAcc" @close="showCodexReset = false" @updated="reload" />
    <QuotaWindowRestartModal :show="showQuotaWindowRestart" :account="quotaWindowRestartAcc" @close="showQuotaWindowRestart = false" @updated="usageManualRefreshToken += 1" />
    <SyncFromCrsModal :show="showSync" @close="showSync = false" @synced="reload" />
    <ImportDataModal :show="showImportData" @close="showImportData = false" @imported="handleDataImported" />
    <BulkEditAccountModal :show="showBulkEdit" :account-ids="selIds" :selected-platforms="selPlatforms" :selected-types="selTypes" :proxies="proxies" :groups="groups" :groups-load-state="groupsLoadState" :has-unavailable-antigravity-groups="hasUnavailableAntigravityGroups" :validate-selection="validateBulkSelection" @close="showBulkEdit = false" @updated="handleBulkUpdated" @ambiguous="handleBulkAmbiguous" />
    <TempUnschedStatusModal :show="showTempUnsched" :account="tempUnschedAcc" @close="showTempUnsched = false" @reset="handleTempUnschedReset" />
    <ConfirmDialog :show="showDeleteDialog" :title="t('admin.accounts.deleteAccount')" :message="t('admin.accounts.deleteConfirm', { name: deletingAcc?.name })" :confirm-text="t('common.delete')" :cancel-text="t('common.cancel')" :danger="true" @confirm="confirmDelete" @cancel="showDeleteDialog = false" />
    <ConfirmDialog :show="showClearQuotaSnapshotDialog" :title="t('admin.accounts.clearQuotaSnapshot')" :message="t('admin.accounts.clearQuotaSnapshotConfirm', { name: quotaSnapshotAcc?.name })" :confirm-text="t('admin.accounts.clearQuotaSnapshot')" :cancel-text="t('common.cancel')" @confirm="confirmClearQuotaSnapshot" @cancel="closeClearQuotaSnapshotDialog" />
    <ConfirmDialog :show="showExportDataDialog" :title="t('admin.accounts.dataExport')" :message="t('admin.accounts.dataExportConfirmMessage')" :confirm-text="t('admin.accounts.dataExportConfirm')" :cancel-text="t('common.cancel')" @confirm="handleExportData" @cancel="showExportDataDialog = false">
      <label class="flex items-center gap-2 text-sm text-gray-700 dark:text-gray-300">
        <input type="checkbox" class="h-4 w-4 rounded-sm border-gray-300 text-primary-600 focus:ring-primary-500" v-model="includeProxyOnExport" />
        <span>{{ t('admin.accounts.dataExportIncludeProxies') }}</span>
      </label>
    </ConfirmDialog>
    <ErrorPassthroughRulesModal :show="showErrorPassthrough" @close="showErrorPassthrough = false" />
  </AppLayout>
</template>

<script setup lang="ts">
import { ref, reactive, computed, nextTick, onMounted, onUnmounted, toRaw, watch } from 'vue'
import { useIntervalFn } from '@vueuse/core'
import { useI18n } from 'vue-i18n'
import { useAppStore } from '@/stores/app'
import { useAuthStore } from '@/stores/auth'
import { adminAPI } from '@/api/admin'
import { useTableLoader } from '@/composables/useTableLoader'
import { DEFAULT_ACCOUNT_LIST_SORT, normalizeAccountListSort, readPersistedAccountListSort, type AccountSortOrder } from '@/utils/accountListSort'
import { useSwipeSelect } from '@/composables/useSwipeSelect'
import { useTableSelection } from '@/composables/useTableSelection'
import { useClipboard } from '@/composables/useClipboard'
import AppLayout from '@/components/layout/AppLayout.vue'
import TablePageLayout from '@/components/layout/TablePageLayout.vue'
import DataTable from '@/components/common/DataTable.vue'
import { clearAccountUsageCache, invalidateAccountUsage } from '@/utils/accountUsageCache'
import Pagination from '@/components/common/Pagination.vue'
import ConfirmDialog from '@/components/common/ConfirmDialog.vue'
import { CreateAccountModal, EditAccountModal, BulkEditAccountModal, SyncFromCrsModal, TempUnschedStatusModal } from '@/components/account'
import AccountTableActions from '@/components/admin/account/AccountTableActions.vue'
import AccountTableFilters from '@/components/admin/account/AccountTableFilters.vue'
import AccountBulkActionsBar from '@/components/admin/account/AccountBulkActionsBar.vue'
import AccountActionMenu from '@/components/admin/account/AccountActionMenu.vue'
import CodexResetModal from '@/components/admin/account/CodexResetModal.vue'
import QuotaWindowRestartModal from '@/components/admin/account/QuotaWindowRestartModal.vue'
import ImportDataModal from '@/components/admin/account/ImportDataModal.vue'
import ReAuthAccountModal from '@/components/admin/account/ReAuthAccountModal.vue'
import AccountStatsModal from '@/components/admin/account/AccountStatsModal.vue'
import AccountOwnerModal from '@/components/admin/account/AccountOwnerModal.vue'
import AccountMarketModal from '@/components/admin/account/AccountMarketModal.vue'
import AccountPlanKindModal from '@/components/admin/account/AccountPlanKindModal.vue'
import AccountStatusIndicator from '@/components/account/AccountStatusIndicator.vue'
import AccountUsageCell from '@/components/account/AccountUsageCell.vue'
import AccountTodayStatsCell from '@/components/account/AccountTodayStatsCell.vue'
import AccountGroupsCell from '@/components/account/AccountGroupsCell.vue'
import HostedOwnerAssignDialog from '@/components/admin/account/HostedOwnerAssignDialog.vue'
import type { HostedOwnerAssignRequest } from '@/utils/hostedOwnerPrompt'
import AccountCapacityCell from '@/components/account/AccountCapacityCell.vue'
import AccountHostedBadges from '@/components/account/AccountHostedBadges.vue'
import AccountClientOSRoutingBadge from '@/components/account/AccountClientOSRoutingBadge.vue'
import PlatformTypeBadge from '@/components/common/PlatformTypeBadge.vue'
import Icon from '@/components/icons/Icon.vue'
import ErrorPassthroughRulesModal from '@/components/admin/ErrorPassthroughRulesModal.vue'
import { buildOpenAIUsageRefreshKey } from '@/utils/accountUsageRefresh'
import { formatDateTime, formatRelativeTime } from '@/utils/format'
import type { AccountOwnerResult } from '@/api/admin/accounts'
import type { AdminMarketListingView } from '@/api/admin/market'
import { proxyAddress } from '@/utils/proxyAddress'
import type { Account, AccountWritablePlatform, AccountType, PlatformValue, Proxy as AccountProxy, AdminGroup, WindowStats } from '@/types'
import {
  antigravityPlatformEnabled,
  grokPlatformEnabled,
  isAntigravityAccountBindableGroup,
  isAntigravityAccountManageable,
  isGroupWritablePlatform,
  isManageableAccount,
  isSupportedPlatform
} from '@/utils/platforms'
import { supportsMarketTier } from '@/utils/market'
import { supportsPlanKindPlatform } from '@/utils/planKind'
import {
  forceAntigravityPlatformDisabled,
  loadAntigravityPlatformSwitch,
  refreshAntigravityPlatformSwitch
} from '@/composables/useAntigravitySwitch'
import {
  forceGrokPlatformDisabled,
  loadGrokPlatformSwitch,
  refreshGrokPlatformSwitch
} from '@/composables/useGrokSwitch'
import { extractErrorReason, localizeAntigravityError } from '@/api/admin/antigravity'
import { extractGrokErrorReason, localizeGrokError } from '@/api/admin/grok'
import { isDefiniteRejection } from '@/utils/writeOutcome'

const { t } = useI18n()
const appStore = useAppStore()
const authStore = useAuthStore()
const { copyToClipboard } = useClipboard()

const proxies = ref<AccountProxy[]>([])
const groups = ref<AdminGroup[]>([])
const groupsLoadState = ref<'loading' | 'loaded' | 'failed'>('loading')
const groupsLoaded = computed(() => groupsLoadState.value === 'loaded')
const accountTableRef = ref<HTMLElement | null>(null)

interface SelectedAccountMeta {
  platform: PlatformValue
  type: AccountType
  agyV2: boolean
  status: Account['status']
  groupIds: number[] | null
}
const selectedAccountsMeta = ref<Map<number, SelectedAccountMeta>>(new Map())

const toSelectedMeta = (account: Account): SelectedAccountMeta => ({
  platform: account.platform,
  type: account.type,
  agyV2: (account.credentials as Record<string, unknown> | undefined)?.agy_v2 === true,
  status: account.status,
  groupIds: Array.isArray(account.group_ids) ? [...account.group_ids] : null
})

const isMetaManageable = (meta: SelectedAccountMeta | undefined): boolean => {
  if (!meta) return false
  return isManageableAccount({
    platform: meta.platform,
    type: meta.type,
    credentials: { agy_v2: meta.agyV2 }
  })
}

const syncSelectedMetaFromRows = (rows: Account[]) => {
  if (selectedAccountsMeta.value.size === 0 && selIds.value.length === 0) return
  const next = new Map(selectedAccountsMeta.value)
  for (const row of rows) {
    if (next.has(row.id) || selIds.value.includes(row.id)) {
      next.set(row.id, toSelectedMeta(row))
    }
  }
  const idSet = new Set(selIds.value)
  for (const id of [...next.keys()]) {
    if (!idSet.has(id)) next.delete(id)
  }
  selectedAccountsMeta.value = next
}

const selPlatforms = computed<AccountWritablePlatform[]>(() => {
  const platforms = new Set<AccountWritablePlatform>()
  for (const id of selIds.value) {
    const meta = selectedAccountsMeta.value.get(id)
    if (!meta) continue
    if (isSupportedPlatform(meta.platform)) {
      platforms.add(meta.platform)
    } else if (meta.platform === 'antigravity' && isMetaManageable(meta)) {
      platforms.add('antigravity')
    }
  }
  return [...platforms]
})
const selTypes = computed<AccountType[]>(() => {
  const types = new Set<AccountType>()
  for (const id of selIds.value) {
    const meta = selectedAccountsMeta.value.get(id)
    if (meta) types.add(meta.type)
  }
  return [...types]
})
const hasUnavailableAntigravityGroups = computed(() => {
  if (groupsLoadState.value !== 'loaded') return true
  const availableSelfUseIds = new Set(
    groups.value.filter(isAntigravityAccountBindableGroup).map(g => g.id)
  )
  for (const id of selIds.value) {
    const meta = selectedAccountsMeta.value.get(id)
    if (!meta || meta.platform !== 'antigravity') continue
    if (meta.groupIds === null) return true
    if (meta.groupIds.some(gid => !availableSelfUseIds.has(gid))) return true
  }
  return false
})
const isBulkSelectionValid = (ids: number[]): boolean => {
  if (ids.length === 0) return false
  for (const id of ids) {
    const meta = selectedAccountsMeta.value.get(id)
    if (!meta || !isMetaManageable(meta)) return false
  }
  return true
}
const validateBulkSelection = (ids: number[]) => isBulkSelectionValid(ids)
const snapshotSelection = () => {
  const ids = [...selIds.value]
  const metas = new Map<number, SelectedAccountMeta>()
  for (const id of ids) {
    const meta = selectedAccountsMeta.value.get(id)
    if (meta) metas.set(id, { ...meta, groupIds: meta.groupIds ? [...meta.groupIds] : null })
  }
  const platforms = [...selPlatforms.value]
  const types = [...selTypes.value]
  return { ids, metas, platforms, types }
}
const selectedAntigravityIdsFrom = (ids: number[], metas?: Map<number, SelectedAccountMeta>) => {
  const source = metas ?? selectedAccountsMeta.value
  return ids.filter(id => source.get(id)?.platform === 'antigravity')
}
const invalidateUsageForAntigravityIds = (ids: number[], metas?: Map<number, SelectedAccountMeta>) => {
  for (const id of selectedAntigravityIdsFrom(ids, metas)) {
    invalidateAccountUsage(id)
  }
}
const showCreate = ref(false)
const showEdit = ref(false)
const showSync = ref(false)
const showImportData = ref(false)
const showExportDataDialog = ref(false)
const includeProxyOnExport = ref(true)
const showBulkEdit = ref(false)
const showTempUnsched = ref(false)
const showDeleteDialog = ref(false)
const showClearQuotaSnapshotDialog = ref(false)
const showCodexReset = ref(false)
const showQuotaWindowRestart = ref(false)
const quotaWindowRestartAcc = ref<Account | null>(null)
const codexResetAcc = ref<Account | null>(null)
const showReAuth = ref(false)
const showStats = ref(false)
const showErrorPassthrough = ref(false)
const showOwner = ref(false)
const ownerAcc = ref<Account | null>(null)
const showMarket = ref(false)
const marketAcc = ref<Account | null>(null)
const showPlanKind = ref(false)
const planKindAcc = ref<Account | null>(null)
const edAcc = ref<Account | null>(null)
const tempUnschedAcc = ref<Account | null>(null)
const deletingAcc = ref<Account | null>(null)
const quotaSnapshotAcc = ref<Account | null>(null)
const reAuthAcc = ref<Account | null>(null)
const statsAcc = ref<Account | null>(null)
const togglingSchedulable = ref<number | null>(null)
const menu = reactive<{show:boolean, acc:Account|null, pos:{top:number, left:number}|null}>({ show: false, acc: null, pos: null })
const exportingData = ref(false)

// Column settings
const showColumnDropdown = ref(false)
const columnDropdownRef = ref<HTMLElement | null>(null)
const hiddenColumns = reactive<Set<string>>(new Set())
const DEFAULT_HIDDEN_COLUMNS = ['today_stats', 'proxy', 'notes', 'priority', 'rate_multiplier']
const HIDDEN_COLUMNS_KEY = 'account-hidden-columns'

// Sorting settings
const ACCOUNT_SORT_STORAGE_KEY = 'account-table-sort'

// Auto refresh settings
const showAutoRefreshDropdown = ref(false)
const autoRefreshDropdownRef = ref<HTMLElement | null>(null)
const AUTO_REFRESH_STORAGE_KEY = 'account-auto-refresh'
const autoRefreshIntervals = [5, 10, 15, 30] as const
const autoRefreshEnabled = ref(false)
const autoRefreshIntervalSeconds = ref<(typeof autoRefreshIntervals)[number]>(30)
const autoRefreshCountdown = ref(0)
const autoRefreshETag = ref<string | null>(null)
const autoRefreshFetching = ref(false)
const AUTO_REFRESH_SILENT_WINDOW_MS = 15000
const autoRefreshSilentUntil = ref(0)
const hasPendingListSync = ref(false)
const todayStatsByAccountId = ref<Record<string, WindowStats>>({})
const todayStatsLoading = ref(false)
const todayStatsError = ref<string | null>(null)
const todayStatsReqSeq = ref(0)
const pendingTodayStatsRefresh = ref(false)
const usageManualRefreshToken = ref(0)
// The refresh token restarts at 0 on every visit; drop the previous visit's
// usage results so they are not reused.
clearAccountUsageCache()

const buildDefaultTodayStats = (): WindowStats => ({
  requests: 0,
  tokens: 0,
  cost: 0,
  standard_cost: 0,
  user_cost: 0
})

const refreshTodayStatsBatch = async () => {
  // Why this checks both columns:
  // - today_stats column shows dedicated today's metrics.
  // - usage column also embeds today's stats for Key/Bedrock rows.
  // So we only skip fetching when BOTH columns are hidden.
  if (hiddenColumns.has('today_stats') && hiddenColumns.has('usage')) {
    todayStatsLoading.value = false
    todayStatsError.value = null
    return
  }

  const accountIDs = accounts.value.map(account => account.id)
  const reqSeq = ++todayStatsReqSeq.value
  if (accountIDs.length === 0) {
    todayStatsByAccountId.value = {}
    todayStatsError.value = null
    todayStatsLoading.value = false
    return
  }

  todayStatsLoading.value = true
  todayStatsError.value = null

  try {
    const result = await adminAPI.accounts.getBatchTodayStats(accountIDs)
    if (reqSeq !== todayStatsReqSeq.value) return
    const serverStats = result.stats ?? {}
    const nextStats: Record<string, WindowStats> = {}
    for (const accountID of accountIDs) {
      const key = String(accountID)
      nextStats[key] = serverStats[key] ?? buildDefaultTodayStats()
    }
    todayStatsByAccountId.value = nextStats
  } catch (error) {
    if (reqSeq !== todayStatsReqSeq.value) return
    todayStatsError.value = 'Failed'
    console.error('Failed to load account today stats:', error)
  } finally {
    if (reqSeq === todayStatsReqSeq.value) {
      todayStatsLoading.value = false
    }
  }
}

const autoRefreshIntervalLabel = (sec: number) => {
  if (sec === 5) return t('admin.accounts.refreshInterval5s')
  if (sec === 10) return t('admin.accounts.refreshInterval10s')
  if (sec === 15) return t('admin.accounts.refreshInterval15s')
  if (sec === 30) return t('admin.accounts.refreshInterval30s')
  return `${sec}s`
}

const loadSavedColumns = () => {
  try {
    const saved = localStorage.getItem(HIDDEN_COLUMNS_KEY)
    if (saved) {
      const parsed = JSON.parse(saved) as string[]
      parsed.forEach(key => {
        hiddenColumns.add(key)
      })
    } else {
      DEFAULT_HIDDEN_COLUMNS.forEach(key => {
        hiddenColumns.add(key)
      })
    }
  } catch (e) {
    console.error('Failed to load saved columns:', e)
    DEFAULT_HIDDEN_COLUMNS.forEach(key => {
      hiddenColumns.add(key)
    })
  }
}

const saveColumnsToStorage = () => {
  try {
    localStorage.setItem(HIDDEN_COLUMNS_KEY, JSON.stringify([...hiddenColumns]))
  } catch (e) {
    console.error('Failed to save columns:', e)
  }
}

const loadSavedAutoRefresh = () => {
  try {
    const saved = localStorage.getItem(AUTO_REFRESH_STORAGE_KEY)
    if (!saved) return
    const parsed = JSON.parse(saved) as { enabled?: boolean; interval_seconds?: number }
    autoRefreshEnabled.value = parsed.enabled === true
    const interval = Number(parsed.interval_seconds)
    if (autoRefreshIntervals.includes(interval as any)) {
      autoRefreshIntervalSeconds.value = interval as any
    }
  } catch (e) {
    console.error('Failed to load saved auto refresh settings:', e)
  }
}

const saveAutoRefreshToStorage = () => {
  try {
    localStorage.setItem(
      AUTO_REFRESH_STORAGE_KEY,
      JSON.stringify({
        enabled: autoRefreshEnabled.value,
        interval_seconds: autoRefreshIntervalSeconds.value
      })
    )
  } catch (e) {
    console.error('Failed to save auto refresh settings:', e)
  }
}

if (typeof window !== 'undefined') {
  loadSavedColumns()
  loadSavedAutoRefresh()
}

const setAutoRefreshEnabled = (enabled: boolean) => {
  autoRefreshEnabled.value = enabled
  saveAutoRefreshToStorage()
  if (enabled) {
    autoRefreshCountdown.value = autoRefreshIntervalSeconds.value
    resumeAutoRefresh()
  } else {
    pauseAutoRefresh()
    autoRefreshCountdown.value = 0
  }
}

const setAutoRefreshInterval = (seconds: (typeof autoRefreshIntervals)[number]) => {
  autoRefreshIntervalSeconds.value = seconds
  saveAutoRefreshToStorage()
  if (autoRefreshEnabled.value) {
    autoRefreshCountdown.value = seconds
  }
}

const toggleColumn = (key: string) => {
  const wasHidden = hiddenColumns.has(key)
  if (hiddenColumns.has(key)) {
    hiddenColumns.delete(key)
  } else {
    hiddenColumns.add(key)
  }
  saveColumnsToStorage()
  if ((key === 'today_stats' || key === 'usage') && wasHidden) {
    refreshTodayStatsBatch().catch((error) => {
      console.error('Failed to load account today stats after showing column:', error)
    })
  }
}

const isColumnVisible = (key: string) => !hiddenColumns.has(key)

// Read-only accounts: retired / unknown platforms, or unmanageable / disabled-switch Antigravity rows.
const isAccountReadOnly = (account: Account | null | undefined) => !isManageableAccount(account)
const isAccountDeletable = (account: Account | null | undefined) => {
  if (!account) return false
  return account.platform === 'antigravity' ? isAntigravityAccountManageable(account) : true
}

const {
  items: accounts,
  loading,
  params,
  pagination,
  load: baseLoad,
  reload: baseReload,
  debouncedReload: baseDebouncedReload,
  handlePageChange: baseHandlePageChange,
  handlePageSizeChange: baseHandlePageSizeChange
} = useTableLoader<Account, any>({
  fetchFn: adminAPI.accounts.list,
  // owner_user_id stays undefined (not sent) unless a positive user ID is entered.
  // sort_by/sort_order are set from the persisted header sort before the
  // first load (onMounted) and on every header click (handleSort).
  initialParams: { platform: '', type: '', status: '', group: '', search: '', owner_user_id: undefined, ...DEFAULT_ACCOUNT_LIST_SORT }
})

const selectableAccounts = computed(() => accounts.value.filter((account) => !isAccountReadOnly(account)))
const visibleAccountsById = computed(() => new Map(accounts.value.map((account) => [account.id, account])))

const {
  selectedIds: selIds,
  allVisibleSelected,
  isSelected,
  setSelectedIds: setSelectedIdsUnchecked,
  select: selectUnchecked,
  deselect: deselectUnchecked,
  clear: clearSelectionUnchecked,
  removeMany: removeSelectedAccountsUnchecked,
  toggleVisible: toggleVisibleUnchecked,
  selectVisible: selectPageUnchecked
} = useTableSelection<Account>({
  rows: selectableAccounts,
  getId: (account) => account.id
})

const isSelectableById = (id: number): boolean => {
  const row = visibleAccountsById.value.get(id)
  if (row) return !isAccountReadOnly(row)
  return isMetaManageable(selectedAccountsMeta.value.get(id))
}

const setSelectedIds = (ids: number[]) => {
  const eligible = ids.filter(isSelectableById)
  const nextMeta = new Map<number, SelectedAccountMeta>()
  for (const id of eligible) {
    const row = visibleAccountsById.value.get(id)
    if (row) nextMeta.set(id, toSelectedMeta(row))
    else {
      const existing = selectedAccountsMeta.value.get(id)
      if (existing) nextMeta.set(id, existing)
    }
  }
  selectedAccountsMeta.value = nextMeta
  setSelectedIdsUnchecked(eligible)
}
const select = (id: number) => {
  if (!isSelectableById(id)) return
  const row = visibleAccountsById.value.get(id)
  if (row) {
    const next = new Map(selectedAccountsMeta.value)
    next.set(id, toSelectedMeta(row))
    selectedAccountsMeta.value = next
  }
  selectUnchecked(id)
}
const deselect = (id: number) => {
  if (selectedAccountsMeta.value.has(id)) {
    const next = new Map(selectedAccountsMeta.value)
    next.delete(id)
    selectedAccountsMeta.value = next
  }
  deselectUnchecked(id)
}
const toggleSel = (id: number) => {
  if (isSelected(id)) {
    deselect(id)
    return
  }
  select(id)
}
const clearSelection = () => {
  selectedAccountsMeta.value = new Map()
  clearSelectionUnchecked()
}
const removeSelectedAccounts = (ids: number[]) => {
  if (ids.length === 0) return
  const next = new Map(selectedAccountsMeta.value)
  for (const id of ids) next.delete(id)
  selectedAccountsMeta.value = next
  removeSelectedAccountsUnchecked(ids)
}
const toggleVisible = (checked: boolean) => {
  toggleVisibleUnchecked(checked)
  syncSelectedMetaFromRows(accounts.value)
}
const selectPage = () => {
  selectPageUnchecked()
  syncSelectedMetaFromRows(accounts.value)
}

useSwipeSelect(accountTableRef, {
  isSelected,
  select,
  deselect
})

// Bumped by every full list load (sort, filter, page change); an incremental
// refresh started under an older generation discards its response so it can
// never overwrite the newer order or page.
let listGeneration = 0
let autoRefreshPollGen = 0
// Monotonic per-account patch generations (never reset/reused across list reloads).
let nextPatchGen = 0
let globalPatchFloor = 0
const accountPatchGen = new Map<number, number>()
const bumpAccountPatchGen = (id: number): number => {
  const next = ++nextPatchGen
  accountPatchGen.set(id, next)
  return next
}
const currentAccountPatchGen = (id: number): number =>
  Math.max(accountPatchGen.get(id) ?? 0, globalPatchFloor)
const invalidateAllPatchGens = () => {
  globalPatchFloor = ++nextPatchGen
}

// Invalidate only incremental auto-refresh polling (e.g. for single-account writes)
// without disturbing unrelated accounts' in-flight getById reconciliations.
const invalidateAutoRefreshPoll = () => {
  autoRefreshETag.value = null
  autoRefreshPollGen += 1
}

const resetAutoRefreshCache = () => {
  invalidateAutoRefreshPoll()
  listGeneration += 1
  invalidateAllPatchGens()
}

const reconcileSelectionAndDialogsWithRows = (rows: Account[]) => {
  syncSelectedMetaFromRows(rows)
  const droppedIds: number[] = []
  for (const id of selIds.value) {
    const row = rows.find(r => r.id === id)
    if (row && isAccountReadOnly(row)) {
      droppedIds.push(id)
    }
  }
  if (droppedIds.length > 0) {
    removeSelectedAccounts(droppedIds)
  }
  if (edAcc.value) {
    const live = rows.find(r => r.id === edAcc.value!.id)
    if (live && isAccountReadOnly(live)) closeEditModal()
  }
  if (reAuthAcc.value) {
    const live = rows.find(r => r.id === reAuthAcc.value!.id)
    if (live && isAccountReadOnly(live)) closeReAuthModal()
  }
  if (ownerAcc.value) {
    const live = rows.find(r => r.id === ownerAcc.value!.id)
    if (live && isAccountReadOnly(live)) closeOwnerModal()
  }
  if (marketAcc.value) {
    const live = rows.find(r => r.id === marketAcc.value!.id)
    if (live && !isGroupWritablePlatform(live.platform)) closeMarketModal()
  }
  if (deletingAcc.value) {
    const live = rows.find(r => r.id === deletingAcc.value!.id)
    if (live && !isAccountDeletable(live)) {
      showDeleteDialog.value = false
      deletingAcc.value = null
    }
  }
  if (tempUnschedAcc.value) {
    const live = rows.find(r => r.id === tempUnschedAcc.value!.id)
    if (live && isAccountReadOnly(live)) {
      showTempUnsched.value = false
      tempUnschedAcc.value = null
    }
  }
  if (showBulkEdit.value && selIds.value.length === 0) {
    showBulkEdit.value = false
  }
}

watch(accounts, (rows) => {
  reconcileSelectionAndDialogsWithRows(rows)
})

const switchAbortController = new AbortController()

watch(antigravityPlatformEnabled, (enabled) => {
  if (enabled) return
  const dropIds = selIds.value.filter(id => selectedAccountsMeta.value.get(id)?.platform === 'antigravity')
  if (dropIds.length > 0) {
    removeSelectedAccounts(dropIds)
  }
  if (edAcc.value?.platform === 'antigravity') closeEditModal()
  if (reAuthAcc.value?.platform === 'antigravity') closeReAuthModal()
  if (ownerAcc.value?.platform === 'antigravity') closeOwnerModal()
  if (marketAcc.value?.platform === 'antigravity') closeMarketModal()
  if (deletingAcc.value?.platform === 'antigravity') {
    showDeleteDialog.value = false
    deletingAcc.value = null
  }
  if (tempUnschedAcc.value?.platform === 'antigravity') {
    showTempUnsched.value = false
    tempUnschedAcc.value = null
  }
  if (showBulkEdit.value && (selIds.value.length === 0 || !isBulkSelectionValid(selIds.value))) {
    showBulkEdit.value = false
  }
  let filterCleared = false
  if (params.platform === 'antigravity') {
    params.platform = ''
    filterCleared = true
  }
  if (params.group) {
    const matched = groups.value.find(g => String(g.id) === String(params.group))
    if (matched?.platform === 'antigravity') {
      params.group = ''
      filterCleared = true
    }
  }
  if (filterCleared) {
    void reload()
  }
})

watch(grokPlatformEnabled, (enabled) => {
  if (enabled) return
  if (ownerAcc.value?.platform === 'grok') closeOwnerModal()
  if (marketAcc.value?.platform === 'grok') closeMarketModal()
})

const isFirstLoad = ref(true)

const load = async () => {
  const requestParams = params as any
  hasPendingListSync.value = false
  resetAutoRefreshCache()
  pendingTodayStatsRefresh.value = false
  if (isFirstLoad.value) {
    requestParams.lite = '1'
  }
  await baseLoad()
  if (isFirstLoad.value) {
    isFirstLoad.value = false
    delete requestParams.lite
  }
  await refreshTodayStatsBatch()
}

const reload = async () => {
  hasPendingListSync.value = false
  resetAutoRefreshCache()
  pendingTodayStatsRefresh.value = false
  await baseReload()
  await refreshTodayStatsBatch()
}

const debouncedReload = () => {
  hasPendingListSync.value = false
  resetAutoRefreshCache()
  pendingTodayStatsRefresh.value = true
  baseDebouncedReload()
}

const handlePageChange = (page: number) => {
  hasPendingListSync.value = false
  resetAutoRefreshCache()
  pendingTodayStatsRefresh.value = true
  baseHandlePageChange(page)
}

const handlePageSizeChange = (size: number) => {
  hasPendingListSync.value = false
  resetAutoRefreshCache()
  pendingTodayStatsRefresh.value = true
  baseHandlePageSizeChange(size)
}

// Server-side sort: a header click re-queries from page 1 (page size kept).
const handleSort = (key: string, order: 'asc' | 'desc') => {
  const next = normalizeAccountListSort(key, order)
  params.sort_by = next.sort_by
  params.sort_order = next.sort_order
  reload()
}

// Adopts the sort DataTable persisted (its effective header sort). Returns
// whether the list params changed.
const syncSortFromTable = () => {
  const next = readPersistedAccountListSort(ACCOUNT_SORT_STORAGE_KEY)
  if (next.sort_by === params.sort_by && next.sort_order === params.sort_order) return false
  params.sort_by = next.sort_by
  params.sort_order = next.sort_order
  return true
}

watch(loading, (isLoading, wasLoading) => {
  if (wasLoading && !isLoading && pendingTodayStatsRefresh.value) {
    pendingTodayStatsRefresh.value = false
    refreshTodayStatsBatch().catch((error) => {
      console.error('Failed to refresh account today stats after table load:', error)
    })
  }
})

const isAnyModalOpen = computed(() => {
  return (
    showCreate.value ||
    showEdit.value ||
    showSync.value ||
    showImportData.value ||
    showExportDataDialog.value ||
    showBulkEdit.value ||
    showTempUnsched.value ||
    showDeleteDialog.value ||
    showClearQuotaSnapshotDialog.value ||
    showCodexReset.value ||
    showQuotaWindowRestart.value ||
    showReAuth.value ||
    showStats.value ||
    showErrorPassthrough.value ||
    showOwner.value ||
    showMarket.value ||
    showPlanKind.value
  )
})

const enterAutoRefreshSilentWindow = () => {
  autoRefreshSilentUntil.value = Date.now() + AUTO_REFRESH_SILENT_WINDOW_MS
  autoRefreshCountdown.value = autoRefreshIntervalSeconds.value
}

const inAutoRefreshSilentWindow = () => {
  return Date.now() < autoRefreshSilentUntil.value
}

const shouldReplaceAutoRefreshRow = (current: Account, next: Account) => {
  return (
    current.updated_at !== next.updated_at ||
    current.last_used_at !== next.last_used_at ||
    current.current_concurrency !== next.current_concurrency ||
    current.current_window_cost !== next.current_window_cost ||
    current.active_sessions !== next.active_sessions ||
    current.schedulable !== next.schedulable ||
    current.status !== next.status ||
    current.rate_limit_reset_at !== next.rate_limit_reset_at ||
    current.overload_until !== next.overload_until ||
    current.temp_unschedulable_until !== next.temp_unschedulable_until ||
    current.owner_user_id !== next.owner_user_id ||
    current.owner_email !== next.owner_email ||
    current.owner_paused_at !== next.owner_paused_at ||
    current.owner_withdraw_requested_at !== next.owner_withdraw_requested_at ||
    current.self_onboarded !== next.self_onboarded ||
    current.identity_unknown !== next.identity_unknown ||
    // Deny-list counts change without touching updated_at (soft-deleted
    // users/keys, a save whose response could not read the lists back).
    (current.denied_user_count ?? 0) !== (next.denied_user_count ?? 0) ||
    (current.denied_api_key_count ?? 0) !== (next.denied_api_key_count ?? 0) ||
    (current.credentials as Record<string, unknown> | undefined)?.agy_v2 !== (next.credentials as Record<string, unknown> | undefined)?.agy_v2 ||
    (current.credentials as Record<string, unknown> | undefined)?._token_version !== (next.credentials as Record<string, unknown> | undefined)?._token_version ||
    marketListingKey(current) !== marketListingKey(next) ||
    buildOpenAIUsageRefreshKey(current) !== buildOpenAIUsageRefreshKey(next)
  )
}

// An owner listing, re-pricing or unlisting does not touch updated_at.
const marketListingKey = (account: Account) => {
  const l = account.market_listing
  return l ? `${l.group_id}|${l.status}|${l.ask_rate ?? ''}` : ''
}

const formatAccountLastUsed = (account: Account) => {
  if ((account.current_concurrency ?? 0) > 0) return t('admin.accounts.inProgress')
  return formatRelativeTime(account.last_used_at)
}

const accountLastUsedTitle = (account: Account) => {
  if ((account.current_concurrency ?? 0) > 0) return t('admin.accounts.inProgressHint')
  return account.last_used_at
    ? t('admin.accounts.lastCompletedHint', { time: account.last_used_at })
    : t('admin.accounts.lastCompletedNever')
}

const syncAccountRefs = (nextAccount: Account) => {
  if (edAcc.value?.id === nextAccount.id) edAcc.value = nextAccount
  if (reAuthAcc.value?.id === nextAccount.id) reAuthAcc.value = nextAccount
  if (tempUnschedAcc.value?.id === nextAccount.id) tempUnschedAcc.value = nextAccount
  if (deletingAcc.value?.id === nextAccount.id) deletingAcc.value = nextAccount
  if (quotaSnapshotAcc.value?.id === nextAccount.id) quotaSnapshotAcc.value = nextAccount
  if (ownerAcc.value?.id === nextAccount.id) ownerAcc.value = nextAccount
  if (menu.acc?.id === nextAccount.id) menu.acc = nextAccount
}

const mergeAccountsIncrementally = (nextRows: Account[]) => {
  const currentRows = accounts.value
  const currentByID = new Map(currentRows.map(row => [row.id, row]))
  let changed = nextRows.length !== currentRows.length
  const mergedRows = nextRows.map((nextRow) => {
    const currentRow = currentByID.get(nextRow.id)
    if (!currentRow) {
      changed = true
      return nextRow
    }
    if (shouldReplaceAutoRefreshRow(currentRow, nextRow)) {
      changed = true
      syncAccountRefs(nextRow)
      return nextRow
    }
    return currentRow
  })
  if (!changed) {
    for (let i = 0; i < mergedRows.length; i += 1) {
      if (mergedRows[i].id !== currentRows[i]?.id) {
        changed = true
        break
      }
    }
  }
  if (changed) {
    accounts.value = mergedRows
  }
}

const refreshAccountsIncrementally = async () => {
  if (autoRefreshFetching.value) return
  autoRefreshFetching.value = true
  const generation = listGeneration
  const pollGen = autoRefreshPollGen
  try {
    const result = await adminAPI.accounts.listWithEtag(
      pagination.page,
      pagination.page_size,
      toRaw(params) as {
        platform?: string
        type?: string
        status?: string
        group?: string
        search?: string
        owner_user_id?: number
        sort_by?: string
        sort_order?: AccountSortOrder
      },
      { etag: autoRefreshETag.value }
    )
    if (generation !== listGeneration || pollGen !== autoRefreshPollGen) return

    if (result.etag) {
      autoRefreshETag.value = result.etag
    }
    if (!result.notModified && result.data) {
      pagination.total = result.data.total || 0
      pagination.pages = result.data.pages || 0
      mergeAccountsIncrementally(result.data.items || [])
      hasPendingListSync.value = false
    }

    await refreshTodayStatsBatch()
  } catch (error) {
    console.error('Auto refresh failed:', error)
  } finally {
    autoRefreshFetching.value = false
  }
}

const handleManualRefresh = async () => {
  await Promise.all([
    refreshAntigravityPlatformSwitch(switchAbortController.signal),
    refreshGrokPlatformSwitch(switchAbortController.signal),
    load()
  ])
  // Force usage cells to refetch /usage on explicit user refresh.
  usageManualRefreshToken.value += 1
}

const syncPendingListChanges = async () => {
  hasPendingListSync.value = false
  await load()
  // Keep behavior consistent with manual refresh.
  usageManualRefreshToken.value += 1
}

const { pause: pauseAutoRefresh, resume: resumeAutoRefresh } = useIntervalFn(
  async () => {
    if (!autoRefreshEnabled.value) return
    if (document.hidden) return
    if (loading.value || autoRefreshFetching.value) return
    if (isAnyModalOpen.value) return
    if (menu.show) return
    if (inAutoRefreshSilentWindow()) {
      autoRefreshCountdown.value = Math.max(
        0,
        Math.ceil((autoRefreshSilentUntil.value - Date.now()) / 1000)
      )
      return
    }

    if (autoRefreshCountdown.value <= 0) {
      autoRefreshCountdown.value = autoRefreshIntervalSeconds.value
      await refreshAccountsIncrementally()
      return
    }

    autoRefreshCountdown.value -= 1
  },
  1000,
  { immediate: false }
)

// All available columns
const allColumns = computed(() => {
  const c = [
    { key: 'select', label: '', sortable: false },
    // Merged columns (ID + platform/type inside name, status inside schedulable,
    // expiry inside last used) keep every former sort via header sortOptions.
    {
      key: 'name',
      label: t('admin.accounts.columns.name'),
      sortable: false,
      sortOptions: [
        { key: 'name', label: t('admin.accounts.columns.name') },
        { key: 'id', label: 'ID' }
      ]
    },
    { key: 'capacity', label: t('admin.accounts.columns.capacity'), sortable: false },
    {
      key: 'schedulable',
      label: `${t('admin.accounts.columns.schedulable')} / ${t('admin.accounts.columns.status')}`,
      sortable: false,
      sortOptions: [
        { key: 'schedulable', label: t('admin.accounts.columns.schedulable') },
        { key: 'status', label: t('admin.accounts.columns.status') }
      ]
    },
    { key: 'today_stats', label: t('admin.accounts.columns.todayStats'), sortable: false }
  ]
  if (!authStore.isSimpleMode) {
    c.push({ key: 'groups', label: t('admin.accounts.columns.groups'), sortable: false })
  }
  c.push(
    { key: 'usage', label: t('admin.accounts.columns.usageWindows'), sortable: false },
    { key: 'proxy', label: t('admin.accounts.columns.proxy'), sortable: false },
    { key: 'priority', label: t('admin.accounts.columns.priority'), sortable: true },
    { key: 'rate_multiplier', label: t('admin.accounts.columns.billingRateMultiplier'), sortable: true },
    {
      key: 'last_used_at',
      label: `${t('admin.accounts.columns.lastUsed')} / ${t('admin.accounts.columns.expiresAt')}`,
      sortable: false,
      sortOptions: [
        { key: 'last_used_at', label: t('admin.accounts.columns.lastUsed') },
        { key: 'expires_at', label: t('admin.accounts.columns.expiresAt') }
      ]
    },
    { key: 'notes', label: t('admin.accounts.columns.notes'), sortable: false },
    { key: 'actions', label: t('admin.accounts.columns.actions'), sortable: false }
  )
  return c
})

// Columns that can be toggled (exclude fixed identity/action columns)
const toggleableColumns = computed(() =>
  allColumns.value.filter(col => col.key !== 'select' && col.key !== 'name' && col.key !== 'actions')
)

const columnWidths: Record<string, string> = {
  select: 'w-12', name: 'w-52',
  capacity: 'w-24', schedulable: 'w-40',
  today_stats: 'min-w-36', groups: 'min-w-56', usage: 'min-w-64'
}

// Filtered columns based on visibility
const cols = computed(() =>
  allColumns.value.filter(col =>
    col.key === 'select' || col.key === 'id' || col.key === 'name' || col.key === 'actions' || !hiddenColumns.has(col.key)
  ).map(col => ({ ...col, class: columnWidths[col.key] || '' }))
)

// Hiding the sorted column makes DataTable fall back to its default arrow
// (and persist it) without emitting 'sort'; follow it after DataTable's own
// post-flush watchers ran so the data order matches the header.
watch(
  () => cols.value.map((col) => col.key).join(','),
  async () => {
    await nextTick()
    if (syncSortFromTable()) reload()
  }
)

const copyAccountId = async (id: number) => {
  await copyToClipboard(String(id), 'Account ID copied')
}

const handleEdit = (a: Account) => {
  if (isAccountReadOnly(a)) return
  edAcc.value = a
  showEdit.value = true
}
const openMenu = (a: Account, e: MouseEvent) => {
  menu.acc = a

  const target = e.currentTarget as HTMLElement
  if (target) {
    const rect = target.getBoundingClientRect()
    const menuWidth = 200
    const menuHeight = 240
    const padding = 8
    const viewportWidth = window.innerWidth
    const viewportHeight = window.innerHeight

    let left: number
    let top: number

    if (viewportWidth < 768) {
      // 居中显示,水平位置
      left = Math.max(padding, Math.min(
        rect.left + rect.width / 2 - menuWidth / 2,
        viewportWidth - menuWidth - padding
      ))

      // 优先显示在按钮下方
      top = rect.bottom + 4

      // 如果下方空间不够,显示在上方
      if (top + menuHeight > viewportHeight - padding) {
        top = rect.top - menuHeight - 4
        // 如果上方也不够,就贴在视口顶部
        if (top < padding) {
          top = padding
        }
      }
    } else {
      left = Math.max(padding, Math.min(
        e.clientX - menuWidth,
        viewportWidth - menuWidth - padding
      ))
      top = e.clientY
      if (top + menuHeight > viewportHeight - padding) {
        top = viewportHeight - menuHeight - padding
      }
    }

    menu.pos = { top, left }
  } else {
    menu.pos = { top: e.clientY, left: e.clientX - 200 }
  }

  menu.show = true
}
const toggleSelectAllVisible = (event: Event) => {
  const target = event.target as HTMLInputElement
  toggleVisible(target.checked)
}
const handleBulkDelete = async () => {
  const snap = snapshotSelection()
  if (snap.ids.length === 0) return
  if (!isBulkSelectionValid(snap.ids)) {
    appStore.showError(t('admin.accounts.antigravity.selectionChanged'))
    return
  }
  if (!confirm(t('common.confirm'))) return
  if (!isBulkSelectionValid(snap.ids)) {
    appStore.showError(t('admin.accounts.antigravity.selectionChanged'))
    return
  }
  try {
    const settled = await Promise.allSettled(snap.ids.map(id => adminAPI.accounts.delete(id)))
    const deletedIds: number[] = []
    const failedIds: number[] = []
    let sawPlatformRetired = false
    settled.forEach((res, idx) => {
      const id = snap.ids[idx]
      if (res.status === 'fulfilled') {
        deletedIds.push(id)
      } else {
        failedIds.push(id)
        if (extractErrorReason(res.reason) === 'PLATFORM_RETIRED') {
          sawPlatformRetired = true
        }
      }
    })
    if (sawPlatformRetired) {
      forceAntigravityPlatformDisabled()
    }
    invalidateUsageForAntigravityIds(deletedIds, snap.metas)
    removeSelectedAccounts(deletedIds)
    if (failedIds.length > 0) {
      appStore.showError(
        t('admin.accounts.bulkActions.partialSuccess', {
          success: deletedIds.length,
          failed: failedIds.length
        })
      )
    } else {
      appStore.showSuccess(
        t('admin.accounts.bulkActions.deleteSuccess', { count: deletedIds.length })
      )
    }
    resetAutoRefreshCache()
    await reload()
  } catch (error) {
    console.error('Failed to bulk delete accounts:', error)
    resetAutoRefreshCache()
    await reload()
  }
}
const handleBulkResetStatus = async () => {
  const snap = snapshotSelection()
  if (snap.ids.length === 0) return
  if (!isBulkSelectionValid(snap.ids)) {
    appStore.showError(t('admin.accounts.antigravity.selectionChanged'))
    return
  }
  const hasNonErrorAntigravity = snap.ids.some((id) => {
    const meta = snap.metas.get(id)
    return meta?.platform === 'antigravity' && meta.status !== 'error'
  })
  if (hasNonErrorAntigravity) {
    appStore.showError(t('admin.accounts.antigravity.bulkResetStatusOnlyError'))
    return
  }
  const antigravityIds = selectedAntigravityIdsFrom(snap.ids, snap.metas)
  let revalGens: Map<number, number> | null = null
  if (antigravityIds.length > 0) {
    revalGens = new Map(antigravityIds.map(id => [id, currentAccountPatchGen(id)]))
    const checks = await Promise.allSettled(
      antigravityIds.map(id => adminAPI.accounts.getById(id))
    )
    const nextMeta = new Map(selectedAccountsMeta.value)
    const unmanageableIds: number[] = []
    let blockedReason: 'revalidate_failed' | 'not_error' | null = null
    checks.forEach((res, idx) => {
      const id = antigravityIds[idx]
      // If a concurrent mutation/patch changed this account while getById was in flight,
      // never overwrite selectedAccountsMeta with the stale getById response.
      if (currentAccountPatchGen(id) !== revalGens!.get(id)) {
        blockedReason = blockedReason ?? 'revalidate_failed'
        return
      }
      if (res.status !== 'fulfilled' || !res.value) {
        blockedReason = blockedReason ?? 'revalidate_failed'
        return
      }
      const latest = res.value
      if (nextMeta.has(id)) {
        nextMeta.set(id, toSelectedMeta(latest))
      }
      if (!isAntigravityAccountManageable(latest)) {
        unmanageableIds.push(id)
        blockedReason = 'not_error'
      } else if (latest.status !== 'error') {
        blockedReason = 'not_error'
      }
    })
    selectedAccountsMeta.value = nextMeta
    if (unmanageableIds.length > 0) {
      removeSelectedAccounts(unmanageableIds)
    }
    if (blockedReason === 'revalidate_failed') {
      appStore.showError(t('admin.accounts.antigravity.bulkResetStatusRevalidateFailed'))
      return
    }
    if (blockedReason === 'not_error') {
      appStore.showError(t('admin.accounts.antigravity.bulkResetStatusOnlyError'))
      return
    }
  }
  if (!confirm(t('common.confirm'))) return
  if (!isBulkSelectionValid(snap.ids)) {
    appStore.showError(t('admin.accounts.antigravity.selectionChanged'))
    return
  }
  if (revalGens) {
    for (const id of antigravityIds) {
      const meta = selectedAccountsMeta.value.get(id)
      if (
        currentAccountPatchGen(id) !== revalGens.get(id) ||
        !isMetaManageable(meta) ||
        meta?.status !== 'error'
      ) {
        appStore.showError(t('admin.accounts.antigravity.bulkResetStatusRevalidateFailed'))
        return
      }
    }
  }
  try {
    const result = await adminAPI.accounts.batchClearError(snap.ids)
    if (result.failed > 0) {
      appStore.showError(t('admin.accounts.bulkActions.partialSuccess', { success: result.success, failed: result.failed }))
    } else {
      appStore.showSuccess(t('admin.accounts.bulkActions.resetStatusSuccess', { count: result.success }))
      clearSelection()
    }
  } catch (error: any) {
    console.error('Failed to bulk reset status:', error)
    if (extractErrorReason(error) === 'PLATFORM_RETIRED') {
      forceAntigravityPlatformDisabled()
    }
    appStore.showError(error?.message || t('common.error'))
  } finally {
    resetAutoRefreshCache()
    invalidateUsageForAntigravityIds(snap.ids, snap.metas)
    void reload()
  }
}
const handleBulkRefreshToken = async () => {
  const snap = snapshotSelection()
  if (snap.ids.length === 0) return
  if (!isBulkSelectionValid(snap.ids)) {
    appStore.showError(t('admin.accounts.antigravity.selectionChanged'))
    return
  }
  if (!confirm(t('common.confirm'))) return
  if (!isBulkSelectionValid(snap.ids)) {
    appStore.showError(t('admin.accounts.antigravity.selectionChanged'))
    return
  }
  try {
    const result = await adminAPI.accounts.batchRefresh(snap.ids)
    if (result.failed > 0) {
      appStore.showError(t('admin.accounts.bulkActions.partialSuccess', { success: result.success, failed: result.failed }))
    } else {
      appStore.showSuccess(t('admin.accounts.bulkActions.refreshTokenSuccess', { count: result.success }))
      clearSelection()
    }
  } catch (error: any) {
    console.error('Failed to bulk refresh token:', error)
    if (extractErrorReason(error) === 'PLATFORM_RETIRED') {
      forceAntigravityPlatformDisabled()
    }
    appStore.showError(error?.message || t('common.error'))
  } finally {
    resetAutoRefreshCache()
    invalidateUsageForAntigravityIds(snap.ids, snap.metas)
    void reload()
  }
}
const updateSchedulableInList = (accountIds: number[], schedulable: boolean) => {
  if (accountIds.length === 0) return
  for (const id of accountIds) {
    bumpAccountPatchGen(id)
  }
  const idSet = new Set(accountIds)
  accounts.value = accounts.value.map((account) => (idSet.has(account.id) ? { ...account, schedulable } : account))
}
const normalizeBulkSchedulableResult = (
  result: {
    success?: number
    failed?: number
    success_ids?: number[]
    failed_ids?: number[]
    results?: Array<{ account_id: number; success: boolean }>
  },
  accountIds: number[]
) => {
  const responseSuccessIds = Array.isArray(result.success_ids) ? result.success_ids : []
  const responseFailedIds = Array.isArray(result.failed_ids) ? result.failed_ids : []
  if (responseSuccessIds.length > 0 || responseFailedIds.length > 0) {
    return {
      successIds: responseSuccessIds,
      failedIds: responseFailedIds,
      successCount: typeof result.success === 'number' ? result.success : responseSuccessIds.length,
      failedCount: typeof result.failed === 'number' ? result.failed : responseFailedIds.length,
      hasIds: true,
      hasCounts: true
    }
  }

  const results = Array.isArray(result.results) ? result.results : []
  if (results.length > 0) {
    const successIds = results.filter(item => item.success).map(item => item.account_id)
    const failedIds = results.filter(item => !item.success).map(item => item.account_id)
    return {
      successIds,
      failedIds,
      successCount: typeof result.success === 'number' ? result.success : successIds.length,
      failedCount: typeof result.failed === 'number' ? result.failed : failedIds.length,
      hasIds: true,
      hasCounts: true
    }
  }

  const hasExplicitCounts = typeof result.success === 'number' || typeof result.failed === 'number'
  const successCount = typeof result.success === 'number' ? result.success : 0
  const failedCount = typeof result.failed === 'number' ? result.failed : 0
  if (hasExplicitCounts && failedCount === 0 && successCount === accountIds.length && accountIds.length > 0) {
    return {
      successIds: accountIds,
      failedIds: [],
      successCount,
      failedCount,
      hasIds: true,
      hasCounts: true
    }
  }

  return {
    successIds: [],
    failedIds: [],
    successCount,
    failedCount,
    hasIds: false,
    hasCounts: hasExplicitCounts
  }
}
const handleBulkToggleSchedulable = async (schedulable: boolean) => {
  const snap = snapshotSelection()
  const accountIds = snap.ids
  if (accountIds.length === 0) return
  if (!isBulkSelectionValid(accountIds)) {
    appStore.showError(t('admin.accounts.antigravity.selectionChanged'))
    return
  }
  try {
    const result = await adminAPI.accounts.bulkUpdate(accountIds, { schedulable })
    const { successIds, failedIds, successCount, failedCount, hasIds, hasCounts } = normalizeBulkSchedulableResult(result, accountIds)
    if (!hasIds && !hasCounts) {
      appStore.showError(t('admin.accounts.bulkSchedulableResultUnknown'))
      setSelectedIds(accountIds)
      load().catch((error) => {
        console.error('Failed to refresh accounts:', error)
      })
      return
    }
    if (successIds.length > 0) {
      updateSchedulableInList(successIds, schedulable)
    }
    if (successCount > 0 && failedCount === 0) {
      const message = schedulable
        ? t('admin.accounts.bulkSchedulableEnabled', { count: successCount })
        : t('admin.accounts.bulkSchedulableDisabled', { count: successCount })
      appStore.showSuccess(message)
    }
    if (failedCount > 0) {
      const message = hasCounts || hasIds
        ? t('admin.accounts.bulkSchedulablePartial', { success: successCount, failed: failedCount })
        : t('admin.accounts.bulkSchedulableResultUnknown')
      appStore.showError(message)
      setSelectedIds(failedIds.length > 0 ? failedIds : accountIds)
    } else {
      if (hasIds) clearSelection()
      else setSelectedIds(accountIds)
    }
  } catch (error: any) {
    console.error('Failed to bulk toggle schedulable:', error)
    if (extractErrorReason(error) === 'PLATFORM_RETIRED') {
      forceAntigravityPlatformDisabled()
      resetAutoRefreshCache()
      void reload()
    } else if (!isDefiniteRejection(error)) {
      resetAutoRefreshCache()
      void reload()
    }
    appStore.showError(error?.message || t('common.error'))
  }
}
const handleBulkUpdated = (submittedIds?: number[]) => {
  showBulkEdit.value = false
  if (Array.isArray(submittedIds) && submittedIds.length > 0) {
    invalidateUsageForAntigravityIds(submittedIds)
  }
  clearSelection()
  resetAutoRefreshCache()
  void reload()
}
const handleBulkAmbiguous = (submittedIds: number[]) => {
  invalidateUsageForAntigravityIds(submittedIds)
  for (const id of submittedIds) {
    bumpAccountPatchGen(id)
  }
  resetAutoRefreshCache()
  void reload()
}
const handleDataImported = () => { showImportData.value = false; reload() }
const accountMatchesCurrentFilters = (account: Account) => {
  if (params.platform && account.platform !== params.platform) return false
  if (params.type && account.type !== params.type) return false
  if (params.status) {
    if (params.status === 'rate_limited') {
      if (!account.rate_limit_reset_at) return false
      const resetAt = new Date(account.rate_limit_reset_at).getTime()
      if (!Number.isFinite(resetAt) || resetAt <= Date.now()) return false
    } else if (account.status !== params.status) {
      return false
    }
  }
  if (params.owner_user_id && account.owner_user_id !== params.owner_user_id) return false
  const search = String(params.search || '').trim().toLowerCase()
  if (search && !account.name.toLowerCase().includes(search)) return false
  return true
}
const mergeRuntimeFields = (oldAccount: Account, updatedAccount: Account): Account => {
  // The deny-list badge follows the response only when it carried the lists
  // (absent = unknown: keep the counts the list showed).
  const denyKnown = Array.isArray(updatedAccount.denied_user_ids) && Array.isArray(updatedAccount.denied_api_keys)
  return {
    ...updatedAccount,
    current_concurrency: updatedAccount.current_concurrency ?? oldAccount.current_concurrency,
    current_window_cost: updatedAccount.current_window_cost ?? oldAccount.current_window_cost,
    active_sessions: updatedAccount.active_sessions ?? oldAccount.active_sessions,
    denied_user_count: denyKnown ? updatedAccount.denied_user_ids!.length : oldAccount.denied_user_count,
    denied_api_key_count: denyKnown ? updatedAccount.denied_api_keys!.length : oldAccount.denied_api_key_count
  }
}

// A failed edit save may have committed part of the change: re-read the list
// once the dialog closes (never while the admin is still editing).
const editSaveFailed = ref(false)
const handleEditSaveFailed = (accountID: number) => {
  if (edAcc.value?.platform === 'antigravity' || selectedAccountsMeta.value.get(accountID)?.platform === 'antigravity') {
    invalidateAccountUsage(accountID)
  }
  bumpAccountPatchGen(accountID)
  // The dialog may already be closed while the save was in flight.
  if (!showEdit.value) {
    resetAutoRefreshCache()
    void reload()
    return
  }
  editSaveFailed.value = true
}
const closeEditModal = () => {
  showEdit.value = false
  if (editSaveFailed.value) {
    editSaveFailed.value = false
    resetAutoRefreshCache()
    void reload()
  }
}

const syncPaginationAfterLocalRemoval = () => {
  const nextTotal = Math.max(0, pagination.total - 1)
  pagination.total = nextTotal
  pagination.pages = nextTotal > 0 ? Math.ceil(nextTotal / pagination.page_size) : 0

  const maxPage = Math.max(1, pagination.pages || 1)

  if (pagination.page > maxPage) {
    pagination.page = maxPage
  }
  // 行被本地移除后不立刻全量补页，改为提示用户手动同步。
  hasPendingListSync.value = nextTotal > 0
}

const patchAccountInList = (updatedAccount: Account) => {
  // Always refresh selectedAccountsMeta even when the account is currently off-page.
  if (selectedAccountsMeta.value.has(updatedAccount.id)) {
    const nextMeta = new Map(selectedAccountsMeta.value)
    nextMeta.set(updatedAccount.id, toSelectedMeta(updatedAccount))
    selectedAccountsMeta.value = nextMeta
    if (isAccountReadOnly(updatedAccount)) {
      removeSelectedAccounts([updatedAccount.id])
    }
  }
  const index = accounts.value.findIndex(account => account.id === updatedAccount.id)
  if (index === -1) return
  const mergedAccount = mergeRuntimeFields(accounts.value[index], updatedAccount)
  if (!accountMatchesCurrentFilters(mergedAccount)) {
    accounts.value = accounts.value.filter(account => account.id !== mergedAccount.id)
    syncPaginationAfterLocalRemoval()
    removeSelectedAccounts([mergedAccount.id])
    if (menu.acc?.id === mergedAccount.id) {
      menu.show = false
      menu.acc = null
    }
    return
  }
  const nextAccounts = [...accounts.value]
  nextAccounts[index] = mergedAccount
  accounts.value = nextAccounts
  syncAccountRefs(mergedAccount)
}
const handleAccountUpdated = (updatedAccount: Account) => {
  bumpAccountPatchGen(updatedAccount.id)
  // Edited/re-authorized: a remounted usage cell must not reuse the old result.
  invalidateAccountUsage(updatedAccount.id)
  patchAccountInList(updatedAccount)
  enterAutoRefreshSilentWindow()
  // The save could not read the deny lists back: the badge counts are
  // unknown, so re-read the list instead of showing stale (or zero) counts.
  if (!Array.isArray(updatedAccount.denied_user_ids) || !Array.isArray(updatedAccount.denied_api_keys)) {
    void reload()
  }
}
const handleAccountReloadRequired = async (accountId: number) => {
  invalidateAutoRefreshPoll()
  invalidateAccountUsage(accountId)
  const patchGen = bumpAccountPatchGen(accountId)
  const listGen = listGeneration
  try {
    const full = await adminAPI.accounts.getById(accountId)
    if (listGen !== listGeneration || patchGen !== currentAccountPatchGen(accountId)) return
    patchAccountInList(full)
  } catch {
    if (listGen === listGeneration && patchGen === currentAccountPatchGen(accountId)) {
      void reload()
    }
  }
}
const formatExportTimestamp = () => {
  const now = new Date()
  const pad2 = (value: number) => String(value).padStart(2, '0')
  return `${now.getFullYear()}${pad2(now.getMonth() + 1)}${pad2(now.getDate())}${pad2(now.getHours())}${pad2(now.getMinutes())}${pad2(now.getSeconds())}`
}
const openExportDataDialog = () => {
  if (selIds.value.length > 0) {
    const hasBlockedSelection = selIds.value.some((id) => {
      const meta = selectedAccountsMeta.value.get(id)
      return !meta || meta.platform === 'antigravity'
    })
    if (hasBlockedSelection) {
      appStore.showError(t('admin.accounts.antigravity.exportNotSupported'))
      return
    }
  } else if (params.platform === 'antigravity') {
    appStore.showError(t('admin.accounts.antigravity.exportNotSupported'))
    return
  }
  includeProxyOnExport.value = true
  showExportDataDialog.value = true
}
const handleExportData = async () => {
  if (exportingData.value) return
  if (selIds.value.length > 0) {
    const hasBlockedSelection = selIds.value.some((id) => {
      const meta = selectedAccountsMeta.value.get(id)
      return !meta || meta.platform === 'antigravity'
    })
    if (hasBlockedSelection) {
      showExportDataDialog.value = false
      appStore.showError(t('admin.accounts.antigravity.exportNotSupported'))
      return
    }
  } else if (params.platform === 'antigravity') {
    showExportDataDialog.value = false
    appStore.showError(t('admin.accounts.antigravity.exportNotSupported'))
    return
  }
  exportingData.value = true
  try {
    const dataPayload = await adminAPI.accounts.exportData(
      selIds.value.length > 0
        ? { ids: selIds.value, includeProxies: includeProxyOnExport.value }
        : {
            includeProxies: includeProxyOnExport.value,
            filters: {
              platform: params.platform,
              type: params.type,
              status: params.status,
              search: params.search,
              owner_user_id: params.owner_user_id
            }
          }
    )
    let exportBody = dataPayload
    if (Array.isArray(dataPayload?.accounts)) {
      const filteredAccounts = dataPayload.accounts.filter((acc) => acc.platform !== 'antigravity')
      const strippedCount = dataPayload.accounts.length - filteredAccounts.length
      if (strippedCount > 0) {
        if (filteredAccounts.length === 0) {
          appStore.showError(t('admin.accounts.antigravity.exportNotSupported'))
          return
        }
        appStore.showWarning(t('admin.accounts.antigravity.exportExcluded', { count: strippedCount }))
        exportBody = { ...dataPayload, accounts: filteredAccounts }
      }
    }
    const timestamp = formatExportTimestamp()
    const filename = `sub2api-account-${timestamp}.json`
    const blob = new Blob([JSON.stringify(exportBody, null, 2)], { type: 'application/json' })
    const url = URL.createObjectURL(blob)
    const link = document.createElement('a')
    link.href = url
    link.download = filename
    link.click()
    URL.revokeObjectURL(url)
    appStore.showSuccess(t('admin.accounts.dataExported'))
  } catch (error: any) {
    appStore.showError(error?.message || t('admin.accounts.dataExportFailed'))
  } finally {
    exportingData.value = false
    showExportDataDialog.value = false
  }
}
const closeStatsModal = () => { showStats.value = false; statsAcc.value = null }
const closeReAuthModal = () => { showReAuth.value = false; reAuthAcc.value = null }
const handleViewStats = (a: Account) => { statsAcc.value = a; showStats.value = true }
const handleReAuth = (a: Account) => {
  if (isAccountReadOnly(a)) return
  reAuthAcc.value = a
  showReAuth.value = true
}
const handleRefresh = async (a: Account) => {
  if (isAccountReadOnly(a)) return
  if (a.platform === 'antigravity') {
    const accountId = a.id
    try {
      const res = await adminAPI.antigravity.refreshAccount(accountId)
      invalidateAutoRefreshPoll()
      invalidateAccountUsage(accountId)
      const patchGen = bumpAccountPatchGen(accountId)
      const listGen = listGeneration
      appStore.showSuccess(
        res?.outcome === 'already_refreshed'
          ? t('admin.accounts.antigravity.alreadyRefreshed')
          : t('admin.accounts.antigravity.refreshed')
      )
      try {
        const full = await adminAPI.accounts.getById(accountId)
        if (listGen !== listGeneration || patchGen !== currentAccountPatchGen(accountId)) return
        patchAccountInList(full)
      } catch {
        if (listGen === listGeneration && patchGen === currentAccountPatchGen(accountId)) {
          void reload()
        }
      }
      enterAutoRefreshSilentWindow()
    } catch (error) {
      if (extractErrorReason(error) === 'PLATFORM_RETIRED') {
        forceAntigravityPlatformDisabled()
        resetAutoRefreshCache()
        invalidateAccountUsage(accountId)
        void reload()
      } else if (!isDefiniteRejection(error)) {
        resetAutoRefreshCache()
        invalidateAccountUsage(accountId)
        void reload()
      }
      appStore.showError(localizeAntigravityError(error, 'admin.accounts.antigravity.failedToRefresh'))
    }
    return
  }
  if (a.platform === 'grok') {
    const accountId = a.id
    try {
      const res = await adminAPI.grok.refreshAccount(accountId)
      invalidateAutoRefreshPoll()
      const patchGen = bumpAccountPatchGen(accountId)
      const listGen = listGeneration
      appStore.showSuccess(
        res?.outcome === 'already_refreshed'
          ? t('admin.accounts.grok.alreadyRefreshed')
          : t('admin.accounts.grok.refreshed')
      )
      try {
        const full = await adminAPI.accounts.getById(accountId)
        if (listGen !== listGeneration || patchGen !== currentAccountPatchGen(accountId)) return
        patchAccountInList(full)
      } catch {
        if (listGen === listGeneration && patchGen === currentAccountPatchGen(accountId)) {
          void reload()
        }
      }
      enterAutoRefreshSilentWindow()
    } catch (error) {
      if (extractGrokErrorReason(error) === 'PLATFORM_UNSUPPORTED') {
        forceGrokPlatformDisabled()
        resetAutoRefreshCache()
        void reload()
      } else if (!isDefiniteRejection(error)) {
        resetAutoRefreshCache()
        void reload()
      }
      appStore.showError(localizeGrokError(error, 'admin.accounts.grok.failedToRefresh'))
    }
    return
  }
  try {
    const updated = await adminAPI.accounts.refreshCredentials(a.id)
    bumpAccountPatchGen(updated.id)
    patchAccountInList(updated)
    enterAutoRefreshSilentWindow()
  } catch (error) {
    console.error('Failed to refresh credentials:', error)
  }
}
const handleRecoverState = async (a: Account) => {
  if (isAccountReadOnly(a)) return
  try {
    const updated = await adminAPI.accounts.recoverState(a.id)
    bumpAccountPatchGen(updated.id)
    patchAccountInList(updated)
    enterAutoRefreshSilentWindow()
    appStore.showSuccess(t('admin.accounts.recoverStateSuccess'))
  } catch (error: any) {
    console.error('Failed to recover account state:', error)
    appStore.showError(error?.message || t('admin.accounts.recoverStateFailed'))
  }
}
const handleClearQuotaSnapshot = (a: Account) => {
  quotaSnapshotAcc.value = a
  showClearQuotaSnapshotDialog.value = true
}
const closeClearQuotaSnapshotDialog = () => {
  showClearQuotaSnapshotDialog.value = false
  quotaSnapshotAcc.value = null
}
const confirmClearQuotaSnapshot = async () => {
  if (!quotaSnapshotAcc.value) return
  try {
    const updated = await adminAPI.accounts.clearQuotaSnapshot(quotaSnapshotAcc.value.id)
    bumpAccountPatchGen(updated.id)
    patchAccountInList(updated)
    enterAutoRefreshSilentWindow()
    closeClearQuotaSnapshotDialog()
    appStore.showSuccess(t('admin.accounts.clearQuotaSnapshotSuccess'))
  } catch (error: any) {
    console.error('Failed to clear local quota snapshot:', error)
    appStore.showError(error?.message || t('admin.accounts.clearQuotaSnapshotFailed'))
  }
}
const handleSetOwner = (account: Account) => {
  if (isAccountReadOnly(account)) return
  ownerAcc.value = account
  showOwner.value = true
}
// After a save that bound a hosted group the admin chose to make the owner's: the owner step
// runs in its own dialog (the saved accounts stay saved whatever it reports).
const ownerAssignRequests = ref<HostedOwnerAssignRequest[]>([])
const handleOwnerAssign = (request: HostedOwnerAssignRequest) => {
  ownerAssignRequests.value = [...ownerAssignRequests.value, request]
}
// The list reload started by the save may have read the rows before the owner step:
// reload once more after it (every write has finished when the dialog can close).
const closeOwnerAssign = () => {
  ownerAssignRequests.value = []
  reload()
}
const closeOwnerModal = () => { showOwner.value = false; ownerAcc.value = null }
const handleMarket = (account: Account) => {
  if (!account.owner_user_id || !supportsMarketTier(account.platform) || !isGroupWritablePlatform(account.platform)) return
  marketAcc.value = account
  showMarket.value = true
}
const closeMarketModal = () => { showMarket.value = false; marketAcc.value = null }
const handlePlanKind = (account: Account) => {
  if (!isManageableAccount(account) || !supportsPlanKindPlatform(account.platform)) return
  planKindAcc.value = account
  showPlanKind.value = true
}
const closePlanKindModal = () => { showPlanKind.value = false; planKindAcc.value = null }
// Only the kind changed (a label): patch it onto the row; a list poll already in flight may have read the old value.
const handlePlanKindUpdated = (accountId: number, kind: string | null) => {
  invalidateAutoRefreshPoll()
  bumpAccountPatchGen(accountId)
  const current = accounts.value.find(account => account.id === accountId)
  if (current) {
    patchAccountInList({
      ...current,
      hosted_plan_kind: kind,
      ...(current.platform === 'anthropic' ? { claude_plan_kind: kind } : {})
    })
  }
}
// Saving a plan or revoking can end a listing: re-read so the groups tag follows.
const handleMarketUpdated = async (view: AdminMarketListingView) => {
  // A list poll already in flight may have read the row before the save: drop it.
  invalidateAutoRefreshPoll()
  // The server's group filter counts market listings, so the listing may have been the
  // row's only tie to the filtered group (or kept it out of "ungrouped"): reload the page.
  if (params.group) {
    await reload()
    return
  }
  const patchGen = bumpAccountPatchGen(view.account_id)
  const listGen = listGeneration
  try {
    const full = await adminAPI.accounts.getById(view.account_id)
    if (listGen === listGeneration && patchGen === currentAccountPatchGen(view.account_id)) {
      patchAccountInList(full)
    }
  } catch (error) {
    console.error('Failed to reload the account after a sharing change:', error)
  }
}
// The owner endpoint returns only the owner fields, so patch them onto the current row.
const handleOwnerUpdated = (result: AccountOwnerResult) => {
  bumpAccountPatchGen(result.account_id)
  const current = accounts.value.find(account => account.id === result.account_id)
  if (!current) return
  patchAccountInList({ ...current, owner_user_id: result.owner_user_id, owner_email: result.owner_email })
  enterAutoRefreshSilentWindow()
}
const handleCodexReset = (account: Account) => { codexResetAcc.value = account; showCodexReset.value = true }
const handleQuotaWindowRestart = (account: Account) => { quotaWindowRestartAcc.value = account; showQuotaWindowRestart.value = true }
const handleResetQuota = async (a: Account) => {
  try {
    const updated = await adminAPI.accounts.resetAccountQuota(a.id)
    bumpAccountPatchGen(updated.id)
    patchAccountInList(updated)
    enterAutoRefreshSilentWindow()
    appStore.showSuccess(t('common.success'))
  } catch (error) {
    console.error('Failed to reset quota:', error)
  }
}
const handleDelete = (a: Account) => {
  if (!isAccountDeletable(a)) return
  deletingAcc.value = a
  showDeleteDialog.value = true
}
const confirmDelete = async () => {
  const target = deletingAcc.value
  if (!target || !isAccountDeletable(target)) return
  try {
    await adminAPI.accounts.delete(target.id)
    invalidateAccountUsage(target.id)
    removeSelectedAccounts([target.id])
    showDeleteDialog.value = false
    deletingAcc.value = null
    resetAutoRefreshCache()
    reload()
  } catch (error: any) {
    console.error('Failed to delete account:', error)
    if (extractErrorReason(error) === 'PLATFORM_RETIRED') {
      forceAntigravityPlatformDisabled()
      showDeleteDialog.value = false
      deletingAcc.value = null
      resetAutoRefreshCache()
      void reload()
    }
    appStore.showError(error?.message || t('common.error'))
  }
}
const handleToggleSchedulable = async (a: Account) => {
  if (isAccountReadOnly(a)) return
  const nextSchedulable = !a.schedulable
  togglingSchedulable.value = a.id
  try {
    const updated = await adminAPI.accounts.setSchedulable(a.id, nextSchedulable)
    bumpAccountPatchGen(a.id)
    updateSchedulableInList([a.id], updated?.schedulable ?? nextSchedulable)
    enterAutoRefreshSilentWindow()
  } catch (error: any) {
    console.error('Failed to toggle schedulable:', error)
    if (extractErrorReason(error) === 'PLATFORM_RETIRED') {
      forceAntigravityPlatformDisabled()
      resetAutoRefreshCache()
      void reload()
    }
    appStore.showError(error?.message || t('admin.accounts.failedToToggleSchedulable'))
  } finally {
    togglingSchedulable.value = null
  }
}
const handleShowTempUnsched = (a: Account) => { tempUnschedAcc.value = a; showTempUnsched.value = true }
const handleTempUnschedReset = async (updated: Account) => {
  showTempUnsched.value = false
  tempUnschedAcc.value = null
  bumpAccountPatchGen(updated.id)
  patchAccountInList(updated)
  enterAutoRefreshSilentWindow()
}
const formatExpiresAt = (value: number | null) => {
  if (!value) return '-'
  return formatDateTime(
    new Date(value * 1000),
    {
      year: 'numeric',
      month: '2-digit',
      day: '2-digit',
      hour: '2-digit',
      minute: '2-digit',
      hour12: false
    },
    'sv-SE'
  )
}
const isExpired = (value: number | null) => {
  if (!value) return false
  return value * 1000 <= Date.now()
}

// 滚动时关闭操作菜单（不关闭列设置下拉菜单）
const handleScroll = () => {
  menu.show = false
}

// 点击外部关闭列设置下拉菜单
const handleClickOutside = (event: MouseEvent) => {
  const target = event.target as HTMLElement
  if (columnDropdownRef.value && !columnDropdownRef.value.contains(target)) {
    showColumnDropdown.value = false
  }
  if (autoRefreshDropdownRef.value && !autoRefreshDropdownRef.value.contains(target)) {
    showAutoRefreshDropdown.value = false
  }
}

onMounted(async () => {
  void loadAntigravityPlatformSwitch(switchAbortController.signal)
  void loadGrokPlatformSwitch(switchAbortController.signal)
  // DataTable (mounted first) has resolved and persisted its initial sort;
  // send the same one on the first request.
  await nextTick()
  syncSortFromTable()
  load()
  groupsLoadState.value = 'loading'
  const [proxiesRes, groupsRes] = await Promise.allSettled([
    adminAPI.proxies.getAll(),
    adminAPI.groups.getAll()
  ])
  if (proxiesRes.status === 'fulfilled') {
    proxies.value = proxiesRes.value
  } else {
    console.error('Failed to load proxies:', proxiesRes.reason)
  }
  if (groupsRes.status === 'fulfilled') {
    groups.value = groupsRes.value
    groupsLoadState.value = 'loaded'
  } else {
    groupsLoadState.value = 'failed'
    console.error('Failed to load groups:', groupsRes.reason)
  }
  window.addEventListener('scroll', handleScroll, true)
  document.addEventListener('click', handleClickOutside)

  if (autoRefreshEnabled.value) {
    autoRefreshCountdown.value = autoRefreshIntervalSeconds.value
    resumeAutoRefresh()
  } else {
    pauseAutoRefresh()
  }
})

onUnmounted(() => {
  switchAbortController.abort()
  window.removeEventListener('scroll', handleScroll, true)
  document.removeEventListener('click', handleClickOutside)
})
</script>
