<template>
  <section class="card" data-testid="grok-switches-settings">
    <div class="flex flex-wrap items-start justify-between gap-3 border-b border-gray-100 px-6 py-4 dark:border-dark-700">
      <div>
        <h2 class="text-lg font-semibold text-gray-900 dark:text-white">
          {{ t('admin.settings.grokSwitches.title') }}
        </h2>
        <p class="mt-1 text-sm text-gray-500 dark:text-gray-400">
          {{ t('admin.settings.grokSwitches.description') }}
        </p>
      </div>
      <button
        type="button"
        class="btn btn-secondary btn-sm"
        data-testid="grok-switches-reload"
        :disabled="saving || loading"
        @click="handleReloadClick"
      >
        {{ t('admin.settings.grokSwitches.reload') }}
      </button>
    </div>

    <div class="space-y-4 p-6">
      <p v-if="loading" role="status" class="text-sm text-gray-500 dark:text-gray-400">
        {{ t('common.loading') }}
      </p>

      <div v-else-if="loadFailed" class="space-y-3" data-testid="grok-switches-load-failed">
        <p role="alert" class="text-sm text-red-600 dark:text-red-400">
          {{ t('admin.settings.grokSwitches.loadFailed') }}
        </p>
        <p v-if="missingKeys.length > 0" class="text-xs text-gray-500 dark:text-gray-400">
          {{ t('admin.settings.grokSwitches.missingKeys', { keys: missingKeys.join(', ') }) }}
        </p>
        <button
          type="button"
          class="btn btn-secondary btn-sm"
          data-testid="grok-switches-retry"
          @click="load"
        >
          {{ t('admin.settings.grokSwitches.retry') }}
        </button>
      </div>

      <template v-else-if="stored && effective && draft">
        <div
          v-if="saveUnknown"
          role="alert"
          data-testid="grok-switches-save-unknown"
          class="rounded-lg border border-red-200 bg-red-50 p-3 text-sm text-red-700 dark:border-red-800 dark:bg-red-900/20 dark:text-red-300"
        >
          {{ t('admin.settings.grokSwitches.saveUnknownWarning') }}
        </div>

        <div class="divide-y divide-gray-100 rounded-lg border border-gray-200 dark:divide-dark-700 dark:border-dark-600">
          <div
            v-for="item in switchItems"
            :key="item.key"
            class="flex flex-wrap items-start justify-between gap-4 px-4 py-3.5"
            :data-testid="`grok-switch-row-${item.key}`"
          >
            <div class="min-w-0 flex-1 space-y-1">
              <div class="flex flex-wrap items-center gap-2">
                <label
                  :for="`grok-switch-${item.key}`"
                  class="text-sm font-medium text-gray-900 dark:text-white"
                >
                  {{ t(item.labelKey) }}
                </label>
                <span
                  :class="[
                    'inline-flex items-center rounded-full px-2 py-0.5 text-[11px] font-medium',
                    effective[item.key]
                      ? 'bg-emerald-100 text-emerald-700 dark:bg-emerald-900/30 dark:text-emerald-300'
                      : 'bg-gray-100 text-gray-600 dark:bg-dark-700 dark:text-gray-300'
                  ]"
                  :data-testid="`grok-switch-effective-${item.key}`"
                >
                  {{
                    effective[item.key]
                      ? t('admin.settings.grokSwitches.effectiveOn')
                      : t('admin.settings.grokSwitches.effectiveOff')
                  }}
                </span>
                <span
                  class="text-xs text-gray-500 dark:text-gray-400"
                  :data-testid="`grok-switch-stored-${item.key}`"
                >
                  {{
                    t('admin.settings.grokSwitches.storedValue', {
                      state: stored[item.key]
                        ? t('admin.settings.grokSwitches.stateOn')
                        : t('admin.settings.grokSwitches.stateOff')
                    })
                  }}
                </span>
              </div>
              <p class="text-xs text-gray-500 dark:text-gray-400">
                {{ t(item.hintKey) }}
              </p>
              <p
                v-if="stored[item.key] === true && effective[item.key] === false"
                class="text-xs font-medium text-amber-700 dark:text-amber-400"
                :data-testid="`grok-switch-blocked-${item.key}`"
              >
                {{ t('admin.settings.grokSwitches.savedButInactive') }}
              </p>
            </div>

            <button
              :id="`grok-switch-${item.key}`"
              type="button"
              role="switch"
              :aria-checked="draft[item.key]"
              :disabled="saving || saveUnknown"
              :data-testid="`grok-switch-toggle-${item.key}`"
              class="relative inline-flex h-6 w-11 shrink-0 cursor-pointer rounded-full border-2 border-transparent transition-colors duration-200 ease-in-out focus:outline-hidden focus:ring-2 focus:ring-primary-500 focus:ring-offset-2 disabled:cursor-not-allowed disabled:opacity-50 dark:focus:ring-offset-dark-800"
              :class="draft[item.key] ? 'bg-primary-600' : 'bg-gray-200 dark:bg-dark-600'"
              @click="toggleDraft(item.key)"
            >
              <span
                class="pointer-events-none inline-block h-5 w-5 transform rounded-full bg-white shadow-sm ring-0 transition duration-200 ease-in-out"
                :class="draft[item.key] ? 'translate-x-5' : 'translate-x-0'"
              />
            </button>
          </div>
        </div>

        <div class="flex flex-wrap items-center justify-end gap-3">
          <span
            v-if="isDirty && !saveUnknown"
            class="text-xs text-amber-700 dark:text-amber-400"
          >
            {{ t('admin.settings.grokSwitches.unsavedChanges') }}
          </span>
          <button
            type="button"
            class="btn btn-primary btn-sm"
            data-testid="grok-switches-save"
            :disabled="saving || saveUnknown || !isDirty"
            @click="save"
          >
            {{ saving ? t('admin.settings.saving') : t('admin.settings.grokSwitches.save') }}
          </button>
        </div>
      </template>
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  GROK_SWITCH_KEYS,
  getGrokSwitchesRaw,
  parseGrokSwitchesStrict,
  updateGrokSwitches,
  type GrokSwitchKey,
  type GrokSwitchState
} from '@/api/admin/settings'
import {
  beginGrokSwitchOp,
  beginGrokSwitchWrite,
  commitGrokSwitchOp,
  isCurrentGrokSwitchOp,
  refreshGrokPlatformSwitch,
  waitForPendingGrokSwitchWrites
} from '@/composables/useGrokSwitch'
import { useAppStore } from '@/stores'
import { isDefiniteRejection } from '@/utils/writeOutcome'

