<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import ConfirmDialog from '@/components/ConfirmDialog.vue'
import CopyButton from '@/components/CopyButton.vue'
import Icon from '@/components/Icon.vue'
import Pager from '@/components/Pager.vue'
import { invitesApi } from '@/api'
import { errorMessage, isRejected, rateLimitText, type ApiError } from '@/api/client'
import { intlLocale } from '@/i18n'
import { shortTime, usdShort } from '@/lib/format'
import { useAppStore } from '@/stores/app'
import type { UserInviteCode, UserInviteOverview } from '@/types'

const { t } = useI18n()
const app = useAppStore()

const PAGE_SIZE = 20
const data = ref<UserInviteOverview | null>(null)
const page = ref(1)
const loading = ref(true)
const failed = ref(false)
const busy = ref(false)
const toRevoke = ref<UserInviteCode | null>(null)
const justCreated = ref('')

/**
 * Codes still allowed in the rolling 7 days; null when the site sets no weekly cap; '—' when that is not known
 * (the answer lacks created_this_week, or the latest read failed and the numbers on hand may be out of date).
 */
const weekLeft = computed<number | '—' | null>(() => {
  const d = data.value
  if (!d || !(d.max_per_week > 0)) return null
  if (failed.value || typeof d.created_this_week !== 'number' || !Number.isFinite(d.created_this_week)) return '—'
  return Math.max(0, d.max_per_week - d.created_this_week)
})
const pages = computed(() => data.value?.pagination?.pages || 1)
const total = computed(() => data.value?.pagination?.total || 0)

/** Why the generate button is off, in the order the server checks. */
const blocker = computed(() => {
  const d = data.value
  if (!d || d.can_create) return ''
  if (!d.enabled) return t('invites.disabled')
  if (!d.eligible) return t('invites.notEligible')
  if (d.unused >= d.max_unused) return t('invites.limitUnused')
  if (d.daily_limit_reached) return t('invites.limitDaily')
  if (d.weekly_limit_reached) return t('invites.limitWeekly')
  if (d.max_total > 0 && d.invited + d.unused >= d.max_total) return t('invites.limitTotal')
  return ''
})

let seq = 0
async function load(p = page.value): Promise<void> {
  const mine = ++seq
  try {
    const res = await invitesApi.overview(p, PAGE_SIZE)
    if (mine !== seq) return
    data.value = res
    page.value = res.pagination?.page || p
    // Cleared only by an answer: while a retry is pending the counts on hand stay "—" (they may be out of date).
    failed.value = false
  } catch {
    if (mine === seq) failed.value = true
  } finally {
    if (mine === seq) loading.value = false
  }
}
onMounted(() => load(1))

function signupLink(code: string): string {
  return `${window.location.origin}/register?invite=${encodeURIComponent(code)}`
}

/** A failed write: a refusal says why; no answer or a server failure may have been applied (`unknown`). */
function reasonText(e: unknown, fallback: string, unknown: string): string {
  if (!isRejected(e)) return unknown
  switch ((e as Partial<ApiError>)?.reason) {
    case 'USER_INVITE_DISABLED':
      return t('invites.disabled')
    case 'USER_INVITE_NOT_ELIGIBLE':
      return t('invites.notEligible')
    case 'USER_INVITE_UNUSED_LIMIT':
      return t('invites.limitUnused')
    case 'USER_INVITE_TOTAL_LIMIT':
      return t('invites.limitTotal')
    case 'USER_INVITE_DAILY_LIMIT':
      return rateLimitText(e, t('invites.limitDailyCause'), t('invites.limitDaily'))
    case 'USER_INVITE_WEEKLY_LIMIT':
      return rateLimitText(e, t('invites.limitWeeklyCause'), t('invites.limitWeekly'))
    case 'USER_INVITE_NOT_FOUND':
      return t('invites.notFound')
    default:
      return errorMessage(e, fallback)
  }
}

async function create(): Promise<void> {
  busy.value = true
  try {
    const created = await invitesApi.create()
    justCreated.value = created.code
    await load(1)
    app.notify('ok', t('invites.created'))
  } catch (e) {
    app.notify('error', reasonText(e, t('invites.createFailed'), t('invites.createUnknown')))
    // A new code is listed first: an unanswered create is checked on page 1.
    await load(isRejected(e) ? page.value : 1).catch(() => undefined)
  } finally {
    busy.value = false
    app.noteDataChanged('invites')
  }
}

