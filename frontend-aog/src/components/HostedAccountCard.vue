<script setup lang="ts">
/**
 * One account on 我的号, answering at a glance: its name and status, its limit
 * windows, my own use and other users' use with what those sales earned me,
 * and how it is used now (自用 | 共享, with the price while shared). Rare
 * actions (查看调用记录, pause / resume, 申请停止托管 = take it off the
 * platform) live in its 更多 menu. Other users' use is a count and its
 * standard value only — the standard value is what the requests are worth at
 * list price, not income. The page states the rules once on top (one line and
 * a link to the owner terms); the card keeps only this account's own state.
 */
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import type { HostedUsageSummary, HostedWindow, OwnedAccount } from '@/api'
import type { OwnerMarketView } from '@/api/market'
import HostedAccountMenu from '@/components/HostedAccountMenu.vue'
import HostedMarket from '@/components/HostedMarket.vue'
import { intlLocale } from '@/i18n'
import { cost, count, dateTime, moneyExact, moneySmart, shortTime } from '@/lib/format'
import { accountEmailLine, accountTitle, planKindName, sellPlanName, showsEarning, windowEarning } from '@/lib/hosted'
import { useHostedStore } from '@/stores/hosted'

/** At or above this utilization the bar turns amber. */
const WARN_AT = 80

const props = defineProps<{
  account: OwnedAccount
  /** The sharing view (current accounts on a server with the market); null: none to show. */
  marketView: OwnerMarketView | null
  marketFailed: boolean
  applyMarket: (v: OwnerMarketView) => boolean
  /** Another account's listing changed and this one's view has not been read since. */
  rankStale?: boolean
}>()
const emit = defineEmits<{
  reloadMarket: []
  viewUsage: []
  owner: [action: 'pause' | 'resume']
  withdraw: []
}>()

const { t, te } = useI18n()
const hosted = useHostedStore()

const a = computed(() => props.account)
const title = computed(() => accountTitle(a.value, t))
const email = computed(() => accountEmailLine(a.value, t))

const PLATFORM_NAMES: Record<string, string> = { anthropic: 'Claude', openai: 'OpenAI', gemini: 'Gemini' }
const TYPE_NAMES: Record<string, string> = { oauth: 'OAuth', 'setup-token': 'Setup Token', apikey: 'API Key', upstream: 'Upstream', bedrock: 'Bedrock' }

/** "amanda@… · #8 · Claude · Setup Token" (no #8 again under a title that is 托管号 #8). */
const subtitle = computed(() => {
  const platform = a.value.platform ? PLATFORM_NAMES[a.value.platform] ?? a.value.platform : ''
  const type = a.value.type ? TYPE_NAMES[a.value.type] ?? a.value.type : ''
  const id = t('hosted.idRef', { id: a.value.account_id })
  return [email.value, title.value.endsWith(id) ? '' : id, platform, type].filter(Boolean).join(' · ')
})

/**
 * "账号类型：Team Standard · 按 Pro/Standard 售卖": the real plan I declared (未标注 when not set or unknown to this
 * server) and, only when the account has a listing, the 套餐 that listing actually sells under (never derived from
 * the kind). Current accounts only.
 */
const kindLine = computed(() => {
  const kind = planKindName(a.value.claude_plan_kind) || t('hosted.kindUnknown')
  const plan = sellPlanName(a.value.market_plan)
  return [t('hosted.kindLine', { kind }), plan ? t('hosted.kindSells', { plan }) : ''].filter(Boolean).join(' · ')
})

/** A status this page has no label for (a newer server) reads 其他状态, never the raw code. */
function statusLabel(s: string): string {
  return /^[a-z0-9_]{1,64}$/.test(s) && te(`hosted.status_${s}`) ? t(`hosted.status_${s}`) : t('hosted.statusOther')
}

/**
 * While I paused it or asked to stop hosting, my own label says it: a plain
 * "可用" / "已暂停" next to it would be redundant or (before the refresh) wrong.
 * Other statuses (needs attention, rate limited…) still show.
 */
const ownerStateHidesStatus = computed(
  () => a.value.current && (a.value.owner_paused === true || a.value.withdraw_requested === true) && (a.value.status === 'available' || a.value.status === 'paused')
)

function statusTag(s: string): string {
  if (s === 'available') return 'tag-ok'
  if (s === 'rate_limited' || s === 'temporarily_unavailable' || s === 'quota_exhausted') return 'tag-warn'
  if (s === 'needs_attention') return 'tag-bad'
  return 'tag-off'
}

/** Only servers with self-onboarding report the owner flags (and take the actions). */
const hasOwnerControls = computed(() => a.value.current && typeof a.value.owner_paused === 'boolean')

