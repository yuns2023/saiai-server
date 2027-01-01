<template>
  <AppLayout>
    <TablePageLayout>
      <template #filters>
        <div class="flex flex-col justify-between gap-4 lg:flex-row lg:items-start">
          <!-- Left: fuzzy search + filters (can wrap to multiple lines) -->
          <div class="flex flex-1 flex-wrap items-center gap-3">
            <div class="relative w-full sm:w-64">
              <Icon
                name="search"
                size="md"
                class="absolute left-3 top-1/2 -translate-y-1/2 text-gray-400 dark:text-gray-500"
              />
              <input
                v-model="searchQuery"
                type="text"
                :placeholder="t('admin.groups.searchGroups')"
                class="input pl-10"
                @input="handleSearch"
              />
            </div>
          <Select
            v-model="filters.platform"
            :options="platformFilterOptions"
            :placeholder="t('admin.groups.allPlatforms')"
            class="w-44"
            @change="loadGroups"
          />
          <Select
            v-model="filters.status"
            :options="statusOptions"
            :placeholder="t('admin.groups.allStatus')"
            class="w-40"
            @change="loadGroups"
          />
          <Select
            v-model="filters.is_exclusive"
            :options="exclusiveOptions"
            :placeholder="t('admin.groups.allGroups')"
            class="w-44"
            @change="loadGroups"
          />
          </div>

          <!-- Right: actions -->
          <div class="flex w-full flex-shrink-0 flex-wrap items-center justify-end gap-3 lg:w-auto">
            <button
              @click="loadGroups"
              :disabled="loading"
              class="btn btn-secondary"
              :title="t('common.refresh')"
            >
              <Icon name="refresh" size="md" :class="loading ? 'animate-spin' : ''" />
            </button>
            <button
              @click="openSortModal"
              class="btn btn-secondary"
              :title="t('admin.groups.sortOrder')"
            >
              <Icon name="arrowsUpDown" size="md" class="mr-2" />
              {{ t('admin.groups.sortOrder') }}
            </button>
            <button
              @click="showCreateModal = true"
              class="btn btn-primary"
              data-tour="groups-create-btn"
            >
              <Icon name="plus" size="md" class="mr-2" />
              {{ t('admin.groups.createGroup') }}
            </button>
          </div>
        </div>
      </template>

      <template #table>
        <DataTable :columns="columns" :data="groups" :loading="loading">
          <template #cell-name="{ value, row }">
            <span class="font-medium text-gray-900 dark:text-white">{{ value }}</span>
            <span v-if="row.market_tier" class="badge badge-success ml-2" data-testid="market-tier-badge">{{ t('market.groupTier.badge') }}</span>
            <span v-if="row.market_tier && row.market_plan" class="badge badge-primary ml-1" data-testid="market-plan-badge">{{ t('market.groupTier.planBadge', { plan: row.market_plan }) }}</span>
            <span v-else-if="row.market_tier" class="badge badge-warning ml-1" data-testid="market-no-plan-badge">{{ t('market.groupTier.noPlanBadge') }}</span>
            <span v-if="row.market_tier && isAskGroup(row)" class="badge badge-gray ml-1" data-testid="market-ask-badge">{{ askBadgeText(row) }}</span>
          </template>

          <template #cell-platform="{ value }">
            <span
              :class="[
                'inline-flex items-center gap-1.5 rounded-full px-2.5 py-0.5 text-xs font-medium',
                value === 'anthropic'
                  ? 'bg-orange-100 text-orange-700 dark:bg-orange-900/30 dark:text-orange-400'
                  : value === 'openai'
                    ? 'bg-emerald-100 text-emerald-700 dark:bg-emerald-900/30 dark:text-emerald-400'
                    : value === 'antigravity' && isGroupWritablePlatform(value)
                      ? 'bg-sky-100 text-sky-700 dark:bg-sky-900/30 dark:text-sky-400'
                      : 'bg-gray-100 text-gray-700 dark:bg-dark-700 dark:text-gray-300'
              ]"
            >
              <PlatformIcon :platform="value" size="xs" />
              {{ groupPlatformLabel(value) }}
            </span>
          </template>

          <template #cell-billing_type="{ row }">
            <div class="space-y-1">
              <!-- Type Badge -->
              <span
                :class="[
                  'inline-block rounded-full px-2 py-0.5 text-xs font-medium',
                  row.subscription_type === 'subscription'
                    ? 'bg-violet-100 text-violet-700 dark:bg-violet-900/30 dark:text-violet-400'
                    : 'bg-gray-100 text-gray-600 dark:bg-gray-700 dark:text-gray-300'
                ]"
              >
                {{
                  row.subscription_type === 'subscription'
                    ? t('admin.groups.subscription.subscription')
                    : t('admin.groups.subscription.standard')
                }}
              </span>
              <!-- Subscription Limits - compact single line -->
              <div
                v-if="row.subscription_type === 'subscription'"
                class="text-xs text-gray-500 dark:text-gray-400"
              >
                <template
                  v-if="row.five_hour_limit_usd || row.daily_limit_usd || row.weekly_limit_usd || row.monthly_limit_usd"
                >
                  <span v-if="row.five_hour_limit_usd"
                    >${{ row.five_hour_limit_usd }}/{{ t('admin.groups.limitFiveHour') }}</span
                  >
                  <span
                    v-if="row.five_hour_limit_usd && (row.daily_limit_usd || row.weekly_limit_usd || row.monthly_limit_usd)"
                    class="mx-1 text-gray-300 dark:text-gray-600"
                    >·</span
                  >
                  <span v-if="row.daily_limit_usd"
                    >${{ row.daily_limit_usd }}/{{ t('admin.groups.limitDay') }}</span
                  >
                  <span
                    v-if="row.daily_limit_usd && (row.weekly_limit_usd || row.monthly_limit_usd)"
                    class="mx-1 text-gray-300 dark:text-gray-600"
                    >·</span
                  >
                  <span v-if="row.weekly_limit_usd"
                    >${{ row.weekly_limit_usd }}/{{ t('admin.groups.limitWeek') }}</span
                  >
                  <span
                    v-if="row.weekly_limit_usd && row.monthly_limit_usd"
                    class="mx-1 text-gray-300 dark:text-gray-600"
                    >·</span
                  >
                  <span v-if="row.monthly_limit_usd"
                    >${{ row.monthly_limit_usd }}/{{ t('admin.groups.limitMonth') }}</span
                  >
                </template>
                <span v-else class="text-gray-400 dark:text-gray-500">{{
                  t('admin.groups.subscription.noLimit')
                }}</span>
              </div>
            </div>
          </template>

          <template #cell-rate_multiplier="{ value, row }">
            <!-- A free-price tier bills the sell price: its configured rate is not a price. -->
            <span v-if="isAskGroup(row)" class="text-sm text-gray-500 dark:text-gray-400" :title="t('market.groupTier.askRateIgnored')" data-testid="group-rate-ask">—</span>
            <span v-else class="text-sm text-gray-700 dark:text-gray-300">{{ value }}x</span>
          </template>

          <template #cell-is_exclusive="{ value }">
            <span :class="['badge', value ? 'badge-primary' : 'badge-gray']">
              {{ value ? t('admin.groups.exclusive') : t('admin.groups.public') }}
            </span>
          </template>

          <template #cell-account_count="{ row }">
            <div class="space-y-0.5 text-xs">
              <div>
                <span class="text-gray-500 dark:text-gray-400">{{ t('admin.groups.accountsAvailable') }}</span>
                <span class="ml-1 font-medium text-emerald-600 dark:text-emerald-400">{{ (row.active_account_count || 0) - (row.rate_limited_account_count || 0) }}</span>
                <span class="ml-1 inline-flex items-center rounded-sm bg-gray-100 px-1.5 py-0.5 font-medium text-gray-800 dark:bg-dark-600 dark:text-gray-300">{{ t('admin.groups.accountsUnit') }}</span>
              </div>
              <div v-if="row.rate_limited_account_count">
                <span class="text-gray-500 dark:text-gray-400">{{ t('admin.groups.accountsRateLimited') }}</span>
                <span class="ml-1 font-medium text-amber-600 dark:text-amber-400">{{ row.rate_limited_account_count }}</span>
                <span class="ml-1 inline-flex items-center rounded-sm bg-gray-100 px-1.5 py-0.5 font-medium text-gray-800 dark:bg-dark-600 dark:text-gray-300">{{ t('admin.groups.accountsUnit') }}</span>
              </div>
              <div>
                <span class="text-gray-500 dark:text-gray-400">{{ t('admin.groups.accountsTotal') }}</span>
                <span class="ml-1 font-medium text-gray-700 dark:text-gray-300">{{ row.account_count || 0 }}</span>
                <span class="ml-1 inline-flex items-center rounded-sm bg-gray-100 px-1.5 py-0.5 font-medium text-gray-800 dark:bg-dark-600 dark:text-gray-300">{{ t('admin.groups.accountsUnit') }}</span>
              </div>
            </div>
          </template>

          <template #cell-capacity="{ row }">
            <GroupCapacityBadge
              v-if="capacityMap.get(row.id)"
              :concurrency-used="capacityMap.get(row.id)!.concurrencyUsed"
              :concurrency-max="capacityMap.get(row.id)!.concurrencyMax"
              :sessions-used="capacityMap.get(row.id)!.sessionsUsed"
              :sessions-max="capacityMap.get(row.id)!.sessionsMax"
              :rpm-used="capacityMap.get(row.id)!.rpmUsed"
              :rpm-max="capacityMap.get(row.id)!.rpmMax"
            />
            <span v-else class="text-xs text-gray-400">—</span>
          </template>

          <template #cell-usage="{ row }">
            <div v-if="usageLoading" class="text-xs text-gray-400">—</div>
            <div v-else class="space-y-0.5 text-xs">
              <div class="text-gray-500 dark:text-gray-400">
                <span class="text-gray-400 dark:text-gray-500">{{ t('admin.groups.usageToday') }}</span>
                <span class="ml-1 font-medium text-gray-700 dark:text-gray-300">${{ formatCost(usageMap.get(row.id)?.today_cost ?? 0) }}</span>
              </div>
              <div class="text-gray-500 dark:text-gray-400">
                <span class="text-gray-400 dark:text-gray-500">{{ t('admin.groups.usageTotal') }}</span>
                <span class="ml-1 font-medium text-gray-700 dark:text-gray-300">${{ formatCost(usageMap.get(row.id)?.total_cost ?? 0) }}</span>
              </div>
            </div>
          </template>

          <template #cell-status="{ value }">
            <span :class="['badge', value === 'active' ? 'badge-success' : 'badge-danger']">
              {{ t('admin.accounts.status.' + value) }}
            </span>
          </template>

          <template #cell-actions="{ row }">
            <div class="flex items-center gap-1">
              <button
                v-if="!isRetiredPlatform(row.platform)"
                @click="handleEdit(row)"
                class="flex flex-col items-center gap-0.5 rounded-lg p-1.5 text-gray-500 transition-colors hover:bg-gray-100 hover:text-primary-600 dark:hover:bg-dark-700 dark:hover:text-primary-400"
              >
                <Icon name="edit" size="sm" />
                <span class="text-xs">{{ t('common.edit') }}</span>
              </button>
              <button
                v-if="!isRetiredPlatform(row.platform)"
                @click="handleRateMultipliers(row)"
                :disabled="isAskGroup(row)"
                :title="isAskGroup(row) ? t('market.groupTier.askOverrideDisabled') : undefined"
                data-testid="group-rate-overrides"
                class="flex flex-col items-center gap-0.5 rounded-lg p-1.5 text-gray-500 transition-colors hover:bg-gray-100 hover:text-purple-600 disabled:cursor-not-allowed disabled:opacity-40 disabled:hover:bg-transparent disabled:hover:text-gray-500 dark:hover:bg-dark-700 dark:hover:text-purple-400"
              >
                <Icon name="dollar" size="sm" />
                <span class="text-xs">{{ t('admin.groups.rateMultipliers') }}</span>
              </button>
              <button
                @click="handleDelete(row)"
                class="flex flex-col items-center gap-0.5 rounded-lg p-1.5 text-gray-500 transition-colors hover:bg-red-50 hover:text-red-600 dark:hover:bg-red-900/20 dark:hover:text-red-400"
              >
                <Icon name="trash" size="sm" />
                <span class="text-xs">{{ t('common.delete') }}</span>
              </button>
            </div>
          </template>

          <template #empty>
            <EmptyState
              :title="t('admin.groups.noGroupsYet')"
              :description="t('admin.groups.createFirstGroup')"
              :action-text="t('admin.groups.createGroup')"
              @action="showCreateModal = true"
            />
          </template>
        </DataTable>
      </template>

      <template #pagination>
        <Pagination
          v-if="pagination.total > 0"
          :page="pagination.page"
          :total="pagination.total"
          :page-size="pagination.page_size"
          @update:page="handlePageChange"
          @update:pageSize="handlePageSizeChange"
        />
      </template>
    </TablePageLayout>

    <!-- Create Group Modal -->
    <BaseDialog
      :show="showCreateModal"
      :title="t('admin.groups.createGroup')"
      width="normal"
      @close="closeCreateModal"
    >
      <form id="create-group-form" @submit.prevent="handleCreateGroup" class="space-y-5">
        <div>
          <label class="input-label">{{ t('admin.groups.form.name') }}</label>
          <input
            v-model="createForm.name"
            type="text"
            required
            class="input"
            :placeholder="t('admin.groups.enterGroupName')"
            data-tour="group-form-name"
          />
        </div>
        <div>
          <label class="input-label">{{ t('admin.groups.form.description') }}</label>
          <textarea
            v-model="createForm.description"
            rows="3"
            class="input"
            :placeholder="t('admin.groups.optionalDescription')"
          ></textarea>
        </div>
        <div>
          <label class="input-label">{{ t('admin.groups.form.platform') }}</label>
          <Select
            v-model="createForm.platform"
            :options="platformOptions"
            data-tour="group-form-platform"
            @change="createForm.copy_accounts_from_group_ids = []"
          />
          <p class="input-hint">{{ t('admin.groups.platformHint') }}</p>
          <p v-if="createForm.platform === 'antigravity'" class="input-hint text-amber-700 dark:text-amber-400" data-testid="antigravity-group-hint">
            {{ t('admin.groups.antigravityHint') }}
          </p>
        </div>
        <!-- 从分组复制账号 -->
        <p v-if="createAsk && copyAccountsGroupOptions.length > 0" class="input-hint" data-testid="copy-accounts-ask-disabled">{{ t('market.groupTier.askCopyAccountsDisabled') }}</p>
        <div v-else-if="copyAccountsGroupOptions.length > 0">
          <div class="mb-1.5 flex items-center gap-1">
            <label class="text-sm font-medium text-gray-700 dark:text-gray-300">
              {{ t('admin.groups.copyAccounts.title') }}
            </label>
            <div class="group relative inline-flex">
              <Icon
                name="questionCircle"
                size="sm"
                :stroke-width="2"
                class="cursor-help text-gray-400 transition-colors hover:text-primary-500 dark:text-gray-500 dark:hover:text-primary-400"
              />
              <div class="pointer-events-none absolute bottom-full left-0 z-50 mb-2 w-72 opacity-0 transition-all duration-200 group-hover:pointer-events-auto group-hover:opacity-100">
                <div class="rounded-lg bg-gray-900 p-3 text-white shadow-lg dark:bg-gray-800">
                  <p class="text-xs leading-relaxed text-gray-300">
                    {{ t('admin.groups.copyAccounts.tooltip') }}
                  </p>
                  <div class="absolute -bottom-1.5 left-3 h-3 w-3 rotate-45 bg-gray-900 dark:bg-gray-800"></div>
                </div>
              </div>
            </div>
          </div>
          <!-- 已选分组标签 -->
          <div v-if="createForm.copy_accounts_from_group_ids.length > 0" class="flex flex-wrap gap-1.5 mb-2">
            <span
              v-for="groupId in createForm.copy_accounts_from_group_ids"
              :key="groupId"
              class="inline-flex items-center gap-1 rounded-full bg-primary-100 px-2.5 py-1 text-xs font-medium text-primary-700 dark:bg-primary-900/30 dark:text-primary-300"
            >
              {{ copyAccountsGroupOptions.find(o => o.value === groupId)?.label || `#${groupId}` }}
              <button
                type="button"
                @click="createForm.copy_accounts_from_group_ids = createForm.copy_accounts_from_group_ids.filter(id => id !== groupId)"
                class="ml-0.5 text-primary-500 hover:text-primary-700 dark:hover:text-primary-200"
              >
                <Icon name="x" size="xs" />
              </button>
            </span>
          </div>
          <!-- 分组选择下拉 -->
          <select
            class="input"
            @change="(e) => {
              const val = Number((e.target as HTMLSelectElement).value)
              if (val && !createForm.copy_accounts_from_group_ids.includes(val)) {
                createForm.copy_accounts_from_group_ids.push(val)
              }
              (e.target as HTMLSelectElement).value = ''
            }"
          >
            <option value="">{{ t('admin.groups.copyAccounts.selectPlaceholder') }}</option>
            <option
              v-for="opt in copyAccountsGroupOptions"
              :key="opt.value"
              :value="opt.value"
              :disabled="createForm.copy_accounts_from_group_ids.includes(opt.value)"
            >
              {{ opt.label }}
            </option>
          </select>
          <p class="input-hint">{{ t('admin.groups.copyAccounts.hint') }}</p>
        </div>
        <div>
          <label class="input-label" data-testid="group-rate-label">{{ createForm.hosted_usage_enabled ? t('hostedUsage.feeRateLabel') : t('admin.groups.form.rateMultiplier') }}</label>
          <input
            v-model.number="createForm.rate_multiplier"
            type="number"
            step="0.001"
            min="0"
            required
            class="input"
            data-tour="group-form-multiplier"
          />
          <p v-if="createAsk" class="input-hint" data-testid="rate-ask-hint">{{ t('market.groupTier.askRateIgnored') }}</p>
          <p v-else class="input-hint">{{ createForm.hosted_usage_enabled ? t('hostedUsage.feeRateHint') : t('admin.groups.rateMultiplierHint') }}</p>
        </div>
        <div>
          <label class="input-label">{{ t('admin.groups.requiredLevel') }}</label>
          <Select v-model="createForm.required_level_id" :options="accessLevelOptions" />
          <p class="input-hint">{{ t('admin.groups.requiredLevelHint') }}</p>
        </div>
        <div v-if="createForm.subscription_type !== 'subscription'" data-tour="group-form-exclusive">
          <div class="mb-1.5 flex items-center gap-1">
            <label class="text-sm font-medium text-gray-700 dark:text-gray-300">
              {{ t('admin.groups.form.exclusive') }}
            </label>
            <!-- Help Tooltip -->
            <div class="group relative inline-flex">
              <Icon
                name="questionCircle"
                size="sm"
                :stroke-width="2"
                class="cursor-help text-gray-400 transition-colors hover:text-primary-500 dark:text-gray-500 dark:hover:text-primary-400"
              />
              <!-- Tooltip Popover -->
              <div class="pointer-events-none absolute bottom-full left-0 z-50 mb-2 w-72 opacity-0 transition-all duration-200 group-hover:pointer-events-auto group-hover:opacity-100">
                <div class="rounded-lg bg-gray-900 p-3 text-white shadow-lg dark:bg-gray-800">
                  <p class="mb-2 text-xs font-medium">{{ t('admin.groups.exclusiveTooltip.title') }}</p>
                  <p class="mb-2 text-xs leading-relaxed text-gray-300">
                    {{ t('admin.groups.exclusiveTooltip.description') }}
                  </p>
                  <div class="rounded-sm bg-gray-800 p-2 dark:bg-gray-700">
                    <p class="text-xs leading-relaxed text-gray-300">
                      <span class="inline-flex items-center gap-1 text-primary-400"><Icon name="lightbulb" size="xs" /> {{ t('admin.groups.exclusiveTooltip.example') }}</span>
                      {{ t('admin.groups.exclusiveTooltip.exampleContent') }}
                    </p>
                  </div>
                  <!-- Arrow -->
                  <div class="absolute -bottom-1.5 left-3 h-3 w-3 rotate-45 bg-gray-900 dark:bg-gray-800"></div>
                </div>
              </div>
            </div>
          </div>
          <div class="flex items-center gap-3">
            <button
              type="button"
              @click="createForm.is_exclusive = !createForm.is_exclusive"
              :class="[
                'relative inline-flex h-6 w-11 items-center rounded-full transition-colors',
                createForm.is_exclusive ? 'bg-primary-500' : 'bg-gray-300 dark:bg-dark-600'
              ]"
            >
              <span
                :class="[
                  'inline-block h-4 w-4 transform rounded-full bg-white shadow-sm transition-transform',
                  createForm.is_exclusive ? 'translate-x-6' : 'translate-x-1'
                ]"
              />
            </button>
            <span class="text-sm text-gray-500 dark:text-gray-400">
              {{ createForm.is_exclusive ? t('admin.groups.exclusive') : t('admin.groups.public') }}
            </span>
          </div>
        </div>

        <div v-if="supportsHostedUsage(createForm.platform)" class="rounded-lg border border-gray-200 p-4 dark:border-dark-600">
          <label class="flex items-center gap-3 text-sm font-medium text-gray-700 dark:text-gray-300">
            <input
              v-model="createForm.hosted_usage_enabled"
              type="checkbox"
              :disabled="!createForm.hosted_usage_enabled && !isHostedUsageEligible(createForm)"
              data-testid="hosted-usage-checkbox"
            />
            <span>{{ t('hostedUsage.adminLabel') }}</span>
          </label>
          <p class="input-hint">{{ t('hostedUsage.adminHint') }}</p>
          <p
            v-if="!createForm.hosted_usage_enabled && !isHostedUsageEligible(createForm)"
            class="mt-1 text-xs text-amber-600 dark:text-amber-400"
            data-testid="hosted-usage-blocked-reason"
          >
            {{ t('hostedUsage.adminBlockedReason') }}
          </p>
        </div>
        <div v-if="supportsMarketTier(createForm.platform) || createForm.market_tier" class="rounded-lg border border-gray-200 p-4 dark:border-dark-600" data-testid="market-tier-section">
          <label class="flex items-center gap-3 text-sm font-medium text-gray-700 dark:text-gray-300">
            <input
              v-model="createForm.market_tier"
              type="checkbox"
              :disabled="!createForm.market_tier && !isMarketTierEligible(createForm)"
              data-testid="market-tier-checkbox"
            />
            <span>{{ t('market.groupTier.label') }}</span>
          </label>
          <p class="input-hint">{{ t('market.groupTier.hint') }}</p>
          <p
            v-if="!isMarketTierEligible(createForm)"
            class="mt-1 text-xs text-amber-600 dark:text-amber-400"
            data-testid="market-tier-blocked-reason"
          >
            {{ t('market.groupTier.blocked') }}
          </p>
          <div v-if="createForm.market_tier" class="mt-3">
            <label class="input-label" :for="`createForm-market-plan`">{{ t('market.groupTier.plan') }}</label>
            <input
              :id="`createForm-market-plan`"
              v-model.trim="createForm.market_plan"
              type="text"
              maxlength="32"
              autocomplete="off"
              spellcheck="false"
              :placeholder="marketPlanPlaceholder(createForm.platform)"
              :class="['input', createForm.market_plan && !validMarketPlan(createForm.market_plan) && 'input-error']"
              data-testid="market-plan-input"
            />
            <div v-if="marketPlanPresets(createForm.platform).length" class="mt-2 flex flex-wrap items-center gap-1.5" data-testid="market-plan-presets">
              <span class="text-xs text-gray-500 dark:text-gray-400">{{ t('market.groupTier.planPresetsHint') }}</span>
              <button
                v-for="preset in marketPlanPresets(createForm.platform)"
                :key="preset.slug"
                type="button"
                :data-testid="`market-plan-preset-${preset.slug}`"
                :class="[
                  'rounded-md border px-2 py-0.5 text-xs transition-colors',
                  createForm.market_plan === preset.slug
                    ? 'border-primary-500 bg-primary-50 text-primary-700 dark:bg-primary-900/30 dark:text-primary-300'
                    : 'border-gray-200 bg-white text-gray-600 hover:border-gray-300 dark:border-dark-600 dark:bg-dark-700 dark:text-gray-300'
                ]"
                @click="createForm.market_plan = preset.slug"
              >
                {{ preset.label }} ({{ preset.slug }})
              </button>
            </div>
            <p class="input-hint">{{ t('market.groupTier.planHint') }}</p>
            <p
              v-if="createForm.market_plan && !validMarketPlan(createForm.market_plan)"
              class="mt-1 text-xs text-red-600 dark:text-red-400"
              data-testid="market-plan-invalid"
            >
              {{ t('market.groupTier.planInvalid') }}
            </p>
          </div>
          <div v-if="createForm.market_tier" class="mt-3" data-testid="market-pricing-section">
            <span class="input-label">{{ t('market.groupTier.pricing') }} <span class="text-xs font-normal text-gray-500 dark:text-gray-400">· {{ t('market.groupTier.pricingImmutable') }}</span></span>
            <div class="mt-1 flex flex-wrap gap-x-5 gap-y-1 text-sm text-gray-700 dark:text-gray-300" role="radiogroup" :aria-label="t('market.groupTier.pricing')">
              <label class="flex items-center gap-2"><input v-model="createForm.market_pricing" type="radio" value="fixed" data-testid="market-pricing-fixed" />{{ t('market.groupTier.pricingFixed') }}</label>
              <label class="flex items-center gap-2"><input v-model="createForm.market_pricing" type="radio" value="ask" data-testid="market-pricing-ask" />{{ t('market.groupTier.pricingAsk') }}</label>
            </div>
            <p class="input-hint">{{ t('market.groupTier.pricingHint') }}</p>
            <template v-if="createForm.market_pricing === 'ask'">
              <div class="mt-2 grid grid-cols-3 gap-3">
                <label v-for="f in ASK_FIELDS" :key="f" class="block">
                  <span class="input-label">{{ t(`market.groupTier.${ASK_LABELS[f]}`) }}</span>
                  <input
                    v-model.trim="createForm[`market_ask_${f}`]"
                    type="text"
                    inputmode="decimal"
                    autocomplete="off"
                    :class="['input', createAskProblem && createAskProblem.field === f && 'input-error']"
                    :data-testid="`market-ask-${f}`"
                  />
                </label>
              </div>
              <p class="input-hint">{{ t('market.groupTier.askRangeHint') }}</p>
              <p v-if="createAskProblem" class="mt-1 text-xs text-red-600 dark:text-red-400" data-testid="market-ask-range-invalid">{{ askProblemText(createAskProblem) }}</p>
              <p v-if="!formMarketPlan(createForm)" class="mt-1 text-xs text-amber-600 dark:text-amber-400" data-testid="market-ask-needs-plan">{{ t('market.groupTier.askNeedsPlan') }}</p>
              <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">{{ t('market.groupTier.askRateIgnored') }}</p>
            </template>
          </div>
        </div>
        <div class="rounded-lg border border-gray-200 p-4 dark:border-dark-600">
          <label class="flex items-center gap-3 text-sm font-medium text-gray-700 dark:text-gray-300">
            <input v-model="createForm.show_account_quota" type="checkbox" :disabled="!createForm.is_exclusive" />
            {{ t('admin.groups.showAccountQuota') }}
          </label>
          <p class="input-hint">{{ t('admin.groups.showAccountQuotaHint') }}</p>
        </div>
        <!-- Subscription Configuration -->
        <div class="mt-4 border-t pt-4">
          <div>
            <label class="input-label">{{ t('admin.groups.subscription.type') }}</label>
            <Select v-model="createForm.subscription_type" :options="subscriptionTypeOptions" />
            <p class="input-hint">{{ t('admin.groups.subscription.typeHint') }}</p>
          </div>

          <!-- Subscription limits (only show when subscription type is selected) -->
          <div
            v-if="createForm.subscription_type === 'subscription'"
            class="space-y-4 border-l-2 border-primary-200 pl-4 dark:border-primary-800"
          >
            <div>
              <label class="input-label">{{ t('admin.groups.subscription.fiveHourLimit') }}</label>
              <input
                v-model.number="createForm.five_hour_limit_usd"
                type="number"
                step="0.01"
                min="0"
                class="input"
                :placeholder="t('admin.groups.subscription.noLimit')"
              />
            </div>
            <div>
              <label class="input-label">{{ t('admin.groups.subscription.dailyLimit') }}</label>
              <input
                v-model.number="createForm.daily_limit_usd"
                type="number"
                step="0.01"
                min="0"
                class="input"
                :placeholder="t('admin.groups.subscription.noLimit')"
              />
            </div>
            <div>
              <label class="input-label">{{ t('admin.groups.subscription.weeklyLimit') }}</label>
              <input
                v-model.number="createForm.weekly_limit_usd"
                type="number"
                step="0.01"
                min="0"
                class="input"
                :placeholder="t('admin.groups.subscription.noLimit')"
              />
            </div>
            <div>
              <label class="input-label">{{ t('admin.groups.subscription.monthlyLimit') }}</label>
              <input
                v-model.number="createForm.monthly_limit_usd"
                type="number"
                step="0.01"
                min="0"
                class="input"
                :placeholder="t('admin.groups.subscription.noLimit')"
              />
            </div>
          </div>
          <div class="mt-3">
            <label class="input-label">{{ t('admin.groups.subscription.revenueRate') }}</label>
            <input
              v-model.number="createForm.subscription_revenue_rate"
              type="number"
              step="0.0001"
              min="0"
              max="1000"
              class="input"
              data-testid="group-subscription-revenue-rate"
              :placeholder="t('admin.groups.subscription.revenueRatePlaceholder')"
            />
            <p class="input-hint">{{ t('admin.groups.subscription.revenueRateHint') }}</p>
          </div>
        </div>

        <!-- Claude Code 客户端限制（仅 anthropic 平台） -->
        <div v-if="createForm.platform === 'anthropic'" class="border-t pt-4">
          <div class="mb-1.5 flex items-center gap-1">
            <label class="text-sm font-medium text-gray-700 dark:text-gray-300">
              {{ t('admin.groups.claudeCode.title') }}
            </label>
            <!-- Help Tooltip -->
            <div class="group relative inline-flex">
              <Icon
                name="questionCircle"
                size="sm"
                :stroke-width="2"
                class="cursor-help text-gray-400 transition-colors hover:text-primary-500 dark:text-gray-500 dark:hover:text-primary-400"
              />
              <div class="pointer-events-none absolute bottom-full left-0 z-50 mb-2 w-72 opacity-0 transition-all duration-200 group-hover:pointer-events-auto group-hover:opacity-100">
                <div class="rounded-lg bg-gray-900 p-3 text-white shadow-lg dark:bg-gray-800">
                  <p class="text-xs leading-relaxed text-gray-300">
                    {{ t('admin.groups.claudeCode.tooltip') }}
                  </p>
                  <div class="absolute -bottom-1.5 left-3 h-3 w-3 rotate-45 bg-gray-900 dark:bg-gray-800"></div>
                </div>
              </div>
            </div>
          </div>
          <div class="flex items-center gap-3">
            <button
              type="button"
              @click="createForm.claude_code_only = !createForm.claude_code_only"
              :class="[
                'relative inline-flex h-6 w-11 items-center rounded-full transition-colors',
                createForm.claude_code_only ? 'bg-primary-500' : 'bg-gray-300 dark:bg-dark-600'
              ]"
            >
              <span
                :class="[
                  'inline-block h-4 w-4 transform rounded-full bg-white shadow-sm transition-transform',
                  createForm.claude_code_only ? 'translate-x-6' : 'translate-x-1'
                ]"
              />
            </button>
            <span class="text-sm text-gray-500 dark:text-gray-400">
              {{ createForm.claude_code_only ? t('admin.groups.claudeCode.enabled') : t('admin.groups.claudeCode.disabled') }}
            </span>
          </div>
          <!-- 降级分组选择（仅当启用 claude_code_only 时显示） -->
          <div v-if="createForm.claude_code_only" class="mt-3">
            <label class="input-label">{{ t('admin.groups.claudeCode.fallbackGroup') }}</label>
            <Select
              v-model="createForm.fallback_group_id"
              :options="fallbackGroupOptions"
              :placeholder="t('admin.groups.claudeCode.noFallback')"
            />
            <p class="input-hint">{{ t('admin.groups.claudeCode.fallbackHint') }}</p>
          </div>
          <div class="mt-4 border-t border-gray-100 pt-4 dark:border-dark-500">
            <div class="flex items-center justify-between gap-4">
              <div>
                <label class="text-sm font-medium text-gray-700 dark:text-gray-300">
                  Allow Context 1M Beta
                </label>
                <p class="input-hint mt-1">
                  Keep <code>context-1m-2025-08-07</code> when forwarding
                  <code>anthropic-beta</code> for this group.
                </p>
              </div>
              <button
                type="button"
                @click="createForm.allow_claude_context_1m_beta = !createForm.allow_claude_context_1m_beta"
                :class="[
                  'relative inline-flex h-6 w-11 items-center rounded-full transition-colors',
                  createForm.allow_claude_context_1m_beta ? 'bg-primary-500' : 'bg-gray-300 dark:bg-dark-600'
                ]"
              >
                <span
                  :class="[
                    'inline-block h-4 w-4 transform rounded-full bg-white shadow-sm transition-transform',
                    createForm.allow_claude_context_1m_beta ? 'translate-x-6' : 'translate-x-1'
                  ]"
                />
              </button>
            </div>
          </div>
          <div class="mt-4 border-t border-gray-100 pt-4 dark:border-dark-500">
            <div class="flex items-center justify-between gap-4">
              <div>
                <label class="text-sm font-medium text-gray-700 dark:text-gray-300">
                  {{ t('admin.groups.claudeCode.oauthRequestGateTitle') }}
                </label>
                <p class="input-hint mt-1">
                  {{ t('admin.groups.claudeCode.oauthRequestGateHint') }}
                </p>
              </div>
              <div class="flex items-center gap-3">
                <button
                  type="button"
                  @click="createForm.claude_oauth_request_gate_disabled = !createForm.claude_oauth_request_gate_disabled"
                  :class="[
                    'relative inline-flex h-6 w-11 shrink-0 items-center rounded-full transition-colors',
                    !createForm.claude_oauth_request_gate_disabled ? 'bg-primary-500' : 'bg-gray-300 dark:bg-dark-600'
                  ]"
                >
                  <span
                    :class="[
                      'inline-block h-4 w-4 transform rounded-full bg-white shadow-sm transition-transform',
                      !createForm.claude_oauth_request_gate_disabled ? 'translate-x-6' : 'translate-x-1'
                    ]"
                  />
                </button>
                <span class="whitespace-nowrap text-sm text-gray-500 dark:text-gray-400">
                  {{ createForm.claude_oauth_request_gate_disabled ? t('admin.groups.claudeCode.oauthRequestGateDisabled') : t('admin.groups.claudeCode.oauthRequestGateEnabled') }}
                </span>
              </div>
            </div>
          </div>
          <div class="mt-4 border-t border-gray-100 pt-4 dark:border-dark-500">
            <div class="flex items-center justify-between gap-4">
              <div>
                <label class="text-sm font-medium text-gray-700 dark:text-gray-300">
                  {{ t('admin.groups.claudeCode.disableLongSessionFailoverTitle') }}
                </label>
                <p class="input-hint mt-1">
                  {{ t('admin.groups.claudeCode.disableLongSessionFailoverHint') }}
                </p>
              </div>
              <div class="flex items-center gap-3">
                <button
                  type="button"
                  data-testid="create-disable-long-session-failover"
                  :aria-pressed="createForm.disable_long_session_failover"
                  @click="createForm.disable_long_session_failover = !createForm.disable_long_session_failover"
                  :class="[
                    'relative inline-flex h-6 w-11 shrink-0 items-center rounded-full transition-colors',
                    createForm.disable_long_session_failover ? 'bg-primary-500' : 'bg-gray-300 dark:bg-dark-600'
                  ]"
                >
                  <span
                    :class="[
                      'inline-block h-4 w-4 transform rounded-full bg-white shadow-sm transition-transform',
                      createForm.disable_long_session_failover ? 'translate-x-6' : 'translate-x-1'
                    ]"
                  />
                </button>
                <span class="whitespace-nowrap text-sm text-gray-500 dark:text-gray-400">
                  {{ createForm.disable_long_session_failover ? t('admin.groups.claudeCode.disableLongSessionFailoverEnabled') : t('admin.groups.claudeCode.disableLongSessionFailoverDisabled') }}
                </span>
              </div>
            </div>
          </div>
          <div class="mt-4 border-t border-gray-100 pt-4 dark:border-dark-500">
            <div class="flex items-center justify-between gap-4">
              <div>
                <label class="text-sm font-medium text-gray-700 dark:text-gray-300">
                  {{ t('admin.groups.claudeCode.environmentModeTitle') }}
                </label>
                <p class="input-hint mt-1">
                  {{ t('admin.groups.claudeCode.environmentModeHint') }}
                </p>
              </div>
              <div class="w-40 shrink-0">
                <select
                  v-model="createForm.claude_environment_mode"
                  class="input"
                >
                  <option value="off">{{ t('admin.groups.claudeCode.environmentModeOff') }}</option>
                  <option value="rewrite">{{ t('admin.groups.claudeCode.environmentModeRewrite') }}</option>
                  <option value="remove">{{ t('admin.groups.claudeCode.environmentModeRemove') }}</option>
                </select>
              </div>
            </div>
          </div>
        </div>

        <div v-if="createForm.platform === 'anthropic'" class="border-t pt-4">
          <h4 class="mb-3 text-sm font-medium text-gray-700 dark:text-gray-300">
            {{ t('admin.groups.claudeEntrypoint.title') }}
          </h4>
          <ClaudeEntrypointPolicyEditor
            v-model:policy="createForm.claude_entrypoint_policy"
            v-model:allowlist="createForm.claude_entrypoint_allowlist"
            :group-id="null"
            testid-prefix="createForm"
          />
        </div>

        <div v-if="createForm.platform === 'openai'" class="border-t pt-4">
          <label class="input-label">{{ t('admin.groups.clientLimits.codexPolicy') }}</label>
          <select v-model="createForm.codex_client_policy" class="input w-full">
            <option value="off">{{ t('admin.groups.clientLimits.off') }}</option>
            <option value="official_clients">{{ t('admin.groups.clientLimits.officialClients') }}</option>
            <option value="cli_only">{{ t('admin.groups.clientLimits.cliOnly') }}</option>
            <option value="local_proxy_only">{{ t('admin.groups.clientLimits.localProxyOnly') }}</option>
          </select>
          <label class="mt-3 flex items-start gap-2">
            <input
              v-model="createForm.codex_cn_timezone_guard"
              type="checkbox"
              class="mt-0.5 h-4 w-4 rounded border-gray-300 text-primary-600 focus:ring-primary-500"
              data-testid="createForm-codex-cn-timezone-guard"
            />
            <span>
              <span class="text-sm text-gray-700 dark:text-gray-300">{{ t('admin.groups.clientLimits.codexCnTimezoneGuard') }}</span>
              <span class="input-hint mt-1 block">{{ t('admin.groups.clientLimits.codexCnTimezoneGuardHint') }}</span>
            </span>
          </label>
          <div v-if="createForm.codex_cn_timezone_guard" class="mt-3 pl-6">
            <label class="input-label">{{ t('admin.groups.clientLimits.codexTimezoneAction') }}</label>
            <select
              v-model="createForm.codex_timezone_action"
              class="input w-full"
              data-testid="createForm-codex-timezone-action"
            >
              <option value="reject">{{ t('admin.groups.clientLimits.codexTimezoneActionReject') }}</option>
              <option value="rewrite">{{ t('admin.groups.clientLimits.codexTimezoneActionRewrite') }}</option>
            </select>
            <p class="input-hint mt-1">
              {{ createForm.codex_timezone_action === 'rewrite'
                ? t('admin.groups.clientLimits.codexTimezoneActionRewriteHint')
                : t('admin.groups.clientLimits.codexTimezoneActionRejectHint') }}
            </p>
          </div>
        </div>

        <div class="border-t pt-4">
          <label class="input-label">{{ t('admin.groups.clientLimits.clientAttestationPolicy') }}</label>
          <select v-model="createForm.client_attestation_policy" class="input w-full" data-testid="createForm-client-attestation-policy">
            <option value="off">{{ t('admin.groups.clientLimits.clientAttestationPolicyOff') }}</option>
            <option value="observe">{{ t('admin.groups.clientLimits.clientAttestationPolicyObserve') }}</option>
          </select>
          <p class="input-hint mt-1">{{ t('admin.groups.clientLimits.clientAttestationPolicyHint') }}</p>
        </div>

        <!-- 异步用户输入审核 -->
        <div class="border-t border-gray-200 pt-4 dark:border-dark-400">
          <h4 class="mb-3 text-sm font-medium text-gray-700 dark:text-gray-300">
            {{ t('admin.groups.inputModeration.title') }}
          </h4>
          <div class="flex items-center justify-between gap-4">
            <div>
              <label class="text-sm text-gray-600 dark:text-gray-400">
                {{ t('admin.groups.inputModeration.enabled') }}
              </label>
              <p class="input-hint mt-1">{{ t('admin.groups.inputModeration.hint') }}</p>
            </div>
            <button
              type="button"
              @click="createForm.input_moderation_enabled = !createForm.input_moderation_enabled"
              :class="[
                'relative inline-flex h-6 w-11 shrink-0 items-center rounded-full transition-colors',
                createForm.input_moderation_enabled ? 'bg-primary-500' : 'bg-gray-300 dark:bg-dark-600'
              ]"
            >
              <span
                :class="[
                  'inline-block h-4 w-4 transform rounded-full bg-white shadow-sm transition-transform',
                  createForm.input_moderation_enabled ? 'translate-x-6' : 'translate-x-1'
                ]"
              />
            </button>
          </div>
          <div v-if="createForm.input_moderation_enabled" class="mt-4 space-y-3">
            <div class="flex items-center justify-between gap-4">
              <div>
                <label class="text-sm text-gray-600 dark:text-gray-400">
                  {{ t('admin.groups.inputModeration.autoDisable') }}
                </label>
                <p class="input-hint mt-1">{{ t('admin.groups.inputModeration.autoDisableHint') }}</p>
              </div>
              <button
                type="button"
                @click="createForm.input_moderation_auto_disable_user = !createForm.input_moderation_auto_disable_user"
                :class="[
                  'relative inline-flex h-6 w-11 shrink-0 items-center rounded-full transition-colors',
                  createForm.input_moderation_auto_disable_user ? 'bg-red-500' : 'bg-gray-300 dark:bg-dark-600'
                ]"
              >
                <span
                  :class="[
                    'inline-block h-4 w-4 transform rounded-full bg-white shadow-sm transition-transform',
                    createForm.input_moderation_auto_disable_user ? 'translate-x-6' : 'translate-x-1'
                  ]"
                />
              </button>
            </div>
            <div v-if="createForm.input_moderation_auto_disable_user" class="space-y-3">
 <div><label class="input-label">{{ t('admin.groups.inputModeration.minConfidence') }}</label><input v-model.number="createForm.input_moderation_min_confidence" type="number" min="1" max="100" class="input w-full" /></div>
              <div>
                <label class="input-label">{{ t('admin.groups.inputModeration.actionMode') }}</label>
                <select v-model="createForm.input_moderation_action_mode" class="input w-full">
                  <option value="warn_then_cooldown">{{ t('admin.groups.inputModeration.warnThenCooldown') }}</option>
 <option value="warn_then_disable">{{ t('admin.groups.inputModeration.warnThenDisable') }}</option>
 <option value="cooldown_then_disable">{{ t('admin.groups.inputModeration.cooldownThenDisable') }}</option>
                  <option value="immediate_disable">{{ t('admin.groups.inputModeration.immediateDisable') }}</option>
                </select>
              </div>
              <div v-if="createForm.input_moderation_action_mode !== 'immediate_disable'" class="grid gap-3 sm:grid-cols-3">
                <div>
                  <label class="input-label">{{ t('admin.groups.inputModeration.cooldownMinutes') }}</label>
                  <input v-model.number="createForm.input_moderation_cooldown_minutes" type="number" min="1" max="1440" class="input w-full" />
                </div>
                <div>
                  <label class="input-label">{{ t('admin.groups.inputModeration.disableAfterHits') }}</label>
                  <input v-model.number="createForm.input_moderation_disable_after_hits" type="number" min="1" max="20" class="input w-full" />
                </div>
                <div>
                  <label class="input-label">{{ t('admin.groups.inputModeration.strikeWindowHours') }}</label>
                  <input v-model.number="createForm.input_moderation_strike_window_hours" type="number" min="1" max="720" class="input w-full" />
                </div>
              </div>
              <div>
                <label class="input-label">{{ t('admin.groups.inputModeration.dedupeMinutes') }}</label>
                <input v-model.number="createForm.input_moderation_dedupe_minutes" type="number" min="1" max="1440" class="input w-full" />
              </div>
            </div>
            <ModerationPolicyEditor v-model="createForm.input_moderation_policy" :legacy-categories="createForm.input_moderation_categories" :min-confidence="createForm.input_moderation_min_confidence" />
          </div>
          <div v-else class="mt-4">
            <ModerationPolicyEditor v-model="createForm.input_moderation_policy" prefilter-only :legacy-categories="createForm.input_moderation_categories" :min-confidence="createForm.input_moderation_min_confidence" />
          </div>
        </div>

        <!-- 无效请求兜底（仅 anthropic 平台，且非订阅分组） -->
        <div
          v-if="createForm.platform === 'anthropic' && createForm.subscription_type !== 'subscription'"
          class="border-t pt-4"
        >
          <label class="input-label">{{ t('admin.groups.invalidRequestFallback.title') }}</label>
          <Select
            v-model="createForm.fallback_group_id_on_invalid_request"
            :options="invalidRequestFallbackOptions"
            :placeholder="t('admin.groups.invalidRequestFallback.noFallback')"
          />
          <p class="input-hint">{{ t('admin.groups.invalidRequestFallback.hint') }}</p>
        </div>

        <div class="border-t pt-4">
          <label class="input-label">{{ t('admin.groups.modelRates.title') }}</label>
          <textarea v-model="createForm.model_rate_multipliers_text" rows="3" class="input w-full font-mono text-sm" :placeholder="t('admin.groups.modelRates.placeholder')" />
          <p class="input-hint">{{ t('admin.groups.modelRates.hint') }}</p>
        </div>

        <!-- 分组模型拒绝列表 -->
        <div class="border-t pt-4">
          <div class="mb-1.5 flex items-center gap-1">
            <label class="text-sm font-medium text-gray-700 dark:text-gray-300">
              {{ t('admin.groups.blockedModels.title') }}
            </label>
          </div>
          <textarea
            v-model="createForm.blocked_model_patterns_text"
            rows="3"
            class="input w-full font-mono text-sm"
            :placeholder="t('admin.groups.blockedModels.placeholder')"
          />
          <p class="input-hint whitespace-pre-line">{{ t('admin.groups.blockedModels.hint') }}</p>
        </div>

        <!-- 模型路由配置（仅 anthropic 平台） -->
        <div v-if="createForm.platform === 'anthropic'" class="border-t pt-4">
          <div class="mb-1.5 flex items-center gap-1">
            <label class="text-sm font-medium text-gray-700 dark:text-gray-300">
              {{ t('admin.groups.modelRouting.title') }}
            </label>
            <!-- Help Tooltip -->
            <div class="group relative inline-flex">
              <Icon
                name="questionCircle"
                size="sm"
                :stroke-width="2"
                class="cursor-help text-gray-400 transition-colors hover:text-primary-500 dark:text-gray-500 dark:hover:text-primary-400"
              />
              <div class="pointer-events-none absolute bottom-full left-0 z-50 mb-2 w-80 opacity-0 transition-all duration-200 group-hover:pointer-events-auto group-hover:opacity-100">
                <div class="rounded-lg bg-gray-900 p-3 text-white shadow-lg dark:bg-gray-800">
                  <p class="text-xs leading-relaxed text-gray-300">
                    {{ t('admin.groups.modelRouting.tooltip') }}
                  </p>
                  <div class="absolute -bottom-1.5 left-3 h-3 w-3 rotate-45 bg-gray-900 dark:bg-gray-800"></div>
                </div>
              </div>
            </div>
          </div>
          <!-- 启用开关 -->
          <div class="flex items-center gap-3 mb-3">
            <button
              type="button"
              :disabled="createAsk"
              data-testid="model-routing-toggle"
              @click="createForm.model_routing_enabled = !createForm.model_routing_enabled"
              :class="[
                'disabled:cursor-not-allowed disabled:opacity-50',
                'relative inline-flex h-6 w-11 items-center rounded-full transition-colors',
                createForm.model_routing_enabled ? 'bg-primary-500' : 'bg-gray-300 dark:bg-dark-600'
              ]"
            >
              <span
                :class="[
                  'inline-block h-4 w-4 transform rounded-full bg-white shadow-sm transition-transform',
                  createForm.model_routing_enabled ? 'translate-x-6' : 'translate-x-1'
                ]"
              />
            </button>
            <span class="text-sm text-gray-500 dark:text-gray-400">
              {{ createForm.model_routing_enabled ? t('admin.groups.modelRouting.enabled') : t('admin.groups.modelRouting.disabled') }}
            </span>
          </div>
          <p v-if="createAsk" class="mb-3 text-xs text-amber-600 dark:text-amber-400" data-testid="model-routing-ask-disabled">
            {{ t('market.groupTier.askRoutingDisabled') }}
          </p>
          <p v-else-if="!createForm.model_routing_enabled" class="text-xs text-gray-500 dark:text-gray-400 mb-3">
            {{ t('admin.groups.modelRouting.disabledHint') }}
          </p>
          <p v-else class="text-xs text-gray-500 dark:text-gray-400 mb-3">
            {{ t('admin.groups.modelRouting.noRulesHint') }}
          </p>
          <!-- 路由规则列表（仅在启用时显示） -->
          <div v-if="createForm.model_routing_enabled" class="space-y-3">
            <div
              v-for="rule in createModelRoutingRules"
              :key="getCreateRuleRenderKey(rule)"
              class="rounded-lg border border-gray-200 p-3 dark:border-dark-600"
            >
              <div class="flex items-start gap-3">
                <div class="flex-1 space-y-2">
                  <div>
                    <label class="input-label text-xs">{{ t('admin.groups.modelRouting.modelPattern') }}</label>
                    <input
                      v-model="rule.pattern"
                      type="text"
                      class="input text-sm"
                      :placeholder="t('admin.groups.modelRouting.modelPatternPlaceholder')"
                    />
                  </div>
                  <div>
                    <label class="input-label text-xs">{{ t('admin.groups.modelRouting.accounts') }}</label>
                    <!-- 已选账号标签 -->
                    <div v-if="rule.accounts.length > 0" class="flex flex-wrap gap-1.5 mb-2">
                      <span
                        v-for="account in rule.accounts"
                        :key="account.id"
                        class="inline-flex items-center gap-1 rounded-full bg-primary-100 px-2.5 py-1 text-xs font-medium text-primary-700 dark:bg-primary-900/30 dark:text-primary-300"
                      >
                        {{ account.name }}
                        <button
                          type="button"
                          @click="removeSelectedAccount(rule, account.id)"
                          class="ml-0.5 text-primary-500 hover:text-primary-700 dark:hover:text-primary-200"
                        >
                          <Icon name="x" size="xs" />
                        </button>
                      </span>
                    </div>
                    <!-- 账号搜索输入框 -->
                    <div class="relative account-search-container">
                      <input
                        v-model="accountSearchKeyword[getCreateRuleSearchKey(rule)]"
                        type="text"
                        class="input text-sm"
                        :placeholder="t('admin.groups.modelRouting.searchAccountPlaceholder')"
                        @input="searchAccountsByRule(rule)"
                        @focus="onAccountSearchFocus(rule)"
                      />
                      <!-- 搜索结果下拉框 -->
                      <div
                        v-if="showAccountDropdown[getCreateRuleSearchKey(rule)] && accountSearchResults[getCreateRuleSearchKey(rule)]?.length > 0"
                        class="absolute z-50 mt-1 max-h-48 w-full overflow-auto rounded-lg border bg-white shadow-lg dark:border-dark-600 dark:bg-dark-800"
                      >
                        <button
                          v-for="account in accountSearchResults[getCreateRuleSearchKey(rule)]"
                          :key="account.id"
                          type="button"
                          @click="selectAccount(rule, account)"
                          class="w-full px-3 py-2 text-left text-sm hover:bg-gray-100 dark:hover:bg-dark-700"
                          :class="{ 'opacity-50': rule.accounts.some(a => a.id === account.id) }"
                          :disabled="rule.accounts.some(a => a.id === account.id)"
                        >
                          <span>{{ account.name }}</span>
                          <span class="ml-2 text-xs text-gray-400">#{{ account.id }}</span>
                        </button>
                      </div>
                    </div>
                    <p class="text-xs text-gray-400 mt-1">{{ t('admin.groups.modelRouting.accountsHint') }}</p>
                  </div>
                </div>
                <button
                  type="button"
                  @click="removeCreateRoutingRule(rule)"
                  class="mt-5 p-1.5 text-gray-400 hover:text-red-500 transition-colors"
                  :title="t('admin.groups.modelRouting.removeRule')"
                >
                  <Icon name="trash" size="sm" />
                </button>
              </div>
            </div>
          </div>
          <!-- 添加规则按钮（仅在启用时显示） -->
          <button
            v-if="createForm.model_routing_enabled"
            type="button"
            @click="addCreateRoutingRule"
            class="mt-3 flex items-center gap-1.5 text-sm text-primary-600 hover:text-primary-700 dark:text-primary-400 dark:hover:text-primary-300"
          >
            <Icon name="plus" size="sm" />
            {{ t('admin.groups.modelRouting.addRule') }}
          </button>
        </div>

      </form>

      <template #footer>
        <div class="flex justify-end gap-3 pt-4">
          <button @click="closeCreateModal" type="button" class="btn btn-secondary">
            {{ t('common.cancel') }}
          </button>
          <button
            type="submit"
            form="create-group-form"
            :disabled="submitting"
            class="btn btn-primary"
            data-tour="group-form-submit"
          >
            <svg
              v-if="submitting"
              class="-ml-1 mr-2 h-4 w-4 animate-spin"
              fill="none"
              viewBox="0 0 24 24"
            >
              <circle
                class="opacity-25"
                cx="12"
                cy="12"
                r="10"
                stroke="currentColor"
                stroke-width="4"
              ></circle>
              <path
                class="opacity-75"
                fill="currentColor"
                d="M4 12a8 8 0 018-8V0C5.373 0 0 5.373 0 12h4zm2 5.291A7.962 7.962 0 014 12H0c0 3.042 1.135 5.824 3 7.938l3-2.647z"
              ></path>
            </svg>
            {{ submitting ? t('admin.groups.creating') : t('common.create') }}
          </button>
        </div>
      </template>
    </BaseDialog>

    <!-- Edit Group Modal -->
    <BaseDialog
      :show="showEditModal"
      :title="t('admin.groups.editGroup')"
      width="normal"
      @close="closeEditModal"
    >
      <form
        v-if="editingGroup"
        id="edit-group-form"
        @submit.prevent="handleUpdateGroup"
        class="space-y-5"
      >
        <div>
          <label class="input-label">{{ t('admin.groups.form.name') }}</label>
          <input
            v-model="editForm.name"
            type="text"
            required
            class="input"
            data-tour="edit-group-form-name"
          />
        </div>
        <div>
          <label class="input-label">{{ t('admin.groups.form.description') }}</label>
          <textarea v-model="editForm.description" rows="3" class="input"></textarea>
        </div>
        <div>
          <label class="input-label">{{ t('admin.groups.form.platform') }}</label>
          <Select
            v-model="editForm.platform"
            :options="platformOptions"
            :disabled="true"
            data-tour="group-form-platform"
          />
          <p class="input-hint">{{ t('admin.groups.platformNotEditable') }}</p>
        </div>
        <!-- 从分组复制账号（编辑时） -->
        <p v-if="editAsk && copyAccountsGroupOptionsForEdit.length > 0" class="input-hint" data-testid="copy-accounts-ask-disabled">{{ t('market.groupTier.askCopyAccountsDisabled') }}</p>
        <div v-else-if="copyAccountsGroupOptionsForEdit.length > 0">
          <div class="mb-1.5 flex items-center gap-1">
            <label class="text-sm font-medium text-gray-700 dark:text-gray-300">
              {{ t('admin.groups.copyAccounts.title') }}
            </label>
            <div class="group relative inline-flex">
              <Icon
                name="questionCircle"
                size="sm"
                :stroke-width="2"
                class="cursor-help text-gray-400 transition-colors hover:text-primary-500 dark:text-gray-500 dark:hover:text-primary-400"
              />
              <div class="pointer-events-none absolute bottom-full left-0 z-50 mb-2 w-72 opacity-0 transition-all duration-200 group-hover:pointer-events-auto group-hover:opacity-100">
                <div class="rounded-lg bg-gray-900 p-3 text-white shadow-lg dark:bg-gray-800">
                  <p class="text-xs leading-relaxed text-gray-300">
                    {{ t('admin.groups.copyAccounts.tooltipEdit') }}
                  </p>
                  <div class="absolute -bottom-1.5 left-3 h-3 w-3 rotate-45 bg-gray-900 dark:bg-gray-800"></div>
                </div>
              </div>
            </div>
          </div>
          <!-- 已选分组标签 -->
          <div v-if="editForm.copy_accounts_from_group_ids.length > 0" class="flex flex-wrap gap-1.5 mb-2">
            <span
              v-for="groupId in editForm.copy_accounts_from_group_ids"
              :key="groupId"
              class="inline-flex items-center gap-1 rounded-full bg-primary-100 px-2.5 py-1 text-xs font-medium text-primary-700 dark:bg-primary-900/30 dark:text-primary-300"
            >
              {{ copyAccountsGroupOptionsForEdit.find(o => o.value === groupId)?.label || `#${groupId}` }}
              <button
                type="button"
                @click="editForm.copy_accounts_from_group_ids = editForm.copy_accounts_from_group_ids.filter(id => id !== groupId)"
                class="ml-0.5 text-primary-500 hover:text-primary-700 dark:hover:text-primary-200"
              >
                <Icon name="x" size="xs" />
              </button>
            </span>
          </div>
          <!-- 分组选择下拉 -->
          <select
            class="input"
            @change="(e) => {
              const val = Number((e.target as HTMLSelectElement).value)
              if (val && !editForm.copy_accounts_from_group_ids.includes(val)) {
                editForm.copy_accounts_from_group_ids.push(val)
              }
              (e.target as HTMLSelectElement).value = ''
            }"
          >
            <option value="">{{ t('admin.groups.copyAccounts.selectPlaceholder') }}</option>
            <option
              v-for="opt in copyAccountsGroupOptionsForEdit"
              :key="opt.value"
              :value="opt.value"
              :disabled="editForm.copy_accounts_from_group_ids.includes(opt.value)"
            >
              {{ opt.label }}
            </option>
          </select>
          <p class="input-hint">{{ t('admin.groups.copyAccounts.hintEdit') }}</p>
        </div>
        <div>
          <label class="input-label" data-testid="group-rate-label">{{ editForm.hosted_usage_enabled ? t('hostedUsage.feeRateLabel') : t('admin.groups.form.rateMultiplier') }}</label>
          <input
            v-model.number="editForm.rate_multiplier"
            type="number"
            step="0.001"
            min="0"
            required
            class="input"
            data-tour="group-form-multiplier"
          />
          <p v-if="editAsk" class="input-hint" data-testid="rate-ask-hint">{{ t('market.groupTier.askRateIgnored') }}</p>
          <p v-else-if="editForm.hosted_usage_enabled" class="input-hint">{{ t('hostedUsage.feeRateHint') }}</p>
        </div>
        <div>
          <label class="input-label">{{ t('admin.groups.requiredLevel') }}</label>
          <Select v-model="editForm.required_level_id" :options="accessLevelOptions" />
          <p class="input-hint">{{ t('admin.groups.requiredLevelHint') }}</p>
        </div>
        <div v-if="editForm.subscription_type !== 'subscription'">
          <div class="mb-1.5 flex items-center gap-1">
            <label class="text-sm font-medium text-gray-700 dark:text-gray-300">
              {{ t('admin.groups.form.exclusive') }}
            </label>
            <!-- Help Tooltip -->
            <div class="group relative inline-flex">
              <Icon
                name="questionCircle"
                size="sm"
                :stroke-width="2"
                class="cursor-help text-gray-400 transition-colors hover:text-primary-500 dark:text-gray-500 dark:hover:text-primary-400"
              />
              <!-- Tooltip Popover -->
              <div class="pointer-events-none absolute bottom-full left-0 z-50 mb-2 w-72 opacity-0 transition-all duration-200 group-hover:pointer-events-auto group-hover:opacity-100">
                <div class="rounded-lg bg-gray-900 p-3 text-white shadow-lg dark:bg-gray-800">
                  <p class="mb-2 text-xs font-medium">{{ t('admin.groups.exclusiveTooltip.title') }}</p>
                  <p class="mb-2 text-xs leading-relaxed text-gray-300">
                    {{ t('admin.groups.exclusiveTooltip.description') }}
                  </p>
                  <div class="rounded-sm bg-gray-800 p-2 dark:bg-gray-700">
                    <p class="text-xs leading-relaxed text-gray-300">
                      <span class="inline-flex items-center gap-1 text-primary-400"><Icon name="lightbulb" size="xs" /> {{ t('admin.groups.exclusiveTooltip.example') }}</span>
                      {{ t('admin.groups.exclusiveTooltip.exampleContent') }}
                    </p>
                  </div>
                  <!-- Arrow -->
                  <div class="absolute -bottom-1.5 left-3 h-3 w-3 rotate-45 bg-gray-900 dark:bg-gray-800"></div>
                </div>
              </div>
            </div>
          </div>
          <div class="flex items-center gap-3">
            <button
              type="button"
              @click="editForm.is_exclusive = !editForm.is_exclusive"
              :class="[
                'relative inline-flex h-6 w-11 items-center rounded-full transition-colors',
                editForm.is_exclusive ? 'bg-primary-500' : 'bg-gray-300 dark:bg-dark-600'
              ]"
            >
              <span
                :class="[
                  'inline-block h-4 w-4 transform rounded-full bg-white shadow-sm transition-transform',
                  editForm.is_exclusive ? 'translate-x-6' : 'translate-x-1'
                ]"
              />
            </button>
            <span class="text-sm text-gray-500 dark:text-gray-400">
              {{ editForm.is_exclusive ? t('admin.groups.exclusive') : t('admin.groups.public') }}
            </span>
          </div>
        </div>
        <div>
          <label class="input-label">{{ t('admin.groups.form.status') }}</label>
          <Select v-model="editForm.status" :options="editStatusOptions" />
        </div>

        <div v-if="supportsHostedUsage(editForm.platform)" class="rounded-lg border border-gray-200 p-4 dark:border-dark-600">
          <label class="flex items-center gap-3 text-sm font-medium text-gray-700 dark:text-gray-300">
            <input
              v-model="editForm.hosted_usage_enabled"
              type="checkbox"
              :disabled="!editForm.hosted_usage_enabled && !isHostedUsageEligible(editForm)"
              data-testid="hosted-usage-checkbox"
            />
            <span>{{ t('hostedUsage.adminLabel') }}</span>
          </label>
          <p class="input-hint">{{ t('hostedUsage.adminHint') }}</p>
          <p
            v-if="!editForm.hosted_usage_enabled && !isHostedUsageEligible(editForm)"
            class="mt-1 text-xs text-amber-600 dark:text-amber-400"
            data-testid="hosted-usage-blocked-reason"
          >
            {{ t('hostedUsage.adminBlockedReason') }}
          </p>
        </div>
        <div v-if="supportsMarketTier(editForm.platform) || editForm.market_tier" class="rounded-lg border border-gray-200 p-4 dark:border-dark-600" data-testid="market-tier-section">
          <label class="flex items-center gap-3 text-sm font-medium text-gray-700 dark:text-gray-300">
            <input
              v-model="editForm.market_tier"
              type="checkbox"
              :disabled="(!editForm.market_tier && !isMarketTierEligible(editForm)) || editAsk"
              data-testid="market-tier-checkbox"
            />
            <span>{{ t('market.groupTier.label') }}</span>
          </label>
          <p class="input-hint">{{ t('market.groupTier.hint') }}</p>
          <p
            v-if="!isMarketTierEligible(editForm)"
            class="mt-1 text-xs text-amber-600 dark:text-amber-400"
            data-testid="market-tier-blocked-reason"
          >
            {{ t('market.groupTier.blocked') }}
          </p>
          <div v-if="editForm.market_tier" class="mt-3">
            <label class="input-label" :for="`editForm-market-plan`">{{ t('market.groupTier.plan') }}</label>
            <input
              :id="`editForm-market-plan`"
              v-model.trim="editForm.market_plan"
              type="text"
              maxlength="32"
              autocomplete="off"
              spellcheck="false"
              :placeholder="marketPlanPlaceholder(editForm.platform)"
              :class="['input', editForm.market_plan && !validMarketPlan(editForm.market_plan) && 'input-error']"
              data-testid="market-plan-input"
            />
            <div v-if="marketPlanPresets(editForm.platform).length" class="mt-2 flex flex-wrap items-center gap-1.5" data-testid="market-plan-presets">
              <span class="text-xs text-gray-500 dark:text-gray-400">{{ t('market.groupTier.planPresetsHint') }}</span>
              <button
                v-for="preset in marketPlanPresets(editForm.platform)"
                :key="preset.slug"
                type="button"
                :data-testid="`market-plan-preset-${preset.slug}`"
                :class="[
                  'rounded-md border px-2 py-0.5 text-xs transition-colors',
                  editForm.market_plan === preset.slug
                    ? 'border-primary-500 bg-primary-50 text-primary-700 dark:bg-primary-900/30 dark:text-primary-300'
                    : 'border-gray-200 bg-white text-gray-600 hover:border-gray-300 dark:border-dark-600 dark:bg-dark-700 dark:text-gray-300'
                ]"
                @click="editForm.market_plan = preset.slug"
              >
                {{ preset.label }} ({{ preset.slug }})
              </button>
            </div>
            <p class="input-hint">{{ t('market.groupTier.planHint') }}</p>
            <p
              v-if="editForm.market_plan && !validMarketPlan(editForm.market_plan)"
              class="mt-1 text-xs text-red-600 dark:text-red-400"
              data-testid="market-plan-invalid"
            >
              {{ t('market.groupTier.planInvalid') }}
            </p>
          </div>
          <p v-if="editAsk" class="mt-1 text-xs text-amber-600 dark:text-amber-400" data-testid="market-ask-demote-disabled">{{ t('market.groupTier.askDemoteDisabled') }}</p>
          <p v-if="editAsk && !formMarketPlan(editForm)" class="mt-1 text-xs text-red-600 dark:text-red-400" data-testid="market-ask-needs-plan">{{ t('market.groupTier.askNeedsPlan') }}</p>
          <div v-if="editForm.market_tier" class="mt-3" data-testid="market-pricing-section">
            <label class="input-label" for="editForm-market-pricing">{{ t('market.groupTier.pricing') }}</label>
            <select id="editForm-market-pricing" class="input" :value="editAsk ? 'ask' : 'fixed'" disabled data-testid="market-pricing-readonly">
              <option value="fixed">{{ t('market.groupTier.pricingFixed') }}</option>
              <option value="ask">{{ t('market.groupTier.pricingAsk') }}</option>
            </select>
            <p class="input-hint" data-testid="market-pricing-immutable">{{ t('market.groupTier.pricingImmutable') }}</p>
            <template v-if="editAsk">
              <div class="mt-2 grid grid-cols-3 gap-3">
                <label v-for="f in ASK_FIELDS" :key="f" class="block">
                  <span class="input-label">{{ t(`market.groupTier.${ASK_LABELS[f]}`) }}</span>
                  <input
                    v-model.trim="editForm[`market_ask_${f}`]"
                    type="text"
                    inputmode="decimal"
                    autocomplete="off"
                    :class="['input', editAskProblem && editAskProblem.field === f && 'input-error']"
                    :data-testid="`market-ask-${f}`"
                  />
                </label>
              </div>
              <p class="input-hint">{{ t('market.groupTier.askRangeHint') }}</p>
              <p class="mt-1 text-xs text-amber-600 dark:text-amber-400">{{ t('market.groupTier.askRangeEditHint') }}</p>
              <p v-if="editAskProblem" class="mt-1 text-xs text-red-600 dark:text-red-400" data-testid="market-ask-range-invalid">{{ askProblemText(editAskProblem) }}</p>
              <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">{{ t('market.groupTier.askRateIgnored') }}</p>
            </template>
          </div>
        </div>
        <div class="rounded-lg border border-gray-200 p-4 dark:border-dark-600">
          <label class="flex items-center gap-3 text-sm font-medium text-gray-700 dark:text-gray-300">
            <input v-model="editForm.show_account_quota" type="checkbox" :disabled="!editForm.is_exclusive" />
            {{ t('admin.groups.showAccountQuota') }}
          </label>
          <p class="input-hint">{{ t('admin.groups.showAccountQuotaHint') }}</p>
        </div>
        <!-- Subscription Configuration -->
        <div class="mt-4 border-t pt-4">
          <div>
            <label class="input-label">{{ t('admin.groups.subscription.type') }}</label>
            <Select
              v-model="editForm.subscription_type"
              :options="subscriptionTypeOptions"
              :disabled="true"
            />
            <p class="input-hint">{{ t('admin.groups.subscription.typeNotEditable') }}</p>
          </div>

          <!-- Subscription limits (only show when subscription type is selected) -->
          <div
            v-if="editForm.subscription_type === 'subscription'"
            class="space-y-4 border-l-2 border-primary-200 pl-4 dark:border-primary-800"
          >
            <div>
              <label class="input-label">{{ t('admin.groups.subscription.fiveHourLimit') }}</label>
              <input
                v-model.number="editForm.five_hour_limit_usd"
                type="number"
                step="0.01"
                min="0"
                class="input"
                :placeholder="t('admin.groups.subscription.noLimit')"
              />
            </div>
            <div>
              <label class="input-label">{{ t('admin.groups.subscription.dailyLimit') }}</label>
              <input
                v-model.number="editForm.daily_limit_usd"
                type="number"
                step="0.01"
                min="0"
                class="input"
                :placeholder="t('admin.groups.subscription.noLimit')"
              />
            </div>
            <div>
              <label class="input-label">{{ t('admin.groups.subscription.weeklyLimit') }}</label>
              <input
                v-model.number="editForm.weekly_limit_usd"
                type="number"
                step="0.01"
                min="0"
                class="input"
                :placeholder="t('admin.groups.subscription.noLimit')"
              />
            </div>
            <div>
              <label class="input-label">{{ t('admin.groups.subscription.monthlyLimit') }}</label>
              <input
                v-model.number="editForm.monthly_limit_usd"
                type="number"
                step="0.01"
                min="0"
                class="input"
                :placeholder="t('admin.groups.subscription.noLimit')"
              />
            </div>
          </div>
          <div class="mt-3">
            <label class="input-label">{{ t('admin.groups.subscription.revenueRate') }}</label>
            <input
              v-model.number="editForm.subscription_revenue_rate"
              type="number"
              step="0.0001"
              min="0"
              max="1000"
              class="input"
              data-testid="group-subscription-revenue-rate"
              :placeholder="t('admin.groups.subscription.revenueRatePlaceholder')"
            />
            <p class="input-hint">{{ t('admin.groups.subscription.revenueRateHint') }}</p>
          </div>
        </div>

        <!-- Claude Code 客户端限制（仅 anthropic 平台） -->
        <div v-if="editForm.platform === 'anthropic'" class="border-t pt-4">
          <div class="mb-1.5 flex items-center gap-1">
            <label class="text-sm font-medium text-gray-700 dark:text-gray-300">
              {{ t('admin.groups.claudeCode.title') }}
            </label>
            <!-- Help Tooltip -->
            <div class="group relative inline-flex">
              <Icon
                name="questionCircle"
                size="sm"
                :stroke-width="2"
                class="cursor-help text-gray-400 transition-colors hover:text-primary-500 dark:text-gray-500 dark:hover:text-primary-400"
              />
              <div class="pointer-events-none absolute bottom-full left-0 z-50 mb-2 w-72 opacity-0 transition-all duration-200 group-hover:pointer-events-auto group-hover:opacity-100">
                <div class="rounded-lg bg-gray-900 p-3 text-white shadow-lg dark:bg-gray-800">
                  <p class="text-xs leading-relaxed text-gray-300">
                    {{ t('admin.groups.claudeCode.tooltip') }}
                  </p>
                  <div class="absolute -bottom-1.5 left-3 h-3 w-3 rotate-45 bg-gray-900 dark:bg-gray-800"></div>
                </div>
              </div>
            </div>
          </div>
          <div class="flex items-center gap-3">
            <button
              type="button"
              @click="editForm.claude_code_only = !editForm.claude_code_only"
              :class="[
                'relative inline-flex h-6 w-11 items-center rounded-full transition-colors',
                editForm.claude_code_only ? 'bg-primary-500' : 'bg-gray-300 dark:bg-dark-600'
              ]"
            >
              <span
                :class="[
                  'inline-block h-4 w-4 transform rounded-full bg-white shadow-sm transition-transform',
                  editForm.claude_code_only ? 'translate-x-6' : 'translate-x-1'
                ]"
              />
            </button>
            <span class="text-sm text-gray-500 dark:text-gray-400">
              {{ editForm.claude_code_only ? t('admin.groups.claudeCode.enabled') : t('admin.groups.claudeCode.disabled') }}
            </span>
          </div>
          <!-- 降级分组选择（仅当启用 claude_code_only 时显示） -->
          <div v-if="editForm.claude_code_only" class="mt-3">
            <label class="input-label">{{ t('admin.groups.claudeCode.fallbackGroup') }}</label>
            <Select
              v-model="editForm.fallback_group_id"
              :options="fallbackGroupOptionsForEdit"
              :placeholder="t('admin.groups.claudeCode.noFallback')"
            />
            <p class="input-hint">{{ t('admin.groups.claudeCode.fallbackHint') }}</p>
          </div>
          <div class="mt-4 border-t border-gray-100 pt-4 dark:border-dark-500">
            <div class="flex items-center justify-between gap-4">
              <div>
                <label class="text-sm font-medium text-gray-700 dark:text-gray-300">
                  Allow Context 1M Beta
                </label>
                <p class="input-hint mt-1">
                  Keep <code>context-1m-2025-08-07</code> when forwarding
                  <code>anthropic-beta</code> for this group.
                </p>
              </div>
              <button
                type="button"
                @click="editForm.allow_claude_context_1m_beta = !editForm.allow_claude_context_1m_beta"
                :class="[
                  'relative inline-flex h-6 w-11 items-center rounded-full transition-colors',
                  editForm.allow_claude_context_1m_beta ? 'bg-primary-500' : 'bg-gray-300 dark:bg-dark-600'
                ]"
              >
                <span
                  :class="[
                    'inline-block h-4 w-4 transform rounded-full bg-white shadow-sm transition-transform',
                    editForm.allow_claude_context_1m_beta ? 'translate-x-6' : 'translate-x-1'
                  ]"
                />
              </button>
            </div>
          </div>
          <div class="mt-4 border-t border-gray-100 pt-4 dark:border-dark-500">
            <div class="flex items-center justify-between gap-4">
              <div>
                <label class="text-sm font-medium text-gray-700 dark:text-gray-300">
                  {{ t('admin.groups.claudeCode.oauthRequestGateTitle') }}
                </label>
                <p class="input-hint mt-1">
                  {{ t('admin.groups.claudeCode.oauthRequestGateHint') }}
                </p>
              </div>
              <div class="flex items-center gap-3">
                <button
                  type="button"
                  @click="editForm.claude_oauth_request_gate_disabled = !editForm.claude_oauth_request_gate_disabled"
                  :class="[
                    'relative inline-flex h-6 w-11 shrink-0 items-center rounded-full transition-colors',
                    !editForm.claude_oauth_request_gate_disabled ? 'bg-primary-500' : 'bg-gray-300 dark:bg-dark-600'
                  ]"
                >
                  <span
                    :class="[
                      'inline-block h-4 w-4 transform rounded-full bg-white shadow-sm transition-transform',
                      !editForm.claude_oauth_request_gate_disabled ? 'translate-x-6' : 'translate-x-1'
                    ]"
                  />
                </button>
                <span class="whitespace-nowrap text-sm text-gray-500 dark:text-gray-400">
                  {{ editForm.claude_oauth_request_gate_disabled ? t('admin.groups.claudeCode.oauthRequestGateDisabled') : t('admin.groups.claudeCode.oauthRequestGateEnabled') }}
                </span>
              </div>
            </div>
          </div>
          <div class="mt-4 border-t border-gray-100 pt-4 dark:border-dark-500">
            <div class="flex items-center justify-between gap-4">
              <div>
                <label class="text-sm font-medium text-gray-700 dark:text-gray-300">
                  {{ t('admin.groups.claudeCode.disableLongSessionFailoverTitle') }}
                </label>
                <p class="input-hint mt-1">
                  {{ t('admin.groups.claudeCode.disableLongSessionFailoverHint') }}
                </p>
              </div>
              <div class="flex items-center gap-3">
                <button
                  type="button"
                  data-testid="edit-disable-long-session-failover"
                  :aria-pressed="editForm.disable_long_session_failover"
                  @click="editForm.disable_long_session_failover = !editForm.disable_long_session_failover"
                  :class="[
                    'relative inline-flex h-6 w-11 shrink-0 items-center rounded-full transition-colors',
                    editForm.disable_long_session_failover ? 'bg-primary-500' : 'bg-gray-300 dark:bg-dark-600'
                  ]"
                >
                  <span
                    :class="[
                      'inline-block h-4 w-4 transform rounded-full bg-white shadow-sm transition-transform',
                      editForm.disable_long_session_failover ? 'translate-x-6' : 'translate-x-1'
                    ]"
                  />
                </button>
                <span class="whitespace-nowrap text-sm text-gray-500 dark:text-gray-400">
                  {{ editForm.disable_long_session_failover ? t('admin.groups.claudeCode.disableLongSessionFailoverEnabled') : t('admin.groups.claudeCode.disableLongSessionFailoverDisabled') }}
                </span>
              </div>
            </div>
          </div>
          <div class="mt-4 border-t border-gray-100 pt-4 dark:border-dark-500">
            <div class="flex items-center justify-between gap-4">
              <div>
                <label class="text-sm font-medium text-gray-700 dark:text-gray-300">
                  {{ t('admin.groups.claudeCode.environmentModeTitle') }}
                </label>
                <p class="input-hint mt-1">
                  {{ t('admin.groups.claudeCode.environmentModeHint') }}
                </p>
              </div>
              <div class="w-40 shrink-0">
                <select
                  v-model="editForm.claude_environment_mode"
                  class="input"
                >
                  <option value="off">{{ t('admin.groups.claudeCode.environmentModeOff') }}</option>
                  <option value="rewrite">{{ t('admin.groups.claudeCode.environmentModeRewrite') }}</option>
                  <option value="remove">{{ t('admin.groups.claudeCode.environmentModeRemove') }}</option>
                </select>
              </div>
            </div>
          </div>
        </div>

        <div v-if="editForm.platform === 'anthropic'" class="border-t pt-4">
          <h4 class="mb-3 text-sm font-medium text-gray-700 dark:text-gray-300">
            {{ t('admin.groups.claudeEntrypoint.title') }}
          </h4>
          <ClaudeEntrypointPolicyEditor
            v-model:policy="editForm.claude_entrypoint_policy"
            v-model:allowlist="editForm.claude_entrypoint_allowlist"
            :group-id="editingGroup?.id ?? null"
            testid-prefix="editForm"
          />
        </div>

        <div v-if="editForm.platform === 'openai'" class="border-t pt-4">
          <label class="input-label">{{ t('admin.groups.clientLimits.codexPolicy') }}</label>
          <select v-model="editForm.codex_client_policy" class="input w-full">
            <option value="off">{{ t('admin.groups.clientLimits.off') }}</option>
            <option value="official_clients">{{ t('admin.groups.clientLimits.officialClients') }}</option>
            <option value="cli_only">{{ t('admin.groups.clientLimits.cliOnly') }}</option>
            <option value="local_proxy_only">{{ t('admin.groups.clientLimits.localProxyOnly') }}</option>
          </select>
          <label class="mt-3 flex items-start gap-2">
            <input
              v-model="editForm.codex_cn_timezone_guard"
              type="checkbox"
              class="mt-0.5 h-4 w-4 rounded border-gray-300 text-primary-600 focus:ring-primary-500"
              data-testid="editForm-codex-cn-timezone-guard"
            />
            <span>
              <span class="text-sm text-gray-700 dark:text-gray-300">{{ t('admin.groups.clientLimits.codexCnTimezoneGuard') }}</span>
              <span class="input-hint mt-1 block">{{ t('admin.groups.clientLimits.codexCnTimezoneGuardHint') }}</span>
            </span>
          </label>
          <div v-if="editForm.codex_cn_timezone_guard" class="mt-3 pl-6">
            <label class="input-label">{{ t('admin.groups.clientLimits.codexTimezoneAction') }}</label>
            <select
              v-model="editForm.codex_timezone_action"
              class="input w-full"
              data-testid="editForm-codex-timezone-action"
            >
              <option value="reject">{{ t('admin.groups.clientLimits.codexTimezoneActionReject') }}</option>
              <option value="rewrite">{{ t('admin.groups.clientLimits.codexTimezoneActionRewrite') }}</option>
            </select>
            <p class="input-hint mt-1">
              {{ editForm.codex_timezone_action === 'rewrite'
                ? t('admin.groups.clientLimits.codexTimezoneActionRewriteHint')
                : t('admin.groups.clientLimits.codexTimezoneActionRejectHint') }}
            </p>
          </div>
        </div>

        <div class="border-t pt-4">
          <label class="input-label">{{ t('admin.groups.clientLimits.clientAttestationPolicy') }}</label>
          <select v-model="editForm.client_attestation_policy" class="input w-full" data-testid="editForm-client-attestation-policy">
            <option value="off">{{ t('admin.groups.clientLimits.clientAttestationPolicyOff') }}</option>
            <option value="observe">{{ t('admin.groups.clientLimits.clientAttestationPolicyObserve') }}</option>
          </select>
          <p class="input-hint mt-1">{{ t('admin.groups.clientLimits.clientAttestationPolicyHint') }}</p>
        </div>

        <!-- 异步用户输入审核 -->
        <div class="border-t border-gray-200 pt-4 dark:border-dark-400">
          <h4 class="mb-3 text-sm font-medium text-gray-700 dark:text-gray-300">
            {{ t('admin.groups.inputModeration.title') }}
          </h4>
          <div class="flex items-center justify-between gap-4">
            <div>
              <label class="text-sm text-gray-600 dark:text-gray-400">
                {{ t('admin.groups.inputModeration.enabled') }}
              </label>
              <p class="input-hint mt-1">{{ t('admin.groups.inputModeration.hint') }}</p>
            </div>
            <button
              type="button"
              @click="editForm.input_moderation_enabled = !editForm.input_moderation_enabled"
              :class="[
                'relative inline-flex h-6 w-11 shrink-0 items-center rounded-full transition-colors',
                editForm.input_moderation_enabled ? 'bg-primary-500' : 'bg-gray-300 dark:bg-dark-600'
              ]"
            >
              <span
                :class="[
                  'inline-block h-4 w-4 transform rounded-full bg-white shadow-sm transition-transform',
                  editForm.input_moderation_enabled ? 'translate-x-6' : 'translate-x-1'
                ]"
              />
            </button>
          </div>
          <div v-if="editForm.input_moderation_enabled" class="mt-4 space-y-3">
            <div class="flex items-center justify-between gap-4">
              <div>
                <label class="text-sm text-gray-600 dark:text-gray-400">
                  {{ t('admin.groups.inputModeration.autoDisable') }}
                </label>
                <p class="input-hint mt-1">{{ t('admin.groups.inputModeration.autoDisableHint') }}</p>
              </div>
              <button
                type="button"
                @click="editForm.input_moderation_auto_disable_user = !editForm.input_moderation_auto_disable_user"
                :class="[
                  'relative inline-flex h-6 w-11 shrink-0 items-center rounded-full transition-colors',
                  editForm.input_moderation_auto_disable_user ? 'bg-red-500' : 'bg-gray-300 dark:bg-dark-600'
                ]"
              >
                <span
                  :class="[
                    'inline-block h-4 w-4 transform rounded-full bg-white shadow-sm transition-transform',
                    editForm.input_moderation_auto_disable_user ? 'translate-x-6' : 'translate-x-1'
                  ]"
                />
              </button>
            </div>
            <div v-if="editForm.input_moderation_auto_disable_user" class="space-y-3">
 <div><label class="input-label">{{ t('admin.groups.inputModeration.minConfidence') }}</label><input v-model.number="editForm.input_moderation_min_confidence" type="number" min="1" max="100" class="input w-full" /></div>
              <div>
                <label class="input-label">{{ t('admin.groups.inputModeration.actionMode') }}</label>
                <select v-model="editForm.input_moderation_action_mode" class="input w-full">
                  <option value="warn_then_cooldown">{{ t('admin.groups.inputModeration.warnThenCooldown') }}</option>
 <option value="warn_then_disable">{{ t('admin.groups.inputModeration.warnThenDisable') }}</option>
 <option value="cooldown_then_disable">{{ t('admin.groups.inputModeration.cooldownThenDisable') }}</option>
                  <option value="immediate_disable">{{ t('admin.groups.inputModeration.immediateDisable') }}</option>
                </select>
              </div>
              <div v-if="editForm.input_moderation_action_mode !== 'immediate_disable'" class="grid gap-3 sm:grid-cols-3">
                <div>
                  <label class="input-label">{{ t('admin.groups.inputModeration.cooldownMinutes') }}</label>
                  <input v-model.number="editForm.input_moderation_cooldown_minutes" type="number" min="1" max="1440" class="input w-full" />
                </div>
                <div>
                  <label class="input-label">{{ t('admin.groups.inputModeration.disableAfterHits') }}</label>
                  <input v-model.number="editForm.input_moderation_disable_after_hits" type="number" min="1" max="20" class="input w-full" />
                </div>
                <div>
                  <label class="input-label">{{ t('admin.groups.inputModeration.strikeWindowHours') }}</label>
                  <input v-model.number="editForm.input_moderation_strike_window_hours" type="number" min="1" max="720" class="input w-full" />
                </div>
              </div>
              <div>
                <label class="input-label">{{ t('admin.groups.inputModeration.dedupeMinutes') }}</label>
                <input v-model.number="editForm.input_moderation_dedupe_minutes" type="number" min="1" max="1440" class="input w-full" />
              </div>
            </div>
            <ModerationPolicyEditor v-model="editForm.input_moderation_policy" :legacy-categories="editForm.input_moderation_categories" :min-confidence="editForm.input_moderation_min_confidence" />
          </div>
          <div v-else class="mt-4">
            <ModerationPolicyEditor v-model="editForm.input_moderation_policy" prefilter-only :legacy-categories="editForm.input_moderation_categories" :min-confidence="editForm.input_moderation_min_confidence" />
          </div>
        </div>

        <!-- 无效请求兜底（仅 anthropic 平台，且非订阅分组） -->
        <div
          v-if="editForm.platform === 'anthropic' && editForm.subscription_type !== 'subscription'"
          class="border-t pt-4"
        >
          <label class="input-label">{{ t('admin.groups.invalidRequestFallback.title') }}</label>
          <Select
            v-model="editForm.fallback_group_id_on_invalid_request"
            :options="invalidRequestFallbackOptionsForEdit"
            :placeholder="t('admin.groups.invalidRequestFallback.noFallback')"
          />
          <p class="input-hint">{{ t('admin.groups.invalidRequestFallback.hint') }}</p>
        </div>

        <div class="border-t pt-4">
          <label class="input-label">{{ t('admin.groups.modelRates.title') }}</label>
          <textarea v-model="editForm.model_rate_multipliers_text" rows="3" class="input w-full font-mono text-sm" :placeholder="t('admin.groups.modelRates.placeholder')" />
          <p class="input-hint">{{ t('admin.groups.modelRates.hint') }}</p>
        </div>

        <!-- 分组模型拒绝列表 -->
        <div class="border-t pt-4">
          <div class="mb-1.5 flex items-center gap-1">
            <label class="text-sm font-medium text-gray-700 dark:text-gray-300">
              {{ t('admin.groups.blockedModels.title') }}
            </label>
          </div>
          <textarea
            v-model="editForm.blocked_model_patterns_text"
            rows="3"
            class="input w-full font-mono text-sm"
            :placeholder="t('admin.groups.blockedModels.placeholder')"
          />
          <p class="input-hint whitespace-pre-line">{{ t('admin.groups.blockedModels.hint') }}</p>
        </div>

        <!-- 模型路由配置（仅 anthropic 平台） -->
        <div v-if="editForm.platform === 'anthropic'" class="border-t pt-4">
          <div class="mb-1.5 flex items-center gap-1">
            <label class="text-sm font-medium text-gray-700 dark:text-gray-300">
              {{ t('admin.groups.modelRouting.title') }}
            </label>
            <!-- Help Tooltip -->
            <div class="group relative inline-flex">
              <Icon
                name="questionCircle"
                size="sm"
                :stroke-width="2"
                class="cursor-help text-gray-400 transition-colors hover:text-primary-500 dark:text-gray-500 dark:hover:text-primary-400"
              />
              <div class="pointer-events-none absolute bottom-full left-0 z-50 mb-2 w-80 opacity-0 transition-all duration-200 group-hover:pointer-events-auto group-hover:opacity-100">
                <div class="rounded-lg bg-gray-900 p-3 text-white shadow-lg dark:bg-gray-800">
                  <p class="text-xs leading-relaxed text-gray-300">
                    {{ t('admin.groups.modelRouting.tooltip') }}
                  </p>
                  <div class="absolute -bottom-1.5 left-3 h-3 w-3 rotate-45 bg-gray-900 dark:bg-gray-800"></div>
                </div>
              </div>
            </div>
          </div>
          <!-- 启用开关 -->
          <div class="flex items-center gap-3 mb-3">
            <button
              type="button"
              :disabled="editAsk"
              data-testid="model-routing-toggle"
              @click="editForm.model_routing_enabled = !editForm.model_routing_enabled"
              :class="[
                'disabled:cursor-not-allowed disabled:opacity-50',
                'relative inline-flex h-6 w-11 items-center rounded-full transition-colors',
                editForm.model_routing_enabled ? 'bg-primary-500' : 'bg-gray-300 dark:bg-dark-600'
              ]"
            >
              <span
                :class="[
                  'inline-block h-4 w-4 transform rounded-full bg-white shadow-sm transition-transform',
                  editForm.model_routing_enabled ? 'translate-x-6' : 'translate-x-1'
                ]"
              />
            </button>
            <span class="text-sm text-gray-500 dark:text-gray-400">
              {{ editForm.model_routing_enabled ? t('admin.groups.modelRouting.enabled') : t('admin.groups.modelRouting.disabled') }}
            </span>
          </div>
          <p v-if="editAsk" class="mb-3 text-xs text-amber-600 dark:text-amber-400" data-testid="model-routing-ask-disabled">
            {{ t('market.groupTier.askRoutingDisabled') }}
          </p>
          <p v-else-if="!editForm.model_routing_enabled" class="text-xs text-gray-500 dark:text-gray-400 mb-3">
            {{ t('admin.groups.modelRouting.disabledHint') }}
          </p>
          <p v-else class="text-xs text-gray-500 dark:text-gray-400 mb-3">
            {{ t('admin.groups.modelRouting.noRulesHint') }}
          </p>
          <!-- 路由规则列表（仅在启用时显示） -->
          <div v-if="editForm.model_routing_enabled" class="space-y-3">
            <div
              v-for="rule in editModelRoutingRules"
              :key="getEditRuleRenderKey(rule)"
              class="rounded-lg border border-gray-200 p-3 dark:border-dark-600"
            >
              <div class="flex items-start gap-3">
                <div class="flex-1 space-y-2">
                  <div>
                    <label class="input-label text-xs">{{ t('admin.groups.modelRouting.modelPattern') }}</label>
                    <input
                      v-model="rule.pattern"
                      type="text"
                      class="input text-sm"
                      :placeholder="t('admin.groups.modelRouting.modelPatternPlaceholder')"
                    />
                  </div>
                  <div>
                    <label class="input-label text-xs">{{ t('admin.groups.modelRouting.accounts') }}</label>
                    <!-- 已选账号标签 -->
                    <div v-if="rule.accounts.length > 0" class="flex flex-wrap gap-1.5 mb-2">
                      <span
                        v-for="account in rule.accounts"
                        :key="account.id"
                        class="inline-flex items-center gap-1 rounded-full bg-primary-100 px-2.5 py-1 text-xs font-medium text-primary-700 dark:bg-primary-900/30 dark:text-primary-300"
                      >
                        {{ account.name }}
                        <button
                          type="button"
                          @click="removeSelectedAccount(rule, account.id, true)"
                          class="ml-0.5 text-primary-500 hover:text-primary-700 dark:hover:text-primary-200"
                        >
                          <Icon name="x" size="xs" />
                        </button>
                      </span>
                    </div>
                    <!-- 账号搜索输入框 -->
                    <div class="relative account-search-container">
                      <input
                        v-model="accountSearchKeyword[getEditRuleSearchKey(rule)]"
                        type="text"
                        class="input text-sm"
                        :placeholder="t('admin.groups.modelRouting.searchAccountPlaceholder')"
                        @input="searchAccountsByRule(rule, true)"
                        @focus="onAccountSearchFocus(rule, true)"
                      />
                      <!-- 搜索结果下拉框 -->
                      <div
                        v-if="showAccountDropdown[getEditRuleSearchKey(rule)] && accountSearchResults[getEditRuleSearchKey(rule)]?.length > 0"
                        class="absolute z-50 mt-1 max-h-48 w-full overflow-auto rounded-lg border bg-white shadow-lg dark:border-dark-600 dark:bg-dark-800"
                      >
                        <button
                          v-for="account in accountSearchResults[getEditRuleSearchKey(rule)]"
                          :key="account.id"
                          type="button"
                          @click="selectAccount(rule, account, true)"
                          class="w-full px-3 py-2 text-left text-sm hover:bg-gray-100 dark:hover:bg-dark-700"
                          :class="{ 'opacity-50': rule.accounts.some(a => a.id === account.id) }"
                          :disabled="rule.accounts.some(a => a.id === account.id)"
                        >
                          <span>{{ account.name }}</span>
                          <span class="ml-2 text-xs text-gray-400">#{{ account.id }}</span>
                        </button>
                      </div>
                    </div>
                    <p class="text-xs text-gray-400 mt-1">{{ t('admin.groups.modelRouting.accountsHint') }}</p>
                  </div>
                </div>
                <button
                  type="button"
                  @click="removeEditRoutingRule(rule)"
                  class="mt-5 p-1.5 text-gray-400 hover:text-red-500 transition-colors"
                  :title="t('admin.groups.modelRouting.removeRule')"
                >
                  <Icon name="trash" size="sm" />
                </button>
              </div>
            </div>
          </div>
          <!-- 添加规则按钮（仅在启用时显示） -->
          <button
            v-if="editForm.model_routing_enabled"
            type="button"
            @click="addEditRoutingRule"
            class="mt-3 flex items-center gap-1.5 text-sm text-primary-600 hover:text-primary-700 dark:text-primary-400 dark:hover:text-primary-300"
          >
            <Icon name="plus" size="sm" />
            {{ t('admin.groups.modelRouting.addRule') }}
          </button>
        </div>

      </form>

      <template #footer>
        <div class="flex justify-end gap-3 pt-4">
          <button @click="closeEditModal" type="button" class="btn btn-secondary">
            {{ t('common.cancel') }}
          </button>
          <button
            type="submit"
            form="edit-group-form"
            :disabled="submitting"
            class="btn btn-primary"
            data-tour="group-form-submit"
          >
            <svg
              v-if="submitting"
              class="-ml-1 mr-2 h-4 w-4 animate-spin"
              fill="none"
              viewBox="0 0 24 24"
            >
              <circle
                class="opacity-25"
                cx="12"
                cy="12"
                r="10"
                stroke="currentColor"
                stroke-width="4"
              ></circle>
              <path
                class="opacity-75"
                fill="currentColor"
                d="M4 12a8 8 0 018-8V0C5.373 0 0 5.373 0 12h4zm2 5.291A7.962 7.962 0 014 12H0c0 3.042 1.135 5.824 3 7.938l3-2.647z"
              ></path>
            </svg>
            {{ submitting ? t('admin.groups.updating') : t('common.update') }}
          </button>
        </div>
      </template>
    </BaseDialog>

    <!-- Delete Confirmation Dialog -->
    <ConfirmDialog
      :show="showDeleteDialog"
      :title="t('admin.groups.deleteGroup')"
      :message="deleteConfirmMessage"
      :confirm-text="t('common.delete')"
      :cancel-text="t('common.cancel')"
      :danger="true"
      @confirm="confirmDelete"
      @cancel="showDeleteDialog = false"
    />

    <!-- Sort Order Modal -->
    <BaseDialog
      :show="showSortModal"
      :title="t('admin.groups.sortOrder')"
      width="normal"
      @close="closeSortModal"
    >
      <div class="space-y-4">
        <p class="text-sm text-gray-500 dark:text-gray-400">
          {{ t('admin.groups.sortOrderHint') }}
        </p>
        <VueDraggable
          v-model="sortableGroups"
          :animation="200"
          class="space-y-2"
        >
          <div
            v-for="group in sortableGroups"
            :key="group.id"
            class="flex cursor-grab items-center gap-3 rounded-lg border border-gray-200 bg-white p-3 transition-shadow hover:shadow-md active:cursor-grabbing dark:border-dark-600 dark:bg-dark-700"
          >
            <div class="text-gray-400">
              <Icon name="menu" size="md" />
            </div>
            <div class="flex-1">
              <div class="font-medium text-gray-900 dark:text-white">{{ group.name }}</div>
              <div class="text-xs text-gray-500 dark:text-gray-400">
                <span
                  :class="[
                    'inline-flex items-center gap-1 rounded-full px-2 py-0.5 text-xs font-medium',
                    group.platform === 'anthropic'
                      ? 'bg-orange-100 text-orange-700 dark:bg-orange-900/30 dark:text-orange-400'
                      : group.platform === 'openai'
                        ? 'bg-emerald-100 text-emerald-700 dark:bg-emerald-900/30 dark:text-emerald-400'
                        : group.platform === 'antigravity' && isGroupWritablePlatform(group.platform)
                          ? 'bg-sky-100 text-sky-700 dark:bg-sky-900/30 dark:text-sky-400'
                          : 'bg-gray-100 text-gray-700 dark:bg-dark-700 dark:text-gray-300'
                  ]"
                >
                  {{ groupPlatformLabel(group.platform) }}
                </span>
              </div>
            </div>
            <div class="text-sm text-gray-400">
              #{{ group.id }}
            </div>
          </div>
        </VueDraggable>
      </div>

      <template #footer>
        <div class="flex justify-end gap-3 pt-4">
          <button @click="closeSortModal" type="button" class="btn btn-secondary">
            {{ t('common.cancel') }}
          </button>
          <button
            @click="saveSortOrder"
            :disabled="sortSubmitting"
            class="btn btn-primary"
          >
            <svg
              v-if="sortSubmitting"
              class="-ml-1 mr-2 h-4 w-4 animate-spin"
              fill="none"
              viewBox="0 0 24 24"
            >
              <circle
                class="opacity-25"
                cx="12"
                cy="12"
                r="10"
                stroke="currentColor"
                stroke-width="4"
              ></circle>
              <path
                class="opacity-75"
                fill="currentColor"
                d="M4 12a8 8 0 018-8V0C5.373 0 0 5.373 0 12h4zm2 5.291A7.962 7.962 0 014 12H0c0 3.042 1.135 5.824 3 7.938l3-2.647z"
              ></path>
            </svg>
            {{ sortSubmitting ? t('common.saving') : t('common.save') }}
          </button>
        </div>
      </template>
    </BaseDialog>

    <!-- Group Rate Multipliers Modal -->
    <GroupRateMultipliersModal
      :show="showRateMultipliersModal"
      :group="rateMultipliersGroup"
      @close="showRateMultipliersModal = false"
      @success="loadGroups"
    />
  </AppLayout>
