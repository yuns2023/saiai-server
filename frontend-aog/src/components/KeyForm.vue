<script setup lang="ts">
/**
 * Create or edit a key. The default view asks only what a buyer decides: a name, a plan (group) and, on a
 * free-price (ask) plan, the 最高价 (only accounts priced at or below it serve the key; it pays the account's
 * own price). A new key's 最高价 starts at the plan maximum (accept every owner price; new sessions still try
 * lower prices first) and says so above the button while that default applies. Every key limit (spending cap,
 * expiry, concurrency, 5h / daily / 7-day caps, IP lists) and the resale choice sit in the collapsed "Optional
 * limits" section; it opens by itself when editing a key that has limits set or is a resale key, when resale
 * is picked or refused, or when a value in it is invalid. Collapsing only hides it (v-show): its values are
 * still submitted. A disabled 创建 / 保存 always has its reason on screen.
 *
 * Resale: when the site allows it (`resaleEnabled`) a new key on a non-subscription plan is either for the
 * owner's own use or for resale at a multiple of the standard price. The mode is fixed at creation; editing a
 * resale key can only change its multiple. The submitted value is a snapshot: `resale_rate` is the multiple to
 * send, or null to send nothing (a normal key, or an unchanged multiple).
 */
import { computed, nextTick, onMounted, reactive, ref, useId, watch } from 'vue'
import { getActivePinia } from 'pinia'
import { useI18n } from 'vue-i18n'
import type { ApiKey, Group } from '@/types'
import Icon from './Icon.vue'
import CommunityLink from './CommunityLink.vue'
import { useAdminContact } from '@/lib/contact'
import { feeRate, groupLabel, groupRate, groupRateText, isHostedGroup } from '@/lib/hosted'
import { checkCap, groupAskRange, isAskGroup, listPercent, listPercentTimes, priceText, rateUnits, samePrice } from '@/lib/market'
import { isAllowedPlatform, isSupportedPlatform, PLATFORM_META, PLATFORM_ORDER, type PlatformVisibility, type SupportedPlatform } from '@/lib/platforms'
import { modelRateItems } from '@/lib/modelRates'
import { checkResaleRate, isResaleKey, RESALE_RATE_MAX, RESALE_RATE_MIN, resaleExample, resaleGroupUnsupported, resaleRateText } from '@/lib/resale'
import { codePointLength, KEY_NAME_MAX } from '@/lib/textLength'
import { NO_DATA, planSupply, useStatusRead } from '@/lib/statusLadder'
import { useAppStore } from '@/stores/app'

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
  /**
   * The resale multiple to send: a new key created for resale, or a resale key whose multiple changed from
   * the one the form opened with; null = omit it (a normal key, or the stored multiple is kept). Never sent as null.
   */
  resale_rate: string | null
}

/** A refused save, said in the form: next to its field when the server names one, else above the buttons. */
export interface KeyFormError {
  field: 'name' | 'max_concurrency' | 'ip' | 'cap' | 'resale' | null
  text: string
  /** The server's reason code, when known (a resale refusal uses it to decide what must change before sending again). */
  code?: string
}

const props = defineProps<{
  groups: Group[]
  rates: Record<number, number>
  initial?: ApiKey | null
  busy?: boolean
  error?: KeyFormError | null
  /** The site lets new keys be created for resale (public setting key_resale_enabled). */
  resaleEnabled?: boolean
  /** A user discount applies to this user's charges: the model-multiplier example says it leaves it out. */
  userDiscount?: boolean
  /**
   * The user's plan rates (shown on fixed and hosted plans) for a new key: creating waits while they load and
   * says so when the read failed (with 重试). Absent = ready (an edit, or a caller without that read).
   */
  ratesState?: 'loading' | 'ok' | 'failed'
  /** After a "resale turned off" refusal, the settings are being read again ('checking') or that read failed. */
  resaleHold?: 'checking' | 'failed' | null
  /** Optional platform visibility override (defaults to reactive app store platformVisibility). */
  platformVisibility?: PlatformVisibility
}>()
const emit = defineEmits<{ submit: [value: KeyFormValue]; cancel: []; 'retry-rates': []; 'recheck-resale': [] }>()
const { t } = useI18n()
const needsAdmin = useAdminContact()
const activePinia = getActivePinia()
const app = activePinia ? useAppStore(activePinia) : null
const visibility = computed<PlatformVisibility>(() => props.platformVisibility ?? app?.platformVisibility ?? {})

interface PlanSection {
  platform: SupportedPlatform
  label: string
  groups: Group[]
}

const planSections = computed<PlanSection[]>(() => {
  const byPlatform = new Map<SupportedPlatform, Group[]>()
  for (const g of props.groups) {
    if (!isSupportedPlatform(g.platform)) continue
    const list = byPlatform.get(g.platform)
    if (list) list.push(g)
    else byPlatform.set(g.platform, [g])
  }
  return PLATFORM_ORDER.filter((p) => byPlatform.has(p)).map((p) => ({
    platform: p,
    label: PLATFORM_META[p].displayName,
    groups: byPlatform.get(p)!
  }))
})