async function confirmRevoke(): Promise<void> {
  const c = toRevoke.value
  if (!c) return
  busy.value = true
  try {
    await invitesApi.revoke(c.code)
    // Mark the code revoked locally right away so a failed follow-up refresh never leaves copy/revoke active.
    if (data.value) {
      data.value = {
        ...data.value,
        codes: data.value.codes.map((item) => (item.code === c.code ? { ...item, status: 'expired' } : item))
      }
    }
    toRevoke.value = null
    app.notify('ok', t('invites.revoked'))
    await load().catch(() => undefined)
  } catch (e) {
    toRevoke.value = null
    app.notify('error', reasonText(e, t('invites.revokeFailed'), t('invites.revokeUnknown')))
    await load().catch(() => undefined)
  } finally {
    busy.value = false
    app.noteDataChanged('invites')
  }
}

/**
 * The reward rules, from the server's numbers; null when the block is missing (unknown) or rewards are off.
 * The promise for new invites (rule) only while sign-up needs an invitation code: with open registration a
 * code is ignored at sign-up, so a new sign-up is not linked to this user (openSignup says so instead). When
 * that switch is unknown, neither is shown. The counts cover links made earlier and are shown either way.
 */
const reward = computed(() => {
  const r = data.value?.reward
  if (!r || !r.enabled) return null
  const p = { threshold: usdShort(r.threshold_usd), amount: usdShort(r.amount_usd), cap: r.inviter_cap, days: r.window_days }
  const codeRequired = app.settings?.invitation_code_enabled
  // After a failed read the counts on hand may be out of date: "—".
  const num = (v: unknown) => (failed.value || typeof v !== 'number' ? '—' : v)
  return {
    rule: codeRequired === true ? t('invites.rewardRule', p) : '',
    openSignup: codeRequired === false,
    used: t('invites.rewardUsed', { ...p, slots: num(r.slots_used), granted: num(r.granted_30d) })
  }
})

/** One used code's reward line; '' when the server sent no state (unknown) or an unknown one. */
function rewardText(c: UserInviteCode): { cls: string; text: string } | null {
  const r = data.value?.reward
  if (c.status !== 'used' || !r || !c.reward_status) return null
  const p = { threshold: usdShort(r.threshold_usd), days: r.window_days }
  switch (c.reward_status) {
    case 'pending':
      return { cls: 'text-ink-2', text: t('invites.reward_pending', p) }
    case 'paused':
      return { cls: 'text-ink-2', text: t('invites.reward_paused') }
    case 'granted':
      return { cls: 'text-ok', text: t('invites.reward_granted') }
    case 'capped':
      return { cls: 'text-warn', text: t('invites.reward_capped', p) }
    case 'inviter_inactive':
      return { cls: 'text-ink-2', text: t('invites.reward_inviter_inactive') }
    case 'not_applicable':
      return { cls: 'text-ink-3', text: t('invites.reward_not_applicable') }
    default:
      return null
  }
}

function statusTag(c: UserInviteCode): { cls: string; text: string } {
  if (c.status === 'unused') return { cls: 'tag-ok', text: t('invites.status_unused') }
  if (c.status === 'used') return { cls: 'tag-off', text: t('invites.status_used') }
  return { cls: 'tag-bad', text: t('invites.status_expired') }
}
</script>

