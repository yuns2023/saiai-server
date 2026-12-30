<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { opsAPI, type OpsLongSessionGuardStatsResponse, type OpsLongSessionGuardWindowStats } from '@/api/admin/ops'
import { formatNumber } from '@/utils/format'

interface Props {
  groupIdFilter?: number | null
  refreshToken: number
}

const props = withDefaults(defineProps<Props>(), {
  groupIdFilter: null
})

const emit = defineEmits<{
  (e: 'openErrors', errorTypeQuery: string, windowRange: '24h' | '7d'): void
}>()

const { t } = useI18n()

const loading = ref(false)
const errorMessage = ref('')
const activeWindow = ref<'24h' | '7d'>('24h')
const stats = ref<OpsLongSessionGuardStatsResponse | null>(null)

const emptyWindow: OpsLongSessionGuardWindowStats = {
  hot_blocked: 0,
  taint_blocked: 0,
  dead_origin_blocked: 0,
  soft_origin_hit: 0
}

const currentWindow = computed<OpsLongSessionGuardWindowStats>(() => {
  if (!stats.value) return emptyWindow
  return activeWindow.value === '7d' ? stats.value.window_7d : stats.value.window_24h
})

let requestSeq = 0

async function loadStats() {
  const seq = ++requestSeq
  loading.value = true
  errorMessage.value = ''
  try {
    const res = await opsAPI.getLongSessionGuardStats({ group_id: props.groupIdFilter })
    if (seq !== requestSeq) return
    stats.value = res
  } catch (err: any) {
    if (seq !== requestSeq) return
    errorMessage.value = err?.message || t('admin.ops.longSessionGuard.loadFailed')
  } finally {
    if (seq === requestSeq) {
      loading.value = false
    }
  }
}

watch(
  () => [props.groupIdFilter, props.refreshToken] as const,
  () => {
    void loadStats()
  },
  { immediate: true }
)

function formatCount(v: number): string {
  return formatNumber(Math.max(0, Math.round(v || 0)))
}
</script>