</template>

<script setup lang="ts">
import { ref, reactive, computed, onMounted, onUnmounted, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useAppStore } from '@/stores/app'
import { useOnboardingStore } from '@/stores/onboarding'
import { adminAPI } from '@/api/admin'
import type { InputModerationPolicy, AccessLevel, AdminGroup, ClaudeEntrypointPolicy, ClaudeEnvironmentMode, GroupPlatform, SubscriptionType } from '@/types'
import type { Column } from '@/components/common/types'
import AppLayout from '@/components/layout/AppLayout.vue'
import TablePageLayout from '@/components/layout/TablePageLayout.vue'
import DataTable from '@/components/common/DataTable.vue'
import Pagination from '@/components/common/Pagination.vue'
import BaseDialog from '@/components/common/BaseDialog.vue'
import ConfirmDialog from '@/components/common/ConfirmDialog.vue'
import EmptyState from '@/components/common/EmptyState.vue'
import Select from '@/components/common/Select.vue'
import PlatformIcon from '@/components/common/PlatformIcon.vue'
import Icon from '@/components/icons/Icon.vue'
import GroupRateMultipliersModal from '@/components/admin/group/GroupRateMultipliersModal.vue'
import ModerationPolicyEditor from '@/components/admin/group/ModerationPolicyEditor.vue'
import ClaudeEntrypointPolicyEditor from '@/components/admin/group/ClaudeEntrypointPolicyEditor.vue'
import GroupCapacityBadge from '@/components/common/GroupCapacityBadge.vue'
import { VueDraggable } from 'vue-draggable-plus'
import { createStableObjectKeyResolver } from '@/utils/stableObjectKey'
import { isHostedUsageEligible, supportsHostedUsage } from '@/utils/hostedUsage'
import { groupWritablePlatforms, isGroupWritablePlatform, platformLabel } from '@/utils/platforms'
import { loadAntigravityPlatformSwitch } from '@/composables/useAntigravitySwitch'
import { loadGrokPlatformSwitch } from '@/composables/useGrokSwitch'
import {
  checkAskRange,
  groupAskRange,
  isAskGroup,
  isMarketTierEligible,
  marketErrorCode,
  marketErrorText,
  marketPlanPresets,
  priceText,
  rateUnits,
  samePrice,
  supportsMarketTier,
  validMarketPlan,
  type AskRange,
  type RangeProblem
} from '@/utils/market'
import { useKeyedDebouncedSearch } from '@/composables/useKeyedDebouncedSearch'
import { getPersistedPageSize } from '@/composables/usePersistedPageSize'

