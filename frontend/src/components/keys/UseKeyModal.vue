<template>
  <BaseDialog
    :show="show"
    :title="t('keys.useKeyModal.title')"
    width="wide"
    @close="emit('close')"
  >
    <div class="space-y-4">
      <div v-if="newlyCreated && showShellTabs" class="rounded-xl border border-emerald-200 bg-emerald-50 p-4 dark:border-emerald-800 dark:bg-emerald-900/20" role="status">
        <p class="font-semibold text-emerald-800 dark:text-emerald-200">{{ t('keys.useKeyModal.createdTitle') }}</p>
        <p class="mt-1 text-sm text-emerald-700 dark:text-emerald-300">{{ t('keys.useKeyModal.createdHint') }}</p>
      </div>
      <!-- No Group Assigned Warning -->
      <div v-if="!platform" class="flex items-start gap-3 p-4 rounded-lg bg-yellow-50 dark:bg-yellow-900/20 border border-yellow-200 dark:border-yellow-800">
        <svg class="w-5 h-5 text-yellow-500 flex-shrink-0 mt-0.5" fill="none" stroke="currentColor" viewBox="0 0 24 24" stroke-width="1.5">
          <path stroke-linecap="round" stroke-linejoin="round" d="M12 9v3.75m-9.303 3.376c-.866 1.5.217 3.374 1.948 3.374h14.71c1.73 0 2.813-1.874 1.948-3.374L13.949 3.378c-.866-1.5-3.032-1.5-3.898 0L2.697 16.126zM12 15.75h.007v.008H12v-.008z" />
        </svg>
        <div>
          <p class="text-sm font-medium text-yellow-800 dark:text-yellow-200">
            {{ t('keys.useKeyModal.noGroupTitle') }}
          </p>
          <p class="text-sm text-yellow-700 dark:text-yellow-300 mt-1">
            {{ t('keys.useKeyModal.noGroupDescription') }}
          </p>
        </div>
      </div>

      <!-- Retired / unknown platform: no setup instructions -->
      <div
        v-else-if="!platformSupported"
        data-testid="retired-platform-notice"
        class="flex items-start gap-3 rounded-lg border border-gray-200 bg-gray-50 p-4 text-sm text-gray-700 dark:border-dark-600 dark:bg-dark-800 dark:text-gray-300"
      >
        <Icon name="infoCircle" size="md" class="mt-0.5 flex-shrink-0 text-gray-400" />
        <p>{{ t('keys.useKeyModal.retiredPlatform') }}</p>
      </div>

      <!-- Platform-specific content -->
      <template v-else>
        <!-- Description -->
        <p class="text-sm text-gray-600 dark:text-gray-400">
          {{ platformDescription }}
        </p>

        <ol v-if="showShellTabs" class="flex flex-wrap gap-x-5 gap-y-2 rounded-xl bg-gray-50 px-4 py-3 text-sm font-semibold dark:bg-dark-800">
          <li>1. {{ t('keys.useKeyModal.steps.copy') }}</li>
          <li>2. {{ t('keys.useKeyModal.steps.run') }}</li>
          <li>3. {{ t('keys.useKeyModal.steps.start') }}</li>
        </ol>

        <div v-if="availableEndpoints.length" class="flex flex-col gap-1.5 sm:flex-row sm:items-center sm:gap-3">
          <label for="api-endpoint" class="text-sm font-medium text-gray-700 dark:text-gray-300">
            {{ t('keys.useKeyModal.endpointLabel') }}
          </label>
          <select id="api-endpoint" v-model="selectedEndpointId" class="input min-w-0 flex-1 font-mono text-sm sm:max-w-xl">
            <option v-for="endpoint in availableEndpoints" :key="endpoint.id" :value="endpoint.id">
              {{ endpoint.name }} — {{ endpoint.url }}
            </option>
          </select>
          <button type="button" class="btn btn-secondary btn-sm" @click="chooseRandomEndpoint">
            {{ t('keys.useKeyModal.randomEndpoint') }}
          </button>
        </div>
        <p v-if="selectedEndpoint" class="text-xs text-gray-500 dark:text-gray-400">
          {{ t('keys.useKeyModal.endpointHint', { url: selectedEndpoint.url }) }}
        </p>

        <!-- Client Tabs -->
        <div v-if="clientTabs.length" class="border-b border-gray-200 dark:border-dark-700">
          <nav class="-mb-px flex space-x-6" aria-label="Client">
            <button
              v-for="tab in clientTabs"
              :key="tab.id"
              @click="activeClientTab = tab.id"
              :class="[
                'whitespace-nowrap py-2.5 px-1 border-b-2 font-medium text-sm transition-colors',
                activeClientTab === tab.id
                  ? 'border-primary-500 text-primary-600 dark:text-primary-400'
                  : 'border-transparent text-gray-500 hover:text-gray-700 hover:border-gray-300 dark:text-gray-400 dark:hover:text-gray-300'
              ]"
            >
              <span class="flex items-center gap-2">
                <component :is="tab.icon" class="w-4 h-4" />
                {{ tab.label }}
              </span>
            </button>
          </nav>
        </div>

        <!-- OS/Shell Tabs -->
        <div v-if="showShellTabs" class="border-b border-gray-200 dark:border-dark-700">
          <nav class="-mb-px flex space-x-4" aria-label="Tabs">
            <button
              v-for="tab in currentTabs"
              :key="tab.id"
              @click="activeTab = tab.id"
              :class="[
                'whitespace-nowrap py-2.5 px-1 border-b-2 font-medium text-sm transition-colors',
                activeTab === tab.id
                  ? 'border-primary-500 text-primary-600 dark:text-primary-400'
                  : 'border-transparent text-gray-500 hover:text-gray-700 hover:border-gray-300 dark:text-gray-400 dark:hover:text-gray-300'
              ]"
            >
              <span class="flex items-center gap-2">
                <component :is="tab.icon" class="w-4 h-4" />
                {{ tab.label }}
              </span>
            </button>
          </nav>
        </div>

        <div
          v-if="isAntigravityInvalidEndpoint"
          data-testid="antigravity-invalid-endpoint"
          class="flex items-start gap-3 rounded-lg border border-amber-200 bg-amber-50 p-4 text-sm text-amber-800 dark:border-amber-800 dark:bg-amber-900/20 dark:text-amber-300"
        >
          <Icon name="exclamationCircle" size="md" class="mt-0.5 flex-shrink-0 text-amber-500" />
          <p>{{ t('keys.useKeyModal.antigravity.invalidEndpoint') }}</p>
        </div>

        <div
          v-else-if="isGrokInvalidEndpoint"
          data-testid="grok-invalid-endpoint"
          class="flex items-start gap-3 rounded-lg border border-amber-200 bg-amber-50 p-4 text-sm text-amber-800 dark:border-amber-800 dark:bg-amber-900/20 dark:text-amber-300"
        >
          <Icon name="exclamationCircle" size="md" class="mt-0.5 flex-shrink-0 text-amber-500" />
          <p>{{ t('keys.useKeyModal.grok.invalidEndpoint') }}</p>
        </div>

        <p v-if="showShellTabs" class="text-sm text-gray-600 dark:text-gray-400">
          {{ t('keys.useKeyModal.steps.runHint', { terminal: terminalName }) }}
        </p>

        <!-- Code Blocks (Stacked for multi-file platforms) -->
        <div class="space-y-4" data-tour="key-setup-command">
          <div
            v-for="(file, index) in currentFiles"
            :key="index"
            class="relative"
          >
            <!-- File Hint (if exists) -->
            <p v-if="file.hint" class="text-xs text-amber-600 dark:text-amber-400 mb-1.5 flex items-center gap-1">
              <Icon name="exclamationCircle" size="sm" class="flex-shrink-0" />
              {{ file.hint }}
            </p>
            <div class="bg-gray-900 dark:bg-dark-900 rounded-xl overflow-hidden">
              <!-- Code Header -->
              <div class="flex items-center justify-between px-4 py-2 bg-gray-800 dark:bg-dark-800 border-b border-gray-700 dark:border-dark-700">
                <span class="text-xs text-gray-400 font-mono">{{ file.path }}</span>
                <button
                  type="button"
                  @click="copyCommand(file.content, `setup-${index}`)"
                  class="flex items-center gap-1.5 px-2.5 py-1 text-xs font-medium rounded-lg transition-colors"
                  :class="copiedCommand === `setup-${index}`
                    ? 'bg-green-500/20 text-green-400'
                    : hasManagedLaunch ? 'bg-primary-600 text-white hover:bg-primary-500' : 'bg-gray-700 hover:bg-gray-600 text-gray-300 hover:text-white'"
                >
                  <svg v-if="copiedCommand === `setup-${index}`" class="w-3.5 h-3.5" fill="none" stroke="currentColor" viewBox="0 0 24 24" stroke-width="2">
                    <path stroke-linecap="round" stroke-linejoin="round" d="M5 13l4 4L19 7" />
                  </svg>
                  <svg v-else class="w-3.5 h-3.5" fill="none" stroke="currentColor" viewBox="0 0 24 24" stroke-width="1.5">
                    <path stroke-linecap="round" stroke-linejoin="round" d="M15.666 3.888A2.25 2.25 0 0013.5 2.25h-3c-1.03 0-1.9.693-2.166 1.638m7.332 0c.055.194.084.4.084.612v0a.75.75 0 01-.75.75H9a.75.75 0 01-.75-.75v0c0-.212.03-.418.084-.612m7.332 0c.646.049 1.288.11 1.927.184 1.1.128 1.907 1.077 1.907 2.185V19.5a2.25 2.25 0 01-2.25 2.25H6.75A2.25 2.25 0 014.5 19.5V6.257c0-1.108.806-2.057 1.907-2.185a48.208 48.208 0 011.927-.184" />
                  </svg>
                  {{ copiedCommand === `setup-${index}` ? t('keys.useKeyModal.copied') : t(hasManagedLaunch ? 'keys.useKeyModal.copySetup' : 'keys.useKeyModal.copy') }}
                </button>
              </div>
              <!-- Code Content -->
              <pre class="p-4 text-sm font-mono text-gray-100 overflow-x-auto"><code v-text="file.content"></code></pre>
            </div>
          </div>
        </div>

        <section v-if="hasManagedLaunch" data-testid="client-launch" class="space-y-3 rounded-xl bg-gray-50 p-4 dark:bg-dark-800">
          <h4 class="text-sm font-semibold text-gray-900 dark:text-white">{{ t('keys.useKeyModal.launch.title') }}</h4>
          <ul class="space-y-2 text-sm">
            <li v-for="entry in launchCommands" :key="entry.command" class="flex flex-wrap items-center gap-2">
              <span class="w-14 shrink-0 text-gray-600 dark:text-gray-400">{{ entry.label }}</span>
              <code class="rounded bg-white px-2 py-1 font-mono text-gray-900 dark:bg-dark-700 dark:text-gray-100">{{ entry.command }}</code>
              <button
                type="button"
                :aria-label="t('keys.useKeyModal.launch.copy', { command: entry.command })"
                :data-launch-command="entry.command"
                class="btn btn-secondary btn-sm"
                @click="copyCommand(entry.command, entry.command)"
              >
                <Icon :name="copiedCommand === entry.command ? 'check' : 'clipboard'" size="sm" />
                {{ t(copiedCommand === entry.command ? 'keys.useKeyModal.copied' : 'keys.useKeyModal.copy') }}
              </button>
            </li>
            <li v-if="!isAntigravityActive && !isGrokActive" class="flex items-start gap-2">
              <span class="w-14 shrink-0 text-gray-600 dark:text-gray-400">VSCode</span>
              <p>{{ t(platform === 'anthropic' ? 'keys.useKeyModal.launch.claudeVscode' : 'keys.useKeyModal.launch.codexVscode') }}</p>
            </li>
          </ul>
          <div v-if="platform === 'anthropic'" class="flex flex-wrap items-center gap-2 text-xs text-gray-500 dark:text-gray-400">
            <span>{{ t('keys.useKeyModal.launch.claudeRecoveryHint') }}</span>
            <code class="font-mono">saiai claude</code>
            <button
              type="button"
              :aria-label="t('keys.useKeyModal.launch.copy', { command: 'saiai claude' })"
              data-launch-command="saiai claude"
              class="btn btn-secondary btn-sm"
              @click="copyCommand('saiai claude', 'saiai claude')"
            >
              <Icon :name="copiedCommand === 'saiai claude' ? 'check' : 'clipboard'" size="sm" />
              {{ t(copiedCommand === 'saiai claude' ? 'keys.useKeyModal.copied' : 'keys.useKeyModal.copy') }}
            </button>
          </div>
          <p v-else-if="isAntigravityActive" class="text-xs text-gray-500 dark:text-gray-400">{{ t('keys.useKeyModal.launch.antigravityHint') }}</p>
          <p v-else-if="isGrokActive" class="text-xs text-gray-500 dark:text-gray-400">{{ t('keys.useKeyModal.launch.grokHint') }}</p>
          <p v-else class="text-xs text-gray-500 dark:text-gray-400">{{ t('keys.useKeyModal.launch.desktopHint') }}</p>
        </section>

        <!-- Usage Note -->
        <div v-if="showPlatformNote" class="flex items-start gap-3 p-3 rounded-lg bg-blue-50 dark:bg-blue-900/20 border border-blue-100 dark:border-blue-800">
          <Icon name="infoCircle" size="md" class="text-blue-500 flex-shrink-0 mt-0.5" />
          <p class="text-sm text-blue-700 dark:text-blue-300">
            {{ platformNote }}
          </p>
        </div>

        <details v-if="hasManagedLaunch" ref="configurationDetails" class="text-xs text-gray-500 dark:text-gray-400">
          <summary class="cursor-pointer py-1">{{ t('keys.useKeyModal.detailsTitle') }}</summary>
          <div class="mt-2 space-y-2">
            <template v-if="platform === 'anthropic'">
              <p>{{ t('keys.useKeyModal.saiaiCliDetails') }}</p>
              <p>{{ t('keys.useKeyModal.proxyManagement') }}</p>
              <p>{{ t('keys.useKeyModal.launch.claudeRecoveryDetails') }}</p>
            </template>
            <p v-else-if="isAntigravityActive">{{ t('keys.useKeyModal.antigravity.saiaiCliDetails') }}</p>
            <p v-else-if="isGrokActive">{{ t('keys.useKeyModal.grok.saiaiCliDetails') }}</p>
            <p v-else>{{ t('keys.useKeyModal.openai.saiaiCliDetails') }}</p>
          </div>
        </details>
      </template>
    </div>

    <template #footer>
      <div class="flex justify-end">
        <button
          @click="emit('close')"
          class="btn btn-secondary"
        >
          {{ t('common.close') }}
        </button>
      </div>
    </template>
  </BaseDialog>
