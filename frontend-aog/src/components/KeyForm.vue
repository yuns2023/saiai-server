<script setup lang="ts">
/**
 * Create or edit a key. Limits are tucked behind "More limits". On a
 * free-price (ask) tier the key needs a 最高价: only accounts selling at or
 * below it serve the key, and it pays the actual sell price.
 */
import { computed, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import type { ApiKey, Group } from '@/types'
import { groupLabel, groupRateText } from '@/lib/hosted'
import { checkCap, groupAskRange, isAskGroup, priceText, samePrice } from '@/lib/market'
import { isAllowedPlatform } from '@/lib/platforms'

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

const props = defineProps<{ groups: Group[]; rates: Record<number, number>; initial?: ApiKey | null; busy?: boolean }>()
const emit = defineEmits<{ submit: [value: KeyFormValue]; cancel: [] }>()
const { t } = useI18n()

const k = props.initial
const form = reactive<KeyFormValue>({
  name: k?.name ?? '',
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
const more = ref(!!(k && (k.rate_limit_5h || k.rate_limit_1d || k.rate_limit_7d || k.ip_whitelist?.length || k.ip_blacklist?.length)))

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

function submit(): void {
  // A half-typed number ("1e") reports value "" with validity.badInput; treat it as invalid, not as cleared.
  badInput.value = !!formEl.value && Array.from(formEl.value.querySelectorAll<HTMLInputElement>('input[type=number]')).some((i) => i.validity.badInput)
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
  <form ref="formEl" class="space-y-4" novalidate @submit.prevent="submit">
    <div class="grid gap-4 sm:grid-cols-2">
      <label class="block">
        <span class="label">{{ t('keys.name') }}</span>
        <input v-model="form.name" class="field mt-1" maxlength="100" required autofocus :placeholder="t('keys.namePlaceholder')" />
      </label>
      <label class="block">
        <span class="label">{{ t('keys.group') }}</span>
        <select v-model="form.group_id" class="field mt-1">
          <option v-if="currentOther" :value="currentOther.id">{{ currentOther.name }}</option>
          <option v-for="g in groups" :key="g.id" :value="g.id">{{ groupLabel(g, t) }} · {{ groupRateText(g, rates, t) }}</option>
        </select>
      </label>
      <div v-if="askGroup" class="sm:col-span-2" data-testid="key-cap">
        <label class="block">
          <span class="label">{{ t('keys.market.capLabel') }} <span class="text-seal">*</span></span>
          <input
            v-model="capInput"
            class="field num mt-1 w-40"
            type="text"
            inputmode="decimal"
            autocomplete="off"
            required
            :aria-invalid="capError ? 'true' : undefined"
            data-testid="key-cap-input"
            @input="capTouched = true"
          />
        </label>
        <p class="mt-1 text-xs text-ink-2">{{ t('keys.market.capHint') }}</p>
        <p v-if="askRange" class="mt-0.5 text-xs text-ink-3" data-testid="key-cap-range">{{ t('keys.market.capRange', { min: priceText(askRange.min), max: priceText(askRange.max) }) }}</p>
        <p v-if="capError" class="mt-1 text-xs text-seal" role="alert" data-testid="key-cap-error">{{ capError }}</p>
      </div>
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
        <input v-model.number="form.max_concurrency" :aria-invalid="badFields.includes('max_concurrency') ? 'true' : undefined" class="field num mt-1" type="number" min="1" step="1" inputmode="numeric" :placeholder="t('keys.concurrencyDefault')" />
      </label>
    </div>

    <button type="button" class="btn btn-quiet btn-sm -ml-2" :aria-expanded="more" @click="more = !more">
      {{ more ? t('keys.fewerLimits') : t('keys.moreLimits') }}
    </button>
    <div v-if="more" class="grid gap-4 sm:grid-cols-3">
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
      <label class="block sm:col-span-3 md:col-span-1">
        <span class="label">{{ t('keys.ipAllow') }}</span>
        <textarea v-model="form.ip_whitelist" class="field mt-1 h-20 py-2 font-mono text-xs" :placeholder="t('keys.ipHint')" />
      </label>
      <label class="block sm:col-span-3 md:col-span-1">
        <span class="label">{{ t('keys.ipDeny') }}</span>
        <textarea v-model="form.ip_blacklist" class="field mt-1 h-20 py-2 font-mono text-xs" :placeholder="t('keys.ipHint')" />
      </label>
    </div>

    <p v-if="badFields.length || badInput" class="text-sm text-seal" role="alert">{{ t('keys.invalidNumbers') }}</p>
    <div class="flex gap-2 pt-1">
      <button type="submit" class="btn btn-primary" :disabled="busy || !valid">{{ initial ? t('common.save') : t('keys.create') }}</button>
      <button type="button" class="btn btn-line" :disabled="busy" @click="emit('cancel')">{{ t('common.cancel') }}</button>
    </div>
  </form>
</template>
