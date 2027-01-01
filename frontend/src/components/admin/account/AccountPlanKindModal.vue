<template>
  <BaseDialog :show="show" :title="t('admin.accounts.planKind.title')" width="normal" :close-on-escape="!busy" @close="close">
    <div v-if="loading" class="py-8 text-center text-sm text-gray-500" data-testid="plan-kind-loading">{{ t('common.loading') }}</div>
    <div v-else-if="loadError" class="space-y-3 py-4 text-sm" data-testid="plan-kind-load-error">
      <p class="text-red-600">{{ loadError }}</p>
      <button type="button" class="btn btn-secondary btn-sm" @click="load">{{ t('market.retry') }}</button>
    </div>
    <form v-else-if="loaded" id="plan-kind-form" class="space-y-4 text-sm" novalidate data-testid="plan-kind-form" @submit.prevent="save">
      <div class="rounded-md bg-gray-50 p-3 dark:bg-dark-800">
        <div class="flex flex-wrap items-center gap-2">
          <span class="font-medium text-gray-900 dark:text-white">{{ account?.name }}</span>
          <span class="text-xs text-gray-500">#{{ account?.id }}</span>
        </div>
        <p class="mt-1 text-xs text-gray-600 dark:text-gray-300" data-testid="plan-kind-current">
          {{ t('admin.accounts.planKind.current', { kind: planKindName(stored) || t('admin.accounts.planKind.unknown') }) }}
        </p>
      </div>
      <p class="input-hint">
        {{ t('admin.accounts.planKind.hint') }}
        <template v-if="account?.platform === 'anthropic'"> {{ t('admin.accounts.planKind.hintClaudeTeam') }}</template>
      </p>
      <fieldset class="space-y-1" role="radiogroup">
        <label v-for="opt in options" :key="opt.value" class="flex items-center gap-2 py-0.5">
          <input v-model="choice" type="radio" name="plan-kind" :value="opt.value" :disabled="busy" :data-testid="`plan-kind-${opt.value || 'none'}`" />
          <span class="text-gray-900 dark:text-white">{{ opt.label }}</span>
        </label>
      </fieldset>
      <p v-if="mismatch" class="text-xs text-amber-600 dark:text-amber-400" data-testid="plan-kind-mismatch">
        {{ t('admin.accounts.planKind.mismatch', { kind: planKindName(choice), plan: marketPlanForKind(choice), listing: listingPlan }) }}
      </p>
      <p v-else-if="listingUnknown" class="text-xs text-gray-500" data-testid="plan-kind-listing-unknown">{{ t('admin.accounts.planKind.listingUnknown') }}</p>
      <p v-if="error" role="alert" class="text-sm text-red-600" data-testid="plan-kind-error">
        {{ error }}
        <button v-if="needsReload" type="button" class="btn btn-secondary btn-sm ml-2" :disabled="busy" data-testid="plan-kind-reload" @click="load">{{ t('market.retry') }}</button>
      </p>
    </form>

    <template #footer>
      <div class="flex justify-end gap-3">
        <button type="button" class="btn btn-secondary" :disabled="busy" @click="close">{{ t('common.cancel') }}</button>
        <button type="submit" form="plan-kind-form" class="btn btn-primary" :disabled="busy || !loaded || unchanged || needsReload" data-testid="plan-kind-save">
          {{ busy ? t('common.saving') : t('common.save') }}
        </button>
      </div>
    </template>
  </BaseDialog>
</template>

<script setup lang="ts">
/**
 * 账号类型: the owner-declared real subscription plan of an account across
 * hosted platforms (Claude / Codex / Antigravity / Grok). Label only: selling,
 * routing, the listing and its cooldown are untouched — the 套餐 is changed in
 * 共享设置 only. Any manageable account on a supported platform can be labelled,
 * with or without an owner. The stored value is read when the dialog opens and
 * the save is conditional on it: if someone changed it meanwhile, the dialog
 * shows the new value and asks to choose again.
 */
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import BaseDialog from '@/components/common/BaseDialog.vue'
import { adminAPI } from '@/api/admin'
import { useAppStore } from '@/stores/app'
import type { Account } from '@/types'
import { accountPlanKind, kindPlanMismatch, marketPlanForKind, planKindName, planKindsForPlatform } from '@/utils/planKind'

