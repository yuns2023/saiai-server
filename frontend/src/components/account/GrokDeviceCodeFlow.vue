<template>
  <div class="space-y-4" data-testid="grok-device-code-flow">
    <div class="rounded-lg border border-violet-200 bg-violet-50/70 p-4 dark:border-violet-800/50 dark:bg-violet-900/20">
      <p class="text-sm font-medium text-violet-900 dark:text-violet-100">
        {{ t('admin.accounts.grok.deviceFlowTitle') }}
      </p>
      <p class="mt-1 text-xs text-violet-700 dark:text-violet-300">
        {{ t('admin.accounts.grok.deviceFlowDesc') }}
      </p>

      <div class="mt-3">
        <button
          type="button"
          class="btn btn-primary btn-sm"
          data-testid="grok-generate-device-code"
          :disabled="loading"
          @click="emit('generate')"
        >
          {{
            loading && !sessionId
              ? t('admin.accounts.grok.generatingDeviceCode')
              : sessionId
                ? t('admin.accounts.grok.regenerateDeviceCode')
                : t('admin.accounts.grok.generateDeviceCode')
          }}
        </button>
      </div>
    </div>

    <!-- Active Device Code Card -->
    <div
      v-if="sessionId && userCode"
      class="space-y-3 rounded-lg border border-gray-200 bg-white p-4 dark:border-dark-600 dark:bg-dark-800"
      data-testid="grok-device-code-card"
    >
      <div class="flex flex-wrap items-center justify-between gap-2">
        <span class="text-xs font-medium text-gray-500 dark:text-gray-400">
          {{ t('admin.accounts.grok.userCodeLabel') }}
        </span>
        <span
          v-if="remainingText"
          data-testid="grok-device-countdown"
          :class="[
            'text-xs font-medium',
            isExpired
              ? 'text-red-600 dark:text-red-400'
              : 'text-gray-500 dark:text-gray-400'
          ]"
        >
          {{ remainingText }}
        </span>
      </div>

      <div class="flex items-center gap-2">
        <code
          data-testid="grok-user-code"
          class="flex-1 rounded-md border border-gray-200 bg-gray-50 px-3 py-2 text-center font-mono text-lg font-bold tracking-widest text-gray-900 dark:border-dark-600 dark:bg-dark-700 dark:text-white"
        >
          {{ userCode }}
        </code>
        <button
          type="button"
          class="btn btn-secondary btn-sm shrink-0"
          data-testid="grok-copy-user-code"
          @click="copyUserCode"
        >
          {{ copied ? t('common.copied') : t('common.copy') }}
        </button>
      </div>

      <div v-if="verificationLink" class="space-y-1">
        <span class="block text-xs font-medium text-gray-500 dark:text-gray-400">
          {{ t('admin.accounts.grok.verificationLinkLabel') }}
        </span>
        <a
          :href="verificationLink"
          target="_blank"
          rel="noopener noreferrer"
          data-testid="grok-verification-link"
          class="inline-flex items-center gap-1.5 break-all text-sm font-medium text-primary-600 underline hover:text-primary-700 dark:text-primary-400 dark:hover:text-primary-300"
        >
          {{ verificationLink }}
        </a>
      </div>

      <p class="text-xs text-gray-500 dark:text-gray-400">
        {{ t('admin.accounts.grok.completeStepHint') }}
      </p>
    </div>

    <!-- Pending confirmation hint (does NOT clear device code) -->
    <div
      v-if="pendingHint"
      role="status"
      data-testid="grok-pending-hint"
      class="rounded-lg border border-amber-200 bg-amber-50 p-3 text-sm text-amber-800 dark:border-amber-700/50 dark:bg-amber-900/20 dark:text-amber-200"
    >
      {{ pendingHint }}
    </div>

    <!-- Error alert -->
    <div
      v-if="error"
      role="alert"
      data-testid="grok-oauth-error"
      class="rounded-lg border border-red-200 bg-red-50 p-3 text-sm text-red-700 dark:border-red-800 dark:bg-red-900/20 dark:text-red-300"
    >
      {{ error }}
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onUnmounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'

interface Props {
  sessionId: string
  userCode: string
  verificationUri: string
  verificationUriComplete: string
  expiresAt: string
  loading: boolean
  pendingHint: string
  error: string
}

const props = defineProps<Props>()
const emit = defineEmits<{
  generate: []
}>()

const { t } = useI18n()
const copied = ref(false)
const nowMs = ref(Date.now())
let timer: ReturnType<typeof setInterval> | null = null
let copyTimer: ReturnType<typeof setTimeout> | null = null

const verificationLink = computed(
  () => props.verificationUriComplete || props.verificationUri || ''
)

const remainingSeconds = computed(() => {
  if (!props.expiresAt) return null
  const target = Date.parse(props.expiresAt)
  if (!Number.isFinite(target)) return null
  return Math.max(0, Math.floor((target - nowMs.value) / 1000))
})

const isExpired = computed(() => remainingSeconds.value !== null && remainingSeconds.value <= 0)

const remainingText = computed(() => {
  if (remainingSeconds.value === null) return ''
  if (remainingSeconds.value <= 0) {
    return t('admin.accounts.grok.deviceCodeExpiredShort')
  }
  const mins = Math.floor(remainingSeconds.value / 60)
  const secs = remainingSeconds.value % 60
  const formatted = `${mins}:${String(secs).padStart(2, '0')}`
  return t('admin.accounts.grok.expiresInCountdown', { time: formatted })
})

function startCountdown() {
  stopCountdown()
  if (!props.expiresAt) return
  nowMs.value = Date.now()
  timer = setInterval(() => {
    nowMs.value = Date.now()
  }, 1000)
}

function stopCountdown() {
  if (timer) {
    clearInterval(timer)
    timer = null
  }
}

watch(
  () => [props.sessionId, props.expiresAt],
  () => {
    if (props.sessionId && props.expiresAt) {
      startCountdown()
    } else {
      stopCountdown()
    }
  },
  { immediate: true }
)

async function copyUserCode() {
  if (!props.userCode) return
  try {
    await navigator.clipboard?.writeText(props.userCode)
    copied.value = true
    if (copyTimer) clearTimeout(copyTimer)
    copyTimer = setTimeout(() => {
      copied.value = false
    }, 2000)
  } catch {
    copied.value = false
  }
}

onUnmounted(() => {
  stopCountdown()
  if (copyTimer) clearTimeout(copyTimer)
})
</script>
