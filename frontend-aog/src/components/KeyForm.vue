<script setup lang="ts">
/**
 * Create or edit a key. The default view asks only what a buyer decides: a name, a plan (group) and, on a
 * free-price (ask) plan, the 最高价 (only accounts priced at or below it serve the key; it pays the account's
 * own price). Every key limit (spending cap, expiry, concurrency, 5h / daily / 7-day caps, IP lists) sits in
 * the collapsed "Optional limits" section; it opens by itself when editing a key that has limits set or
 * when a value in it is invalid. Collapsing only hides it (v-show): its values are still submitted.
 */
import { computed, reactive, ref, useId } from 'vue'
import { useI18n } from 'vue-i18n'
import type { ApiKey, Group } from '@/types'
import Icon from './Icon.vue'
import { feeRate, groupLabel, groupRate, groupRateText, isHostedGroup } from '@/lib/hosted'
import { checkCap, groupAskRange, isAskGroup, priceText, samePrice } from '@/lib/market'
import { isAllowedPlatform } from '@/lib/platforms'
import { modelRateItems } from '@/lib/modelRates'

export interface KeyFormValue {
  name: string
  group_id: number | null
  quota: number | null
  expires_in_days: number | null
  max_concurrency: number | null
  rate_limit_5h: number | null
  rate_limit_1d: number | null
  rate_limit_7d: number | null
  ip_whitelist: string
  ip_blacklist: string
  /**
   * The 最高价 to send: a new key on an ask tier, or a value changed from the one the form opened with;
   * null = omit it (the server keeps the stored one, also when another session changed it meanwhile).
   */
  market_max_rate: string | null
}

/** A refused save, said in the form: next to its field when the server names one, else above the buttons. */
export interface KeyFormError {
  field: 'max_concurrency' | 'ip' | 'cap' | null
  text: string
}

const props = defineProps<{ groups: Group[]; rates: Record<number, number>; initial?: ApiKey | null; busy?: boolean; error?: KeyFormError | null }>()
const emit = defineEmits<{ submit: [value: KeyFormValue]; cancel: [] }>()
const { t } = useI18n()

const k = props.initial
const uid = useId()
const form = reactive<KeyFormValue>({
  // A new key starts with a usable name, so creating one needs no typing.
  name: k ? (k.name ?? '') : t('keys.defaultName'),
  group_id: k?.group_id ?? props.groups[0]?.id ?? null,
  quota: k?.quota ? k.quota : null,
  expires_in_days: null,
  max_concurrency: k?.max_concurrency ?? null,
  rate_limit_5h: k?.rate_limit_5h || null,
  rate_limit_1d: k?.rate_limit_1d || null,
  rate_limit_7d: k?.rate_limit_7d || null,
  ip_whitelist: (k?.ip_whitelist ?? []).join('\n'),
  ip_blacklist: (k?.ip_blacklist ?? []).join('\n'),
  market_max_rate: null
})
/** The concurrency a key gets when none is sent (the placeholder says so). */
const DEFAULT_CONCURRENCY = 5
/** Optional limits: closed for a new key; open when editing a key that has a cap, a non-default concurrency or an IP list set. */
const more = ref(
  !!(k && (k.quota || k.rate_limit_5h || k.rate_limit_1d || k.rate_limit_7d || (k.max_concurrency != null && k.max_concurrency !== DEFAULT_CONCURRENCY) || k.ip_whitelist?.length || k.ip_blacklist?.length))
)
const moreId = `${uid}-limits`

/**
 * `groups` only holds groups this UI offers. A key already bound to another
 * group keeps it as a neutral option so editing other fields does not move it.
 */
const currentOther = computed(() => {
  const id = k?.group_id
  if (!id || props.groups.some((g) => g.id === id)) return null
  // Off the list for another reason (disabled, subscription ended): a Claude group keeps its name.
  const platform = k?.group?.platform
  if (platform && !isAllowedPlatform(platform)) return { id, name: t('keys.otherGroup') }
  return { id, name: (k?.group ? groupLabel(k.group, t) : '') || `#${id}` }
})
/**
 * v-model.number yields "" for a cleared input and the raw string for
 * unparsable text, so every numeric field is normalised here: empty → null,
 * otherwise a finite number that passes the field's own check.
 */