/** Group plans under platform segmented control only when offered groups span 2+ distinct platforms. */
const multiPlatformPlans = computed(() => planSections.value.length > 1)
const firstListedGroupId = computed(() => (multiPlatformPlans.value ? planSections.value[0]?.groups[0]?.id : props.groups[0]?.id) ?? null)

const PLATFORM_DEFAULT_KEY_NAME: Record<SupportedPlatform, string> = {
  anthropic: 'Claude Key',
  openai: 'Codex Key',
  antigravity: 'Antigravity Key',
  grok: 'Grok Key'
}

const k = props.initial
const uid = useId()
const nameInput = ref<HTMLInputElement | null>(null)
const nameTouched = ref(false)

function platformForGroup(groupId: number | null): SupportedPlatform | null {
  if (groupId == null) return null
  const listed = props.groups.find((g) => g.id === groupId)
  if (listed && isSupportedPlatform(listed.platform)) return listed.platform
  if (k?.group && k.group.id === groupId && isSupportedPlatform(k.group.platform)) return k.group.platform
  return null
}

const selectedPlatform = ref<SupportedPlatform | null>(
  platformForGroup(k?.group_id ?? firstListedGroupId.value) ?? planSections.value[0]?.platform ?? null
)

const activePlatform = computed<SupportedPlatform | null>(() => {
  const secs = planSections.value
  if (!secs.length) return null
  if (selectedPlatform.value && secs.some((s) => s.platform === selectedPlatform.value)) return selectedPlatform.value
  const currentPlat = platformForGroup(form.group_id)
  if (currentPlat && secs.some((s) => s.platform === currentPlat)) return currentPlat
  return secs[0].platform
})

const visibleGroups = computed<Group[]>(() => {
  if (!multiPlatformPlans.value) return props.groups
  return planSections.value.find((s) => s.platform === activePlatform.value)?.groups ?? []
})

function defaultKeyName(): string {
  const plat = selectedPlatform.value ?? planSections.value[0]?.platform ?? null
  if (multiPlatformPlans.value && plat) return PLATFORM_DEFAULT_KEY_NAME[plat]
  return t('keys.defaultName')
}

const form = reactive<KeyFormValue>({
  // A new key starts with a usable name, so creating one needs no typing.
  name: k ? (k.name ?? '') : defaultKeyName(),
  group_id: k?.group_id ?? firstListedGroupId.value,
  quota: k?.quota ? k.quota : null,
  expires_in_days: null,
  max_concurrency: k?.max_concurrency ?? null,
  rate_limit_5h: k?.rate_limit_5h || null,
  rate_limit_1d: k?.rate_limit_1d || null,
  rate_limit_7d: k?.rate_limit_7d || null,
  ip_whitelist: (k?.ip_whitelist ?? []).join('\n'),
  ip_blacklist: (k?.ip_blacklist ?? []).join('\n'),
  market_max_rate: null,
  resale_rate: null
})

watch(planSections, (secs) => {
  if (!secs.length) {
    selectedPlatform.value = null
    return
  }
  if (selectedPlatform.value && secs.some((s) => s.platform === selectedPlatform.value)) return
  const currentPlat = platformForGroup(form.group_id)
  selectedPlatform.value = currentPlat && secs.some((s) => s.platform === currentPlat) ? currentPlat : secs[0].platform
})

watch(
  () => [multiPlatformPlans.value, activePlatform.value] as const,
  ([multi, plat]) => {
    if (k || nameTouched.value) return
    form.name = multi && plat ? PLATFORM_DEFAULT_KEY_NAME[plat] : t('keys.defaultName')
  }
)

function selectPlatform(platform: SupportedPlatform): void {
  selectedPlatform.value = platform
  const sec = planSections.value.find((s) => s.platform === platform)
  if (!sec) return
  if (!sec.groups.some((g) => g.id === form.group_id)) {
    form.group_id = sec.groups[0]?.id ?? null
  }
}

