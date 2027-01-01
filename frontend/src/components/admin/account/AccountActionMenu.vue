<template>
  <Teleport to="body">
    <div v-if="show && position">
      <!-- Backdrop: click anywhere outside to close -->
      <div class="fixed inset-0 z-9998" @click="emit('close')"></div>
      <div
        ref="menuEl"
        class="action-menu-content fixed z-9999 max-h-[calc(100vh-16px)] w-52 overflow-x-hidden overflow-y-auto rounded-xl bg-white shadow-lg ring-1 ring-black/5 dark:bg-dark-800"
        :style="menuStyle"
        @click.stop
      >
        <div class="py-1">
          <template v-if="account">
            <button @click="$emit('stats', account); $emit('close')" class="flex w-full items-center gap-2 px-4 py-2 text-sm hover:bg-gray-100 dark:hover:bg-dark-700">
              <Icon name="chart" size="sm" class="text-indigo-500" />
              {{ t('admin.accounts.viewStats') }}
            </button>
            <button v-if="!isReadOnly" data-testid="menu-set-owner" @click="$emit('set-owner', account); $emit('close')" class="flex w-full items-center gap-2 px-4 py-2 text-sm hover:bg-gray-100 dark:hover:bg-dark-700">
              <Icon name="userCircle" size="sm" class="text-sky-600" />
              {{ t('admin.accounts.owner.menu') }}
            </button>
            <button v-if="canOpenMarket" data-testid="menu-market" @click="$emit('market', account); $emit('close')" class="flex w-full items-center gap-2 px-4 py-2 text-sm hover:bg-gray-100 dark:hover:bg-dark-700">
              <Icon name="users" size="sm" class="text-emerald-600" />
              {{ t('market.account.menu') }}
            </button>
            <button v-if="canEditPlanKind" data-testid="menu-plan-kind" @click="$emit('plan-kind', account); $emit('close')" class="flex w-full items-center gap-2 px-4 py-2 text-sm hover:bg-gray-100 dark:hover:bg-dark-700">
              <Icon name="badge" size="sm" class="text-gray-500" />
              {{ t('admin.accounts.planKind.menu') }}
            </button>
            <template v-if="!isReadOnly && (account.type === 'oauth' || account.type === 'setup-token')">
              <button @click="$emit('reauth', account); $emit('close')" class="flex w-full items-center gap-2 px-4 py-2 text-sm text-blue-600 hover:bg-gray-100 dark:hover:bg-dark-700">
                <Icon name="link" size="sm" />
                {{ t('admin.accounts.reAuthorize') }}
              </button>
              <button @click="$emit('refresh-token', account); $emit('close')" class="flex w-full items-center gap-2 px-4 py-2 text-sm text-purple-600 hover:bg-gray-100 dark:hover:bg-dark-700">
                <Icon name="refresh" size="sm" />
                {{ t('admin.accounts.refreshToken') }}
              </button>
            </template>
            <button v-if="account.platform === 'openai' && account.type === 'oauth'" @click="$emit('codex-reset', account); $emit('close')" class="flex w-full items-center gap-2 px-4 py-2 text-sm text-teal-600 hover:bg-gray-100 dark:hover:bg-dark-700">
              <Icon name="refresh" size="sm" />
              {{ t('admin.accounts.codexReset.title') }}
            </button>
            <div v-if="hasRecoverableState" class="my-1 border-t border-gray-100 dark:border-dark-700"></div>
            <button v-if="!isReadOnly && hasRecoverableState" @click="$emit('recover-state', account); $emit('close')" class="flex w-full items-center gap-2 px-4 py-2 text-sm text-emerald-600 hover:bg-gray-100 dark:hover:bg-dark-700">
              <Icon name="sync" size="sm" />
              {{ t('admin.accounts.recoverState') }}
            </button>
            <button v-if="canClearQuotaSnapshot" @click="$emit('clear-quota-snapshot', account); $emit('close')" class="flex w-full items-center gap-2 px-4 py-2 text-sm text-amber-600 hover:bg-gray-100 dark:hover:bg-dark-700">
              <Icon name="refresh" size="sm" />
              {{ t('admin.accounts.clearQuotaSnapshot') }}
            </button>
            <button v-if="canClearQuotaSnapshot" data-testid="menu-quota-window-restart" @click="$emit('quota-window-restart', account); $emit('close')" class="flex w-full items-center gap-2 px-4 py-2 text-sm text-emerald-600 hover:bg-gray-100 dark:hover:bg-dark-700">
              <Icon name="clock" size="sm" />
              {{ t('admin.accounts.quotaWindowRestart.menu') }}
            </button>
            <button v-if="!isReadOnly && hasQuotaLimit" @click="$emit('reset-quota', account); $emit('close')" class="flex w-full items-center gap-2 px-4 py-2 text-sm text-teal-600 hover:bg-gray-100 dark:hover:bg-dark-700">
              <Icon name="refresh" size="sm" />
              {{ t('admin.accounts.resetQuota') }}
            </button>
          </template>
        </div>
      </div>
    </div>
  </Teleport>
