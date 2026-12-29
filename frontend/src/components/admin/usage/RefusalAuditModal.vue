<template>
  <Teleport to="body">
    <div
      v-if="show"
      class="fixed inset-0 z-50 flex items-center justify-center bg-black/50 p-4"
      role="dialog"
      aria-modal="true"
      aria-labelledby="refusal-audit-modal-title"
      data-testid="refusal-audit-modal"
      @click.self="emit('close')"
    >
      <div class="flex max-h-[90vh] w-full max-w-3xl flex-col overflow-hidden rounded-xl bg-white shadow-2xl dark:bg-dark-800">
        <!-- Header -->
        <div class="flex items-center justify-between border-b border-gray-200 px-5 py-4 dark:border-dark-600">
          <div class="flex items-center gap-2">
            <h3 id="refusal-audit-modal-title" class="text-base font-semibold text-gray-900 dark:text-white">
              {{ t('admin.usage.refusalAudit.title') }}
            </h3>
            <span
              v-if="usageLogId"
              class="rounded bg-gray-100 px-1.5 py-0.5 font-mono text-xs text-gray-600 dark:bg-dark-700 dark:text-gray-300"
            >#{{ usageLogId }}</span>
            <span
              v-if="detail?.refusal_category"
              class="rounded bg-rose-100 px-2 py-0.5 text-xs font-medium text-rose-700 dark:bg-rose-500/20 dark:text-rose-300"
              data-testid="refusal-audit-category"
            >{{ detail.refusal_category }}</span>
          </div>
          <button
            type="button"
            class="rounded p-1 text-gray-400 hover:bg-gray-100 hover:text-gray-600 dark:hover:bg-dark-700 dark:hover:text-gray-200"
            :aria-label="t('admin.usage.refusalAudit.close')"
            @click="emit('close')"
          >
            ✕
          </button>
        </div>

        <!-- Body -->
        <div class="flex-1 space-y-4 overflow-y-auto px-5 py-4 text-sm">
          <div v-if="loading" class="py-8 text-center text-gray-500 dark:text-gray-400">
            {{ t('admin.usage.refusalAudit.loading') }}
          </div>

          <div
            v-else-if="errorMessage"
            role="alert"
            class="rounded-lg border border-rose-200 bg-rose-50 px-4 py-3 text-rose-700 dark:border-rose-500/30 dark:bg-rose-500/10 dark:text-rose-300"
            data-testid="refusal-audit-error"
          >
            {{ errorMessage }}
          </div>

          <template v-else-if="detail">
            <!-- Metadata -->
            <div class="grid grid-cols-1 gap-2 rounded-lg border border-gray-200 bg-gray-50 p-3 text-xs sm:grid-cols-2 dark:border-dark-600 dark:bg-dark-900/50">
              <div>
                <span class="text-gray-500 dark:text-gray-400">{{ t('admin.usage.refusalAudit.model') }}:</span>
                <span class="ml-1 font-mono text-gray-900 dark:text-gray-100">{{ detail.model || '-' }}</span>
              </div>
              <div>
                <span class="text-gray-500 dark:text-gray-400">{{ t('admin.usage.refusalAudit.category') }}:</span>
                <span class="ml-1 font-medium text-rose-600 dark:text-rose-400">{{ detail.refusal_category || '-' }}</span>
              </div>
              <div>
                <span class="text-gray-500 dark:text-gray-400">{{ t('admin.usage.refusalAudit.createdAt') }}:</span>
                <span class="ml-1 text-gray-900 dark:text-gray-100">{{ formatDateTime(detail.created_at) }}</span>
              </div>
              <div>
                <span class="text-gray-500 dark:text-gray-400">{{ t('admin.usage.refusalAudit.expiresAt') }}:</span>
                <span class="ml-1 text-gray-900 dark:text-gray-100">{{ formatDateTime(detail.expires_at) }}</span>
              </div>
              <div class="truncate sm:col-span-2">
                <span class="text-gray-500 dark:text-gray-400">{{ t('admin.usage.refusalAudit.requestId') }}:</span>
                <span class="ml-1 font-mono text-gray-900 dark:text-gray-100">{{ detail.request_id || '-' }}</span>
              </div>
              <div v-if="detail.session_id" class="truncate sm:col-span-2">
                <span class="text-gray-500 dark:text-gray-400">{{ t('admin.usage.refusalAudit.sessionId') }}:</span>
                <span class="ml-1 font-mono text-gray-900 dark:text-gray-100">{{ detail.session_id }}</span>
              </div>
            </div>

            <!-- Upstream refusal response -->
            <section class="space-y-1.5">
              <div class="flex items-center justify-between">
                <h4 class="font-medium text-gray-900 dark:text-white">{{ t('admin.usage.refusalAudit.responseTitle') }}</h4>
                <button
                  v-if="detail.response_text"
                  type="button"
                  class="btn btn-secondary btn-sm"
                  @click="copyText(detail.response_text, 'response')"
                >
                  {{ copiedKey === 'response' ? t('admin.usage.refusalAudit.copied') : t('admin.usage.refusalAudit.copy') }}
                </button>
              </div>
              <p v-if="detail.response_truncated" class="text-xs text-amber-700 dark:text-amber-300" data-testid="refusal-audit-response-truncated">
                {{ t('admin.usage.refusalAudit.truncatedHint', { raw: detail.response_bytes }) }}
              </p>
              <pre
                class="max-h-56 overflow-auto whitespace-pre-wrap break-words rounded-lg border border-gray-200 bg-gray-50 p-3 font-mono text-xs text-gray-800 dark:border-dark-600 dark:bg-dark-900 dark:text-gray-200"
                data-testid="refusal-audit-response-text"
              >{{ detail.response_text || t('admin.usage.refusalAudit.empty') }}</pre>
            </section>

            <!-- stop_details -->
            <section v-if="formattedStopDetails" class="space-y-1.5">
              <h4 class="font-medium text-gray-900 dark:text-white">{{ t('admin.usage.refusalAudit.stopDetailsTitle') }}</h4>
              <pre
                class="max-h-40 overflow-auto whitespace-pre-wrap break-words rounded-lg border border-gray-200 bg-gray-50 p-3 font-mono text-xs text-gray-800 dark:border-dark-600 dark:bg-dark-900 dark:text-gray-200"
                data-testid="refusal-audit-stop-details"
              >{{ formattedStopDetails }}</pre>
            </section>

            <!-- User input excerpt -->
            <section class="space-y-1.5">
              <div class="flex items-center justify-between">
                <h4 class="font-medium text-gray-900 dark:text-white">{{ t('admin.usage.refusalAudit.requestTitle') }}</h4>
                <button
                  v-if="detail.request_excerpt"
                  type="button"
                  class="btn btn-secondary btn-sm"
                  data-testid="refusal-audit-copy-request"
                  @click="copyText(detail.request_excerpt, 'request')"
                >
                  {{ copiedKey === 'request' ? t('admin.usage.refusalAudit.copied') : t('admin.usage.refusalAudit.copy') }}
                </button>
              </div>
              <p v-if="detail.request_truncated" class="text-xs text-amber-700 dark:text-amber-300" data-testid="refusal-audit-request-truncated">
                {{ t('admin.usage.refusalAudit.truncatedHint', { raw: detail.request_input_bytes }) }}
              </p>
              <pre
                class="max-h-72 overflow-auto whitespace-pre-wrap break-words rounded-lg border border-gray-200 bg-gray-50 p-3 font-mono text-xs text-gray-800 dark:border-dark-600 dark:bg-dark-900 dark:text-gray-200"
                data-testid="refusal-audit-request-excerpt"
              >{{ detail.request_excerpt || t('admin.usage.refusalAudit.empty') }}</pre>
            </section>
          </template>
        </div>

        <!-- Footer -->
        <div class="flex justify-end border-t border-gray-200 px-5 py-3 dark:border-dark-600">
          <button type="button" class="btn btn-secondary" @click="emit('close')">
            {{ t('admin.usage.refusalAudit.close') }}
          </button>
        </div>
      </div>
    </div>
  </Teleport>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { adminUsageAPI, type RefusalAuditDetail } from '@/api/admin/usage'