const { t } = useI18n()
const appStore = useAppStore()
const onboardingStore = useOnboardingStore()

const columns = computed<Column[]>(() => [
  { key: 'name', label: t('admin.groups.columns.name'), sortable: true },
  { key: 'platform', label: t('admin.groups.columns.platform'), sortable: true },
  { key: 'billing_type', label: t('admin.groups.columns.billingType'), sortable: true },
  { key: 'rate_multiplier', label: t('admin.groups.columns.rateMultiplier'), sortable: true },
  { key: 'is_exclusive', label: t('admin.groups.columns.type'), sortable: true },
  { key: 'account_count', label: t('admin.groups.columns.accounts'), sortable: true },
  { key: 'capacity', label: t('admin.groups.columns.capacity'), sortable: false },
  { key: 'usage', label: t('admin.groups.columns.usage'), sortable: false },
  { key: 'status', label: t('admin.groups.columns.status'), sortable: true },
  { key: 'actions', label: t('admin.groups.columns.actions'), sortable: false }
])

// Filter options
const statusOptions = computed(() => [
  { value: '', label: t('admin.groups.allStatus') },
  { value: 'active', label: t('admin.accounts.status.active') },
  { value: 'inactive', label: t('admin.accounts.status.inactive') }
])

const exclusiveOptions = computed(() => [
  { value: '', label: t('admin.groups.allGroups') },
  { value: 'true', label: t('admin.groups.exclusive') },
  { value: 'false', label: t('admin.groups.nonExclusive') }
])

