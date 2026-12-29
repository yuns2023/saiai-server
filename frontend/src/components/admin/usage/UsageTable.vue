<template>
  <div class="card overflow-hidden">
    <div class="overflow-auto">
      <DataTable :columns="columns" :data="data" :loading="loading">
        <template #cell-user="{ row }">
          <div class="text-sm">
            <UserIdentityTooltip v-if="row.user?.email" :user-id="row.user_id" :hint="t('admin.usage.clickToViewBalance')" :pin-on-click="false">
              <button
                class="font-medium text-primary-600 underline decoration-dashed underline-offset-2 transition-colors hover:text-primary-700 dark:text-primary-400 dark:hover:text-primary-300"
                @click="$emit('userClick', row.user_id, row.user?.email)"
              >
                {{ row.user.email }}
              </button>
            </UserIdentityTooltip>
            <span v-else class="font-medium text-gray-900 dark:text-white">-</span>
            <span class="ml-1 text-gray-500 dark:text-gray-400">#{{ row.user_id }}</span>
            <span
              v-if="attestationBadge(row)"
              :class="['ml-1 inline-flex items-center rounded px-1.5 py-0.5 text-xs font-medium', clientAttestationBadgeClass(attestationBadge(row)!)]"
              :title="t('admin.users.clientProof.attestationHint')"
              data-testid="usage-client-attestation-badge"
            >
              {{ t(`admin.users.clientProof.status.${attestationBadge(row)}`) }}
            </span>
            <span
              v-if="row.client_entrypoint"
              class="ml-1 inline-flex cursor-help items-center rounded bg-amber-100 px-1.5 py-0.5 text-xs font-medium text-amber-800 dark:bg-amber-500/20 dark:text-amber-300"
              :title="clientEntrypointTooltip(row)"
              data-testid="usage-client-entrypoint-badge"
            >
              {{ t('admin.usage.clientEntrypoint.badge') }}
            </span>
            <span
              v-if="row.stop_reason === 'refusal'"
              class="ml-1 inline-flex items-center rounded bg-rose-100 px-1.5 py-0.5 font-mono text-xs font-semibold text-rose-700 ring-1 ring-inset ring-rose-200 dark:bg-rose-500/20 dark:text-rose-300 dark:ring-rose-500/30"
              data-testid="usage-refusal-badge"
            >
              {{ t('admin.usage.refusalAudit.badge') }}
            </span>
            <button
              v-if="row.has_refusal_audit"
              type="button"
              class="ml-1 inline-flex items-center rounded border border-rose-300 bg-white px-1.5 py-0.5 text-xs font-medium text-rose-700 transition-colors hover:bg-rose-50 dark:border-rose-500/40 dark:bg-dark-800 dark:text-rose-300 dark:hover:bg-rose-500/10"
              data-testid="usage-view-refusal-audit"
              @click.stop="emit('viewRefusalAudit', row)"
            >
              {{ t('admin.usage.refusalAudit.viewButton') }}
            </button>
          </div>
        </template>

        <template #cell-api_key="{ row }">
          <span class="text-sm text-gray-900 dark:text-white">{{ row.api_key?.name || '-' }}</span>
        </template>

        <template #cell-account="{ row }">
          <div class="max-w-[260px] space-y-1 text-sm">
            <div class="truncate text-gray-900 dark:text-white" :title="row.account?.name || '-'">
              {{ row.account?.name || '-' }}
            </div>
            <span
              v-if="hasFailoverEvents(row)"
              class="inline-flex cursor-help items-center rounded-sm px-1.5 py-0.5 text-[10px] font-medium leading-tight bg-rose-100 text-rose-700 ring-1 ring-inset ring-rose-200 dark:bg-rose-500/20 dark:text-rose-300 dark:ring-rose-500/30"
              :title="formatFailoverEvents(row)"
            >
              {{ t('admin.usage.failoverBadge') }}
            </span>
          </div>
        </template>

        <template #cell-model="{ row }">
          <div v-if="row.upstream_model && row.upstream_model !== row.model" class="space-y-0.5 text-xs">
            <div class="break-all font-medium text-gray-900 dark:text-white">
              {{ row.model }}
            </div>
            <div class="break-all text-gray-500 dark:text-gray-400">
              <span class="mr-0.5">↳</span>{{ row.upstream_model }}
            </div>
          </div>
          <span v-else class="font-medium text-gray-900 dark:text-white">{{ row.model }}</span>
        </template>

        <template #cell-moderation="{ row }">
          <ModerationResultCell :row="row" />
        </template>

        <template #cell-reasoning_effort="{ row }">
          <span
            class="text-sm text-gray-900 dark:text-white"
            :class="row.reasoning_effort_inherited ? 'cursor-help border-b border-dotted border-gray-400 dark:border-gray-500' : ''"
            :title="row.reasoning_effort_inherited ? t('usage.reasoningEffortInherited') : undefined"
          >
            {{ row.billing_unit === 'turn' && row.chat_tier ? t('usage.chatTiers.' + row.chat_tier) : formatReasoningEffort(getEffectiveReasoningEffort(row)) }}
          </span>
        </template>

        <template #cell-endpoint="{ row }">
          <div class="max-w-[320px] space-y-1 text-xs">
            <div class="break-all text-gray-700 dark:text-gray-300">
              <span class="font-medium text-gray-500 dark:text-gray-400">{{ t('usage.inbound') }}:</span>
              <span class="ml-1">{{ row.inbound_endpoint?.trim() || '-' }}</span>
            </div>
            <div class="break-all text-gray-700 dark:text-gray-300">
              <span class="font-medium text-gray-500 dark:text-gray-400">{{ t('usage.upstream') }}:</span>
              <span class="ml-1">{{ row.upstream_endpoint?.trim() || '-' }}</span>
            </div>
          </div>
        </template>

        <template #cell-session_id="{ row }">
          <div v-if="row.session_id" class="flex max-w-[260px] items-center gap-1.5">
            <span
              class="block min-w-0 flex-1 truncate font-mono text-xs text-gray-600 dark:text-gray-400"
              :title="row.session_id"
            >
              {{ row.session_id }}
            </span>
            <button
              v-if="hasSessionAccountSwitch(row)"
              type="button"
              class="inline-flex flex-shrink-0 items-center rounded-sm px-1.5 py-0.5 text-[10px] font-medium leading-tight bg-amber-100 text-amber-700 ring-1 ring-inset ring-amber-200 transition-colors hover:bg-amber-200 dark:bg-amber-500/20 dark:text-amber-300 dark:ring-amber-500/30"
              :title="formatSessionAccounts(row)"
              @click.stop="focusSession(row)"
            >
              {{ t('admin.usage.accountSwitchBadge', { count: row.session_account_count || 0 }) }}
            </button>
          </div>
          <span v-else class="text-sm text-gray-400 dark:text-gray-500">-</span>
        </template>

        <template #cell-group="{ row }">
          <span v-if="row.group" class="inline-flex items-center rounded-sm px-2 py-0.5 text-xs font-medium bg-indigo-100 text-indigo-800 dark:bg-indigo-900 dark:text-indigo-200">
            {{ row.group.name }}
          </span>
          <span v-else class="text-sm text-gray-400 dark:text-gray-500">-</span>
        </template>

        <template #cell-stream="{ row }">
          <span class="inline-flex items-center rounded-sm px-2 py-0.5 text-xs font-medium" :class="getRequestTypeBadgeClass(row)">
            {{ getRequestTypeLabel(row) }}
          </span>
        </template>

        <template #cell-tokens="{ row }">
          <div v-if="isNativeChatUsage(row)" class="text-sm" :title="t('usage.nativeChatUsageUnknown')">
            {{ t('usage.nativeChatTurn') }}
            <div v-if="row.media_type === 'image'" class="text-xs text-indigo-600 dark:text-indigo-400">
              {{ row.image_count > 0 ? t('usage.nativeChatImagesObserved', { count: row.image_count }) : t('usage.nativeChatImageCountUnknown') }}
              <div v-if="row.image_count > 0">{{ row.image_size === 'mixed' ? t('usage.imageSizeMixed') : row.image_size || t('usage.imageSizeUnknown') }}</div>
            </div>
            <div class="text-xs text-gray-500">{{ t('usage.nativeChatUsageUnknown') }}</div>
          </div>
          <!-- 图片生成请求 -->
          <div v-else-if="row.image_count > 0" class="flex items-center gap-1.5">
            <svg class="h-4 w-4 text-indigo-500" fill="none" stroke="currentColor" viewBox="0 0 24 24">
              <path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M4 16l4.586-4.586a2 2 0 012.828 0L16 16m-2-2l1.586-1.586a2 2 0 012.828 0L20 14m-6-6h.01M6 20h12a2 2 0 002-2V6a2 2 0 00-2-2H6a2 2 0 00-2 2v12a2 2 0 002 2z" />
            </svg>
            <span class="font-medium text-gray-900 dark:text-white">{{ row.image_count }}{{ t('usage.imageUnit') }}</span>
            <span class="text-gray-400">({{ row.image_size || t('usage.imageSizeUnknown') }})</span>
          </div>
          <!-- Token 请求 -->
          <div v-else class="flex items-center gap-1.5">
            <div class="space-y-1 text-sm">
              <div class="flex items-center gap-2">
                <div class="inline-flex items-center gap-1">
                  <Icon name="arrowDown" size="sm" class="h-3.5 w-3.5 text-emerald-500" />
                  <span class="font-medium text-gray-900 dark:text-white"><TokenCount :value="row.input_tokens" :label="t('tokens.input')" /></span>
                </div>
                <div class="inline-flex items-center gap-1">
                  <Icon name="arrowUp" size="sm" class="h-3.5 w-3.5 text-violet-500" />
                  <span class="font-medium text-gray-900 dark:text-white"><TokenCount :value="row.output_tokens" :label="t('tokens.output')" /></span>
                </div>
              </div>
              <InputContextIndicator :row="row" />
              <div v-if="row.cache_read_tokens > 0 || row.cache_creation_tokens > 0" class="flex items-center gap-2">
                <div v-if="row.cache_read_tokens > 0" class="inline-flex items-center gap-1">
                  <svg class="h-3.5 w-3.5 text-sky-500" fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M5 8h14M5 8a2 2 0 110-4h14a2 2 0 110 4M5 8v10a2 2 0 002 2h10a2 2 0 002-2V8m-9 4h4" /></svg>
                  <span class="font-medium text-sky-600 dark:text-sky-400"><TokenCount :value="row.cache_read_tokens" :label="t('tokens.cacheRead')" /></span>
                </div>
                <div v-if="row.cache_creation_tokens > 0" class="inline-flex items-center gap-1">
                  <svg class="h-3.5 w-3.5 text-amber-500" fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M11 5H6a2 2 0 00-2 2v11a2 2 0 002 2h11a2 2 0 002-2v-5m-1.414-9.414a2 2 0 112.828 2.828L11.828 15H9v-2.828l8.586-8.586z" /></svg>
                  <span class="font-medium text-amber-600 dark:text-amber-400"><TokenCount :value="row.cache_creation_tokens" :label="t('tokens.cacheWrite')" /></span>
                  <span v-if="row.cache_creation_1h_tokens > 0" class="inline-flex items-center rounded-sm px-1 py-px text-[10px] font-medium leading-tight bg-orange-100 text-orange-600 ring-1 ring-inset ring-orange-200 dark:bg-orange-500/20 dark:text-orange-400 dark:ring-orange-500/30">1h</span>
                  <span v-if="row.cache_ttl_overridden" :title="t('usage.cacheTtlOverriddenHint')" class="inline-flex items-center rounded-sm px-1 py-px text-[10px] font-medium leading-tight bg-rose-100 text-rose-600 ring-1 ring-inset ring-rose-200 dark:bg-rose-500/20 dark:text-rose-400 dark:ring-rose-500/30 cursor-help">R</span>
                </div>
              </div>
            </div>
            <!-- Token Detail Tooltip -->
            <div
              class="group relative"
              @mouseenter="showTokenTooltip($event, row)"
              @mouseleave="hideTokenTooltip"
            >
              <div class="flex h-4 w-4 cursor-help items-center justify-center rounded-full bg-gray-100 transition-colors group-hover:bg-blue-100 dark:bg-gray-700 dark:group-hover:bg-blue-900/50">
                <Icon name="infoCircle" size="xs" class="text-gray-400 group-hover:text-blue-500 dark:text-gray-500 dark:group-hover:text-blue-400" />
              </div>
            </div>
          </div>
        </template>

        <template #header-request_body_bytes="{ column }">
          <span class="cursor-help" :title="t('admin.usage.requestBodyBytesHint')">{{ column.label }}</span>
        </template>

        <template #cell-request_body_bytes="{ row }">
          <span
            v-if="row.request_body_bytes != null"
            class="text-sm font-mono text-gray-600 dark:text-gray-400"
            :title="`${row.request_body_bytes} B`"
            data-testid="usage-request-body-bytes"
          >{{ formatRequestBodyBytes(row.request_body_bytes) }}</span>
          <span v-else class="text-sm text-gray-400 dark:text-gray-500" :title="t('admin.usage.stopReasonNotRecorded')" data-testid="usage-request-body-bytes">-</span>
        </template>

        <template #header-cost="{ column }">
          <UsageCostLegend :label="column.label" show-account-cost show-reference />
        </template>

        <template #cell-cost="{ row }">
          <UsageCostCell
            :row="row"
            :account-cost="row.account_rate_multiplier != null ? row.total_cost * row.account_rate_multiplier : null"
            :detail-active="isCostDetailOwner(row)"
            @show-detail="showCostDetail($event, row)"
            @hide-detail="hideCostDetail(row)"
          >
            <LongContextIndicator :info="usageLongContext(row)" class="mt-1" />
            <NativeChatCharges :record="row" />
          </UsageCostCell>
        </template>

        <template #cell-latency="{ row }">
          <UsageLatencyCell :row="row" />
        </template>

        <template #cell-created_at="{ value }">
          <span class="text-sm text-gray-600 dark:text-gray-400">{{ formatDateTime(value) }}</span>
        </template>

        <template #cell-user_agent="{ row }">
          <span v-if="row.user_agent" class="text-sm text-gray-600 dark:text-gray-400 block max-w-[320px] truncate" :title="row.user_agent">{{ formatUserAgent(row.user_agent) }}</span>
          <span v-else class="text-sm text-gray-400 dark:text-gray-500">-</span>
        </template>

        <template #cell-ip_address="{ row }">
          <span v-if="row.ip_address" class="text-sm font-mono text-gray-600 dark:text-gray-400">{{ row.ip_address }}</span>
          <span v-else class="text-sm text-gray-400 dark:text-gray-500">-</span>
        </template>

        <template #empty><EmptyState :message="t('usage.noRecords')" /></template>
      </DataTable>
    </div>
  </div>

  <!-- Token Tooltip Portal -->
  <Teleport to="body">
    <div
      v-if="tokenTooltipVisible"
      class="fixed z-9999 pointer-events-none -translate-y-1/2"
      :style="{
        left: tokenTooltipPosition.x + 'px',
        top: tokenTooltipPosition.y + 'px'
      }"
    >
      <div class="whitespace-nowrap rounded-lg border border-gray-700 bg-gray-900 px-3 py-2.5 text-xs text-white shadow-xl dark:border-gray-600 dark:bg-gray-800">
        <div class="space-y-1.5">
          <div>
            <div class="text-xs font-semibold text-gray-300 mb-1">{{ t('usage.tokenDetails') }}</div>
            <div v-if="tokenTooltipData && tokenTooltipData.input_tokens > 0" class="flex items-center justify-between gap-4">
              <span class="text-gray-400">{{ t('tokens.input') }}</span>
              <span class="font-medium text-white">{{ tokenTooltipData.input_tokens.toLocaleString() }}</span>
            </div>
            <div v-if="tokenTooltipData && tokenTooltipData.output_tokens > 0" class="flex items-center justify-between gap-4">
              <span class="text-gray-400">{{ t('admin.usage.outputTokens') }}</span>
              <span class="font-medium text-white">{{ tokenTooltipData.output_tokens.toLocaleString() }}</span>
            </div>
            <div v-if="tokenTooltipData && tokenTooltipData.cache_creation_tokens > 0">
              <!-- 有 5m/1h 明细时，展开显示 -->
              <template v-if="tokenTooltipData.cache_creation_5m_tokens > 0 || tokenTooltipData.cache_creation_1h_tokens > 0">
                <div v-if="tokenTooltipData.cache_creation_5m_tokens > 0" class="flex items-center justify-between gap-4">
                  <span class="text-gray-400 flex items-center gap-1.5">
                    {{ t('admin.usage.cacheCreation5mTokens') }}
                    <span class="inline-flex items-center rounded-sm px-1 py-px text-[10px] font-medium leading-tight bg-amber-500/20 text-amber-400 ring-1 ring-inset ring-amber-500/30">5m</span>
                  </span>
                  <span class="font-medium text-white">{{ tokenTooltipData.cache_creation_5m_tokens.toLocaleString() }}</span>
                </div>
                <div v-if="tokenTooltipData.cache_creation_1h_tokens > 0" class="flex items-center justify-between gap-4">
                  <span class="text-gray-400 flex items-center gap-1.5">
                    {{ t('admin.usage.cacheCreation1hTokens') }}
                    <span class="inline-flex items-center rounded-sm px-1 py-px text-[10px] font-medium leading-tight bg-orange-500/20 text-orange-400 ring-1 ring-inset ring-orange-500/30">1h</span>
                  </span>
                  <span class="font-medium text-white">{{ tokenTooltipData.cache_creation_1h_tokens.toLocaleString() }}</span>
                </div>
              </template>
              <!-- 无明细时，只显示聚合值 -->
              <div v-else class="flex items-center justify-between gap-4">
                <span class="text-gray-400">{{ t('tokens.cacheWrite') }}</span>
                <span class="font-medium text-white">{{ tokenTooltipData.cache_creation_tokens.toLocaleString() }}</span>
              </div>
            </div>
            <div v-if="tokenTooltipData && tokenTooltipData.cache_ttl_overridden" class="flex items-center justify-between gap-4">
              <span class="text-gray-400 flex items-center gap-1.5">
                {{ t('usage.cacheTtlOverriddenLabel') }}
                <span class="inline-flex items-center rounded-sm px-1 py-px text-[10px] font-medium leading-tight bg-rose-500/20 text-rose-400 ring-1 ring-inset ring-rose-500/30">R-{{ tokenTooltipData.cache_creation_1h_tokens > 0 ? '5m' : '1H' }}</span>
              </span>
              <span class="font-medium text-rose-400">{{ tokenTooltipData.cache_creation_1h_tokens > 0 ? t('usage.cacheTtlOverridden1h') : t('usage.cacheTtlOverridden5m') }}</span>
            </div>
            <div v-if="tokenTooltipData && tokenTooltipData.cache_read_tokens > 0" class="flex items-center justify-between gap-4">
              <span class="text-gray-400">{{ t('admin.usage.cacheReadTokens') }}</span>
              <span class="font-medium text-white">{{ tokenTooltipData.cache_read_tokens.toLocaleString() }}</span>
            </div>
            <div v-if="tokenTooltipData" class="flex items-center justify-between gap-4" data-testid="usage-stop-reason">
              <span class="text-gray-400">{{ t('admin.usage.stopReason') }}</span>
              <span v-if="tokenTooltipData.stop_reason" class="font-mono font-medium text-white">{{ tokenTooltipData.stop_reason }}</span>
              <span v-else class="text-gray-500">{{ t('admin.usage.stopReasonNotRecorded') }}</span>
            </div>
          </div>
          <div class="flex items-center justify-between gap-6 border-t border-gray-700 pt-1.5">
            <span class="text-gray-400">{{ t('tokens.total') }}</span>
            <span class="font-semibold text-blue-400">{{ ((tokenTooltipData?.input_tokens || 0) + (tokenTooltipData?.output_tokens || 0) + (tokenTooltipData?.cache_creation_tokens || 0) + (tokenTooltipData?.cache_read_tokens || 0)).toLocaleString() }}</span>
          </div>
        </div>
        <div class="absolute right-full top-1/2 h-0 w-0 -translate-y-1/2 border-b-[6px] border-r-[6px] border-t-[6px] border-b-transparent border-r-gray-900 border-t-transparent dark:border-r-gray-800"></div>
      </div>
    </div>
  </Teleport>

  <!-- Cost Tooltip Portal -->
  <Teleport to="body">
    <div
      v-if="tooltipVisible"
      ref="costTooltipPanel"
      class="fixed z-9999 pointer-events-none -translate-y-1/2"
      :style="{
        left: tooltipPosition.x + 'px',
        top: tooltipPosition.y + 'px'
      }"
    >
      <div class="max-h-[calc(100vh-1rem)] overflow-y-auto whitespace-nowrap rounded-lg border border-gray-700 bg-gray-900 px-3 py-2.5 text-xs text-white shadow-xl dark:border-gray-600 dark:bg-gray-800">
        <div class="space-y-1.5">
          <!-- Cost Breakdown -->
          <div class="mb-2 border-b border-gray-700 pb-1.5">
            <div class="text-xs font-semibold text-gray-300 mb-1">{{ t('usage.costDetails') }}</div>
            <div v-if="tooltipData && tooltipData.input_cost > 0" class="flex items-center justify-between gap-4">
              <span class="text-gray-400">{{ t(isNativeChatUsage(tooltipData) ? 'usage.nativeChatTurnFee' : 'admin.usage.inputCost') }}</span>
              <span class="font-medium text-white">${{ tooltipData.input_cost.toFixed(6) }}</span>
            </div>
            <div v-if="tooltipData && tooltipData.output_cost > 0" class="flex items-center justify-between gap-4">
              <span class="text-gray-400">{{ t(isNativeChatUsage(tooltipData) ? 'usage.nativeChatImageFee' : 'admin.usage.outputCost') }}</span>
              <span class="font-medium text-white">${{ tooltipData.output_cost.toFixed(6) }}</span>
            </div>
            <div v-if="tooltipData && tooltipData.input_tokens > 0" class="flex items-center justify-between gap-4">
              <span class="text-gray-400">{{ t('usage.inputTokenPrice') }}</span>
              <span class="font-medium text-sky-300">{{ formatTokenPricePerMillion(tooltipData.input_cost, tooltipData.input_tokens) }} {{ t('usage.perMillionTokens') }}</span>
            </div>
            <div v-if="tooltipData && tooltipData.output_tokens > 0" class="flex items-center justify-between gap-4">
              <span class="text-gray-400">{{ t('usage.outputTokenPrice') }}</span>
              <span class="font-medium text-violet-300">{{ formatTokenPricePerMillion(tooltipData.output_cost, tooltipData.output_tokens) }} {{ t('usage.perMillionTokens') }}</span>
            </div>
            <div v-if="tooltipData && tooltipData.cache_creation_5m_cost > 0" class="flex items-center justify-between gap-4">
              <span class="text-gray-400">{{ t('admin.usage.cacheCreation5mCost') }}</span>
              <span class="font-medium text-white">${{ tooltipData.cache_creation_5m_cost.toFixed(6) }}</span>
            </div>
            <div v-if="tooltipData && tooltipData.cache_creation_5m_cost > 0 && tooltipData.cache_creation_5m_tokens > 0" class="flex items-center justify-between gap-4">
              <span class="text-gray-400">{{ t('admin.usage.cacheCreation5mPrice') }}</span>
              <span class="font-medium text-amber-300">{{ formatTokenPricePerMillion(tooltipData.cache_creation_5m_cost, tooltipData.cache_creation_5m_tokens) }} {{ t('usage.perMillionTokens') }}</span>
            </div>
            <div v-if="tooltipData && tooltipData.cache_creation_1h_cost > 0" class="flex items-center justify-between gap-4">
              <span class="text-gray-400">{{ t('admin.usage.cacheCreation1hCost') }}</span>
              <span class="font-medium text-white">${{ tooltipData.cache_creation_1h_cost.toFixed(6) }}</span>
            </div>
            <div v-if="tooltipData && tooltipData.cache_creation_1h_cost > 0 && tooltipData.cache_creation_1h_tokens > 0" class="flex items-center justify-between gap-4">
              <span class="text-gray-400">{{ t('admin.usage.cacheCreation1hPrice') }}</span>
              <span class="font-medium text-orange-300">{{ formatTokenPricePerMillion(tooltipData.cache_creation_1h_cost, tooltipData.cache_creation_1h_tokens) }} {{ t('usage.perMillionTokens') }}</span>
            </div>
            <div v-if="tooltipData && tooltipData.cache_creation_cost > 0 && tooltipData.cache_creation_5m_cost <= 0 && tooltipData.cache_creation_1h_cost <= 0" class="flex items-center justify-between gap-4">
              <span class="text-gray-400">{{ t('admin.usage.cacheCreationCost') }}</span>
              <span class="font-medium text-white">${{ tooltipData.cache_creation_cost.toFixed(6) }}</span>
            </div>
            <div v-if="tooltipData && tooltipData.cache_creation_cost > 0 && tooltipData.cache_creation_tokens > 0 && tooltipData.cache_creation_5m_cost <= 0 && tooltipData.cache_creation_1h_cost <= 0" class="flex items-center justify-between gap-4">
              <span class="text-gray-400">{{ t('admin.usage.cacheCreationPrice') }}</span>
              <span class="font-medium text-amber-300">{{ formatTokenPricePerMillion(tooltipData.cache_creation_cost, tooltipData.cache_creation_tokens) }} {{ t('usage.perMillionTokens') }}</span>
            </div>
            <div v-if="tooltipData && tooltipData.cache_read_cost > 0" class="flex items-center justify-between gap-4">
              <span class="text-gray-400">{{ t('admin.usage.cacheReadCost') }}</span>
              <span class="font-medium text-white">${{ tooltipData.cache_read_cost.toFixed(6) }}</span>
            </div>
            <div v-if="tooltipData && tooltipData.cache_read_cost > 0 && tooltipData.cache_read_tokens > 0" class="flex items-center justify-between gap-4">
              <span class="text-gray-400">{{ t('admin.usage.cacheReadPrice') }}</span>
              <span class="font-medium text-sky-300">{{ formatTokenPricePerMillion(tooltipData.cache_read_cost, tooltipData.cache_read_tokens) }} {{ t('usage.perMillionTokens') }}</span>
            </div>
          </div>
          <!-- Rate and Summary -->
          <div class="flex items-center justify-between gap-6">
            <span class="text-gray-400">{{ t('usage.serviceTier') }}</span>
            <span class="font-semibold text-cyan-300">{{ getUsageServiceTierLabel(tooltipData?.service_tier, t) }}</span>
          </div>
          <div class="flex items-center justify-between gap-6">
            <span class="text-gray-400" data-testid="usage-rate-label">{{ usageRateText(tooltipData).ask ? t('usage.dealPrice') : t('usage.rate') }}</span>
            <span class="font-semibold text-blue-400" data-testid="usage-rate-value">{{ usageRateText(tooltipData).text }}</span>
          </div>
          <div class="flex items-center justify-between gap-6">
            <span class="text-gray-400">{{ t('usage.groupModelMultiplier') }}</span>
            <span class="font-semibold text-blue-400">{{ (tooltipData?.model_rate_multiplier ?? 1).toFixed(4) }}x</span>
          </div>
          <div class="flex items-center justify-between gap-6">
            <span class="text-gray-400">{{ t('usage.paygUserDiscount') }}</span>
            <span class="font-semibold text-blue-400">{{ (tooltipData?.user_payg_discount_multiplier ?? 1).toFixed(4) }}x</span>
          </div>
          <div v-if="tooltipData?.account_payg_discount_multiplier != null && tooltipData.account_payg_discount_multiplier !== 1" class="flex items-center justify-between gap-6">
            <span class="text-gray-400">{{ t('usage.legacyPaygAccountDiscount') }}</span>
            <span class="font-semibold text-amber-400">{{ tooltipData.account_payg_discount_multiplier.toFixed(4) }}x</span>
          </div>
          <div class="flex items-center justify-between gap-6">
            <span class="text-gray-400">{{ t('usage.accountMultiplier') }}</span>
            <span class="font-semibold text-blue-400">{{ (tooltipData?.account_rate_multiplier ?? 1).toFixed(2) }}x</span>
          </div>
          <LongContextIndicator :info="usageLongContext(tooltipData)" detailed class="border-t border-gray-700 pt-2" />
          <div v-if="tooltipData?.pricing_snapshot" class="space-y-2 border-t border-gray-700 pt-2">
            <div class="flex items-center justify-between gap-6"><span class="text-gray-400">{{ t('admin.modelPricing.referenceCost') }}</span><span>${{ tooltipData.pricing_snapshot.reference_total_cost.toFixed(6) }}</span></div>
            <div class="flex items-center justify-between gap-6"><span class="text-gray-400">{{ t('admin.modelPricing.resolved') }}</span><span class="font-mono">{{ tooltipData.pricing_snapshot.resolved_model }}</span></div>
            <div class="flex items-center justify-between gap-6"><span class="text-gray-400">{{ t('admin.modelPricing.snapshot') }}</span><span class="font-mono">{{ tooltipData.pricing_snapshot.version.slice(0, 12) }}</span></div>
          </div>
          <div class="flex items-center justify-between gap-6">
            <span class="text-gray-400">{{ t('usage.original') }}</span>
            <span class="font-medium text-white">${{ tooltipData?.total_cost?.toFixed(6) || '0.000000' }}</span>
          </div>
          <div class="flex items-center justify-between gap-6">
            <span class="text-gray-400">{{ t(usageBillingLabel(tooltipData?.billing_type)) }}</span>
            <span class="font-semibold text-green-400">${{ tooltipData?.actual_cost?.toFixed(6) || '0.000000' }}</span>
          </div>
          <div v-if="tooltipData?.metered_cost != null" class="flex items-center justify-between gap-6" data-testid="tooltip-hosted-usage">
            <span class="text-gray-400">{{ t('hostedUsage.total') }}</span>
            <span class="font-medium text-gray-300">${{ tooltipData.metered_cost.toFixed(6) }}</span>
          </div>
          <div class="flex items-center justify-between gap-6 border-t border-gray-700 pt-1.5">
            <span class="text-gray-400">{{ t('usage.accountBilled') }}</span>
            <span class="font-semibold text-green-400">
              ${{ (((tooltipData?.total_cost || 0) * (tooltipData?.account_rate_multiplier ?? 1)) || 0).toFixed(6) }}
            </span>
          </div>
        </div>
        <div v-if="tooltipAttached" class="absolute right-full top-1/2 h-0 w-0 -translate-y-1/2 border-b-[6px] border-r-[6px] border-t-[6px] border-b-transparent border-r-gray-900 border-t-transparent dark:border-r-gray-800"></div>
      </div>
    </div>
  </Teleport>
