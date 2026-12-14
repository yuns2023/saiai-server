<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import ChargeTable from '@/components/ChargeTable.vue'
import Icon from '@/components/Icon.vue'
import { useAppStore } from '@/stores/app'
import { useAuthStore } from '@/stores/auth'
import { useHostedStore } from '@/stores/hosted'
import { useNoticesStore } from '@/stores/notices'
import { invitesApi, keysApi, usageApi, type DashboardStats } from '@/api'
import { getToken } from '@/api/session'
import { intlLocale } from '@/i18n'
import { count, dateTime, money, moneySmart, usdShort, ymd } from '@/lib/format'
import { allCurrentShared, attentionState, hostedCounts, sevenDayEarnings } from '@/lib/hosted'
import { accountNeedsWallet, knownBalance, zeroBalanceHint } from '@/lib/wallet'
import type { ApiKey, UsageLog, UserInviteOverview } from '@/types'

const { t } = useI18n()
const app = useAppStore()
const auth = useAuthStore()
const hosted = useHostedStore()
const notices = useNoticesStore()

const stats = ref<DashboardStats | null>(null)
const monthCost = ref<number | null>(null)
const recent = ref<UsageLog[]>([])
const keyCount = ref<number | null>(null)
/** The newest keys (one page), to tell whether any of them spends the wallet. */
const keyPage = ref<ApiKey[]>([])
/** The balance was read successfully in the latest round (unknown is never $0.00). */
const balanceFresh = ref(false)
const loading = ref(true)
/**
 * The first round has answered. Until then everything below the receipt is one placeholder of about its usual
 * height: the first-run steps, the requests table and the lines under it arrive together instead of pushing
 * each other down one by one (layout shift, audit P2-11). Later rounds keep the page as it is.
 */
const firstAnswer = ref(false)
const failed = ref(false)
const recentFailed = ref(false)

const user = computed(() => auth.user)

/** First run: the key list was read and is empty. The steps then carry the only 新建 Key link. */
const firstRun = computed(() => !loading.value && keyCount.value === 0)

/**
 * 「余额为 $0.00，充值后才能使用。」 in place of the no-requests line: the balance read this round is <= 0 and every
 * usable key of the account is known to be paid from the wallet (all keys read; none a subscription plan, free
 * self-use of my hosting or unknown). A mixed or partly read list keeps the plain line.
 */
const zeroBalance = computed(() =>
  zeroBalanceHint(auth.user, balanceFresh.value, accountNeedsWallet(keyPage.value, keyCount.value, auth.user), auth.runMode)
)
const latestNotices = computed(() => notices.items.slice(0, 3))

/**
 * The balance read this round is above 0 (the sign-up credit included): a key works before any top-up, so the
 * top-up step is left out and the balance is said under the steps. Unknown or <= 0 keeps 充值 as step 1.
 */
const creditOnHand = computed(() => balanceFresh.value && (knownBalance(auth.user) ?? 0) > 0)

/** 充值 → 新建 Key → 安装命令 (no 充值 with credit on hand), each with a link to its page. */
const firstRunSteps = computed(() => [
  ...(creditOnHand.value ? [] : [{ text: 'overview.firstRun1', link: 'overview.firstRun1Go', to: '/billing' }]),
  { text: 'overview.firstRun2', link: 'overview.newKey', to: { path: '/keys', query: { new: '1' } } },
  { text: 'overview.firstRun3', link: 'overview.firstRun3Go', to: '/keys' }
])

/** Hosted accounts in my name now; the shell keeps the store fresh, so this follows it. */
const hostedCurrent = computed(() => hosted.accounts.filter((a) => a.current).length)
/**
 * The list on hand states sharing as it is: the last read worked and no listing changed since (a failed or
 * outdated list keeps the plain count and makes no claim).
 */
