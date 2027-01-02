<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { userApi } from '@/api'
import { errorReason, isRejected, writeErrorMessage } from '@/api/client'
import { codePointLength, USERNAME_MAX } from '@/lib/textLength'
import { intlLocale } from '@/i18n'
import { dateOnly } from '@/lib/format'
import { useAppStore } from '@/stores/app'
import { useAuthStore } from '@/stores/auth'
import AccountTwoFactor from '@/components/AccountTwoFactor.vue'

const { t } = useI18n()
const app = useAppStore()
const auth = useAuthStore()

const username = ref(auth.user?.username ?? '')
watch(
  () => auth.user?.username,
  (v) => (username.value = v ?? '')
)
const savingName = ref(false)
const nameChanged = computed(() => username.value.trim() !== (auth.user?.username ?? ''))
/** Counted like the server (characters); the native maxlength would count UTF-16 units. */
const nameTooLong = computed(() => codePointLength(username.value.trim()) > USERNAME_MAX)
/** A refusal of the last save, said under the field (cleared when the name is edited). */
const nameServerError = ref('')
watch(username, () => (nameServerError.value = ''))
const nameError = computed(() => (nameTooLong.value ? t('account.usernameTooLong', { max: USERNAME_MAX }) : nameServerError.value))

async function saveName(): Promise<void> {
  if (!nameChanged.value || nameTooLong.value || savingName.value) return
  savingName.value = true
  nameServerError.value = ''
  try {
    try {
      await userApi.updateProfile(username.value.trim())
    } catch (e) {
      if (isRejected(e) && errorReason(e) === 'USERNAME_TOO_LONG') {
        nameServerError.value = t('account.usernameTooLong', { max: USERNAME_MAX })
        return
      }
      app.notify('error', writeErrorMessage(e, { rejected: t('common.saveFailed'), unknown: t('account.saveUnknown') }))
      // An unanswered save may have been applied: read the profile again (quietly).
      if (!isRejected(e)) await auth.refreshUser().catch(() => undefined)
      return
    }
    // Saved. A failed re-read afterwards is said separately; it never turns the save into a failure.
    app.notify('ok', t('common.saved'))
    try {
      await auth.refreshUser()
    } catch {
      app.notify('error', t('account.refreshFailed'))
    }
  } finally {
    savingName.value = false
  }
}

const oldPw = ref('')
const newPw = ref('')
const confirmPw = ref('')
const newPwTouched = ref(false)
const savingPw = ref(false)
const pwError = ref('')
watch([oldPw, newPw, confirmPw], () => {
  pwError.value = ''
})
const newPwInvalid = computed(() => newPwTouched.value && newPw.value.length > 0 && newPw.value.length < 6)
const pwValid = computed(() => oldPw.value && newPw.value.length >= 6 && newPw.value === confirmPw.value)

async function changePassword(): Promise<void> {
  newPwTouched.value = true
  if (!pwValid.value || savingPw.value) return
  pwError.value = ''
  savingPw.value = true
  try {
    await userApi.changePassword(oldPw.value, newPw.value)
    oldPw.value = newPw.value = confirmPw.value = ''
    newPwTouched.value = false
    app.notify('ok', t('account.passwordChanged'))
  } catch (e) {
    pwError.value = writeErrorMessage(e, { rejected: t('account.passwordFailed'), unknown: t('account.passwordUnknown') })
  } finally {
    savingPw.value = false
  }
}
</script>

<template>
  <section aria-labelledby="account-title" class="max-w-2xl">
    <h1 id="account-title" class="text-lg font-semibold tracking-tight">{{ t('account.title') }}</h1>

    <dl class="rule-double mt-5 grid grid-cols-[8rem_1fr] gap-y-2 pb-5 text-sm">
      <dt class="label self-center">{{ t('account.email') }}</dt>
      <dd>{{ auth.user?.email }}</dd>
      <template v-if="auth.isAdmin">
        <dt class="label self-center" data-testid="account-role-label">{{ t('account.role') }}</dt>
        <dd data-testid="account-role-value">{{ t('account.roleAdmin') }}</dd>
      </template>
      <dt class="label self-center">{{ t('account.concurrency') }}</dt>
      <dd class="num">{{ auth.user?.concurrency ?? '—' }}</dd>
      <dt class="label self-center">{{ t('account.since') }}</dt>
      <dd class="num">{{ dateOnly(auth.user?.created_at, intlLocale()) }}</dd>
    </dl>

    <section class="mt-8" aria-labelledby="profile-title">
      <h2 id="profile-title" class="text-md font-semibold">{{ t('account.profile') }}</h2>
      <form class="mt-3 flex max-w-md items-end gap-2" novalidate @submit.prevent="saveName">
        <label class="block flex-1">
          <span class="label">{{ t('account.username') }}</span>
          <input
            v-model="username"
            class="field mt-1"
            autocomplete="nickname"
            :aria-invalid="nameError ? 'true' : undefined"
            :aria-describedby="nameError ? 'account-name-error' : undefined"
            data-testid="account-username"
          />
        </label>
        <button type="submit" class="btn btn-line h-10" :disabled="!nameChanged || nameTooLong || savingName">{{ t('common.save') }}</button>
      </form>
      <p v-if="nameError" id="account-name-error" class="mt-1 text-xs text-seal" role="alert" data-testid="account-username-error">{{ nameError }}</p>
    </section>

    <section class="mt-10" aria-labelledby="pw-title">
      <h2 id="pw-title" class="text-md font-semibold">{{ t('account.changePassword') }}</h2>
      <form class="mt-3 max-w-md space-y-4" novalidate @submit.prevent="changePassword">
        <label class="block">
          <span class="label">{{ t('account.currentPassword') }}</span>
          <input v-model="oldPw" class="field mt-1" type="password" autocomplete="current-password" />
        </label>
        <label class="block">
          <span class="label">{{ t('auth.newPassword') }}</span>
          <input
            v-model="newPw"
            class="field mt-1"
            type="password"
            autocomplete="new-password"
            :aria-invalid="newPwInvalid ? 'true' : undefined"
            @blur="newPwTouched = true"
          />
          <span class="mt-1 block text-xs" :class="newPwInvalid ? 'text-seal' : 'text-ink-3'" data-testid="account-newpw-hint">{{ t('auth.passwordRule') }}</span>
        </label>
        <label class="block">
          <span class="label">{{ t('auth.confirmPassword') }}</span>
          <input
            v-model="confirmPw"
            class="field mt-1"
            type="password"
            autocomplete="new-password"
            :aria-invalid="confirmPw && confirmPw !== newPw ? 'true' : undefined"
          />
          <span v-if="confirmPw && confirmPw !== newPw" class="mt-1 block text-xs text-seal">{{ t('auth.passwordMismatch') }}</span>
        </label>
        <p v-if="pwError" class="text-sm text-seal" role="alert">{{ pwError }}</p>
        <button type="submit" class="btn btn-primary" :disabled="!pwValid || savingPw">{{ t('account.updatePassword') }}</button>
      </form>
    </section>

    <AccountTwoFactor />
  </section>
</template>
