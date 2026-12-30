<template>
  <BaseDialog
    :show="show"
    :title="t('admin.accounts.reAuthorizeAccount')"
    width="normal"
    @close="handleClose"
  >
    <div v-if="account" class="space-y-4">
      <!-- Account Info -->
      <div
        class="rounded-lg border border-gray-200 bg-gray-50 p-4 dark:border-dark-600 dark:bg-dark-700"
      >
        <div class="flex items-center gap-3">
          <div
            :class="[
              'flex h-10 w-10 items-center justify-center rounded-lg bg-linear-to-br',
              isOpenAI
                ? 'from-green-500 to-green-600'
                : isAntigravity
                  ? 'from-indigo-500 to-indigo-600'
                  : isGrok
                    ? 'from-violet-500 to-violet-600'
                    : 'from-orange-500 to-orange-600'
            ]"
          >
            <Icon name="sparkles" size="md" class="text-white" />
          </div>
          <div>
            <span class="block font-semibold text-gray-900 dark:text-white">{{
              account.name
            }}</span>
            <span class="text-sm text-gray-500 dark:text-gray-400">
              {{
                isOpenAI
                  ? t('admin.accounts.openaiAccount')
                  : isAntigravity
                    ? t('admin.accounts.antigravity.accountLabel')
                    : isGrok
                      ? t('admin.accounts.grok.accountLabel')
                      : t('admin.accounts.claudeCodeAccount')
              }}
            </span>
          </div>
        </div>
      </div>

      <!-- Add Method Selection (Claude only) -->
      <fieldset v-if="isAnthropic" class="border-0 p-0">
        <legend class="input-label">{{ t('admin.accounts.oauth.authMethod') }}</legend>
        <div class="mt-2 flex gap-4">
          <label class="flex cursor-pointer items-center">
            <input
              v-model="addMethod"
              type="radio"
              value="oauth"
              class="mr-2 text-primary-600 focus:ring-primary-500"
            />
            <span class="text-sm text-gray-700 dark:text-gray-300">{{
              t('admin.accounts.types.oauth')
            }}</span>
          </label>
          <label class="flex cursor-pointer items-center">
            <input
              v-model="addMethod"
              type="radio"
              value="setup-token"
              class="mr-2 text-primary-600 focus:ring-primary-500"
            />
            <span class="text-sm text-gray-700 dark:text-gray-300">{{
              t('admin.accounts.setupTokenLongLived')
            }}</span>
          </label>
        </div>
      </fieldset>

      <GrokDeviceCodeFlow
        v-if="isGrokEligible"
        :session-id="grokOAuth.sessionId.value"
        :user-code="grokOAuth.userCode.value"
        :verification-uri="grokOAuth.verificationUri.value"
        :verification-uri-complete="grokOAuth.verificationUriComplete.value"
        :expires-at="grokOAuth.expiresAt.value"
        :loading="grokOAuth.loading.value"
        :pending-hint="grokOAuth.pendingHint.value"
        :error="grokOAuth.error.value"
        @generate="handleGenerateUrl"
      />

      <OAuthAuthorizationFlow
        v-else-if="oauthFlowPlatform"
        ref="oauthFlowRef"
        :add-method="isAnthropic ? addMethod : 'oauth'"
        :auth-url="currentAuthUrl"
        :session-id="currentSessionId"
        :loading="currentLoading"
        :error="currentError"
        :show-help="isAnthropic"
        :show-proxy-warning="isAnthropic"
        :show-cookie-option="isAnthropic"
        :allow-multiple="false"
        :method-label="t('admin.accounts.inputMethod')"
        :platform="oauthFlowPlatform"
        :show-setup-token-option="isAnthropic && addMethod === 'setup-token'"
        @generate-url="handleGenerateUrl"
        @cookie-auth="handleCookieAuth"
        @import-claude-setup-token="handleImportClaudeSetupToken"
      />

    </div>

    <template #footer>
      <div v-if="account" class="flex justify-between gap-3">
        <button type="button" class="btn btn-secondary" @click="handleClose">
          {{ t('common.cancel') }}
        </button>
        <button
          v-if="isManualInputMethod"
          type="button"
          :disabled="!canExchangeCode"
          :data-testid="isGrok ? 'grok-reauth-submit' : undefined"
          class="btn btn-primary"
          @click="handleExchangeCode"
        >
          <svg
            v-if="currentLoading"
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
          {{
            currentLoading
              ? t('admin.accounts.oauth.verifying')
              : t('admin.accounts.oauth.completeAuth')
          }}
        </button>
      </div>
    </template>
  </BaseDialog>