<template>
  <div class="rounded-3xl bg-white p-5 shadow-sm ring-1 ring-gray-900/5 dark:bg-dark-800 dark:ring-dark-700">
    <div class="flex flex-wrap items-center justify-between gap-3">
      <div>
        <h3 class="text-sm font-bold text-gray-900 dark:text-white">
          {{ t('admin.ops.longSessionGuard.title') }}
        </h3>
        <p class="mt-0.5 text-xs text-gray-500 dark:text-gray-400">
          {{ t('admin.ops.longSessionGuard.subtitle') }}
        </p>
      </div>

      <div class="inline-flex items-center rounded-xl bg-gray-100 p-1 text-xs font-medium dark:bg-dark-700">
        <button
          type="button"
          class="rounded-lg px-2.5 py-1 transition-colors"
          :class="
            activeWindow === '24h'
              ? 'bg-white text-gray-900 shadow-xs dark:bg-dark-800 dark:text-white'
              : 'text-gray-600 hover:text-gray-900 dark:text-gray-300 dark:hover:text-white'
          "
          @click="activeWindow = '24h'"
        >
          {{ t('admin.ops.longSessionGuard.window24h') }}
        </button>
        <button
          type="button"
          class="rounded-lg px-2.5 py-1 transition-colors"
          :class="
            activeWindow === '7d'
              ? 'bg-white text-gray-900 shadow-xs dark:bg-dark-800 dark:text-white'
              : 'text-gray-600 hover:text-gray-900 dark:text-gray-300 dark:hover:text-white'
          "
          @click="activeWindow = '7d'"
        >
          {{ t('admin.ops.longSessionGuard.window7d') }}
        </button>
      </div>
    </div>

    <div
      v-if="errorMessage"
      class="mt-3 rounded-xl bg-red-50 px-3 py-2 text-xs text-red-600 dark:bg-red-900/20 dark:text-red-400"
    >
      {{ errorMessage }}
    </div>

    <div class="mt-4 grid grid-cols-2 gap-3 lg:grid-cols-4">
      <button
        type="button"
        class="group rounded-2xl border border-purple-200/70 bg-purple-50/50 p-3.5 text-left transition hover:border-purple-300 hover:bg-purple-50 dark:border-purple-900/40 dark:bg-purple-900/15 dark:hover:bg-purple-900/25"
        @click="emit('openErrors', 'long_session_failover_blocked', activeWindow)"
      >
        <div class="flex items-center justify-between text-xs font-medium text-purple-700 dark:text-purple-300">
          <span>{{ t('admin.ops.longSessionGuard.hotBlocked') }}</span>
          <span class="text-[10px] opacity-70 group-hover:opacity-100">{{ t('admin.ops.longSessionGuard.viewLogs') }}</span>
        </div>
        <div class="mt-1.5 text-2xl font-bold tabular-nums text-gray-900 dark:text-white">
          {{ loading && !stats ? '—' : formatCount(currentWindow.hot_blocked) }}
        </div>
        <div class="mt-1 text-[11px] text-gray-500 dark:text-gray-400">
          {{ t('admin.ops.longSessionGuard.hotBlockedDesc') }}
        </div>
      </button>

      <button
        type="button"
        class="group rounded-2xl border border-rose-200/70 bg-rose-50/50 p-3.5 text-left transition hover:border-rose-300 hover:bg-rose-50 dark:border-rose-900/40 dark:bg-rose-900/15 dark:hover:bg-rose-900/25"
        @click="emit('openErrors', 'long_session_tainted_blocked', activeWindow)"
      >
        <div class="flex items-center justify-between text-xs font-medium text-rose-700 dark:text-rose-300">
          <span>{{ t('admin.ops.longSessionGuard.taintBlocked') }}</span>
          <span class="text-[10px] opacity-70 group-hover:opacity-100">{{ t('admin.ops.longSessionGuard.viewLogs') }}</span>
        </div>
        <div class="mt-1.5 text-2xl font-bold tabular-nums text-gray-900 dark:text-white">
          {{ loading && !stats ? '—' : formatCount(currentWindow.taint_blocked) }}
        </div>
        <div class="mt-1 text-[11px] text-gray-500 dark:text-gray-400">
          {{ t('admin.ops.longSessionGuard.taintBlockedDesc') }}
        </div>
      </button>

      <button
        type="button"
        class="group rounded-2xl border border-amber-200/70 bg-amber-50/50 p-3.5 text-left transition hover:border-amber-300 hover:bg-amber-50 dark:border-amber-900/40 dark:bg-amber-900/15 dark:hover:bg-amber-900/25"
        @click="emit('openErrors', 'long_session_dead_origin_blocked', activeWindow)"
      >
        <div class="flex items-center justify-between text-xs font-medium text-amber-700 dark:text-amber-300">
          <span>{{ t('admin.ops.longSessionGuard.deadOriginBlocked') }}</span>
          <span class="text-[10px] opacity-70 group-hover:opacity-100">{{ t('admin.ops.longSessionGuard.viewLogs') }}</span>
        </div>
        <div class="mt-1.5 text-2xl font-bold tabular-nums text-gray-900 dark:text-white">
          {{ loading && !stats ? '—' : formatCount(currentWindow.dead_origin_blocked) }}
        </div>
        <div class="mt-1 text-[11px] text-gray-500 dark:text-gray-400">
          {{ t('admin.ops.longSessionGuard.deadOriginBlockedDesc') }}
        </div>
      </button>

      <div class="rounded-2xl border border-emerald-200/70 bg-emerald-50/50 p-3.5 text-left dark:border-emerald-900/40 dark:bg-emerald-900/15">
        <div class="text-xs font-medium text-emerald-700 dark:text-emerald-300">
          {{ t('admin.ops.longSessionGuard.softOriginHit') }}
        </div>
        <div class="mt-1.5 text-2xl font-bold tabular-nums text-gray-900 dark:text-white">
          {{ loading && !stats ? '—' : formatCount(currentWindow.soft_origin_hit) }}
        </div>
        <div class="mt-1 text-[11px] text-gray-500 dark:text-gray-400">
          {{ t('admin.ops.longSessionGuard.softOriginHitDesc') }}
        </div>
      </div>
    </div>
  </div>
</template>