const listCurrent = computed(() => !hosted.failed && !hosted.listingUnsure)
/** 共享中 / 自用 / 暂停 / 停止托管中 among the current accounts; null (old wording) when the server does not say. */
const counts = computed(() => (listCurrent.value && hostedCurrent.value > 0 ? hostedCounts(hosted.accounts) : null))
/** "共享中 3 · 自用 1" (+ "· 暂停 n" / "· 停止托管中 n" when there are any). */
const countsText = computed(() => {
  const c = counts.value
  if (!c) return ''
  const parts = [t('overview.hostedShared', { n: c.shared }), t('overview.hostedSelf', { n: c.selfUse })]
  if (c.paused) parts.push(t('overview.hostedPaused', { n: c.paused }))
  if (c.stopping) parts.push(t('overview.hostedStopping', { n: c.stopping }))
  return parts.join(' · ')
})
/**
 * Accounts that need attention, led with and linking to the first; unknown after a failed list read (said as "—", with
 * the way to 我的号), never dropped as if none did.
 */
const attention = computed(() => attentionState(hosted.accounts, hosted.failed))
/** 「你名下的 N 个托管号都在共享中」, only when every current account is listed and neither paused nor stopping. */
const allShared = computed(() => (listCurrent.value ? allCurrentShared(hosted.accounts) : null))
/**
 * Sale earnings of my accounts (current and past) over the last 7 days, reversals included, from the list
 * already loaded (no extra request). "—" when any account lacks it or the last read failed — never "$0.00".
 */
const earning7d = computed(() => {
  const sum = hosted.failed ? null : sevenDayEarnings(hosted.accounts)
  return sum === null ? '—' : moneySmart(sum)
})

/** Invitation status; stays null (row hidden) when the site has invites off or the request fails. */
const invites = ref<UserInviteOverview | null>(null)
/** While the answer is pending the row holds a placeholder, so the charges below jump less (it can still grow on phones or go away). */
const invitesPending = ref(false)
/** One short status; the exact reason (and every other limit) is explained on /invites. */
const inviteLine = computed(() => {
  const d = invites.value
  if (!app.settings?.user_invite_enabled || !d?.enabled) return null
  if (!d.eligible) return { text: t('overview.inviteLocked'), to: '/billing', link: t('overview.inviteTopUp') }
  const view = { to: '/invites', link: t('overview.inviteView') }
  // With a weekly cap but no created_this_week in the answer the count is unknown: "—", never "all left".
  const created = d.created_this_week
  const weekLeft = !(d.max_per_week > 0) ? null : typeof created === 'number' && Number.isFinite(created) ? Math.max(0, d.max_per_week - created) : '—'
  if (d.weekly_limit_reached || weekLeft === 0) return { text: t('overview.inviteWeekDone'), ...view }
  if (!d.can_create) return { text: t('overview.inviteBlocked'), ...view }
  const text = weekLeft === null ? t('overview.inviteOpen') : t('overview.inviteWeekLeft', { n: weekLeft })
  return { text, to: '/invites', link: t('overview.inviteGo') }
})

/**
 * The invitee's own reward ("use $0.5 and get $1 more"), only while it is pending; null when the answer has no
 * reward block (unknown), rewards are off, or there is nothing to wait for.
 */
const rewardLine = computed(() => {
  const r = invites.value?.reward
  // The answer's own block decides; only a public switch known to be off hides it.
  if (app.settings?.invite_reward_enabled === false || !r?.enabled || r.mine !== 'pending') return null
  const text = t('overview.inviteRewardPending', { threshold: usdShort(r.threshold_usd), amount: usdShort(r.amount_usd) })
  // Rounded down: $0.499 used never reads as the $0.50 threshold.
  const spent =
    typeof r.my_spent_usd === 'number' && Number.isFinite(r.my_spent_usd)
      ? t('overview.inviteRewardSpent', { spent: usdShort(Math.floor(r.my_spent_usd * 100 + 1e-9) / 100) })
      : ''
  return { text, spent }
})

