<script lang="ts">
/**
 * An account write (turn on / turn off) still in flight when its card unmounted. A card mounted later waits for it
 * before reading the status, so returning to the page mid-write never shows the state from before the write.
 */
let inflightWrite: Promise<void> | null = null

function trackWrite<T>(p: Promise<T>): Promise<T> {
  const done = p.then(
    () => undefined,
    () => undefined
  )
  inflightWrite = done
  void done.then(() => {
    if (inflightWrite === done) inflightWrite = null
  })
  return p
}
</script>

<script setup lang="ts">
/**
 * Two-factor sign-in (TOTP) on the account page. Hidden unless the site switch (feature_enabled) is on.
 * Turning it on: prove identity (email code or password, as the site requires) → scan the key → confirm a code.
 * Turning it off: prove identity. Every write ends with a fresh status read, during which the old state and its
 * buttons are hidden; a read overtaken by a later read is dropped; while a request is in flight the flow cannot be
 * cancelled or restarted, so its result is always applied (or, when unknown, re-read).
 */
import QRCode from 'qrcode'
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { totpApi, type TotpStatus } from '@/api'
import { rateLimitText, type ApiError } from '@/api/client'
import { intlLocale } from '@/i18n'
import { dateOnly } from '@/lib/format'
import { useAppStore } from '@/stores/app'
import { useAuthStore } from '@/stores/auth'
import CopyButton from './CopyButton.vue'

type Method = 'email' | 'password'
type Flow = { kind: 'enable' | 'disable'; step: 'verify' | 'scan' }
type Setup = { secret: string; qr: string; token: string; expiresAt: number }

const RESEND_MS = 60_000
/** Latest instant a JS Date can hold, in seconds. */
const MAX_DATE_S = 8.64e12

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
let alive = true
let ticker: number | undefined

/** Nothing shows until a status read says the site switch is on (or a read failed and needs a retry). */
const visible = computed(() => state.value === 'failed' || status.value?.feature_enabled === true)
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
  if (at !== null && at !== undefined && !(typeof at === 'number' && Number.isFinite(at) && at >= 0 && at <= MAX_DATE_S)) return null
  return { enabled: s.enabled, feature_enabled: s.feature_enabled, enabled_at: at ?? null }
}

function current(mine: number): boolean {
  return alive && mine === seq
}

