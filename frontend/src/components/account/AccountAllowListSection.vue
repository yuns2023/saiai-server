<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import type { CarpoolAPIKeyRef } from '@/types'
import CarpoolUserSelector from './CarpoolUserSelector.vue'
import CarpoolAPIKeySelector from './CarpoolAPIKeySelector.vue'

// Account-level allowlist (specified users or API keys), shown for every platform and account type.
const enabled = defineModel<boolean>('enabled', { required: true })
const userIDs = defineModel<number[]>('userIds', { required: true })
const apiKeys = defineModel<CarpoolAPIKeyRef[]>('apiKeys', { required: true })
const { t } = useI18n()
</script>

<template>
  <div class="border-t border-gray-200 pt-4 dark:border-dark-600" data-testid="account-allow-lists">
    <div class="rounded-lg border border-gray-200 px-3 py-2 dark:border-dark-600">
      <label class="flex items-start gap-3">
        <input
          v-model="enabled"
          data-testid="carpool-users-only"
          type="checkbox"
          class="mt-0.5 h-4 w-4 rounded-sm border-gray-300 text-primary-600 focus:ring-primary-500"
        />
        <span>
          <span class="block text-sm font-medium text-gray-900 dark:text-white">{{ t('admin.accounts.carpoolUsersOnly') }}</span>
          <span class="mt-1 block text-xs text-gray-500 dark:text-gray-400">{{ t('admin.accounts.carpoolUsersOnlyHint') }}</span>
        </span>
      </label>
      <CarpoolUserSelector v-if="enabled" v-model="userIDs" class="mt-3 pl-7" data-testid="account-allow-users" />
      <CarpoolAPIKeySelector v-if="enabled" v-model="apiKeys" class="mt-3 pl-7" data-testid="account-allow-api-keys" />
    </div>
  </div>
</template>
