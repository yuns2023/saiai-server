<script setup lang="ts">
/**
 * Two-factor sign-in (TOTP) on the account page. Hidden unless the site switch (feature_enabled) is on.
 * Turning it on: prove identity (email code or password, as the site requires) → scan the key → confirm a code.
 * Turning it off: prove identity. Every write ends with a fresh status read; a status read that started
 * before a later read or write is dropped, so a slow answer never paints an old state.
 */
import QRCode from 'qrcode'
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { totpApi, type TotpStatus } from '@/api'
import type { ApiError } from '@/api/client'
import { intlLocale } from '@/i18n'
import { dateOnly } from '@/lib/format'
import { useAppStore } from '@/stores/app'
import { useAuthStore } from '@/stores/auth'
import CopyButton from './CopyButton.vue'

type Method = 'email' | 'password'
type Flow = { kind: 'enable' | 'disable'; step: 'verify' | 'scan' }
type Setup = { secret: string; qr: string; token: string; expiresAt: number }

const RESEND_MS = 60_000

const { t, te } = useI18n()
const app = useAppStore()
const auth = useAuthStore()

const state = ref<'loading' | 'failed' | 'ready'>('loading')
const status = ref<TotpStatus | null>(null)
const method = ref<Method | null>(null)
const flow = ref<Flow | null>(null)
const setup = ref<Setup | null>(null)
const busy = ref(false)
const error = ref('')
const emailCode = ref('')
const password = ref('')
const totpCode = ref('')
const resendAt = ref(0)
const now = ref(Date.now())

let seq = 0
let ticker: number | undefined

const visible = computed(() => state.value !== 'ready' || status.value?.feature_enabled === true)
const enabledSince = computed(() => {
  const at = status.value?.enabled_at
  return typeof at === 'number' && at > 0 ? dateOnly(new Date(at * 1000).toISOString(), intlLocale()) : ''
})
const resendLeft = computed(() => Math.max(0, Math.ceil((resendAt.value - now.value) / 1000)))
const setupExpired = computed(() => !!setup.value && now.value >= setup.value.expiresAt)
const setupMinutes = computed(() => (setup.value ? Math.max(1, Math.ceil((setup.value.expiresAt - now.value) / 60_000)) : 0))
const proofReady = computed(() => (method.value === 'email' ? /^\d{6}$/.test(emailCode.value.trim()) : password.value.length > 0))
const codeReady = computed(() => /^\d{6}$/.test(totpCode.value.trim()))

function parseStatus(raw: unknown): TotpStatus | null {
  const s = raw as Partial<TotpStatus> | null
  if (!s || typeof s !== 'object' || typeof s.enabled !== 'boolean' || typeof s.feature_enabled !== 'boolean') return null
  const at = s.enabled_at
  if (at !== null && at !== undefined && typeof at !== 'number') return null
  return { enabled: s.enabled, feature_enabled: s.feature_enabled, enabled_at: at ?? null }
}

async function load(): Promise<void> {
  const mine = ++seq
  try {
    const [rawStatus, rawMethod] = await Promise.all([totpApi.status(), totpApi.verificationMethod()])
    if (mine !== seq) return
    const parsed = parseStatus(rawStatus)
    const m = rawMethod?.method
    if (!parsed || (m !== 'email' && m !== 'password')) throw new Error('malformed')
    status.value = parsed
    method.value = m
    state.value = 'ready'
  } catch {
    if (mine === seq) state.value = 'failed'
  }
}

function reasonOf(e: unknown): string {
  const r = (e as Partial<ApiError> | undefined)?.reason
  return typeof r === 'string' ? r : ''
}

/** A definite answer from the server (4xx with a reason); anything else may or may not have been applied. */
function definite(e: unknown): boolean {
  const s = (e as Partial<ApiError> | undefined)?.status
  return typeof s === 'number' && s >= 400 && s < 500 && reasonOf(e) !== ''
}

function errorText(e: unknown): string {
  const key = `account.totp.errors.${reasonOf(e)}`
  return reasonOf(e) && te(key) ? t(key) : t('account.totp.errors.generic')
}

function clearInputs(): void {
  emailCode.value = ''
  password.value = ''
  totpCode.value = ''
}

function start(kind: Flow['kind']): void {
  clearInputs()
  setup.value = null
  error.value = ''
  flow.value = { kind, step: 'verify' }
}

function cancel(): void {
  clearInputs()
  setup.value = null
  error.value = ''
  flow.value = null
}