// Antigravity is offered only while the server's platform switch is on (loaded on mount; unknown = off).
const platformOptions = computed(() => groupWritablePlatforms().map((value) => ({ value, label: platformLabel(value) })))

const platformFilterOptions = computed(() => [
  { value: '', label: t('admin.groups.allPlatforms') },
  ...platformOptions.value
])

// Historic groups of a retired / unknown platform stay listed but read-only
// (antigravity too, unless its platform switch is on).
const isRetiredPlatform = (platform: string) => !isGroupWritablePlatform(platform)

// Platform name for a group row; unknown (retired) values are shown as stored.
const groupPlatformLabel = (platform: string) =>
  isGroupWritablePlatform(platform) ? t('admin.groups.platforms.' + platform) : platform

const editStatusOptions = computed(() => [
  { value: 'active', label: t('admin.accounts.status.active') },
  { value: 'inactive', label: t('admin.accounts.status.inactive') }
])

const subscriptionTypeOptions = computed(() => [
  { value: 'standard', label: t('admin.groups.subscription.standard') },
  { value: 'subscription', label: t('admin.groups.subscription.subscription') }
])

// 降级分组选项（创建时）- 仅包含 anthropic 平台且未启用 claude_code_only 的分组
const fallbackGroupOptions = computed(() => {
  const options: { value: number | null; label: string }[] = [
    { value: null, label: t('admin.groups.claudeCode.noFallback') }
  ]
  const eligibleGroups = groups.value.filter(
    (g) => g.platform === 'anthropic' && !g.claude_code_only && g.status === 'active' && !g.hosted_usage_enabled && !g.market_tier
  )
  eligibleGroups.forEach((g) => {
    options.push({ value: g.id, label: g.name })
  })
  return options
})