</template>

<script setup lang="ts">
import { ref, computed, onUnmounted, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useAppStore } from '@/stores/app'
import { adminAPI } from '@/api/admin'
import { localizeAntigravityWarnings } from '@/api/admin/antigravity'
import {
  useAccountOAuth,
  type AddMethod,
  type AuthInputMethod
} from '@/composables/useAccountOAuth'
import { useOpenAIOAuth } from '@/composables/useOpenAIOAuth'
import {
  resolveAntigravityExchangeParams,
  useAntigravityOAuth,
  type AntigravityCallbackParseResult
} from '@/composables/useAntigravityOAuth'
import { useGrokOAuth } from '@/composables/useGrokOAuth'
import { buildClaudeSetupTokenCredentials } from '@/utils/claudeSetupToken'
import { invalidateAccountUsage } from '@/utils/accountUsageCache'
import type { Account, AccountWritablePlatform } from '@/types'
import {
  antigravityPlatformEnabled,
  grokPlatformEnabled,
  isAntigravityAccountManageable,
  isGrokAccountManageable
} from '@/utils/platforms'
import BaseDialog from '@/components/common/BaseDialog.vue'
import Icon from '@/components/icons/Icon.vue'
import OAuthAuthorizationFlow from '@/components/account/OAuthAuthorizationFlow.vue'
import GrokDeviceCodeFlow from '@/components/account/GrokDeviceCodeFlow.vue'

// Type for exposed OAuthAuthorizationFlow component
// Note: defineExpose automatically unwraps refs, so we use the unwrapped types
interface OAuthFlowExposed {
  authCode: string
  oauthState: string
  antigravityCallback?: AntigravityCallbackParseResult
  sessionKey: string
  setupToken?: string
  inputMethod: AuthInputMethod
  reset: () => void
}

interface Props {
  show: boolean
  account: Account | null
}

const props = defineProps<Props>()
const emit = defineEmits<{
  close: []
  reauthorized: [account: Account]
  'reauthorized-reload': [accountId: number]
}>()

const appStore = useAppStore()
const { t } = useI18n()

// OAuth composables
const claudeOAuth = useAccountOAuth()
const openaiOAuth = useOpenAIOAuth()
const antigravityOAuth = useAntigravityOAuth()
const grokOAuth = useGrokOAuth()

// Refs
const oauthFlowRef = ref<OAuthFlowExposed | null>(null)

// State
const addMethod = ref<AddMethod>('oauth')
let modalGen = 0

// Computed - positive platform dispatch
const isOpenAI = computed(() => props.account?.platform === 'openai')
const isAnthropic = computed(() => props.account?.platform === 'anthropic')
const isAntigravity = computed(() => props.account?.platform === 'antigravity')
const isAntigravityEligible = computed(() => isAntigravityAccountManageable(props.account))
const isGrok = computed(() => props.account?.platform === 'grok')
const isGrokEligible = computed(() => isGrokAccountManageable(props.account))
const oauthFlowPlatform = computed<AccountWritablePlatform | null>(() => {
  if (isOpenAI.value) return 'openai'
  if (isAnthropic.value) return 'anthropic'
  if (isAntigravityEligible.value) return 'antigravity'
  return null
})

// Computed - current OAuth state based on platform
const currentAuthUrl = computed(() => {
  if (isOpenAI.value) return openaiOAuth.authUrl.value
  if (isAnthropic.value) return claudeOAuth.authUrl.value
  if (isAntigravity.value) return antigravityOAuth.authUrl.value
  return ''
})
const currentSessionId = computed(() => {
  if (isOpenAI.value) return openaiOAuth.sessionId.value
  if (isAnthropic.value) return claudeOAuth.sessionId.value
  if (isAntigravity.value) return antigravityOAuth.sessionId.value
  if (isGrok.value) return grokOAuth.sessionId.value
  return ''
})
const currentLoading = computed(() => {
  if (isOpenAI.value) return openaiOAuth.loading.value
  if (isAnthropic.value) return claudeOAuth.loading.value
  if (isAntigravity.value) return antigravityOAuth.loading.value
  if (isGrok.value) return grokOAuth.loading.value
  return false
})
const currentError = computed(() => {
  if (isOpenAI.value) return openaiOAuth.error.value
  if (isAnthropic.value) return claudeOAuth.error.value
  if (isAntigravity.value) return antigravityOAuth.error.value
  if (isGrok.value) return grokOAuth.error.value
  return ''
})

