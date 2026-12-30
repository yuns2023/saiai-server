<template>
  <div class="card p-6">
    <!-- Toolbar: left filters (multi-line) + right actions -->
    <div class="flex flex-wrap items-end justify-between gap-4">
      <!-- Left: filters (allowed to wrap to multiple rows) -->
      <div class="flex flex-1 flex-wrap items-end gap-4">
        <!-- User Search -->
        <div ref="userSearchRef" class="usage-filter-dropdown relative w-full sm:w-auto sm:min-w-[240px]">
          <label class="input-label">{{ t('admin.usage.userFilter') }}</label>
          <input
            v-model="userKeyword"
            type="text"
            class="input pr-8"
            :placeholder="filters.user_id ? `#${filters.user_id}` : t('admin.usage.searchUserPlaceholder')"
            @input="debounceUserSearch"
            @focus="showUserDropdown = true"
          />
          <button
            v-if="filters.user_id"
            type="button"
            @click="clearUser"
            class="absolute right-2 top-9 text-gray-400"
            aria-label="Clear user filter"
          >
            ✕
          </button>
          <div
            v-if="showUserDropdown && (userResults.length > 0 || userKeyword)"
            class="absolute z-50 mt-1 max-h-60 w-full overflow-auto rounded-lg border bg-white shadow-lg dark:bg-gray-800"
          >
            <button
              v-for="u in userResults"
              :key="u.id"
              type="button"
              @click="selectUser(u)"
              class="w-full px-4 py-2 text-left hover:bg-gray-100 dark:hover:bg-gray-700"
            >
              <UserIdentityTooltip :user-id="u.id" :pin-on-click="false"><span>{{ u.email }}</span></UserIdentityTooltip>
              <span class="ml-2 text-xs text-gray-400">#{{ u.id }}</span>
            </button>
          </div>
        </div>

        <!-- API Key Search -->
        <div ref="apiKeySearchRef" class="usage-filter-dropdown relative w-full sm:w-auto sm:min-w-[240px]">
          <label class="input-label">{{ t('usage.apiKeyFilter') }}</label>
          <input
            v-model="apiKeyKeyword"
            type="text"
            class="input pr-8"
            :placeholder="filters.api_key_id ? `Key #${filters.api_key_id}` : t('admin.usage.searchApiKeyPlaceholder')"
            @input="debounceApiKeySearch"
            @focus="onApiKeyFocus"
          />
          <button
            v-if="filters.api_key_id"
            type="button"
            @click="onClearApiKey"
            class="absolute right-2 top-9 text-gray-400"
            aria-label="Clear API key filter"
          >
            ✕
          </button>
          <div
            v-if="showApiKeyDropdown && apiKeyResults.length > 0"
            class="absolute z-50 mt-1 max-h-60 w-full overflow-auto rounded-lg border bg-white shadow-lg dark:bg-gray-800"
          >
            <button
              v-for="k in apiKeyResults"
              :key="k.id"
              type="button"
              @click="selectApiKey(k)"
              class="w-full px-4 py-2 text-left hover:bg-gray-100 dark:hover:bg-gray-700"
            >
              <span class="truncate">{{ k.name || `#${k.id}` }}</span>
              <span class="ml-2 text-xs text-gray-400">#{{ k.id }}</span>
            </button>
          </div>
        </div>

        <!-- Session ID Filter -->
        <div class="relative w-full sm:w-auto sm:min-w-[260px]">
          <label class="input-label">{{ t('usage.sessionId') }}</label>
          <input
            v-model.trim="filters.session_id"
            type="text"
            class="input pr-8 font-mono text-sm"
            :placeholder="t('admin.usage.sessionIdPlaceholder')"
            @keyup.enter="emitChange"
            @blur="emitChange"
          />
          <button
            v-if="filters.session_id"
            type="button"
            @click="clearSessionId"
            class="absolute right-2 top-9 text-gray-400"
            aria-label="Clear session ID filter"
          >
            ✕
          </button>
        </div>

        <!-- Model Filter -->
        <div class="w-full sm:w-auto sm:min-w-[220px]">
          <label class="input-label">{{ t('usage.model') }}</label>
          <Select v-model="filters.model" :options="modelOptions" searchable @change="emitChange" />
        </div>

        <!-- Account Filter -->
        <div ref="accountSearchRef" class="usage-filter-dropdown relative w-full sm:w-auto sm:min-w-[220px]">
          <label class="input-label">{{ t('admin.usage.account') }}</label>
          <input
            v-model="accountKeyword"
            type="text"
            class="input pr-8"
            :placeholder="t('admin.usage.searchAccountPlaceholder')"
            @input="debounceAccountSearch"
            @focus="showAccountDropdown = true"
          />
          <button
            v-if="filters.account_id"
            type="button"
            @click="clearAccount"
            class="absolute right-2 top-9 text-gray-400"
            aria-label="Clear account filter"
          >
            ✕
          </button>
          <div
            v-if="showAccountDropdown && (accountResults.length > 0 || accountKeyword)"
            class="absolute z-50 mt-1 max-h-60 w-full overflow-auto rounded-lg border bg-white shadow-lg dark:bg-gray-800"
          >
            <button
              v-for="a in accountResults"
              :key="a.id"
              type="button"
              @click="selectAccount(a)"
              class="w-full px-4 py-2 text-left hover:bg-gray-100 dark:hover:bg-gray-700"
            >
              <span class="truncate">{{ a.name }}</span>
              <span class="ml-2 text-xs text-gray-400">#{{ a.id }}</span>
            </button>
          </div>
        </div>

        <!-- Request Type Filter -->
        <div class="w-full sm:w-auto sm:min-w-[180px]">
          <label class="input-label">{{ t('usage.type') }}</label>
          <Select v-model="filters.request_type" :options="requestTypeOptions" @change="emitChange" />
        </div>

        <!-- Billing Type Filter -->
        <div class="w-full sm:w-auto sm:min-w-[200px]">
          <label class="input-label">{{ t('admin.usage.billingType') }}</label>
          <Select v-model="filters.billing_type" :options="billingTypeOptions" @change="emitChange" />
        </div>

        <!-- Group Filter -->
        <div class="w-full sm:w-auto sm:min-w-[200px]">
          <label class="input-label">{{ t('admin.usage.group') }}</label>
          <Select v-model="filters.group_id" :options="groupOptions" searchable @change="emitChange" />
        </div>

        <!-- Platform Filter: platform of the account that served the request -->
        <div v-if="showPlatformFilter" class="w-full sm:w-auto sm:min-w-[180px]" data-testid="usage-filter-platform">
          <label class="input-label">{{ t('admin.usage.platform') }}</label>
          <Select v-model="filters.platform" :options="platformOptions" @change="emitChange" />
        </div>

        <div class="w-full sm:w-auto">
          <label class="input-label" for="usage-total-cost-threshold">{{ t('admin.usage.highCostThreshold') }}</label>
          <div class="flex items-center gap-2">
            <label class="flex cursor-pointer items-center gap-1.5 text-sm">
              <input
                type="checkbox"
                :checked="filters.total_cost_gt !== undefined"
                :aria-label="t('admin.usage.highCostOnly')"
                @change="toggleHighCost"
              />
              {{ t('admin.usage.highCostOnly') }}
            </label>
            <span class="text-sm">&gt; $</span>
            <input
              id="usage-total-cost-threshold"
              v-model.number="highCostThreshold"
              type="number"
              min="0.01"
              max="1000000"
              step="0.01"
              class="input w-24"
              @change="updateHighCostThreshold"
            />
          </div>
          <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">{{ t('admin.usage.highCostScope') }}</p>
        </div>

        <label v-if="showSessionDiagnostics" class="flex h-10 cursor-pointer items-center gap-2 text-sm">
          <input v-model="filters.moderation_flagged" :aria-label="t('admin.groups.inputModeration.onlyAlerts')" type="checkbox" @change="emitChange" />
          {{ t('admin.groups.inputModeration.onlyAlerts') }}
        </label>
        <label v-if="showSessionDiagnostics" class="flex h-10 cursor-pointer items-center gap-2 text-sm">
          <input
            v-model="filters.entrypoint_flagged"
            :aria-label="t('admin.usage.clientEntrypoint.onlyAlerts')"
            type="checkbox"
            data-testid="usage-filter-entrypoint-flagged"
            @change="emitChange"
          />
          {{ t('admin.usage.clientEntrypoint.onlyAlerts') }}
        </label>
        <label v-if="showSessionDiagnostics" class="flex h-10 cursor-pointer items-center gap-2 text-sm">
          <input
            :checked="filters.stop_reason === 'refusal'"
            :aria-label="t('admin.usage.refusalAudit.onlyRefusal')"
            type="checkbox"
            data-testid="usage-filter-refusal-only"
            @change="toggleRefusalOnly"
          />
          {{ t('admin.usage.refusalAudit.onlyRefusal') }}
        </label>
        <!-- Session account-switch filter -->
        <div v-if="showSessionDiagnostics" class="w-full sm:w-auto sm:min-w-[190px]">
          <label class="input-label">{{ t('admin.usage.sessionDiagnostics') }}</label>
          <label class="flex h-10 cursor-pointer items-center gap-2 rounded-md border border-gray-300 bg-white px-3 text-sm text-gray-700 transition-colors hover:bg-gray-50 dark:border-dark-600 dark:bg-dark-700 dark:text-gray-200 dark:hover:bg-dark-600">
            <input
              v-model="filters.account_switch"
              type="checkbox"
              class="h-4 w-4 rounded-sm border-gray-300 text-primary-600 focus:ring-primary-500"
              @change="emitChange"
            />
            <span>{{ t('admin.usage.onlyAccountSwitchSessions') }}</span>
          </label>
        </div>

      </div>

      <!-- Right: actions -->
      <div v-if="showActions" class="flex w-full flex-wrap items-center justify-end gap-3 sm:w-auto">
        <button type="button" @click="$emit('refresh')" class="btn btn-secondary">
          {{ t('common.refresh') }}
        </button>
        <button type="button" @click="$emit('reset')" class="btn btn-secondary">
          {{ t('common.reset') }}
        </button>
        <slot name="after-reset" />
        <button v-if="!filters.moderation_flagged && !filters.entrypoint_flagged && !filters.stop_reason" type="button" @click="$emit('cleanup')" class="btn btn-danger">
          {{ t('admin.usage.cleanup.button') }}
        </button>
        <button type="button" @click="$emit('export')" :disabled="exporting" class="btn btn-primary">
          {{ t('usage.exportCsv') }}
        </button>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import UserIdentityTooltip from '@/components/admin/user/UserIdentityTooltip.vue'
