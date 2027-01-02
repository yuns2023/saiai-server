<script setup lang="ts">
/**
 * One account on 我的号, in this order: its name and state tags (with the 更多 menu), the e-mail and #id, one
 * type line, what needs doing (a problem, a pause, a pending stop), how it is used now (自用 | 共享 with the
 * price), its limit windows, then my own use and buyers' use with what those sales earned me. The rules are
 * said once at the top of the tab, never on each card.
 *
 * With 3 or more accounts the page shows each one as a collapsed statement line (`collapsible`): name, state,
 * the 套餐 it sells under, price, 5 小时 / 7 天 and the 7-day earning, a button that unfolds the card (`expanded`, owned by the page and
 * keyed by account id). The line reads only the props the page passes (the same account and sharing view the
 * card shows), so it can never disagree with the unfolded card. The card body stays mounted while folded
 * (v-show): a price being typed or a confirmation in flight survives folding.
 *
 * Buyers' use is a count and its standard price only, never income; the earning is "—" when the server did not
 * send one, never $0.
 */
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { HostedUsageSummary, HostedWindow, OwnedAccount } from '@/api'
import type { OwnerMarketView } from '@/api/market'
import CommunityLink from '@/components/CommunityLink.vue'
import HostedAccountMenu from '@/components/HostedAccountMenu.vue'
import HostedMarket from '@/components/HostedMarket.vue'
import Icon from '@/components/Icon.vue'
import { intlLocale } from '@/i18n'
import { cost, count, dateTime, moneyExact, moneySmart, shortTime } from '@/lib/format'
import { accountEmailLine, accountTitle, needsAttention, nonAnthropicKindLabel, othersKnownZero, planKindName, rowLimitWindowKeys, selfKnownZero, sellPlanName, showsEarning, windowEarning } from '@/lib/hosted'
import { platformMeta } from '@/lib/platforms'
import { shareState, sharedPricePercent } from '@/lib/market'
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
  /** Shown as a statement line that unfolds (the page has 3 or more accounts). */
  collapsible?: boolean
  /** Unfolded (only read while collapsible). */
  expanded?: boolean
}>()
const emit = defineEmits<{
  reloadMarket: []
  viewUsage: []
  owner: [action: 'pause' | 'resume']
  withdraw: []
  toggle: []
}>()

const { t, te } = useI18n()
const hosted = useHostedStore()

const a = computed(() => props.account)
const title = computed(() => accountTitle(a.value, t))
const email = computed(() => accountEmailLine(a.value, t))
const platformBadge = computed(() => platformMeta(a.value.platform)?.badge ?? '')
const bodyOpen = computed(() => !props.collapsible || props.expanded === true)
const bodyId = computed(() => `hosted-card-body-${a.value.account_id}`)

/** "amanda@… · #8" (no #8 again under a title that is 托管号 #8). */
const subtitle = computed(() => {
  const id = t('hosted.idRef', { id: a.value.account_id })
  return [email.value, title.value.endsWith(id) ? '' : id].filter(Boolean).join(' · ')
})

/**
 * Anthropic: "Max 订阅 · 在 Max/Premium 套餐出售" (real plan declared + listing plan if present).
 * Other platforms (Codex / Antigravity / Grok): declared hosted_plan_kind when present (e.g. "Codex Plus 订阅"),
 * else platform + auth type label (e.g. "Codex OAuth"), plus listing plan if present.
 */
