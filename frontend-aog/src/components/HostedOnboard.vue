<script setup lang="ts">
/**
 * 添加 Claude 号: name the account and declare its plan, give a proxy, then
 * generate a setup-token authorisation link, paste the `code#state` claude.ai
 * shows and submit. The authorisation comes last because its link counts down
 * (the lead says so before it is generated); what is needed (a browser signed in
 * to the account, the owner's own proxy when the site has none) is said before
 * the risk is acknowledged. The code is never kept: the field is cleared after
 * every submission and whenever its link expires or is replaced. A failure
 * that used up the link asks for a new one and keeps the name and the proxy
 * address (not its password).
 *
 * Before anything is created (the link in step 1 opens an authorisation
 * session), the owner acknowledges the sharing risk with a checkbox and
 * continues. The acknowledgement lives in this component only: it is asked
 * again every time the form is mounted (the 添加新号 tab opened again, a page
 * reload) and after every successful submission (the next account starts
 * over; a failed attempt keeps it). Nothing about it is sent to the server.
 *
 * The owner also declares the account's real plan (required; a label the
 * site cannot verify). With the site's automatic approval on, an application
 * that carries the owner's own proxy is activated right after submission:
 * the answer is kept as a receipt (activated / waiting for review / another
 * state / not confirmed yet, with a refresh) until the next link.
 *
 * A submission that got no answer (network, timeout, a 5xx without a code) may have been stored and even
 * activated. The form says 「结果未知，正在核对…」 while my applications are read again, then says what the list
 * offers: no candidate (not in the list yet, 刷新状态), one candidate by name, plan and time (named with its status for
 * the owner to check, never taken as this submission's receipt), or several (cannot tell). Never "failed" (the
 * request may still be running), and it is never sent again.
 */