type NumRule = { int?: boolean; min: number }
function readNum(raw: unknown, rule: NumRule): { ok: boolean; value: number | null } {
  if (raw === '' || raw === null || raw === undefined) return { ok: true, value: null }
  const n = typeof raw === 'number' ? raw : Number(raw)
  if (!Number.isFinite(n) || n < rule.min || (rule.int && !Number.isInteger(n))) return { ok: false, value: null }
  return { ok: true, value: n }
}
const rules: Record<'quota' | 'expires_in_days' | 'max_concurrency' | 'rate_limit_5h' | 'rate_limit_1d' | 'rate_limit_7d', NumRule> = {
  quota: { min: 0 },
  expires_in_days: { int: true, min: 0 },
  max_concurrency: { int: true, min: 1 },
  rate_limit_5h: { min: 0 },
  rate_limit_1d: { min: 0 },
  rate_limit_7d: { min: 0 }
}
const badFields = computed(() => (Object.keys(rules) as Array<keyof typeof rules>).filter((k) => !readNum(form[k], rules[k]).ok))

/** What a plan costs, in plain words (an ask plan: its owners' price range; hosted: the hosting wording). */
function planPrice(g: Group): string {
  if (isAskGroup(g)) {
    const r = groupAskRange(g)
    return r ? t('keys.market.planRange', { min: priceText(r.min), max: priceText(r.max) }) : t('keys.market.askGroupRateNoRange')
  }
  if (isHostedGroup(g)) return groupRateText(g, props.rates, t)
  const r = groupRate(g, props.rates)
  // An unreadable rate is said as unknown, never as a number.
  return t('keys.planFixed', { rate: typeof r === 'number' && Number.isFinite(r) ? feeRate(r) : '—' })
}

/**
 * Per-model multiples of a plan ("Fable models count 2.5×"), from its model_rate_multipliers; "" when it has
 * none or the server does not say (older server): unknown is never shown as 1×.
 */
function planModelRates(g: Partial<Group> | null | undefined): string {
  return modelRateItems(g?.model_rate_multipliers)
    .map((i) => t('keys.modelRate', { name: i.label, rate: i.num }))
    .join(' · ')
}
/** The key's own group when it is kept as a neutral option (not in `groups`); none for another platform (named neutrally too). */
const currentOtherRates = computed(() => {
  const g = k?.group
  if (!currentOther.value || !g || g.id !== currentOther.value.id || (g.platform && !isAllowedPlatform(g.platform))) return ''
  return planModelRates(g)
})
/** The one-line help under the plans, only when some plan has a model multiple. */
const anyModelRates = computed(() => !!currentOtherRates.value || props.groups.some((g) => planModelRates(g) !== ''))

/* ---------- 最高价 (ask tiers) ---------- */
/** The picked group: one this UI offers, else the key's own (kept as a neutral option). */
const pickedGroup = computed<Partial<Group> | null>(() => props.groups.find((g) => g.id === form.group_id) ?? (k?.group && k.group.id === form.group_id ? k.group : null))
const askGroup = computed(() => isAskGroup(pickedGroup.value))
const askRange = computed(() => groupAskRange(pickedGroup.value))
/** The stored 最高价 as an editable text ("0.4000" → "0.4"). */
function storedCap(v: string | null | undefined): string {
  if (!v) return ''
  const c = checkCap(v, null)
  return 'cap' in c ? c.cap : v
}
/** The 最高价 as the form opened (later replacements of the key object do not move it). */
const openedCap = k?.market_max_rate ?? null
const capInput = ref(storedCap(openedCap))
/** A stored 最高价 is checked at once: one below a raised tier minimum blocks every save until it is raised. */
const capTouched = ref(!!k?.market_max_rate)
const capCheck = computed(() => (askGroup.value ? checkCap(capInput.value, askRange.value?.min) : null))
const capError = computed(() => {
  const c = capCheck.value
  if (!c || !('problem' in c) || !capTouched.value) return ''
  return t(`keys.market.cap_${c.problem}`, { min: priceText(askRange.value?.min) })
})

const valid = computed(
  () => form.name.trim().length > 0 && form.name.trim().length <= 100 && badFields.value.length === 0 && (!capCheck.value || 'cap' in capCheck.value)
)

const formEl = ref<HTMLFormElement | null>(null)
const badInput = ref(false)
/** A half-typed number ("1e") reads as "" with validity.badInput; checked while typing so it is never hidden. */
function syncBadInput(): void {
  badInput.value = !!formEl.value && Array.from(formEl.value.querySelectorAll<HTMLInputElement>('input[type=number]')).some((i) => i.validity.badInput)
}
/** Every numeric field is an optional limit: while one is invalid (also a stored one) the section stays open. */
const limitsShown = computed(
  () => more.value || badFields.value.length > 0 || badInput.value || props.error?.field === 'max_concurrency' || props.error?.field === 'ip'
)

