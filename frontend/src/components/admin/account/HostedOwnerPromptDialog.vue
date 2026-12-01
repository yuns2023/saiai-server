<template>
  <BaseDialog
    :show="!!question"
    :title="t('admin.accounts.hostedOwner.promptTitle')"
    width="narrow"
    :z-index="60"
    @close="emit('choose', 'cancel')"
  >
    <div v-if="question" class="space-y-2 text-sm text-gray-700 dark:text-gray-300" data-testid="hosted-owner-prompt">
      <template v-if="question.kind === 'offer'">
        <p data-testid="hosted-owner-offer">{{ t('admin.accounts.hostedOwner.offer', { group: question.groupName, owner: question.ownerEmail }) }}</p>
        <p class="text-xs text-gray-500 dark:text-gray-400">{{ t('admin.accounts.hostedOwner.offerHint') }}</p>
      </template>
      <p v-else role="alert" class="text-amber-700 dark:text-amber-400" data-testid="hosted-owner-warning">{{ warningText }}</p>
    </div>
    <template #footer>
      <template v-if="question?.kind === 'offer'">
        <button class="btn btn-secondary" data-testid="hosted-owner-bind-only" @click="emit('choose', 'bind_only')">
          {{ t('admin.accounts.hostedOwner.bindOnly') }}
        </button>
        <button class="btn btn-primary" data-testid="hosted-owner-assign" @click="emit('choose', 'assign')">
          {{ t('admin.accounts.hostedOwner.assign') }}
        </button>
      </template>
      <template v-else>
        <button class="btn btn-secondary" data-testid="hosted-owner-back" @click="emit('choose', 'cancel')">
          {{ t('admin.accounts.hostedOwner.back') }}
        </button>
        <button class="btn btn-primary" data-testid="hosted-owner-save-anyway" @click="emit('choose', 'bind_only')">
          {{ t('admin.accounts.hostedOwner.saveAnyway') }}
        </button>
      </template>
    </template>
  </BaseDialog>
</template>

<script setup lang="ts">
// The pre-save question of the account dialogs (see useHostedOwnerPrompt): offer the
// one-click owner for exactly one hosted group, or warn only.
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import BaseDialog from '@/components/common/BaseDialog.vue'
import type { HostedOwnerChoice, HostedOwnerQuestion } from '@/composables/useHostedOwnerPrompt'

const props = defineProps<{ question: HostedOwnerQuestion | null }>()
const emit = defineEmits<{ choose: [choice: HostedOwnerChoice] }>()
const { t } = useI18n()

const warningText = computed(() => {
  const q = props.question
  if (!q) return ''
  switch (q.kind) {
    case 'warn_multiple':
      return t('admin.accounts.hostedOwner.warnMultiple', {
        list: q.hosted.map((h) => t('admin.accounts.hostedOwner.hostedItem', { group: h.groupName, owner: h.ownerEmail })).join('、')
      })
    case 'warn_other_owner':
      return t('admin.accounts.hostedOwner.warnOtherOwner', {
        current: q.currentOwnerEmail || `#${q.currentOwnerUserId}`,
        owner: q.ownerEmail,
        group: q.groupName
      })
    case 'warn_not_loaded':
      return q.groupIds.length === 0
        ? t('admin.accounts.hostedOwner.warnDefaultNotLoaded')
        : t('admin.accounts.hostedOwner.warnNotLoaded', { ids: q.groupIds.map((id) => `#${id}`).join('、') })
    default:
      return ''
  }
})
</script>