</template>

<script setup lang="ts">
import UserIdentityTooltip from '@/components/admin/user/UserIdentityTooltip.vue'
import { usageBillingLabel } from '@/utils/usageBilling'
import { clientAttestationBadgeClass, clientAttestationStatusFromCode } from '@/utils/clientAttestation'
import ModerationResultCell from './ModerationResultCell.vue'
import TokenCount from '@/components/common/TokenCount.vue'
import { ref, nextTick, useTemplateRef, toRaw } from 'vue'
import { placeSidePanel } from '@/utils/sidePanelPlacement'
import { useI18n } from 'vue-i18n'
import { formatDateTime, formatReasoningEffort, getEffectiveReasoningEffort } from '@/utils/format'
import { formatTokenPricePerMillion } from '@/utils/usagePricing'
import { usageRateText } from '@/utils/market'
import { usageLongContext } from '@/utils/usageLongContext'
import InputContextIndicator from '@/components/common/InputContextIndicator.vue'
import LongContextIndicator from '@/components/common/LongContextIndicator.vue'
import { isNativeChatUsage } from '@/utils/nativeChatUsage'
import NativeChatCharges from '@/components/common/NativeChatCharges.vue'
import { getUsageServiceTierLabel } from '@/utils/usageServiceTier'
import UsageCostCell from '@/components/common/UsageCostCell.vue'
import UsageLatencyCell from '@/components/common/UsageLatencyCell.vue'
import UsageCostLegend from '@/components/common/UsageCostLegend.vue'
import { resolveUsageRequestType } from '@/utils/usageRequestType'
import { formatRequestBodyBytes } from '@/utils/requestBodyBytes'
import DataTable from '@/components/common/DataTable.vue'
import EmptyState from '@/components/common/EmptyState.vue'
import Icon from '@/components/icons/Icon.vue'
import type { AdminUsageLog } from '@/types'