</template>

<script setup lang="ts">
import { computed, nextTick, onUnmounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { Icon } from '@/components/icons'
import type { Account } from '@/types'
import { isGroupWritablePlatform, isManageableAccount } from '@/utils/platforms'
import { supportsMarketTier } from '@/utils/market'
import { supportsPlanKindPlatform } from '@/utils/planKind'

const props = defineProps<{ show: boolean; account: Account | null; position: { top: number; left: number } | null }>()
const emit = defineEmits(['close', 'stats', 'reauth', 'refresh-token', 'recover-state', 'clear-quota-snapshot', 'quota-window-restart', 'reset-quota', 'codex-reset', 'set-owner', 'market', 'plan-kind'])
const { t } = useI18n()
// Read-only rows (retired / unknown platforms or unmanageable / disabled-switch Antigravity/Grok):
// no owner, reauth, refresh, or recovery actions.
const isReadOnly = computed(() => !props.account || !isManageableAccount(props.account))
// Sharing settings open for any owned account on an enabled market-supported platform
// (including ineligible accounts so admins can see the exact eligibility reason or revoke).
const canOpenMarket = computed(() => {
  const account = props.account
  if (!account || !account.owner_user_id) return false
  return supportsMarketTier(account.platform) && isGroupWritablePlatform(account.platform)
})
const canEditPlanKind = computed(() => {
  const account = props.account
  return !isReadOnly.value && supportsPlanKindPlatform(account?.platform)
})
const isRateLimited = computed(() => {
  if (props.account?.rate_limit_reset_at && new Date(props.account.rate_limit_reset_at) > new Date()) {
    return true
  }
  const modelLimits = (props.account?.extra as Record<string, unknown> | undefined)?.model_rate_limits as
    | Record<string, { rate_limit_reset_at: string }>
    | undefined
  if (modelLimits) {
    const now = new Date()
    return Object.values(modelLimits).some(info => new Date(info.rate_limit_reset_at) > now)
  }
  return false
})
const isOverloaded = computed(() => props.account?.overload_until && new Date(props.account.overload_until) > new Date())
const isTempUnschedulable = computed(() => props.account?.temp_unschedulable_until && new Date(props.account.temp_unschedulable_until) > new Date())
const hasRecoverableState = computed(() => {
  return props.account?.status === 'error' || Boolean(isRateLimited.value) || Boolean(isOverloaded.value) || Boolean(isTempUnschedulable.value)
})
const canClearQuotaSnapshot = computed(() => {
  const account = props.account
  if (!account) return false
  return (
    account.platform === 'anthropic' && (account.type === 'oauth' || account.type === 'setup-token')
  ) || (
    account.platform === 'openai' && account.type === 'oauth'
  )
})
const hasQuotaLimit = computed(() => {
  return (props.account?.type === 'apikey' || props.account?.type === 'bedrock') && (
    (props.account?.quota_limit ?? 0) > 0 ||
    (props.account?.quota_daily_limit ?? 0) > 0 ||
    (props.account?.quota_weekly_limit ?? 0) > 0
  )
})

const menuEl = ref<HTMLElement | null>(null)
const adjustedTop = ref<number | null>(null)
const menuStyle = computed(() => {
  if (!props.position) return undefined
  return {
    top: `${adjustedTop.value ?? props.position.top}px`,
    left: `${props.position.left}px`
  }
})

const clampToViewport = () => {
  if (!props.show || !props.position || !menuEl.value) {
    adjustedTop.value = null
    return
  }
  const padding = 8
  const height = menuEl.value.getBoundingClientRect().height
  if (height <= 0) {
    adjustedTop.value = props.position.top
    return
  }
  const maxTop = Math.max(padding, window.innerHeight - height - padding)
  adjustedTop.value = Math.max(padding, Math.min(props.position.top, maxTop))
}

const handleKeydown = (event: KeyboardEvent) => {
  if (event.key === 'Escape') emit('close')
}

watch(
  () => props.show,
  (visible) => {
    if (visible) {
      window.addEventListener('keydown', handleKeydown)
      window.addEventListener('resize', clampToViewport)
    } else {
      window.removeEventListener('keydown', handleKeydown)
      window.removeEventListener('resize', clampToViewport)
      adjustedTop.value = null
    }
  },
  { immediate: true }
)

watch(
  () => [props.show, props.position?.top, props.position?.left, props.account?.id] as const,
  async ([visible]) => {
    if (!visible) return
    await nextTick()
    clampToViewport()
  },
  { immediate: true }
)

onUnmounted(() => {
  window.removeEventListener('keydown', handleKeydown)
  window.removeEventListener('resize', clampToViewport)
})
</script>