// 降级分组选项（编辑时）- 排除自身
const fallbackGroupOptionsForEdit = computed(() => {
  const options: { value: number | null; label: string }[] = [
    { value: null, label: t('admin.groups.claudeCode.noFallback') }
  ]
  const currentId = editingGroup.value?.id
  const eligibleGroups = groups.value.filter(
    (g) => g.platform === 'anthropic' && !g.claude_code_only && g.status === 'active' && !g.hosted_usage_enabled && !g.market_tier && g.id !== currentId
  )
  eligibleGroups.forEach((g) => {
    options.push({ value: g.id, label: g.name })
  })
  return options
})

// 无效请求兜底分组选项（创建时）- 仅包含 anthropic 平台、非订阅且未配置兜底的分组
const invalidRequestFallbackOptions = computed(() => {
  const options: { value: number | null; label: string }[] = [
    { value: null, label: t('admin.groups.invalidRequestFallback.noFallback') }
  ]
  const eligibleGroups = groups.value.filter(
    (g) =>
      g.platform === 'anthropic' &&
      g.status === 'active' &&
      g.subscription_type !== 'subscription' &&
      !g.hosted_usage_enabled &&
      !g.market_tier &&
      g.fallback_group_id_on_invalid_request === null
  )
  eligibleGroups.forEach((g) => {
    options.push({ value: g.id, label: g.name })
  })
  return options
})