</template>

<script setup lang="ts">
import { ref, computed, h, watch, onUnmounted, type Component } from 'vue'
import { useI18n } from 'vue-i18n'
import BaseDialog from '@/components/common/BaseDialog.vue'
import Icon from '@/components/icons/Icon.vue'
import { useClipboard } from '@/composables/useClipboard'
import type { APIEndpoint, PlatformValue } from '@/types'
import { isSupportedPlatform } from '@/utils/platforms'

interface Props {
  show: boolean
  apiKey: string
  baseUrl: string
  apiEndpoints?: APIEndpoint[]
  /** The key's group platform as read back; retired / unknown platforms get no setup instructions. */
  platform: PlatformValue | null
  /** Explicit fail-closed gate for Antigravity one-click setup. */
  antigravityEnabled?: boolean
  /** Explicit fail-closed gate for Grok one-click setup. */
  grokEnabled?: boolean
  newlyCreated?: boolean
}

interface Emits {
  (e: 'close'): void
}

interface TabConfig {
  id: string
  label: string
  icon: Component
}

interface FileConfig {
  path: string
  content: string
  hint?: string  // Optional hint message for this file
}

const props = withDefaults(defineProps<Props>(), {
  antigravityEnabled: false,
  grokEnabled: false
})
const emit = defineEmits<Emits>()