import { formatDateTime } from '@/utils/format'

const props = defineProps<{
  show: boolean
  usageLogId: number | null
}>()

const emit = defineEmits<{
  close: []
}>()

const { t } = useI18n()
const loading = ref(false)
const detail = ref<RefusalAuditDetail | null>(null)
const errorMessage = ref('')
const copiedKey = ref<'request' | 'response' | null>(null)
let reqSeq = 0

const formattedStopDetails = computed(() => {
  if (!detail.value?.stop_details) return ''
  try {
    return JSON.stringify(detail.value.stop_details, null, 2)
  } catch {
    return ''
  }
})

const resolveErrorMessage = (err: unknown): string => {
  const status = (err as { response?: { status?: number }; status?: number } | null)?.response?.status
    ?? (err as { status?: number } | null)?.status
  if (status === 404) return t('admin.usage.refusalAudit.notFound')
  if (status === 403) return t('admin.usage.refusalAudit.forbidden')
  const msg = (err as { message?: string } | null)?.message
  return msg ? `${t('admin.usage.refusalAudit.loadFailed')}: ${msg}` : t('admin.usage.refusalAudit.loadFailed')
}

const loadDetail = async (id: number) => {
  const seq = ++reqSeq
  loading.value = true
  errorMessage.value = ''
  detail.value = null
  try {
    const res = await adminUsageAPI.getRefusalAudit(id)
    if (seq !== reqSeq) return
    detail.value = res
  } catch (err) {
    if (seq !== reqSeq) return
    errorMessage.value = resolveErrorMessage(err)
  } finally {
    if (seq === reqSeq) loading.value = false
  }
}

const copyText = async (text: string, key: 'request' | 'response') => {
  try {
    await navigator.clipboard.writeText(text)
    copiedKey.value = key
    setTimeout(() => {
      if (copiedKey.value === key) copiedKey.value = null
    }, 1500)
  } catch {
    // Ignore clipboard unavailability errors.
  }
}

watch(
  () => [props.show, props.usageLogId] as const,
  ([show, id]) => {
    copiedKey.value = null
    if (!show || !id) {
      reqSeq++
      loading.value = false
      detail.value = null
      errorMessage.value = ''
      return
    }
    void loadDetail(id)
  },
  { immediate: true }
)
</script>