// Computed
const isManualInputMethod = computed(() => {
  if (isOpenAI.value || isAntigravity.value || isGrok.value) return true
  if (isAnthropic.value) return oauthFlowRef.value?.inputMethod === 'manual'
  return false
})

const canExchangeCode = computed(() => {
  const sessionId = currentSessionId.value
  const loading = currentLoading.value
  if (!sessionId || loading) return false
  if (isAntigravity.value) {
    if (!isAntigravityEligible.value) return false
    return (
      resolveAntigravityExchangeParams(
        oauthFlowRef.value?.antigravityCallback,
        antigravityOAuth.oauthState.value
      ) !== null
    )
  }
  if (isGrok.value) {
    return isGrokEligible.value
  }
  const authCode = oauthFlowRef.value?.authCode || ''
  return Boolean(authCode.trim()) && (isOpenAI.value || isAnthropic.value)
})

// Methods
const resetState = () => {
  modalGen += 1
  addMethod.value = 'oauth'
  claudeOAuth.resetState()
  openaiOAuth.resetState()
  antigravityOAuth.resetState()
  grokOAuth.resetState()
  oauthFlowRef.value?.reset()
}

// Watchers
watch(
  [() => props.show, () => props.account?.id],
  ([newVal]) => {
    resetState()
    if (newVal && props.account) {
      if (
        isAnthropic.value &&
        (props.account.type === 'oauth' || props.account.type === 'setup-token')
      ) {
        addMethod.value = props.account.type as AddMethod
      }
    }
  }
)

watch(antigravityPlatformEnabled, (enabled) => {
  if (!enabled && props.show && isAntigravity.value) {
    resetState()
    emit('close')
  }
})

watch(grokPlatformEnabled, (enabled) => {
  if (!enabled && props.show && isGrok.value) {
    resetState()
    emit('close')
  }
})

onUnmounted(() => {
  resetState()
})

const handleClose = () => {
  emit('close')
}

const handleGenerateUrl = async () => {
  if (!props.account) return
  if (isOpenAI.value) {
    await openaiOAuth.generateAuthUrl(props.account.proxy_id)
  } else if (isAnthropic.value) {
    await claudeOAuth.generateAuthUrl(addMethod.value, props.account.proxy_id)
  } else if (isAntigravityEligible.value) {
    await antigravityOAuth.generateAuthUrl(props.account.proxy_id)
  } else if (isGrokEligible.value) {
    await grokOAuth.startDeviceCode(props.account.proxy_id)
  }
}