defineProps(['data', 'loading', 'columns'])
const emit = defineEmits(['userClick', 'sessionClick', 'viewRefusalAudit'])
const { t } = useI18n()

// Badge only for collected, non-valid client checks (NULL = not collected).
const attestationBadge = (row: AdminUsageLog) => {
  const status = clientAttestationStatusFromCode(row.client_attestation)
  return status && status !== 'valid' ? status : null
}

// Claude entrypoint warning: an observe group found the declared entrypoint
// non-compliant but the request was served.
const clientEntrypointTooltip = (row: AdminUsageLog): string => {
  const flag = row.client_entrypoint
  if (!flag) return ''
  const body = flag.body_status === 'valid' ? flag.body : `<${flag.body_status}>`
  const policy = flag.policy === 'enforce'
    ? t('admin.groups.claudeEntrypoint.policyEnforce')
    : t('admin.groups.claudeEntrypoint.policyObserve')
  return [
    `${t('admin.usage.clientEntrypoint.ua')}: ${flag.ua}`,
    `${t('admin.usage.clientEntrypoint.body')}: ${body}`,
    `${t('admin.usage.clientEntrypoint.reason')}: ${t(`admin.groups.claudeEntrypoint.reasons.${flag.reason}`)}`,
    `${t('admin.usage.clientEntrypoint.group')}: #${flag.group_id}`,
    `${t('admin.usage.clientEntrypoint.policy')}: ${policy}`
  ].join('\n')
}