onMounted(() => {
  void nextTick(() => {
    const el = nameInput.value
    if (!el || !el.isConnected) return
    el.focus()
    if (!k) el.select()
  })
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
  // Off the list for another reason (disabled, subscription ended): a supported-platform group keeps its name.
  const platform = k?.group?.platform
  if (platform && !isAllowedPlatform(platform, visibility.value)) return { id, name: t('keys.otherGroup') }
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

/**
 * What a plan costs, in plain words. An ask plan: its owners' price range as percents of the official price
 * ("号主定价：官方价的 3%–30%"); fixed and hosted plans keep their own wording (no percent).
 */
function planPrice(g: Group): string {
  if (isAskGroup(g) || isHostedGroup(g)) return groupRateText(g, props.rates, t)
  const r = groupRate(g, props.rates)
  // An unreadable rate is said as unknown, never as a number.
  return t('keys.planFixed', { rate: typeof r === 'number' && Number.isFinite(r) ? feeRate(r) : '—' })
}

/**
 * Per-model multiples of a plan ("Fable 按 2.5 倍计"), from its model_rate_multipliers; "" when it has none or
 * the server does not say (older server): unknown is never shown as 1×. On the picked ask plan each multiple
 * carries a worked example from the 最高价 now in the field ("例：14% → 35%"), computed exactly.
 */
function planModelParts(g: Partial<Group> | null | undefined): { line: string; example: string }[] {
  const cap = g && g.id === form.group_id && isAskGroup(g) ? effectiveCap(capValue.value, groupAskRange(g)?.max) : null
  const from = cap ? listPercent(cap) : null
  return modelRateItems(g?.model_rate_multipliers).map((i) => {
    const line = t('keys.modelRate', { name: i.label, rate: i.num })
    // A free model (multiple 0) keeps its line; it gets no example (never "→ 0%").
    const to = from && i.rate > 0 ? listPercentTimes(cap, i.num) : null
    return { line, example: from && to ? t(props.userDiscount ? 'keys.modelRateExampleDiscount' : 'keys.modelRateExample', { from, to }) : '' }
  })
}
/** The highest owner price the key can meet: its 最高价, or the plan maximum when the 最高价 is above it. */
function effectiveCap(cap: string | null, max: string | null | undefined): string | null {
  const c = rateUnits(cap)
  const hi = rateUnits(max)
  if (c === null) return null
  return hi !== null && c > hi ? (max as string) : cap
}
function planModelRates(g: Partial<Group> | null | undefined): string {
  return planModelParts(g)
    .map((p) => p.line + p.example)
    .join(' · ')
}
/** The key's own group when it is kept as a neutral option (not in `groups`); none for an unsupported platform (named neutrally too). */
const currentOtherRates = computed(() => {
  const g = k?.group
  if (!currentOther.value || !g || g.id !== currentOther.value.id || (g.platform && !isAllowedPlatform(g.platform, visibility.value))) return ''
  return planModelRates(g)
})
/** Some plan has a model multiple (else no plan line mentions one). */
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
/**
 * The user typed in the 最高价 field (clearing it counts). Only this stops the default from following the plan:
 * a stored value or a submit never sets it.
 */
const capEdited = ref(false)
/**
 * A new key's 最高价 defaults to the picked plan's maximum while the user has not edited it: it follows a change
 * of plan, and a plan read that arrives later for the same plan. The plan id and its maximum are read together
 * and the id is checked again when applying, so a range belonging to a plan no longer picked never fills the
 * field. Editing a key never fills it (its stored value, or its missing one, stays as it is).
 */
watch(
  () => {
    const id = form.group_id
    const g = pickedGroup.value
    return { id, max: g && g.id === id ? (groupAskRange(g)?.max ?? null) : null }
  },
  ({ id, max }) => {
    if (k || capEdited.value || id !== form.group_id) return
    capInput.value = max ? storedCap(max) : ''
  },
  { immediate: true }
)
/** Every problem is said at once (also a stored value below a raised tier minimum): a disabled button always has its reason on screen. */
const capCheck = computed(() => (askGroup.value ? checkCap(capInput.value, askRange.value?.min) : null))
/** The valid 最高价 now in the field (normalised), or null. */
const capValue = computed(() => {
  const c = capCheck.value
  return c && 'cap' in c ? c.cap : null
})
const capError = computed(() => {
  const c = capCheck.value
  if (!c || !('problem' in c)) return ''
  const r = askRange.value
  // The example is the plan's own maximum, never a number above it; without a range there is no example.
  if (c.problem === 'invalid' && !r) return t('keys.market.cap_invalidNoExample')
  // Below the minimum says what the server's refusal says (one text for both).
  const key = c.problem === 'belowMin' ? 'keys.market.errors.MARKET_CAP_BELOW_MIN' : `keys.market.cap_${c.problem}`
  return t(key, { min: priceText(r?.min), max: priceText(r?.max) })
})
/** The field as a percent of the list price ("= 官方价的 14%"); nothing for an empty, malformed or 0 value. */
const capPercent = computed(() => (askGroup.value ? listPercent(capInput.value) : null))
/** Above the plan maximum: allowed (said, never blocked or cut). */
const capAboveMax = computed(() => {
  const r = askRange.value
  const v = rateUnits(capValue.value)
  const hi = rateUnits(r?.max)
  return v !== null && hi !== null && v > hi
})

interface CapPreset {
  id: 'min' | 'mid' | 'max'
  value: string
  label: string
}

function unitsToNormalized(u: number): string {
  const int = Math.floor(u / 10_000)
  const frac = String(u % 10_000).padStart(4, '0').replace(/0+$/, '')
  return frac ? `${int}.${frac}` : String(int)
}

/** Up to 3 quick presets (min / mid / max) derived from the current ask range; hidden when min === max. */
const capPresets = computed<CapPreset[]>(() => {
  const r = askRange.value
  if (!r) return []
  const minU = rateUnits(r.min)
  const maxU = rateUnits(r.max)
  const stepU = rateUnits(r.step)
  if (minU === null || maxU === null || minU >= maxU) return []
  const out: CapPreset[] = []
  const push = (id: CapPreset['id'], u: number) => {
    const value = unitsToNormalized(u)
    const pct = listPercent(value)
    if (!pct) return
    out.push({ id, value, label: t(`keys.market.capPreset_${id}`, { pct }) })
  }
  push('min', minU)
  const rawMid = Math.round((minU + maxU) / 2)
  const snappedMid = stepU && stepU > 0 ? minU + Math.round((rawMid - minU) / stepU) * stepU : rawMid
  if (snappedMid > minU && snappedMid < maxU) push('mid', snappedMid)
  push('max', maxU)
  return out
})

function applyCapPreset(value: string): void {
  capInput.value = value
  capEdited.value = true
}

/*
 * What this 最高价 finds right now, from the public status page's price ladder (the same anonymous read for
 * everyone). Read when the form opens and when that read expires; typing and changing plan recompute from it,
 * matched on the plan's group id and checked against the plan's price range the form shows; a read still out
 * when the plan changes is not used. Anything unverifiable (empty or invalid field, a plan the page does not
 * list, a ladder of another range, the page switched off, a failed or stale read) says "—"; 没有空号 is said only
 * for the cap itself or, named as such, for a cheaper step. It never blocks creating or saving.
 */
const { result: statusRead, now: statusNow, receivedAt: statusAt } = useStatusRead(
  () => props.groups.some((g) => isAskGroup(g)) || isAskGroup(k?.group),
  () => form.group_id
)
const capSupplyText = computed(() => {
  const s = planSupply(statusRead.value, form.group_id, capValue.value, askRange.value, statusNow.value, statusAt.value)
  if (s.kind === 'maintenance') return t('keys.market.supply', { state: t('status.maintenanceTitle') })
  if (s.kind === 'exact') return t('keys.market.supply', { state: t(`status.ladder.state.${s.state}`) })
  if (s.kind === 'reference' && s.state === 'none') return t('keys.market.supplyReferenceNone', { pct: listPercent(s.step) ?? NO_DATA })
  if (s.kind === 'reference') return t('keys.market.supplyReference', { pct: listPercent(s.step) ?? NO_DATA, state: t(`status.ladder.state.${s.state}`) })
  return t('keys.market.supply', { state: NO_DATA })
})

/* ---------- Resale ---------- */
/** Editing a key created for resale: its mode is fixed, only the multiple can change. */
const editingResale = isResaleKey(k)
/**
 * The stored multiple the input is compared with: as the form opened, then whatever a later read of this key
 * says (e.g. the list read again after a save whose outcome was unknown, or another session changed it).
 */
const storedResale = ref<string | null>(editingResale ? (k?.resale_rate ?? null) : null)
/** New key: "self" (the default) or "resale", as picked; whether resale applies also depends on the plan and the switch. */
const mode = ref<'self' | 'resale'>('self')
const resaleInput = ref(storedResale.value ? resaleRateText(storedResale.value) : '')
/** The owner typed in the multiple since it was last filled from the stored price. */
const resaleEdited = ref(false)
watch(
  () => props.initial?.resale_rate,
  (v) => {
    if (!editingResale || typeof v !== 'string' || !v.trim()) return
    storedResale.value = v
    // An untouched input follows the stored price (so saving another field never sends the old price back);
    // a draft the owner typed is kept, and is sent because it differs from the new stored price.
    if (!resaleEdited.value) resaleInput.value = resaleRateText(v)
  }
)
const groupBlocksResale = computed(() => resaleGroupUnsupported(pickedGroup.value))
/** The choice is offered: a new key, the site switch on, a plan that can carry resale keys. */
const resaleOffered = computed(() => !k && props.resaleEnabled === true && !!pickedGroup.value && !groupBlocksResale.value)
/**
 * Resale was picked but can no longer apply (subscription plan picked, or the switch went off). The save is
 * blocked until the owner picks an eligible plan or explicitly switches to "Use it myself": a key meant to be
 * handed over must never be created as a normal key (its holder would see the owner's balance).
 */
const resaleBlocked = computed<'subscription' | 'off' | 'plan' | null>(() => {
  if (k || mode.value !== 'resale' || resaleOffered.value) return null
  if (props.resaleEnabled !== true) return 'off'
  return pickedGroup.value ? 'subscription' : 'plan'
})
/** The new key will be created for resale. */
const creatingResale = computed(() => resaleOffered.value && mode.value === 'resale')
// Picking resale for a new key opens the limits (a total limit is advised there) and they stay open after
// switching back to "Use it myself"; "Use it myself" alone never opens them.
watch(mode, (m) => {
  if (m === 'resale' && !k) more.value = true
})
/** The form edits a multiple: a new resale key, or an existing resale key. */
const resaleActive = computed(() => creatingResale.value || editingResale)
const resaleCheck = computed(() => (resaleActive.value ? checkResaleRate(resaleInput.value) : null))
const resaleError = computed(() => {
  const c = resaleCheck.value
  if (!c || !('problem' in c)) return ''
  return t(`keys.resale.rate_${c.problem}`, { min: RESALE_RATE_MIN, max: RESALE_RATE_MAX })
})
/** A resale key cannot move to a subscription plan (the server refuses it too). */
const resaleGroupError = computed(() => editingResale && groupBlocksResale.value)
const example = computed(() => (resaleActive.value ? resaleExample(resaleInput.value, pickedGroup.value?.model_rate_multipliers) : null))
const exampleText = computed(() => {
  const e = example.value
  if (!e) return ''
  const models = e.models.map((m) => t('keys.resale.exampleModel', { name: m.label, amount: m.amount })).join(t('keys.resale.exampleSep'))
  return models ? t('keys.resale.exampleWithModels', { base: e.base, amount: e.amount, models }) : t('keys.resale.example', { base: e.base, amount: e.amount })
})

/** What the last submit carried for resale: a refusal of it stays in force until one of these changes. */
const lastSent = ref<{ group_id: number | null; mode: 'self' | 'resale'; resale: string } | null>(null)
/** The multiple as compared with the refused one: normalised when valid ("0.30" = "0.3"), else as typed. */
function resaleKey(): string {
  const c = checkResaleRate(resaleInput.value)
  return 'rate' in c ? c.rate : resaleInput.value.trim()
}
/**
 * A resale refusal still applies until the field it is about changes (or a new key is switched to "Use it
 * myself"): KEY_RESALE_GROUP_UNSUPPORTED → the plan; KEY_RESALE_RATE_INVALID → the multiple (normalised, so
 * "0.30" is still "0.3"); KEY_RESALE_DISABLED → until a fresh settings read says resale is on (the page keeps
 * `resaleEnabled` false meanwhile); anything else → plan, mode and multiple all unchanged. The message and the
 * block on sending follow this one rule. A refusal this form did not send (no snapshot) is shown, not enforced.
 */
const resaleRefusalShown = computed(() => {
  const e = props.error
  if (e?.field !== 'resale') return false
  const s = lastSent.value
  if (!s) return true
  if (!k && s.mode === 'resale' && mode.value !== 'resale') return false
  switch (e.code) {
    case 'KEY_RESALE_DISABLED':
      return props.resaleEnabled !== true
    case 'KEY_RESALE_GROUP_UNSUPPORTED':
      return s.group_id === form.group_id
    case 'KEY_RESALE_RATE_INVALID':
      return s.resale === resaleKey()
    default:
      return s.group_id === form.group_id && s.mode === mode.value && s.resale === resaleKey()
  }
})
const resaleRefused = computed(() => resaleRefusalShown.value && !!lastSent.value)
/** A server refusal about resale is said in the resale block when it is on screen, else above the buttons. */
const resaleErrorShownInBlock = computed(() => resaleRefusalShown.value && (resaleActive.value || !!resaleBlocked.value))
/**
 * The resale choice must be on screen: editing a resale key, resale picked (also when it can no longer apply),
 * or a resale refusal. Folding it away could otherwise hide that a key meant for handover would be created as
 * a normal key.
 */
const resaleForcesOpen = computed(() => editingResale || (!k && mode.value === 'resale') || !!resaleBlocked.value || props.error?.field === 'resale')

/** The name as the server counts it (characters, not UTF-16 units; the native maxlength would cut early). */
const nameTooLong = computed(() => codePointLength(form.name.trim()) > KEY_NAME_MAX)
const nameEmpty = computed(() => form.name.trim().length === 0)
/** Said under the name field: the form's own check, or the server's refusal (field 'name'). */
const nameError = computed(() =>
  nameEmpty.value
    ? t('keys.errors.nameEmpty')
    : nameTooLong.value
      ? t('keys.errors.nameTooLong', { max: KEY_NAME_MAX })
      : props.error?.field === 'name'
        ? props.error.text
        : ''
)

/**
 * The picked plan is not on the list (it went away on a later read, or no plan is offered now); an edited key's
 * own plan kept as a neutral option counts as listed. Creating or saving waits for a plan picked again.
 */
const planMissing = computed(() => {
  // A new key needs a plan; an existing key never bound to one (group_id null) can still be saved as it is.
  if (form.group_id == null) return !k
  return !props.groups.some((g) => g.id === form.group_id) && !(currentOther.value && currentOther.value.id === form.group_id)
})
const planMissingText = computed(() => (props.groups.length ? t('keys.pickPlanAgain') : t('keys.noGroups')))
/** A new key waits for the user's plan rates (shown on fixed and hosted plans) before it can be created. */
const ratesBlock = computed(() => (!k && (props.ratesState === 'loading' || props.ratesState === 'failed') ? props.ratesState : null))

/** Every condition here has its own message on screen while it holds (the button is never silently disabled). */
const valid = computed(
  () =>
    !nameEmpty.value &&
    !nameTooLong.value &&
    badFields.value.length === 0 &&
    (!capCheck.value || 'cap' in capCheck.value) &&
    (!resaleCheck.value || 'rate' in resaleCheck.value) &&
    !resaleGroupError.value &&
    !resaleBlocked.value &&
    !resaleRefused.value &&
    !planMissing.value &&
    !ratesBlock.value
)

const formEl = ref<HTMLFormElement | null>(null)
const badInput = ref(false)
/** A half-typed number ("1e") reads as "" with validity.badInput; checked while typing so it is never hidden. */
function syncBadInput(): void {
  badInput.value = !!formEl.value && Array.from(formEl.value.querySelectorAll<HTMLInputElement>('input[type=number]')).some((i) => i.validity.badInput)
}
/** Every numeric field is an optional limit: while one is invalid (also a stored one) the section stays open. */
/** Something in the section must stay on screen: the toggle cannot fold it then (it is shown disabled). */
const limitsForced = computed(
  () => resaleForcesOpen.value || badFields.value.length > 0 || badInput.value || props.error?.field === 'max_concurrency' || props.error?.field === 'ip'
)
const limitsShown = computed(() => more.value || limitsForced.value)

function submit(): void {
  // A half-typed number ("1e") reports value "" with validity.badInput; treat it as invalid, not as cleared.
  syncBadInput()
  if (badInput.value || !valid.value || props.busy) return
  const cap = capCheck.value
  const send = cap && 'cap' in cap && (!k || !samePrice(cap.cap, openedCap)) ? cap.cap : null
  // A new resale key always sends its multiple; an existing one only when it changed; a normal key never.
  const rc = resaleCheck.value
  const resale = rc && 'rate' in rc && (!editingResale || !samePrice(rc.rate, storedResale.value)) ? rc.rate : null
  lastSent.value = { group_id: form.group_id, mode: mode.value, resale: resaleKey() }
  const out: KeyFormValue = { ...form, name: form.name.trim(), market_max_rate: send, resale_rate: resale }
  for (const k of Object.keys(rules) as Array<keyof typeof rules>) out[k] = readNum(form[k], rules[k]).value
  emit('submit', out)
}
</script>

<template>
  <form ref="formEl" class="space-y-5" novalidate @submit.prevent="submit">
    <label class="block max-w-md">
      <span class="label">{{ t('keys.name') }}</span>
      <input
        ref="nameInput"
        v-model="form.name"
        class="field mt-1"
        required
        :placeholder="t('keys.namePlaceholder')"
        :aria-invalid="nameError ? 'true' : undefined"
        :aria-describedby="nameError ? `${uid}-name-error` : undefined"
        data-testid="key-name"
        @input="nameTouched = true"
      />
      <span v-if="nameError" :id="`${uid}-name-error`" class="mt-1 block text-xs text-seal" role="alert" data-testid="key-name-error">{{ nameError }}</span>
    </label>

    <fieldset data-testid="key-plan">
      <legend class="label">{{ t('keys.group') }}</legend>
      <div
        v-if="multiPlatformPlans"
        role="group"
        :aria-label="t('keys.platform')"
        class="mt-1.5 inline-flex flex-wrap rounded border border-field-line p-0.5"
        data-testid="key-plan-platforms"
      >
        <button
          v-for="sec in planSections"
          :key="sec.platform"
          type="button"
          class="touch-target h-8 rounded-[3px] px-3 text-sm transition-colors duration-150"
          :class="activePlatform === sec.platform ? 'bg-blue text-on-blue' : 'text-ink-2 hover:text-ink'"
          :aria-pressed="activePlatform === sec.platform"
          :data-testid="`key-plan-platform-${sec.platform}`"
          @click="selectPlatform(sec.platform)"
        >
          {{ sec.label }}
        </button>
      </div>
      <div class="mt-1.5 border-y border-rule">
        <label v-if="currentOther" class="flex cursor-pointer flex-wrap items-baseline gap-x-3 gap-y-0.5 border-b border-rule-soft px-1 py-2.5 last:border-b-0" data-testid="key-plan-option">
          <input v-model="form.group_id" type="radio" :name="`${uid}-plan`" :value="currentOther.id" class="translate-y-0.5" />
          <span class="text-sm font-medium">{{ currentOther.name }}</span>
          <span v-if="currentOtherRates" class="basis-full text-xs text-ink-2 sm:pl-[1.5625rem]" data-testid="key-plan-model-rate">{{ currentOtherRates }}</span>
        </label>
        <label
          v-for="g in visibleGroups"
          :key="g.id"
          class="flex cursor-pointer flex-wrap items-baseline gap-x-3 gap-y-0.5 border-b border-rule-soft px-1 py-2.5 last:border-b-0"
          data-testid="key-plan-option"
        >
          <input v-model="form.group_id" type="radio" :name="`${uid}-plan`" :value="g.id" class="translate-y-0.5" />
          <span class="text-sm font-medium">{{ groupLabel(g, t) }}</span>
          <!-- Under the name on phones (all plans alike), beside it from sm up; the worked example never breaks inside. -->
          <span class="min-w-0 basis-full text-xs text-ink-2 sm:basis-auto">
            <span data-testid="key-plan-price">{{ planPrice(g) }}</span>
            <template v-if="planModelParts(g).length">
              ·
              <span class="num" data-testid="key-plan-model-rate"
                ><template v-for="(p, i) in planModelParts(g)" :key="i">{{ i ? ' · ' : '' }}{{ p.line }}<span v-if="p.example" class="whitespace-nowrap">{{ p.example }}</span></template></span
              >
            </template>
          </span>
        </label>
      </div>
      <!-- A pre-discount example for owner-priced plans only: the final charge (user / account discounts) is in the usage detail. -->
      <p v-if="askGroup && anyModelRates" class="mt-1.5 max-w-2xl text-xs text-ink-3" data-testid="key-model-rate-help">{{ t('keys.modelRateHelp') }}</p>
      <p v-if="planMissing" class="mt-1.5 text-xs text-seal" role="alert" data-testid="key-plan-missing">{{ planMissingText }}<CommunityLink v-if="!groups.length" kind="admin" /></p>
    </fieldset>

    <div v-if="askGroup" data-testid="key-cap">
      <label class="block">
        <span class="label">{{ t('keys.market.capLabel') }} <span class="text-seal">*</span></span>
        <span class="mt-1 flex flex-wrap items-center gap-x-2 gap-y-1.5">
          <input
            v-model="capInput"
            class="field num w-32"
            type="text"
            inputmode="decimal"
            autocomplete="off"
            required
            :aria-invalid="capError || error?.field === 'cap' ? 'true' : undefined"
            :aria-describedby="
              [`${uid}-cap-hint`, `${uid}-cap-supply`, capAboveMax && `${uid}-cap-above`, (capError || error?.field === 'cap') && `${uid}-cap-error`].filter(Boolean).join(' ')
            "
            data-testid="key-cap-input"
            @input="capEdited = true"
          />
          <span class="text-sm text-ink-2">{{ t('keys.market.capUnit') }}</span>
          <span v-if="capPresets.length" role="group" :aria-label="t('keys.market.capPresets')" class="inline-flex flex-wrap items-center gap-1" data-testid="key-cap-presets">
            <button
              v-for="p in capPresets"
              :key="p.id"
              type="button"
              class="touch-target num h-7 rounded border px-2 text-xs transition-colors duration-150"
              :class="samePrice(capValue, p.value) ? 'border-blue bg-blue-wash text-blue' : 'border-rule bg-paper text-ink-2 hover:border-ink-3 hover:text-ink'"
              :aria-pressed="samePrice(capValue, p.value)"
              :data-testid="`key-cap-preset-${p.id}`"
              @click="applyCapPreset(p.value)"
            >
              {{ p.label }}
            </button>
          </span>
        </span>
      </label>
      <p :id="`${uid}-cap-supply`" class="mt-1.5 flex flex-wrap items-center gap-x-2 gap-y-0.5 text-xs text-ink-2" data-testid="key-cap-supply">
        <span v-if="capPercent" class="num text-ink-3" data-testid="key-cap-percent">{{ t('keys.market.capPercent', { pct: capPercent }) }}</span>
        <span v-if="capPercent" class="text-ink-3" aria-hidden="true">·</span>
        <span data-testid="key-cap-supply-line">{{ capSupplyText }}</span>
      </p>
      <p :id="`${uid}-cap-hint`" class="mt-1 max-w-2xl text-xs text-ink-3">{{ t('keys.market.capHint') }}</p>
      <p v-if="capError" :id="`${uid}-cap-error`" class="mt-1 text-xs text-seal" role="alert" data-testid="key-cap-error">{{ capError }}</p>
      <p v-else-if="error?.field === 'cap'" :id="`${uid}-cap-error`" class="mt-1 text-xs text-seal" role="alert" data-testid="key-server-error">{{ error.text }}</p>
      <p v-if="capAboveMax && askRange" :id="`${uid}-cap-above`" class="mt-1 max-w-2xl text-xs text-warn" data-testid="key-cap-above-max">
        {{ t('keys.market.capAboveMax', { max: priceText(askRange.max), cap: priceText(capValue) }) }}
      </p>
    </div>

    <div>
      <button
        type="button"
        class="btn btn-quiet btn-sm -ml-2"
        :aria-expanded="limitsShown"
        :aria-controls="moreId"
        :disabled="limitsForced"
        data-testid="key-more"
        @click="more = !limitsShown"
      >
        <Icon name="chevronRight" :size="14" class="transition-transform duration-150" :class="limitsShown && 'rotate-90'" />{{ t('keys.moreLimits') }}
      </button>
      <!-- A new key while resale is held (e.g. reopened after a cancel): the choice is missing, so say why, outside the fold. -->
      <p v-if="!initial && resaleHold && !resaleBlocked" class="mt-1 max-w-2xl text-xs text-ink-2" data-testid="key-resale-hold">
        {{ resaleHold === 'checking' ? t('keys.resale.holdChecking') : t('keys.resale.holdFailed') }}
        <button v-if="resaleHold === 'failed'" type="button" class="btn btn-quiet btn-sm" data-testid="key-resale-recheck" @click="emit('recheck-resale')">{{ t('common.retry') }}</button>
      </p>
      <div v-show="limitsShown" :id="moreId" @input="syncBadInput" class="mt-3 space-y-4" data-testid="key-limits">
        <fieldset v-if="resaleOffered" data-testid="key-mode">
          <legend class="label">{{ t('keys.resale.modeLabel') }}</legend>
          <div class="mt-1 flex flex-wrap gap-x-6 gap-y-1">
            <label class="flex cursor-pointer items-center gap-2 text-sm">
              <input v-model="mode" type="radio" :name="`${uid}-mode`" value="self" data-testid="key-mode-self" />{{ t('keys.resale.modeSelf') }}
            </label>
            <label class="flex cursor-pointer items-center gap-2 text-sm">
              <input v-model="mode" type="radio" :name="`${uid}-mode`" value="resale" data-testid="key-mode-resale" />{{ t('keys.resale.modeResale') }}
            </label>
          </div>
        </fieldset>
        <div v-else-if="resaleBlocked" class="max-w-2xl" data-testid="key-resale-blocked">
          <!-- While the settings are read again after a "turned off" refusal, the switch is not known yet. -->
          <p v-if="resaleBlocked === 'off' && resaleHold" class="text-sm text-seal" role="alert" data-testid="key-resale-hold">
            {{ resaleHold === 'checking' ? t('keys.resale.holdChecking') : t('keys.resale.holdFailed') }}
            <button v-if="resaleHold === 'failed'" type="button" class="btn btn-quiet btn-sm" data-testid="key-resale-recheck" @click="emit('recheck-resale')">{{ t('common.retry') }}</button>
          </p>
          <p v-else class="text-sm text-seal" role="alert">{{ t(`keys.resale.blocked_${resaleBlocked}`) }}</p>
          <button type="button" class="btn btn-line btn-sm mt-2" data-testid="key-resale-use-self" @click="mode = 'self'">{{ t('keys.resale.useSelfInstead') }}</button>
          <p v-if="resaleErrorShownInBlock" class="mt-1 text-xs text-seal" role="alert" data-testid="key-server-error">{{ error?.text }}</p>
        </div>
        <div v-if="resaleActive" data-testid="key-resale">
          <p v-if="editingResale" class="text-sm font-medium" data-testid="key-resale-mode">{{ t('keys.resale.modeFixed', { rate: resaleRateText(storedResale) }) }}</p>
          <label class="block" :class="editingResale && 'mt-3'">
            <span class="label">{{ t('keys.resale.rateLabel') }} <span class="text-seal">*</span></span>
            <span class="mt-1 flex items-center gap-2">
              <input
                v-model="resaleInput"
                class="field num w-32"
                type="text"
                inputmode="decimal"
                autocomplete="off"
                required
                :placeholder="t('keys.resale.ratePlaceholder')"
                :aria-invalid="resaleError || resaleErrorShownInBlock ? 'true' : undefined"
                :aria-describedby="[`${uid}-resale-help`, (resaleError || resaleErrorShownInBlock) && `${uid}-resale-error`].filter(Boolean).join(' ')"
                data-testid="key-resale-input"
                @input="resaleEdited = true"
              />
              <span class="text-sm text-ink-2">{{ t('keys.resale.rateUnit') }}</span>
            </span>
          </label>
          <p v-if="editingResale" class="mt-1.5 max-w-2xl text-xs text-ink-2" data-testid="key-resale-change-note">{{ t('keys.resale.changeNote') }}</p>
          <p :id="`${uid}-resale-help`" class="mt-1.5 max-w-2xl text-xs text-ink-2" data-testid="key-resale-help">{{ t('keys.resale.help') }}</p>
          <p v-if="exampleText" class="num mt-0.5 text-xs text-ink-3" data-testid="key-resale-example">{{ exampleText }}</p>
          <p v-if="resaleError" :id="`${uid}-resale-error`" class="mt-1 text-xs text-seal" role="alert" data-testid="key-resale-error">{{ resaleError }}</p>
          <p v-else-if="resaleErrorShownInBlock" :id="`${uid}-resale-error`" class="mt-1 text-xs text-seal" role="alert" data-testid="key-server-error">{{ error?.text }}</p>
          <p v-if="resaleGroupError" class="mt-1 text-xs text-seal" role="alert" data-testid="key-resale-group-error">{{ t('keys.resale.errors.KEY_RESALE_GROUP_UNSUPPORTED') }}</p>
        </div>
        <div class="grid gap-4 sm:grid-cols-3">
          <label class="block">
            <span class="label">{{ t('keys.quota') }} <span class="text-ink-3">· {{ t('keys.quotaHint') }}</span></span>
            <input v-model.number="form.quota" :aria-invalid="badFields.includes('quota') ? 'true' : undefined" class="field num mt-1" type="number" min="0" step="0.01" inputmode="decimal" placeholder="0" />
            <span v-if="resaleActive" class="mt-1 block text-xs text-ink-3" data-testid="key-limit-buyer">{{ t('keys.resale.buyerAmount') }}</span>
            <span v-if="creatingResale" class="mt-1 block text-xs text-warn" data-testid="key-resale-cap-hint">{{ t('keys.resale.capAdvice') }}</span>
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
    <p v-if="error && (error.field === null || (resaleRefusalShown && !resaleErrorShownInBlock))" class="text-sm text-seal" role="alert" data-testid="key-server-error">{{ error.text }}<CommunityLink v-if="needsAdmin(error.text)" kind="admin" /></p>
    <p v-if="ratesBlock" class="text-sm" :class="ratesBlock === 'failed' ? 'text-seal' : 'text-ink-2'" :role="ratesBlock === 'failed' ? 'alert' : 'status'" data-testid="key-rates-state">
      {{ ratesBlock === 'failed' ? t('keys.ratesFailed') : t('keys.ratesLoading') }}
      <button v-if="ratesBlock === 'failed'" type="button" class="btn btn-quiet btn-sm" data-testid="key-rates-retry" @click="emit('retry-rates')">{{ t('common.retry') }}</button>
    </p>
    <div class="flex gap-2 pt-1">
      <!-- busy is page-wide (another row may be saving): the button says so instead of going grey without a word. -->
      <button type="submit" class="btn btn-primary" :disabled="busy || !valid">{{ busy ? t('keys.busySaving') : initial ? t('common.save') : t('keys.create') }}</button>
      <button type="button" class="btn btn-line" :disabled="busy" @click="emit('cancel')">{{ t('common.cancel') }}</button>
    </div>
  </form>
</template>
