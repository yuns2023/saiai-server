<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import AuthFrame from '@/components/AuthFrame.vue'
import CommunityLink from '@/components/CommunityLink.vue'
import InviteHint from '@/components/InviteHint.vue'
import { useAuthStore } from '@/stores/auth'
import { errorMessage, isRejected, unknownOutcomeMessage } from '@/api/client'
import { postLoginTarget, postSignupTarget } from '@/lib/redirect'
import { useAdminContact } from '@/lib/contact'
import { isSocialProvider, outcomeFromExchange, parseOAuthFragment, takeOAuthFragment, type OAuthCallbackResult } from '@/lib/oauth'
import { authApi } from '@/api'

const { t, te } = useI18n()
const needsAdmin = useAdminContact()
const auth = useAuthStore()
const route = useRoute()
const router = useRouter()

type Stage = 'working' | 'twoFactor' | 'invitation' | 'error'

const provider = computed(() => (isSocialProvider(route.params.provider) ? route.params.provider : null))
const providerName = computed(() => (provider.value === 'github' ? 'GitHub' : 'Google'))
const stage = ref<Stage>('working')
const errorText = ref('')
const formError = ref('')
const busy = ref(false)
const code = ref('')
const invite = ref('')
let redirect: string | null = null
let tempToken = ''
let pendingToken = ''

const title = computed(() => {
  if (stage.value === 'twoFactor') return t('auth.twoFactorTitle')
  if (stage.value === 'invitation') return t('auth.oauthInviteTitle')
  if (stage.value === 'error') return t('auth.oauthFailedTitle')
  return t('auth.oauthWorking', { provider: providerName.value })
})
const lead = computed(() => {
  if (stage.value === 'twoFactor') return t('auth.oauthTwoFactorLead')
  if (stage.value === 'invitation') return t('auth.oauthInviteLead', { provider: providerName.value })
  return undefined
})

function describeError(result: Extract<OAuthCallbackResult, { kind: 'error' }>): string {
  const params = { provider: providerName.value }
  if (result.code === 'login_failed' && result.reason && te(`auth.oauthErrors.${result.reason}`)) {
    return t(`auth.oauthErrors.${result.reason}`, params)
  }
  if (te(`auth.oauthErrors.${result.code}`)) return t(`auth.oauthErrors.${result.code}`, params)
  return t('auth.oauthErrors.generic', params)
}

/** `signedUp`: this callback created the account (the invitation step), so it lands like an e-mail sign-up. */
async function go(signedUp = false): Promise<void> {
  const target = signedUp ? postSignupTarget(redirect, auth.isAdmin) : postLoginTarget(redirect, auth.isAdmin)
  if (target.fullPage) window.location.assign(target.path)
  else await router.replace(target.path)
}

onMounted(async () => {
  // main.ts already took the fragment off the address bar; only a one-time code is honoured.
  const fragment = parseOAuthFragment(takeOAuthFragment())
  if (!provider.value) {
    stage.value = 'error'
    errorText.value = t('auth.oauthErrors.generic', { provider: providerName.value })
    return
  }
  if (fragment.kind === 'error') {
    stage.value = 'error'
    errorText.value = describeError(fragment)
    return
  }
  let result: OAuthCallbackResult
  try {
    result = outcomeFromExchange(await authApi.exchangeOAuthHandoff(provider.value, fragment.code))
  } catch (e) {
    const reason = (e as { reason?: string } | undefined)?.reason
    stage.value = 'error'
    errorText.value =
      reason && te(`auth.oauthErrors.${reason}`)
        ? t(`auth.oauthErrors.${reason}`, { provider: providerName.value })
        : errorMessage(e, t('auth.oauthErrors.generic', { provider: providerName.value }))
    return
  }
  switch (result.kind) {
    case 'tokens':
      redirect = result.redirect
      try {
        await auth.adoptTokens(result.accessToken, result.refreshToken, result.expiresIn)
        await go()
      } catch (e) {
        stage.value = 'error'
        errorText.value = errorMessage(e, t('auth.oauthErrors.generic', { provider: providerName.value }))
      }
      return
    case 'twoFactor':
      redirect = result.redirect
      tempToken = result.tempToken
      stage.value = 'twoFactor'
      return
    case 'invitation':
      redirect = result.redirect
      pendingToken = result.pendingToken
      stage.value = 'invitation'
      return
    default:
      stage.value = 'error'
      errorText.value = describeError(result)
  }
})

