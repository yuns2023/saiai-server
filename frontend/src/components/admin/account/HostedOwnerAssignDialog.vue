<template>
  <BaseDialog
    :show="rows.length > 0"
    :title="t('admin.accounts.hostedOwner.resultTitle')"
    width="normal"
    :z-index="70"
    :close-on-escape="!busy"
    @close="close"
  >
    <div class="space-y-4" data-testid="hosted-owner-results">
      <section v-for="batch in batches" :key="batch.key" class="space-y-2">
        <p class="text-sm text-gray-700 dark:text-gray-300">
          {{ t('admin.accounts.hostedOwner.resultIntro', { owner: batch.ownerEmail, group: batch.groupName }) }}
        </p>
        <ul class="divide-y divide-gray-100 rounded-lg border border-gray-200 dark:divide-dark-700 dark:border-dark-600">
          <li
            v-for="row in batch.rows"
            :key="row.key"
            class="flex flex-col gap-1 px-3 py-2 text-sm sm:flex-row sm:items-start sm:justify-between"
            :data-testid="`hosted-owner-row-${row.id}`"
            :data-status="row.status"
          >
            <div class="min-w-0">
              <div class="break-words font-medium text-gray-900 dark:text-white">
                {{ t('admin.accounts.hostedOwner.accountLabel', { id: row.id, name: row.name }) }}
              </div>
              <p v-if="row.reason" class="mt-0.5 break-words text-xs text-gray-500 dark:text-gray-400" data-testid="hosted-owner-reason">{{ row.reason }}</p>
            </div>
            <div class="flex flex-shrink-0 items-center gap-2">
              <span :class="['badge', statusClass[row.status]]">{{ t(`admin.accounts.hostedOwner.${row.status}`) }}</span>
              <button
                v-if="row.status === 'conflict' || row.status === 'unknown'"
                class="btn btn-secondary btn-sm"
                :disabled="busy"
                data-testid="hosted-owner-retry"
                @click="retry(row)"
              >
                {{ t('admin.accounts.hostedOwner.retry') }}
              </button>
            </div>
          </li>
        </ul>
      </section>
    </div>
    <template #footer>
      <button class="btn btn-secondary" :disabled="busy" data-testid="hosted-owner-results-close" @click="close">{{ t('common.close') }}</button>
    </template>
  </BaseDialog>
</template>

<script setup lang="ts">
// The post-save owner step: for each account actually saved with the hosted group, set
// the owner with the guarded write (expect_hosted_group_id), one at a time. A failure
// keeps the saved account and only this step can be retried; nothing is created or
// updated again. No answer (network/timeout/5xx): re-read, and "already this owner"
// counts as success.
import { computed, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import BaseDialog from '@/components/common/BaseDialog.vue'
import {
  accountsAPI,
  ACCOUNT_OWNER_TRANSFER_FORBIDDEN,
  HOSTED_GROUP_OWNER_MISMATCH,
  type AccountOwnerResult
} from '@/api/admin/accounts'
import type { HostedOwnerAssignRequest } from '@/utils/hostedOwnerPrompt'

type RowStatus = 'pending' | 'success' | 'conflict' | 'unknown'
interface Row {
  key: string
  batch: string
  id: number
  name: string
  ownerUserId: number
  ownerEmail: string
  groupId: number
  groupName: string
  status: RowStatus
  reason: string
}

const props = defineProps<{ requests: HostedOwnerAssignRequest[] }>()
const emit = defineEmits<{ close: []; updated: [result: AccountOwnerResult] }>()
const { t } = useI18n()

const rows = ref<Row[]>([])
const running = ref(0)
const busy = computed(() => running.value > 0)
let seen = 0
let queue: Promise<void> = Promise.resolve()

const statusClass: Record<RowStatus, string> = {
  pending: 'badge-gray',
  success: 'badge-success',
  conflict: 'badge-danger',
  unknown: 'badge-warning'
}

const batches = computed(() => {
  const out: Array<{ key: string; ownerEmail: string; groupName: string; rows: Row[] }> = []
  for (const row of rows.value) {
    let batch = out.find((b) => b.key === row.batch)
    if (!batch) {
      batch = { key: row.batch, ownerEmail: row.ownerEmail, groupName: row.groupName, rows: [] }
      out.push(batch)
    }
    batch.rows.push(row)
  }
  return out
})

const errorReason = (row: Row, value: unknown) => {
  const err = value as { reason?: string; message?: string } | null
  if (err?.reason === HOSTED_GROUP_OWNER_MISMATCH) return t('admin.accounts.hostedOwner.mismatch', { group: row.groupName })
  if (err?.reason === ACCOUNT_OWNER_TRANSFER_FORBIDDEN) return t('admin.accounts.owner.transferForbidden')
  return err?.message || t('admin.accounts.owner.failed')
}

async function assign(row: Row) {
  row.status = 'pending'
  row.reason = ''
  try {
    const result = await accountsAPI.setAccountOwner(row.id, row.ownerUserId, { expectHostedGroupId: row.groupId })
    row.status = 'success'
    emit('updated', result)
    return
  } catch (value) {
    const status = (value as { status?: number } | null)?.status ?? 0
    // 408 is a timeout like no answer at all: re-read below.
    if (status >= 400 && status < 500 && status !== 408) {
      // A definite refusal: nothing was written.
      row.status = 'conflict'
      row.reason = errorReason(row, value)
      return
    }
  }
  // No definite answer: the write may have committed. Re-read the account.
  try {
    const account = await accountsAPI.getById(row.id)
    if (account.owner_user_id === row.ownerUserId) {
      row.status = 'success'
      emit('updated', { account_id: row.id, owner_user_id: account.owner_user_id, owner_email: account.owner_email ?? row.ownerEmail })
      return
    }
    row.status = 'unknown'
    row.reason = t('admin.accounts.hostedOwner.notOwnerAfterReread', { owner: row.ownerEmail })
  } catch {
    row.status = 'unknown'
    row.reason = t('admin.accounts.hostedOwner.rereadFailed')
  }
}

// One write at a time, in order.
function enqueue(row: Row) {
  running.value += 1
  queue = queue.then(() => assign(row)).finally(() => { running.value -= 1 })
}

function retry(row: Row) {
  if (busy.value) return
  enqueue(row)
}

function close() {
  if (busy.value) return
  rows.value = []
  emit('close')
}

watch(
  () => props.requests.length,
  (length) => {
    if (length < seen) seen = 0
    for (let i = seen; i < length; i += 1) {
      const req = props.requests[i]
      const batch = `${i}:${req.groupId}:${req.ownerUserId}`
      for (const account of req.accounts) {
        const row = reactive<Row>({
          key: `${batch}:${account.id}`,
          batch,
          id: account.id,
          name: account.name,
          ownerUserId: req.ownerUserId,
          ownerEmail: req.ownerEmail,
          groupId: req.groupId,
          groupName: req.groupName,
          status: 'pending',
          reason: ''
        })
        rows.value.push(row)
        enqueue(row)
      }
    }
    seen = length
  },
  { immediate: true }
)
</script>
