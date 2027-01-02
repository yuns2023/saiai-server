<script setup lang="ts">
import { computed, ref } from 'vue'
import { useRoute } from 'vue-router'
import { useI18n } from 'vue-i18n'
import AuthFrame from '@/components/AuthFrame.vue'
import CommunityLink from '@/components/CommunityLink.vue'
import { authApi } from '@/api'
import { errorReason, isRejected, writeErrorMessage } from '@/api/client'
import { useAdminContact } from '@/lib/contact'

const { t } = useI18n()
const needsAdmin = useAdminContact()
const route = useRoute()
const email = computed(() => (typeof route.query.email === 'string' ? route.query.email : ''))
const token = computed(() => (typeof route.query.token === 'string' ? route.query.token : ''))
const password = ref('')
const confirm = ref('')
const pwTouched = ref(false)
const confirmTouched = ref(false)
const busy = ref(false)
const done = ref(false)
const error = ref('')
const tokenInvalid = ref(false)
const valid = computed(() => password.value.length >= 6 && password.value === confirm.value)
const pwInvalid = computed(() => pwTouched.value && password.value.length < 6)
const confirmInvalid = computed(
  () => (confirmTouched.value || (confirm.value.length > 0 && confirm.value.length >= password.value.length)) && confirm.value !== password.value
)

async function submit(): Promise<void> {
  pwTouched.value = true
  confirmTouched.value = true
  if (!valid.value || busy.value) return
  error.value = ''
  tokenInvalid.value = false
  busy.value = true
  try {
    await authApi.resetPassword(email.value, token.value, password.value)
    done.value = true
  } catch (e) {
    if (isRejected(e) && errorReason(e) === 'INVALID_RESET_TOKEN') tokenInvalid.value = true
    // The link is single-use: after an unanswered reset the new password may already be set.
    error.value = writeErrorMessage(e, { rejected: t('auth.resetFailed'), unknown: t('auth.resetUnknown') })
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <AuthFrame :title="t('auth.resetTitle')" :lead="email && token && !done ? t('auth.resetLead', { email }) : undefined">
    <div v-if="!email || !token" class="space-y-4">
      <p class="text-sm text-ink-2">{{ t('auth.resetLinkInvalid') }}</p>
      <RouterLink to="/forgot-password" class="btn btn-line h-10 w-full no-underline" data-testid="reset-resend">{{ t('auth.requestResetAgain') }}</RouterLink>
    </div>
    <div v-else-if="done" class="space-y-4" role="status">
      <p class="text-sm">{{ t('auth.resetDone') }}</p>
      <RouterLink to="/login" class="btn btn-primary h-10 w-full no-underline">{{ t('auth.signIn') }}</RouterLink>
    </div>
    <form v-else class="space-y-4" novalidate @submit.prevent="submit">
      <label class="block">
        <span class="label">{{ t('auth.newPassword') }}</span>
        <input
          v-model="password"
          class="field mt-1"
          type="password"
          autocomplete="new-password"
          :aria-invalid="pwInvalid ? 'true' : undefined"
          required
          autofocus
          @blur="pwTouched = true"
        />
        <span class="mt-1 block text-xs" :class="pwInvalid ? 'text-seal' : 'text-ink-3'">{{ t('auth.passwordRule') }}</span>
      </label>
      <label class="block">
        <span class="label">{{ t('auth.confirmPassword') }}</span>
        <input
          v-model="confirm"
          class="field mt-1"
          type="password"
          autocomplete="new-password"
          :aria-invalid="confirmInvalid ? 'true' : undefined"
          required
          @blur="confirmTouched = true"
        />
        <span v-if="confirmInvalid" class="mt-1 block text-xs text-seal">{{ t('auth.passwordMismatch') }}</span>
      </label>
      <div v-if="error" class="space-y-1.5">
        <p class="text-sm text-seal" role="alert">{{ error }}<CommunityLink v-if="needsAdmin(error)" kind="admin" /></p>
        <p v-if="tokenInvalid" class="text-sm">
          <RouterLink to="/forgot-password" data-testid="reset-resend">{{ t('auth.requestResetAgain') }}</RouterLink>
        </p>
      </div>
      <button type="submit" class="btn btn-primary h-10 w-full" :disabled="busy || !valid">
        {{ busy ? t('auth.settingPassword') : t('auth.setPassword') }}
      </button>
    </form>
    <p v-if="!done" class="mt-6 border-t border-rule-soft pt-4 text-sm">
      <RouterLink to="/login" data-testid="reset-back-login">{{ t('auth.backToSignIn') }}</RouterLink>
    </p>
  </AuthFrame>
</template>