async function submitCode(): Promise<void> {
  if (busy.value) return
  formError.value = ''
  busy.value = true
  try {
    await auth.login2FA(tempToken, code.value.trim())
    await go()
  } catch (e) {
    if (isRejected(e) && (e as { reason?: string } | undefined)?.reason === 'TOTP_LOGIN_SESSION_INVALID') {
      // The two-step session is gone: this sign-in cannot be finished, start it again.
      stage.value = 'error'
      errorText.value = t('auth.oauthErrors.TOTP_LOGIN_SESSION_INVALID', { provider: providerName.value })
    } else {
      formError.value = isRejected(e) ? errorMessage(e, t('auth.codeFailed')) : unknownOutcomeMessage(e, t('auth.serverFailed'))
    }
  } finally {
    busy.value = false
  }
}

async function submitInvite(): Promise<void> {
  if (busy.value || !provider.value) return
  formError.value = ''
  busy.value = true
  try {
    await auth.completeOAuthRegistration(provider.value, pendingToken, invite.value.trim())
    await go(true)
  } catch (e) {
    const reason = (e as { reason?: string } | undefined)?.reason
    if (!isRejected(e)) {
      // No definite answer (a reason on a 5xx included): the account may exist now; signing in again tells.
      stage.value = 'error'
      errorText.value = t('auth.oauthErrors.registerUnknown', { provider: providerName.value })
    } else if (reason === 'INVITATION_CODE_INVALID' || reason === 'INVITATION_CODE_REQUIRED') {
      // Rejected before the session was used: fix the code and retry.
      formError.value = errorMessage(e, t('auth.registerFailed'))
    } else {
      // Anything else ends the one-time session; the user has to start sign-in again.
      stage.value = 'error'
      errorText.value =
        reason && te(`auth.oauthErrors.${reason}`)
          ? t(`auth.oauthErrors.${reason}`, { provider: providerName.value })
          : errorMessage(e, t('auth.oauthErrors.generic', { provider: providerName.value }))
    }
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <AuthFrame :title="title" :lead="lead">
    <p v-if="stage === 'working'" class="text-sm text-ink-2" role="status">{{ t('auth.oauthWorkingLead') }}</p>

    <form v-else-if="stage === 'twoFactor'" class="space-y-4" novalidate @submit.prevent="submitCode">
      <label class="block">
        <span class="label">{{ t('auth.twoFactorCode') }}</span>
        <input v-model="code" class="field num mt-1 tracking-[0.3em]" inputmode="numeric" autocomplete="one-time-code" maxlength="6" required autofocus />
      </label>
      <p v-if="formError" class="text-sm text-seal" role="alert">{{ formError }}<CommunityLink v-if="needsAdmin(formError)" kind="admin" /></p>
      <button type="submit" class="btn btn-primary h-10 w-full" :disabled="busy || code.trim().length < 6">{{ t('auth.verify') }}</button>
    </form>

    <form v-else-if="stage === 'invitation'" class="space-y-4" novalidate @submit.prevent="submitInvite">
      <div>
        <label class="block">
          <span class="label">{{ t('auth.inviteCode') }}</span>
          <input v-model="invite" class="field mt-1" autocomplete="off" required autofocus />
          <InviteHint />
        </label>
        <CommunityLink kind="register" class="mt-1 block text-xs text-ink-3" />
      </div>
      <p v-if="formError" class="text-sm text-seal" role="alert">{{ formError }}<CommunityLink v-if="needsAdmin(formError)" kind="admin" /></p>
      <button type="submit" class="btn btn-primary h-10 w-full" :disabled="busy || !invite.trim()">
        {{ busy ? t('auth.creating') : t('auth.createAccount') }}
      </button>
      <p class="text-xs text-ink-3">{{ t('auth.oauthInviteExpiry') }}</p>
    </form>

    <p v-else class="text-sm text-seal" role="alert">{{ errorText }}<CommunityLink v-if="needsAdmin(errorText)" kind="admin" /></p>

    <p v-if="stage !== 'working'" class="mt-6 border-t border-rule-soft pt-4 text-sm text-ink-2">
      <RouterLink to="/login">{{ t('auth.backToSignIn') }}</RouterLink>
    </p>
  </AuthFrame>
</template>