// 无效请求兜底分组选项（编辑时）- 排除自身
const invalidRequestFallbackOptionsForEdit = computed(() => {
  const options: { value: number | null; label: string }[] = [
    { value: null, label: t('admin.groups.invalidRequestFallback.noFallback') }
  ]
  const currentId = editingGroup.value?.id
  const eligibleGroups = groups.value.filter(
    (g) =>
      g.platform === 'anthropic' &&
      g.status === 'active' &&
      g.subscription_type !== 'subscription' &&
      !g.hosted_usage_enabled &&
      !g.market_tier &&
      g.fallback_group_id_on_invalid_request === null &&
      g.id !== currentId
  )
  eligibleGroups.forEach((g) => {
    options.push({ value: g.id, label: g.name })
  })
  return options
})

// 复制账号的源分组选项（创建时）- 仅包含相同平台且有账号的分组
const copyAccountsGroupOptions = computed(() => {
  const eligibleGroups = groups.value.filter(
    (g) => g.platform === createForm.platform && (g.account_count || 0) > 0
  )
  return eligibleGroups.map((g) => ({
    value: g.id,
    label: `${g.name} (${g.account_count || 0} 个账号)`
  }))
})

// 复制账号的源分组选项（编辑时）- 仅包含相同平台且有账号的分组，排除自身
const copyAccountsGroupOptionsForEdit = computed(() => {
  const currentId = editingGroup.value?.id
  const eligibleGroups = groups.value.filter(
    (g) => g.platform === editForm.platform && (g.account_count || 0) > 0 && g.id !== currentId
  )
  return eligibleGroups.map((g) => ({
    value: g.id,
    label: `${g.name} (${g.account_count || 0} 个账号)`
  }))
})

const groups = ref<AdminGroup[]>([])
const accessLevels = ref<AccessLevel[]>([])

const accessLevelOptions = computed(() => [
  { value: null, label: t('admin.groups.noRequiredLevel') },
  ...accessLevels.value.map((level) => ({ value: level.id, label: `${level.name} (≥ ${level.balance_threshold})` }))
])
const loading = ref(false)
const usageMap = ref<Map<number, { today_cost: number; total_cost: number }>>(new Map())
const usageLoading = ref(false)
const capacityMap = ref<Map<number, { concurrencyUsed: number; concurrencyMax: number; sessionsUsed: number; sessionsMax: number; rpmUsed: number; rpmMax: number }>>(new Map())
const searchQuery = ref('')
const filters = reactive({
  platform: '',
  status: '',
  is_exclusive: ''
})
const pagination = reactive({
  page: 1,
  page_size: getPersistedPageSize(),
  total: 0,
  pages: 0
})

let abortController: AbortController | null = null

const showCreateModal = ref(false)
const showEditModal = ref(false)
const showDeleteDialog = ref(false)
const showSortModal = ref(false)
const submitting = ref(false)
const sortSubmitting = ref(false)
const editingGroup = ref<AdminGroup | null>(null)
const deletingGroup = ref<AdminGroup | null>(null)
const showRateMultipliersModal = ref(false)
const rateMultipliersGroup = ref<AdminGroup | null>(null)
const sortableGroups = ref<AdminGroup[]>([])



// Mirrors service.DefaultClaudeEntrypointAllowlist (migration 117 default).
const DEFAULT_CLAUDE_ENTRYPOINT_ALLOWLIST = ['cli', 'claude-vscode', 'sdk-cli']

const createForm = reactive({
  name: '',
  description: '',
  platform: 'anthropic' as GroupPlatform,
  rate_multiplier: 1.0,
  required_level_id: null as number | null,
  is_exclusive: false,
  show_account_quota: false,
  hosted_usage_enabled: false,
  market_tier: false,
  /** 套餐 as typed ('' = none); sent only for a tier. */
  market_plan: '',
  /** Chosen here only (immutable afterwards); 'ask' = free price, with the range below. */
  market_pricing: 'fixed' as 'fixed' | 'ask',
  market_ask_min: '',
  market_ask_max: '',
  market_ask_step: '',
  subscription_type: 'standard' as SubscriptionType,
  five_hour_limit_usd: null as number | null,
  daily_limit_usd: null as number | null,
  weekly_limit_usd: null as number | null,
  monthly_limit_usd: null as number | null,
  // 统计用订阅折算倍率（元 / $1 订阅额度），null = 未配置
  subscription_revenue_rate: null as number | null,
  // Claude Code 客户端限制（仅 anthropic 平台使用）
  claude_code_only: false,
  allow_claude_context_1m_beta: false,
  claude_oauth_request_gate_disabled: false,
  disable_long_session_failover: false,
  claude_environment_mode: 'off' as ClaudeEnvironmentMode,
  fallback_group_id: null as number | null,
  fallback_group_id_on_invalid_request: null as number | null,
  blocked_model_patterns_text: '',
  model_rate_multipliers_text: '',
  input_moderation_enabled: false,
  input_moderation_auto_disable_user: false,
  input_moderation_categories: ['Jailbreak', 'PII', 'Non-violent Illegal Acts', 'Unethical Acts'] as string[],
  input_moderation_action_mode: 'warn_then_cooldown' as 'warn_then_cooldown' | 'warn_then_disable' | 'cooldown_then_disable' | 'immediate_disable',
  input_moderation_cooldown_minutes: 30,
  input_moderation_disable_after_hits: 3,
 input_moderation_min_confidence: 90,
 input_moderation_policy: null as InputModerationPolicy | null,
  input_moderation_strike_window_hours: 24,
  input_moderation_dedupe_minutes: 5,
  codex_client_policy: 'off' as 'off' | 'official_clients' | 'cli_only' | 'local_proxy_only',
  codex_cn_timezone_guard: false,
  codex_timezone_action: 'reject' as 'reject' | 'rewrite',
  client_attestation_policy: 'off' as 'off' | 'observe',
  claude_device_limit_mode: 'off' as 'off' | 'audit' | 'enforce',
  claude_entrypoint_policy: 'off' as ClaudeEntrypointPolicy,
  claude_entrypoint_allowlist: [...DEFAULT_CLAUDE_ENTRYPOINT_ALLOWLIST] as string[],
  claude_device_base_limit: 1,
  // 模型路由开关
  model_routing_enabled: false,
  // 从分组复制账号
  copy_accounts_from_group_ids: [] as number[]
})

// 简单账号类型（用于模型路由选择）
interface SimpleAccount {
  id: number
  name: string
}

// 模型路由规则类型
interface ModelRoutingRule {
  pattern: string
  accounts: SimpleAccount[] // 选中的账号对象数组
}

// 创建表单的模型路由规则
const createModelRoutingRules = ref<ModelRoutingRule[]>([])

// 编辑表单的模型路由规则
const editModelRoutingRules = ref<ModelRoutingRule[]>([])

