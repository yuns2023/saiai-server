<script setup lang="ts">
// Hosted self-onboarding markers on the account list. Every field is optional
// (older servers send none of them); a badge shows only when its field is set.
// The owner-declared plan kind (a label) shows on every Claude account that has
// one; a self-onboarded or owned Claude account without one says 未标注.
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { Account } from '@/types'
import { accountPlanKind, planKindName, supportsPlanKindPlatform } from '@/utils/planKind'

const props = defineProps<{
  account: Partial<Pick<Account, 'platform' | 'owner_user_id' | 'claude_plan_kind' | 'hosted_plan_kind'>> &
    Pick<Account, 'self_onboarded' | 'identity_unknown' | 'owner_paused_at' | 'owner_withdraw_requested_at'>
}>()
const { t } = useI18n()

/** The kind's name; '' = not labelled (also when the field is absent); null = no kind badge (not a hosted account on a supported platform). */
const kind = computed<string | null>(() => {
  const a = props.account
  const raw = accountPlanKind(a)
  if (raw) return planKindName(raw) || raw
  if (supportsPlanKindPlatform(a.platform) && (a.self_onboarded || a.owner_user_id)) return ''
  return null
})
</script>

<template>
  <span
    v-if="account.self_onboarded || account.identity_unknown || account.owner_paused_at || account.owner_withdraw_requested_at || kind !== null"
    class="mt-0.5 flex flex-wrap gap-1"
  >
    <span v-if="account.self_onboarded" class="badge badge-primary" data-testid="account-self-onboarded">{{ t('admin.accounts.selfOnboarded') }}</span>
    <span v-if="kind !== null" class="badge badge-gray" :title="t('admin.accounts.planKind.badgeHint')" data-testid="account-plan-kind">
      {{ kind || t('admin.accounts.planKind.unknown') }}
    </span>
    <span v-if="account.identity_unknown" class="badge badge-gray" :title="t('admin.accounts.identityUnknownHint')" data-testid="account-identity-unknown">{{ t('admin.accounts.identityUnknown') }}</span>
    <span v-if="account.owner_paused_at" class="badge badge-warning" :title="account.owner_paused_at" data-testid="account-owner-paused">{{ t('admin.accounts.ownerPaused') }}</span>
    <span v-if="account.owner_withdraw_requested_at" class="badge badge-danger" :title="account.owner_withdraw_requested_at" data-testid="account-withdraw-requested">{{ t('admin.accounts.withdrawRequested') }}</span>
  </span>
</template>
