<script setup lang="ts">
import { computed, onUnmounted, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import AuthFrame from '@/components/AuthFrame.vue'
import TurnstileBox from '@/components/TurnstileBox.vue'
import SocialSignIn from '@/components/SocialSignIn.vue'
import CommunityLink from '@/components/CommunityLink.vue'
import InviteHint from '@/components/InviteHint.vue'
import { useAuthStore } from '@/stores/auth'
import { useAppStore } from '@/stores/app'
import { authApi } from '@/api'
import { errorReason, isRejected, writeErrorMessage } from '@/api/client'
import { postSignupTarget } from '@/lib/redirect'
import { useAdminContact } from '@/lib/contact'

const { t } = useI18n()
const needsAdmin = useAdminContact()
const auth = useAuthStore()
const app = useAppStore()
const route = useRoute()
const router = useRouter()

const s = computed(() => app.settings)
const enabled = computed(() => s.value?.registration_enabled !== false)
const needCode = computed(() => !!s.value?.email_verify_enabled)
const needInvite = computed(() => !!s.value?.invitation_code_enabled)
const promoOn = computed(() => !!s.value?.promo_code_enabled)
const suffixes = computed(() => s.value?.registration_email_suffix_whitelist ?? [])
const turnstileKey = computed(() => (s.value?.turnstile_enabled ? s.value.turnstile_site_key : ''))

const email = ref('')
const password = ref('')
const confirm = ref('')
const emailTouched = ref(false)
const passwordTouched = ref(false)
const confirmTouched = ref(false)
const verifyCode = ref('')
const invite = ref(typeof route.query.invite === 'string' ? route.query.invite : '')
const promo = ref(typeof route.query.promo === 'string' ? route.query.promo : '')
const turnstileToken = ref('')
const turnstile = ref<InstanceType<typeof TurnstileBox> | null>(null)
const busy = ref(false)
const sending = ref(false)
const countdown = ref(0)
const error = ref('')
/** A refused invitation code (INVITATION_CODE_*), said under that field; cleared once the field is edited. */
const inviteError = ref('')
/** 已发送到 {email}: the address the code went to, under the code field. */
const notice = ref('')
let tick: number | undefined

const emailFormatOk = computed(() => /^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(email.value.trim().toLowerCase()))
const emailOk = computed(() => {
  const v = email.value.trim().toLowerCase()
  if (!emailFormatOk.value) return false
  return suffixes.value.length === 0 || suffixes.value.some((sfx) => v.endsWith(sfx.toLowerCase()))
})
const emailInvalid = computed(() => emailTouched.value && email.value.trim() !== '' && !emailOk.value)
const emailErrorText = computed(() => {
  if (!emailInvalid.value) return ''
  return emailFormatOk.value ? t('apiErrors.EMAIL_SUFFIX_NOT_ALLOWED') : t('apiErrors.INVALID_EMAIL')
})
const passwordOk = computed(() => password.value.length >= 6)
const passwordInvalid = computed(() => passwordTouched.value && password.value !== '' && !passwordOk.value)
const confirmOk = computed(() => confirm.value === password.value)
const confirmInvalid = computed(
  () =>
    (confirmTouched.value || (confirm.value.length > 0 && confirm.value.length >= password.value.length)) &&
    confirm.value !== '' &&
    !confirmOk.value
)
const ready = computed(
  () =>
    emailOk.value &&
    passwordOk.value &&
    confirmOk.value &&
    (!needCode.value || verifyCode.value.trim()) &&
    (!needInvite.value || invite.value.trim())
)

function startCountdown(seconds: number): void {
  countdown.value = seconds
  window.clearInterval(tick)
  tick = window.setInterval(() => {
    countdown.value -= 1
    if (countdown.value <= 0) window.clearInterval(tick)
  }, 1000)
}
onUnmounted(() => window.clearInterval(tick))

async function sendCode(): Promise<void> {
  if (!emailOk.value || sending.value || countdown.value > 0) return
  if (turnstileKey.value && !turnstileToken.value) {
    error.value = t('auth.turnstileRequired')
    return
  }
  error.value = ''
  // Only this attempt's answer may say where a code went (a failed resend must not keep the old receipt).
  notice.value = ''
  sending.value = true
  // The address as sent: the field may change while the request runs.
  const to = email.value.trim()
  try {
    const res = await authApi.sendVerifyCode(to, turnstileToken.value || undefined)
    notice.value = t('auth.codeSent', { email: to })
    startCountdown(res.countdown || 60)
  } catch (e) {
    // No answer: the mail may have gone out; say to check the inbox before sending again.
    error.value = writeErrorMessage(e, { rejected: t('auth.sendCodeFailed'), unknown: t('auth.mailUnknown') })
  } finally {
    turnstileToken.value = ''
    turnstile.value?.reset()
    sending.value = false
  }
}

async function submit(): Promise<void> {
  emailTouched.value = true
  passwordTouched.value = true
  confirmTouched.value = true
  if (!ready.value || busy.value) return
  // With email verification the backend already checked Turnstile when the code was sent.
  if (turnstileKey.value && !needCode.value && !turnstileToken.value) {
    error.value = t('auth.turnstileRequired')
    return
  }
  error.value = ''
  inviteError.value = ''
  busy.value = true
  // This submit's values: fields edited while it runs belong to the next one.
  const sentInvite = invite.value.trim()
  const redirect = route.query.redirect
  try {
    await auth.register({
      email: email.value.trim(),
      password: password.value,
      verify_code: needCode.value ? verifyCode.value.trim() : undefined,
      invitation_code: sentInvite || undefined,
      promo_code: promoOn.value && promo.value.trim() ? promo.value.trim() : undefined,
      turnstile_token: turnstileToken.value || undefined
    })
    // A new account starts on the new-key form (defaults filled in); an allowed explicit redirect still wins.
    const target = postSignupTarget(redirect, auth.isAdmin)
    if (target.fullPage) window.location.assign(target.path)
    else await router.replace(target.path)
  } catch (e) {
    const text = writeErrorMessage(e, { rejected: t('auth.registerFailed'), unknown: t('auth.registerUnknown') })
    if (needInvite.value && isRejected(e) && errorReason(e).startsWith('INVITATION_CODE_')) {
      // A refused invitation code is said under its field while the field still holds that code; once the user
      // has typed another one, the refusal of the old code is moot and dropped.
      if (invite.value.trim() === sentInvite) inviteError.value = text
    }
    // Any other refusal; or no answer / a server failure: the account may exist now, signing in tells.
    else error.value = text
    turnstileToken.value = ''
    turnstile.value?.reset()
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <AuthFrame :title="t('auth.register')">
    <p v-if="!enabled" class="text-sm text-ink-2">{{ t('auth.registerClosed') }}<CommunityLink kind="admin" /></p>

    <form v-else class="space-y-4" novalidate @submit.prevent="submit">
      <!-- First: it is the gate, so a visitor without one finds out before filling in the rest. -->
      <div v-if="needInvite">
        <label class="block">
          <span class="label">{{ t('auth.inviteCode') }}</span>
          <input
            v-model="invite"
            class="field mt-1"
            autocomplete="off"
            required
            :autofocus="!invite"
            :aria-invalid="inviteError ? 'true' : undefined"
            :aria-describedby="inviteError ? 'register-invite-error' : undefined"
            data-testid="register-invite"
            @input="inviteError = ''"
          />
          <InviteHint />
        </label>
        <p v-if="inviteError" id="register-invite-error" class="mt-1 text-xs text-seal" role="alert" data-testid="register-invite-error">{{ inviteError }}</p>
        <!-- Outside the label: the sentence is not part of the input's accessible name. -->
        <CommunityLink kind="register" class="mt-1 block text-xs text-ink-3" />
      </div>

      <label class="block">
        <span class="label">{{ t('auth.email') }}</span>
        <input
          v-model="email"
          class="field mt-1"
          type="email"
          autocomplete="email"
          inputmode="email"
          :aria-invalid="emailInvalid ? 'true' : undefined"
          :aria-describedby="emailErrorText ? 'register-email-error' : undefined"
          required
          :autofocus="!needInvite || !!invite"
          data-testid="register-email"
          @blur="emailTouched = true"
        />
        <span v-if="emailErrorText" id="register-email-error" class="mt-1 block text-xs text-seal" data-testid="register-email-error">{{ emailErrorText }}</span>
        <span v-else-if="suffixes.length" class="mt-1 block text-xs text-ink-3">{{ t('auth.emailSuffixHint', { list: suffixes.join(' / ') }) }}</span>
      </label>

      <div v-if="needCode">
        <label class="block">
          <span class="label">{{ t('auth.verifyCode') }}</span>
          <span class="mt-1 flex gap-2">
            <input v-model="verifyCode" class="field num" inputmode="numeric" autocomplete="one-time-code" maxlength="8" required data-testid="register-code" />
            <button type="button" class="btn btn-line h-10 shrink-0" :disabled="!emailOk || sending || countdown > 0" @click="sendCode">
              {{ countdown > 0 ? t('auth.resendIn', { s: countdown }) : sending ? t('auth.sending') : t('auth.sendCode') }}
            </button>
          </span>
        </label>
        <p v-if="notice" class="mt-1 text-xs text-ok" role="status" data-testid="register-code-sent">{{ notice }}</p>
      </div>

      <label class="block">
        <span class="label">{{ t('auth.password') }}</span>
        <input
          v-model="password"
          class="field mt-1"
          type="password"
          autocomplete="new-password"
          :aria-invalid="passwordInvalid ? 'true' : undefined"
          required
          @blur="passwordTouched = true"
        />
        <span class="mt-1 block text-xs" :class="passwordInvalid ? 'text-seal' : 'text-ink-3'">{{ t('auth.passwordRule') }}</span>
      </label>

      <label class="block">
        <span class="label">{{ t('auth.confirmPasswordShort') }}</span>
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

      <label v-if="promoOn" class="block">
        <span class="label">{{ t('auth.promoCode') }} <span class="text-ink-3">· {{ t('common.optional') }}</span></span>
        <input v-model="promo" class="field mt-1" autocomplete="off" />
      </label>

      <TurnstileBox v-if="turnstileKey" ref="turnstile" :site-key="turnstileKey" @verify="turnstileToken = $event" @expire="turnstileToken = ''" />
      <p v-if="error" class="text-sm text-seal" role="alert">{{ error }}<CommunityLink v-if="needsAdmin(error)" kind="admin" /></p>
      <button type="submit" class="btn btn-primary h-10 w-full" :disabled="busy || !ready">
        {{ busy ? t('auth.creating') : t('auth.createAccount') }}
      </button>
      <i18n-t keypath="auth.agreeTerms" tag="p" scope="global" class="text-xs text-ink-3">
        <template #terms>
          <RouterLink to="/terms" target="_blank" rel="noopener">{{ t('auth.termsLink') }}</RouterLink>
        </template>
      </i18n-t>
    </form>

    <SocialSignIn v-if="enabled" :redirect="route.query.redirect" register />

    <p class="mt-6 border-t border-rule-soft pt-4 text-sm text-ink-2">
      {{ t('auth.haveAccount') }} <RouterLink :to="{ path: '/login', query: route.query.redirect ? { redirect: route.query.redirect } : {} }">{{ t('auth.signIn') }}</RouterLink>
    </p>
  </AuthFrame>
</template>