/** The write's flow was cancelled or replaced while it was in flight. */
function stale(f: Flow): boolean {
  return flow.value !== f
}

async function settle(f: Flow, okKey: string): Promise<void> {
  if (stale(f)) return
  cancel()
  app.notify('ok', t(okKey))
  await load()
}

async function unknownOutcome(): Promise<void> {
  cancel()
  error.value = t('account.totp.unknown')
  await load()
}

async function sendCode(): Promise<void> {
  if (busy.value || resendLeft.value > 0) return
  busy.value = true
  error.value = ''
  try {
    await totpApi.sendCode()
    resendAt.value = Date.now() + RESEND_MS
    now.value = Date.now()
    app.notify('ok', t('account.totp.codeSent'))
  } catch (e) {
    error.value = errorText(e)
  } finally {
    busy.value = false
  }
}

async function submitProof(): Promise<void> {
  const f = flow.value
  if (!f || f.step !== 'verify' || busy.value || !proofReady.value) return
  const proof = method.value === 'email' ? { email_code: emailCode.value.trim() } : { password: password.value }
  busy.value = true
  error.value = ''
  try {
    if (f.kind === 'enable') {
      const res = await totpApi.setup(proof)
      if (stale(f)) return
      const ok = res && typeof res.secret === 'string' && res.secret && typeof res.qr_code_url === 'string' && res.qr_code_url
        && typeof res.setup_token === 'string' && res.setup_token && typeof res.countdown === 'number' && res.countdown > 0
      if (!ok) {
        error.value = t('account.totp.errors.generic')
        return
      }
      const qr = await QRCode.toDataURL(res.qr_code_url, { width: 200, margin: 1, color: { dark: '#14203a', light: '#ffffff' } }).catch(() => '')
      if (stale(f)) return
      setup.value = { secret: res.secret, qr, token: res.setup_token, expiresAt: Date.now() + res.countdown * 1000 }
      now.value = Date.now()
      emailCode.value = ''
      password.value = ''
      flow.value = { kind: 'enable', step: 'scan' }
    } else {
      ++seq
      await totpApi.disable(proof)
      await settle(f, 'account.totp.turnedOff')
    }
  } catch (e) {
    if (stale(f)) return
    if (f.kind === 'disable' && !definite(e)) {
      await unknownOutcome()
      return
    }
    const reason = reasonOf(e)
    if (reason === 'TOTP_NOT_ENABLED' || reason === 'TOTP_ALREADY_ENABLED' || reason === 'TOTP_NOT_SETUP') {
      // The account or site changed elsewhere: leave the flow and show the current state.
      cancel()
      error.value = errorText(e)
      await load()
      return
    }
    error.value = errorText(e)
  } finally {
    busy.value = false
  }
}

async function confirmEnable(): Promise<void> {
  const f = flow.value
  const s = setup.value
  if (!f || f.step !== 'scan' || !s || busy.value || !codeReady.value || setupExpired.value) return
  const code = totpCode.value.trim()
  busy.value = true
  error.value = ''
  ++seq
  try {
    await totpApi.enable(code, s.token)
    await settle(f, 'account.totp.turnedOn')
  } catch (e) {
    if (stale(f)) return
    const reason = reasonOf(e)
    if (!definite(e)) {
      await unknownOutcome()
    } else if (reason === 'TOTP_SETUP_EXPIRED') {
      start('enable')
      error.value = t('account.totp.errors.TOTP_SETUP_EXPIRED')
    } else if (reason === 'TOTP_INVALID_CODE') {
      totpCode.value = ''
      error.value = errorText(e)
    } else {
      cancel()
      error.value = errorText(e)
      await load()
    }
  } finally {
    busy.value = false
  }
}

onMounted(() => {
  void load()
  ticker = window.setInterval(() => {
    if (flow.value) now.value = Date.now()
  }, 1000)
})

onUnmounted(() => {
  if (ticker !== undefined) window.clearInterval(ticker)
  ++seq
})
</script>