// 规则对象稳定 key（避免使用 index 导致状态错位）
const resolveCreateRuleKey = createStableObjectKeyResolver<ModelRoutingRule>('create-rule')
const resolveEditRuleKey = createStableObjectKeyResolver<ModelRoutingRule>('edit-rule')

const getCreateRuleRenderKey = (rule: ModelRoutingRule) => resolveCreateRuleKey(rule)
const getEditRuleRenderKey = (rule: ModelRoutingRule) => resolveEditRuleKey(rule)

const getCreateRuleSearchKey = (rule: ModelRoutingRule) => `create-${resolveCreateRuleKey(rule)}`
const getEditRuleSearchKey = (rule: ModelRoutingRule) => `edit-${resolveEditRuleKey(rule)}`

const getRuleSearchKey = (rule: ModelRoutingRule, isEdit: boolean = false) => {
  return isEdit ? getEditRuleSearchKey(rule) : getCreateRuleSearchKey(rule)
}

// 账号搜索相关状态
const accountSearchKeyword = ref<Record<string, string>>({})
const accountSearchResults = ref<Record<string, SimpleAccount[]>>({})
const showAccountDropdown = ref<Record<string, boolean>>({})

const clearAccountSearchStateByKey = (key: string) => {
  delete accountSearchKeyword.value[key]
  delete accountSearchResults.value[key]
  delete showAccountDropdown.value[key]
}

const clearAllAccountSearchState = () => {
  accountSearchKeyword.value = {}
  accountSearchResults.value = {}
  showAccountDropdown.value = {}
}

const accountSearchRunner = useKeyedDebouncedSearch<SimpleAccount[]>({
  delay: 300,
  search: async (keyword, { signal }) => {
    const res = await adminAPI.accounts.list(
      1,
      20,
      {
        search: keyword,
        platform: 'anthropic'
      },
      { signal }
    )
    return res.items.map((account) => ({ id: account.id, name: account.name }))
  },
  onSuccess: (key, result) => {
    accountSearchResults.value[key] = result
  },
  onError: (key) => {
    accountSearchResults.value[key] = []
  }
})

// 搜索账号（仅限 anthropic 平台）
const searchAccounts = (key: string) => {
  accountSearchRunner.trigger(key, accountSearchKeyword.value[key] || '')
}

const searchAccountsByRule = (rule: ModelRoutingRule, isEdit: boolean = false) => {
  searchAccounts(getRuleSearchKey(rule, isEdit))
}

// 选择账号
const selectAccount = (rule: ModelRoutingRule, account: SimpleAccount, isEdit: boolean = false) => {
  if (!rule) return

  // 检查是否已选择
  if (!rule.accounts.some(a => a.id === account.id)) {
    rule.accounts.push(account)
  }

  // 清空搜索
  const key = getRuleSearchKey(rule, isEdit)
  accountSearchKeyword.value[key] = ''
  showAccountDropdown.value[key] = false
}

// 移除已选账号
const removeSelectedAccount = (rule: ModelRoutingRule, accountId: number, _isEdit: boolean = false) => {
  if (!rule) return

  rule.accounts = rule.accounts.filter(a => a.id !== accountId)
}

const parseBlockedModelPatterns = (value: string): string[] => {
  const seen = new Set<string>()
  const patterns: string[] = []
  for (const raw of value.split(/\r?\n/)) {
    const pattern = raw.trim().toLowerCase()
    if (!pattern || seen.has(pattern)) continue
    seen.add(pattern)
    patterns.push(pattern)
  }
  return patterns
}

const parseModelRateMultipliers = (value: string): Record<string, number> => {
  const rates: Record<string, number> = {}
  for (const raw of value.split(/\r?\n/)) {
    const line = raw.trim()
    if (!line) continue
    const pieces = line.split('=')
    const model = pieces[0]?.trim().toLowerCase() || ''
    const rate = Number(pieces[1]?.trim())
    if (pieces.length !== 2 || !model || model.length > 100 || !/^[^\s*?]+\*?$/.test(model) ||
      !pieces[1]?.trim() || !Number.isFinite(rate) || rate < 0 || rate > 100 || Math.abs(rate * 10000 - Math.round(rate * 10000)) > 1e-7 || model in rates) {
      throw new Error(t('admin.groups.modelRates.invalid'))
    }
    rates[model] = rate
  }
  return rates
}

// 处理账号搜索输入框聚焦
const onAccountSearchFocus = (rule: ModelRoutingRule, isEdit: boolean = false) => {
  const key = getRuleSearchKey(rule, isEdit)
  showAccountDropdown.value[key] = true
  // 如果没有搜索结果，触发一次搜索
  if (!accountSearchResults.value[key]?.length) {
    searchAccounts(key)
  }
}

// 添加创建表单的路由规则
const addCreateRoutingRule = () => {
  createModelRoutingRules.value.push({ pattern: '', accounts: [] })
}

// 删除创建表单的路由规则
const removeCreateRoutingRule = (rule: ModelRoutingRule) => {
  const index = createModelRoutingRules.value.indexOf(rule)
  if (index === -1) return

  const key = getCreateRuleSearchKey(rule)
  accountSearchRunner.clearKey(key)
  clearAccountSearchStateByKey(key)
  createModelRoutingRules.value.splice(index, 1)
}

// 添加编辑表单的路由规则
const addEditRoutingRule = () => {
  editModelRoutingRules.value.push({ pattern: '', accounts: [] })
}

// 删除编辑表单的路由规则
const removeEditRoutingRule = (rule: ModelRoutingRule) => {
  const index = editModelRoutingRules.value.indexOf(rule)
  if (index === -1) return

  const key = getEditRuleSearchKey(rule)
  accountSearchRunner.clearKey(key)
  clearAccountSearchStateByKey(key)
  editModelRoutingRules.value.splice(index, 1)
}

// 将 UI 格式的路由规则转换为 API 格式
const convertRoutingRulesToApiFormat = (rules: ModelRoutingRule[]): Record<string, number[]> | null => {
  const result: Record<string, number[]> = {}
  let hasValidRules = false

  for (const rule of rules) {
    const pattern = rule.pattern.trim()
    if (!pattern) continue

    const accountIds = rule.accounts.map(a => a.id).filter(id => id > 0)

    if (accountIds.length > 0) {
      result[pattern] = accountIds
      hasValidRules = true
    }
  }

  return hasValidRules ? result : null
}

// 将 API 格式的路由规则转换为 UI 格式（需要加载账号名称）
const convertApiFormatToRoutingRules = async (apiFormat: Record<string, number[]> | null): Promise<ModelRoutingRule[]> => {
  if (!apiFormat) return []

  const rules: ModelRoutingRule[] = []
  for (const [pattern, accountIds] of Object.entries(apiFormat)) {
    // 加载账号信息
    const accounts: SimpleAccount[] = []
    for (const id of accountIds) {
      try {
        const account = await adminAPI.accounts.getById(id)
        accounts.push({ id: account.id, name: account.name })
      } catch {
        // 如果账号不存在，仍然显示 ID
        accounts.push({ id, name: `#${id}` })
      }
    }
    rules.push({ pattern, accounts })
  }
  return rules
}

const editForm = reactive({
  name: '',
  description: '',
  platform: 'anthropic' as GroupPlatform,
  rate_multiplier: 1.0,
  required_level_id: null as number | null,
  is_exclusive: false,
  show_account_quota: false,
  hosted_usage_enabled: false,
  market_tier: false,
  /** 套餐 as typed ('' = none). */
  market_plan: '',
  /** Range bounds of an ask (free-price) tier as typed; sent only when changed. */
  market_ask_min: '',
  market_ask_max: '',
  market_ask_step: '',
  status: 'active' as 'active' | 'inactive',
  subscription_type: 'standard' as SubscriptionType,
  five_hour_limit_usd: null as number | null,
  daily_limit_usd: null as number | null,
  weekly_limit_usd: null as number | null,
  monthly_limit_usd: null as number | null,
  // 统计用订阅折算倍率（元 / $1 订阅额度），null = 未配置
  subscription_revenue_rate: null as number | null,
  // Claude Code 客户端限制（仅 anthropic 平台使用）
  claude_code_only: false,
  allow_claude_context_1m_beta: false,
  claude_oauth_request_gate_disabled: false,
  disable_long_session_failover: false,
  claude_environment_mode: 'off' as ClaudeEnvironmentMode,
  fallback_group_id: null as number | null,
  fallback_group_id_on_invalid_request: null as number | null,
  blocked_model_patterns_text: '',
  model_rate_multipliers_text: '',
  input_moderation_enabled: false,
  input_moderation_auto_disable_user: false,
  input_moderation_categories: ['Jailbreak', 'PII', 'Non-violent Illegal Acts', 'Unethical Acts'] as string[],
  input_moderation_action_mode: 'warn_then_cooldown' as 'warn_then_cooldown' | 'warn_then_disable' | 'cooldown_then_disable' | 'immediate_disable',
  input_moderation_cooldown_minutes: 30,
  input_moderation_disable_after_hits: 3,
 input_moderation_min_confidence: 90,
 input_moderation_policy: null as InputModerationPolicy | null,
  input_moderation_strike_window_hours: 24,
  input_moderation_dedupe_minutes: 5,
  codex_client_policy: 'off' as 'off' | 'official_clients' | 'cli_only' | 'local_proxy_only',
  codex_cn_timezone_guard: false,
  codex_timezone_action: 'reject' as 'reject' | 'rewrite',
  client_attestation_policy: 'off' as 'off' | 'observe',
  claude_device_limit_mode: 'off' as 'off' | 'audit' | 'enforce',
  claude_entrypoint_policy: 'off' as ClaudeEntrypointPolicy,
  claude_entrypoint_allowlist: [...DEFAULT_CLAUDE_ENTRYPOINT_ALLOWLIST] as string[],
  claude_device_base_limit: 1,
  // 模型路由开关
  model_routing_enabled: false,
  // 从分组复制账号
  copy_accounts_from_group_ids: [] as number[]
})

// 根据分组类型返回不同的删除确认消息
const deleteConfirmMessage = computed(() => {
  if (!deletingGroup.value) {
    return ''
  }
  if (deletingGroup.value.subscription_type === 'subscription') {
    return t('admin.groups.deleteConfirmSubscription', { name: deletingGroup.value.name })
  }
  return t('admin.groups.deleteConfirm', { name: deletingGroup.value.name })
})

const loadGroups = async () => {
  if (abortController) {
    abortController.abort()
  }
  const currentController = new AbortController()
  abortController = currentController
  const { signal } = currentController
  loading.value = true
  try {
    const response = await adminAPI.groups.list(pagination.page, pagination.page_size, {
      platform: filters.platform || undefined,
      status: filters.status as any,
      is_exclusive: filters.is_exclusive ? filters.is_exclusive === 'true' : undefined,
      search: searchQuery.value.trim() || undefined
    }, { signal })
    if (signal.aborted) return
    groups.value = response.items
    pagination.total = response.total
    pagination.pages = response.pages
    loadUsageSummary()
    loadCapacitySummary()
  } catch (error: any) {
    if (signal.aborted || error?.name === 'AbortError' || error?.code === 'ERR_CANCELED') {
      return
    }
    appStore.showError(t('admin.groups.failedToLoad'))
    console.error('Error loading groups:', error)
  } finally {
    if (abortController === currentController && !signal.aborted) {
      loading.value = false
    }
  }
}

const formatCost = (cost: number): string => {
  if (cost >= 1000) return cost.toFixed(0)
  if (cost >= 100) return cost.toFixed(1)
  return cost.toFixed(2)
}

const loadUsageSummary = async () => {
  usageLoading.value = true
  try {
    const tz = Intl.DateTimeFormat().resolvedOptions().timeZone
    const data = await adminAPI.groups.getUsageSummary(tz)
    const map = new Map<number, { today_cost: number; total_cost: number }>()
    for (const item of data) {
      map.set(item.group_id, { today_cost: item.today_cost, total_cost: item.total_cost })
    }
    usageMap.value = map
  } catch (error) {
    console.error('Error loading group usage summary:', error)
  } finally {
    usageLoading.value = false
  }
}

const loadCapacitySummary = async () => {
  try {
    const data = await adminAPI.groups.getCapacitySummary()
    const map = new Map<number, { concurrencyUsed: number; concurrencyMax: number; sessionsUsed: number; sessionsMax: number; rpmUsed: number; rpmMax: number }>()
    for (const item of data) {
      map.set(item.group_id, {
        concurrencyUsed: item.concurrency_used,
        concurrencyMax: item.concurrency_max,
        sessionsUsed: item.sessions_used,
        sessionsMax: item.sessions_max,
        rpmUsed: item.rpm_used,
        rpmMax: item.rpm_max
      })
    }
    capacityMap.value = map
  } catch (error) {
    console.error('Error loading group capacity summary:', error)
  }
}

let searchTimeout: ReturnType<typeof setTimeout>
const handleSearch = () => {
  clearTimeout(searchTimeout)
  searchTimeout = setTimeout(() => {
    pagination.page = 1
    loadGroups()
  }, 300)
}

const handlePageChange = (page: number) => {
  pagination.page = page
  loadGroups()
}

const handlePageSizeChange = (pageSize: number) => {
  pagination.page_size = pageSize
  pagination.page = 1
  loadGroups()
}

const closeCreateModal = () => {
  showCreateModal.value = false
  createModelRoutingRules.value.forEach((rule) => {
    accountSearchRunner.clearKey(getCreateRuleSearchKey(rule))
  })
  clearAllAccountSearchState()
  createForm.name = ''
  createForm.description = ''
  createForm.platform = 'anthropic'
  createForm.rate_multiplier = 1.0
  createForm.required_level_id = null
  createForm.is_exclusive = false
  createForm.hosted_usage_enabled = false
  createForm.market_tier = false
  createForm.market_plan = ''
  createForm.market_pricing = 'fixed'
  createForm.market_ask_min = ''
  createForm.market_ask_max = ''
  createForm.market_ask_step = ''
  createForm.show_account_quota = false
  createForm.subscription_type = 'standard'
  createForm.five_hour_limit_usd = null
  createForm.daily_limit_usd = null
  createForm.weekly_limit_usd = null
  createForm.monthly_limit_usd = null
  createForm.subscription_revenue_rate = null
  createForm.claude_code_only = false
  createForm.allow_claude_context_1m_beta = false
  createForm.claude_oauth_request_gate_disabled = false
  createForm.disable_long_session_failover = false
  createForm.claude_environment_mode = 'off'
  createForm.fallback_group_id = null
  createForm.fallback_group_id_on_invalid_request = null
  createForm.blocked_model_patterns_text = ''
  createForm.model_rate_multipliers_text = ''
  createForm.input_moderation_enabled = false
  createForm.input_moderation_auto_disable_user = false
  createForm.input_moderation_categories = ['Jailbreak', 'PII', 'Non-violent Illegal Acts', 'Unethical Acts']
  createForm.input_moderation_action_mode = 'warn_then_cooldown'
  createForm.input_moderation_cooldown_minutes = 30
  createForm.input_moderation_disable_after_hits = 3
 createForm.input_moderation_min_confidence = 90
 createForm.input_moderation_policy = null
  createForm.input_moderation_strike_window_hours = 24
  createForm.input_moderation_dedupe_minutes = 5
  createForm.codex_client_policy = 'off'
  createForm.codex_cn_timezone_guard = false
  createForm.codex_timezone_action = 'reject'
  createForm.client_attestation_policy = 'off'
  createForm.claude_device_limit_mode = 'off'
  createForm.claude_entrypoint_policy = 'off'
  createForm.claude_entrypoint_allowlist = [...DEFAULT_CLAUDE_ENTRYPOINT_ALLOWLIST]
  createForm.claude_device_base_limit = 1
  createForm.copy_accounts_from_group_ids = []
  createModelRoutingRules.value = []
}

const normalizeOptionalLimit = (value: number | string | null | undefined): number | null => {
  if (value === null || value === undefined) {
    return null
  }

  if (typeof value === 'string') {
    const trimmed = value.trim()
    if (!trimmed) {
      return null
    }
    const parsed = Number(trimmed)
    return Number.isFinite(parsed) && parsed > 0 ? parsed : null
  }

  return Number.isFinite(value) && value > 0 ? value : null
}

/** Platform-appropriate placeholder for the 套餐 slug input. */
function marketPlanPlaceholder(platform: string | null | undefined): string {
  const presets = marketPlanPresets(platform)
  if (!presets.length) return t('market.groupTier.planPlaceholder')
  return t('market.groupTier.planPlaceholderFor', { examples: presets.map((p) => p.slug).join(' / ') })
}

/** The 套餐 a form would save: the typed slug on a tier, else none. */
function formMarketPlan(form: { market_tier: boolean; market_plan: string }): string | null {
  return form.market_tier && form.market_plan.trim() ? form.market_plan.trim() : null
}

/** A 套餐 that does not match the slug rule blocks the save (the field shows why). */
function marketPlanBlocked(form: { market_tier: boolean; market_plan: string }): boolean {
  const plan = formMarketPlan(form)
  if (plan === null || validMarketPlan(plan)) return false
  appStore.showError(t('market.groupTier.planInvalid'))
  return true
}

/* ---------- Free pricing (自由价) ---------- */
const ASK_FIELDS = ['min', 'max', 'step'] as const
const ASK_LABELS: Record<(typeof ASK_FIELDS)[number], string> = { min: 'askMin', max: 'askMax', step: 'askStep' }

/** The create form makes an ask tier (a market tier with free pricing). */
const createAsk = computed(() => createForm.market_tier && createForm.market_pricing === 'ask')
/** The edited group is an ask tier (its pricing never changes). */
const editAsk = computed(() => !!editingGroup.value && isAskGroup(editingGroup.value))
/** Range bounds as loaded into the edit form (sent back only when changed). */
let editAskLoaded: AskRange = { min: '', max: '', step: '' }

function formRange(form: { market_ask_min: string; market_ask_max: string; market_ask_step: string }) {
  return checkAskRange(form.market_ask_min, form.market_ask_max, form.market_ask_step)
}

/** The range problem to show: none while nothing is typed yet (create), else the first one. */
function shownRangeProblem(form: { market_ask_min: string; market_ask_max: string; market_ask_step: string }): { problem: RangeProblem; field: keyof AskRange } | null {
  if (!form.market_ask_min && !form.market_ask_max && !form.market_ask_step) return null
  const r = formRange(form)
  return 'problem' in r ? r : null
}
const createAskProblem = computed(() => (createAsk.value ? shownRangeProblem(createForm) : null))
const editAskProblem = computed(() => (editAsk.value ? shownRangeProblem(editForm) : null))

function askProblemText(p: { problem: RangeProblem; field: keyof AskRange }): string {
  if (p.problem === 'order') return t('market.groupTier.askRangeOrder')
  return t('market.groupTier.askRangeInvalid', { field: t(`market.groupTier.${ASK_LABELS[p.field]}`) })
}

/** A stored bound as an editable text ("0.2000" → "0.20"); unreadable text as it came. */
function boundText(v: string): string {
  return rateUnits(v) !== null ? priceText(v) : v
}

function askBadgeText(g: AdminGroup): string {
  const r = groupAskRange(g)
  return r ? t('market.groupTier.askBadge', { min: priceText(r.min), max: priceText(r.max) }) : t('market.groupTier.askBadgeNoRange')
}