const { t } = useI18n()
const appStore = useAppStore()

const loading = ref(true)
const loadFailed = ref(false)
const saving = ref(false)
const saveUnknown = ref(false)
const missingKeys = ref<string[]>([])
const stored = ref<GrokSwitchState | null>(null)
const effective = ref<GrokSwitchState | null>(null)
const draft = ref<GrokSwitchState | null>(null)
let cardOpSeq = 0
let unmounted = false
const cardAbortController = new AbortController()

const switchItems: ReadonlyArray<{
  key: GrokSwitchKey
  labelKey: string
  hintKey: string
}> = [
  {
    key: 'platform_enabled',
    labelKey: 'admin.settings.grokSwitches.platformEnabled',
    hintKey: 'admin.settings.grokSwitches.platformEnabledHint'
  },
  {
    key: 'user_visible_enabled',
    labelKey: 'admin.settings.grokSwitches.userVisibleEnabled',
    hintKey: 'admin.settings.grokSwitches.userVisibleEnabledHint'
  },
  {
    key: 'scheduling_enabled',
    labelKey: 'admin.settings.grokSwitches.schedulingEnabled',
    hintKey: 'admin.settings.grokSwitches.schedulingEnabledHint'
  },
  {
    key: 'gateway_enabled',
    labelKey: 'admin.settings.grokSwitches.gatewayEnabled',
    hintKey: 'admin.settings.grokSwitches.gatewayEnabledHint'
  }
]

const changedPayload = computed<Partial<GrokSwitchState>>(() => {
  const diff: Partial<GrokSwitchState> = {}
  if (!stored.value || !draft.value) return diff
  for (const key of GROK_SWITCH_KEYS) {
    if (draft.value[key] !== stored.value[key]) {
      diff[key] = draft.value[key]
    }
  }
  return diff
})

