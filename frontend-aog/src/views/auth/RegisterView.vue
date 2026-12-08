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
import { writeErrorMessage } from '@/api/client'
import { postLoginTarget } from '@/lib/redirect'

const { t } = useI18n()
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
const verifyCode = ref('')
const invite = ref(typeof route.query.invite === 'string' ? route.query.invite : '')
const promo = ref(typeof route.query.promo === 'string' ? route.query.promo : '')
const turnstileToken = ref('')
const turnstile = ref<InstanceType<typeof TurnstileBox> | null>(null)
const busy = ref(false)
const sending = ref(false)
const countdown = ref(0)
const error = ref('')
const notice = ref('')
let tick: number | undefined

const emailOk = computed(() => {
  const v = email.value.trim().toLowerCase()
  if (!/^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(v)) return false
  return suffixes.value.length === 0 || suffixes.value.some((sfx) => v.endsWith(sfx.toLowerCase()))
})
const passwordOk = computed(() => password.value.length >= 6)
const confirmOk = computed(() => confirm.value === password.value)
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
  sending.value = true
  try {
    const res = await authApi.sendVerifyCode(email.value.trim(), turnstileToken.value || undefined)
    notice.value = t('auth.codeSent', { email: email.value.trim() })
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
  if (!ready.value || busy.value) return
  // With email verification the backend already checked Turnstile when the code was sent.
  if (turnstileKey.value && !needCode.value && !turnstileToken.value) {
    error.value = t('auth.turnstileRequired')
    return
  }
  error.value = ''
  busy.value = true
  try {
    await auth.register({
      email: email.value.trim(),
      password: password.value,
      verify_code: needCode.value ? verifyCode.value.trim() : undefined,
      invitation_code: invite.value.trim() || undefined,
      promo_code: promoOn.value && promo.value.trim() ? promo.value.trim() : undefined,
      turnstile_token: turnstileToken.value || undefined
    })
    const target = postLoginTarget(route.query.redirect, auth.isAdmin)
    if (target.fullPage) window.location.assign(target.path)
    else await router.replace(target.path)
  } catch (e) {
    // No answer or a server failure: the account may exist now; signing in tells.
    error.value = writeErrorMessage(e, { rejected: t('auth.registerFailed'), unknown: t('auth.registerUnknown') })
    turnstileToken.value = ''
    turnstile.value?.reset()
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <AuthFrame :title="t('auth.register')" :lead="enabled ? t('auth.registerLead') : undefined">
    <p v-if="!enabled" class="text-sm text-ink-2">{{ t('auth.registerClosed') }}</p>

    <form v-else class="space-y-4" novalidate @submit.prevent="submit">
      <label class="block">
        <span class="label">{{ t('auth.email') }}</span>
        <input
          v-model="email"
          class="field mt-1"
          type="email"
          autocomplete="email"
          inputmode="email"
          :aria-invalid="email && !emailOk ? 'true' : undefined"
          required
          autofocus
        />
        <span v-if="suffixes.length" class="mt-1 block text-xs text-ink-3">{{ t('auth.emailSuffixHint', { list: suffixes.join(' / ') }) }}</span>
      </label>

      <label v-if="needCode" class="block">
        <span class="label">{{ t('auth.verifyCode') }}</span>
        <span class="mt-1 flex gap-2">
          <input v-model="verifyCode" class="field num" inputmode="numeric" autocomplete="one-time-code" maxlength="8" required />
          <button type="button" class="btn btn-line h-10 shrink-0" :disabled="!emailOk || sending || countdown > 0" @click="sendCode">
            {{ countdown > 0 ? t('auth.resendIn', { s: countdown }) : sending ? t('auth.sending') : t('auth.sendCode') }}
          </button>
        </span>
      </label>

      <label class="block">
        <span class="label">{{ t('auth.password') }}</span>
        <input
          v-model="password"
          class="field mt-1"
          type="password"
          autocomplete="new-password"
          :aria-invalid="password && !passwordOk ? 'true' : undefined"
          required
        />
        <span class="mt-1 block text-xs text-ink-3">{{ t('auth.passwordRule') }}</span>
      </label>

      <label class="block">
        <span class="label">{{ t('auth.confirmPasswordShort') }}</span>
        <input
          v-model="confirm"
          class="field mt-1"
          type="password"
          autocomplete="new-password"
          :aria-invalid="confirm && !confirmOk ? 'true' : undefined"
          required
        />
        <span v-if="confirm && !confirmOk" class="mt-1 block text-xs text-seal">{{ t('auth.passwordMismatch') }}</span>
      </label>

      <div v-if="needInvite">
        <label class="block">
          <span class="label">{{ t('auth.inviteCode') }}</span>
          <input v-model="invite" class="field mt-1" autocomplete="off" required />
          <InviteHint />
        </label>
        <!-- Outside the label: the sentence is not part of the input's accessible name. -->
        <CommunityLink kind="register" class="mt-1 block text-xs text-ink-3" />
      </div>

      <label v-if="promoOn" class="block">
        <span class="label">{{ t('auth.promoCode') }} <span class="text-ink-3">· {{ t('common.optional') }}</span></span>
        <input v-model="promo" class="field mt-1" autocomplete="off" />
      </label>

      <TurnstileBox v-if="turnstileKey" ref="turnstile" :site-key="turnstileKey" @verify="turnstileToken = $event" @expire="turnstileToken = ''" />
      <p v-if="notice && !error" class="text-sm text-ok" role="status">{{ notice }}</p>
      <p v-if="error" class="text-sm text-seal" role="alert">{{ error }}</p>
      <button type="submit" class="btn btn-primary h-10 w-full" :disabled="busy || !ready">
        {{ busy ? t('auth.creating') : t('auth.createAccount') }}
      </button>
      <i18n-t keypath="auth.agreeTerms" tag="p" scope="global" class="text-xs text-ink-3">
        <template #terms>
          <RouterLink to="/terms" target="_blank" rel="noopener">{{ t('auth.termsLink') }}</RouterLink>
        </template>
      </i18n-t>
    </form>

    <SocialSignIn v-if="enabled" :redirect="route.query.redirect" />

    <p class="mt-6 border-t border-rule-soft pt-4 text-sm text-ink-2">
      {{ t('auth.haveAccount') }} <RouterLink :to="{ path: '/login', query: route.query.redirect ? { redirect: route.query.redirect } : {} }">{{ t('auth.signIn') }}</RouterLink>
    </p>
  </AuthFrame>
</template>
