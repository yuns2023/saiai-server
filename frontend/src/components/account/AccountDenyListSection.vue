<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import type { CarpoolAPIKeyRef } from '@/types'
import type { AccountDenyListState } from '@/composables/useAccountDenyLists'
import CarpoolUserSelector from './CarpoolUserSelector.vue'
import CarpoolAPIKeySelector from './CarpoolAPIKeySelector.vue'

// Admin account deny lists, shown for every platform and account type.
defineProps<{ state: AccountDenyListState }>()
const userIDs = defineModel<number[]>('userIds', { required: true })
const apiKeys = defineModel<CarpoolAPIKeyRef[]>('apiKeys', { required: true })
const { t } = useI18n()
</script>

<template>
  <div class="border-t border-gray-200 pt-4 dark:border-dark-600" data-testid="account-deny-lists">
    <label class="input-label">{{ t('admin.accounts.denyLists.title') }}</label>
    <p class="input-hint mb-3">{{ t('admin.accounts.denyLists.hint') }}</p>
    <p v-if="state === 'loading' || state === 'idle'" class="text-sm text-gray-500 dark:text-gray-400" data-testid="account-deny-lists-loading">
      {{ t('admin.accounts.denyLists.loading') }}
    </p>
    <p v-else-if="state === 'unknown'" role="alert" class="text-sm text-amber-600 dark:text-amber-400" data-testid="account-deny-lists-unknown">
      {{ t('admin.accounts.denyLists.unknown') }}
    </p>
    <div v-else class="space-y-4">
      <div class="rounded-lg border border-gray-200 px-3 py-2 dark:border-dark-600">
        <span class="block text-sm font-medium text-gray-900 dark:text-white">{{ t('admin.accounts.denyLists.users') }}</span>
        <span class="mt-1 block text-xs text-gray-500 dark:text-gray-400">{{ t('admin.accounts.denyLists.usersHint') }}</span>
        <CarpoolUserSelector v-model="userIDs" class="mt-3" data-testid="account-deny-users" />
      </div>
      <div class="rounded-lg border border-gray-200 px-3 py-2 dark:border-dark-600">
        <span class="block text-sm font-medium text-gray-900 dark:text-white">{{ t('admin.accounts.denyLists.apiKeys') }}</span>
        <span class="mt-1 block text-xs text-gray-500 dark:text-gray-400">{{ t('admin.accounts.denyLists.apiKeysHint') }}</span>
        <CarpoolAPIKeySelector v-model="apiKeys" class="mt-3" data-testid="account-deny-api-keys" />
      </div>
    </div>
  </div>
</template>