const isDirty = computed(() => Object.keys(changedPayload.value).length > 0)

function clearLoadedState() {
  stored.value = null
  effective.value = null
  draft.value = null
}

function toggleDraft(key: GrokSwitchKey) {
  if (saving.value || saveUnknown.value || !draft.value) return
  draft.value = {
    ...draft.value,
    [key]: !draft.value[key]
  }
}

async function load() {
  const localSeq = ++cardOpSeq
  loading.value = true
  loadFailed.value = false
  missingKeys.value = []

  await waitForPendingGrokSwitchWrites()
  if (unmounted || localSeq !== cardOpSeq) return

  const opSeq = beginGrokSwitchOp()
  try {
    const raw = await getGrokSwitchesRaw()
    if (unmounted || localSeq !== cardOpSeq || !isCurrentGrokSwitchOp(opSeq)) return
    const parsed = parseGrokSwitchesStrict(raw)
    if (!parsed.value) {
      missingKeys.value = parsed.missingKeys
      loadFailed.value = true
      clearLoadedState()
      commitGrokSwitchOp(opSeq, false)
      return
    }
    stored.value = { ...parsed.value.stored }
    effective.value = { ...parsed.value.effective }
    draft.value = { ...parsed.value.stored }
    saveUnknown.value = false
    commitGrokSwitchOp(opSeq, parsed.value.effective.platform_enabled === true)
  } catch {
    if (unmounted || localSeq !== cardOpSeq || !isCurrentGrokSwitchOp(opSeq)) return
    loadFailed.value = true
    clearLoadedState()
    commitGrokSwitchOp(opSeq, false)
  } finally {
    if (!unmounted && localSeq === cardOpSeq) {
      loading.value = false
    }
  }
}

function handleReloadClick() {
  if (saving.value || loading.value) return
  if (isDirty.value && !window.confirm(t('admin.settings.grokSwitches.confirmDiscardReload'))) {
    return
  }
  void load()
}

async function save() {
  if (saving.value || saveUnknown.value || !stored.value || !draft.value) return
  const payload = { ...changedPayload.value }
  if (Object.keys(payload).length === 0) return

  const localSeq = ++cardOpSeq
  saving.value = true
  const { opSeq, finish } = beginGrokSwitchWrite()
  let shouldRefresh = false

  try {
    const raw = await updateGrokSwitches(payload)
    const parsed = parseGrokSwitchesStrict(raw)
    if (!parsed.value) {
      commitGrokSwitchOp(opSeq, false)
      if (!unmounted && localSeq === cardOpSeq) {
        missingKeys.value = parsed.missingKeys
        loadFailed.value = true
        clearLoadedState()
        appStore.showError(t('admin.settings.grokSwitches.saveInvalidResponse'))
      }
      return
    }
    const committed = commitGrokSwitchOp(opSeq, parsed.value.effective.platform_enabled === true)
    if (committed && !unmounted && localSeq === cardOpSeq) {
      stored.value = { ...parsed.value.stored }
      effective.value = { ...parsed.value.effective }
      draft.value = { ...parsed.value.stored }
      saveUnknown.value = false
      appStore.showSuccess(t('admin.settings.grokSwitches.saved'))
      void appStore.fetchPublicSettings?.(true)
    }
  } catch (err) {
    shouldRefresh = true
    if (!unmounted && localSeq === cardOpSeq) {
      if (isDefiniteRejection(err)) {
        appStore.showError(t('admin.settings.grokSwitches.saveRejected'))
      } else {
        saveUnknown.value = true
        appStore.showError(t('admin.settings.grokSwitches.saveUnknownToast'))
      }
    }
  } finally {
    finish()
    if (!unmounted && localSeq === cardOpSeq) {
      saving.value = false
    }
  }

  if (shouldRefresh && !unmounted && isCurrentGrokSwitchOp(opSeq)) {
    void refreshGrokPlatformSwitch(cardAbortController.signal)
  }
}

onMounted(() => {
  void load()
})

onUnmounted(() => {
  unmounted = true
  cardOpSeq += 1
  cardAbortController.abort()
})
</script>