import { computed, nextTick, onUnmounted, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { serverNow } from '@/api/client'
import { hostedApi, type HostedApplication, type PlanKind, type SelfOnboardAuthUrl, type SelfOnboardConfig } from '@/api'
import { PLAN_KINDS, feePercent, feeRate, planKindName } from '@/lib/hosted'
import { shortTime } from '@/lib/format'
import { intlLocale } from '@/i18n'
import { useHostedStore } from '@/stores/hosted'
import CommunityLink from './CommunityLink.vue'
import CopyButton from './CopyButton.vue'
import { useAdminContact } from '@/lib/contact'
import {
  checkDisplayName,
  checkProxy,
  emptyProxy,
  MAX_DISPLAY_NAME,
  normalizeAuthCode,
  onboardCorrelationId,
  onboardErrorCode,
  onboardErrorKey,
  PROXY_PROTOCOLS,
  proxyPayload,
  submitNeedsNewLink,
  type ProxyField
} from '@/lib/selfOnboard'

/**
 * pendingCount: my applications still under review, or null while unknown
 * (not loaded or failed; never read as zero). At max_pending no new link can
 * be generated or submitted.
 */
/** goState: the page is reading 我的号 for 去「我的号」 (loading), or that read failed (failed: a retry is offered). */
const props = defineProps<{ config: SelfOnboardConfig; pendingCount: number | null; pendingLoading?: boolean; goState?: 'idle' | 'loading' | 'failed' }>()
const emit = defineEmits<{ submitted: [app: HostedApplication]; pendingLimit: []; refresh: []; goAccounts: [accountId: number | null] }>()
const { t, te } = useI18n()
const needsAdmin = useAdminContact()
const hosted = useHostedStore()

/* ---------- Step 0: the risk, acknowledged before anything is created ---------- */
const riskAccepted = ref(false)
const acknowledged = ref(false)
/** Moves focus to the first step once the form replaces the risk screen. */
const formTop = ref<HTMLElement | null>(null)
async function acknowledge(): Promise<void> {
  if (!riskAccepted.value) return
  acknowledged.value = true
  await nextTick()
  formTop.value?.focus()
}

const proxyRequired = computed(() => !props.config.exchange_proxy_configured)
const autoApprove = computed(() => props.config.auto_approve_enabled === true)
/** The actual fee when the server sent it; the generic sentence otherwise. */
const feeText = computed(() => {
  const r = props.config.fee_rate
  if (typeof r !== 'number' || !Number.isFinite(r) || r < 0) return t('onboard.fee')
  return r === 0 ? t('onboard.feeFree') : t('onboard.feeRate', { rate: feeRate(r), pct: feePercent(r) })
})
const pendingFull = computed(() => props.pendingCount !== null && props.config.max_pending > 0 && props.pendingCount >= props.config.max_pending)

/* ---------- Step 1: authorisation link ---------- */
const link = ref<SelfOnboardAuthUrl | null>(null)
const linking = ref(false)
const now = ref(Date.now())
let ticker: number | undefined
let alive = true

const expiresMs = computed(() => (link.value ? Date.parse(link.value.expires_at) : NaN))
const remainingMs = computed(() => (Number.isFinite(expiresMs.value) ? Math.max(0, expiresMs.value - now.value) : 0))
const linkLive = computed(() => !!link.value && remainingMs.value > 0)
/** Checked at click time with the real clock (the countdown ticks only once a second). */
const linkStillValid = (): boolean => !!link.value && Number.isFinite(expiresMs.value) && expiresMs.value > Date.now()
const countdown = computed(() => {
  const s = Math.ceil(remainingMs.value / 1000)
  return `${Math.floor(s / 60)}:${String(s % 60).padStart(2, '0')}`
})

function startTicker(): void {
  stopTicker()
  now.value = Date.now()
  ticker = window.setInterval(() => {
    now.value = Date.now()
    if (!linkLive.value) stopTicker()
  }, 1000)
}

function stopTicker(): void {
  if (ticker !== undefined) window.clearInterval(ticker)
  ticker = undefined
}

function dropLink(): void {
  link.value = null
  stopTicker()
}

async function generate(): Promise<void> {
  if (!acknowledged.value || linking.value || submitting.value || pendingFull.value || props.pendingLoading) return
  linking.value = true
  error.value = ''
  correlationId.value = ''
  newLinkNeeded.value = false
  receipt.value = null
  uncertain.value = false
  check.value = null
  // The old link is replaced either way; its code must not be reused.
  dropLink()
  code.value = ''
  try {
    const fresh = await hostedApi.createAuthUrl()
    if (!alive) return
    link.value = fresh
    startTicker()
  } catch (e) {
    if (alive) error.value = t(`onboard.errors.${onboardErrorKey(e)}`, { n: props.config.max_pending })
  } finally {
    linking.value = false
  }
}

/* ---------- Steps 2–3: code, name, proxy ---------- */
const code = ref('')
const displayName = ref('')
const planKind = ref<PlanKind | ''>('')
const proxy = reactive(emptyProxy())
/** Field problems are shown once the user tried to submit. */
const tried = ref(false)

// An expired link takes its pasted code with it.
watch(linkLive, (live) => {
  if (!live) code.value = ''
})

const codeProblem = computed(() => (normalizeAuthCode(code.value) ? '' : 'codeInvalid'))
const nameProblem = computed(() => checkDisplayName(displayName.value))
const kindProblem = computed(() => (planKind.value ? '' : 'kindRequired'))
const proxyProblems = computed(() => checkProxy(proxy, proxyRequired.value))
const hasProblems = computed(() => !!codeProblem.value || !!nameProblem.value || !!kindProblem.value || Object.keys(proxyProblems.value).length > 0)

function proxyMsg(field: ProxyField): string {
  const key = proxyProblems.value[field]
  return tried.value && key ? t(`onboard.check.${key}`) : ''
}

/* ---------- Step 4: submit ---------- */
const submitting = ref(false)
const error = ref('')
const newLinkNeeded = ref(false)
/** Server log id of a failed exchange, shown so the user can quote it to an admin. */
const correlationId = ref('')
/** The answer of the last successful submission (kept until a new link is generated). */
const receipt = ref<HostedApplication | null>(null)
/** The store's read generation when that answer arrived: only a list read started after it may replace the receipt. */
let receiptSeq = 0
/** The request failed without proving that nothing was stored (network, timeout, 5xx without a code). */
const uncertain = ref(false)
/**
 * The check after an unknown outcome: what was sent (name, plan, when), the applications already known before it, and
 * the read generation it waits for (a list read issued at or after `seq`). Without an id from the server the list can
 * only offer candidates (same name, created within two minutes either side of the submission, not known before):
 * none; exactly one with the same plan (shown as a candidate to check, never as this submission's receipt); several,
 * or one without a plan to compare (cannot tell); failed (the read did not answer).
 */
type CheckState = 'checking' | 'none' | 'one' | 'several' | 'failed'
const check = ref<{ seq: number; name: string; kind: string; sentAt: number; known: Set<number>; state: CheckState; candidate: HostedApplication | null } | null>(null)
/** Two minutes either side of the submission, for the clocks. */
const CANDIDATE_WINDOW_MS = 120_000
function candidates(c: NonNullable<typeof check.value>): { state: 'none' | 'one' | 'several'; candidate: HostedApplication | null } {
  const near = hosted.applications.filter((a) => {
    const at = Date.parse(a.created_at)
    return !c.known.has(a.id) && a.display_name === c.name && Number.isFinite(at) && Math.abs(at - c.sentAt) <= CANDIDATE_WINDOW_MS
  })
  const unknownKind = near.some((a) => !a.plan_kind)
  const same = near.filter((a) => a.plan_kind === c.kind)
  if (unknownKind || same.length > 1) return { state: 'several', candidate: null }
  return same.length === 1 ? { state: 'one', candidate: same[0] } : { state: 'none', candidate: null }
}
watch(
  () => [hosted.appsReadSeq, hosted.appsFailedSeq, hosted.applications] as const,
  ([readSeq, failedSeq]) => {
    const c = check.value
    if (!c || !uncertain.value) return
    // Any list read issued after the check started decides (also a later one).
    if (readSeq >= c.seq) {
      const r = candidates(c)
      c.state = r.state
      c.candidate = r.candidate
    } else if (failedSeq >= c.seq && c.state === 'checking') c.state = 'failed'
  }
)
/** The 申请记录 section of the page (the candidates are listed there). */
function showApplications(): void {
  document.getElementById('apps-title')?.scrollIntoView({ behavior: 'smooth', block: 'start' })
}
/** 刷新状态 while the outcome is unknown: the page reads the list again, and the check waits for that read. */
function refreshStatus(): void {
  if (check.value && uncertain.value) {
    // Only a read issued from now on answers this check (an older one could not see a late write).
    hosted.noteApplicationsChanged()
    check.value.seq = hosted.applicationsSeq()
    check.value.state = 'checking'
  }
  emit('refresh')
}
const done = computed(() => receipt.value !== null || uncertain.value)
/** The receipt as my applications now say (only a list read that started after the answer counts). */
const receiptNow = computed<HostedApplication | null>(() => {
  const r = receipt.value
  if (!r) return null
  if (hosted.appsReadSeq < receiptSeq) return r
  return hosted.applications.find((x) => x.id === r.id && !x.result_pending) ?? r
})
/** The username / password pair problem (shown only after a submit attempt). */
const authMsg = computed(() => proxyMsg('auth') || proxyMsg('username') || proxyMsg('password'))
/** Not confirmed yet: offer 刷新状态. */
const receiptUnknown = computed(() => (receiptNow.value ? receiptNow.value.result_pending === true : uncertain.value))
/** A status this page has no label for (a newer server) reads 其他状态, never the raw code. */
function statusLabel(s: string): string {
  return /^[a-z0-9_]{1,64}$/.test(s) && te(`onboard.apps.status_${s}`) ? t(`onboard.apps.status_${s}`) : t('onboard.apps.statusOther')
}
/** Candidates to check by hand: the receipt offers a way to 申请记录. */
const showCandidates = computed(() => uncertain.value && (check.value?.state === 'one' || check.value?.state === 'several'))
/** What the receipt says: activated, waiting for review, another final state, or not confirmed yet. */
const receiptText = computed(() => {
  const r = receiptNow.value
  if (!r) {
    if (!uncertain.value) return ''
    const c = check.value
    if (c?.state === 'checking') return t('common.outcomeChecking')
    if (c?.state === 'none') return t('onboard.receiptAbsent')
    if (c?.state === 'several') return t('onboard.receiptAmbiguous')
    if (c?.state === 'one' && c.candidate) {
      return t('onboard.receiptCandidate', { id: c.candidate.id, status: statusLabel(c.candidate.status), time: shortTime(c.candidate.created_at, intlLocale()) })
    }
    return t('onboard.receiptUncertain')
  }
  if (r.result_pending) return t('onboard.receiptUnknown', { id: r.id })
  if (r.status === 'approved') return t('onboard.receiptApproved')
  if (r.status === 'pending') return t('onboard.submitted')
  return t('onboard.receiptOther', { status: statusLabel(r.status) })
})
/** Activated (confirmed): the receipt offers the next step, 我的号. */
const receiptApproved = computed(() => receiptNow.value?.status === 'approved' && !receiptNow.value.result_pending)
const receiptTone = computed(() => (receiptNow.value?.status === 'approved' && !receiptNow.value.result_pending ? 'text-ok' : 'text-ink-2'))

/**
 * A submission may have been stored (and approved at once) even when its answer never reached this form: the form
 * was closed meanwhile, or the request failed without a definite reason. The lists are then read again — by the page
 * while the form is on screen, else through the store (the request is never sent again: it is not idempotent).
 */
function outcomeMayHaveChanged(): void {
  if (alive) emit('refresh')
  else {
    hosted.fetchApplications(true).catch(() => undefined)
    hosted.reload().catch(() => undefined)
  }
}

/** Failures that do not prove nothing was stored: no stable code (network, 5xx) or the service was unavailable. */
function uncertainFailure(e: unknown): boolean {
  const code = onboardErrorCode(e)
  return code === null || code === 'SELF_ONBOARD_UNAVAILABLE' || noAnswer(e)
}

/** No answer at all (network error, timeout) or a server error without a code: the outcome is unknown. */
function noAnswer(e: unknown): boolean {
  const status = (e as { status?: unknown } | null)?.status
  // A 5xx decides nothing, whatever code it carries (it may come after the application was stored).
  if (typeof status === 'number' && status >= 500) return true
  if (onboardErrorCode(e) !== null) return false
  return status === 0
}

/** A stored application (the answer, or found by the check after an unknown outcome): the receipt, the form starts over. */
function accept(app: HostedApplication): void {
  dropLink()
  displayName.value = ''
  planKind.value = ''
  Object.assign(proxy, emptyProxy())
  tried.value = false
  receipt.value = app
  // The next account starts over, risk acknowledgement included (a failed attempt keeps it).
  riskAccepted.value = false
  acknowledged.value = false
  newLinkNeeded.value = false
  emit('submitted', app)
  // After the page noted the answer: reads issued from here on may update the receipt.
  receiptSeq = hosted.applicationsSeq()
}

async function submit(): Promise<void> {
  if (!acknowledged.value || submitting.value || linking.value || pendingFull.value) return
  tried.value = true
  receipt.value = null
  uncertain.value = false
  check.value = null
  if (!linkLive.value || hasProblems.value || !link.value || !planKind.value) return
  // A snapshot of this submission: nothing typed while it is out changes what is sent.
  const body = {
    session_id: link.value.session_id,
    code: normalizeAuthCode(code.value),
    display_name: displayName.value.trim(),
    proxy: proxyPayload(proxy),
    plan_kind: planKind.value
  }
  // The code is single use and secret: never keep it, whatever happens next.
  code.value = ''
  submitting.value = true
  error.value = ''
  correlationId.value = ''
  newLinkNeeded.value = false
  // What the check after an unknown outcome looks for: applications known now are not this one.
  const known = new Set(hosted.applications.map((a) => a.id))
  const sentAt = serverNow()
  try {
    const app = await hostedApi.submitApplication(body)
    // Every answer moves the read generation: a list read sent before it cannot replace the receipt.
    hosted.noteApplicationsChanged()
    if (!alive) {
      outcomeMayHaveChanged()
      return
    }
    accept(app)
  } catch (e) {
    if (uncertainFailure(e)) hosted.noteApplicationsChanged()
    // Maybe stored (and even approved): say so instead of only an error; a list read issued from here decides.
    if (alive && noAnswer(e)) {
      uncertain.value = true
      check.value = { seq: hosted.applicationsSeq(), name: body.display_name, kind: body.plan_kind, sentAt, known, state: 'checking', candidate: null }
    }
    if (uncertainFailure(e)) outcomeMayHaveChanged()
    if (!alive) return
    // No answer: the receipt line says what the check finds.
    if (!noAnswer(e)) error.value = t(`onboard.errors.${onboardErrorKey(e)}`, { n: props.config.max_pending })
    correlationId.value = onboardCorrelationId(e)
    // The server counted more pending applications than the page knew: refresh the list (and the limit state).
    if (onboardErrorCode(e) === 'SELF_ONBOARD_PENDING_LIMIT') emit('pendingLimit')
    if (submitNeedsNewLink(e)) {
      dropLink()
      proxy.password = ''
      newLinkNeeded.value = true
    }
  } finally {
    submitting.value = false
    // Anything pasted while the request was out belongs to a link that is now used or gone.
    code.value = ''
  }
}

onUnmounted(() => {
  alive = false
  stopTicker()
})
</script>

<template>
  <section class="mt-8" aria-labelledby="onboard-title" data-testid="onboard">
    <h2 id="onboard-title" class="text-md font-semibold">{{ t('onboard.title') }}</h2>
    <p class="mt-1 max-w-[70ch] text-sm text-ink-2">{{ t('onboard.lead') }}</p>
    <p class="mt-1 max-w-[70ch] text-sm text-ink-2" data-testid="onboard-fee">{{ feeText }}</p>

    <!-- 0. What is needed and the risk: acknowledged before anything is created -->
    <div v-if="!acknowledged" class="mt-4 max-w-[70ch] border-t border-rule-strong pt-5" role="group" aria-labelledby="onboard-risk-title" data-testid="onboard-risk">
      <p class="text-sm text-ink" data-testid="onboard-need">{{ proxyRequired ? t('onboard.need') : t('onboard.needNoProxy') }}</p>
      <h3 id="onboard-risk-title" class="mt-4 text-sm font-semibold">{{ t('onboard.riskTitle') }}</h3>
      <p class="mt-2 text-sm leading-6 text-ink" data-testid="onboard-risk-body">{{ t('onboard.riskBody') }}</p>
      <p v-if="done" class="mt-2 text-sm" :class="receiptTone" role="status" data-testid="onboard-done">
        {{ receiptText }} {{ t('onboard.riskAgain') }}
        <button v-if="receiptUnknown" type="button" class="btn btn-quiet btn-sm" data-testid="onboard-refresh" @click="refreshStatus">{{ t('onboard.refreshStatus') }}</button>
          <button v-if="showCandidates" type="button" class="btn btn-quiet btn-sm" data-testid="onboard-view-apps" @click="showApplications">{{ t('onboard.viewApplications') }}</button>
        <template v-if="receiptApproved">
          <button type="button" class="btn btn-line btn-sm" :disabled="goState === 'loading'" data-testid="onboard-go-accounts" @click="emit('goAccounts', receiptNow?.account_id ?? null)">{{ goState === 'failed' ? t('common.retry') : t('onboard.goAccounts') }}</button>
          <span v-if="goState === 'loading'" class="text-xs text-ink-3" data-testid="onboard-go-loading">{{ t('onboard.goAccountsLoading') }}</span>
          <span v-else-if="goState === 'failed'" class="text-xs text-seal" role="alert" data-testid="onboard-go-failed">{{ t('onboard.goAccountsFailed') }}</span>
        </template>
      </p>
      <p v-if="pendingFull" class="mt-2 text-sm text-warn" role="status" data-testid="onboard-pending-full">{{ t('onboard.pendingFull', { n: config.max_pending }) }}</p>
      <label class="mt-4 flex cursor-pointer items-start gap-2 text-sm">
        <input v-model="riskAccepted" type="checkbox" class="mt-1 accent-[var(--blue)]" data-testid="onboard-risk-accept" />
        <span>{{ t('onboard.riskAccept') }}</span>
      </label>
      <div class="mt-4 flex flex-wrap items-center gap-x-4 gap-y-2">
        <button type="button" class="btn btn-primary" :disabled="!riskAccepted" data-testid="onboard-risk-continue" @click="acknowledge">{{ t('onboard.riskContinue') }}</button>
        <a href="/terms" target="_blank" rel="noopener" class="text-sm text-blue underline-offset-2 hover:underline" data-testid="onboard-terms-link">{{ t('hosted.termsLink') }}</a>
      </div>
    </div>

    <form v-else ref="formTop" tabindex="-1" class="mt-4 border-t border-rule-strong focus:outline-none" novalidate data-testid="onboard-form" @submit.prevent="submit">
      <p v-if="done && !uncertain" class="mt-4 text-sm" :class="receiptTone" role="status" data-testid="onboard-done">
        {{ receiptText }} {{ t('onboard.riskAgain') }}
        <template v-if="receiptApproved">
          <button type="button" class="btn btn-line btn-sm" :disabled="goState === 'loading'" data-testid="onboard-go-accounts" @click="emit('goAccounts', receiptNow?.account_id ?? null)">{{ goState === 'failed' ? t('common.retry') : t('onboard.goAccounts') }}</button>
          <span v-if="goState === 'loading'" class="text-xs text-ink-3" data-testid="onboard-go-loading">{{ t('onboard.goAccountsLoading') }}</span>
          <span v-else-if="goState === 'failed'" class="text-xs text-seal" role="alert" data-testid="onboard-go-failed">{{ t('onboard.goAccountsFailed') }}</span>
        </template>
      </p>
      <p v-if="pendingFull" class="mt-4 text-sm text-warn" role="status" data-testid="onboard-pending-full">
        {{ t('onboard.pendingFull', { n: config.max_pending }) }}
      </p>
      <ol>
        <!-- 1. Name and subscription type -->
        <li class="grid gap-x-6 gap-y-2 border-b border-rule-soft py-5 md:grid-cols-[12rem_minmax(0,1fr)]" data-testid="onboard-step-name">
          <h3 class="text-sm font-semibold"><span class="num text-ink-3">1</span> · {{ t('onboard.stepName') }}</h3>
          <div class="min-w-0 max-w-[36rem]">
            <label class="block">
              <span class="label">{{ t('onboard.displayName') }}</span>
              <input
                v-model="displayName"
                type="text"
                class="field mt-1"
                :maxlength="MAX_DISPLAY_NAME * 2"
                :placeholder="t('onboard.displayNamePlaceholder')"
                :aria-invalid="tried && nameProblem ? 'true' : undefined"
                data-testid="onboard-name"
              />
            </label>
            <p class="mt-1 text-xs" :class="tried && nameProblem ? 'text-seal' : 'text-ink-3'">
              {{ tried && nameProblem ? t(`onboard.check.${nameProblem}`) : t('onboard.displayNameHint') }}
            </p>

            <fieldset class="mt-6" data-testid="onboard-kind">
              <legend class="text-sm font-semibold">{{ t('onboard.kindTitle') }}</legend>
              <p class="mt-1 text-sm text-ink-2" data-testid="onboard-kind-hint">{{ t('onboard.kindHint') }}</p>
              <div class="mt-3 flex flex-wrap gap-x-5 gap-y-2" role="radiogroup" :aria-invalid="tried && kindProblem ? 'true' : undefined">
                <label v-for="k in PLAN_KINDS" :key="k" class="flex min-h-11 cursor-pointer items-center gap-2 text-sm sm:min-h-0">
                  <input v-model="planKind" type="radio" name="onboard-plan-kind" :value="k" class="accent-[var(--blue)]" :data-testid="`onboard-kind-${k}`" />
                  <span>{{ planKindName(k) }}</span>
                </label>
              </div>
              <p v-if="tried && kindProblem" class="mt-1 text-xs text-seal" data-testid="onboard-kind-error">{{ t(`onboard.check.${kindProblem}`) }}</p>
            </fieldset>
          </div>
        </li>

        <!-- 2. Proxy -->
        <li class="grid gap-x-6 gap-y-2 border-b border-rule-soft py-5 md:grid-cols-[12rem_minmax(0,1fr)]" data-testid="onboard-step-proxy">
          <h3 id="onboard-proxy-title" class="text-sm font-semibold"><span class="num text-ink-3">2</span> · {{ proxyRequired ? t('onboard.proxyTitleRequired') : t('onboard.proxyTitle') }}</h3>
          <fieldset class="min-w-0 max-w-[36rem]" aria-labelledby="onboard-proxy-title" data-testid="onboard-proxy">
            <template v-if="autoApprove">
              <p v-if="proxyRequired" class="text-sm text-ink-2" data-testid="onboard-proxy-why">{{ t('onboard.proxyWhyRequiredAuto') }}</p>
              <template v-else>
                <p class="text-sm text-ink-2" data-testid="onboard-proxy-why">{{ t('onboard.proxyWhyAuto') }}</p>
                <p class="mt-1 text-sm text-ink-2" data-testid="onboard-proxy-manual">{{ t('onboard.proxyEmptyManual') }}</p>
              </template>
            </template>
            <p v-else class="text-sm text-ink-2" data-testid="onboard-proxy-why">{{ proxyRequired ? t('onboard.proxyWhyRequired') : t('onboard.proxyWhy') }}</p>
            <div class="mt-3 grid grid-cols-[8rem_minmax(0,1fr)] gap-x-3 gap-y-3 sm:grid-cols-[8rem_minmax(0,1fr)_6.5rem]">
              <label class="block">
                <span class="label">{{ t('onboard.protocol') }}</span>
                <select v-model="proxy.protocol" class="field mt-1" data-testid="onboard-proxy-protocol">
                  <option v-for="p in PROXY_PROTOCOLS" :key="p" :value="p">{{ p }}</option>
                </select>
              </label>
              <label class="block">
                <span class="label">{{ t('onboard.host') }}</span>
                <input
                  v-model="proxy.host"
                  type="text"
                  class="field mt-1"
                  autocomplete="off"
                  autocapitalize="off"
                  spellcheck="false"
                  :placeholder="t('onboard.hostPlaceholder')"
                  :aria-invalid="proxyMsg('host') ? 'true' : undefined"
                  data-testid="onboard-proxy-host"
                />
              </label>
              <label class="col-span-2 block sm:col-span-1">
                <span class="label">{{ t('onboard.port') }}</span>
                <input
                  v-model="proxy.port"
                  type="text"
                  inputmode="numeric"
                  class="field num mt-1"
                  autocomplete="off"
                  placeholder="1080"
                  :aria-invalid="proxyMsg('port') ? 'true' : undefined"
                  data-testid="onboard-proxy-port"
                />
              </label>
            </div>
            <p v-if="proxyMsg('host') || proxyMsg('port') || proxyMsg('protocol')" class="mt-1 text-xs text-seal" data-testid="onboard-proxy-error">
              {{ proxyMsg('host') || proxyMsg('port') || proxyMsg('protocol') }}
            </p>
            <div class="mt-3 grid gap-3 sm:grid-cols-2">
              <label class="block">
                <span class="label">{{ t('onboard.username') }}</span>
                <input
                  v-model="proxy.username"
                  type="text"
                  class="field mt-1"
                  autocomplete="off"
                  autocapitalize="off"
                  spellcheck="false"
                  :aria-invalid="proxyMsg('auth') || proxyMsg('username') ? 'true' : undefined"
                  data-testid="onboard-proxy-username"
                />
              </label>
              <label class="block">
                <span class="label">{{ t('onboard.password') }}</span>
                <input
                  v-model="proxy.password"
                  type="password"
                  class="field mt-1"
                  autocomplete="new-password"
                  :aria-invalid="proxyMsg('auth') || proxyMsg('password') ? 'true' : undefined"
                  data-testid="onboard-proxy-password"
                />
              </label>
            </div>
            <!-- The labels already say 选填; the pair rule is said only when it is broken. -->
            <p v-if="authMsg" class="mt-1 text-xs text-seal" data-testid="onboard-auth-hint">{{ authMsg }}</p>
          </fieldset>
        </li>

        <!-- 3. Authorise: the link (its countdown starts when generated) and the code -->
        <li class="grid gap-x-6 gap-y-2 border-b border-rule-soft py-5 md:grid-cols-[12rem_minmax(0,1fr)]" data-testid="onboard-step-auth">
          <h3 class="text-sm font-semibold"><span class="num text-ink-3">3</span> · {{ t('onboard.stepAuth') }}</h3>
          <div class="min-w-0">
            <p class="max-w-[70ch] text-sm text-ink-2">{{ t('onboard.step1Lead') }}</p>
            <div class="mt-3 flex flex-wrap items-center gap-x-4 gap-y-2">
              <button type="button" class="btn" :class="link ? 'btn-line' : 'btn-primary'" :disabled="linking || submitting || pendingFull || pendingLoading" data-testid="onboard-generate" @click="generate">
                {{ linking ? t('onboard.generating') : link ? t('onboard.regenerate') : t('onboard.generate') }}
              </button>
              <template v-if="link && linkLive">
                <!-- Copy only (no link to open here): the owner opens it in the browser they use for Claude. -->
                <CopyButton :value="link.auth_url" :label="t('onboard.copyLink')" :guard="linkStillValid" data-testid="onboard-link" />
                <span class="num text-sm text-ink-2" data-testid="onboard-countdown">{{ t('onboard.expiresIn', { time: countdown }) }}</span>
              </template>
              <span v-else-if="link" class="text-sm text-seal" role="alert" data-testid="onboard-expired">{{ t('onboard.linkExpired') }}</span>
            </div>
            <p class="mt-4 max-w-[70ch] text-sm text-ink-2">{{ t('onboard.step2Lead') }}</p>
            <label class="mt-3 block max-w-[36rem]">
              <span class="label">{{ t('onboard.code') }}</span>
              <input
                v-model="code"
                type="text"
                class="field mt-1 font-mono text-xs"
                autocomplete="off"
                autocapitalize="off"
                spellcheck="false"
                :disabled="!linkLive || submitting"
                :placeholder="linkLive ? t('onboard.codePlaceholder') : t('onboard.codeNeedsLink')"
                :aria-invalid="tried && linkLive && codeProblem ? 'true' : undefined"
                data-testid="onboard-code"
              />
            </label>
            <p v-if="tried && linkLive && codeProblem" class="mt-1 text-xs text-seal">{{ t(`onboard.check.${codeProblem}`) }}</p>
          </div>
        </li>
      </ol>

      <!-- Submit (no step of its own) -->
      <div class="py-5 md:pl-[13.5rem]" data-testid="onboard-step-submit">
        <p class="max-w-[70ch] text-sm text-ink-2">{{ t('onboard.submitLead') }}</p>
        <div class="mt-3 flex flex-wrap items-center gap-x-4 gap-y-2">
          <button type="submit" class="btn btn-primary" :disabled="submitting || !linkLive || pendingFull" data-testid="onboard-submit">
            {{ submitting ? t('onboard.submitting') : t('onboard.submit') }}
          </button>
          <span v-if="!linkLive && !error" class="text-xs text-ink-3">{{ t('onboard.codeNeedsLink') }}</span>
        </div>
        <p v-if="error" class="mt-3 text-sm text-seal" role="alert" data-testid="onboard-error">
          {{ error }}<CommunityLink v-if="needsAdmin(error) && !correlationId" kind="admin" /><template v-if="newLinkNeeded"> {{ t('onboard.newLinkNeeded') }}</template>
          <span v-if="correlationId" class="mt-1 block text-xs text-ink-3" data-testid="onboard-correlation">
            <CommunityLink kind="correlation" /> <span class="font-mono select-all">{{ correlationId }}</span>
          </span>
        </p>
        <p v-else-if="done" class="mt-3 text-sm" :class="receiptTone" role="status" data-testid="onboard-done">
          {{ receiptText }}<template v-if="uncertain && newLinkNeeded && check?.state !== 'checking'"> {{ t('onboard.newLinkNeeded') }}</template>
          <button v-if="receiptUnknown" type="button" class="btn btn-quiet btn-sm" data-testid="onboard-refresh" @click="refreshStatus">{{ t('onboard.refreshStatus') }}</button>
          <button v-if="showCandidates" type="button" class="btn btn-quiet btn-sm" data-testid="onboard-view-apps" @click="showApplications">{{ t('onboard.viewApplications') }}</button>
        </p>
      </div>
    </form>
  </section>
</template>