const { t } = useI18n()
const { copyToClipboard: clipboardCopy } = useClipboard()

const copiedCommand = ref<string | null>(null)
const configurationDetails = ref<HTMLDetailsElement | null>(null)
let copyFeedbackTimer: ReturnType<typeof setTimeout> | undefined
let copyRequest = 0
const selectedEndpointId = ref('')
const activeTab = ref<string>(getDefaultShellTab())
const activeClientTab = ref<string>('claude')

function getDefaultShellTab() {
  return /Windows/i.test(navigator.userAgent) || /^Win(32|64|CE)$/i.test(navigator.platform)
    ? 'powershell'
    : 'unix'
}

const terminalName = computed(() => activeTab.value === 'powershell'
  ? 'PowerShell'
  : activeTab.value === 'cmd' ? 'Windows CMD' : t('keys.useKeyModal.terminal'))

const availableEndpoints = computed(() => (props.apiEndpoints || []).filter((endpoint) => endpoint.enabled && endpoint.url))
const selectedEndpoint = computed(() => availableEndpoints.value.find((endpoint) => endpoint.id === selectedEndpointId.value) || null)
const effectiveBaseUrl = computed(() => selectedEndpoint.value?.url || props.baseUrl || window.location.origin)

const chooseRandomEndpoint = () => {
  const endpoints = availableEndpoints.value
  selectedEndpointId.value = endpoints.length
    ? endpoints[Math.floor(Math.random() * endpoints.length)].id
    : ''
}