const props = defineProps<{ show: boolean; account: Account | null }>()
const emit = defineEmits<{ close: []; updated: [accountId: number, kind: string | null] }>()
const { t, te } = useI18n()
const appStore = useAppStore()

const loading = ref(false)
const loadError = ref('')
const loaded = ref(false)
const busy = ref(false)
const error = ref('')
/** The value the server holds (read when the dialog opened, or after a conflict). */
const stored = ref<string | null>(null)
/** '' = 未标注 (clear). */
const choice = ref<string>('')
/** The listing's plan ('' = no listing); null = unknown (no owner, or the read failed). */
const listingPlan = ref<string | null>(null)
const listingUnknown = ref(false)
/** A conflict whose latest value could not be read: nothing can be saved until it is (it becomes `expected`). */
const needsReload = ref(false)
let seq = 0

const options = computed(() => [
  ...planKindsForPlatform(props.account?.platform).map((k) => ({ value: k as string, label: planKindName(k) })),
  { value: '', label: t('admin.accounts.planKind.unknown') }
])
const unchanged = computed(() => (choice.value || null) === stored.value)
const mismatch = computed(() => kindPlanMismatch(choice.value, listingPlan.value))

function errorText(err: unknown, fallback: string): string {
  const e = (err ?? {}) as { reason?: unknown; message?: unknown }
  if (typeof e.reason === 'string' && te(`admin.accounts.planKind.errors.${e.reason}`)) return t(`admin.accounts.planKind.errors.${e.reason}`)
  return typeof e.message === 'string' && e.message ? `${fallback}: ${e.message}` : fallback
}

async function readListingPlan(a: Account, mine: number): Promise<void> {
  listingPlan.value = null
  listingUnknown.value = false
  if (!a.owner_user_id) return
  try {
    const v = await adminAPI.market.getListing(a.id)
    if (mine !== seq) return
    listingPlan.value = v.listing?.plan ?? ''
  } catch {
    if (mine !== seq) return
    listingUnknown.value = true
  }
}

async function load(): Promise<void> {
  const a = props.account
  if (!a) return
  const mine = ++seq
  loading.value = true
  loadError.value = ''
  error.value = ''
  loaded.value = false
  needsReload.value = false
  try {
    const [fresh] = await Promise.all([adminAPI.accounts.getById(a.id), readListingPlan(a, mine)])
    if (mine !== seq) return
    stored.value = accountPlanKind(fresh)
    choice.value = stored.value ?? ''
    loaded.value = true
  } catch (err) {
    if (mine !== seq) return
    loadError.value = errorText(err, t('admin.accounts.planKind.loadFailed'))
  } finally {
    if (mine === seq) loading.value = false
  }
}

async function save(): Promise<void> {
  const a = props.account
  if (!a || !loaded.value || busy.value || unchanged.value || needsReload.value) return
  const mine = seq
  // This submission's values: nothing picked while it is out changes what is sent.
  const kind = choice.value || null
  const expected = stored.value
  busy.value = true
  error.value = ''
  try {
    const res = await adminAPI.hostedApplications.setAccountPlanKind(a.id, kind, expected)
    if (mine !== seq) return
    const nextKind = res.hosted_plan_kind ?? res.claude_plan_kind ?? null
    stored.value = nextKind
    appStore.showSuccess(t('admin.accounts.planKind.saved'))
    emit('updated', a.id, nextKind)
    emit('close')
  } catch (err) {
    if (mine !== seq) return
    error.value = errorText(err, t('admin.accounts.planKind.saveFailed'))
    // Changed by someone else: show the stored value; the admin chooses again.
    const reason = (err as { reason?: unknown } | null)?.reason
    if (reason === 'ACCOUNT_PLAN_KIND_CONFLICT') {
      try {
        const fresh = await adminAPI.accounts.getById(a.id)
        if (mine !== seq) return
        stored.value = accountPlanKind(fresh)
        emit('updated', a.id, stored.value)
      } catch {
        if (mine !== seq) return
        // The latest value is unknown: say so, and save nothing until it is read.
        needsReload.value = true
        error.value = t('admin.accounts.planKind.conflictReloadFailed')
      }
    }
  } finally {
    busy.value = false
  }
}

function close(): void {
  if (!busy.value) emit('close')
}

watch(
  () => [props.show, props.account?.id] as const,
  ([show]) => {
    if (show) void load()
    else seq++
  },
  { immediate: true }
)
</script>