/**
 * Follows the public switches like the nav does: the page is read when inviting or invite rewards are on (a
 * user invited by someone sees the reward line even when inviting is off). An answer that lands after a switch
 * changed is dropped.
 */
const invitesOn = computed(() => {
  const s = app.settings
  if (!s) return false
  // A missing reward switch (older answer) is unknown, not off: read the page and let its reward block decide.
  return s.user_invite_enabled === true || s.invite_reward_enabled !== false
})
let invitesSeq = 0
async function loadInvites(): Promise<void> {
  const mine = ++invitesSeq
  if (!invitesOn.value) {
    invites.value = null
    invitesPending.value = false
    return
  }
  // The placeholder holds the place of the invitation line only; the reward line may well not exist.
  invitesPending.value = !!app.settings?.user_invite_enabled
  const res = await invitesApi.overview(1, 1).catch(() => null)
  if (mine !== invitesSeq) return
  invites.value = res
  invitesPending.value = false
}
// Either switch changing (even when the page stays on) reads it again: the reward line follows the reward switch.
watch(
  () => [app.settings?.user_invite_enabled, app.settings?.invite_reward_enabled],
  () => loadInvites(),
  { immediate: true }
)
// An invitation code created / revoked elsewhere (any outcome, even after this page opened): read the line again.
watch(
  () => app.dataVersion.invites,
  () => loadInvites()
)

const KEY_PAGE = 20

/** Each load is numbered: an older round that answers late never writes over a newer one. */
let loadSeq = 0
async function load(): Promise<void> {
  const mine = ++loadSeq
  // The session that issues this round's reads: the balance and the key list must both belong to it.
  const issuedToken = getToken()
  loading.value = true
  failed.value = false
  const now = new Date()
  const monthStart = new Date(now.getFullYear(), now.getMonth(), 1)
  const results = await Promise.allSettled([
    usageApi.dashboard(),
    usageApi.stats({ start_date: ymd(monthStart), end_date: ymd(now) }),
    usageApi.query({ page: 1, page_size: 8 }),
    keysApi.list(1, KEY_PAGE),
    auth.refreshUserAdopted()
  ])
  if (mine !== loadSeq) return
  const [d, m, r, k, me] = results
  // A part that failed this round shows "—", never the value of an earlier round.
  stats.value = d.status === 'fulfilled' ? d.value : null
  monthCost.value = m.status === 'fulfilled' ? m.value.total_actual_cost : null
  if (r.status === 'fulfilled') recent.value = r.value.items
  recentFailed.value = r.status === 'rejected'
  keyCount.value = k.status === 'fulfilled' ? (k.value.total ?? null) : null
  keyPage.value = k.status === 'fulfilled' ? (k.value.items ?? []) : []
  // Only a read the store adopted (not one dropped after an account switch elsewhere) makes the balance fresh.
  // The stored session must still be the one that issued both reads (another tab may have switched accounts
  // after the balance answered but before the key list did).
  balanceFresh.value = me.status === 'fulfilled' && me.value === true && getToken() === issuedToken
  failed.value = results.slice(0, 3).every((x) => x.status === 'rejected')
  loading.value = false
  firstAnswer.value = true
}

onMounted(load)
// A key created / changed / deleted elsewhere (any outcome, even after this page opened): read the figures again.
watch(() => app.dataVersion.keys, load)
</script>