/** A limit window this page has no label for reads 其他额度, never the raw key. */
function windowLabel(key: string): string {
  return /^[a-z0-9_]{1,64}$/.test(key) && te(`hosted.window_${key}`) ? t(`hosted.window_${key}`) : t('hosted.windowOther')
}

function known(u: number | null): u is number {
  return u != null && Number.isFinite(u)
}

function pct(u: number | null): string {
  return known(u) ? `${Math.round(u)}%` : '—'
}

function fillWidth(w: HostedWindow): string {
  const u = w.utilization ?? 0
  return `${Math.min(100, Math.max(0, Number.isFinite(u) ? u : 0))}%`
}

function meterTone(w: HostedWindow): { track: string; fill: string } {
  if (w.expired) return { track: 'bg-rule-soft', fill: 'bg-ink-3' }
  if ((w.utilization ?? 0) >= WARN_AT) return { track: 'bg-warn-wash', fill: 'bg-warn' }
  return { track: 'bg-blue-wash', fill: 'bg-blue' }
}

const periods = computed<Array<{ key: string; label: string; s: HostedUsageSummary | null }>>(() => [
  { key: '24h', label: t('hosted.last24h'), s: a.value.last_24h },
  { key: '7d', label: t('hosted.last7d'), s: a.value.last_7d }
])

function requests(n: number | null | undefined): string {
  return n == null ? '—' : t('hosted.requests', { n: count(n, intlLocale()) })
}

/** Earnings in full on this card (tapped: phones have no hover for the exact value), or everything in full (the page's switch). */
const exactEarning = ref(false)
const exact = computed(() => exactEarning.value || hosted.showExact)

/** "—" when the server did not send a readable earning (unknown, never shown as $0). */
function earningText(s: HostedUsageSummary | null): string {
  const e = windowEarning(s)
  if (e === null) return '—'
  return exact.value ? moneyExact(e) : moneySmart(e)
}

/** A moment: short ("14:20", "12/03 16:00"), or in full with the page's switch (the title has it too). */
function when(iso: string | null): string {
  return hosted.showExact ? dateTime(iso, intlLocale()) : shortTime(iso, intlLocale())
}

function earningTitle(s: HostedUsageSummary | null): string {
  return t('hosted.earningTitle', { amount: moneyExact(windowEarning(s)) })
}
</script>