// Tooltip state - cost
const tooltipVisible = ref(false)
const tooltipAttached = ref(true)
const costTooltipPanel = useTemplateRef<HTMLElement>('costTooltipPanel')
const tooltipPosition = ref({ x: 0, y: 0 })
const tooltipData = ref<AdminUsageLog | null>(null)

// Tooltip state - token
const tokenTooltipVisible = ref(false)
const tokenTooltipPosition = ref({ x: 0, y: 0 })
const tokenTooltipData = ref<AdminUsageLog | null>(null)

const getRequestTypeLabel = (row: AdminUsageLog): string => {
  const requestType = resolveUsageRequestType(row)
  if (requestType === 'ws_v2') return t('usage.ws')
  if (requestType === 'stream') return t('usage.stream')
  if (requestType === 'sync') return t('usage.sync')
  return t('usage.unknown')
}

const getRequestTypeBadgeClass = (row: AdminUsageLog): string => {
  const requestType = resolveUsageRequestType(row)
  if (requestType === 'ws_v2') return 'bg-violet-100 text-violet-800 dark:bg-violet-900 dark:text-violet-200'
  if (requestType === 'stream') return 'bg-blue-100 text-blue-800 dark:bg-blue-900 dark:text-blue-200'
  if (requestType === 'sync') return 'bg-gray-100 text-gray-800 dark:bg-gray-700 dark:text-gray-200'
  return 'bg-amber-100 text-amber-800 dark:bg-amber-900 dark:text-amber-200'
}