<template>
  <section aria-labelledby="overview-title">
    <!-- Receipt header -->
    <div class="flex flex-wrap items-start justify-between gap-4">
      <h1 id="overview-title" class="text-lg font-semibold tracking-tight">{{ t('overview.title') }}</h1>
      <div class="flex gap-2">
        <RouterLink to="/billing" class="btn btn-line no-underline">{{ t('overview.topUp') }}</RouterLink>
        <RouterLink v-if="!firstRun" :to="{ path: '/keys', query: { new: '1' } }" class="btn btn-primary no-underline" data-testid="overview-new-key">
          <Icon name="plus" :size="16" />{{ t('overview.newKey') }}
        </RouterLink>
      </div>
    </div>

    <!-- Receipt header: what a buyer checks first -->
    <div class="rule-double mt-5 pb-5" data-testid="overview-receipt">
      <div class="flex flex-wrap items-end justify-between gap-x-10 gap-y-4">
        <div data-testid="overview-balance">
          <div class="label">{{ t('overview.balance') }}</div>
          <div class="num mt-1 text-figure font-semibold leading-none tracking-tight">{{ money(user?.balance) }}</div>
        </div>
        <dl class="grid grid-cols-2 gap-x-10 sm:text-right">
          <div data-testid="overview-today">
            <dt class="label">{{ t('overview.todaySpend') }}</dt>
            <dd class="num mt-1 text-md">
              <span v-if="loading" class="skeleton inline-block h-5 w-16 align-middle" />
              <template v-else>{{ money(stats?.today_actual_cost, 4) }}</template>
            </dd>
          </div>
          <div data-testid="overview-keys">
            <dt class="label">{{ t('overview.keys') }}</dt>
            <dd class="mt-1 flex items-baseline gap-2 text-md sm:justify-end">
              <span v-if="loading" class="skeleton inline-block h-5 w-10 align-middle" />
              <template v-else>
                <span class="num" data-testid="overview-key-count">{{ keyCount === null ? '—' : count(keyCount, intlLocale()) }}</span>
                <RouterLink v-if="keyCount !== 0" to="/keys" class="text-sm" data-testid="overview-keys-link">{{ t('overview.keysManage') }}</RouterLink>
              </template>
            </dd>
          </div>
        </dl>
      </div>
    </div>

    <div v-if="!firstAnswer" class="mt-9" aria-busy="true" data-testid="overview-loading">
      <div class="skeleton h-5 w-28" />
      <div class="skeleton mt-3 h-3 w-64 max-w-full" />
      <div class="mt-4 space-y-3 border-t border-rule-strong pt-3">
        <div v-for="i in 8" :key="i" class="skeleton h-8" />
      </div>
    </div>

    <template v-else>
      <!-- First run: no key yet. Top up first unless credit is on hand: a key on a $0.00 balance is refused at the first request. -->
      <div v-if="firstRun" class="border-b border-rule py-6" data-testid="overview-first-run">
        <h2 class="text-md font-semibold">{{ t(creditOnHand ? 'overview.firstRunTitleTwo' : 'overview.firstRunTitle') }}</h2>
        <ol class="mt-3 space-y-2 text-sm text-ink-2">
          <li v-for="(step, i) in firstRunSteps" :key="step.text" class="flex gap-2" :data-testid="`overview-step-${i + 1}`">
            <span class="num shrink-0 text-ink-3">{{ i + 1 }}</span>
            <span class="min-w-0">{{ t(step.text) }} <RouterLink :to="step.to" class="whitespace-nowrap">{{ t(step.link) }}</RouterLink></span>
          </li>
        </ol>
        <p v-if="creditOnHand" class="mt-3 text-sm text-ink-3" data-testid="overview-first-run-credit">
          {{ t('overview.firstRunCredit', { balance: moneySmart(user?.balance) }) }} <RouterLink to="/billing" class="whitespace-nowrap">{{ t('overview.firstRun1Go') }}</RouterLink>
        </p>
      </div>

      <!-- Recent calls -->
      <section class="mt-9" aria-labelledby="recent-title" data-testid="overview-recent">
        <div class="flex items-baseline justify-between">
          <h2 id="recent-title" class="text-md font-semibold">{{ t('overview.recent') }}</h2>
          <RouterLink to="/usage" class="text-sm">{{ t('overview.allUsage') }}</RouterLink>
        </div>
        <dl class="mt-1 flex flex-wrap gap-x-6 gap-y-0.5 text-xs text-ink-3" data-testid="overview-secondary">
          <div class="flex gap-1.5">
            <dt>{{ t('overview.todayRequests') }}</dt>
            <dd class="num text-ink-2">
              <span v-if="loading" class="skeleton inline-block h-3 w-8 align-middle" />
              <template v-else>{{ count(stats?.today_requests, intlLocale()) }}</template>
            </dd>
          </div>
          <div class="flex gap-1.5">
            <dt>{{ t('overview.monthSpend') }}</dt>
            <dd class="num text-ink-2">
              <span v-if="loading" class="skeleton inline-block h-3 w-12 align-middle" />
              <template v-else>{{ money(monthCost) }}</template>
            </dd>
          </div>
          <div>{{ t('charge.rowHint') }}</div>
        </dl>
        <div class="mt-3">
          <p v-if="failed || recentFailed" class="py-6 text-sm text-seal" role="alert">
            {{ t('common.loadFailed') }} <button type="button" class="btn btn-quiet btn-sm" @click="load">{{ t('common.retry') }}</button>
          </p>
          <!-- Keys but no request yet: a balance known to be <= 0 is the blocker; else the next step is setting up a key. -->
          <p
            v-else-if="!loading && !recent.length && keyCount !== null && keyCount > 0 && zeroBalance"
            class="border-b border-rule-soft py-8 text-sm text-warn"
            role="status"
            data-testid="overview-zero-balance"
          >
            {{ t('connect.zeroBalance', { balance: money(user?.balance) }) }} <RouterLink to="/billing">{{ t('connect.zeroBalanceGo') }}</RouterLink>
          </p>
          <p v-else-if="!loading && !recent.length && keyCount !== null && keyCount > 0" class="border-b border-rule-soft py-8 text-sm text-ink-2" data-testid="overview-no-calls">
            {{ t('overview.noCallsYet') }} <RouterLink to="/keys">{{ t('overview.noCallsGo') }}</RouterLink>
          </p>
          <p v-else-if="!loading && !recent.length" class="border-b border-rule-soft py-8 text-sm text-ink-2">{{ t('overview.noCharges') }}</p>
          <ChargeTable v-else :rows="recent" :loading="loading" />
        </div>
      </section>

      <!-- Account services: lines that only exist for some accounts. -->
      <!-- Phones: one aligned label column (wrappers dissolve into the grid); wider: one inline line. -->
      <dl
        v-if="hosted.hasAny || inviteLine || invitesPending || rewardLine"
        class="mt-9 grid grid-cols-[auto_1fr] items-baseline gap-x-4 gap-y-2 border-y border-rule-soft py-3 text-sm sm:flex sm:flex-wrap sm:gap-x-10"
        data-testid="overview-services"
      >
        <div v-if="hosted.hasAny" class="contents sm:flex sm:min-w-0 sm:flex-wrap sm:items-baseline sm:gap-x-3" data-testid="overview-hosted">
          <dt class="label">{{ t('nav.hosted') }}</dt>
          <dd class="flex flex-wrap items-baseline gap-x-3 gap-y-1">
            <RouterLink
              v-if="attention.kind === 'some'"
              :to="{ path: '/hosted', query: { tab: 'accounts', focus: String(attention.first) } }"
              class="inline-flex items-center font-medium text-seal max-sm:min-h-11"
              data-testid="overview-hosted-attention"
              >{{ t('hosted.attentionLine', { n: attention.count }, attention.count) }} →</RouterLink
            >
            <span v-else-if="attention.kind === 'unknown'" class="text-ink-2" data-testid="overview-hosted-attention-unknown">{{ t('hosted.attentionUnknown') }}</span>
            <span v-if="countsText" data-testid="overview-hosted-counts">{{ countsText }}</span>
            <!-- Current accounts whose sharing state is unknown (older server, failed or outdated list): no count at all. -->
            <span v-else-if="hostedCurrent === 0">{{ t('overview.hostedPast') }}</span>
            <span class="text-ink-2" data-testid="overview-hosted-earning">
              {{ t('overview.hostedEarning7d') }} <span class="num text-ink">{{ earning7d }}</span>
            </span>
            <span v-if="allShared !== null" class="text-warn" data-testid="overview-all-shared">{{ t('overview.hostedAllShared', { n: allShared }) }}</span>
            <RouterLink v-if="allShared !== null" :to="{ path: '/hosted', query: { tab: 'accounts' } }">{{ t('overview.hostedViewAccounts') }}</RouterLink>
            <RouterLink v-else to="/hosted">{{ hostedCurrent > 0 ? t('overview.hostedGo') : t('overview.hostedGoPast') }}</RouterLink>
          </dd>
        </div>
        <div v-if="inviteLine || invitesPending" class="contents sm:flex sm:min-w-0 sm:flex-wrap sm:items-baseline sm:gap-x-3" data-testid="overview-invites">
          <dt class="label">{{ t('overview.invites') }}</dt>
          <dd class="flex flex-wrap items-baseline gap-x-3" :aria-busy="!inviteLine">
            <template v-if="inviteLine">
              <span>{{ inviteLine.text }}</span>
              <RouterLink :to="inviteLine.to">{{ inviteLine.link }}</RouterLink>
            </template>
            <span v-else class="skeleton inline-block h-4 w-40 align-middle"><span class="sr-only">{{ t('overview.inviteLoading') }}</span></span>
          </dd>
        </div>
        <div v-if="rewardLine" class="contents sm:flex sm:min-w-0 sm:flex-wrap sm:items-baseline sm:gap-x-3" data-testid="overview-invite-reward">
          <dt class="label">{{ t('overview.inviteReward') }}</dt>
          <dd class="flex flex-wrap items-baseline gap-x-3">
            <span>{{ rewardLine.text }}</span>
            <span v-if="rewardLine.spent" class="num text-ink-2">{{ rewardLine.spent }}</span>
          </dd>
        </div>
      </dl>

      <!-- Notices -->
      <section v-if="latestNotices.length" class="mt-10" aria-labelledby="notices-title">
        <div class="flex items-baseline justify-between">
          <h2 id="notices-title" class="text-md font-semibold">{{ t('nav.notices') }}</h2>
          <RouterLink to="/notices" class="text-sm">{{ t('common.viewAll') }}</RouterLink>
        </div>
        <ul class="mt-3 border-t border-rule-strong">
          <li v-for="n in latestNotices" :key="n.id" class="flex items-baseline gap-4 border-b border-rule-soft py-2.5 text-sm">
            <span class="num w-[9.5rem] shrink-0 text-xs text-ink-3">{{ dateTime(n.starts_at || n.created_at, intlLocale()) }}</span>
            <RouterLink :to="{ path: '/notices', hash: `#n${n.id}` }" class="min-w-0 flex-1 truncate text-ink no-underline hover:text-blue" :class="!n.read_at && 'font-medium'">
              {{ n.title }}
            </RouterLink>
            <span v-if="!n.read_at" class="tag tag-bad">{{ t('notices.new') }}</span>
          </li>
        </ul>
      </section>

      <!-- Who is signed in: reference only, so it comes last. -->
      <dl class="mt-10 flex flex-wrap gap-x-8 gap-y-1 border-t border-rule-soft pt-3 text-xs text-ink-3" data-testid="overview-identity">
        <div v-if="user?.username" class="flex min-w-0 gap-2">
          <dt>{{ t('overview.holder') }}</dt>
          <dd class="min-w-0 truncate text-ink-2" :title="user.username">{{ user.username }}</dd>
        </div>
        <div class="flex min-w-0 gap-2">
          <dt>{{ t('overview.signedInAs') }}</dt>
          <dd class="min-w-0 truncate text-ink-2">{{ user?.email }}</dd>
        </div>
      </dl>
    </template>
  </section>
</template>