<template>
  <section v-if="visible" class="mt-10" aria-labelledby="totp-title" data-testid="account-totp">
    <h2 id="totp-title" class="text-md font-semibold">{{ t('account.totp.title') }}</h2>
    <p class="mt-1 max-w-md text-sm text-ink-3">{{ t('account.totp.intro') }}</p>

    <p v-if="state === 'loading'" class="mt-3 text-sm text-ink-3">{{ t('account.totp.loading') }}</p>
    <div v-else-if="state === 'failed'" class="mt-3 flex items-center gap-3 text-sm">
      <span class="text-seal" role="alert">{{ t('account.totp.loadFailed') }}</span>
      <button type="button" class="btn btn-line" @click="load">{{ t('common.retry') }}</button>
    </div>

    <template v-else-if="status">
      <div v-if="!flow" class="mt-3 flex max-w-md items-center justify-between gap-3 text-sm">
        <span data-testid="totp-state">
          {{ status.enabled ? (enabledSince ? t('account.totp.onSince', { date: enabledSince }) : t('account.totp.on')) : t('account.totp.off') }}
        </span>
        <button v-if="status.enabled" type="button" class="btn btn-line" @click="start('disable')">{{ t('account.totp.turnOff') }}</button>
        <button v-else type="button" class="btn btn-primary" @click="start('enable')">{{ t('account.totp.turnOn') }}</button>
      </div>

      <form v-else-if="flow.step === 'verify'" class="mt-3 max-w-md space-y-4" novalidate @submit.prevent="submitProof">
        <p v-if="flow.kind === 'disable'" class="text-sm">{{ t('account.totp.offWarn') }}</p>
        <template v-if="method === 'email'">
          <p class="text-sm">{{ t('account.totp.proveEmail', { email: auth.user?.email ?? '' }) }}</p>
          <div class="flex items-end gap-2">
            <label class="block flex-1">
              <span class="label">{{ t('account.totp.emailCode') }}</span>
              <input v-model="emailCode" class="field mt-1" inputmode="numeric" autocomplete="one-time-code" maxlength="6" />
            </label>
            <button type="button" class="btn btn-line h-10" :disabled="busy || resendLeft > 0" @click="sendCode">
              {{ resendLeft > 0 ? t('account.totp.resendIn', { s: resendLeft }) : t('account.totp.sendCode') }}
            </button>
          </div>
        </template>
        <label v-else class="block">
          <span class="label">{{ t('account.totp.provePassword') }}</span>
          <input v-model="password" class="field mt-1" type="password" autocomplete="current-password" />
        </label>
        <p v-if="error" class="text-sm text-seal" role="alert">{{ error }}</p>
        <div class="flex gap-2">
          <button type="submit" class="btn btn-primary" :disabled="busy || !proofReady">
            {{ flow.kind === 'enable' ? t('account.totp.continue') : t('account.totp.confirmOff') }}
          </button>
          <button type="button" class="btn btn-line" :disabled="busy" @click="cancel">{{ t('common.cancel') }}</button>
        </div>
      </form>

      <form v-else-if="setup" class="mt-3 max-w-md space-y-4" novalidate @submit.prevent="confirmEnable">
        <p class="text-sm">{{ t('account.totp.scan') }}</p>
        <img v-if="setup.qr" :src="setup.qr" :alt="t('account.totp.qrAlt')" class="h-48 w-48 border border-rule" />
        <div>
          <span class="label">{{ t('account.totp.key') }}</span>
          <div class="mt-1 flex items-center gap-2">
            <code class="num break-all text-sm" data-testid="totp-secret">{{ setup.secret }}</code>
            <CopyButton :value="setup.secret" small />
          </div>
          <span class="mt-1 block text-xs text-ink-3">{{ t('account.totp.keepKey') }}</span>
        </div>
        <label class="block">
          <span class="label">{{ t('account.totp.appCode') }}</span>
          <input v-model="totpCode" class="field mt-1" inputmode="numeric" autocomplete="one-time-code" maxlength="6" />
        </label>
        <p class="text-xs text-ink-3">
          {{ setupExpired ? t('account.totp.setupExpired') : t('account.totp.finishWithin', { min: setupMinutes }) }}
        </p>
        <p v-if="error" class="text-sm text-seal" role="alert">{{ error }}</p>
        <div class="flex gap-2">
          <button v-if="setupExpired" type="button" class="btn btn-primary" @click="start('enable')">{{ t('account.totp.startAgain') }}</button>
          <button v-else type="submit" class="btn btn-primary" :disabled="busy || !codeReady">{{ t('account.totp.confirmOn') }}</button>
          <button type="button" class="btn btn-line" :disabled="busy" @click="cancel">{{ t('common.cancel') }}</button>
        </div>
      </form>

      <p v-if="!flow && error" class="mt-2 max-w-md text-sm text-seal" role="alert">{{ error }}</p>
    </template>
  </section>
</template>