import { ref, onMounted, onUnmounted, toRef, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { adminAPI } from '@/api/admin'
import Select, { type SelectOption } from '@/components/common/Select.vue'
import type { SimpleApiKey, SimpleUser } from '@/api/admin/usage'

type ModelValue = Record<string, any>

interface Props {
  modelValue: ModelValue
  exporting: boolean
  startDate: string
  endDate: string
  startTime?: string
  endTime?: string
  showActions?: boolean
  showSessionDiagnostics?: boolean
  /** Usage cleanup does not support the platform filter, so its dialog hides it. */
  showPlatformFilter?: boolean
}

const props = withDefaults(defineProps<Props>(), {
  showActions: true,
  showSessionDiagnostics: true,
  showPlatformFilter: true
})
const emit = defineEmits([
  'update:modelValue',
  'change',
  'refresh',
  'reset',
  'export',
  'cleanup'
])

const { t } = useI18n()
const filters = toRef(props, 'modelValue')

const userSearchRef = ref<HTMLElement | null>(null)
const apiKeySearchRef = ref<HTMLElement | null>(null)
const accountSearchRef = ref<HTMLElement | null>(null)

const userKeyword = ref('')
const userResults = ref<SimpleUser[]>([])
const showUserDropdown = ref(false)
let userSearchTimeout: ReturnType<typeof setTimeout> | null = null

const apiKeyKeyword = ref('')
const apiKeyResults = ref<SimpleApiKey[]>([])
const showApiKeyDropdown = ref(false)
let apiKeySearchTimeout: ReturnType<typeof setTimeout> | null = null

interface SimpleAccount {
  id: number
  name: string
}
const accountKeyword = ref('')
const accountResults = ref<SimpleAccount[]>([])
const showAccountDropdown = ref(false)
let accountSearchTimeout: ReturnType<typeof setTimeout> | null = null

const modelOptions = ref<SelectOption[]>([{ value: null, label: t('admin.usage.allModels') }])
const groupOptions = ref<SelectOption[]>([{ value: null, label: t('admin.usage.allGroups') }])

const requestTypeOptions = ref<SelectOption[]>([
  { value: null, label: t('admin.usage.allTypes') },
  { value: 'ws_v2', label: t('usage.ws') },
  { value: 'stream', label: t('usage.stream') },
  { value: 'sync', label: t('usage.sync') }
])

const platformOptions = ref<SelectOption[]>([
  { value: null, label: t('admin.usage.allPlatforms') },
  { value: 'anthropic', label: 'Anthropic' },
  { value: 'openai', label: 'OpenAI' },
  { value: 'gemini', label: 'Gemini' },
  { value: 'antigravity', label: 'Antigravity' },
  { value: 'sora', label: 'Sora' },
  { value: 'grok', label: 'Grok' }
])

const billingTypeOptions = ref<SelectOption[]>([
  { value: null, label: t('admin.usage.allBillingTypes') },
  { value: 0, label: t('admin.usage.billingTypeBalance') },
  { value: 1, label: t('admin.usage.billingTypeSubscription') }
])

const highCostThreshold = ref<number>(2)
const normalizedHighCostThreshold = () => {
  const value = Number(highCostThreshold.value)
  if (!Number.isFinite(value) || value <= 0 || value > 1_000_000) {
    highCostThreshold.value = 2
  }
  return highCostThreshold.value
}
const toggleHighCost = () => {
  filters.value.total_cost_gt = filters.value.total_cost_gt === undefined
    ? normalizedHighCostThreshold()
    : undefined
  emitChange()
}
const updateHighCostThreshold = () => {
  const value = normalizedHighCostThreshold()
  if (filters.value.total_cost_gt !== undefined) {
    filters.value.total_cost_gt = value
    emitChange()
  }
}

const emitChange = () => emit('change')

const toggleRefusalOnly = () => {
  filters.value.stop_reason = filters.value.stop_reason === 'refusal' ? undefined : 'refusal'
  emitChange()
}

const debounceUserSearch = () => {
  if (userSearchTimeout) clearTimeout(userSearchTimeout)
  userSearchTimeout = setTimeout(async () => {
    if (!userKeyword.value) {
      userResults.value = []
      return
    }
    try {
      userResults.value = await adminAPI.usage.searchUsers(userKeyword.value)
    } catch {
      userResults.value = []
    }
  }, 300)
}

const debounceApiKeySearch = () => {
  if (apiKeySearchTimeout) clearTimeout(apiKeySearchTimeout)
  apiKeySearchTimeout = setTimeout(async () => {
    try {
      apiKeyResults.value = await adminAPI.usage.searchApiKeys(
        filters.value.user_id,
        apiKeyKeyword.value || ''
      )
    } catch {
      apiKeyResults.value = []
    }
  }, 300)
}

const selectUser = async (u: SimpleUser) => {
  userKeyword.value = u.email
  showUserDropdown.value = false
  filters.value.user_id = u.id
  clearApiKey()

  // Auto-load API keys for this user
  try {
    apiKeyResults.value = await adminAPI.usage.searchApiKeys(u.id, '')
  } catch {
    apiKeyResults.value = []
  }

  emitChange()
}

const clearUser = () => {
  userKeyword.value = ''
  userResults.value = []
  showUserDropdown.value = false
  filters.value.user_id = undefined
  clearApiKey()
  emitChange()
}

const selectApiKey = (k: SimpleApiKey) => {
  apiKeyKeyword.value = k.name || String(k.id)
  showApiKeyDropdown.value = false
  filters.value.api_key_id = k.id
  emitChange()
}

const clearApiKey = () => {
  apiKeyKeyword.value = ''
  apiKeyResults.value = []
  showApiKeyDropdown.value = false
  filters.value.api_key_id = undefined
}

const onClearApiKey = () => {
  clearApiKey()
  emitChange()
}

const clearSessionId = () => {
  filters.value.session_id = undefined
  emitChange()
}

const debounceAccountSearch = () => {
  if (accountSearchTimeout) clearTimeout(accountSearchTimeout)
  accountSearchTimeout = setTimeout(async () => {
    if (!accountKeyword.value) {
      accountResults.value = []
      return
    }
    try {
      const res = await adminAPI.accounts.list(1, 20, { search: accountKeyword.value })
      accountResults.value = res.items.map((a) => ({ id: a.id, name: a.name }))
    } catch {
      accountResults.value = []
    }
  }, 300)
}

const selectAccount = (a: SimpleAccount) => {
  accountKeyword.value = a.name
  showAccountDropdown.value = false
  filters.value.account_id = a.id
  emitChange()
}

const clearAccount = () => {
  accountKeyword.value = ''
  accountResults.value = []
  showAccountDropdown.value = false
  filters.value.account_id = undefined
  emitChange()
}

const onApiKeyFocus = () => {
  showApiKeyDropdown.value = true
  // Trigger search if no results yet
  if (apiKeyResults.value.length === 0) {
    debounceApiKeySearch()
  }
}

const onDocumentClick = (e: MouseEvent) => {
  const target = e.target as Node | null
  if (!target) return

  const clickedInsideUser = userSearchRef.value?.contains(target) ?? false
  const clickedInsideApiKey = apiKeySearchRef.value?.contains(target) ?? false
  const clickedInsideAccount = accountSearchRef.value?.contains(target) ?? false

  if (!clickedInsideUser) showUserDropdown.value = false
  if (!clickedInsideApiKey) showApiKeyDropdown.value = false
  if (!clickedInsideAccount) showAccountDropdown.value = false
}

watch(
  () => [props.startDate, props.endDate, props.startTime, props.endTime] as const,
  ([startDate, endDate, startTime, endTime]) => {
    const preciseRange = Boolean(startTime || endTime)
    filters.value.start_date = preciseRange ? undefined : startDate
    filters.value.end_date = preciseRange ? undefined : endDate
  },
  { immediate: true }
)

watch(
  () => filters.value.user_id,
  (userId) => {
    if (!userId) {
      userKeyword.value = ''
      userResults.value = []
    }
  }
)

watch(
  () => filters.value.api_key_id,
  (apiKeyId) => {
    if (!apiKeyId) {
      apiKeyKeyword.value = ''
      apiKeyResults.value = []
    }
  }
)

watch(
  () => filters.value.account_id,
  (accountId) => {
    if (!accountId) {
      accountKeyword.value = ''
      accountResults.value = []
    }
  }
)

onMounted(async () => {
  document.addEventListener('click', onDocumentClick)

  try {
    const [gs, ms] = await Promise.all([
      adminAPI.groups.list(1, 1000),
      adminAPI.dashboard.getModelStats({
        start_date: props.startTime ? undefined : props.startDate,
        end_date: props.endTime ? undefined : props.endDate,
        start_time: props.startTime,
        end_time: props.endTime
      })
    ])

    groupOptions.value.push(...gs.items.map((g: any) => ({ value: g.id, label: g.name })))

    const uniqueModels = new Set<string>()
    ms.models?.forEach((s: any) => {
      if (s.model) {
        uniqueModels.add(s.model)
      }
    })
    modelOptions.value.push(
      ...Array.from(uniqueModels)
        .sort()
        .map((m) => ({ value: m, label: m }))
    )
  } catch {
    // Ignore filter option loading errors (page still usable)
  }
})

onUnmounted(() => {
  document.removeEventListener('click', onDocumentClick)
})
</script>
