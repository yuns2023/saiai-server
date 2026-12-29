<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { Account } from '@/types'

const CANONICAL_ORDER = ['windows', 'macos', 'linux'] as const
type ClientOSFamily = (typeof CANONICAL_ORDER)[number]

const props = defineProps<{
  account: Pick<Account, 'client_os_routing_mode' | 'client_os_routing_targets' | 'extra'>
}>()

const { t } = useI18n()

const mode = computed<'prefer' | 'strict' | null>(() => {
  const raw = String(
    props.account.client_os_routing_mode ?? props.account.extra?.client_os_routing_mode ?? ''
  )
    .trim()
    .toLowerCase()
  return raw === 'prefer' || raw === 'strict' ? raw : null
})

const targets = computed<ClientOSFamily[]>(() => {
  const rawList =
    props.account.client_os_routing_targets ??
    (Array.isArray(props.account.extra?.client_os_routing_targets)
      ? (props.account.extra?.client_os_routing_targets as string[])
      : [])
  const set = new Set<string>(rawList.map((v) => String(v || '').trim().toLowerCase()))
  return CANONICAL_ORDER.filter((os) => set.has(os))
})

const shortLabel = computed(() => {
  const names = targets.value.map((os) => {
    if (os === 'windows') return t('admin.accounts.clientOSRouting.shortWindows')
    if (os === 'macos') return t('admin.accounts.clientOSRouting.shortMacOS')
    return t('admin.accounts.clientOSRouting.shortLinux')
  })
  const modeLabel =
    mode.value === 'strict'
      ? t('admin.accounts.clientOSRouting.badgeStrict')
      : t('admin.accounts.clientOSRouting.badgePrefer')
  return `${names.join('/')} · ${modeLabel}`
})

const tooltip = computed(() => {
  const names = targets.value.map((os) => {
    if (os === 'windows') return t('admin.accounts.clientOSRouting.osWindows')
    if (os === 'macos') return t('admin.accounts.clientOSRouting.osMacOS')
    return t('admin.accounts.clientOSRouting.osLinux')
  })
  return mode.value === 'strict'
    ? t('admin.accounts.clientOSRouting.badgeTitleStrict', { targets: names.join(', ') })
    : t('admin.accounts.clientOSRouting.badgeTitlePrefer', { targets: names.join(', ') })
})
</script>

<template>
  <span
    v-if="mode && targets.length > 0"
    class="mt-0.5 inline-flex"
  >
    <span
      class="badge"
      :class="mode === 'strict' ? 'badge-warning' : 'badge-primary'"
      :title="tooltip"
      data-testid="account-client-os-routing-badge"
    >
      {{ shortLabel }}
    </span>
  </span>
</template>
