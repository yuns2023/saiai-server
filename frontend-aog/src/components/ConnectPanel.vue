<script setup lang="ts">
/** How to point a supported coding tool at this key: one AITP command (no manual environment-variable setup). */
import { computed, onBeforeUnmount, onMounted, ref, watch, watchEffect } from 'vue'
import { useI18n } from 'vue-i18n'
import { keysApi } from '@/api'
import { errorMessage, isRejected, rateLimitText, unknownOutcomeMessage, type ApiError } from '@/api/client'
import { intlLocale } from '@/i18n'
import { money } from '@/lib/format'
import { isSupportedPlatform, PLATFORM_META, type SupportedPlatform } from '@/lib/platforms'
import { zeroBalanceHint } from '@/lib/wallet'
import { useAdminContact } from '@/lib/contact'
import { useAppStore } from '@/stores/app'
import { useAuthStore } from '@/stores/auth'
import {
  CLIENT,
  claimAutoInstallCode,
  connectSnippet,
  installCodeCommand,
  installCodeKind,
  isInstallCode,
  type InstallCodeKind,
  type Shell
} from '@/lib/connect'
import CommunityLink from './CommunityLink.vue'
import CopyButton from './CopyButton.vue'

/**
 * justCreated: the key was just created here; the panel opens with the next step, worded by what it can offer.
 * keyExpired: the server says the key has expired. No install command is generated or offered for copying (the
 * gateway would refuse the key); copying the raw key stays in the 更多 menu.
 * keyDisabled: the key is switched off (停用). Like an expired key: no install command is generated, shown or
 * copied, and an answer that arrives after it was switched off is dropped.
 * spendsWallet: requests on this key are known to be paid from the wallet (lib/wallet keySpendsWallet). Only then
 * is the balance read again when the panel opens, and a balance <= 0 is said above the command.
 */
const props = withDefaults(
  defineProps<{
    apiKey: string
    apiKeyId: number
    platform?: SupportedPlatform | null
    supported?: boolean
    keyExpired?: boolean
    keyDisabled?: boolean
    justCreated?: boolean
    spendsWallet?: boolean
  }>(),
  {
    platform: null,
    supported: true,
    keyExpired: false,
    keyDisabled: false,
    justCreated: false,
    spendsWallet: false
  }
)
const { t } = useI18n()
const needsAdmin = useAdminContact()
const app = useAppStore()
const auth = useAuthStore()

/**
 * The balance, read again for this panel. Until that read has answered, or when it failed, nothing is said about
 * the balance (unknown is never $0.00); a later successful read anywhere (the 60 s refresh) keeps it current.
 */
const balanceFresh = ref(false)
let balanceSeq = 0
async function readBalance(): Promise<void> {
  const mine = ++balanceSeq
  try {
    // Only a read the store adopted counts (one dropped after an account switch in another tab does not).
    const adopted = await auth.refreshUserAdopted()
    if (!disposed && mine === balanceSeq) balanceFresh.value = adopted
  } catch {
    if (!disposed && mine === balanceSeq) balanceFresh.value = false
  }
}
onMounted(() => {
  if (props.spendsWallet) void readBalance()
})
// The plan list can arrive after the panel opened: read once the key is known to spend the wallet.
watch(
  () => props.spendsWallet,
  (on) => {
    if (on && !balanceFresh.value) void readBalance()
  }
)
const zeroBalance = computed(() => zeroBalanceHint(auth.user, balanceFresh.value, props.spendsWallet, auth.runMode))

const defaultShell: Shell = /Win/i.test(navigator.platform || navigator.userAgent) ? 'powershell' : 'unix'
const shell = ref<Shell>(defaultShell)
const shells: Array<{ id: Shell; label: string }> = [
  { id: 'unix', label: 'macOS / Linux' },
  { id: 'powershell', label: 'Windows' }
]

const effectivePlatform = computed<SupportedPlatform>(() =>
  props.platform && isSupportedPlatform(props.platform) ? props.platform : 'anthropic'
)
const toolMeta = computed(() => PLATFORM_META[effectivePlatform.value])