<template>
  <li class="border-b border-rule-soft px-3 py-5" :data-testid="`hosted-account-${a.account_id}`">
    <!-- Name and status, with the 更多 menu on the right -->
    <div class="flex items-start justify-between gap-3">
      <div class="min-w-0">
        <div class="flex flex-wrap items-center gap-x-2 gap-y-1">
          <h3 :id="`hosted-name-${a.account_id}`" class="min-w-0 truncate text-base font-medium" :title="title" data-testid="hosted-title">{{ title }}</h3>
          <span v-if="a.status && !ownerStateHidesStatus" class="tag" :class="statusTag(a.status)" data-testid="hosted-status">{{ statusLabel(a.status) }}</span>
          <span v-if="a.current && a.owner_paused" class="tag tag-warn" data-testid="hosted-owner-paused">{{ t('hosted.ownerPaused') }}</span>
          <span v-if="a.current && a.withdraw_requested" class="tag tag-off" data-testid="hosted-withdraw-requested">{{ t('hosted.withdrawRequested') }}</span>
        </div>
        <p v-if="subtitle" class="mt-0.5 break-all text-xs text-ink-3" data-testid="hosted-subtitle">{{ subtitle }}</p>
        <p v-if="a.current" class="mt-0.5 text-xs text-ink-2" data-testid="hosted-kind">{{ kindLine }}</p>
        <p v-if="hasOwnerControls && a.withdraw_requested" class="mt-1 text-xs text-ink-2" data-testid="hosted-withdraw-pending">{{ t('hosted.withdrawPendingHint') }}</p>
      </div>
      <HostedAccountMenu
        :account="a"
        :owner-controls="hasOwnerControls"
        :busy="hosted.ownerBusy !== null"
        @view-usage="emit('viewUsage')"
        @owner="(action) => emit('owner', action)"
        @withdraw="emit('withdraw')"
      />
    </div>

    <div class="mt-4 grid min-w-0 gap-x-10 gap-y-4 md:grid-cols-[minmax(0,1fr)_minmax(0,1.15fr)]">
      <!-- Limit windows (current accounts only) -->
      <div v-if="a.current" class="min-w-0 space-y-3" data-testid="hosted-windows">
        <div v-for="w in a.windows" :key="w.key" :data-testid="`hosted-window-${w.key}`">
          <div class="flex items-baseline justify-between gap-3 text-sm">
            <span class="text-ink-2">{{ windowLabel(w.key) }}</span>
            <span class="num">{{ pct(w.utilization) }}</span>
          </div>
          <div
            v-if="known(w.utilization)"
            class="mt-1 h-2 overflow-hidden rounded-full"
            :class="meterTone(w).track"
            role="meter"
            aria-valuemin="0"
            aria-valuemax="100"
            :aria-valuenow="Math.min(100, Math.max(0, w.utilization))"
            :aria-valuetext="pct(w.utilization)"
            :aria-label="windowLabel(w.key)"
          >
            <span class="block h-full rounded-full" :class="meterTone(w).fill" :style="{ width: fillWidth(w) }" />
          </div>
          <div v-else class="mt-1 h-2 rounded-full bg-rule-soft" aria-hidden="true" />
          <p class="mt-0.5 text-xs text-ink-3">
            <template v-if="w.expired">{{ t('hosted.windowExpired') }}</template>
            <span v-else-if="w.resets_at" :title="dateTime(w.resets_at, intlLocale())">{{ t('hosted.resetsAt', { time: when(w.resets_at) }) }}</span>
          </p>
        </div>
        <p v-if="!a.windows.length" class="text-sm text-ink-3">{{ t('hosted.noWindows') }}</p>
        <!-- An old sample is said quietly next to its time, not as a warning badge. -->
        <p v-if="a.updated_at || a.stale" class="text-xs text-ink-3" data-testid="hosted-sampled">
          <span v-if="a.updated_at" :title="dateTime(a.updated_at, intlLocale())">
            {{ a.stale ? t('hosted.sampledAtOld', { time: when(a.updated_at) }) : t('hosted.sampledAt', { time: when(a.updated_at) }) }}
          </span>
          <span v-else>{{ t('hosted.staleOnly') }}</span>
          <span v-if="a.stale" class="sr-only" data-testid="hosted-stale">{{ t('hosted.staleOnly') }}</span>
        </p>
      </div>

      <!-- My own use and other users' use (with what those sales earned me) -->
      <div class="grid min-w-0 grid-cols-[auto_minmax(0,1fr)_minmax(0,1.3fr)] content-start gap-x-4 gap-y-2 text-sm" data-testid="hosted-stats">
        <span />
        <span class="label">{{ t('hosted.self') }}</span>
        <span class="label">{{ t('hosted.others') }}</span>
        <template v-for="p in periods" :key="p.key">
          <span class="whitespace-nowrap text-ink-2">{{ p.label }}</span>
          <span class="num" data-testid="hosted-self">
            <span class="whitespace-nowrap">{{ requests(p.s?.self_requests) }} · {{ cost(p.s?.self_standard_cost) }}</span>
            <span v-if="p.s?.self_service_fee != null" class="block text-xs text-ink-3" data-testid="hosted-self-fee">
              {{ t('hosted.serviceFee', { amount: cost(p.s.self_service_fee) }) }}
            </span>
          </span>
          <span class="num" data-testid="hosted-others">
            <span class="whitespace-nowrap">{{ requests(p.s?.others_requests) }}</span> <span class="whitespace-nowrap text-xs text-ink-3"><span aria-hidden="true">· </span><span data-testid="hosted-others-value">{{ t('hosted.othersValue', { amount: cost(p.s?.others_standard_cost) }) }}</span></span>
            <button
              v-if="showsEarning(a, p.s)"
              type="button"
              class="block text-left font-medium text-ink"
              :title="windowEarning(p.s) === null ? undefined : earningTitle(p.s)"
              :aria-pressed="exactEarning"
              data-testid="hosted-earning"
              @click="exactEarning = !exactEarning"
            >
              {{ t('hosted.earning', { amount: earningText(p.s) }) }}
            </button>
          </span>
        </template>
      </div>
    </div>

    <!-- How it is used: 自用 | 共享 (and the price while shared) -->
    <template v-if="a.current">
      <HostedMarket v-if="marketView" :view="marketView" :apply="applyMarket" :rank-stale="rankStale" :kind="a.claude_plan_kind" @reload="emit('reloadMarket')" />
      <p v-else-if="marketFailed" class="mt-4 text-sm text-seal" role="alert" :data-testid="`market-error-${a.account_id}`">
        {{ t('market.loadFailed') }}
        <button type="button" class="btn btn-quiet btn-sm" @click="emit('reloadMarket')">{{ t('common.retry') }}</button>
      </p>
    </template>
  </li>
</template>