const handleExchangeCode = async () => {
  if (!props.account) return

  if (isAntigravity.value) {
    if (!isAntigravityEligible.value) return
    const exchangeParams = resolveAntigravityExchangeParams(
      oauthFlowRef.value?.antigravityCallback,
      antigravityOAuth.oauthState.value
    )
    const sessionId = antigravityOAuth.sessionId.value
    if (!sessionId || !exchangeParams) return

    const capturedGen = modalGen
    const accountId = props.account.id
    const proxyId = props.account.proxy_id
    const result = await antigravityOAuth.reauthAccount(accountId, {
      session_id: sessionId,
      code: exchangeParams.code,
      state: exchangeParams.state,
      proxy_id: proxyId
    })
    if (!result) return

    const isStillActive = () =>
      capturedGen === modalGen && props.show && props.account?.id === accountId

    if (result.status === 'ok') {
      invalidateAccountUsage(accountId)
      appStore.showSuccess(t('admin.accounts.reAuthorizedSuccess'))
      const warnings = localizeAntigravityWarnings(result.data.warnings)
      if (warnings.length > 0) {
        appStore.showWarning(warnings.join(' '))
      }
      // Delegate guarded getById reconciliation to parent (owns patchGen/listGen).
      emit('reauthorized-reload', accountId)
      if (isStillActive()) {
        handleClose()
      }
      return
    }

    if (!result.definiteRejection) {
      invalidateAccountUsage(accountId)
      emit('reauthorized-reload', accountId)
    }
    if (isStillActive()) {
      appStore.showError(result.message)
    }
    return
  }

  if (isGrok.value) {
    if (!isGrokEligible.value) return
    const sessionId = grokOAuth.sessionId.value
    if (!sessionId) return

    const capturedGen = modalGen
    const accountId = props.account.id
    const proxyId = props.account.proxy_id
    const result = await grokOAuth.reauthAccount(accountId, {
      session_id: sessionId,
      proxy_id: proxyId
    })
    if (!result) return

    const isStillActive = () =>
      capturedGen === modalGen && props.show && props.account?.id === accountId

    if (result.status === 'ok') {
      appStore.showSuccess(t('admin.accounts.reAuthorizedSuccess'))
      emit('reauthorized-reload', accountId)
      if (isStillActive()) {
        handleClose()
      }
      return
    }
    if (result.status === 'pending') {
      if (isStillActive()) {
        appStore.showInfo(result.message)
      }
      return
    }
    if (!result.definiteRejection) {
      emit('reauthorized-reload', accountId)
    }
    if (isStillActive()) {
      appStore.showError(result.message)
    }
    return
  }

  const authCode = oauthFlowRef.value?.authCode || ''
  if (!authCode.trim()) return

  const capturedGen = modalGen
  const targetAccountId = props.account.id
  const targetPlatform = props.account.platform
  const targetProxyId = props.account.proxy_id
  const targetMethod = addMethod.value
  const isSameTarget = () =>
    capturedGen === modalGen &&
    props.show &&
    props.account?.id === targetAccountId &&
    props.account?.platform === targetPlatform

  if (targetPlatform === 'openai') {
    // OpenAI OAuth flow
    const oauthClient = openaiOAuth
    const sessionId = oauthClient.sessionId.value
    if (!sessionId) return
    const stateToUse = (oauthFlowRef.value?.oauthState || oauthClient.oauthState.value || '').trim()
    if (!stateToUse) {
      oauthClient.error.value = t('admin.accounts.oauth.authFailed')
      appStore.showError(oauthClient.error.value)
      return
    }

    const tokenInfo = await oauthClient.exchangeAuthCode(
      authCode.trim(),
      sessionId,
      stateToUse,
      targetProxyId
    )
    if (!tokenInfo || !isSameTarget()) return

    // Build credentials and extra info
    const credentials = oauthClient.buildCredentials(tokenInfo)
    const extra = oauthClient.buildExtraInfo(tokenInfo)

    try {
      // Update account with new credentials using captured targetAccountId
      await adminAPI.accounts.update(targetAccountId, {
        type: 'oauth', // OpenAI OAuth is always 'oauth' type
        credentials,
        extra,
        reauthorize: true
      })

      // Clear error status after successful re-authorization
      const updatedAccount = await adminAPI.accounts.clearError(targetAccountId)

      appStore.showSuccess(t('admin.accounts.reAuthorizedSuccess'))
      emit('reauthorized', updatedAccount)
      if (isSameTarget()) {
        handleClose()
      }
    } catch (error: any) {
      if (isSameTarget()) {
        oauthClient.error.value = error.response?.data?.detail || t('admin.accounts.oauth.authFailed')
        appStore.showError(oauthClient.error.value)
      }
    }
  } else if (targetPlatform === 'anthropic') {
    // Claude OAuth flow
    const sessionId = claudeOAuth.sessionId.value
    if (!sessionId) return

    claudeOAuth.loading.value = true
    claudeOAuth.error.value = ''

    try {
      const proxyConfig = targetProxyId ? { proxy_id: targetProxyId } : {}
      const endpoint =
        targetMethod === 'oauth'
          ? '/admin/accounts/exchange-code'
          : '/admin/accounts/exchange-setup-token-code'

      const tokenInfo = await adminAPI.accounts.exchangeCode(endpoint, {
        session_id: sessionId,
        code: authCode.trim(),
        ...proxyConfig
      })
      if (!isSameTarget()) return

      const extra = claudeOAuth.buildExtraInfo(tokenInfo)

      // Update account with new credentials and type using captured targetAccountId
      await adminAPI.accounts.update(targetAccountId, {
        type: targetMethod, // Update type based on selected method
        credentials: tokenInfo,
        extra,
        reauthorize: true
      })

      // Clear error status after successful re-authorization
      const updatedAccount = await adminAPI.accounts.clearError(targetAccountId)

      appStore.showSuccess(t('admin.accounts.reAuthorizedSuccess'))
      emit('reauthorized', updatedAccount)
      if (isSameTarget()) {
        handleClose()
      }
    } catch (error: any) {
      if (isSameTarget()) {
        claudeOAuth.error.value = error.response?.data?.detail || t('admin.accounts.oauth.authFailed')
        appStore.showError(claudeOAuth.error.value)
      }
    } finally {
      if (capturedGen === modalGen) {
        claudeOAuth.loading.value = false
      }
    }
  }
}