const snippet = computed(() => connectSnippet(app.apiBaseUrl, props.apiKey, shell.value, { platform: effectivePlatform.value }))

/** Shell tabs: one tab stop (the selected tab); arrows, Home and End move and select (WAI-ARIA tabs pattern). */
const tabButtons = ref<HTMLButtonElement[]>([])
function onTabKey(e: KeyboardEvent, index: number): void {
  const last = shells.length - 1
  const to =
    e.key === 'ArrowRight' ? (index === last ? 0 : index + 1)
    : e.key === 'ArrowLeft' ? (index === 0 ? last : index - 1)
    : e.key === 'Home' ? 0
    : e.key === 'End' ? last
    : null
  if (to === null) return
  e.preventDefault()
  shell.value = shells[to].id
  tabButtons.value[to]?.focus()
}

// ---- one-time install codes (admin switch; off = the panel exactly as before) ----

/**
 * Code lifetime (the server's AITPInstallCodeTTL), counted from the request start, which
 * precedes the server's SET. A code is hidden once EITHER the monotonic clock (immune to
 * wall-clock changes) OR the wall clock (keeps running while some browsers pause the
 * monotonic clock in system sleep) says 10 minutes have passed; a wrong but steady wall
 * clock changes neither.
 */
const CODE_TTL_MINUTES = 10
const CODE_TTL_MS = CODE_TTL_MINUTES * 60 * 1000
const monotonic = () => performance.now()

/** Short command instead of the full one, wherever the full one-line command would be offered. */
const codeMode = computed(() => app.aitpInstallCodeEnabled && !!snippet.value.command)

/** A generated code is bound to (key id, script kind). */
interface CodeSlot {
  seq: number
  loading: boolean
  code: string | null
  /** monotonic() deadline */
  deadline: number
  /** Wall-clock deadline, also shown as "valid until". */
  expiresAt: number
  error: string
  /** This code replaced an earlier one shown here: say that the earlier one still works. */
  replaced: boolean
}
const slots = ref<Record<string, CodeSlot>>({})
let requestSeq = 0
const slotKey = (keyId: number, kind: InstallCodeKind) => `${keyId}:${kind}`
const current = computed<CodeSlot | undefined>(() => slots.value[slotKey(props.apiKeyId, installCodeKind(shell.value))])

/** The key cannot be used now (expired or switched off): nothing to install. */
const unusable = computed(() => props.keyExpired || props.keyDisabled)

// Another key, a platform change (key moved to another group), or this key became unusable: drop every result
// (an in-flight response then finds no slot and is ignored, so no stale command appears).
watch(
  () => [props.apiKeyId, props.platform] as const,
  () => {
    slots.value = {}
  }
)
watch(unusable, (off) => {
  if (off) slots.value = {}
})

const now = ref(monotonic())
const wallNow = ref(Date.now())
let ticker: number | undefined
let deadlineTimer: number | undefined
let disposed = false
const tick = () => {
  now.value = monotonic()
  wallNow.value = Date.now()
}
/**
 * Backup re-checks while a code is shown (the deadline timer below is the primary one);
 * started by the first code, so the off state runs no timer.
 */
function startTicker(): void {
  if (ticker !== undefined || disposed) return
  ticker = window.setInterval(tick, 5000)
  // Background tabs throttle timers: re-check as soon as the page is visible again.
  document.addEventListener('visibilitychange', tick)
}
function clearDeadlineTimer(): void {
  window.clearTimeout(deadlineTimer)
  deadlineTimer = undefined
}
onBeforeUnmount(() => {
  disposed = true
  window.clearInterval(ticker)
  clearDeadlineTimer()
  document.removeEventListener('visibilitychange', tick)
})

const expired = computed(
  () => !!current.value?.code && (now.value >= current.value.deadline || wallNow.value >= current.value.expiresAt)
)

// One-shot timer at the shown code's earliest deadline, so the command disappears right
// then. Re-armed whenever the shown slot changes (generate, regenerate, shell or key switch)
// or the clocks are refreshed; nothing is armed without a live code.
watchEffect(() => {
  clearDeadlineTimer()
  const slot = current.value
  if (disposed || !slot?.code || expired.value) return
  const delay = Math.min(slot.deadline - monotonic(), slot.expiresAt - Date.now())
  deadlineTimer = window.setTimeout(tick, Math.max(0, Math.ceil(delay)))
})