// An ask tier has no model routing and copies no accounts in (admin bindings are refused there).
watch(createAsk, (ask) => {
  if (!ask) return
  createForm.model_routing_enabled = false
  createForm.copy_accounts_from_group_ids = []
})

const handleCreateGroup = async () => {
  if (!createForm.name.trim()) {
    appStore.showError(t('admin.groups.nameRequired'))
    return
  }
  if (marketPlanBlocked(createForm)) return
  // An ask tier needs a 套餐 and a valid range (checked here; the server decides).
  let askRange: AskRange | null = null
  if (createAsk.value) {
    if (!formMarketPlan(createForm)) {
      appStore.showError(t('market.groupTier.askNeedsPlan'))
      return
    }
    const r = formRange(createForm)
    if ('problem' in r) {
      appStore.showError(askProblemText(r))
      return
    }
    askRange = r.range
  }
  submitting.value = true
  try {
    // 构建请求数据，包含模型路由配置
    const {
      blocked_model_patterns_text,
      model_rate_multipliers_text,
      market_plan: _plan,
      market_pricing: _pricing,
      market_ask_min: _askMin,
      market_ask_max: _askMax,
      market_ask_step: _askStep,
      ...createRest
    } = createForm
    const createPlan = formMarketPlan(createForm)
    const requestData = {
      ...createRest,
      // 套餐 only on a tier that has one: the server refuses a plan on a non-tier group.
      ...(createPlan ? { market_plan: createPlan } : {}),
      // Free pricing only on a tier (omitted = fixed); an ask tier has no routing and copies no accounts.
      ...(askRange
        ? { market_pricing: 'ask' as const, market_ask_min: askRange.min, market_ask_max: askRange.max, market_ask_step: askRange.step, model_routing_enabled: false, copy_accounts_from_group_ids: [] }
        : {}),
      hosted_usage_enabled: createForm.hosted_usage_enabled,
      show_account_quota: createForm.is_exclusive && createForm.show_account_quota,
      five_hour_limit_usd: normalizeOptionalLimit(createForm.five_hour_limit_usd as number | string | null),
      daily_limit_usd: normalizeOptionalLimit(createForm.daily_limit_usd as number | string | null),
      weekly_limit_usd: normalizeOptionalLimit(createForm.weekly_limit_usd as number | string | null),
      monthly_limit_usd: normalizeOptionalLimit(createForm.monthly_limit_usd as number | string | null),
      model_routing: askRange ? null : convertRoutingRulesToApiFormat(createModelRoutingRules.value),
      blocked_model_patterns: parseBlockedModelPatterns(blocked_model_patterns_text),
      model_rate_multipliers: parseModelRateMultipliers(model_rate_multipliers_text)
    }
    // v-model.number 清空输入框时产生 ""，转为 null 让后端设为无限制
    const emptyToNull = (v: any) => v === '' ? null : v
    requestData.five_hour_limit_usd = emptyToNull(requestData.five_hour_limit_usd)
    requestData.daily_limit_usd = emptyToNull(requestData.daily_limit_usd)
    requestData.weekly_limit_usd = emptyToNull(requestData.weekly_limit_usd)
    requestData.monthly_limit_usd = emptyToNull(requestData.monthly_limit_usd)
    requestData.subscription_revenue_rate = emptyToNull(requestData.subscription_revenue_rate)
    await adminAPI.groups.create(requestData)
    appStore.showSuccess(t('admin.groups.groupCreated'))
    closeCreateModal()
    loadGroups()
    // Only advance tour if active, on submit step, and creation succeeded
    if (onboardingStore.isCurrentStep('[data-tour="group-form-submit"]')) {
      onboardingStore.nextStep(500)
    }
  } catch (error: any) {
    appStore.showError(marketErrorCode(error) ? marketErrorText(error, t, t('admin.groups.failedToCreate')) : error.response?.data?.detail || error.message || t('admin.groups.failedToCreate'))
    console.error('Error creating group:', error)
    // Don't advance tour on error
  } finally {
    submitting.value = false
  }
}

const handleEdit = async (group: AdminGroup) => {
  // Historic groups of a retired platform are read-only (the edit button is hidden too).
  if (!isGroupWritablePlatform(group.platform)) return
  editingGroup.value = group
  editForm.name = group.name
  editForm.description = group.description || ''
  editForm.platform = group.platform
  editForm.rate_multiplier = group.rate_multiplier
  editForm.required_level_id = group.required_level_id ?? null
  editForm.is_exclusive = group.is_exclusive
  editForm.hosted_usage_enabled = group.hosted_usage_enabled || false
  editForm.market_tier = group.market_tier || false
  editMarketTierLoaded = editForm.market_tier
  editForm.market_plan = group.market_plan || ''
  editMarketPlanLoaded = group.market_plan || null
  editAskLoaded = { min: group.market_ask_min ?? '', max: group.market_ask_max ?? '', step: group.market_ask_step ?? '' }
  editForm.market_ask_min = isAskGroup(group) ? boundText(editAskLoaded.min) : ''
  editForm.market_ask_max = isAskGroup(group) ? boundText(editAskLoaded.max) : ''
  editForm.market_ask_step = isAskGroup(group) ? boundText(editAskLoaded.step) : ''
  editForm.show_account_quota = group.show_account_quota || false
  editForm.status = group.status
  editForm.subscription_type = group.subscription_type || 'standard'
  editForm.five_hour_limit_usd = group.five_hour_limit_usd
  editForm.daily_limit_usd = group.daily_limit_usd
  editForm.weekly_limit_usd = group.weekly_limit_usd
  editForm.monthly_limit_usd = group.monthly_limit_usd
  editForm.subscription_revenue_rate = group.subscription_revenue_rate ?? null
  editForm.claude_code_only = group.claude_code_only || false
  editForm.allow_claude_context_1m_beta = group.allow_claude_context_1m_beta || false
  editForm.claude_oauth_request_gate_disabled = group.claude_oauth_request_gate_disabled || false
  editForm.disable_long_session_failover = group.disable_long_session_failover || false
  editForm.claude_environment_mode = group.claude_environment_mode || (group.claude_environment_rewrite ? 'rewrite' : 'off')
  editForm.fallback_group_id = group.fallback_group_id
  editForm.fallback_group_id_on_invalid_request = group.fallback_group_id_on_invalid_request
  editForm.blocked_model_patterns_text = (group.blocked_model_patterns || []).join('\n')
  editForm.model_rate_multipliers_text = Object.entries(group.model_rate_multipliers || {}).map(([model, rate]) => `${model}=${rate}`).join('\n')
  editForm.input_moderation_enabled = group.input_moderation_enabled || false
  editForm.input_moderation_auto_disable_user = group.input_moderation_auto_disable_user || false
  editForm.input_moderation_categories = [...(group.input_moderation_categories || [])]
  editForm.input_moderation_action_mode = group.input_moderation_action_mode || 'warn_then_cooldown'
  editForm.input_moderation_cooldown_minutes = group.input_moderation_cooldown_minutes || 30
  editForm.input_moderation_disable_after_hits = group.input_moderation_disable_after_hits || 3
 editForm.input_moderation_min_confidence = group.input_moderation_min_confidence ?? 90
 editForm.input_moderation_policy = group.input_moderation_policy ? JSON.parse(JSON.stringify(group.input_moderation_policy)) : null
  editForm.input_moderation_strike_window_hours = group.input_moderation_strike_window_hours || 24
  editForm.input_moderation_dedupe_minutes = group.input_moderation_dedupe_minutes || 5
  editForm.codex_client_policy = group.codex_client_policy || 'off'
  editForm.codex_cn_timezone_guard = group.codex_cn_timezone_guard || false
  editForm.codex_timezone_action = group.codex_timezone_action === 'rewrite' ? 'rewrite' : 'reject'
  editForm.client_attestation_policy = group.client_attestation_policy === 'observe' ? 'observe' : 'off'
  editForm.claude_device_limit_mode = group.claude_device_limit_mode || 'off'
  editForm.claude_device_base_limit = group.claude_device_base_limit || 1
  editForm.claude_entrypoint_policy = group.claude_entrypoint_policy || 'off'
  editForm.claude_entrypoint_allowlist = Array.isArray(group.claude_entrypoint_allowlist)
    ? [...group.claude_entrypoint_allowlist]
    : [...DEFAULT_CLAUDE_ENTRYPOINT_ALLOWLIST]
  editForm.model_routing_enabled = group.model_routing_enabled || false
  editForm.copy_accounts_from_group_ids = [] // 复制账号字段每次编辑时重置为空
  // 加载模型路由规则（异步加载账号名称）
  editModelRoutingRules.value = await convertApiFormatToRoutingRules(group.model_routing)
  showEditModal.value = true
}

const closeEditModal = () => {
  editModelRoutingRules.value.forEach((rule) => {
    accountSearchRunner.clearKey(getEditRuleSearchKey(rule))
  })
  clearAllAccountSearchState()
  showEditModal.value = false
  editingGroup.value = null
  editModelRoutingRules.value = []
  editForm.copy_accounts_from_group_ids = []
  editForm.blocked_model_patterns_text = ''
  editForm.model_rate_multipliers_text = ''
}

/** market_tier as loaded into the edit form. */
let editMarketTierLoaded = false
/** market_plan as loaded into the edit form (null = none). */
let editMarketPlanLoaded: string | null = null

const handleUpdateGroup = async () => {
  if (!editingGroup.value) return
  if (!editForm.name.trim()) {
    appStore.showError(t('admin.groups.nameRequired'))
    return
  }
  if (marketPlanBlocked(editForm)) return
  // An ask tier: only the range bounds the admin changed are sent (omitted = keep); the pricing never is.
  const askChanges: { market_ask_min?: string; market_ask_max?: string; market_ask_step?: string } = {}
  const editingAsk = editAsk.value
  if (editingAsk) {
    // An ask tier keeps a 套餐 (it may change to another one, never to none).
    if (!formMarketPlan(editForm)) {
      appStore.showError(t('market.groupTier.askNeedsPlan'))
      return
    }
    const r = formRange(editForm)
    if ('problem' in r) {
      appStore.showError(askProblemText(r))
      return
    }
    for (const f of ASK_FIELDS) if (!samePrice(r.range[f], editAskLoaded[f])) askChanges[`market_ask_${f}`] = r.range[f]
  }

  submitting.value = true
  try {
    // 转换 fallback_group_id: null -> 0 (后端使用 0 表示清除)
    const {
      blocked_model_patterns_text,
      model_rate_multipliers_text,
      market_plan: _plan,
      market_ask_min: _askMin,
      market_ask_max: _askMax,
      market_ask_step: _askStep,
      ...editRest
    } = editForm
    const payload = {
      ...editRest,
      hosted_usage_enabled: editForm.hosted_usage_enabled,
      show_account_quota: editForm.is_exclusive && editForm.show_account_quota,
      five_hour_limit_usd: normalizeOptionalLimit(editForm.five_hour_limit_usd as number | string | null),
      daily_limit_usd: normalizeOptionalLimit(editForm.daily_limit_usd as number | string | null),
      weekly_limit_usd: normalizeOptionalLimit(editForm.weekly_limit_usd as number | string | null),
      monthly_limit_usd: normalizeOptionalLimit(editForm.monthly_limit_usd as number | string | null),
      fallback_group_id: editForm.fallback_group_id === null ? 0 : editForm.fallback_group_id,
      required_level_id: editForm.required_level_id === null ? 0 : editForm.required_level_id,
      fallback_group_id_on_invalid_request:
        editForm.fallback_group_id_on_invalid_request === null
          ? 0
          : editForm.fallback_group_id_on_invalid_request,
      model_routing: editingAsk ? null : convertRoutingRulesToApiFormat(editModelRoutingRules.value),
      blocked_model_patterns: parseBlockedModelPatterns(blocked_model_patterns_text),
      model_rate_multipliers: parseModelRateMultipliers(model_rate_multipliers_text),
      // An ask tier has no routing and copies no accounts in.
      ...(editingAsk ? { model_routing_enabled: false, copy_accounts_from_group_ids: [] } : {})
    }
    // v-model.number 清空输入框时产生 ""，转为 null 让后端设为无限制
    const emptyToNull = (v: any) => v === '' ? null : v
    payload.five_hour_limit_usd = emptyToNull(payload.five_hour_limit_usd)
    payload.daily_limit_usd = emptyToNull(payload.daily_limit_usd)
    payload.weekly_limit_usd = emptyToNull(payload.weekly_limit_usd)
    payload.monthly_limit_usd = emptyToNull(payload.monthly_limit_usd)
    payload.subscription_revenue_rate = emptyToNull(payload.subscription_revenue_rate)
    // market_tier only when toggled here: a stale form must not promote or demote a tier (server keeps an omitted value).
    const { market_tier: marketTier, ...withoutTier } = payload
    // market_plan likewise only when changed here (null clears it); demoting a tier always clears it,
    // even when none was loaded (another admin may have set one since).
    const editPlan = formMarketPlan(editForm)
    const demoted = editMarketTierLoaded && !editForm.market_tier
    const planChange = demoted || editPlan !== editMarketPlanLoaded ? { market_plan: editPlan } : {}
    await adminAPI.groups.update(editingGroup.value.id, { ...(marketTier === editMarketTierLoaded ? withoutTier : payload), ...planChange, ...askChanges })
    appStore.showSuccess(t('admin.groups.groupUpdated'))
    closeEditModal()
    loadGroups()
  } catch (error: any) {
    appStore.showError(marketErrorCode(error) ? marketErrorText(error, t, t('admin.groups.failedToUpdate')) : error.response?.data?.detail || error.message || t('admin.groups.failedToUpdate'))
    console.error('Error updating group:', error)
  } finally {
    submitting.value = false
  }
}

const handleRateMultipliers = (group: AdminGroup) => {
  rateMultipliersGroup.value = group
  showRateMultipliersModal.value = true
}

const handleDelete = (group: AdminGroup) => {
  deletingGroup.value = group
  showDeleteDialog.value = true
}

const confirmDelete = async () => {
  if (!deletingGroup.value) return

  try {
    await adminAPI.groups.delete(deletingGroup.value.id)
    appStore.showSuccess(t('admin.groups.groupDeleted'))
    showDeleteDialog.value = false
    deletingGroup.value = null
    loadGroups()
  } catch (error: any) {
    appStore.showError(error.response?.data?.detail || t('admin.groups.failedToDelete'))
    console.error('Error deleting group:', error)
  }
}

// A public group must never retain enabled account quota visibility.
watch(() => createForm.is_exclusive, (exclusive) => {
  if (!exclusive) createForm.show_account_quota = false
})
watch(() => editForm.is_exclusive, (exclusive) => {
  if (!exclusive) editForm.show_account_quota = false
})

// 监听 subscription_type 变化，订阅模式时 is_exclusive 默认为 true
watch(
  () => createForm.subscription_type,
  (newVal) => {
    if (newVal === 'subscription') {
      createForm.is_exclusive = true
      createForm.fallback_group_id_on_invalid_request = null
    }
  }
)

watch(
  () => createForm.platform,
  (newVal, oldVal) => {
    if (newVal !== 'anthropic') {
      createForm.allow_claude_context_1m_beta = false
      createForm.claude_oauth_request_gate_disabled = false
      createForm.disable_long_session_failover = false
      createForm.claude_environment_mode = 'off'
      createForm.fallback_group_id = null
      createForm.fallback_group_id_on_invalid_request = null
      createForm.claude_entrypoint_policy = 'off'
      createForm.claude_device_limit_mode = 'off'
    }
    if (newVal !== 'openai') {
      createForm.codex_client_policy = 'off'
      createForm.codex_cn_timezone_guard = false
    }
    if (!supportsHostedUsage(newVal)) createForm.hosted_usage_enabled = false
    if (!supportsMarketTier(newVal)) {
      createForm.market_tier = false
      createForm.market_plan = ''
    } else if (oldVal && newVal !== oldVal) {
      createForm.market_plan = ''
    }
  }
)

watch(
  () => editForm.platform,
  (newVal) => {
    if (newVal !== 'anthropic') {
      editForm.allow_claude_context_1m_beta = false
      editForm.claude_oauth_request_gate_disabled = false
      editForm.disable_long_session_failover = false
      editForm.claude_environment_mode = 'off'
      editForm.fallback_group_id_on_invalid_request = null
      editForm.claude_entrypoint_policy = 'off'
      editForm.claude_device_limit_mode = 'off'
    }
    if (newVal !== 'openai') {
      editForm.codex_client_policy = 'off'
      editForm.codex_cn_timezone_guard = false
    }
    if (!supportsHostedUsage(newVal)) editForm.hosted_usage_enabled = false
    if (!supportsMarketTier(newVal)) {
      editForm.market_tier = false
      editForm.market_plan = ''
    }
  }
)

// 点击外部关闭账号搜索下拉框
const handleClickOutside = (event: MouseEvent) => {
  const target = event.target as HTMLElement
  // 检查是否点击在下拉框或输入框内
  if (!target.closest('.account-search-container')) {
    Object.keys(showAccountDropdown.value).forEach(key => {
      showAccountDropdown.value[key] = false
    })
  }
}

// 打开排序弹窗
const openSortModal = async () => {
  try {
    // 获取所有分组（不分页）
    const allGroups = await adminAPI.groups.getAll()
    // 按 sort_order 排序；历史平台的分组只读，不参与排序也不提交
    sortableGroups.value = allGroups.filter((g) => isGroupWritablePlatform(g.platform)).sort((a, b) => a.sort_order - b.sort_order)
    showSortModal.value = true
  } catch (error) {
    appStore.showError(t('admin.groups.failedToLoad'))
    console.error('Error loading groups for sorting:', error)
  }
}

// 关闭排序弹窗
const closeSortModal = () => {
  showSortModal.value = false
  sortableGroups.value = []
}

// 保存排序
const saveSortOrder = async () => {
  sortSubmitting.value = true
  try {
    const updates = sortableGroups.value.filter((g) => isGroupWritablePlatform(g.platform)).map((g, index) => ({
      id: g.id,
      sort_order: index * 10
    }))
    await adminAPI.groups.updateSortOrder(updates)
    appStore.showSuccess(t('admin.groups.sortOrderUpdated'))
    closeSortModal()
    loadGroups()
  } catch (error: any) {
    appStore.showError(error.response?.data?.detail || t('admin.groups.failedToUpdateSortOrder'))
    console.error('Error updating sort order:', error)
  } finally {
    sortSubmitting.value = false
  }
}

let antigravitySwitchController: AbortController | null = null

onMounted(() => {
  loadGroups()
  antigravitySwitchController?.abort()
  antigravitySwitchController = new AbortController()
  void loadAntigravityPlatformSwitch(antigravitySwitchController.signal)
  void loadGrokPlatformSwitch(antigravitySwitchController.signal)
  adminAPI.accessLevels.list().then((items) => { accessLevels.value = items }).catch(() => { accessLevels.value = [] })
  document.addEventListener('click', handleClickOutside)
})

onUnmounted(() => {
  antigravitySwitchController?.abort()
  antigravitySwitchController = null
  document.removeEventListener('click', handleClickOutside)
  accountSearchRunner.clearAll()
  clearAllAccountSearchState()
})
</script>