watch(() => props.show, (show) => {
  if (show) {
    activeTab.value = getDefaultShellTab()
    chooseRandomEndpoint()
  }
}, { immediate: true })

watch([() => props.show, () => props.apiKey, () => props.platform, () => props.antigravityEnabled, () => props.grokEnabled], () => {
  resetCopyFeedback()
  if (configurationDetails.value) configurationDetails.value.open = false
})

watch([effectiveBaseUrl, activeTab], resetCopyFeedback)
onUnmounted(resetCopyFeedback)

watch(availableEndpoints, (endpoints) => {
  if (endpoints.length === 0) {
    selectedEndpointId.value = ''
  } else if (!endpoints.some((endpoint) => endpoint.id === selectedEndpointId.value)) {
    chooseRandomEndpoint()
  }
})

const isAntigravityActive = computed(() => props.platform === 'antigravity' && props.antigravityEnabled === true)
const isGrokActive = computed(() => props.platform === 'grok' && props.grokEnabled === true)
const strictRawBaseUrl = computed(() =>
  (selectedEndpoint.value?.url || props.baseUrl || '').trim()
)

const IPV4_PATTERN = /^(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})$/
const RFC1123_HOST_PATTERN =
  /^[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?(?:\.[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?)*$/

function isIPv4Address(hostname: string): boolean {
  const match = IPV4_PATTERN.exec(hostname)
  if (!match) return false
  return match.slice(1).every((octet) => Number(octet) >= 0 && Number(octet) <= 255)
}

function isLoopbackHost(hostname: string): boolean {
  const normalized = hostname.toLowerCase()
  return (
    normalized === 'localhost' ||
    normalized === '127.0.0.1' ||
    normalized === '[::1]' ||
    normalized === '::1'
  )
}

function isAllowedAntigravityHost(hostname: string): boolean {
  if (!hostname) return false
  const normalized = hostname.toLowerCase()
  if (normalized === '[::1]' || normalized === '::1') return true
  if (IPV4_PATTERN.test(hostname)) return isIPv4Address(hostname)
  return hostname.length <= 253 && RFC1123_HOST_PATTERN.test(hostname)
}

function getAntigravityGatewayOrigin(rawUrl: string): string | null {
  const trimmed = rawUrl.trim()
  if (!trimmed) return null
  let parsed: URL
  try {
    parsed = new URL(trimmed)
  } catch {
    return null
  }
  const protocolAllowed =
    parsed.protocol === 'https:' ||
    (parsed.protocol === 'http:' && isLoopbackHost(parsed.hostname))
  if (!protocolAllowed) return null
  if (!isAllowedAntigravityHost(parsed.hostname)) return null
  if (parsed.port !== '') {
    if (!/^\d{1,5}$/.test(parsed.port)) return null
    const portNum = Number(parsed.port)
    if (portNum < 1 || portNum > 65535) return null
  }
  if (parsed.username !== '' || parsed.password !== '') return null
  if (parsed.search !== '' || parsed.hash !== '') return null
  if (parsed.pathname !== '' && parsed.pathname !== '/' && parsed.pathname !== '/v1' && parsed.pathname !== '/v1/') {
    return null
  }
  return parsed.origin
}

const antigravityGatewayOrigin = computed(() =>
  isAntigravityActive.value ? getAntigravityGatewayOrigin(strictRawBaseUrl.value) : null
)
const isAntigravityInvalidEndpoint = computed(
  () => isAntigravityActive.value && antigravityGatewayOrigin.value === null
)
const grokGatewayOrigin = computed(() =>
  isGrokActive.value ? getAntigravityGatewayOrigin(strictRawBaseUrl.value) : null
)
const isGrokInvalidEndpoint = computed(
  () => isGrokActive.value && grokGatewayOrigin.value === null
)

// Reset tabs when platform changes
const defaultClientTab = computed(() => {
  switch (props.platform) {
    case 'openai':
      return 'codex'
    case 'anthropic':
      return 'claude'
    case 'antigravity':
      return isAntigravityActive.value ? 'antigravity' : 'unsupported'
    case 'grok':
      return isGrokActive.value ? 'grok' : 'unsupported'
    default:
      return 'unsupported'
  }
})

const hasManagedLaunch = computed(
  () =>
    (props.platform === 'anthropic' || props.platform === 'openai' || isAntigravityActive.value || isGrokActive.value) &&
    !isAntigravityInvalidEndpoint.value &&
    !isGrokInvalidEndpoint.value
)
const launchCommands = computed(() => {
  if (props.platform === 'anthropic') {
    return [{ label: t('keys.useKeyModal.launch.terminal'), command: 'claude' }]
  }
  if (props.platform === 'openai') {
    return [
      { label: t('keys.useKeyModal.launch.terminal'), command: 'saiai codex' },
      { label: t('keys.useKeyModal.launch.desktop'), command: 'saiai desktop codex' }
    ]
  }
  if (isAntigravityActive.value) {
    return [
      { label: t('keys.useKeyModal.launch.terminal'), command: 'agy' },
      { label: t('keys.useKeyModal.launch.direct'), command: 'saiai agy' }
    ]
  }
  if (isGrokActive.value) {
    return [
      { label: t('keys.useKeyModal.launch.terminal'), command: 'grok' },
      { label: t('keys.useKeyModal.launch.direct'), command: 'saiai grok' }
    ]
  }
  return []
})

watch([() => props.platform, () => props.antigravityEnabled, () => props.grokEnabled], () => {
  activeTab.value = getDefaultShellTab()
  activeClientTab.value = defaultClientTab.value
}, { immediate: true })

// Reset shell tab when client changes
watch(activeClientTab, () => {
  activeTab.value = getDefaultShellTab()
})

// Icon components
const AppleIcon = {
  render() {
    return h('svg', {
      fill: 'currentColor',
      viewBox: '0 0 24 24',
      class: 'w-4 h-4'
    }, [
      h('path', { d: 'M18.71 19.5c-.83 1.24-1.71 2.45-3.05 2.47-1.34.03-1.77-.79-3.29-.79-1.53 0-2 .77-3.27.82-1.31.05-2.3-1.32-3.14-2.53C4.25 17 2.94 12.45 4.7 9.39c.87-1.52 2.43-2.48 4.12-2.51 1.28-.02 2.5.87 3.29.87.78 0 2.26-1.07 3.81-.91.65.03 2.47.26 3.64 1.98-.09.06-2.17 1.28-2.15 3.81.03 3.02 2.65 4.03 2.68 4.04-.03.07-.42 1.44-1.38 2.83M13 3.5c.73-.83 1.94-1.46 2.94-1.5.13 1.17-.34 2.35-1.04 3.19-.69.85-1.83 1.51-2.95 1.42-.15-1.15.41-2.35 1.05-3.11z' })
    ])
  }
}

const WindowsIcon = {
  render() {
    return h('svg', {
      fill: 'currentColor',
      viewBox: '0 0 24 24',
      class: 'w-4 h-4'
    }, [
      h('path', { d: 'M3 12V6.75l6-1.32v6.48L3 12zm17-9v8.75l-10 .15V5.21L20 3zM3 13l6 .09v6.81l-6-1.15V13zm7 .25l10 .15V21l-10-1.91v-5.84z' })
    ])
  }
}

// Terminal icon for Claude Code
const TerminalIcon = {
  render() {
    return h('svg', {
      fill: 'none',
      stroke: 'currentColor',
      viewBox: '0 0 24 24',
      'stroke-width': '1.5',
      class: 'w-4 h-4'
    }, [
      h('path', {
        'stroke-linecap': 'round',
        'stroke-linejoin': 'round',
        d: 'm6.75 7.5 3 2.25-3 2.25m4.5 0h3m-9 8.25h13.5A2.25 2.25 0 0 0 21 17.25V6.75A2.25 2.25 0 0 0 18.75 4.5H5.25A2.25 2.25 0 0 0 3 6.75v10.5A2.25 2.25 0 0 0 5.25 20.25Z'
      })
    ])
  }
}

const clientTabs = computed((): TabConfig[] => {
  if (!props.platform) return []
  switch (props.platform) {
    case 'openai':
      return [{ id: 'codex', label: t('keys.useKeyModal.cliTabs.codexCli'), icon: TerminalIcon }]
    case 'anthropic':
      return [{ id: 'claude', label: t('keys.useKeyModal.cliTabs.claudeCode'), icon: TerminalIcon }]
    case 'antigravity':
      return isAntigravityActive.value
        ? [{ id: 'antigravity', label: t('keys.useKeyModal.cliTabs.antigravityCli'), icon: TerminalIcon }]
        : []
    case 'grok':
      return isGrokActive.value
        ? [{ id: 'grok', label: t('keys.useKeyModal.cliTabs.grokCli'), icon: TerminalIcon }]
        : []
    default:
      return []
  }
})

// Shell tabs (3 types for environment variable based configs)
const shellTabs: TabConfig[] = [
  { id: 'unix', label: 'macOS / Linux', icon: AppleIcon },
  { id: 'cmd', label: 'Windows CMD', icon: WindowsIcon },
  { id: 'powershell', label: 'PowerShell', icon: WindowsIcon }
]

const showShellTabs = computed(
  () => clientTabs.value.length > 0 && !isAntigravityInvalidEndpoint.value && !isGrokInvalidEndpoint.value
)

const currentTabs = computed(() => {
  if (!showShellTabs.value) return []
  return shellTabs
})

const platformDescription = computed(() => {
  switch (props.platform) {
    case 'openai':
      return t('keys.useKeyModal.openai.description')
    case 'anthropic':
      return t('keys.useKeyModal.description')
    case 'antigravity':
      return isAntigravityActive.value ? t('keys.useKeyModal.antigravity.description') : ''
    case 'grok':
      return isGrokActive.value ? t('keys.useKeyModal.grok.description') : ''
    default:
      return ''
  }
})

const platformNote = computed(() => {
  switch (props.platform) {
    case 'openai':
      return t('keys.useKeyModal.openai.note')
    case 'anthropic':
      return t('keys.useKeyModal.note')
    case 'antigravity':
      return isAntigravityActive.value ? t('keys.useKeyModal.antigravity.note') : ''
    case 'grok':
      return isGrokActive.value ? t('keys.useKeyModal.grok.note') : ''
    default:
      return ''
  }
})

const platformSupported = computed(
  () => isSupportedPlatform(props.platform) || isAntigravityActive.value || isGrokActive.value
)
const showPlatformNote = computed(() => true)

const getCliBase = (baseUrl: string) => {
  try {
    return new URL(baseUrl, window.location.origin).origin
  } catch {
    return window.location.origin
  }
}

const getGatewayRoot = (baseUrl: string) => {
  try {
    const parsed = new URL(baseUrl, window.location.origin)
    const withoutTrailingSlash = parsed.pathname.replace(/\/+$/, '')
    parsed.pathname = withoutTrailingSlash.replace(/\/v1$/, '') || '/'
    return parsed.href.replace(/\/$/, '')
  } catch {
    return baseUrl.replace(/\/+$/, '').replace(/\/v1$/, '') || window.location.origin
  }
}

const getCodexBaseUrl = (baseUrl: string) => {
  try {
    const parsed = new URL(baseUrl, window.location.origin)
    const path = parsed.pathname.replace(/\/+$/, '')
    parsed.pathname = path.endsWith('/v1') ? (path || '/v1') : `${path || ''}/v1`
    return parsed.href.replace(/\/$/, '')
  } catch {
    const normalized = baseUrl.replace(/\/+$/, '')
    return normalized.endsWith('/v1') ? normalized : `${normalized}/v1`
  }
}

const shellSingleQuote = (value: string) => `'${value.replace(/'/g, "'\\''")}'`
const powershellSingleQuote = (value: string) => `'${value.replace(/'/g, "''")}'`
const shellCliBootstrap = (cliBase: string, args: string) => {
  return args
    ? `curl -fsSL ${cliBase}/saiai-cli/setup.sh | bash -s -- ${args}`
    : `curl -fsSL ${cliBase}/saiai-cli/setup.sh | bash`
}
const powershellCliBootstrap = (cliBase: string, args: string) => {
  return `irm ${cliBase}/saiai-cli/setup.ps1 | iex; Invoke-Saiai ${args}`
}
const cmdCliBootstrap = (cliBase: string, args: string) =>
  `powershell -NoProfile -ExecutionPolicy Bypass -Command "${powershellCliBootstrap(cliBase, args)}"`
const powershellCodexBootstrap = (cliBase: string, args: string) =>
  `irm ${cliBase}/saiai-cli/setup.ps1 | iex; Invoke-Saiai ${args}`
const cmdCodexBootstrap = (cliBase: string, args: string) =>
  `powershell -NoProfile -ExecutionPolicy Bypass -Command "${powershellCodexBootstrap(cliBase, args)}"`

// Generate file configs based on platform and active tab
const currentFiles = computed((): FileConfig[] => {
  const baseUrl = effectiveBaseUrl.value
  const apiKey = props.apiKey

  switch (props.platform) {
    case 'openai':
      return generateCodexCliFiles(baseUrl, apiKey)
    case 'anthropic':
      return generateClaudeCodeFiles(getGatewayRoot(baseUrl), apiKey)
    case 'antigravity':
      if (!isAntigravityActive.value || !antigravityGatewayOrigin.value) {
        return []
      }
      return generateAntigravityFiles(antigravityGatewayOrigin.value, apiKey)
    case 'grok':
      if (!isGrokActive.value || !grokGatewayOrigin.value) {
        return []
      }
      return generateGrokFiles(grokGatewayOrigin.value, apiKey)
    default:
      return []
  }
})

function generateAntigravityFiles(origin: string, apiKey: string): FileConfig[] {
  return generateShimmedProxyFiles(origin, apiKey, 'init-antigravity', t('keys.useKeyModal.antigravity.saiaiCliHint'))
}

function generateGrokFiles(origin: string, apiKey: string): FileConfig[] {
  return generateShimmedProxyFiles(origin, apiKey, 'init-grok', t('keys.useKeyModal.grok.saiaiCliHint'))
}

function generateShimmedProxyFiles(
  origin: string,
  apiKey: string,
  initCommand: 'init-antigravity' | 'init-grok',
  hint: string
): FileConfig[] {
  const unixSetupUrl = shellSingleQuote(`${origin}/saiai-cli/setup.sh`)
  const psSetupUrl = powershellSingleQuote(`${origin}/saiai-cli/setup.ps1`)
  const unixArgs = `${initCommand} ${shellSingleQuote(origin)} ${shellSingleQuote(apiKey)}`
  const psArgs = `${initCommand} ${powershellSingleQuote(origin)} ${powershellSingleQuote(apiKey)}`
  const psCommand = `irm ${psSetupUrl} | iex; Invoke-Saiai ${psArgs}`
  let path: string
  let content: string

  switch (activeTab.value) {
    case 'unix':
      path = 'Terminal'
      content = `curl -fsSL ${unixSetupUrl} | bash -s -- ${unixArgs} && { export PATH="\${SAIAI_HOME:-\$HOME/.saiai}/shims:\$PATH"; hash -r 2>/dev/null || true; }`
      break
    case 'cmd':
      path = 'Command Prompt'
      content = `powershell -NoProfile -ExecutionPolicy Bypass -Command "${psCommand}" && set "PATH=%USERPROFILE%\\.saiai\\shims;%PATH%"`
      break
    case 'powershell':
      path = 'PowerShell'
      content = psCommand
      break
    default:
      path = 'Terminal'
      content = ''
  }

  return [{ path, content, hint }]
}

function generateClaudeCodeFiles(baseUrl: string, apiKey: string): FileConfig[] {
  const cliBase = getCliBase(baseUrl)
  let path: string
  let content: string

  switch (activeTab.value) {
    case 'unix':
      path = 'Terminal'
      content = shellCliBootstrap(cliBase, `${shellSingleQuote(baseUrl)} ${shellSingleQuote(apiKey)}`)
      break
    case 'cmd':
      path = 'Command Prompt'
      content = cmdCliBootstrap(cliBase, `${powershellSingleQuote(baseUrl)} ${powershellSingleQuote(apiKey)}`)
      break
    case 'powershell':
      path = 'PowerShell'
      content = powershellCliBootstrap(cliBase, `${powershellSingleQuote(baseUrl)} ${powershellSingleQuote(apiKey)}`)
      break
    default:
      path = 'Terminal'
      content = ''
  }

  return [{ path, content, hint: t('keys.useKeyModal.saiaiCliHint') }]
}

function generateCodexCliFiles(baseUrl: string, apiKey: string): FileConfig[] {
  const cliBase = getCliBase(baseUrl)
  const codexBaseUrl = getCodexBaseUrl(baseUrl)
  const codexArguments = `init-codex ${shellSingleQuote(codexBaseUrl)} ${shellSingleQuote(apiKey)}`
  const powershellCodexArguments = `init-codex ${powershellSingleQuote(codexBaseUrl)} ${powershellSingleQuote(apiKey)}`
  let path: string
  let content: string

  switch (activeTab.value) {
    case 'unix':
      path = 'Terminal'
      content = shellCliBootstrap(cliBase, codexArguments)
      break
    case 'cmd':
      path = 'Command Prompt'
      content = cmdCodexBootstrap(cliBase, powershellCodexArguments)
      break
    case 'powershell':
      path = 'PowerShell'
      content = powershellCodexBootstrap(cliBase, powershellCodexArguments)
      break
    default:
      path = 'Terminal'
      content = ''
  }

  return [{ path, content, hint: t('keys.useKeyModal.openai.saiaiCliHint') }]
}

function resetCopyFeedback() {
  copyRequest += 1
  clearTimeout(copyFeedbackTimer)
  copiedCommand.value = null
}

const copyCommand = async (content: string, feedbackId: string) => {
  resetCopyFeedback()
  const request = copyRequest
  const success = await clipboardCopy(content, t('keys.useKeyModal.copied'))
  if (!success || !props.show || request !== copyRequest) return
  copiedCommand.value = feedbackId
  copyFeedbackTimer = setTimeout(() => {
    copiedCommand.value = null
  }, 2000)
}
</script>