/** Copy guard: re-read both clocks at click time; an expired command is not copied (and disappears). */
function shortCommandStillValid(): boolean {
  tick()
  return !expired.value
}
const shortCommand = computed(() =>
  current.value?.code && !expired.value ? installCodeCommand(shell.value, window.location.origin, current.value.code) : null
)
const expiresText = computed(() =>
  current.value?.code
    ? new Intl.DateTimeFormat(intlLocale(), { hour: '2-digit', minute: '2-digit', hour12: false }).format(new Date(current.value.expiresAt))
    : ''
)

/** The next step after creating a key: only points at a button or command the panel really shows. */
const nextStep = computed(() => {
  if (!props.supported || unusable.value) return t('keys.createdNextNone')
  const cmd = toolMeta.value.launchCommand
  if (codeMode.value) {
    // Only point at a command that is on screen; otherwise at the button (reopened panel, failed or expired code).
    if (shortCommand.value) return t('keys.createdNextCode', { cmd })
    if (current.value?.loading) return t('keys.createdNextCodeLoading')
    return t('keys.createdNextCodeGenerate', { cmd })
  }
  if (snippet.value.command) return t('keys.createdNext', { cmd })
  return t('keys.createdNextNone')
})

const afterInstallText = computed(() => t(`connect.afterInstall_${effectivePlatform.value}`))

function codeErrorText(e: unknown): string {
  // No definite answer (a reason on a 5xx included): generic; generating again is harmless.
  if (!isRejected(e)) return unknownOutcomeMessage(e, t('connect.codeErrFailed'))
  switch ((e as Partial<ApiError> | undefined)?.reason) {
    case 'AITP_INSTALL_CODE_DISABLED':
      return t('connect.codeErrDisabled')
    case 'AITP_INSTALL_CODE_RATE_LIMITED':
      return rateLimitText(e, t('connect.codeErrRateLimitedCause'), t('connect.codeErrRateLimited'))
    case 'AITP_INSTALL_CODE_BASE_URL_INVALID':
      return t('connect.codeErrBaseUrl')
    case 'AITP_INSTALL_CODE_KEY_UNUSABLE':
      return t('connect.codeErrKey')
    case 'AITP_INSTALL_CODE_PLATFORM_UNSUPPORTED':
      return t('connect.codeErrPlatform')
    default:
      return errorMessage(e, t('connect.codeErrFailed'))
  }
}

async function generate(): Promise<void> {
  if (unusable.value) return
  const keyId = props.apiKeyId
  const requestShell = shell.value
  const key = slotKey(keyId, installCodeKind(requestShell))
  const seq = ++requestSeq
  const startedMono = monotonic()
  const startedWall = Date.now()
  const previous = slots.value[key]
  slots.value = {
    ...slots.value,
    [key]: {
      seq,
      loading: true,
      code: previous?.code ?? null,
      deadline: previous?.deadline ?? 0,
      expiresAt: previous?.expiresAt ?? 0,
      error: '',
      replaced: previous?.replaced ?? false
    }
  }
  // Only the latest request of the same (key, kind), on a still mounted panel, may write its
  // slot; other slots are never touched.
  const stillCurrent = () => !disposed && slots.value[key]?.seq === seq
  try {
    const res = await keysApi.installCode(keyId, requestShell)
    if (!stillCurrent() || unusable.value) return
    if (!isInstallCode(res?.code)) throw new Error('unexpected install code')
    tick()
    startTicker()
    slots.value = {
      ...slots.value,
      [key]: {
        seq,
        loading: false,
        code: res.code,
        deadline: startedMono + CODE_TTL_MS,
        expiresAt: startedWall + CODE_TTL_MS,
        error: '',
        replaced: !!previous?.code || !!previous?.replaced
      }
    }
  } catch (e) {
    if (!stillCurrent()) return
    // A failed regenerate keeps the previous command: it stays valid until it expires.
    const prev = slots.value[key]
    slots.value = {
      ...slots.value,
      [key]: {
        seq,
        loading: false,
        code: prev?.code ?? null,
        deadline: prev?.deadline ?? 0,
        expiresAt: prev?.expiresAt ?? 0,
        error: codeErrorText(e),
        replaced: prev?.replaced ?? false
      }
    }
  }
}

