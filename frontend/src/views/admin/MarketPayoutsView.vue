<template>
  <AppLayout>
    <div class="space-y-6" data-testid="market-payouts">
      <!-- Settings -->
      <div class="card" data-testid="payout-settings">
        <div class="flex flex-wrap items-center gap-3 border-b border-gray-100 px-6 py-4 dark:border-dark-700">
          <div class="min-w-[16rem] flex-1">
            <h2 class="text-lg font-semibold text-gray-900 dark:text-white">{{ t('market.payouts.settingsTitle') }}</h2>
            <p class="mt-1 text-sm text-gray-500 dark:text-dark-400">{{ t('market.payouts.settingsDescription') }}</p>
          </div>
          <router-link to="/admin/market-earnings" class="btn btn-secondary btn-sm">{{ t('market.payouts.openEarnings') }}</router-link>
        </div>
        <p v-if="settingsError" class="flex items-center gap-3 px-6 pt-4 text-sm text-red-600" role="alert" data-testid="settings-error">
          {{ settingsError }} <button type="button" class="btn btn-secondary btn-sm" :disabled="settingsLoading" @click="loadSettings">{{ t('market.retry') }}</button>
        </p>
        <p v-else-if="settingsUnsure" class="px-6 pt-4 text-sm text-amber-600" role="status" data-testid="settings-unsure">{{ t('market.payouts.settingsUnsure') }}</p>
        <form class="px-6 py-4" novalidate data-testid="settings-form" @submit.prevent="askSave">
          <fieldset :disabled="!settingsReady || saving" class="space-y-4">
            <div class="flex items-start justify-between gap-4">
              <div>
                <label class="input-label mb-0">{{ t('market.payouts.enabled') }}</label>
                <p class="input-hint">{{ t('market.payouts.enabledHint') }}</p>
              </div>
              <Toggle v-model="form.enabled" data-testid="settings-enabled" />
            </div>
            <div class="grid gap-4 sm:grid-cols-2">
              <div>
                <label class="input-label" for="payout-min">{{ t('market.payouts.min') }}</label>
                <input id="payout-min" v-model.trim="form.min" type="text" inputmode="decimal" :class="['input', tried && problem === 'min' && 'input-error']" data-testid="settings-min" />
              </div>
              <div>
                <label class="input-label" for="payout-threshold">{{ t('market.payouts.threshold') }}</label>
                <input
                  id="payout-threshold"
                  v-model.trim="form.threshold"
                  type="text"
                  inputmode="decimal"
                  :class="['input', tried && problem === 'threshold' && 'input-error']"
                  data-testid="settings-threshold"
                />
                <p class="input-hint">{{ t('market.payouts.thresholdHint') }}</p>
              </div>
            </div>
            <p class="input-hint">{{ t('market.payouts.amountsHint') }}</p>
            <p v-if="tried && problem" class="text-sm text-red-600" role="alert" data-testid="settings-invalid">{{ t(`market.payouts.invalid_${problem}`) }}</p>
            <p v-if="saveError" class="text-sm text-red-600" role="alert" data-testid="settings-save-error">{{ saveError }}</p>
            <div class="flex justify-end">
              <button type="submit" class="btn btn-primary" data-testid="settings-save">{{ saving ? t('market.payouts.saving') : t('common.save') }}</button>
            </div>
          </fieldset>
        </form>
      </div>

      <!-- Requests -->
      <div class="card" data-testid="payout-requests">
        <div class="flex flex-wrap items-center gap-3 border-b border-gray-100 px-6 py-4 dark:border-dark-700">
          <div class="min-w-[16rem] flex-1">
            <h2 class="text-lg font-semibold text-gray-900 dark:text-white">{{ t('market.payouts.requestsTitle') }}</h2>
            <p class="mt-1 text-sm text-gray-500 dark:text-dark-400">{{ t('market.payouts.requestsDescription') }}</p>
            <button
              v-if="pendingCount !== 0"
              type="button"
              class="mt-2 text-sm font-medium text-amber-600 hover:underline"
              data-testid="pending-count"
              @click="showPending"
            >
              {{ t('market.payouts.pendingCount', { n: pendingCount === null ? '—' : pendingCount >= PAGE ? `${PAGE}+` : pendingCount }) }}
            </button>
          </div>
          <form class="flex flex-wrap items-center gap-2" data-testid="requests-filter" @submit.prevent="applyFilter">
            <select v-model="statusFilter" class="input w-40" :aria-label="t('market.payouts.statusFilter')" data-testid="status-filter" @change="applyFilter">
              <option value="">{{ t('market.payouts.allStatuses') }}</option>
              <option v-for="s in OWNER_PAYOUT_STATUSES" :key="s" :value="s">{{ statusLabel(s) }}</option>
            </select>
            <input
              v-model.trim="ownerFilterText"
              type="text"
              inputmode="numeric"
              class="input w-36"
              :placeholder="t('market.earnings.ownerIdPlaceholder')"
              data-testid="owner-filter-input"
            />
            <button type="submit" class="btn btn-secondary">{{ t('market.earnings.filter') }}</button>
          </form>
          <button class="btn btn-secondary" :disabled="requestsLoading || saving" :title="t('common.refresh')" data-testid="refresh" @click="refreshAll">
            <Icon name="refresh" size="md" :class="requestsLoading ? 'animate-spin' : ''" />
          </button>
        </div>
        <p v-if="ownerFilterInvalid" class="px-6 pt-3 text-sm text-red-600" role="alert">{{ t('market.earnings.ownerIdInvalid') }}</p>
        <p v-if="requestsError" class="flex items-center gap-3 px-6 pt-3 text-sm text-red-600" role="alert" data-testid="requests-error">
          {{ requestsError }} <button type="button" class="btn btn-secondary btn-sm" @click="loadRequests(requestsFailedMore)">{{ t('market.retry') }}</button>
        </p>
        <div class="overflow-x-auto">
          <DataTable :columns="requestColumns" :data="requests" :loading="requestsLoading && !requests.length" row-key="id">
            <template #cell-id="{ row }">
              <div class="whitespace-nowrap text-sm">
                <div class="font-medium text-gray-900 dark:text-white">#{{ row.id }}</div>
                <div class="text-xs text-gray-500">{{ time(row.created_at) }}</div>
              </div>
            </template>
            <template #cell-owner="{ row }">
              <div class="text-sm">
                <div class="font-medium text-gray-900 dark:text-white">{{ row.owner_email || '—' }}</div>
                <div class="text-xs text-gray-400">{{ row.owner_user_id != null ? `#${row.owner_user_id}` : '—' }}</div>
              </div>
            </template>
            <template #cell-amount="{ row }"><span class="font-mono text-sm">{{ usd(row.amount) }}</span></template>
            <template #cell-chain="{ row }">
              <span class="whitespace-nowrap text-sm">{{ row.asset || '—' }} · {{ payoutNetworkLabel(row.network) }}</span>
            </template>
            <template #cell-address="{ row }">
              <div class="flex items-center gap-1">
                <span class="font-mono text-xs" :title="row.address">{{ shortPayoutAddress(row.address) }}</span>
                <button
                  v-if="row.address"
                  type="button"
                  class="rounded p-1 text-gray-400 hover:bg-gray-100 hover:text-gray-700 dark:hover:bg-dark-700"
                  :title="t('market.payouts.copyAddress')"
                  :aria-label="t('market.payouts.copyAddress')"
                  :data-testid="`copy-request-${row.id}`"
                  @click="copyToClipboard(row.address)"
                >
                  <Icon name="copy" size="sm" />
                </button>
              </div>
            </template>
            <template #cell-status="{ row }">
              <span :class="['badge', statusBadge(row.status)]" :title="row.status" data-testid="request-status">{{ requestStatusLabel(row) }}</span>
            </template>
            <template #cell-decision="{ row }">
              <div class="whitespace-nowrap text-xs text-gray-500" :data-testid="`decision-${row.id}`">
                <div v-if="row.status === 'pending_approval'" class="flex gap-2">
                  <button
                    type="button"
                    class="btn btn-primary btn-sm"
                    :disabled="decisionBusy"
                    :data-testid="`approve-${row.id}`"
                    @click="askDecision(row, 'approved')"
                  >
                    {{ deciding === row.id ? t('market.payouts.deciding') : t('market.payouts.approve') }}
                  </button>
                  <button type="button" class="btn btn-secondary btn-sm" :disabled="decisionBusy" :data-testid="`reject-${row.id}`" @click="askDecision(row, 'rejected')">
                    {{ t('market.payouts.reject') }}
                  </button>
                </div>
                <template v-else-if="row.approval_decision">
                  <div class="font-medium text-gray-700 dark:text-gray-300" data-testid="decision-by">
                    {{ t('market.payouts.decisionBy', { decision: t(`market.payouts.decision_${row.approval_decision}`), admin: decidedBy(row) }) }}
                  </div>
                  <div>{{ t('market.payouts.decisionAt', { time: time(row.decided_at) }) }}</div>
                  <div v-if="row.decision_note" class="max-w-[14rem] whitespace-normal break-words" :title="row.decision_note">{{ row.decision_note }}</div>
                </template>
                <div v-else>—</div>
                <div v-if="row.approval_threshold_at_create" class="text-gray-400">{{ t('market.payouts.thresholdAt', { amount: usd(row.approval_threshold_at_create) }) }}</div>
              </div>
            </template>
            <template #cell-tx="{ row }">
              <a
                v-if="payoutTxUrl(row.network, row.final_tx_id)"
                :href="payoutTxUrl(row.network, row.final_tx_id) ?? undefined"
                target="_blank"
                rel="noopener noreferrer"
                class="font-mono text-xs text-primary-600 hover:underline dark:text-primary-400"
                :title="row.final_tx_id ?? ''"
                data-testid="request-tx"
                >{{ shortPayoutAddress(row.final_tx_id) }}</a
              >
              <span v-else class="font-mono text-xs text-gray-500" :title="row.final_tx_id ?? ''">{{ shortPayoutAddress(row.final_tx_id) }}</span>
            </template>
            <template #cell-times="{ row }">
              <div class="whitespace-nowrap text-xs text-gray-500">
                <div>{{ t('market.payouts.updatedAt', { time: time(row.updated_at) }) }}</div>
                <div v-if="row.status === 'paid' || row.paid_at" data-testid="request-paid-at">{{ t('market.payouts.paidAt', { time: time(row.paid_at) }) }}</div>
                <div v-if="row.refunded_at">{{ t('market.payouts.refundedAt', { time: time(row.refunded_at) }) }}</div>
                <div v-if="row.cancelled_at">{{ t('market.payouts.cancelledAt', { time: time(row.cancelled_at) }) }}</div>
              </div>
            </template>
            <template #empty>
              <div class="py-10 text-center text-sm text-gray-500" data-testid="requests-empty">{{ t('market.payouts.requestsEmpty') }}</div>
            </template>
          </DataTable>
        </div>
        <div v-if="requestsCursor != null" class="flex justify-center px-4 py-3">
          <button class="btn btn-secondary btn-sm" :disabled="requestsLoading" data-testid="requests-more" @click="loadRequests(true)">
            {{ requestsLoading ? t('common.loading') : t('market.earnings.loadMore') }}
          </button>
        </div>
      </div>

      <!-- Receiving addresses -->
      <div class="card" data-testid="payout-destinations">
        <div class="border-b border-gray-100 px-6 py-4 dark:border-dark-700">
          <h2 class="text-lg font-semibold text-gray-900 dark:text-white">{{ t('market.payouts.destinationsTitle') }}</h2>
          <p class="mt-1 text-sm text-gray-500 dark:text-dark-400">{{ t('market.payouts.destinationsDescription') }}</p>
        </div>
        <p v-if="destinationsError" class="flex items-center gap-3 px-6 pt-3 text-sm text-red-600" role="alert" data-testid="destinations-error">
          {{ destinationsError }} <button type="button" class="btn btn-secondary btn-sm" @click="loadDestinations(destinationsFailedMore)">{{ t('market.retry') }}</button>
        </p>
        <div class="overflow-x-auto">
          <DataTable :columns="destinationColumns" :data="destinations" :loading="destinationsLoading && !destinations.length" row-key="id">
            <template #cell-owner="{ row }">
              <div class="text-sm">
                <div class="font-medium text-gray-900 dark:text-white" data-testid="destination-owner-email">{{ row.owner_email || '—' }}</div>
                <div class="text-xs text-gray-400">{{ row.user_id != null ? `#${row.user_id}` : '—' }}</div>
              </div>
            </template>
            <template #cell-chain="{ row }">
              <span class="whitespace-nowrap text-sm">{{ row.asset || '—' }} · {{ payoutNetworkLabel(row.network) }}</span>
            </template>
            <template #cell-address="{ row }">
              <div class="flex items-center gap-1">
                <span class="font-mono text-xs" :title="row.address">{{ shortPayoutAddress(row.address) }}</span>
                <button
                  v-if="row.address"
                  type="button"
                  class="rounded p-1 text-gray-400 hover:bg-gray-100 hover:text-gray-700 dark:hover:bg-dark-700"
                  :title="t('market.payouts.copyAddress')"
                  :aria-label="t('market.payouts.copyAddress')"
                  @click="copyToClipboard(row.address)"
                >
                  <Icon name="copy" size="sm" />
                </button>
              </div>
              <div v-if="row.network === 'solana-mainnet' || row.token_account" class="font-mono text-xs text-gray-400" :title="row.token_account ?? ''" data-testid="destination-token-account">
                {{ t('market.payouts.tokenAccount', { account: shortPayoutAddress(row.token_account) }) }}
              </div>
            </template>
            <template #cell-state="{ row }">
              <span :class="['badge', destinationBadge(row)]" data-testid="destination-state">{{ t(`market.payouts.dest_${destinationState(row)}`) }}</span>
            </template>
            <template #cell-created_at="{ row }"><span class="whitespace-nowrap text-sm text-gray-500">{{ time(row.created_at) }}</span></template>
            <template #cell-usable_at="{ row }"><span class="whitespace-nowrap text-sm text-gray-500">{{ time(row.usable_at) }}</span></template>
            <template #cell-revoked_at="{ row }"><span class="whitespace-nowrap text-sm text-gray-500">{{ time(row.revoked_at) }}</span></template>
            <template #empty>
              <div class="py-10 text-center text-sm text-gray-500" data-testid="destinations-empty">{{ t('market.payouts.destinationsEmpty') }}</div>
            </template>
          </DataTable>
        </div>
        <div v-if="destinationsCursor != null" class="flex justify-center px-4 py-3">
          <button class="btn btn-secondary btn-sm" :disabled="destinationsLoading" data-testid="destinations-more" @click="loadDestinations(true)">
            {{ destinationsLoading ? t('common.loading') : t('market.earnings.loadMore') }}
          </button>
        </div>
      </div>
    </div>

    <ConfirmDialog
      :show="decisionTarget !== null"
      :title="decisionTarget ? t(decisionTarget.decision === 'approved' ? 'market.payouts.approveTitle' : 'market.payouts.rejectTitle') : ''"
      :message="decisionTarget ? decisionMessage(decisionTarget) : ''"
      :confirm-text="decisionTarget ? t(decisionTarget.decision === 'approved' ? 'market.payouts.approveConfirm' : 'market.payouts.rejectConfirm') : ''"
      :danger="decisionTarget?.decision === 'approved'"
      @confirm="confirmDecision"
      @cancel="decisionTarget = null"
    />
    <ConfirmDialog
      :show="enableConfirm"
      :title="t('market.payouts.enableConfirmTitle')"
      :message="t('market.payouts.enableConfirmBody')"
      :confirm-text="t('market.payouts.enableConfirm')"
      danger
      @confirm="confirmEnable"
      @cancel="cancelEnable"
    />
  </AppLayout>
