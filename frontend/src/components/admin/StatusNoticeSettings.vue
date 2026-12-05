<template>
  <div data-testid="status-notice-settings">
    <h4 class="text-sm font-medium text-gray-900 dark:text-white">
      {{ t('admin.settings.site.statusNotice') }}
    </h4>
    <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">
      {{ t('admin.settings.site.statusNoticeHint') }}
    </p>

    <p v-if="loading" class="mt-3 text-sm text-gray-500" role="status">{{ t('common.loading') }}</p>
    <p
      v-else-if="corrupt"
      class="mt-3 flex items-center gap-2 text-sm text-red-600 dark:text-red-400"
      data-testid="status-notice-corrupt"
    >
      {{ t('admin.settings.site.statusNoticeCorrupt') }}
      <button type="button" class="btn btn-secondary btn-sm" data-testid="status-notice-remove-corrupt" :disabled="busy" @click="clear">
        {{ t('admin.settings.site.statusNoticeClear') }}
      </button>
      <span v-if="error" role="alert">{{ error }}</span>
    </p>
    <p
      v-else-if="!loaded"
      class="mt-3 flex items-center gap-2 text-sm text-red-600 dark:text-red-400"
      data-testid="status-notice-load-failed"
    >
      {{ t('admin.settings.notLoadedNoSave') }}
      <button type="button" class="btn btn-secondary btn-sm" @click="load">{{ t('admin.settings.reload') }}</button>
    </p>

    <fieldset v-else :disabled="busy" class="mt-3 space-y-3">
      <div>
        <textarea
          v-model="text"
          rows="3"
          class="input"
          data-testid="status-notice-text"
          :placeholder="t('admin.settings.site.statusNoticePlaceholder')"
        ></textarea>
        <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">
          {{ [...text].length }} / {{ STATUS_NOTICE_MAX_CHARS }}
        </p>
      </div>
      <div class="grid grid-cols-1 gap-3 md:grid-cols-2">
        <label class="block text-xs text-gray-600 dark:text-gray-300">
          {{ t('admin.settings.site.statusNoticeStartsAt') }}
          <input
            v-model="startsAt"
            type="datetime-local"
            class="input mt-1"
            data-testid="status-notice-starts-at"
            @keydown.enter.prevent
          />
        </label>
        <label class="block text-xs text-gray-600 dark:text-gray-300">
          {{ t('admin.settings.site.statusNoticeEndsAt') }}
          <input
            v-model="endsAt"
            type="datetime-local"
            class="input mt-1"
            data-testid="status-notice-ends-at"
            @keydown.enter.prevent
          />
        </label>
      </div>
      <p class="text-xs text-gray-500 dark:text-gray-400">{{ t('admin.settings.site.statusNoticeWindowHint') }}</p>
      <p v-if="error" class="text-sm text-red-600 dark:text-red-400" role="alert" data-testid="status-notice-error">{{ error }}</p>
      <div class="flex justify-end gap-2">
        <button
          type="button"
          class="btn btn-secondary btn-sm"
          data-testid="status-notice-clear"
          :disabled="!stored"
          @click="clear"
        >
          {{ t('admin.settings.site.statusNoticeClear') }}
        </button>
        <button type="button" class="btn btn-primary btn-sm" data-testid="status-notice-save" @click="save">
          {{ busy ? t('common.saving') : t('admin.settings.site.statusNoticePublish') }}
        </button>
      </div>
    </fieldset>
  </div>
</template>

<script setup lang="ts">
import { onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { adminAPI } from '@/api'
import { useAppStore } from '@/stores'
import { STATUS_NOTICE_MAX_CHARS, type StatusNotice } from '@/api/admin/settings'

const { t } = useI18n()
const appStore = useAppStore()

const loading = ref(true)
const loaded = ref(false)
const busy = ref(false)
const error = ref('')
const stored = ref<StatusNotice | null>(null)
const text = ref('')
const startsAt = ref('')
const endsAt = ref('')
// The stored notice does not decode (server reason STATUS_NOTICE_CORRUPT):
// only Remove is offered; other load errors offer Reload.
const corrupt = ref(false)

// The limit is in characters (code points), as the server counts it; the
// native maxlength counts UTF-16 units.
watch(text, (v) => {
  const chars = [...v]
  if (chars.length > STATUS_NOTICE_MAX_CHARS) text.value = chars.slice(0, STATUS_NOTICE_MAX_CHARS).join('')
})

// datetime-local works in the browser's local time; the API stores UTC.
function pad(n: number): string {
  return String(n).padStart(2, '0')
}

function toLocalInput(iso: string | null): string {
  if (!iso) return ''
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return ''
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`
}

// An untouched field keeps the stored instant (seconds included): the
// minute-precision input never rewrites a bound the admin did not edit.
function toUTC(local: string, storedISO: string | null): string | null | undefined {
  if (!local) return null
  if (storedISO && local === toLocalInput(storedISO)) return storedISO
  const d = new Date(local)
  if (Number.isNaN(d.getTime())) return undefined
  return d.toISOString().replace(/\.\d{3}Z$/, 'Z')
}

function show(notice: StatusNotice | null) {
  stored.value = notice
  text.value = notice?.text ?? ''
  startsAt.value = toLocalInput(notice?.starts_at ?? null)
  endsAt.value = toLocalInput(notice?.ends_at ?? null)
}

async function load() {
  loading.value = true
  error.value = ''
  corrupt.value = false
  try {
    show(await adminAPI.settings.getStatusNotice())
    loaded.value = true
  } catch (e: any) {
    loaded.value = false
    corrupt.value = e?.reason === 'STATUS_NOTICE_CORRUPT'
    console.error('Failed to load the status page notice:', e)
  } finally {
    loading.value = false
  }
}

async function save() {
  if (!loaded.value || busy.value) return
  // Snapshot of what is submitted (the fields stay editable meanwhile).
  const notice = { text: text.value.trim(), starts_at: toUTC(startsAt.value, stored.value?.starts_at ?? null),
    ends_at: toUTC(endsAt.value, stored.value?.ends_at ?? null)
  }
  error.value = ''
  if (!notice.text) {
    error.value = t('admin.settings.site.statusNoticeTextRequired')
    return
  }
  if (notice.starts_at === undefined || notice.ends_at === undefined) {
    error.value = t('admin.settings.site.statusNoticeWindowInvalid')
    return
  }
  if (notice.starts_at && notice.ends_at && Date.parse(notice.starts_at) >= Date.parse(notice.ends_at)) {
    error.value = t('admin.settings.site.statusNoticeWindowInvalid')
    return
  }
  busy.value = true
  try {
    show(await adminAPI.settings.updateStatusNotice(notice as StatusNotice))
    appStore.showSuccess(t('admin.settings.site.statusNoticeSaved'))
  } catch (e: any) {
    error.value = e?.message || t('common.unknownError')
  } finally {
    busy.value = false
  }
}

async function clear() {
  if ((!loaded.value && !corrupt.value) || busy.value) return
  busy.value = true
  error.value = ''
  try {
    await adminAPI.settings.clearStatusNotice()
    show(null)
    corrupt.value = false
    loaded.value = true
    appStore.showSuccess(t('admin.settings.site.statusNoticeCleared'))
  } catch (e: any) {
    error.value = e?.message || t('common.unknownError')
  } finally {
    busy.value = false
  }
}

onMounted(load)
</script>