<template>
  <section aria-labelledby="invites-title">
    <div class="flex flex-wrap items-start justify-between gap-4">
      <div>
        <h1 id="invites-title" class="text-lg font-semibold tracking-tight">{{ t('invites.title') }}</h1>
        <p class="mt-1 text-sm text-ink-2">{{ t('invites.lead') }}</p>
        <p v-if="reward?.rule" class="mt-1 text-sm" data-testid="invite-reward-rule">{{ reward.rule }}</p>
        <p v-else-if="reward?.openSignup" class="mt-1 text-sm text-ink-2" data-testid="invite-reward-open-signup">{{ t('invites.rewardOpenSignup') }}</p>
      </div>
      <button type="button" class="btn btn-primary" :disabled="loading || busy || !data?.can_create" @click="create">
        <Icon name="plus" :size="16" />{{ t('invites.new') }}
      </button>
    </div>

    <div v-if="data" class="rule-double mt-6 flex flex-wrap items-center gap-x-6 gap-y-1 pb-3 text-sm" data-testid="invite-summary">
      <!-- After a failed read the counts on hand may be out of date (a create or revoke may have landed): "—". -->
      <span class="num">{{ t('invites.unusedOf', { n: failed ? '—' : data.unused, max: data.max_unused }) }}</span>
      <span class="num">{{ data.max_total > 0 ? t('invites.invitedOf', { n: failed ? '—' : data.invited, max: data.max_total }) : t('invites.invited', { n: failed ? '—' : data.invited }) }}</span>
      <span v-if="weekLeft !== null" class="num" data-testid="invite-week-left">{{ t('invites.weekLeft', { n: weekLeft, max: data.max_per_week }) }}</span>
      <span v-if="reward" class="num" data-testid="invite-reward-used">{{ reward.used }}</span>
    </div>
    <p v-if="blocker" class="mt-3 text-sm text-ink-2" role="status" data-testid="invite-blocker">
      {{ blocker }}
      <RouterLink v-if="data && data.enabled && !data.eligible" to="/billing" class="ml-1">{{ t('invites.goTopUp') }}</RouterLink>
    </p>

    <div class="mt-4">
      <p v-if="failed" class="mb-3 text-sm text-seal" role="alert">
        {{ t('common.loadFailed') }} <button type="button" class="btn btn-quiet btn-sm" @click="load()">{{ t('common.retry') }}</button>
      </p>
      <div v-if="loading && !data" class="space-y-3 pt-2">
        <div v-for="i in 3" :key="i" class="skeleton h-10" />
      </div>
      <p v-else-if="!failed && !data?.codes.length" class="border-y border-rule py-10 text-center text-sm text-ink-2">{{ t('invites.empty') }}</p>
      <template v-else-if="data?.codes.length">
        <ul>
          <li
            v-for="c in data.codes"
            :key="c.code"
            class="grid grid-cols-1 gap-x-6 gap-y-2 border-b border-rule py-3 md:grid-cols-[minmax(16rem,2fr)_minmax(10rem,1.2fr)_auto] md:items-center"
            :class="justCreated === c.code && 'bg-blue-wash/50'"
          >
            <div class="flex min-w-0 items-center gap-2">
              <span class="tag shrink-0" :class="statusTag(c).cls">{{ statusTag(c).text }}</span>
              <code class="min-w-0 truncate font-mono text-xs" :class="c.status === 'unused' ? 'text-ink' : 'text-ink-3 line-through decoration-ink-3/40'">{{ c.code }}</code>
            </div>
            <div class="min-w-0 text-xs text-ink-3 wrap-anywhere">
              <template v-if="c.status === 'used' && c.invitee_email">{{ t('invites.usedBy', { email: c.invitee_email }) }} · {{ shortTime(c.used_at, intlLocale()) }}</template>
              <template v-else>{{ t('invites.createdAt', { time: shortTime(c.created_at, intlLocale()) }) }}</template>
              <span v-if="rewardText(c)" class="block" :class="rewardText(c)!.cls" data-testid="invite-reward-status">{{ rewardText(c)!.text }}</span>
            </div>
            <!-- Always rendered so every row keeps the same three columns. -->
            <div class="flex flex-wrap items-center gap-1 md:min-w-[17rem] md:justify-end">
              <template v-if="c.status === 'unused'">
                <CopyButton :value="c.code" small />
                <CopyButton :value="signupLink(c.code)" :label="t('invites.copyLink')" small />
                <button type="button" class="btn btn-quiet btn-sm !text-seal hover:!bg-seal-wash" @click="toRevoke = c">{{ t('invites.revoke') }}</button>
              </template>
            </div>
          </li>
        </ul>
        <Pager :page="page" :pages="pages" :total="total" :busy="busy" @go="load" />
      </template>
      <p v-if="reward?.rule" class="mt-4 text-xs text-ink-3" data-testid="invite-reward-logs">{{ t('invites.rewardLogs') }}</p>
    </div>

    <ConfirmDialog
      :open="!!toRevoke"
      :title="t('invites.revokeTitle')"
      :body="t('invites.revokeBody')"
      :confirm-label="t('invites.revoke')"
      danger
      :busy="busy"
      @confirm="confirmRevoke"
      @cancel="toRevoke = null"
    />
  </section>
</template>