// A just-created key gets its install command without an extra click: once per (key, script kind), only while the
// panel would offer the generate button (codes on, key usable and supported). The switch for codes can arrive after
// the panel opened, and the user can change the shell tab; both are watched. Failures show the usual error and
// button.
watch(
  () => [props.justCreated, codeMode.value, unusable.value, props.supported, props.apiKeyId, shell.value] as const,
  ([created, codes, off, supported, keyId, sh]) => {
    if (!created || !codes || off || !supported) return
    if (!claimAutoInstallCode(slotKey(keyId, installCodeKind(sh)))) return
    void generate()
  },
  { immediate: true }
)
</script>

<template>
  <p
    v-if="justCreated"
    :id="`key-next-${apiKeyId}`"
    tabindex="-1"
    class="mb-4 text-sm font-medium text-ink focus:outline-none"
    data-testid="key-created-next"
  >
    {{ nextStep }}
  </p>
  <p v-if="!supported" class="text-sm text-ink-2" data-testid="connect-unsupported">{{ t('connect.unsupported') }}</p>
  <p v-else-if="keyExpired" class="text-sm text-ink-2" data-testid="connect-expired">{{ t('connect.expired') }}</p>
  <p v-else-if="keyDisabled" class="text-sm text-ink-2" data-testid="connect-disabled">{{ t('connect.disabled') }}</p>
  <div v-else class="space-y-5">
    <p v-if="zeroBalance" class="text-sm text-warn" role="status" data-testid="connect-zero-balance">
      {{ t('connect.zeroBalance', { balance: money(auth.user?.balance) }) }}
      <RouterLink to="/billing">{{ t('connect.zeroBalanceGo') }}</RouterLink>
    </p>
    <div role="tablist" :aria-label="t('connect.shell')" class="flex gap-1 border-b border-rule" data-testid="connect-tabs">
      <button
        v-for="(s, i) in shells"
        :id="`connect-tab-${apiKeyId}-${s.id}`"
        :key="s.id"
        ref="tabButtons"
        type="button"
        role="tab"
        :aria-selected="shell === s.id"
        :aria-controls="`connect-panel-${apiKeyId}`"
        :tabindex="shell === s.id ? 0 : -1"
        class="touch-target -mb-px border-b-2 px-3 py-2 text-sm transition-colors duration-150"
        :class="shell === s.id ? 'border-blue text-blue' : 'border-transparent text-ink-2 hover:text-ink'"
        @click="shell = s.id"
        @keydown="onTabKey($event, i)"
      >
        {{ s.label }}
      </button>
    </div>

    <div :id="`connect-panel-${apiKeyId}`" role="tabpanel" :aria-labelledby="`connect-tab-${apiKeyId}-${shell}`" :tabindex="codeMode || snippet.command ? undefined : 0" class="space-y-5" data-testid="connect-tabpanel">
      <div v-if="codeMode" data-testid="connect-code">
        <h3 class="text-sm font-medium">{{ t('connect.oneLine', { client: CLIENT.displayName, tool: toolMeta.displayName }) }}</h3>
        <p class="mt-1.5 text-xs text-ink-3" data-testid="connect-code-lead">{{ t('connect.codeLead', { minutes: CODE_TTL_MINUTES }) }}</p>

        <div v-if="shortCommand" class="mt-3" data-testid="connect-code-command">
          <div class="flex items-baseline justify-between gap-3">
            <p class="text-xs text-ink-2" data-testid="connect-code-expiry">{{ t('connect.codeExpiresAt', { time: expiresText }) }}</p>
            <CopyButton :value="shortCommand" :guard="shortCommandStillValid" small />
          </div>
          <pre class="mt-2 overflow-x-auto whitespace-pre-wrap break-all rounded border border-rule bg-shell px-3 py-2.5 font-mono text-xs leading-5 text-ink">{{ shortCommand }}</pre>
          <p v-if="current?.replaced" class="mt-2 text-xs text-ink-3" data-testid="connect-code-older">{{ t('connect.codeOlderStillValid') }}</p>
        </div>
        <p v-else-if="expired" class="mt-3 text-sm text-ink-2" data-testid="connect-code-expired">{{ t('connect.codeExpired') }}</p>

        <div class="mt-3">
          <button
            type="button"
            class="btn btn-sm"
            :class="shortCommand ? 'btn-line' : 'btn-primary'"
            :disabled="current?.loading"
            data-testid="connect-code-generate"
            @click="generate"
          >
            {{ current?.loading ? t('connect.codeGenerating') : current?.code ? t('connect.codeRegenerate') : t('connect.codeGenerate') }}
          </button>
        </div>
        <p v-if="current?.error" class="mt-2 text-sm text-seal" role="alert" data-testid="connect-code-error">{{ current.error }}<CommunityLink v-if="needsAdmin(current.error)" kind="admin" /></p>

        <!-- The "Key 已创建" line above already gives the launch command. -->
        <p v-if="!justCreated" class="mt-3 text-sm text-ink" data-testid="connect-after-install">{{ afterInstallText }}</p>
        <p v-else-if="effectivePlatform === 'grok'" class="mt-3 text-xs text-ink-2" data-testid="connect-platform-note">{{ t('connect.grokNote') }}</p>
        <p class="text-xs text-ink-3" :class="justCreated && effectivePlatform !== 'grok' ? 'mt-3' : 'mt-1.5'" data-testid="connect-hint">
          {{ t('connect.oneLineHint', { client: CLIENT.displayName }) }}
          <a :href="CLIENT.repoUrl" target="_blank" rel="noopener noreferrer">{{ t('connect.about', { client: CLIENT.displayName }) }}</a>
          · {{ t('connect.uninstall') }} <code class="font-mono">{{ CLIENT.uninstallCommand }}</code>
        </p>
        <p class="mt-1.5 text-xs text-ink-3" data-testid="connect-coexist">{{ t('connect.coexist') }}</p>

      </div>

      <div v-else-if="snippet.command" data-testid="connect-install">
        <div class="flex items-baseline justify-between gap-3">
          <h3 class="text-sm font-medium">{{ t('connect.oneLine', { client: CLIENT.displayName, tool: toolMeta.displayName }) }}</h3>
          <CopyButton :value="snippet.command" small />
        </div>
        <pre class="mt-2 overflow-x-auto whitespace-pre-wrap break-all rounded border border-rule bg-shell px-3 py-2.5 font-mono text-xs leading-5 text-ink">{{ snippet.command }}</pre>
        <p v-if="!justCreated" class="mt-2 text-sm text-ink" data-testid="connect-after-install">{{ afterInstallText }}</p>
        <p v-else-if="effectivePlatform === 'grok'" class="mt-2 text-xs text-ink-2" data-testid="connect-platform-note">{{ t('connect.grokNote') }}</p>
        <p class="text-xs text-ink-3" :class="justCreated && effectivePlatform !== 'grok' ? 'mt-2' : 'mt-1.5'" data-testid="connect-hint">
          {{ t('connect.oneLineHint', { client: CLIENT.displayName }) }}
          <a :href="CLIENT.repoUrl" target="_blank" rel="noopener noreferrer">{{ t('connect.about', { client: CLIENT.displayName }) }}</a>
          · {{ t('connect.uninstall') }} <code class="font-mono">{{ CLIENT.uninstallCommand }}</code>
        </p>
        <p class="mt-1.5 text-xs text-ink-3" data-testid="connect-coexist">{{ t('connect.coexist') }}</p>
      </div>

      <p v-if="!snippet.command && CLIENT.oneLineInstall" class="text-sm text-ink-2" data-testid="connect-no-oneline">
        <template v-if="snippet.badBaseUrl">{{ t('connect.badBaseUrl') }}<CommunityLink kind="admin" /></template>
        <template v-else>{{ t('connect.noOneLine', { client: CLIENT.displayName }) }}</template>
      </p>
    </div>
  </div>
</template>