async function load(): Promise<void> {
  const mine = ++seq
  state.value = 'loading'
  try {
    if (inflightWrite) await inflightWrite
    if (!current(mine)) return
    const parsed = parseStatus(await totpApi.status())
    if (!current(mine)) return
    if (!parsed) throw new Error('malformed status')
    let m: Method | null = null
    if (parsed.feature_enabled) {
      const raw = (await totpApi.verificationMethod())?.method
      if (!current(mine)) return
      if (raw !== 'email' && raw !== 'password') throw new Error('malformed method')
      m = raw
    }
    status.value = parsed
    method.value = m
    state.value = 'ready'
  } catch {
    if (current(mine)) state.value = 'failed'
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
  if (reasonOf(e) === 'TOTP_TOO_MANY_ATTEMPTS') {
    return rateLimitText(e, t('account.totp.errors.TOTP_TOO_MANY_ATTEMPTS'), t('account.totp.errors.TOTP_TOO_MANY_ATTEMPTS') + t('apiErrors.tryLater'))
  }
  const key = `account.totp.errors.${reasonOf(e)}`
  return reasonOf(e) && te(key) ? t(key) : t('account.totp.errors.generic')
}

function receiptOk(r: unknown): boolean {
  return !!r && typeof r === 'object' && (r as { success?: unknown }).success === true
}

function clearInputs(): void {
  emailCode.value = ''
  password.value = ''
  totpCode.value = ''
}

function start(kind: Flow['kind']): void {
  if (busy.value) return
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

/** Leaves the flow and shows the state the server reports now, with an optional message under it. */
async function reread(message = ''): Promise<void> {
  if (!alive) return
  cancel()
  await load()
  if (alive) error.value = message
}

/** Reasons that mean the account, the site switch or the verification method changed elsewhere. */
const CHANGED_ELSEWHERE = ['TOTP_NOT_ENABLED', 'TOTP_ALREADY_ENABLED', 'TOTP_NOT_SETUP', 'VERIFY_CODE_REQUIRED', 'PASSWORD_REQUIRED', 'EMAIL_VERIFY_NOT_ENABLED']

async function sendCode(): Promise<void> {
  if (busy.value || resendLeft.value > 0) return
  busy.value = true
  error.value = ''
  try {
    const r = await totpApi.sendCode()
    if (!alive) return
    if (!receiptOk(r)) {
      error.value = t('account.totp.errors.generic')
      return
    }
    resendAt.value = Date.now() + RESEND_MS
    now.value = Date.now()
    app.notify('ok', t('account.totp.codeSent'))
  } catch (e) {
    if (!alive) return
    if (CHANGED_ELSEWHERE.includes(reasonOf(e))) {
      busy.value = false
      await reread(errorText(e))
      return
    }
    error.value = errorText(e)
  } finally {
    busy.value = false
  }
}

async function submitProof(): Promise<void> {
  const f = flow.value
  if (!f || f.step !== 'verify' || busy.value || !proofReady.value) return
  const byEmail = method.value === 'email'
  const proof = byEmail ? { email_code: emailCode.value.trim() } : { password: password.value }
  busy.value = true
  error.value = ''
  try {
    if (f.kind === 'enable') {
      const res = await totpApi.setup(proof)
      if (!alive) return
      const ok = res && typeof res.secret === 'string' && res.secret && typeof res.qr_code_url === 'string' && res.qr_code_url
        && typeof res.setup_token === 'string' && res.setup_token && typeof res.countdown === 'number' && res.countdown > 0
      if (!ok) {
        setupUnclear(byEmail)
        return
      }
      const qr = await QRCode.toDataURL(res.qr_code_url, { width: 200, margin: 1, color: { dark: '#14203a', light: '#ffffff' } }).catch(() => '')
      if (!alive) return
      setup.value = { secret: res.secret, qr, token: res.setup_token, expiresAt: Date.now() + res.countdown * 1000 }
      now.value = Date.now()
      emailCode.value = ''
      password.value = ''
      flow.value = { kind: 'enable', step: 'scan' }
    } else {
      const r = await trackWrite(totpApi.disable(proof))
      if (!alive) return
      if (receiptOk(r)) {
        app.notify('ok', t('account.totp.turnedOff'))
        await reread()
      } else {
        await reread(t('account.totp.unknown'))
      }
    }
  } catch (e) {
    if (!alive) return
    const reason = reasonOf(e)
    if (f.kind === 'disable' && !definite(e)) {
      await reread(t('account.totp.unknown'))
    } else if (CHANGED_ELSEWHERE.includes(reason)) {
      await reread(errorText(e))
    } else if (f.kind === 'enable' && !definite(e)) {
      setupUnclear(byEmail)
    } else {
      error.value = errorText(e)
    }
  } finally {
    busy.value = false
  }
}

/** The setup answer was lost or malformed. The server checks (and spends) the email code before it answers. */
function setupUnclear(byEmail: boolean): void {
  if (byEmail) emailCode.value = ''
  error.value = byEmail ? t('account.totp.errors.setupUnclearEmail') : t('account.totp.errors.generic')
}

async function confirmEnable(): Promise<void> {
  const f = flow.value
  const s = setup.value
  if (!f || f.step !== 'scan' || !s || busy.value || !codeReady.value || setupExpired.value) return
  const code = totpCode.value.trim()
  busy.value = true
  error.value = ''
  try {
    const r = await trackWrite(totpApi.enable(code, s.token))
    if (!alive) return
    if (receiptOk(r)) {
      app.notify('ok', t('account.totp.turnedOn'))
      await reread()
    } else {
      await reread(t('account.totp.unknown'))
    }
  } catch (e) {
    if (!alive) return
    const reason = reasonOf(e)
    if (!definite(e)) {
      await reread(t('account.totp.unknown'))
    } else if (reason === 'TOTP_SETUP_EXPIRED') {
      busy.value = false
      start('enable')
      error.value = t('account.totp.errors.TOTP_SETUP_EXPIRED')
    } else if (reason === 'TOTP_INVALID_CODE') {
      totpCode.value = ''
      error.value = errorText(e)
    } else {
      await reread(errorText(e))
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
  alive = false
  ++seq
  if (ticker !== undefined) window.clearInterval(ticker)
})
</script>

<template>
  <section v-if="visible" class="mt-10" aria-labelledby="totp-title" data-testid="account-totp">
    <h2 id="totp-title" class="text-md font-semibold">{{ t('account.totp.title') }}</h2>
    <p v-if="!status?.enabled" class="mt-1 max-w-md text-sm text-ink-3" data-testid="totp-intro">{{ t('account.totp.intro') }}</p>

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
          {{ setupExpired && !busy ? t('account.totp.setupExpired') : t('account.totp.finishWithin', { min: setupMinutes }) }}
        </p>
        <p v-if="error" class="text-sm text-seal" role="alert">{{ error }}</p>
        <div class="flex gap-2">
          <button v-if="setupExpired && !busy" type="button" class="btn btn-primary" @click="start('enable')">{{ t('account.totp.startAgain') }}</button>
          <button v-else type="submit" class="btn btn-primary" :disabled="busy || !codeReady">{{ t('account.totp.confirmOn') }}</button>
          <button type="button" class="btn btn-line" :disabled="busy" @click="cancel">{{ t('common.cancel') }}</button>
        </div>
      </form>

      <p v-if="!flow && error" class="mt-2 max-w-md text-sm text-seal" role="alert">{{ error }}</p>
    </template>
  </section>
</template>