function submit(): void {
  // A half-typed number ("1e") reports value "" with validity.badInput; treat it as invalid, not as cleared.
  syncBadInput()
  capTouched.value = true
  if (badInput.value || !valid.value || props.busy) return
  const cap = capCheck.value
  const send = cap && 'cap' in cap && (!k || !samePrice(cap.cap, openedCap)) ? cap.cap : null
  const out: KeyFormValue = { ...form, name: form.name.trim(), market_max_rate: send }
  for (const k of Object.keys(rules) as Array<keyof typeof rules>) out[k] = readNum(form[k], rules[k]).value
  emit('submit', out)
}
</script>

<template>
  <form ref="formEl" class="space-y-5" novalidate @submit.prevent="submit">
    <label class="block max-w-md">
      <span class="label">{{ t('keys.name') }}</span>
      <input v-model="form.name" class="field mt-1" maxlength="100" required autofocus :placeholder="t('keys.namePlaceholder')" />
    </label>

    <fieldset data-testid="key-plan">
      <legend class="label">{{ t('keys.group') }}</legend>
      <div class="mt-1 border-y border-rule">
        <label v-if="currentOther" class="flex cursor-pointer flex-wrap items-baseline gap-x-3 gap-y-0.5 border-b border-rule-soft px-1 py-2.5 last:border-b-0" data-testid="key-plan-option">
          <input v-model="form.group_id" type="radio" :name="`${uid}-plan`" :value="currentOther.id" class="translate-y-0.5" />
          <span class="text-sm font-medium">{{ currentOther.name }}</span>
          <span v-if="currentOtherRates" class="basis-full text-xs text-ink-2 sm:pl-[1.5625rem]" data-testid="key-plan-model-rate">{{ currentOtherRates }}</span>
        </label>
        <label
          v-for="g in groups"
          :key="g.id"
          class="flex cursor-pointer flex-wrap items-baseline gap-x-3 gap-y-0.5 border-b border-rule-soft px-1 py-2.5 last:border-b-0"
          data-testid="key-plan-option"
        >
          <input v-model="form.group_id" type="radio" :name="`${uid}-plan`" :value="g.id" class="translate-y-0.5" />
          <span class="text-sm font-medium">{{ groupLabel(g, t) }}</span>
          <span class="text-xs text-ink-2" data-testid="key-plan-price">{{ planPrice(g) }}</span>
          <span v-if="planModelRates(g)" class="basis-full text-xs text-ink-2 sm:pl-[1.5625rem]" data-testid="key-plan-model-rate">{{ planModelRates(g) }}</span>
        </label>
      </div>
      <p v-if="anyModelRates" class="mt-1.5 max-w-2xl text-xs text-ink-3" data-testid="key-model-rate-help">{{ t('keys.modelRateHelp') }}</p>
    </fieldset>

    <div v-if="askGroup" data-testid="key-cap">
      <label class="block">
        <span class="label">{{ t('keys.market.capLabel') }} <span class="text-seal">*</span></span>
        <span class="mt-1 flex items-center gap-2">
          <input
            v-model="capInput"
            class="field num w-32"
            type="text"
            inputmode="decimal"
            autocomplete="off"
            required
            :aria-invalid="capError || error?.field === 'cap' ? 'true' : undefined"
            :aria-describedby="[`${uid}-cap-hint`, askRange && `${uid}-cap-range`, (capError || error?.field === 'cap') && `${uid}-cap-error`].filter(Boolean).join(' ')"
            data-testid="key-cap-input"
            @input="capTouched = true"
          />
          <span class="text-sm text-ink-2">{{ t('keys.market.capUnit') }}</span>
        </span>
      </label>
      <p :id="`${uid}-cap-hint`" class="mt-1.5 max-w-2xl text-xs text-ink-2">{{ t('keys.market.capHint') }}</p>
      <p v-if="askRange" :id="`${uid}-cap-range`" class="mt-0.5 text-xs text-ink-3" data-testid="key-cap-range">{{ t('keys.market.capRange', { min: priceText(askRange.min), max: priceText(askRange.max) }) }}</p>
      <p v-if="capError" :id="`${uid}-cap-error`" class="mt-1 text-xs text-seal" role="alert" data-testid="key-cap-error">{{ capError }}</p>
      <p v-else-if="error?.field === 'cap'" :id="`${uid}-cap-error`" class="mt-1 text-xs text-seal" role="alert" data-testid="key-server-error">{{ error.text }}</p>
    </div>

    <div>
      <button
        type="button"
        class="btn btn-quiet btn-sm -ml-2"
        :aria-expanded="limitsShown"
        :aria-controls="moreId"
        data-testid="key-more"
        @click="more = !limitsShown"
      >
        <Icon name="chevronRight" :size="14" class="transition-transform duration-150" :class="limitsShown && 'rotate-90'" />{{ t('keys.moreLimits') }}
      </button>
      <p v-if="!limitsShown" class="mt-0.5 text-xs text-ink-3">{{ initial ? t('keys.moreLimitsHintEdit') : t('keys.moreLimitsHint') }}</p>
      <div v-show="limitsShown" :id="moreId" @input="syncBadInput" class="mt-3 space-y-4" data-testid="key-limits">
        <div class="grid gap-4 sm:grid-cols-3">
          <label class="block">
            <span class="label">{{ t('keys.quota') }} <span class="text-ink-3">· {{ t('keys.quotaHint') }}</span></span>
            <input v-model.number="form.quota" :aria-invalid="badFields.includes('quota') ? 'true' : undefined" class="field num mt-1" type="number" min="0" step="0.01" inputmode="decimal" placeholder="0" />
          </label>
          <label v-if="!initial" class="block">
            <span class="label">{{ t('keys.expiresIn') }} <span class="text-ink-3">· {{ t('keys.expiresHint') }}</span></span>
            <input v-model.number="form.expires_in_days" :aria-invalid="badFields.includes('expires_in_days') ? 'true' : undefined" class="field num mt-1" type="number" min="0" step="1" inputmode="numeric" placeholder="0" />
          </label>
          <label class="block">
            <span class="label">{{ t('keys.concurrency') }}</span>
            <input
              v-model.number="form.max_concurrency"
              :aria-invalid="badFields.includes('max_concurrency') || error?.field === 'max_concurrency' ? 'true' : undefined"
              :aria-describedby="error?.field === 'max_concurrency' ? `${uid}-concurrency-error` : undefined"
              class="field num mt-1"
              type="number"
              min="1"
              step="1"
              inputmode="numeric"
              :placeholder="t('keys.concurrencyDefault')"
            />
            <span v-if="error?.field === 'max_concurrency'" :id="`${uid}-concurrency-error`" class="mt-1 block text-xs text-seal" role="alert" data-testid="key-server-error">{{ error.text }}</span>
          </label>
        </div>
        <div class="grid gap-4 sm:grid-cols-3">
          <label class="block">
            <span class="label">{{ t('keys.limit5h') }}</span>
            <input v-model.number="form.rate_limit_5h" :aria-invalid="badFields.includes('rate_limit_5h') ? 'true' : undefined" class="field num mt-1" type="number" min="0" step="0.01" placeholder="0" />
          </label>
          <label class="block">
            <span class="label">{{ t('keys.limit1d') }}</span>
            <input v-model.number="form.rate_limit_1d" :aria-invalid="badFields.includes('rate_limit_1d') ? 'true' : undefined" class="field num mt-1" type="number" min="0" step="0.01" placeholder="0" />
          </label>
          <label class="block">
            <span class="label">{{ t('keys.limit7d') }}</span>
            <input v-model.number="form.rate_limit_7d" :aria-invalid="badFields.includes('rate_limit_7d') ? 'true' : undefined" class="field num mt-1" type="number" min="0" step="0.01" placeholder="0" />
          </label>
        </div>
        <div class="grid gap-4 sm:grid-cols-2">
          <label class="block">
            <span class="label">{{ t('keys.ipAllow') }}</span>
            <textarea v-model="form.ip_whitelist" class="field mt-1 h-20 py-2 font-mono text-xs" :placeholder="t('keys.ipHint')" />
          </label>
          <label class="block">
            <span class="label">{{ t('keys.ipDeny') }}</span>
            <textarea v-model="form.ip_blacklist" class="field mt-1 h-20 py-2 font-mono text-xs" :placeholder="t('keys.ipHint')" />
          </label>
        </div>
        <p v-if="error?.field === 'ip'" class="text-xs text-seal" role="alert" data-testid="key-server-error">{{ error.text }}</p>
      </div>
    </div>

    <p v-if="badFields.length || badInput" class="text-sm text-seal" role="alert">{{ t('keys.invalidNumbers') }}</p>
    <p v-if="error && error.field === null" class="text-sm text-seal" role="alert" data-testid="key-server-error">{{ error.text }}</p>
    <div class="flex gap-2 pt-1">
      <button type="submit" class="btn btn-primary" :disabled="busy || !valid">{{ initial ? t('common.save') : t('keys.create') }}</button>
      <button type="button" class="btn btn-line" :disabled="busy" @click="emit('cancel')">{{ t('common.cancel') }}</button>
    </div>
  </form>
</template>