const handleImportClaudeSetupToken = async (raw: string) => {
  if (!props.account || !isAnthropic.value) return

  const capturedGen = modalGen
  const targetAccountId = props.account.id
  const targetPlatform = props.account.platform
  const isSameTarget = () =>
    capturedGen === modalGen &&
    props.show &&
    props.account?.id === targetAccountId &&
    props.account?.platform === targetPlatform

  claudeOAuth.loading.value = true
  claudeOAuth.error.value = ''

  try {
    const credentials = buildClaudeSetupTokenCredentials(raw)

    await adminAPI.accounts.update(targetAccountId, {
      type: 'setup-token',
      credentials,
      reauthorize: true
    })

    const updatedAccount = await adminAPI.accounts.clearError(targetAccountId)

    appStore.showSuccess(t('admin.accounts.reAuthorizedSuccess'))
    emit('reauthorized', updatedAccount)
    if (isSameTarget()) {
      handleClose()
    }
  } catch (error: any) {
    if (isSameTarget()) {
      claudeOAuth.error.value =
        error?.message === 'Setup Token is required'
          ? t('admin.accounts.oauth.setupTokenDirectRequired')
          : error?.message || error.response?.data?.detail || t('admin.accounts.oauth.authFailed')
      appStore.showError(claudeOAuth.error.value)
    }
  } finally {
    if (capturedGen === modalGen) {
      claudeOAuth.loading.value = false
    }
  }
}

const handleCookieAuth = async (sessionKey: string) => {
  if (!props.account || !isAnthropic.value) return

  const capturedGen = modalGen
  const targetAccountId = props.account.id
  const targetPlatform = props.account.platform
  const targetProxyId = props.account.proxy_id
  const targetMethod = addMethod.value
  const isSameTarget = () =>
    capturedGen === modalGen &&
    props.show &&
    props.account?.id === targetAccountId &&
    props.account?.platform === targetPlatform

  claudeOAuth.loading.value = true
  claudeOAuth.error.value = ''

  try {
    const proxyConfig = targetProxyId ? { proxy_id: targetProxyId } : {}
    const endpoint =
      targetMethod === 'oauth'
        ? '/admin/accounts/cookie-auth'
        : '/admin/accounts/setup-token-cookie-auth'

    const tokenInfo = await adminAPI.accounts.exchangeCode(endpoint, {
      session_id: '',
      code: sessionKey.trim(),
      ...proxyConfig
    })
    if (!isSameTarget()) return

    const extra = claudeOAuth.buildExtraInfo(tokenInfo)

    // Update account with new credentials and type using captured targetAccountId
    await adminAPI.accounts.update(targetAccountId, {
      type: targetMethod, // Update type based on selected method
      credentials: tokenInfo,
      extra,
      reauthorize: true
    })

    // Clear error status after successful re-authorization
    const updatedAccount = await adminAPI.accounts.clearError(targetAccountId)

    appStore.showSuccess(t('admin.accounts.reAuthorizedSuccess'))
    emit('reauthorized', updatedAccount)
    if (isSameTarget()) {
      handleClose()
    }
  } catch (error: any) {
    if (isSameTarget()) {
      claudeOAuth.error.value =
        error.response?.data?.detail || t('admin.accounts.oauth.cookieAuthFailed')
    }
  } finally {
    if (capturedGen === modalGen) {
      claudeOAuth.loading.value = false
    }
  }
}
</script>