const formatUserAgent = (ua: string): string => {
  return ua
}

const hasSessionAccountSwitch = (row: AdminUsageLog): boolean => {
  return (row.session_account_count || 0) > 1
}

const hasFailoverEvents = (row: AdminUsageLog): boolean => {
  return (row.failover_events || []).length > 0
}

const formatSessionAccounts = (row: AdminUsageLog): string => {
  const accounts = row.session_accounts || []
  if (accounts.length === 0) return t('admin.usage.accountSwitchHint')
  return accounts.map((account) => `${account.name || '-'} #${account.id}`).join(' -> ')
}

const formatFailoverEvents = (row: AdminUsageLog): string => {
  const target = row.account ? `${row.account.name || '-'} #${row.account.id}` : '-'
  const events = row.failover_events || []
  if (events.length === 0) return t('admin.usage.failoverHint')
  return events.map((event) => {
    const source = event.source_account
      ? `${event.source_account.name || '-'} #${event.source_account.id}`
      : '-'
    const status = event.status_code ? `HTTP ${event.status_code}` : ''
    const sourceText = `${source} -> ${target}`
    const message = [event.message, status].filter(Boolean).join(' / ')
    const detail = event.detail || event.error_source || event.error_type || ''
    return [sourceText, message, detail].filter(Boolean).join('\n')
  }).join('\n\n')
}