const kindLine = computed(() => {
  const plan = sellPlanName(a.value.market_plan)
  if (a.value.platform && a.value.platform !== 'anthropic') {
    const kind = planKindName(a.value.hosted_plan_kind)
    const label = kind ? t('hosted.kindLine', { kind }) : nonAnthropicKindLabel(a.value.platform, a.value.type)
    const sells = plan && plan !== kind ? t('hosted.kindSells', { plan }) : ''
    return [label, sells].filter(Boolean).join(' · ')
  }
  const kind = planKindName(a.value.hosted_plan_kind ?? a.value.claude_plan_kind)
  const sells = plan && plan !== kind ? t('hosted.kindSells', { plan }) : ''
  return [kind ? t('hosted.kindLine', { kind }) : t('hosted.kindLineUnknown'), sells].filter(Boolean).join(' · ')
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
const attention = computed(() => needsAttention(a.value))
const paused = computed(() => hasOwnerControls.value && a.value.owner_paused === true && a.value.withdraw_requested !== true)
const stopping = computed(() => hasOwnerControls.value && a.value.withdraw_requested === true)

/** A limit window this page has no label for reads 其他额度, never the raw key. */
function windowLabel(key: string): string {
  return /^[a-z0-9_]{1,64}$/.test(key) && te(`hosted.window_${key}`) ? t(`hosted.window_${key}`) : t('hosted.windowOther')
}

function known(u: number | null | undefined): u is number {
  return u != null && Number.isFinite(u)
}

function pct(u: number | null | undefined): string {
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

/* ---------- The statement line (folded) ---------- */

/** 共享中 / 自用 / 未开通 / 已停止共享, from the sharing view; '' while there is none (unknown is not "self-use"). */
const modeLabel = computed(() => {
  const v = a.value.current ? props.marketView : null
  if (!v) return ''
  const s = shareState(v)
  if (s === 'notGranted') return t(v.status === 'revoked' ? 'market.state_revoked' : 'market.state_notGranted')
  return t(s === 'shared' ? 'market.state_shared' : 'market.state_selfUse')
})
/** 「官方价的 14%」 (my price) or 「官方价的 160%」 (a fixed tier) while shared; "—" when unreadable; '' when not shared. */
/**
 * "在 Max/Premium 套餐出售": while shared, the 套餐 the listing sells under, in the words of the unfolded type line
 * (what tells apart accounts that share the same fallback title 托管号 #id); '' otherwise. State and 套餐 both come
 * from the sharing view, so the line never pairs 共享中 with another response's plan.
 */
const rowPlan = computed(() => {
  const v = a.value.current ? props.marketView : null
  const plan = v && shareState(v) === 'shared' ? sellPlanName(v.plan) : ''
  return plan ? t('hosted.rowPlan', { plan }) : ''
})
const rowPrice = computed(() => {
  const v = a.value.current ? props.marketView : null
  if (!v || shareState(v) !== 'shared') return ''
  return t('market.askTimes', { pct: sharedPricePercent(v) })
})
/** Main limit windows in the folded line; a window the server did not send reads "—". */
const rowLimits = computed(() => {
  if (!a.value.current) return ''
  return rowLimitWindowKeys(a.value.platform, a.value.windows)
    .map((k) => `${windowLabel(k)} ${pct(a.value.windows.find((w) => w.key === k)?.utilization)}`)
    .join(' · ')
})
/** The 7-day earning ("—" when unreadable); '' on an account that was never shared (nothing to earn). */
const rowEarning = computed(() => {
  if (!showsEarning(a.value, a.value.last_7d)) return ''
  return t('hosted.rowEarning7d', { amount: earningText(a.value.last_7d ?? null) })
})

/* ---------- Usage ---------- */

const periods = computed<Array<{ key: string; label: string; s: HostedUsageSummary | null }>>(() => [
  { key: '24h', label: t('hosted.last24h'), s: a.value.last_24h },
  { key: '7d', label: t('hosted.last7d'), s: a.value.last_7d }
])

/**
 * My own column: dropped on a shared account where every value of both periods is a known zero (requests, standard
 * cost, fee); a missing or unreadable value keeps it (unknown is shown as "—", never dropped as if it were 0).
 */
const showSelf = computed(() => !(a.value.current && a.value.market_status === 'listed' && periods.value.every((p) => selfKnownZero(p.s))))
/**
 * Buyers' column: dropped on a current account that was never shared (market_status null) only when every value of
 * both periods is a known zero (requests, standard cost, earning); anything reported or unknown keeps it.
 */
const showOthers = computed(() => !(a.value.current && a.value.market_status === null && periods.value.every((p) => othersKnownZero(p.s))))

function requests(n: number | null | undefined): string {
  return n == null ? '—' : t('hosted.requests', { n: count(n, intlLocale()) })
}

/** "—" when the server did not send a readable earning (unknown, never shown as $0). */
function earningText(s: HostedUsageSummary | null): string {
  const e = windowEarning(s)
  if (e === null) return '—'
  return hosted.showExact ? moneyExact(e) : moneySmart(e)
}

/** A moment: short ("14:20", "12/03 16:00"), or in full with the page's switch (the title has it too). */
function when(iso: string | null): string {
  return hosted.showExact ? dateTime(iso, intlLocale()) : shortTime(iso, intlLocale())
}

function earningTitle(s: HostedUsageSummary | null): string | undefined {
  return windowEarning(s) === null ? undefined : t('hosted.earningTitle', { amount: moneyExact(windowEarning(s)) })
}
</script>

<template>
  <li
    :id="`hosted-account-${a.account_id}`"
    tabindex="-1"
    class="scroll-mt-4 border-b border-rule-soft px-3 focus:outline-none"
    :class="collapsible && !expanded ? 'py-1' : 'py-5'"
    :data-testid="`hosted-account-${a.account_id}`"
  >
    <!-- Name and state, with the 更多 menu on the right (unfolded only) -->
    <div class="flex items-start justify-between gap-3">
      <h3 v-if="collapsible" :id="`hosted-name-${a.account_id}`" class="min-w-0 flex-1 text-base font-medium">
        <button
          type="button"
          class="flex min-h-11 w-full min-w-0 items-start gap-2 rounded py-2 text-left hover:text-blue focus-visible:outline-2 focus-visible:outline-blue"
          :aria-expanded="expanded === true"
          :aria-controls="bodyId"
          :id="`hosted-row-toggle-${a.account_id}`"
          :data-testid="`hosted-row-toggle-${a.account_id}`"
          @click="emit('toggle')"
        >
          <Icon :name="expanded ? 'chevronDown' : 'chevronRight'" :size="16" class="mt-1 shrink-0 text-ink-3" />
          <span class="min-w-0 flex-1">
            <span class="flex flex-wrap items-center gap-x-2 gap-y-1">
              <span class="min-w-0 truncate" :title="title" data-testid="hosted-title">{{ title }}</span>
              <span v-if="platformBadge" class="tag tag-off" data-testid="hosted-platform">{{ platformBadge }}</span>
              <span v-if="a.status && !ownerStateHidesStatus" class="tag" :class="statusTag(a.status)" data-testid="hosted-status">{{ statusLabel(a.status) }}</span>
              <span v-if="a.current && a.owner_paused" class="tag tag-warn" data-testid="hosted-owner-paused">{{ t('hosted.ownerPaused') }}</span>
              <span v-if="a.current && a.withdraw_requested" class="tag tag-off" data-testid="hosted-withdraw-requested">{{ t('hosted.withdrawRequested') }}</span>
              <span v-if="!expanded && modeLabel" class="text-sm font-normal text-ink-2" data-testid="hosted-row-mode">{{ modeLabel }}</span>
            </span>
            <!-- The statement line: price, limits, 7-day earning (folded only) -->
            <span v-if="!expanded" class="mt-0.5 flex flex-wrap gap-x-4 gap-y-0.5 text-xs font-normal text-ink-2" data-testid="hosted-row-facts">
              <span v-if="rowPlan" data-testid="hosted-row-plan">{{ rowPlan }}</span>
              <span v-if="rowPrice" class="num" data-testid="hosted-row-price">{{ rowPrice }}</span>
              <span v-if="rowLimits" class="num" data-testid="hosted-row-limits">{{ rowLimits }}</span>
              <span v-if="rowEarning" class="num font-medium text-ink" data-testid="hosted-row-earning">{{ rowEarning }}</span>
            </span>
          </span>
        </button>
      </h3>
      <div v-else class="min-w-0">
        <div class="flex flex-wrap items-center gap-x-2 gap-y-1">
          <h3 :id="`hosted-name-${a.account_id}`" class="min-w-0 truncate text-base font-medium" :title="title" data-testid="hosted-title">{{ title }}</h3>
          <span v-if="platformBadge" class="tag tag-off" data-testid="hosted-platform">{{ platformBadge }}</span>
          <span v-if="a.status && !ownerStateHidesStatus" class="tag" :class="statusTag(a.status)" data-testid="hosted-status">{{ statusLabel(a.status) }}</span>
          <span v-if="a.current && a.owner_paused" class="tag tag-warn" data-testid="hosted-owner-paused">{{ t('hosted.ownerPaused') }}</span>
          <span v-if="a.current && a.withdraw_requested" class="tag tag-off" data-testid="hosted-withdraw-requested">{{ t('hosted.withdrawRequested') }}</span>
        </div>
      </div>
      <HostedAccountMenu
        v-if="bodyOpen"
        :account="a"
        :owner-controls="hasOwnerControls"
        :busy="hosted.ownerBusy !== null"
        :class="collapsible ? 'mt-1.5' : ''"
        @view-usage="emit('viewUsage')"
        @owner="(action) => emit('owner', action)"
        @withdraw="emit('withdraw')"
      />
    </div>

    <div v-show="bodyOpen" :id="bodyId" :class="collapsible ? 'pb-4' : ''" :data-testid="`hosted-card-body-${a.account_id}`">
      <p v-if="subtitle" class="mt-0.5 break-words text-xs text-ink-3" data-testid="hosted-subtitle">{{ subtitle }}</p>
      <p v-if="a.current" class="mt-0.5 text-xs text-ink-2" data-testid="hosted-kind">{{ kindLine }}</p>

      <!-- What needs doing: a problem (with the contact and the #id to quote), a pause, a pending stop -->
      <div v-if="attention" class="mt-3 max-w-[70ch] border-l-2 border-seal bg-seal-wash px-3 py-2 text-sm text-ink" data-testid="hosted-attention-hint">
        <p>{{ t('hosted.needsAttentionHint') }}</p>
        <p class="mt-1 text-xs text-ink-2"><CommunityLink kind="correlation" /> <span class="font-mono select-all">{{ t('hosted.idRef', { id: a.account_id }) }}</span></p>
      </div>
      <p v-if="paused" class="mt-2 text-sm text-ink-2" data-testid="hosted-paused-hint">{{ t('hosted.pausedHint') }}</p>
      <p v-if="stopping" class="mt-2 text-sm text-ink-2" data-testid="hosted-withdraw-pending">{{ t('hosted.withdrawPendingHint') }}</p>

      <!-- How it is used: 自用 | 共享 (and the price while shared) -->
      <template v-if="a.current">
        <HostedMarket
          v-if="marketView"
          :view="marketView"
          :apply="applyMarket"
          :rank-stale="rankStale"
          :blocked="attention || paused || stopping"
          :plan-shown="!!sellPlanName(a.market_plan)"
          :current-kind="a.hosted_plan_kind ?? a.claude_plan_kind ?? null"
          :name="title"
          @reload="emit('reloadMarket')"
        />
        <p v-else-if="marketFailed" class="mt-4 text-sm text-seal" role="alert" :data-testid="`market-error-${a.account_id}`">
          {{ t('market.loadFailed') }}
          <button type="button" class="btn btn-quiet btn-sm" @click="emit('reloadMarket')">{{ t('common.retry') }}</button>
        </p>
      </template>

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
            <span v-if="a.updated_at" :title="dateTime(a.updated_at, intlLocale())" :data-testid="a.stale ? 'hosted-stale' : undefined">
              {{ a.stale ? t('hosted.sampledAtOld', { time: when(a.updated_at) }) : t('hosted.sampledAt', { time: when(a.updated_at) }) }}
            </span>
            <span v-else data-testid="hosted-stale">{{ t('hosted.staleOnly') }}</span>
          </p>
        </div>

        <!-- My own use and buyers' use (with what those sales earned me): one line per cell, empty columns dropped -->
        <div
          class="grid min-w-0 content-start gap-x-4 gap-y-2 text-sm"
          :class="showSelf && showOthers ? 'grid-cols-[auto_minmax(0,1fr)_minmax(0,1.3fr)]' : 'grid-cols-[auto_minmax(0,1fr)]'"
          data-testid="hosted-stats"
        >
          <span />
          <span v-if="showSelf" class="label">{{ t('hosted.self') }}</span>
          <span v-if="showOthers" class="label">{{ t('hosted.others') }}</span>
          <template v-for="p in periods" :key="p.key">
            <span class="whitespace-nowrap text-ink-2">{{ p.label }}</span>
            <span v-if="showSelf" class="num min-w-0 break-words" data-testid="hosted-self">
              {{ requests(p.s?.self_requests) }} · {{ t('hosted.othersValue', { amount: cost(p.s?.self_standard_cost) }) }}<template v-if="p.s?.self_service_fee != null"> · <span class="text-ink-3" data-testid="hosted-self-fee">{{ t('hosted.serviceFee', { amount: cost(p.s.self_service_fee) }) }}</span></template>
            </span>
            <span v-if="showOthers" class="num min-w-0 break-words" data-testid="hosted-others">
              {{ requests(p.s?.others_requests) }} · <span data-testid="hosted-others-value">{{ t('hosted.othersValue', { amount: cost(p.s?.others_standard_cost) }) }}</span><template v-if="showsEarning(a, p.s)"> · <span class="font-medium text-ink" :title="earningTitle(p.s)" data-testid="hosted-earning">{{ t('hosted.earning', { amount: earningText(p.s) }) }}</span></template>
            </span>
          </template>
        </div>
      </div>
    </div>
  </li>
</template>