</template>

<script setup lang="ts">
/**
 * 号主提现 (owner payouts), admin side. Lists of payout requests and
 * receiving addresses, the payout settings (enabled, minimum, review
 * threshold; there is no cap), and approve / reject of a request above the
 * threshold (待审核). There is no pay / refund / other status button: the
 * payer program moves requests.
 *
 * A decision is confirmed on a snapshot of the row (amount and address as
 * shown); one at a time (also across visits of the page); whatever the
 * answer (done, 409, unknown) the page reads the queue and the pending count
 * again (not the settings: an unsaved edit stays), and a read sent before it
 * is dropped.
 *
 * Settings are never saved from defaults: the form is disabled until a read
 * of the settings succeeded, and again after a save whose result is unknown
 * until a later read answers. A read sent before a save finished is dropped
 * (it could show the values from before the save). Turning payouts on asks
 * for a confirmation: from then on the hot wallet pays queued requests.
 */
import { computed, onMounted, onUnmounted, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { adminAPI } from '@/api/admin'
import {
  OWNER_PAYOUT_STATUSES,
  type AdminOwnerPayoutDestination,
  type AdminOwnerPayoutRequest,
  type OwnerPayoutDecision,
  type OwnerPayoutSettings
} from '@/api/admin/market'
import { useClipboard } from '@/composables/useClipboard'
import { payoutSettingsWrites } from '@/composables/payoutSettingsWrites'
import { useAppStore } from '@/stores/app'
import { formatDateTime } from '@/utils/format'
import {
  definiteDecisionError,
  payoutAdminErrorCode,
  payoutAdminErrorText,
  payoutNetworkLabel,
  payoutSettingsProblem,
  payoutTxUrl,
  shortPayoutAddress
} from '@/utils/payouts'
import type { Column } from '@/components/common/types'
import AppLayout from '@/components/layout/AppLayout.vue'
import ConfirmDialog from '@/components/common/ConfirmDialog.vue'
import DataTable from '@/components/common/DataTable.vue'
import Toggle from '@/components/common/Toggle.vue'
import Icon from '@/components/icons/Icon.vue'

const PAGE = 50

const { t, te } = useI18n()
const appStore = useAppStore()
const { copyToClipboard } = useClipboard()

/* ---------- Helpers ---------- */
function positiveId(text: string): number | null {
  if (!/^\d{1,18}$/.test(text)) return null
  const n = Number(text)
  return Number.isSafeInteger(n) && n > 0 ? n : null
}

/** "$12.50" from an exact decimal string; "—" when absent or unreadable (never $0). */
function usd(s: string | null | undefined): string {
  if (typeof s !== 'string' || !/^\d+(\.\d+)?$/.test(s.trim())) return '—'
  const [int, frac = ''] = s.trim().split('.')
  return `$${int.replace(/^0+(?=\d)/, '')}.${frac.replace(/0+$/, '').padEnd(2, '0')}`
}

function time(v: string | null | undefined): string {
  return v ? formatDateTime(v) : '—'
}

function statusLabel(s: string): string {
  return te(`market.payouts.statuses.${s}`) ? t(`market.payouts.statuses.${s}`) : s || '—'
}
/** A rejection is a cancelled request with decision "rejected": named as such, not "cancelled by owner". */
function requestStatusLabel(r: AdminOwnerPayoutRequest): string {
  if (r.status === 'cancelled' && r.approval_decision === 'rejected') return t('market.payouts.statuses.rejected')
  return statusLabel(r.status)
}
function statusBadge(s: string): string {
  if (s === 'paid') return 'badge-success'
  if (s === 'pending_approval' || s === 'queued' || s === 'reserved' || s === 'signed' || s === 'confirming') return 'badge-warning'
  if (s === 'review') return 'badge-danger'
  return 'badge-gray'
}

function destinationState(d: AdminOwnerPayoutDestination): 'revoked' | 'cooling' | 'usable' | 'unknown' {
  if (d.revoked_at === undefined) return 'unknown'
  if (d.revoked_at) return 'revoked'
  const at = d.usable_at ? Date.parse(d.usable_at) : NaN
  if (Number.isNaN(at)) return 'unknown'
  return at > Date.now() ? 'cooling' : 'usable'
}
function destinationBadge(d: AdminOwnerPayoutDestination): string {
  const s = destinationState(d)
  return s === 'usable' ? 'badge-success' : s === 'cooling' ? 'badge-warning' : 'badge-gray'
}

/* ---------- Settings ---------- */
/** The last settings read (or save answer); null until one succeeded. */
const settings = ref<OwnerPayoutSettings | null>(null)
const settingsLoading = ref(false)
const settingsError = ref('')
/** A save whose result is unknown: the form stays disabled until a later read answers. */
const settingsUnsure = ref(false)
/** A save in flight, also one started on an earlier visit of this page. */
const saving = computed(() => payoutSettingsWrites.saving)
const saveError = ref('')
const tried = ref(false)
const enableConfirm = ref(false)
/** What Save was pressed with, waiting for the enable confirmation; dropped if newer settings are read meanwhile. */
const pendingSave = ref<{ body: OwnerPayoutSettings; readSeq: number } | null>(null)
const form = reactive({ enabled: false, min: '', threshold: '' })
let settingsSeq = 0
/** Settings reads applied so far (a confirmation is valid only on the values it was asked on). */
let settingsApplied = 0

/** Saving is possible only on values read from the server (never on defaults after a failed read). */
const settingsReady = computed(() => settings.value !== null && !settingsError.value && !settingsUnsure.value && !settingsLoading.value)
const problem = computed(() => payoutSettingsProblem(form))

function showSettings(s: OwnerPayoutSettings): void {
  settingsApplied++
  settings.value = s
  form.enabled = s.enabled
  form.min = s.min_usd
  form.threshold = s.approval_threshold_usd
}

async function loadSettings(): Promise<void> {
  const mine = ++settingsSeq
  const writes = payoutSettingsWrites.done
  settingsLoading.value = true
  try {
    const s = await adminAPI.market.payoutSettings()
    if (mine !== settingsSeq || writes !== payoutSettingsWrites.done) return
    showSettings(s)
    settingsError.value = ''
    // The unknown save is resolved by this read: its message goes too.
    if (settingsUnsure.value) saveError.value = ''
    settingsUnsure.value = false
  } catch (e) {
    if (mine !== settingsSeq || writes !== payoutSettingsWrites.done) return
    // Always say that saving is off until a read succeeds; the server's reason follows when there is one.
    const reason = payoutAdminErrorText(e, t, '')
    settingsError.value = reason ? `${t('market.payouts.settingsLoadFailed')} (${reason})` : t('market.payouts.settingsLoadFailed')
  } finally {
    if (mine === settingsSeq) settingsLoading.value = false
  }
}

function askSave(): void {
  tried.value = true
  saveError.value = ''
  if (!settingsReady.value || saving.value || problem.value) return
  void guardedSave({ enabled: form.enabled, min_usd: form.min, approval_threshold_usd: form.threshold }, false)
}

function sameSettings(a: OwnerPayoutSettings, b: OwnerPayoutSettings): boolean {
  return a.enabled === b.enabled && a.min_usd === b.min_usd && a.approval_threshold_usd === b.approval_threshold_usd
}

/**
 * The PUT replaces every field and carries no version: a tab opened long ago would silently undo another admin's
 * change (e.g. turn the payer back on). So the settings are read again first; if anything differs from what this
 * form was loaded with, nothing is saved and the form shows the current values. Sending enabled=true while the
 * server says false always needs the confirmation (asked here, after the fresh read).
 */
async function guardedSave(body: OwnerPayoutSettings, enableConfirmed: boolean): Promise<void> {
  const base = settings.value
  if (payoutSettingsWrites.saving || !base || !settingsReady.value) return
  payoutSettingsWrites.saving = true
  // The same read generation as every settings read: a read started later (a refresh, another save's re-read)
  // makes this check stale, and a stale check never saves.
  const mine = ++settingsSeq
  const writes = payoutSettingsWrites.done
  let fresh: OwnerPayoutSettings
  try {
    fresh = await adminAPI.market.payoutSettings()
  } catch (e) {
    payoutSettingsWrites.saving = false
    // The latest read: a refresh it superseded can no longer clear the loading flag.
    if (mine === settingsSeq) settingsLoading.value = false
    if (mine !== settingsSeq || writes !== payoutSettingsWrites.done) return
    saveError.value = payoutAdminErrorText(e, t, t('market.payouts.checkFailed'))
    return
  }
  payoutSettingsWrites.saving = false
  // The page was left meanwhile: a check from a page no longer on screen never saves.
  if (!alive) return
  if (mine === settingsSeq) settingsLoading.value = false
  if (mine !== settingsSeq || writes !== payoutSettingsWrites.done) {
    saveError.value = t('market.payouts.saveSuperseded')
    return
  }
  if (!sameSettings(fresh, base)) {
    showSettings(fresh)
    tried.value = false
    saveError.value = t('market.payouts.changedElsewhere')
    return
  }
  if (body.enabled && !fresh.enabled && !enableConfirmed) {
    pendingSave.value = { body, readSeq: settingsApplied }
    enableConfirm.value = true
    return
  }
  await save(body)
}

function confirmEnable(): void {
  enableConfirm.value = false
  const p = pendingSave.value
  pendingSave.value = null
  // Newer settings were read while the dialog was open: the confirmation was about other values.
  if (!p || p.readSeq !== settingsApplied || !settingsReady.value) return
  // Checked against the server once more right before sending.
  void guardedSave(p.body, true)
}

function cancelEnable(): void {
  enableConfirm.value = false
  pendingSave.value = null
}

async function save(body: OwnerPayoutSettings): Promise<void> {
  if (payoutSettingsWrites.saving || !alive) return
  payoutSettingsWrites.saving = true
  try {
    const s = await adminAPI.market.updatePayoutSettings(body)
    showSettings(s)
    tried.value = false
    appStore.showSuccess(t('market.payouts.saved'))
  } catch (e) {
    if (payoutAdminErrorCode(e) === 'OWNER_PAYOUT_INVALID_SETTINGS') {
      saveError.value = payoutAdminErrorText(e, t, t('market.payouts.saveFailed'))
    } else {
      // Maybe saved, maybe not: nothing more can be saved until the values are read again.
      settingsUnsure.value = true
      saveError.value = t('market.payouts.saveUnconfirmed')
    }
  } finally {
    payoutSettingsWrites.saving = false
    // The page on screen (this one, or a later visit) reads settings and queue again.
    payoutSettingsWrites.done++
  }
}

watch(
  () => payoutSettingsWrites.done,
  () => {
    void loadSettings()
    void loadRequests(false)
    void loadPendingCount()
  }
)
// A decision re-reads the queue and the count only (never the settings: an unsaved edit of the form stays).
watch(
  () => payoutSettingsWrites.decided,
  () => {
    void loadRequests(false)
    void loadPendingCount()
  }
)

/** The write generation the queue and the count depend on (settings saves and decisions). */
function queueWrites(): string {
  return `${payoutSettingsWrites.done}/${payoutSettingsWrites.decided}`
}

/* ---------- Requests ---------- */
const requests = ref<AdminOwnerPayoutRequest[]>([])
const requestsLoading = ref(false)
const requestsError = ref('')
const requestsCursor = ref<number | null>(null)
const requestsFailedMore = ref(false)
const statusFilter = ref('')
const ownerFilterText = ref('')
const ownerFilter = ref<number | undefined>(undefined)
const ownerFilterInvalid = ref(false)
let requestsSeq = 0

const requestColumns = computed<Column[]>(() => [
  { key: 'id', label: t('market.payouts.columns.request') },
  { key: 'owner', label: t('market.payouts.columns.owner') },
  { key: 'amount', label: t('market.payouts.columns.amount') },
  { key: 'chain', label: t('market.payouts.columns.chain') },
  { key: 'address', label: t('market.payouts.columns.address') },
  { key: 'status', label: t('market.payouts.columns.status') },
  { key: 'decision', label: t('market.payouts.columns.decision') },
  { key: 'tx', label: t('market.payouts.columns.tx') },
  { key: 'times', label: t('market.payouts.columns.times') }
])

async function loadRequests(more: boolean): Promise<void> {
  const mine = ++requestsSeq
  const writes = queueWrites()
  requestsLoading.value = true
  requestsError.value = ''
  requestsFailedMore.value = more
  try {
    const page = await adminAPI.market.payoutRequests({
      ownerUserId: ownerFilter.value,
      status: statusFilter.value || undefined,
      cursor: more ? requestsCursor.value : null,
      limit: PAGE
    })
    if (mine !== requestsSeq || writes !== queueWrites()) return
    requests.value = more ? [...requests.value, ...page.items] : page.items
    requestsCursor.value = page.next_cursor
  } catch (e) {
    if (mine !== requestsSeq || writes !== queueWrites()) return
    requestsError.value = payoutAdminErrorText(e, t, t('market.payouts.loadFailed'))
  } finally {
    if (mine === requestsSeq) requestsLoading.value = false
  }
}

/* ---------- Pending review ---------- */
/** Requests waiting for a decision (up to PAGE counted); null = unknown (shown "—", never 0). */
const pendingCount = ref<number | null>(null)
let pendingSeq = 0

async function loadPendingCount(): Promise<void> {
  const mine = ++pendingSeq
  const writes = queueWrites()
  try {
    const page = await adminAPI.market.payoutRequests({ status: 'pending_approval', limit: PAGE })
    if (mine !== pendingSeq || writes !== queueWrites()) return
    pendingCount.value = page.items.length
  } catch {
    if (mine !== pendingSeq || writes !== queueWrites()) return
    pendingCount.value = null
  }
}

function showPending(): void {
  // The count is site-wide: so is the list it opens.
  statusFilter.value = 'pending_approval'
  ownerFilterText.value = ''
  applyFilter()
}

/** The decision waiting for confirmation, on a snapshot of the row as shown when the button was pressed. */
const decisionTarget = ref<{ row: AdminOwnerPayoutRequest; decision: OwnerPayoutDecision } | null>(null)
/** A decision in flight (also one started on an earlier visit): every approve / reject button is disabled. */
const deciding = computed(() => payoutSettingsWrites.deciding)
const decisionBusy = computed(() => payoutSettingsWrites.deciding !== null)

function decidedBy(r: AdminOwnerPayoutRequest): string {
  return r.decided_by_admin_email || (r.decided_by_admin_id != null ? `#${r.decided_by_admin_id}` : '—')
}

function askDecision(row: AdminOwnerPayoutRequest, decision: OwnerPayoutDecision): void {
  if (decisionBusy.value || decisionTarget.value) return
  decisionTarget.value = { row: { ...row }, decision }
}

function decisionMessage(target: { row: AdminOwnerPayoutRequest; decision: OwnerPayoutDecision }): string {
  const r = target.row
  const values = { id: r.id, amount: usd(r.amount), asset: r.asset || '—', network: payoutNetworkLabel(r.network), address: r.address || '—' }
  return t(target.decision === 'approved' ? 'market.payouts.approveBody' : 'market.payouts.rejectBody', values)
}

async function confirmDecision(): Promise<void> {
  const target = decisionTarget.value
  decisionTarget.value = null
  if (!target || payoutSettingsWrites.deciding !== null) return
  const { row, decision } = target
  payoutSettingsWrites.deciding = row.id
  try {
    const res = await adminAPI.market.decidePayout(row.id, decision)
    // Only an answer about this request carrying this decision confirms it.
    if (res.id !== row.id || res.approval_decision !== decision) appStore.showError(t('market.payouts.decisionUnconfirmed'))
    else if (res.replayed) appStore.showInfo(t('market.payouts.decidedBefore', { id: row.id }))
    else appStore.showSuccess(t(decision === 'approved' ? 'market.payouts.approved' : 'market.payouts.rejected', { id: row.id }))
  } catch (e) {
    // A known 4xx: nothing was applied by this click (the list says what the request is now); anything else may or
    // may not have been applied.
    appStore.showError(definiteDecisionError(e) ? payoutAdminErrorText(e, t, t('market.payouts.decisionUnconfirmed')) : t('market.payouts.decisionUnconfirmed'))
  } finally {
    payoutSettingsWrites.deciding = null
    // The page on screen (this one, or a later visit) reads the queue and the count again.
    payoutSettingsWrites.decided++
  }
}

function applyFilter(): void {
  const text = ownerFilterText.value
  const id = text ? positiveId(text) : null
  ownerFilterInvalid.value = !!text && id === null
  if (ownerFilterInvalid.value) return
  ownerFilter.value = id ?? undefined
  requests.value = []
  requestsCursor.value = null
  void loadRequests(false)
  destinations.value = []
  destinationsCursor.value = null
  void loadDestinations(false)
}

/* ---------- Receiving addresses ---------- */
const destinations = ref<AdminOwnerPayoutDestination[]>([])
const destinationsLoading = ref(false)
const destinationsError = ref('')
const destinationsCursor = ref<number | null>(null)
const destinationsFailedMore = ref(false)
let destinationsSeq = 0

const destinationColumns = computed<Column[]>(() => [
  { key: 'owner', label: t('market.payouts.columns.owner') },
  { key: 'chain', label: t('market.payouts.columns.chain') },
  { key: 'address', label: t('market.payouts.columns.address') },
  { key: 'state', label: t('market.payouts.columns.state') },
  { key: 'created_at', label: t('market.payouts.columns.createdAt') },
  { key: 'usable_at', label: t('market.payouts.columns.usableAt') },
  { key: 'revoked_at', label: t('market.payouts.columns.revokedAt') }
])

async function loadDestinations(more: boolean): Promise<void> {
  const mine = ++destinationsSeq
  destinationsLoading.value = true
  destinationsError.value = ''
  destinationsFailedMore.value = more
  try {
    const page = await adminAPI.market.payoutDestinations({ ownerUserId: ownerFilter.value, cursor: more ? destinationsCursor.value : null, limit: PAGE })
    if (mine !== destinationsSeq) return
    destinations.value = more ? [...destinations.value, ...page.items] : page.items
    destinationsCursor.value = page.next_cursor
  } catch (e) {
    if (mine !== destinationsSeq) return
    destinationsError.value = payoutAdminErrorText(e, t, t('market.payouts.loadFailed'))
  } finally {
    if (mine === destinationsSeq) destinationsLoading.value = false
  }
}

function refreshAll(): void {
  void loadSettings()
  void loadRequests(false)
  void loadDestinations(false)
  void loadPendingCount()
}

/** false once the page is left: an in-flight pre-save check of this page is dropped (it never sends the PUT). */
let alive = true
onUnmounted(() => {
  alive = false
})

onMounted(refreshAll)
</script>