const focusSession = (row: AdminUsageLog) => {
  if (!row.session_id) return
  emit('sessionClick', row.session_id)
}

// Cost tooltip functions
const showTooltip = (event: Event, row: AdminUsageLog) => {
  const target = event.currentTarget as HTMLElement
  const rect = target.getBoundingClientRect()
  tooltipData.value = row
  // Right of the icon, vertically centred; then kept inside the viewport once measured.
  tooltipPosition.value = { x: rect.right + 8, y: rect.top + rect.height / 2 }
  tooltipAttached.value = true
  tooltipVisible.value = true
  nextTick(() => {
    const panel = costTooltipPanel.value
    if (!panel || !tooltipVisible.value) return
    const placed = placeSidePanel(rect, { width: panel.offsetWidth, height: panel.offsetHeight })
    tooltipPosition.value = { x: placed.x, y: placed.y }
    tooltipAttached.value = placed.attached
  })
}

const hideTooltip = () => {
  tooltipVisible.value = false
  tooltipData.value = null
}

// One shared breakdown panel: the row that last opened it owns it, and close
// events from any other row are ignored.
const costDetailOwner = ref<unknown>(null)
const costRowKey = (row: AdminUsageLog): unknown => row.id ?? row.request_id ?? toRaw(row)
const isCostDetailOwner = (row: AdminUsageLog) => costDetailOwner.value === costRowKey(row)
const showCostDetail = (event: Event, row: AdminUsageLog) => {
  costDetailOwner.value = costRowKey(row)
  showTooltip(event, row)
}
const hideCostDetail = (row: AdminUsageLog) => {
  if (!isCostDetailOwner(row)) return
  costDetailOwner.value = null
  hideTooltip()
}

// Token tooltip functions
const showTokenTooltip = (event: MouseEvent, row: AdminUsageLog) => {
  const target = event.currentTarget as HTMLElement
  const rect = target.getBoundingClientRect()
  tokenTooltipData.value = row
  tokenTooltipPosition.value.x = rect.right + 8
  tokenTooltipPosition.value.y = rect.top + rect.height / 2
  tokenTooltipVisible.value = true
}

const hideTokenTooltip = () => {
  tokenTooltipVisible.value = false
  tokenTooltipData.value = null
}
</script>
